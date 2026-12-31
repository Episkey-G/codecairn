// Package triage 是候选卡的自动分诊：能用代码回答的由 Agent 处理并直接写入（进知识库 git、记 log.md、可撤回），
// 只把代码回答不了的留给人。
//
// 三层：
//
//	0 规则（0 token）  同一目标下重复的结论合并；低置信、只出现过一次的补充，过了 expire_days 没人再提就过期归档
//	1 对照代码核实     便宜模型带只读工具，在锚定仓库里找依据，必须逐字引用代码原文（仓库、路径、原文）；
//	                  程序再去远端主分支上逐字比对引用确实存在（0 token），对不上就不写
//	                  补充 + 代码支持        → 并入条目末尾的“补充（自动核实）”，带依据
//	                  冲突 + 代码支持新说法  → 换掉条目里的旧句子（必须原样出现一次），且另一套提示独立复核也同意；
//	                                         旧句子记进 log.md，不删历史
//	                  代码反驳 / 支持旧说法  → 归档候选，记下理由
//	2 人              代码查不到的、建议新建条目的、条目有未提交改动的
//
// 每处理一条都记进 state/triage-log.jsonl；inbox 和 ui 据此不再把处理掉的结论列为待处理。
// 知识库是 git 仓库时，每次写入单独提交一次（只含那个条目和 log.md），撤回就是 git revert 那个提交（Undo）。
package triage

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// Item 是候选卡里的一条结论。
type Item struct {
	ID, File, Claim, Target, Evidence, Confidence, Note string
	Conflict                                            bool
	Created                                             time.Time
	Sightings                                           int      // 同一目标下被几次会话提到（去重后合并计数）
	SourceKey                                           string   // 候选卡的来源：会话 id 或记忆文件
	DraftLine                                           string   // 草稿条目“待核实”里的原句（草稿转正时核实的就是它）
	Retried                                             bool     // 已经带上模型点名的仓库重查过一次
	ExtraRepos                                          []string // 重查时加上的、模型点了名的仓库（不受 6 个上限）
}

var (
	itemRe    = regexp.MustCompile("(?m)^- \\*\\*结论\\*\\*：(.+)\n  - 目标：`([^`]+)`（([^，）]+)(?:，置信度 ([a-z]+))?）(.*)$")
	evRe      = regexp.MustCompile(`(?m)\A\n  - 证据：(.*)$`)
	createdRe = regexp.MustCompile(`(?m)^created:\s*(\S+)`)
	sourceRe  = regexp.MustCompile(`(?m)^source_key:\s*(.+)$`)
)

// Load 读所有待处理卡片里还没被分诊处理过的结论（交给人的也跳过：不重复花 token）。
func Load(ws *core.Workspace) []Item {
	dir := inbox.CardsDir(ws)
	names, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	sort.Strings(names)
	seen := handled(ws)
	var out []Item
	for _, f := range names {
		data, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(data), "status: pending") {
			continue
		}
		text := string(data)
		created := time.Time{}
		if m := createdRe.FindStringSubmatch(text); m != nil {
			if t, err := time.Parse(time.RFC3339, m[1]); err == nil {
				created = t
			} else {
				created, _ = time.ParseInLocation("2006-01-02T15:04:05", m[1], time.Local)
			}
		}
		if created.IsZero() {
			if fi, err := os.Stat(f); err == nil {
				created = fi.ModTime()
			}
		}
		srcKey := ""
		if m := sourceRe.FindStringSubmatch(text); m != nil {
			srcKey = strings.TrimSpace(m[1])
		}
		for _, loc := range itemRe.FindAllStringSubmatchIndex(text, -1) {
			g := func(i int) string {
				if loc[2*i] < 0 {
					return ""
				}
				return text[loc[2*i]:loc[2*i+1]]
			}
			it := Item{File: filepath.Base(f), Claim: strings.TrimSpace(g(1)), Target: g(2), Confidence: g(4),
				Conflict: strings.Contains(g(3), "冲突"), Created: created, Sightings: 1, SourceKey: srcKey}
			it.Note = strings.TrimPrefix(strings.TrimSpace(g(5)), "：")
			if m := evRe.FindStringSubmatch(text[loc[1]:]); m != nil {
				it.Evidence = strings.TrimSpace(m[1])
			}
			if it.Confidence == "" {
				it.Confidence = "low"
			}
			it.ID = inbox.ClaimID(f, it.Claim)
			if seen[it.ID] {
				continue
			}
			out = append(out, it)
		}
	}
	return out
}

func handled(ws *core.Workspace) map[string]bool {
	out := map[string]bool{}
	for _, r := range readLog(ws) {
		// 撤回过的也不再自动处理：留给人。只因条目有未提交改动而没写的，下次再试
		// 以前“建议新建”直接交给人，现在会先找已有条目：也再处理一次
		out[r.ID] = !(r.Action == "human" && (strings.HasPrefix(r.Reason, dirtyReason) || strings.HasPrefix(r.Reason, oldNewReason)))
	}
	return out
}

func readLog(ws *core.Workspace) []Record {
	f, err := os.Open(ws.State(inbox.TriageLog))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.ID != "" {
			out = append(out, r)
		}
	}
	return out
}

// Quote 是模型引用的一段代码原文。
type Quote struct {
	Repo string `json:"repo"`
	Path string `json:"path"`
	Text string `json:"text"`
}

// Verdict 是对照代码核实的结论。
type Verdict struct {
	Verdict  string  `json:"verdict"` // supported | refuted | unverifiable
	Quotes   []Quote `json:"quotes"`
	Reason   string  `json:"reason"`
	Sentence string  `json:"sentence"`       // 补充：要并进条目的一句话
	Old      string  `json:"old"`            // 冲突：条目里要换掉的原句（原样）
	New      string  `json:"new"`            // 冲突：换成的句子
	Need     string  `json:"need,omitempty"` // 核实不了时：要什么材料、找谁（交给人时直接给人看）
	// Kind 是代码查不到时的类别：procedure（操作步骤 / SOP）、runtime（某个时间点的运行时现状）、
	// external（代码在本机没有的仓库或工具里）、code（本该在代码里却没找到）
	Kind  string `json:"kind"`
	Basis string `json:"-"` // 不是代码引用时的依据说明（实操验证的会话、截至日期）
}

// Record 是 triage-log.jsonl 的一行。
type Record struct {
	Time    string  `json:"time"`
	ID      string  `json:"id"`
	Card    string  `json:"card"`
	Target  string  `json:"target"`
	Claim   string  `json:"claim"`
	Action  string  `json:"action"` // create | draft | merge | supersede | dispute | promote | archive | expire | dedupe | hold | human | undo
	Reason  string  `json:"reason"`
	Quotes  []Quote `json:"quotes,omitempty"`
	Old     string  `json:"old,omitempty"`
	New     string  `json:"new,omitempty"`
	Commit  string  `json:"commit,omitempty"`
	CostUSD float64 `json:"cost_usd,omitempty"`
	NewPack string  `json:"new_pack,omitempty"` // 顺带新建的知识包
	// 重查：第一遍判断不了，带上模型点名的仓库又查了一遍（花费含在 cost_usd 里）
	RetryRepos []string `json:"retry_repos,omitempty"`
	RetryCost  float64  `json:"retry_cost_usd,omitempty"`
}

// Asker 调一次模型。repos 是允许它只读的仓库目录（为空表示不给工具）。
type Asker func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64)

// Triager 跑分诊。
type Triager struct {
	WS     *core.Workspace
	Store  *core.Store
	Ask    Asker
	Ask2   Asker // 复核第二遍用的更强的模型；nil 不看第二遍
	Now    func() time.Time
	DryRun bool
	// Observe 是观察档（见 internal/decide）：照常判断但不写知识库（隐含 DryRun），
	// 每条“本来会怎么做”记进 decisions.jsonl；同一规则版本下观察过的不再重复判断。
	Observe  bool
	tmp      string              // 远端主分支快照的临时目录
	snaps    map[string]string   // 仓库名 → 快照目录
	mentions map[string][]string // 记忆文件 → 提到过它的会话记录
	// MaxUSDPerDay 是这台机器今天分诊和复核合计的花费上限，0 不限（见 core.MaxUSDPerDay）
	MaxUSDPerDay float64
	verified     int // 这次运行核实了几条，其中几条没有花费
	free         int
	failed       int        // 模型调用失败的次数（没有结果也没有花费）
	streak       int        // 连续几条因为调用失败没处理成
	base         spentSoFar // 这次运行开始前已经花掉的
	share        bool       // 还有过期条目等复核：分诊只用当天上限的一半，另一半留给复核
}

// spentSoFar 是这次运行开始前，今天分诊、今天分诊加复核、本月已经花掉的钱。
type spentSoFar struct{ triage, day, month float64 }

// New 构造 Triager；ask 为 nil 时用 claude -p。
func New(ws *core.Workspace, store *core.Store, ask Asker) *Triager {
	t := &Triager{WS: ws, Store: store, Now: time.Now, MaxUSDPerDay: core.MaxUSDPerDay(), snaps: map[string]string{}, mentions: map[string][]string{}}
	if ask == nil {
		ask = t.askClaude(ws.Settings.Triage.Model, ws.Settings.Triage.BudgetPerCall)
		if m := ws.Settings.Reverify.SecondModel; m != "" {
			t.Ask2 = t.countFailed(t.askClaude(m, secondBudget))
		}
	}
	t.Ask = t.countFailed(ask)
	return t
}

// countFailed 数调用失败：断网、没登录、订阅额度用完时，claude 不给结果也不收费。
// 这种结论不能当成“核实不了”记下来，否则一次断网就会把排队的都处理掉。
func (t *Triager) countFailed(ask Asker) Asker {
	return func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		raw, cost := ask(system, prompt, schema, repos)
		if raw == nil && cost == 0 {
			t.failed++
		}
		return raw, cost
	}
}

// askClaude 返回用指定模型调 claude -p 的 Asker，budget 是单次调用上限（美元）。
func (t *Triager) askClaude(model, budget string) Asker {
	return func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		return runClaude(t.WS.Root, model, budget, system, prompt, schema, repos)
	}
}

func runClaude(root, model, budget, system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
	sch, _ := json.Marshal(schema)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	args := []string{"-p", "--model", model, "--system-prompt", system, "--no-session-persistence", "--setting-sources", "",
		"--json-schema", string(sch), "--output-format", "json", "--max-budget-usd", budget}
	dir := root
	if len(repos) > 0 {
		args = append(args, "--tools", "Read,Grep,Glob", "--allowedTools", "Read,Grep,Glob")
		for _, r := range repos {
			args = append(args, "--add-dir", r)
		}
		dir = repos[0]
	} else {
		args = append(args, "--tools", "")
	}
	cmd := exec.CommandContext(ctx, distill.ClaudeBin(), args...)
	cmd.Env = append(os.Environ(), "CODECAIRN_DISTILL=1", "KB_DISTILL=1")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil && out.Len() == 0 {
		if ctx.Err() != nil { // 超时被停掉：花了多少拿不到，按单次上限算
			max, _ := strconv.ParseFloat(budget, 64)
			return nil, max
		}
		return nil, 0
	}
	var res struct {
		Structured map[string]any `json:"structured_output"`
		Cost       float64        `json:"total_cost_usd"`
	}
	if json.Unmarshal(out.Bytes(), &res) != nil {
		return nil, 0
	}
	return res.Structured, res.Cost
}

const verifySys = `你在核实一条候选事实是否和代码一致。用 Read / Grep / Glob 在给定的仓库里找依据（只读，不要改任何文件）。
判断：
- supported：代码明确支持这条事实；
- refuted：代码明确与它矛盾；
- unverifiable：代码里找不到依据（例如生产环境现状、操作步骤、外部系统），或者你不确定。
不确定时一律答 unverifiable。supported 和 refuted 必须在 quotes 里给出 1–3 段代码原文作依据：repo 填给定的仓库名，
path 是仓库内相对路径（相对给定的快照目录），text 从文件里逐字复制 1–3 行（不要改写、不要省略号、不要加行号）。程序会逐字核对，对不上就作废。
unverifiable 时在 kind 里说明原因类别：procedure = 操作步骤 / SOP（怎么测、怎么查、出错时找谁）；runtime = 某个时间点的运行时现状
（证书到期日、索引保留、压测数字、IP、资源用量）；external = 依据在给定仓库以外的代码或工具里；code = 本该在给定仓库里却没找到。
不论哪种 verdict，sentence 都写一句要并进条目的话（≤120 字，写清主体），候选里的 URL、IP、端口、命令、键名逐字保留。
搜不到依据只说明“在给定仓库里没找到”，不能据此 refuted，也不能推翻条目里人记下的决定：这种情况答 unverifiable。
unverifiable 时 need 写清要什么材料才能核实、该找谁或去哪看（≤60 字，例如“生产配置中心里 xxx 的值”）。
只输出 JSON。`

var verifySchema = map[string]any{"type": "object", "properties": map[string]any{
	"verdict": map[string]any{"type": "string", "enum": []string{"supported", "refuted", "unverifiable"}},
	"quotes": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
		"repo": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}},
		"required": []string{"repo", "path", "text"}}},
	"reason":   map[string]any{"type": "string"},
	"kind":     map[string]any{"type": "string", "enum": []string{"code", "procedure", "runtime", "external"}},
	"sentence": map[string]any{"type": "string"},
	"old":      map[string]any{"type": "string"},
	"new":      map[string]any{"type": "string"},
	"need":     map[string]any{"type": "string"},
}, "required": []string{"verdict", "quotes", "reason"}}

const recheckSys = `你在独立复核一处知识库条目的改动。给你条目里的原句、拟替换的新句，以及从代码远端主分支上逐字取出的代码片段（已核对存在）。
只根据这些代码片段判断：new = 代码支持新句、旧句已不成立；old = 代码支持旧句；unclear = 片段不足以判断。拿不准就答 unclear。只输出 JSON。`

var recheckSchema = map[string]any{"type": "object", "properties": map[string]any{
	"answer": map[string]any{"type": "string", "enum": []string{"new", "old", "unclear"}},
	"reason": map[string]any{"type": "string"}}, "required": []string{"answer", "reason"}}

// Action 是对一条结论的处理。
type Action struct {
	Item   Item
	Action string
	Reason string
	V      *Verdict
	Commit string
	Cost   float64
	// NewPack 是这次顺带新建的知识包（新项目的第一条知识）
	NewPack string
	// RetryRepos 是第一遍判断不了、带上模型点名的这些仓库重查了一遍；RetryCost 是重查那一遍的花费（含在 Cost 里）
	RetryRepos []string
	RetryCost  float64
}

// Summary 是一次分诊的结果。
type Summary struct {
	Actions []Action
	CostUSD float64
	Skipped int // 预算或条数上限到了没处理的
}

// Count 按处理方式计数。
func (s Summary) Count(action string) int {
	n := 0
	for _, a := range s.Actions {
		if a.Action == action {
			n++
		}
	}
	return n
}

// Run 跑一次分诊。
func (t *Triager) Run(out func(string)) (Summary, error) {
	cfg := t.WS.Settings.Triage
	var sum Summary
	defer t.cleanup()
	if t.Observe {
		t.DryRun = true
	}
	items := t.dedupe(Load(t.WS), &sum)
	if t.Observe {
		seen := decide.Load(t.WS).Observed("triage", Rule(t.WS))
		kept := items[:0]
		for _, it := range items {
			if !seen[it.ID] {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	now := t.Now()
	t.verified, t.free, t.streak = 0, 0, 0
	t.base = t.spentBefore(now)
	t.share = len(AutoReverify(t.WS, t.Store)) > 0
	t.promoteDrafts(&sum, out) // 先核实草稿：候选积压时会用完额度，放后面就一直轮不到
	for _, it := range items {
		switch {
		case it.Confidence == "low" && it.Sightings < 2:
			if cfg.ExpireDays > 0 && now.Sub(it.Created) > time.Duration(cfg.ExpireDays)*24*time.Hour {
				t.record(&sum, Action{Item: it, Action: "expire", Reason: fmt.Sprintf("低置信，%d 天内没有别的会话再提到", cfg.ExpireDays)})
			}
			continue // 再等等：别的会话也提到时会升级
		}
		if t.full(sum.CostUSD) {
			sum.Skipped++
			continue
		}
		if t.dirtyEntry(it.Target) {
			t.record(&sum, Action{Item: it, Action: "defer", Reason: dirtyReason})
			continue
		}
		a, cost := t.one(it)
		it = a.Item
		a.Cost = cost
		sum.CostUSD += cost
		t.count(cost)
		t.record(&sum, a)
		if out != nil {
			out(fmt.Sprintf("%s %s → %s：%s", it.Target, core.Head(it.Claim, 40), label[a.Action], core.Head(a.Reason, 120)))
		}
	}
	t.resettle(&sum)
	t.expireRuntime(&sum, now)
	if !t.DryRun {
		t.archiveDone()
	}
	return sum, nil
}

// one 处理一条结论，返回处理方式和花费。模型调用失败的推迟到下次，不记成处理过。
func (t *Triager) one(it Item) (Action, float64) {
	before, cost := t.failed, 0.0
	if it.Target == "new" {
		// 建议新建的：先找有没有合适的已有条目，有就按补充核实；没有就新建或搁置
		id, why, c := t.route(it)
		cost += c
		switch {
		case t.failed > before:
			return t.retryLater(it), cost
		case id != "":
			it.Target = id
			if t.dirtyEntry(id) {
				return Action{Item: it, Action: "defer", Reason: dirtyReason}, cost
			}
		case t.WS.Settings.Triage.NewEntries == "hold":
			return Action{Item: it, Action: "hold", Reason: "没有合适的已有条目可以放（" + why + "），先搁置，没有写入"}, cost
		default:
			a, c := t.create(it, why)
			if t.failed > before {
				return t.retryLater(it), cost + c // 调用失败时 create 什么都没写
			}
			t.streak = 0
			return a, cost + c
		}
	}
	a, c := t.verify(it)
	cost += c
	if t.failed > before && a.Action == "human" {
		return t.retryLater(it), cost
	}
	t.streak = 0
	return t.settle(a), cost
}

func (t *Triager) retryLater(it Item) Action {
	t.streak++
	return Action{Item: it, Action: "defer", Reason: failedReason}
}

// dirtyEntry 表示条目有还没提交的改动：结论写不进去，也就不花钱核实。只看不写时照常核实。
func (t *Triager) dirtyEntry(id string) bool {
	if t.DryRun || id == "new" {
		return false
	}
	e, err := t.Store.Find(id)
	return err == nil && t.dirty(e.Path)
}

// maxFailed 是连续几条调用失败就停下这次运行：多半是断网、没登录或额度用完，剩下的下次再处理。
const maxFailed = 3

// maxFree 是一次运行里最多处理几条没有花费的：模型没有价格时花费记成 0，
// 花费上限拦不住，不兜底的话会一口气跑完全部积压。写了 max_items 时以它为准。
const maxFree = 60

// full 是这次运行该停了没有：花费到上限（每天、每月）、连续调用失败，写了 max_items 时还有条数。
func (t *Triager) full(spent float64) bool {
	cfg := t.WS.Settings.Triage
	if cfg.MaxItems > 0 {
		if t.verified >= cfg.MaxItems {
			return true
		}
	} else if t.free >= maxFree {
		return true
	}
	return t.streak >= maxFailed || t.overDay(spent) || t.overMonth(t.base.month+spent) ||
		(t.share && t.MaxUSDPerDay > 0 && t.base.triage+spent >= t.MaxUSDPerDay/2)
}

// overDay 是今天分诊和复核合计花到上限了没有（triage.max_usd_per_day，0 不限）。spent 是这次运行花的。
func (t *Triager) overDay(spent float64) bool {
	return t.MaxUSDPerDay > 0 && t.base.day+spent >= t.MaxUSDPerDay
}

// spentBefore 按天的是这台机器上所有登记的知识库合计，按月的只算这个库（distill.monthly_budget_usd 是每个库自己的）。
func (t *Triager) spentBefore(now time.Time) spentSoFar {
	b := spentSoFar{month: distill.MonthSpent(t.WS, now)}
	all := []*core.Workspace{t.WS}
	for _, w := range core.LoadWorkspaces() {
		if w.Root == core.RealPath(t.WS.Root) {
			continue
		}
		if ws, err := core.NewWorkspace(w.Root, nil); err == nil {
			all = append(all, ws)
		}
	}
	for _, ws := range all {
		b.triage += distill.Spent(ws, now, "2006-01-02", inbox.TriageLog, distill.DeferLog)
		b.day += distill.Spent(ws, now, "2006-01-02", ReverifyLog)
	}
	b.day += b.triage
	return b
}

func (t *Triager) count(cost float64) {
	t.verified++
	if cost == 0 {
		t.free++
	}
}

// Backlog 是还没分诊的大约有几条（候选加草稿里待核实的；低置信、只出现过一次的不算，它们不花钱），
// 和 since 以来平均每条花多少美元（没有记录时是 0）。只读文件，不调模型。
func Backlog(ws *core.Workspace, store *core.Store, since time.Time) (n int, perItem float64) {
	for _, it := range Load(ws) {
		if it.Confidence != "low" {
			n++
		}
	}
	seen := handled(ws)
	es, _ := store.Entries("", false)
	for _, e := range es {
		if e.S("status") != "draft" {
			continue
		}
		for _, line := range pendingLines(readFile(e.Path)) {
			if !seen[draftID(e.ID, line)] {
				n++
			}
		}
	}
	runs, cost := 0, 0.0
	for _, r := range readLog(ws) {
		if at, err := time.Parse(time.RFC3339, r.Time); err != nil || at.Before(since) || r.CostUSD == 0 {
			continue
		}
		runs++
		cost += r.CostUSD
	}
	if runs > 0 {
		perItem = cost / float64(runs)
	}
	return n, perItem
}

// overBudget 是否到了 distill.monthly_budget_usd（沉淀、分诊和复核共用；on_budget_exceeded: warn 时不拦）。
func (t *Triager) overBudget(now time.Time, thisRun float64) bool {
	return t.overMonth(distill.MonthSpent(t.WS, now) + thisRun)
}

func (t *Triager) overMonth(spent float64) bool {
	d := t.WS.Settings.Distill
	return d.MonthlyBudgetUSD > 0 && d.OnBudgetExceeded != "warn" && spent >= d.MonthlyBudgetUSD
}

var label = map[string]string{"create": "新建条目", "draft": "新建草稿条目", "dispute": "标注有出入", "promote": "草稿转正", "merge": "并入条目", "supersede": "改掉旧说法", "archive": "归档", "expire": "过期归档",
	"dedupe": "重复合并", "hold": "搁置（没核实，不写入）", "defer": "下次再处理", "human": "交给人"}

const (
	dirtyReason  = "条目有未提交的改动"
	failedReason = "模型调用失败，没有结果"
	oldNewReason = "建议新建条目，需要人决定" // 旧版本交给人的说法
)

// settle 决定核实不了的结论去哪：只有“和条目矛盾、又没法判断谁对”的才交给人——条目可能已经错了，需要人看。
// 补充类的核实不了就搁置：不写入（保证写进去的都核实过），也不打扰人。条目有未提交改动的下次再处理。
// triage.runtime: human 时，核实不了的运行时现状照旧交给人（runtime_days 天后过期）。
func (t *Triager) settle(a Action) Action {
	if a.Action != "human" {
		return a
	}
	if t.WS.Settings.Triage.Runtime == "human" && strings.HasPrefix(a.Reason, kindLabel["runtime"]+"：") {
		return a
	}
	if strings.HasPrefix(a.Reason, dirtyReason) {
		a.Action = "defer"
		return a
	}
	if !a.Item.Conflict {
		a.Action = "hold"
		return a
	}
	if t.WS.Settings.Triage.Conflicts != "human" {
		return t.dispute(a)
	}
	return a
}

// resettle 把以前交给人、按现在的规则应该搁置的结论（不是和条目矛盾的）改成搁置，不花 token。
func (t *Triager) resettle(sum *Summary) {
	latest := map[string]Record{}
	for _, r := range readLog(t.WS) {
		latest[r.ID] = r
	}
	conflict := map[string]bool{}
	names, _ := filepath.Glob(filepath.Join(inbox.CardsDir(t.WS), "*.md"))
	for _, f := range names {
		text := readFile(f)
		for _, m := range itemRe.FindAllStringSubmatch(text, -1) {
			conflict[inbox.ClaimID(f, strings.TrimSpace(m[1]))] = strings.Contains(m[3], "冲突")
		}
	}
	ids := make([]string, 0, len(latest))
	for id := range latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		r := latest[id]
		c, onCard := conflict[id]
		if r.Action != "human" || !onCard || strings.HasPrefix(r.Reason, dirtyReason) || r.Target == "new" {
			continue
		}
		it := Item{ID: r.ID, File: r.Card, Target: r.Target, Claim: r.Claim, Conflict: c}
		if a := t.settle(Action{Item: it, Action: "human", Reason: r.Reason}); a.Action != "human" && a.Action != "defer" {
			t.record(sum, a)
		}
	}
}

const routeSys = `你在给一条候选事实找归属。给你知识库里所有条目的 id 和标题，以及这条候选事实。
如果有一个条目明确在讲这条事实所属的主题（同一个服务、流程或问题），entry 填它的 id（逐字复制列表里的 id）；
没有明确合适的就 entry 填空字符串。拿不准就填空。只输出 JSON。`

var routeSchema = map[string]any{"type": "object", "properties": map[string]any{
	"entry":  map[string]any{"type": "string"},
	"reason": map[string]any{"type": "string"}}, "required": []string{"entry", "reason"}}

// route 给“建议新建”的结论找一个已有条目：程序确认返回的 id 真的存在。
func (t *Triager) route(it Item) (string, string, float64) {
	entries, _ := t.Store.Entries("", false)
	if len(entries) == 0 {
		return "", "知识库里还没有条目", 0
	}
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "- %s（包 %s）：%s\n", e.ID, e.Pack, core.Head(e.Title(), 80))
	}
	raw, cost := t.Ask(routeSys, fmt.Sprintf("条目：\n%s\n候选事实：%s\n候选给的证据：%s", b.String(), it.Claim, it.Evidence), routeSchema, nil)
	id, _ := raw["entry"].(string)
	why, _ := raw["reason"].(string)
	id = strings.TrimSpace(id)
	if id == "" {
		return "", core.Head(why, 60), cost
	}
	if _, err := t.Store.Find(id); err != nil {
		return "", "模型给的条目 " + id + " 不存在", cost
	}
	return id, why, cost
}

// dedupe 把同一目标下意思相同的结论合并（只留最早的一条，计入 Sightings）。
func (t *Triager) dedupe(items []Item, sum *Summary) []Item {
	var keep []Item
	for _, it := range items {
		dup := -1
		for i, k := range keep {
			if k.Target == it.Target && k.Conflict == it.Conflict && distill.SameClaim(k.Claim, it.Claim) {
				dup = i
				break
			}
		}
		if dup < 0 {
			keep = append(keep, it)
			continue
		}
		keep[dup].Sightings++
		if keep[dup].Sightings >= 2 && keep[dup].Confidence == "low" {
			keep[dup].Confidence = "medium" // 多次会话都提到，升一档
		}
		t.record(sum, Action{Item: it, Action: "dedupe", Reason: "和 " + keep[dup].File + " 里的结论重复"})
	}
	return keep
}

// Rule 是分诊的规则版本：提示词和决定结果的配置。改了任何一个，观察档会重新观察。
func Rule(ws *core.Workspace) string {
	c := ws.Settings.Triage
	return decide.Rule(verifySys, recheckSys, routeSys, recheckClaimSys, practiceSys, placeSys,
		fmt.Sprint(c.ExpireDays, c.Runtime, c.RuntimeDays, c.Conflicts, c.NewEntries))
}

func (t *Triager) record(sum *Summary, a Action) {
	sum.Actions = append(sum.Actions, a)
	if t.Observe && a.Action != "defer" {
		what := a.Item.Claim
		if a.V != nil && a.V.Sentence != "" {
			what = a.V.Sentence
		}
		if a.Action == "supersede" && a.V != nil {
			what = a.V.Old + " → " + a.V.New
		}
		decide.Record(t.WS, decide.Decision{Action: "triage", Key: a.Item.ID, Target: a.Item.Target, Would: a.Action,
			What: core.Head(what, 300), Reason: core.Head(a.Reason, 300), Rule: Rule(t.WS), Cost: a.Cost})
	}
	if t.DryRun {
		return
	}
	if a.Action == "defer" {
		if a.Cost > 0 {
			ledger.Append(t.WS, distill.DeferLog, map[string]any{"time": ledger.UTC(), "id": a.Item.ID, "cost_usd": a.Cost})
		}
		return
	}
	r := Record{Time: ledger.UTC(), ID: a.Item.ID, Card: a.Item.File, Target: a.Item.Target, Claim: a.Item.Claim,
		Action: a.Action, Reason: a.Reason, Commit: a.Commit, CostUSD: a.Cost, NewPack: a.NewPack,
		RetryRepos: a.RetryRepos, RetryCost: a.RetryCost}
	if a.V != nil {
		r.Quotes = a.V.Quotes
		if a.Action == "dispute" && a.V.Old != "" {
			r.Old = strings.TrimSpace(a.V.Old)
		}
		if a.Action == "merge" || a.Action == "promote" || a.Action == "create" {
			r.New = a.V.Sentence
		}
		if a.Action == "supersede" {
			r.Old, r.New = a.V.Old, a.V.New
		}
	}
	ledger.Append(t.WS, inbox.TriageLog, r)
}

// repoDirs 是这次核实要查的仓库：条目锚定的，加上候选原文或证据里点名的其他登记仓库（最多 6 个）。名字 → 路径。
func (t *Triager) repoDirs(e *core.Entry, it Item) map[string]string {
	out := map[string]string{}
	for _, a := range e.Anchors {
		if p, ok := t.WS.Repos[a.Repo]; ok && gitx.IsRepo(p) {
			out[a.Repo] = p
		}
	}
	if n := e.S("source_repo"); n != "" {
		if p, ok := t.WS.Repos[n]; ok && gitx.IsRepo(p) {
			out[n] = p
		}
	}
	text := it.Claim + " " + it.Evidence
	names := make([]string, 0, len(t.WS.Repos))
	for n := range t.WS.Repos {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if len(out) >= 6 {
			break
		}
		p := t.WS.Repos[n]
		if _, ok := out[n]; !ok && len(n) >= 3 && (strings.Contains(text, n) || strings.Contains(text, filepath.Base(p))) && gitx.IsRepo(p) {
			out[n] = p
		}
	}
	for _, n := range it.ExtraRepos {
		if p, ok := t.WS.Repos[n]; ok && gitx.IsRepo(p) {
			out[n] = p
		}
	}
	if len(out) == 0 {
		// 条目没锚定、来源也不知道（会话开在项目总目录，或来自 Agent 记忆）：到同一个包其他条目锚定的仓库里查
		for _, n := range t.packRepos(e.Pack) {
			if p, ok := t.WS.Repos[n]; ok && gitx.IsRepo(p) {
				out[n] = p
			}
		}
	}
	return out
}

// namedRepos 是 text 里点了名、这次还没给模型查的登记仓库（最多 3 个）。
func (t *Triager) namedRepos(text string, have map[string]string) []string {
	var names []string
	for n := range t.WS.Repos {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		if _, ok := have[n]; ok || len(n) < 3 || len(out) >= 3 {
			continue
		}
		p := t.WS.Repos[n]
		if (strings.Contains(text, n) || strings.Contains(text, filepath.Base(p))) && gitx.IsRepo(p) {
			out = append(out, n)
		}
	}
	return out
}

// snapshot 把仓库远端主分支的文件导出到临时目录（不动仓库本身），模型只读这份快照：
// 本地检出可能落后或在别的分支上，读它会引用到远端主分支上没有的代码。同一次运行里每个仓库只导出一次。
func (t *Triager) snapshot(name, repo string) (string, string) {
	ref := gitx.DefaultBranch(repo)
	if ref == "" {
		ref = "HEAD"
	}
	if d, ok := t.snaps[name]; ok {
		return d, ref
	}
	if t.tmp == "" {
		t.tmp, _ = os.MkdirTemp("", "codecairn-triage-")
	}
	dir := filepath.Join(t.tmp, name)
	if t.tmp == "" || os.MkdirAll(dir, 0o755) != nil || exportTree(repo, ref, dir) != nil {
		dir = repo // 导出失败就退回本地检出；引用照样在远端主分支上核对
	}
	t.snaps[name] = dir
	return dir, ref
}

// exportTree 用 git archive 导出 ref 的文件树到 dir。
func exportTree(repo, ref, dir string) error {
	cmd := exec.Command("git", "-C", repo, "archive", "--format=tar", ref)
	r, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = cmd.Wait()
			return err
		}
		p := filepath.Join(dir, filepath.FromSlash(h.Name))
		if !strings.HasPrefix(p, dir+string(os.PathSeparator)) {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			_ = os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				continue
			}
			_, _ = io.Copy(f, tr)
			f.Close()
		}
	}
	return cmd.Wait()
}

func (t *Triager) cleanup() {
	if t.tmp != "" {
		_ = os.RemoveAll(t.tmp)
		t.tmp, t.snaps = "", map[string]string{}
	}
}

func (t *Triager) verify(it Item) (Action, float64) {
	e, err := t.Store.Find(it.Target)
	if err != nil {
		return Action{Item: it, Action: "human", Reason: "目标条目找不到：" + err.Error()}, 0
	}
	return t.verifyEntry(it, e)
}

// verifyEntry 对照条目 e 核实一条结论；e 可以是还没写到磁盘上的新条目（正文为空）。
func (t *Triager) verifyEntry(it Item, e *core.Entry) (Action, float64) {
	human := func(reason string, v *Verdict) Action { return Action{Item: it, Action: "human", Reason: reason, V: v} }
	repos := t.repoDirs(e, it)
	if len(repos) == 0 {
		return human("条目没有本地可查的仓库", nil), 0
	}
	var names, dirs, lines []string
	for n := range repos {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		dir, ref := t.snapshot(n, repos[n])
		dirs = append(dirs, dir)
		lines = append(lines, fmt.Sprintf("- %s：%s（%s 的快照，只读这里）", n, dir, ref))
	}
	kind := "补充：条目里没写这条，判断它是否成立；supported 时在 sentence 里写一句要并进条目的话（≤120 字，写清主体）。"
	if it.Conflict {
		kind = "冲突：它和条目里的某句话矛盾（" + it.Note + "）。supported 表示代码支持候选、条目原句已不成立，" +
			"此时 old 填条目里那句原话（逐字复制，必须是条目正文里原样出现的一句），new 填改正后的句子；refuted 表示代码支持条目原句。"
	}
	full := readFile(e.Path)
	if full == "" {
		full = "（新条目，还没有正文）"
	}
	prompt := fmt.Sprintf("仓库：\n%s\n\n条目 %s 全文：\n%s\n----\n候选事实：%s\n候选给的证据：%s\n\n%s",
		strings.Join(lines, "\n"), e.ID, core.Head(full, 16000), it.Claim, it.Evidence, kind)
	raw, cost := t.Ask(verifySys, prompt, verifySchema, dirs)
	v := parseVerdict(raw)
	if v == nil {
		return human("模型没给出结果", nil), cost
	}
	if v.Verdict == "unverifiable" && !it.Retried && (v.Kind == "external" || v.Kind == "code" || v.Kind == "") {
		// 交给人之前再查一遍：模型说依据在别的仓库、且点了名的，把那些仓库也给它
		if more := t.namedRepos(v.Reason+" "+v.Need, repos); len(more) > 0 {
			again := it
			again.Retried = true
			again.ExtraRepos = more
			again.Evidence = strings.TrimSpace(it.Evidence + " 可能在：" + strings.Join(more, "、"))
			a, c := t.verifyEntry(again, e)
			a.Item, a.RetryRepos, a.RetryCost = it, more, c
			return a, cost + c
		}
	}
	if v.Verdict == "unverifiable" {
		a, c := t.notInCode(it, e, v)
		return a, cost + c
	}
	good := t.checkQuotes(v.Quotes, repos)
	if len(good) == 0 {
		return human("模型引用的代码在远端主分支上逐字核对不上", v), cost
	}
	v.Quotes = good
	switch {
	case v.Verdict == "refuted":
		// 归档也要稳：候选可能说的是还没合进主分支的本地改动；独立复核要确认代码确实和候选矛盾
		if n := unmerged(good, repos); n != "" {
			return human("代码主分支不支持，但 "+n+" 本地有还没合进主分支的提交，候选可能说的是这些改动", v), cost
		}
		ans, c2 := t.recheckClaim(it.Claim, good, repos)
		cost += c2
		if ans != "contradicts" {
			return human("代码主分支看起来不支持，但独立复核没有确认矛盾（"+ans+"）", v), cost
		}
		why := "代码不支持："
		if it.Conflict {
			why = "代码支持条目原来的说法："
		}
		return Action{Item: it, Action: "archive", Reason: why + v.Reason, V: v}, cost
	case !it.Conflict:
		s := strings.TrimSpace(v.Sentence)
		if s == "" {
			s = it.Claim
		}
		v.Sentence = core.KeepConcrete(s, it.Claim+" "+it.DraftLine, it.Evidence)
		a := Action{Item: it, Action: "merge", Reason: v.Reason, V: v}
		return t.apply(a, e), cost
	}
	// 冲突 + 代码支持新说法：旧句必须原样出现一次，另一套提示独立复核也同意，才改
	body := core.BodyOf(readFile(e.Path))
	old := strings.TrimSpace(v.Old)
	if old == "" || strings.TrimSpace(v.New) == "" || strings.Count(body, old) != 1 {
		return human("代码支持新说法，但没能在条目里唯一定位要改的原句", v), cost
	}
	v.Old = old
	ans, c2 := t.recheck(old, strings.TrimSpace(v.New), good, repos)
	cost += c2
	if ans != "new" {
		return human("代码支持新说法，但独立复核没有同意（"+ans+"）", v), cost
	}
	a := Action{Item: it, Action: "supersede", Reason: v.Reason, V: v}
	return t.apply(a, e), cost
}

func (t *Triager) recheck(old, new string, quotes []Quote, repos map[string]string) (string, float64) {
	var b strings.Builder
	for _, q := range quotes {
		fmt.Fprintf(&b, "### %s:%s\n%s\n\n", q.Repo, q.Path, context3(repos[q.Repo], q))
	}
	raw, cost := t.Ask(recheckSys, fmt.Sprintf("条目原句：%s\n拟替换为：%s\n\n代码片段：\n%s", old, new, b.String()), recheckSchema, nil)
	if raw == nil {
		return "unclear", cost
	}
	ans, _ := raw["answer"].(string)
	if ans == "" {
		ans = "unclear"
	}
	return ans, cost
}

const recheckClaimSys = `你在独立复核一条候选事实。给你从代码远端主分支上逐字取出的代码片段（已核对存在）。
只根据这些片段判断：contradicts = 片段明确说明候选事实不成立；supports = 片段说明它成立；unclear = 片段不足以判断（例如只是没提到）。
“代码里没写”不等于矛盾，这种情况答 unclear。只输出 JSON。`

var recheckClaimSchema = map[string]any{"type": "object", "properties": map[string]any{
	"answer": map[string]any{"type": "string", "enum": []string{"contradicts", "supports", "unclear"}},
	"reason": map[string]any{"type": "string"}}, "required": []string{"answer", "reason"}}

func (t *Triager) recheckClaim(claim string, quotes []Quote, repos map[string]string) (string, float64) {
	var b strings.Builder
	for _, q := range quotes {
		fmt.Fprintf(&b, "### %s:%s\n%s\n\n", q.Repo, q.Path, context3(repos[q.Repo], q))
	}
	raw, cost := t.Ask(recheckClaimSys, fmt.Sprintf("候选事实：%s\n\n代码片段：\n%s", claim, b.String()), recheckClaimSchema, nil)
	ans, _ := raw["answer"].(string)
	if ans == "" {
		ans = "unclear"
	}
	return ans, cost
}

// unmerged 返回这样的仓库（逗号分隔）：引用的文件在本地有远端主分支上没有的提交，或有未提交的改动。
// 只看引用到的文件：仓库别处的本地改动和这条候选无关。都没有返回空。
func unmerged(quotes []Quote, repos map[string]string) string {
	set := map[string]bool{}
	for _, q := range quotes {
		dir, ok := repos[q.Repo]
		if !ok {
			continue
		}
		ref := gitx.DefaultBranch(dir)
		if ref == "" {
			continue
		}
		ahead := strings.TrimSpace(gitx.Run(dir, "rev-list", "--count", ref+"..HEAD", "--", q.Path).Stdout)
		dirty := strings.TrimSpace(gitx.Run(dir, "status", "--porcelain", "--", q.Path).Stdout)
		if (ahead != "" && ahead != "0") || dirty != "" {
			set[q.Repo] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return strings.Join(out, "、")
}

func parseVerdict(raw map[string]any) *Verdict {
	if raw == nil {
		return nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var v Verdict
	if json.Unmarshal(data, &v) != nil || v.Verdict == "" {
		return nil
	}
	return &v
}

var spaceRe = regexp.MustCompile(`\s+`)

func norm(s string) string { return strings.TrimSpace(spaceRe.ReplaceAllString(s, " ")) }

// checkQuotes 留下在远端主分支上逐字存在的引用（空白折叠后比对；太短的引用不算依据）。
func (t *Triager) checkQuotes(qs []Quote, repos map[string]string) []Quote {
	var out []Quote
	for _, q := range qs {
		dir, ok := repos[q.Repo]
		text := norm(q.Text)
		if !ok || len([]rune(strings.ReplaceAll(text, " ", ""))) < 8 || strings.Contains(text, "...") || strings.Contains(text, "…") {
			continue
		}
		path := strings.TrimPrefix(filepath.ToSlash(q.Path), "./")
		if c := fileAtMain(dir, path); c != nil && strings.Contains(norm(*c), text) {
			q.Path = path
			out = append(out, q)
		}
	}
	return out
}

func fileAtMain(dir, path string) *string {
	ref := gitx.DefaultBranch(dir)
	if ref == "" {
		ref = "HEAD"
	}
	return gitx.FileAt(dir, ref, path)
}

// context3 取引用所在位置前后几行，给复核用。
func context3(dir string, q Quote) string {
	c := fileAtMain(dir, q.Path)
	if c == nil {
		return q.Text
	}
	lines := strings.Split(*c, "\n")
	first := norm(strings.SplitN(strings.TrimSpace(q.Text), "\n", 2)[0])
	for i, l := range lines {
		if first != "" && strings.Contains(norm(l), first) {
			lo, hi := max(0, i-5), min(len(lines), i+6+strings.Count(q.Text, "\n"))
			return strings.Join(lines[lo:hi], "\n")
		}
	}
	return q.Text
}

func readFile(p string) string {
	data, _ := os.ReadFile(p)
	return string(data)
}

const mergeHeading = "## 补充（自动核实）"

// 两类事实分节写入，防止追加到全文末尾时把已核实结论写进争议区。
func appendUnder(text, heading, line string) string {
	start := strings.Index(text, "\n"+heading+"\n")
	if start < 0 {
		return strings.TrimRight(text, "\n") + "\n\n" + heading + "\n" + line + "\n"
	}
	from := start + 1 + len(heading)
	end := len(text)
	if pos := strings.Index(text[from:], "\n## "); pos >= 0 {
		end = from + pos
	}
	return strings.TrimRight(text[:end], "\n") + "\n" + line + "\n" + text[end:]
}

// apply 把结论写进条目：知识库是 git 仓库时，条目有未提交的改动就不动（交给人），写完单独提交一次。
func (t *Triager) apply(a Action, e *core.Entry) Action {
	if t.DryRun {
		return a
	}
	root := t.WS.Root
	isGit := gitx.IsRepo(root) && gitx.TopLevel(root) != ""
	if isGit && strings.TrimSpace(gitx.Run(root, "status", "--porcelain", "--", e.Path).Stdout) != "" {
		a.Action, a.Reason = "human", dirtyReason+"，没有自动写入（核实通过："+a.Reason+"）"
		return a
	}
	text := readFile(e.Path)
	cite := citeOf(a.V.Quotes)
	if a.V.Basis != "" {
		cite = a.V.Basis
	}
	var note string
	switch a.Action {
	case "merge":
		text = appendUnder(text, mergeHeading, "- "+a.V.Sentence+"（依据："+cite+"）")
		note = "并入：" + a.V.Sentence + "\n\n依据：" + cite + "\n\n来源候选：" + a.Item.File
		if a.Item.DraftLine != "" {
			var done bool
			text, done = dropPending(text, a.Item.DraftLine)
			if len(e.Anchors) == 0 {
				text = t.anchorTo(text, a.V.Quotes)
			}
			note = "草稿里待核实的一条核实通过：" + a.V.Sentence + "\n\n依据：" + cite
			if done {
				a.Action = "promote"
				note += "\n\n待核实的都核实过了，草稿转正（status: verified）"
			}
		}
	case "supersede":
		fm := len(text) - len(core.BodyOf(text))
		a.V.New = core.WithHistory(a.V.Old, a.V.New, t.Now().Format("2006-01-02"))
		text = text[:fm] + strings.Replace(text[fm:], a.V.Old, a.V.New, 1)
		note = "旧说法：" + a.V.Old + "\n\n新说法：" + a.V.New + "\n\n依据：" + cite + "\n\n理由：" + a.Reason + "\n\n来源候选：" + a.Item.File
	}
	if err := os.WriteFile(e.Path, []byte(text), 0o644); err != nil {
		a.Action, a.Reason = "human", "写入失败："+err.Error()
		return a
	}
	ledger.Journal(t.WS, "", "triage-"+a.Action, e.ID, "agent", note)
	a.Commit = t.commit(fmt.Sprintf("codecairn triage: %s %s\n\n%s", label[a.Action], e.ID, core.Head(note, 600)), e.Path)
	return a
}

// commit 把这些文件（加上 log.md）单独提交一次，返回提交号；知识库不是 git 仓库或提交失败时返回空。
func (t *Triager) commit(msg string, files ...string) string {
	root := t.WS.Root
	if !gitx.IsRepo(root) || gitx.TopLevel(root) == "" {
		return ""
	}
	paths := append([]string{}, files...)
	if logPath := t.WS.Path(t.WS.Settings.LogFile); core.IsFile(logPath) {
		paths = append(paths, logPath)
	}
	add := append([]string{"add", "--"}, paths...)
	commit := append([]string{"commit", "-q", "--no-verify", "-m", msg, "--"}, paths...)
	if gitx.Run(root, add...).OK() && gitx.Run(root, commit...).OK() {
		return strings.TrimSpace(gitx.Run(root, "rev-parse", "--short=12", "HEAD").Stdout)
	}
	return ""
}

func citeOf(qs []Quote) string {
	var parts []string
	for _, q := range qs {
		parts = append(parts, fmt.Sprintf("`%s:%s`", q.Repo, q.Path))
	}
	return strings.Join(parts, "、")
}

// archiveDone 把所有结论都被自动处理掉的卡片归档。
func (t *Triager) archiveDone() {
	resolved := inbox.Resolved(t.WS)
	names, _ := filepath.Glob(filepath.Join(inbox.CardsDir(t.WS), "*.md"))
	var done []string
	for _, f := range names {
		text := readFile(f)
		if !strings.Contains(text, "status: pending") {
			continue
		}
		all, n := true, 0
		for _, m := range itemRe.FindAllStringSubmatch(text, -1) {
			n++
			if resolved[inbox.ClaimID(f, strings.TrimSpace(m[1]))] == "" {
				all = false
			}
		}
		if n > 0 && all {
			done = append(done, f)
		}
	}
	if len(done) > 0 {
		inbox.Archive(t.WS, done)
	}
}

// Undo 撤回一次自动写入：git revert 那个提交，并把对应结论放回待处理。ref 是提交号或结论编号。
func Undo(ws *core.Workspace, ref string) (Record, error) {
	var hit *Record
	f, err := os.Open(ws.State(inbox.TriageLog))
	if err != nil {
		return Record{}, core.Errorf("还没有自动分诊记录")
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}
		if r.ID == ref || (r.Commit != "" && strings.HasPrefix(r.Commit, ref) && len(ref) >= 7) {
			rr := r
			hit = &rr
		}
	}
	f.Close()
	if hit == nil || hit.Action == "undo" {
		return Record{}, core.Errorf("找不到可撤回的记录 %s", ref)
	}
	if hit.Commit != "" {
		if r := gitx.Run(ws.Root, "revert", "--no-edit", hit.Commit); !r.OK() {
			return *hit, core.Errorf("git revert %s 失败：%s", hit.Commit, strings.TrimSpace(r.Stderr))
		}
	} else if hit.Action == "merge" || hit.Action == "supersede" {
		return *hit, core.Errorf("这次写入没有对应的提交（知识库不是 git 仓库或提交失败），请手动改回条目 %s", hit.Target)
	}
	// 归档过的卡片放回待处理
	done := filepath.Join(inbox.CardsDir(ws), "done", hit.Card)
	if data, err := os.ReadFile(done); err == nil {
		_ = os.WriteFile(filepath.Join(inbox.CardsDir(ws), hit.Card), []byte(strings.Replace(string(data), "status: done", "status: pending", 1)), 0o644)
		_ = os.Remove(done)
	}
	u := Record{Time: ledger.UTC(), ID: hit.ID, Card: hit.Card, Target: hit.Target, Claim: hit.Claim, Action: "undo", Reason: "撤回 " + hit.Action, Commit: hit.Commit}
	ledger.Append(ws, inbox.TriageLog, u)
	return *hit, nil
}

// Format 是给人看的一段汇总。
func Format(sum Summary, dryRun bool) string {
	head := "自动分诊"
	if dryRun {
		head += "（预演，没有写入）"
	}
	parts := []string{}
	for _, k := range []string{"create", "draft", "promote", "merge", "supersede", "dispute", "archive", "expire", "dedupe", "hold", "defer", "human"} {
		if n := sum.Count(k); n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", label[k], n))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "没有新的候选")
	}
	line := fmt.Sprintf("%s：%s，花费 $%.4f", head, strings.Join(parts, "、"), sum.CostUSD)
	if sum.Skipped > 0 {
		line += fmt.Sprintf("；%d 条没轮到（到了上限，或者模型连续调用失败），下次再处理", sum.Skipped)
	}
	var human []string
	for _, a := range sum.Actions {
		if a.Action == "human" {
			human = append(human, fmt.Sprintf("  - %s：%s（%s）", a.Item.Target, core.Head(a.Item.Claim, 60), core.Head(a.Reason, 50)))
		}
	}
	if len(human) > 0 {
		line += "\n需要人看的：\n" + strings.Join(human, "\n")
	}
	return line
}
