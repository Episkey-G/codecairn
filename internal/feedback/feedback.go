// Package feedback 记录并修正“知识库没用好”的情况，修正全部自动、可撤回：
//
//	missed      该用没用：提问没命中，Agent 之后自己翻到了条目，或去读了某条知识覆盖的代码
//	wrong       用错条目：提问命中的条目一条都没打开，Agent 自己打开了另一条
//	irrelevant  打开了用不上：模型看会话判断，条目和这次的任务无关
//	incorrect   条目说错：会话里的代码、命令输出或用户纠正和条目矛盾
//	incomplete  条目不全：Agent 为了这件事又查到了条目没写、以后还会用到的事实
//
// 前两类只看路由日志（0 token），由 tune 按这些提问补触发词（evals.md 回放不回退才写）。
// 后三类要模型读会话：每个“会话 × 打开过的条目”只看一次，说错和不全的说法写成候选卡（目标就是那条条目），
// 交给 triage 对照代码核实后并入、替换或标注有出入（各自单独提交、记进条目的修改记录、可撤回）。
// 每个情况和处理结果记在 state/feedback.jsonl，界面体检页显示。
package feedback

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/jev"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/match"
)

// Log 是 state/feedback.jsonl。
const Log = "feedback.jsonl"

// Labels 是各类情况给人看的名字。
var Labels = map[string]string{"missed": "该用没用", "wrong": "用错条目", "irrelevant": "打开了用不上",
	"incorrect": "条目说错", "incomplete": "条目不全", "ok": "用得对"}

// Record 是 feedback.jsonl 的一行。
type Record struct {
	Time      string   `json:"time"`
	Key       string   `json:"key"`
	Type      string   `json:"type"`
	SessionID string   `json:"session_id"`
	Q         string   `json:"q,omitempty"`
	Entry     string   `json:"entry"`
	How       string   `json:"how,omitempty"`
	Hinted    []string `json:"hinted,omitempty"`
	Claims    []string `json:"claims,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Card      string   `json:"card,omitempty"`
	CostUSD   float64  `json:"cost_usd,omitempty"`
}

// Load 读全部记录（按时间）。
func Load(ws *core.Workspace) []Record {
	var out []Record
	f, err := os.Open(ws.State(Log))
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Key != "" {
			out = append(out, r)
		}
	}
	return out
}

func keys(rs []Record) map[string]bool {
	out := map[string]bool{}
	for _, r := range rs {
		out[r.Key] = true
	}
	return out
}

// Sync 把路由日志里新出现的“该用没用”“用错条目”记进 feedback.jsonl，返回新记的条数。0 token。
func Sync(ws *core.Workspace) int {
	records := Load(ws)
	refreshRanking(ws, records)
	seen := keys(records)
	n := 0
	for _, c := range gaps.Cases(gaps.Load(ws), time.Time{}) {
		k := c.Key()
		if seen[k] {
			continue
		}
		seen[k] = true
		ledger.Append(ws, Log, Record{Time: c.Time, Key: k, Type: c.Type, SessionID: c.SessionID, Q: c.Q, Entry: c.Entry, How: c.How, Hinted: c.Hinted})
		n++
	}
	return n
}

// Asker 调一次模型，返回结果和花费。
type Asker func(system, prompt string, schema map[string]any) (map[string]any, float64)

const reviewSys = `你在检查一次编码会话里，知识库的一条条目用得好不好。给你条目全文和会话记录（【用户】【助手】【工具】）。判断：
- ok：条目说的和会话里实际看到的一致，也够用；
- incorrect：会话里有明确证据说明条目有说法是错的（代码、命令输出、用户纠正和条目矛盾）。items 写正确的说法；
- incomplete：条目说的对，但为了完成这件事，Agent 又查到了条目没写、和条目主题直接相关、以后还会用到的事实。items 写这些事实；
- irrelevant：条目和这次的任务无关（被提示或打开了，但用不上）。
items 里 claim 写成可以直接放进条目的一句话，evidence 写会话里的依据（命令、文件路径、输出或用户原话，尽量原文）。
会话照着条目做、结果和条目一致，不等于条目对：后面用户纠正或补充了（指出条目没写的字段、数据来源、新上线的改动等），按用户的说法判 incorrect 或 incomplete。
只写会话里有明确依据的，不要猜；只和这次任务有关的细节（具体单号、临时文件、某次的数字）不要写。最多 3 条。
拿不准就答 ok。reason 用中文写一句。只输出 JSON。`

var reviewSchema = map[string]any{"type": "object", "properties": map[string]any{
	"verdict": map[string]any{"type": "string", "enum": []string{"ok", "incorrect", "incomplete", "irrelevant"}},
	"items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
		"claim": map[string]any{"type": "string"}, "evidence": map[string]any{"type": "string"}}, "required": []string{"claim", "evidence"}}},
	"reason": map[string]any{"type": "string"}}, "required": []string{"verdict", "reason"}}

type capture struct {
	Time, SessionID, TranscriptPath string
}

func captures(ws *core.Workspace) map[string]capture {
	out := map[string]capture{}
	f, err := os.Open(ws.State("capture.jsonl"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var c struct {
			Time           string `json:"time"`
			SessionID      string `json:"session_id"`
			TranscriptPath string `json:"transcript_path"`
		}
		if json.Unmarshal(sc.Bytes(), &c) == nil && c.SessionID != "" && c.TranscriptPath != "" {
			out[c.SessionID] = capture{c.Time, c.SessionID, c.TranscriptPath}
		}
	}
	return out
}

// Pair 是一次待复核的打开记录或被用户纠正的单条提示。
type Pair struct {
	SessionID, Entry, Transcript, Q string
	from, end                       time.Time
}

func reviewKey(sid, id string) string { return "review\x00" + sid + "\x00" + id }

// QuietFor 是会话最后一次 Stop 之后要安静多久才审。Stop 每轮都记，不是会话结束；
// 刚答完一轮就审，后面几轮里用户的纠正就看不到了。
const QuietFor = 30 * time.Minute

// lastReviews 是每个“会话 × 条目”最近一次审的时间。
func lastReviews(rs []Record) map[string]time.Time {
	out := map[string]time.Time{}
	for _, r := range rs {
		if !strings.HasPrefix(r.Key, "review\x00") {
			continue
		}
		if t, err := time.Parse(time.RFC3339, r.Time); err == nil && t.After(out[r.Key]) {
			out[r.Key] = t
		}
	}
	return out
}

// Pending 是要审的“会话 × 打开过的条目”：会话已经安静了 QuietFor（最后一次 Stop 之后没有新的），
// 最后一次打开在那之前；没审过，或者审过之后会话又继续了（可能有用户纠正），都要审。新的在前。
func Pending(ws *core.Workspace, since time.Time) []Pair {
	reviewed := lastReviews(Load(ws))
	now := time.Now()
	caps := captures(ws)
	recs := gaps.Load(ws)
	lastQ := map[string]string{} // 会话 → 打开之前最近的提问
	type k struct{ sid, id string }
	opened := map[k]time.Time{}
	q := map[k]string{}
	for _, r := range recs {
		if r.Event == "prompt" && r.Q != "" {
			lastQ[r.SessionID] = r.Q
		}
		if r.Event != "open" || r.T.Before(since) {
			continue
		}
		for _, id := range r.IDs {
			kk := k{r.SessionID, id}
			if r.T.After(opened[kk]) {
				opened[kk] = r.T
				q[kk] = lastQ[r.SessionID]
			}
		}
	}
	var out []Pair
	var times []time.Time
	for kk, t := range opened {
		c, ok := caps[kk.sid]
		if !ok {
			continue
		}
		ct, err := time.Parse(time.RFC3339, c.Time)
		if err != nil || ct.Before(t) || now.Sub(ct) < QuietFor || !core.IsFile(c.TranscriptPath) {
			continue
		}
		if rt, done := reviewed[reviewKey(kk.sid, kk.id)]; done && !ct.After(rt) {
			continue
		}
		out = append(out, Pair{SessionID: kk.sid, Entry: kk.id, Transcript: c.TranscriptPath, Q: q[kk]})
		times = append(times, t)
	}
	if ws.Settings.Route.LogPrompts != "off" {
		latest := map[k]turn{}
		for _, h := range singleHints(recs, caps, since) {
			key := k{h.q.Session, h.entry}
			if h.correction.IsZero() || !h.end.After(h.correction) || !h.correction.After(reviewed[reviewKey(key.sid, key.id)]) {
				continue
			}
			if h.correction.After(latest[key].correction) {
				latest[key] = h
			}
		}
		for key, h := range latest {
			if _, ok := opened[key]; ok {
				continue
			}
			out = append(out, Pair{SessionID: key.sid, Entry: key.id, Transcript: caps[key.sid].TranscriptPath, Q: core.Head(h.q.Full, 200), from: h.q.Time, end: h.end})
			times = append(times, h.correction)
		}
	}
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return times[idx[a]].After(times[idx[b]]) })
	sorted := make([]Pair, len(out))
	for i, j := range idx {
		sorted[i] = out[j]
	}
	return sorted
}

// Summary 是一次运行的结果。
type Summary struct {
	Synced, Reviewed, Cards int
	ByType                  map[string]int
	CostUSD                 float64
}

func (s Summary) String() string {
	var parts []string
	for _, t := range []string{"incorrect", "incomplete", "irrelevant", "ok"} {
		if n := s.ByType[t]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", Labels[t], n))
		}
	}
	msg := fmt.Sprintf("使用反馈：新记 %d 个该用没用 / 用错条目，看了 %d 次条目使用", s.Synced, s.Reviewed)
	if len(parts) > 0 {
		msg += "（" + strings.Join(parts, "，") + "）"
	}
	if s.Cards > 0 {
		msg += fmt.Sprintf("，%d 张候选卡交给分诊核实后写进条目", s.Cards)
	}
	if s.CostUSD > 0 {
		msg += fmt.Sprintf("，$%.4f", s.CostUSD)
	}
	return msg
}

// Run 先 Sync（0 token），再最多看 max 次条目使用（调模型）。dryRun 时不写文件。
func Run(ws *core.Workspace, store *core.Store, ask Asker, max int, dryRun bool, out func(string)) (Summary, error) {
	sum := Summary{ByType: map[string]int{}}
	if !dryRun {
		sum.Synced = Sync(ws)
		defer func() {
			if sum.Reviewed > 0 {
				refreshRanking(ws, Load(ws))
			}
		}()
	}
	if ask == nil || max <= 0 {
		return sum, nil
	}
	pend := Pending(ws, time.Now().AddDate(0, 0, -30))
	if len(pend) > max {
		pend = pend[:max]
	}
	d := distill.New(ws, store, nil)
	cfg := ws.Settings.Distill
	for _, p := range pend {
		if b := cfg.MonthlyBudgetUSD; b > 0 && cfg.OnBudgetExceeded != "warn" && distill.MonthSpent(ws, time.Now()) >= b {
			if out != nil {
				out(fmt.Sprintf("本月沉淀花费到了上限 $%.2f，使用反馈先不看", b))
			}
			break
		}
		e, err := store.Find(p.Entry)
		if err != nil {
			continue
		}
		entry := core.Head("# "+e.Title()+"\n"+strings.TrimSpace(e.Body()), 8000)
		transcript := distill.Redact(distill.TranscriptWindow(p.Transcript, 16000, p.from, p.end))
		if transcript == "" {
			continue
		}
		prompt := fmt.Sprintf("条目 %s：\n%s\n----\n会话记录（最后一部分）：\n%s", e.ID, entry, transcript)
		if p.Q != "" {
			prompt = "用户当时问的：" + distill.Redact(p.Q) + "\n\n" + prompt
		}
		// 初筛仅使用问题和速览，不向决策接口发送会话记录。
		var res map[string]any
		var cost float64
		var decision jev.Usage
		if !dryRun && p.from.IsZero() && jev.Enabled(ws) && p.Q != "" {
			if gist := core.Gist(e.Body(), 160); gist != "" {
				var scores []float64
				scores, decision = jev.Ask(ws, p.Q, []string{"该知识是否与问题完全无关？仅在任务和对象均不相关时答是。" + e.Title() + " " + gist})
				cost = decision.EstimatedUSD()
				if scores != nil && scores[0] >= 0.98 {
					res = map[string]any{"verdict": "irrelevant", "reason": "Jev 根据问题与速览判断不相关（未核查会话）"}
				}
			}
		}
		if res == nil {
			var reviewCost float64
			res, reviewCost = ask(reviewSys, prompt, reviewSchema)
			cost += reviewCost
		}
		sum.CostUSD += cost
		if res == nil {
			if out != nil {
				out(fmt.Sprintf("%s × %s：模型调用失败，下次再看", core.Head(p.SessionID, 8), e.ID))
			}
			continue
		}
		sum.Reviewed++
		verdict, _ := res["verdict"].(string)
		if Labels[verdict] == "" {
			verdict = "ok"
		}
		reason := distill.Redact(str(res, "reason"))
		rec := Record{Time: ledger.UTC(), Key: reviewKey(p.SessionID, e.ID), Type: verdict, SessionID: p.SessionID, Q: p.Q, Entry: e.ID, Reason: reason, CostUSD: cost}
		var items []distill.Item
		if verdict == "incorrect" || verdict == "incomplete" {
			list, _ := res["items"].([]any)
			for i, x := range list {
				m, _ := x.(map[string]any)
				claim := strings.TrimSpace(distill.Redact(str(m, "claim")))
				evidence := strings.TrimSpace(distill.Redact(str(m, "evidence")))
				if claim == "" || evidence == "" || i >= 3 {
					continue
				}
				duplicate := false
				for _, prior := range rec.Claims {
					if distill.SameClaim(claim, prior) {
						duplicate = true
						break
					}
				}
				if duplicate {
					continue
				}
				v := "new"
				if verdict == "incorrect" {
					v = "conflict"
				}
				items = append(items, distill.Item{Claim: claim, Evidence: evidence, Target: e.ID,
					Confidence: "medium", Verdict: v, Note: "使用反馈（" + Labels[verdict] + "）：" + reason})
				rec.Claims = append(rec.Claims, claim)
			}
		}
		sum.ByType[verdict]++
		if out != nil {
			out(fmt.Sprintf("%s × %s → %s：%s", core.Head(p.SessionID, 8), e.ID, Labels[verdict], core.Head(reason, 100)))
		}
		if dryRun {
			continue
		}
		if len(items) > 0 {
			src := distill.Source{Kind: "feedback", Key: p.SessionID, Label: fmt.Sprintf("使用反馈：会话 %s 用了 %s", core.Head(p.SessionID, 8), e.ID)}
			path, err := d.WriteCard(src, items)
			if err != nil {
				return sum, err
			}
			rec.Card = filepath.Base(path)
			sum.Cards++
		}
		ledger.Append(ws, Log, rec)
		ledger.Append(ws, "distill-log.jsonl", map[string]any{"time": ledger.UTC(), "source": "使用反馈 " + e.ID, "model": ws.Settings.Distill.Model,
			"items": len(items), "cost_usd": cost, "jev": decision})
	}
	return sum, nil
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// Outcome 是一条记录现在的处理结果，给人看的一句话。
func Outcome(ws *core.Workspace, r Record, route *index.Route, triage map[string][]string) string {
	text, _ := Status(ws, r, route, triage)
	return text
}

// Status 和 Outcome 一样，另外给出状态：fixed（已修好或已写入）、pending（等下一步自动处理）、logged（只记录，不修）。
func Status(ws *core.Workspace, r Record, route *index.Route, triage map[string][]string) (string, string) {
	switch r.Type {
	case "missed", "wrong":
		cfg := ws.Settings.Route
		if route != nil {
			for _, h := range match.FindText(route.Entries, r.Q, cfg.TopK, cfg.MinScore, cfg.RelToTop) {
				if h.Entry.ID == r.Entry {
					return "已修好：这句话现在能路由到它", "fixed"
				}
			}
		}
		if gaps.Holdout(r.Q) {
			return "这句留作评测题，不拿来补触发词", "logged"
		}
		return "等补触发词：至少 2 个会话这样问过，且 evals.md 回放不回退时自动补", "pending"
	case "incorrect", "incomplete":
		if r.Card == "" {
			return "没有能写进条目的说法", "logged"
		}
		if acts := triage[r.Card]; len(acts) > 0 {
			// 分诊做了决定就算处理完：写进条目的是 fixed；搁置、过期、重复这类判断为不用写的是 logged；
			// 只有交给人（或认不出的动作）还等着人看，算 pending。
			state, open := "logged", false
			for _, a := range acts {
				switch {
				case containsAny(a, "已并入", "已替换原句", "标注有出入", "新建", "归档"):
					state = "fixed"
				case !containsAny(a, "搁置", "过期", "重复"):
					open = true
				}
			}
			if open && state != "fixed" {
				state = "pending"
			}
			return "分诊：" + strings.Join(acts, "、"), state
		}
		if core.IsFile(filepath.Join(inbox.CardsDir(ws), r.Card)) {
			return "等分诊对照代码核实（候选卡 " + r.Card + "）", "pending"
		}
		return "候选卡已处理", "fixed"
	case "irrelevant":
		return "同一问法在两个会话被判无关后，有其他候选时降低优先级", "logged"
	}
	return "", "logged"
}

func containsAny(s string, subs ...string) bool {
	for _, w := range subs {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// TriageByCard 读 triage-log：候选卡 → 各条的处理（中文）。
func TriageByCard(ws *core.Workspace) map[string][]string {
	label := map[string]string{"merge": "已并入", "supersede": "已替换原句", "archive": "代码不支持、已归档", "dispute": "标注有出入",
		"hold": "搁置", "human": "交给人", "expire": "过期", "dedupe": "重复", "create": "新建条目", "draft": "新建草稿"}
	out := map[string][]string{}
	f, err := os.Open(ws.State(inbox.TriageLog))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var r struct {
			Card, Action, Commit string
		}
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Card != "" {
			l := label[r.Action]
			if l == "" {
				l = r.Action
			}
			if r.Commit != "" {
				l += " " + core.Head(r.Commit, 8)
			}
			out[r.Card] = append(out[r.Card], l)
		}
	}
	return out
}

// DistillAsker 用沉淀的模型（distill.model）看会话。
func DistillAsker(ws *core.Workspace, store *core.Store) Asker {
	d := distill.New(ws, store, nil)
	return func(system, prompt string, schema map[string]any) (map[string]any, float64) {
		res, u := d.Ask(system, prompt, schema)
		return res, u.CostUSD
	}
}

// Recent 是 since（UTC 时间戳字符串）之后的记录，新的在前。
//
// 按现在的口径重新筛一遍以前记下的：路由日志里已经不算的“该用没用”“用错条目”（比如本会话早就提示过、
// Agent 从目录里挑中的），以及维护会话（在知识库目录里改条目）里的复核结果，都不再列出。
func Recent(ws *core.Workspace, since string) []Record {
	all := Load(ws)
	recs := gaps.Load(ws)
	cases, sessions := map[string]bool{}, map[string]bool{}
	for _, c := range gaps.Cases(recs, time.Time{}) {
		cases[c.Key()] = true
	}
	for _, r := range recs {
		sessions[r.SessionID] = true
	}
	var out []Record
	for i := len(all) - 1; i >= 0; i-- {
		r := all[i]
		if r.Time < since {
			continue
		}
		switch {
		case r.Type == "missed" || r.Type == "wrong":
			if !cases[r.Key] {
				continue
			}
		case r.SessionID != "" && !sessions[r.SessionID]:
			continue
		}
		out = append(out, r)
	}
	return out
}
