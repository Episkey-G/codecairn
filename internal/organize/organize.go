// Package organize 是每天的整理（借鉴 Knowledge Wiki 和 dreaming 最后那一步）：
//
//	包首页   按业务领域分组、每组 1–3 个先看的条目，写在 packs/<包>/OVERVIEW.md，界面分类页顶部显示
//	当前结论 正文很长的条目，在速览后面写一节 30 行以内的当前结论；只留正文里原样出现过的具体值
//	重复     体检里锚定同一处代码的条目对，让模型判断：重复或一篇包含另一篇的自动合并（旧 id 留作别名），
//	         说法矛盾的记下来，交给人（周摘要和体检页列出）
//
// 每样东西都先比对输入有没有变（state/organize.json 记摘要）：没变不调模型。写入的每一样单独提交，git revert 撤回。
package organize

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/lint"
	"github.com/Episkey-G/codecairn/internal/rename"
)

// Asker 调一次模型：返回按 schema 的 JSON 和花费。
type Asker func(system, prompt string, schema map[string]any) (map[string]any, float64)

// Organizer 跑一次整理。
type Organizer struct {
	WS         *core.Workspace
	Store      *core.Store
	Ask, Judge Asker
	Now        func() time.Time
	// Observe 只判断、记结果，不写文件
	Observe bool
}

// New 按 organize.model / judge_model（空时用 distill 的）建模型。
func New(ws *core.Workspace, store *core.Store) (*Organizer, error) {
	cfg := ws.Settings.Organize
	model := firstNonEmpty(cfg.Model, ws.Settings.Distill.Model)
	judge := firstNonEmpty(cfg.JudgeModel, ws.Settings.Distill.JudgeModel, model)
	ask, err := asker(ws, model)
	if err != nil {
		return nil, err
	}
	o := &Organizer{WS: ws, Store: store, Ask: ask, Judge: ask, Now: time.Now}
	if judge != model {
		if o.Judge, err = asker(ws, judge); err != nil {
			return nil, err
		}
	}
	return o, nil
}

func asker(ws *core.Workspace, name string) (Asker, error) {
	a, err := distill.Model(ws, name)
	if err != nil {
		return nil, err
	}
	return func(system, prompt string, schema map[string]any) (map[string]any, float64) {
		r, u := a(system, prompt, schema)
		return r, u.CostUSD
	}, nil
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// Conflict 是两条条目之间模型判断为矛盾、要人看的说法。
type Conflict struct {
	A     string `json:"a"`
	B     string `json:"b"`
	Note  string `json:"note"`
	Since string `json:"since"`
}

// State 是 state/organize.json：各样东西上次整理时的输入摘要，以及还没解决的矛盾。
type State struct {
	Overviews map[string]string    `json:"overviews"` // 包 → 条目清单摘要
	Summaries map[string]string    `json:"summaries"` // 条目 → 正文摘要（不含当前结论）
	Pairs     map[string]PairState `json:"pairs"`     // "a|b" → 判断结果
}

// PairState 是一对条目上次的判断。
type PairState struct {
	Hash    string `json:"hash"`
	Verdict string `json:"verdict"` // duplicate | subset | related | contradictory
	Note    string `json:"note,omitempty"`
	Time    string `json:"time"`
	Merged  string `json:"merged,omitempty"` // 合并提交
	Blocked string `json:"blocked,omitempty"`
}

const stateFile = "organize.json"

// LogFile 是 state 下整理做过的事，一件一行（网页“AI 最近做了什么”读它）。
const LogFile = "organize-log.jsonl"

func (o *Organizer) record(action, target, text, commit string) {
	if o.Observe {
		return
	}
	ledger.Append(o.WS, LogFile, map[string]any{"time": o.Now().UTC().Format(time.RFC3339), "action": action,
		"target": target, "claim": text, "commit": commit})
}

// LoadState 读整理状态。
func LoadState(ws *core.Workspace) *State {
	s := &State{}
	if b, err := os.ReadFile(ws.State(stateFile)); err == nil {
		_ = json.Unmarshal(b, s)
	}
	if s.Overviews == nil {
		s.Overviews = map[string]string{}
	}
	if s.Summaries == nil {
		s.Summaries = map[string]string{}
	}
	if s.Pairs == nil {
		s.Pairs = map[string]PairState{}
	}
	return s
}

func (o *Organizer) save(s *State) {
	_ = os.MkdirAll(o.WS.StateDir(), 0o755)
	if b, err := json.MarshalIndent(s, "", "  "); err == nil {
		_ = os.WriteFile(o.WS.State(stateFile), append(b, '\n'), 0o644)
	}
}

// Conflicts 是现在还没解决的条目间矛盾（两条都还在、内容没再变过）。
func Conflicts(ws *core.Workspace) []Conflict {
	s := LoadState(ws)
	var out []Conflict
	for k, p := range s.Pairs {
		if p.Verdict != "contradictory" {
			continue
		}
		ab := strings.SplitN(k, "|", 2)
		if len(ab) != 2 {
			continue
		}
		out = append(out, Conflict{A: ab[0], B: ab[1], Note: p.Note, Since: p.Time})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since < out[j].Since })
	return out
}

// Summary 是一次整理的结果。
type Summary struct {
	Overviews, Summaries, Merged, Judged, Contradictions int
	Cost                                                 float64
	Notes                                                []string
}

func (s Summary) String() string {
	var parts []string
	for _, x := range []struct {
		n int
		f string
	}{{s.Overviews, "更新首页 %d 个包"}, {s.Summaries, "写当前结论 %d 条"}, {s.Merged, "合并重复 %d 对"}, {s.Contradictions, "发现矛盾 %d 对"}} {
		if x.n > 0 {
			parts = append(parts, fmt.Sprintf(x.f, x.n))
		}
	}
	if len(parts) == 0 {
		return fmt.Sprintf("organize：没有要整理的（判断了 %d 对疑似重复）", s.Judged)
	}
	return fmt.Sprintf("organize：%s（$%.3f）", strings.Join(parts, "、"), s.Cost)
}

// Run 整理一遍。
func (o *Organizer) Run(out func(string)) (Summary, error) {
	var sum Summary
	st := LoadState(o.WS)
	defer o.save(st)
	if err := o.dedupe(st, &sum, out); err != nil {
		return sum, err
	}
	entries, err := o.Store.Entries("", false)
	if err != nil {
		return sum, err
	}
	o.summaries(entries, st, &sum, out)
	o.overviews(st, &sum, out)
	return sum, nil
}

func hashOf(parts ...string) string {
	h := sha1.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// clean 是文件在 git 里没有未提交的改动（不是 git 仓库时算干净）。
func (o *Organizer) clean(paths ...string) bool {
	root := o.WS.Root
	if !gitx.IsRepo(root) || gitx.TopLevel(root) == "" {
		return true
	}
	args := append([]string{"status", "--porcelain", "--"}, paths...)
	return strings.TrimSpace(gitx.Run(root, args...).Stdout) == ""
}

// logPath 是 log.md；没开时为空。
func (o *Organizer) logPath() string {
	if lf := o.WS.Settings.LogFile; lf != "" && lf != "-" {
		return o.WS.Path(lf)
	}
	return ""
}

// commit 只提交给出的文件；withLog 时带上 log.md（调用方在写之前确认过 log.md 没有别人没提交的改动）。
func (o *Organizer) commit(msg string, withLog bool, paths ...string) string {
	root := o.WS.Root
	if !gitx.IsRepo(root) || gitx.TopLevel(root) == "" {
		return ""
	}
	if lp := o.logPath(); withLog && lp != "" && core.IsFile(lp) {
		paths = append(paths, lp)
	}
	add := append([]string{"add", "-A", "--"}, paths...)
	commit := append([]string{"commit", "-q", "--no-verify", "-m", msg, "--"}, paths...)
	if gitx.Run(root, add...).OK() && gitx.Run(root, commit...).OK() {
		return strings.TrimSpace(gitx.Run(root, "rev-parse", "--short=12", "HEAD").Stdout)
	}
	return ""
}

// ---------- 包首页 ----------

const overviewSys = `你在给一个知识包写“从哪看起”的首页，给第一次来的人浏览用，不是目录。按业务领域分 3–6 组（组名用业务说法，不用“坑”“改法”这类类别），
只建至少有 2 个条目真属于它的组，凑不出来就少分几组；每组列 1–3 个最该先看的条目（用给定的 id，不要编），一共不超过 %d 个，优先列被问得多、覆盖面广的基础条目。
每个写一句它回答什么问题（≤40 字），只根据给出的标题、速览和问法写，不要猜。只输出 JSON。`

var overviewSchema = map[string]any{"type": "object", "properties": map[string]any{"areas": map[string]any{"type": "array", "items": map[string]any{
	"type": "object", "properties": map[string]any{
		"name": map[string]any{"type": "string"},
		"entries": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
			"id": map[string]any{"type": "string"}, "answers": map[string]any{"type": "string"}}, "required": []string{"id", "answers"}}}},
	"required": []string{"name", "entries"}}}}, "required": []string{"areas"}}

// OverviewName 是包首页的文件名。
const OverviewName = "OVERVIEW.md"

func (o *Organizer) overviews(st *State, sum *Summary, out func(string)) {
	for _, pack := range o.Store.PackDirs(false) {
		es, err := o.Store.Entries(pack, false)
		if err != nil || len(es) < 4 { // 条目太少不用首页
			continue
		}
		var lines []string
		ids := map[string]*core.Entry{}
		for _, e := range es {
			ids[e.ID] = e
			asks := core.AsList(e.Get("asks"))
			if len(asks) > 3 {
				asks = asks[:3]
			}
			lines = append(lines, fmt.Sprintf("- %s｜%s｜%s｜%s｜%s", e.ID, firstNonEmpty(e.S("name"), e.Title()), e.Title(), core.Head(gist(e), 160), strings.Join(asks, "；")))
		}
		sort.Strings(lines)
		h := hashOf(lines...)
		path := filepath.Join(o.WS.PacksDir(), pack, OverviewName)
		if st.Overviews[pack] == h && core.IsFile(path) {
			continue
		}
		if !o.clean(path) {
			sum.Notes = append(sum.Notes, pack+" 的首页有没提交的改动，没重写")
			continue
		}
		limit := max(6, len(es)/3)
		raw, cost := o.Ask(fmt.Sprintf(overviewSys, limit), "知识包："+pack+"\n条目（id｜短名｜标题｜速览｜常见问法）：\n"+strings.Join(lines, "\n"), overviewSchema)
		sum.Cost += cost
		body := renderOverview(pack, raw, ids, limit)
		st.Overviews[pack] = h // 写不出来也记下：条目没变就不再试
		if body == "" {
			continue
		}
		if o.Observe {
			sum.Overviews++
			continue
		}
		text := fmt.Sprintf("---\ngenerated_by: codecairn organize\ngenerated_at: %s\n---\n\n%s", o.Now().Format("2006-01-02"), body)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			continue
		}
		sum.Overviews++
		c := o.commit("codecairn organize: 更新 "+pack+" 首页", false, path)
		out(fmt.Sprintf("organize：%s 首页 %s", pack, c))
		o.record("overview", pack, "按业务领域重写了“从哪看起”", c)
	}
}

// gist 是条目的速览一句（没有时用 title）。
func gist(e *core.Entry) string {
	for _, l := range strings.Split(e.Body(), "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "> **速览**") {
			return strings.TrimSpace(strings.TrimLeft(strings.TrimPrefix(t, "> **速览**"), "：: "))
		}
	}
	return e.Title()
}

func renderOverview(pack string, raw map[string]any, ids map[string]*core.Entry, limit int) string {
	areas, _ := raw["areas"].([]any)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s：从哪看起\n\n每天自动整理；改这里没用，改条目本身。\n", pack)
	n, total := 0, 0
	seen := map[string]bool{}
	for _, a := range areas {
		am, _ := a.(map[string]any)
		name := strings.TrimSpace(str(am["name"]))
		items, _ := am["entries"].([]any)
		var rows []string
		for _, it := range items {
			im, _ := it.(map[string]any)
			id := strings.TrimSpace(str(im["id"]))
			if ids[id] == nil || seen[id] || len(rows) >= 3 || total >= limit {
				continue
			}
			seen[id] = true
			total++
			rows = append(rows, fmt.Sprintf("- [`%s`](references/%s.md)：%s", id, id, core.Head(strings.TrimSpace(str(im["answers"])), 60)))
		}
		if name == "" || len(rows) == 0 { // 一组都没列上（id 编的、超了总数）就不要这组
			continue
		}
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", name, strings.Join(rows, "\n"))
		n++
	}
	if n == 0 {
		return ""
	}
	return b.String()
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// ---------- 当前结论 ----------

// SummaryHeading 是当前结论一节的标题；summaryMark 标明这一节是整理自动写的（人写的不动）。
const (
	SummaryHeading = "## 当前结论"
	summaryMark    = "<!-- codecairn organize：按正文自动生成，正文改了会重写；改正文，不要改这里 -->"
)

const summarySys = `你在给一篇很长的知识条目写“当前结论”：读的人先看这一节，大部分问题能直接答，细节再往下翻。
要求：最多 30 行，每行一句或两句；最常用的结论和现在的值放最前面；正文里的关键具体值（URL、IP、端口、命令、环境变量、配置键、表名、ID、流水线名）
尽量都出现在某一行里，并逐字照抄，不改写；正文里带条件、“待复核”“未核实”“可能”的说法，保留条件和这些字样，不要写成确定结论；
正文里标了有出入、矛盾或“某日前为”的旧值，各写一行说明；最后一行写“其余小节：”加正文里其他二级标题。只根据正文，不要补充正文没有的内容。只输出 JSON。`

var summarySchema = map[string]any{"type": "object", "properties": map[string]any{
	"lines": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "required": []string{"lines"}}

// StripSummary 去掉正文里整理自动写的当前结论一节（标题、标记和后面的列表行），返回剩下的正文。
func StripSummary(body string) string {
	lines := strings.Split(body, "\n")
	for i := 0; i+2 < len(lines); i++ {
		if lines[i] != SummaryHeading || lines[i+1] != "" || lines[i+2] != summaryMark {
			continue
		}
		j := i + 3
		for j < len(lines) && (strings.TrimSpace(lines[j]) == "" || strings.HasPrefix(lines[j], "- ")) {
			j++
		}
		head := strings.TrimRight(strings.Join(lines[:i], "\n"), "\n")
		tail := strings.Join(lines[j:], "\n")
		if head == "" {
			return tail
		}
		if tail == "" {
			return head + "\n"
		}
		return head + "\n\n" + tail
	}
	return body
}

func (o *Organizer) summaries(entries []*core.Entry, st *State, sum *Summary, out func(string)) {
	limit := o.WS.Settings.Organize.SummaryChars
	if limit <= 0 {
		return
	}
	for _, e := range entries {
		data, err := os.ReadFile(e.Path)
		if err != nil {
			continue
		}
		text := string(data)
		fm := len(text) - len(core.BodyOf(text))
		body := text[fm:]
		bare := StripSummary(body)
		if utf8.RuneCountInString(bare) <= limit {
			continue
		}
		if strings.Contains(bare, SummaryHeading) { // 人自己写了当前结论：不动
			continue
		}
		h := hashOf(bare)
		if st.Summaries[e.ID] == h {
			continue
		}
		if !o.clean(e.Path) {
			sum.Notes = append(sum.Notes, e.ID+" 有没提交的改动，这次没写当前结论")
			continue
		}
		settled, disputed := withoutDisputes(bare)
		raw, cost := o.Ask(summarySys, "条目 "+e.ID+" 正文：\n"+core.Head(settled, 60000), summarySchema)
		sum.Cost += cost
		lines := keepGrounded(raw, bare)
		if disputed && len(lines) > 0 {
			lines = append(lines[:min(len(lines), 29)], "- 有些说法和别的来源有出入、还待复核，见“有出入”一节；那里的说法不算结论")
		}
		st.Summaries[e.ID] = h // 写不出来也记下：正文没变就不再试
		if len(lines) < 3 {
			continue
		}
		if o.Observe {
			sum.Summaries++
			continue
		}
		section := SummaryHeading + "\n\n" + summaryMark + "\n\n" + strings.Join(lines, "\n") + "\n"
		next := text[:fm] + insertAfterGist(bare, section)
		if err := os.WriteFile(e.Path, []byte(next), 0o644); err != nil {
			continue
		}
		sum.Summaries++
		withLog := o.clean(o.logPath())
		ledger.Journal(o.WS, "", "organize-summary", e.ID, "agent", fmt.Sprintf("按正文写当前结论（%d 行）", len(lines)))
		c := o.commit("codecairn organize: "+e.ID+" 当前结论", withLog, e.Path)
		out(fmt.Sprintf("organize：%s 当前结论 %s", e.ID, c))
		o.record("summary", e.ID, fmt.Sprintf("正文 %d 字，在开头写了 %d 行当前结论", utf8.RuneCountInString(bare), len(lines)), c)
	}
}

// withoutDisputes 去掉标题带“有出入”的小节（分诊记下的、还没定的另一种说法），不让当前结论把它们写成定论。
func withoutDisputes(body string) (string, bool) {
	var out []string
	skip, found := false, false
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "# ") {
			skip = strings.Contains(l, "有出入")
			found = found || skip
		}
		if !skip {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n"), found
}

// keepGrounded 只留具体值都在正文里原样出现过的行，最多 30 行，统一成列表项。
func keepGrounded(raw map[string]any, body string) []string {
	items, _ := raw["lines"].([]any)
	var out []string
	for _, it := range items {
		l := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(str(it)), "-*• "))
		if l == "" || strings.Contains(l, "\n") {
			continue
		}
		if len(core.MissingConcrete(body, l)) > 0 {
			continue
		}
		out = append(out, "- "+l)
		if len(out) >= 30 {
			break
		}
	}
	return out
}

// insertAfterGist 把一节插在开头的一级标题和速览（引用块）后面；都没有时插在正文最前面。
func insertAfterGist(body, section string) string {
	lines := strings.Split(body, "\n")
	skipBlank := func(i int) int {
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
		return i
	}
	at := 0
	i := skipBlank(0)
	if i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "# ") {
		i++
		at = i
		i = skipBlank(i)
	}
	if i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
		for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
			i++
		}
		at = i
	}
	head := strings.TrimRight(strings.Join(lines[:at], "\n"), "\n")
	tail := strings.TrimLeft(strings.Join(lines[at:], "\n"), "\n")
	if head == "" {
		return section + "\n" + tail
	}
	return head + "\n\n" + section + "\n" + tail
}

// ---------- 重复和矛盾 ----------

const judgeSys = `你在比较知识库里锚定同一处代码的两篇条目 A 和 B，判断它们的关系：
- duplicate：讲的是同一件事，应该合成一篇；
- subset：一篇的内容另一篇基本都有（survivor 填内容更全的那篇）；
- related：相关但各讲各的，应该分开；
- contradictory：对同一件事说法互相矛盾（note 里分别引用 A、B 的原句，各 ≤80 字）。
拿不准就答 related。duplicate 和 subset 时 survivor 填应保留的那篇的 id。只输出 JSON。`

var judgeSchema = map[string]any{"type": "object", "properties": map[string]any{
	"verdict":  map[string]any{"type": "string", "enum": []string{"duplicate", "subset", "related", "contradictory"}},
	"survivor": map[string]any{"type": "string"},
	"note":     map[string]any{"type": "string"},
}, "required": []string{"verdict"}}

func pairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "|" + b
}

func (o *Organizer) dedupe(st *State, sum *Summary, out func(string)) error {
	cfg := o.WS.Settings.Organize
	entries, err := o.Store.Entries("", false)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, e := range entries {
		live[e.ID] = true
	}
	for k := range st.Pairs { // 有一条已经不在了（合并、删除、改名）：记录作废
		ab := strings.SplitN(k, "|", 2)
		if len(ab) != 2 || !live[ab[0]] || !live[ab[1]] {
			delete(st.Pairs, k)
		}
	}
	gone := map[string]bool{}
	judged, merged := 0, 0
	for _, p := range lint.Pairs(entries) {
		if gone[p.A.ID] || gone[p.B.ID] {
			continue
		}
		ta, tb := readText(p.A.Path), readText(p.B.Path)
		key := pairKey(p.A.ID, p.B.ID)
		h := hashOf(StripSummary(core.BodyOf(ta)), StripSummary(core.BodyOf(tb)), ta[:len(ta)-len(core.BodyOf(ta))], tb[:len(tb)-len(core.BodyOf(tb))])
		prev, seen := st.Pairs[key]
		if seen && prev.Hash == h && prev.Verdict != "duplicate" && prev.Verdict != "subset" {
			continue
		}
		if seen && prev.Hash == h && prev.Blocked != "" {
			continue
		}
		var verdict, survivor, note string
		if seen && prev.Hash == h {
			verdict, survivor = prev.Verdict, ""
		}
		if verdict == "" {
			if cfg.MaxPairs > 0 && judged >= cfg.MaxPairs {
				break
			}
			judged++
			raw, cost := o.Judge(judgeSys, fmt.Sprintf("A = %s：\n%s\n\n----\nB = %s：\n%s", p.A.ID, core.Head(ta, 20000), p.B.ID, core.Head(tb, 20000)), judgeSchema)
			sum.Cost += cost
			verdict, survivor, note = str(raw["verdict"]), strings.TrimSpace(str(raw["survivor"])), strings.TrimSpace(str(raw["note"]))
			if verdict == "" {
				continue
			}
		}
		ps := PairState{Hash: h, Verdict: verdict, Note: note, Time: o.Now().Format(time.RFC3339)}
		if verdict == "contradictory" {
			sum.Contradictions++
			out(fmt.Sprintf("organize：%s 和 %s 说法矛盾：%s", p.A.ID, p.B.ID, core.Head(note, 160)))
			o.record("contradiction", p.A.ID, "和 "+p.B.ID+" 说法矛盾："+core.Head(note, 160), "")
		}
		if verdict == "duplicate" || verdict == "subset" {
			keep, drop := p.A, p.B
			if survivor == p.B.ID || (survivor == "" && len(tb) > len(ta)) {
				keep, drop = p.B, p.A
			}
			switch {
			case o.Observe:
				ps.Blocked = "观察档，没合并"
			case cfg.MaxMerges > 0 && merged >= cfg.MaxMerges:
				delete(st.Pairs, key) // 今天合并够数了：不记结果，下次再判断
				continue
			default:
				if why := blocker(keep, drop); why != "" {
					ps.Blocked = why
					out("organize：" + why)
					break
				}
				text := MergeText(readText(keep.Path), readText(drop.Path), drop, o.Now().Format("2006-01-02"))
				res, err := rename.Merge(o.WS, o.Store, drop, keep, text, fmt.Sprintf("模型判断为 %s", verdict))
				var busy *rename.BusyError
				if errors.As(err, &busy) { // 过后可能就行：只记判断，不记“没合并”，明天再试
					sum.Notes = append(sum.Notes, fmt.Sprintf("%s 并进 %s 这次没做：%s", drop.ID, keep.ID, busy.Msg))
					break
				}
				if err != nil {
					ps.Blocked = err.Error()
					out(fmt.Sprintf("organize：%s 并进 %s 没成：%v", drop.ID, keep.ID, err))
					break
				}
				merged++
				sum.Merged++
				gone[drop.ID] = true
				ps.Merged = res.Commit
				out(fmt.Sprintf("organize：%s 并进 %s %s", drop.ID, keep.ID, res.Commit))
				o.record("merge-entry", keep.ID, drop.ID+" 和它重复，并了进来（旧 id 留作别名）", res.Commit)
			}
		}
		st.Pairs[key] = ps
	}
	sum.Judged = judged
	return nil
}

func readText(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// blocker 是不能自动合并的原因：被并掉的条目锚定了保留那篇没覆盖到的代码位置，合了会丢掉过期检查。
func blocker(keep, drop *core.Entry) string {
	trim := func(p string) string { return strings.TrimSuffix(strings.TrimSuffix(p, "**"), "/") }
	covered := func(repo, p string) bool {
		p = trim(p)
		for _, a := range keep.Anchors {
			if a.Repo != repo {
				continue
			}
			for _, k := range a.Paths {
				k = trim(k)
				if k == "" || k == p || strings.HasPrefix(p, k+"/") {
					return true
				}
			}
		}
		return false
	}
	for _, a := range drop.Anchors {
		for _, p := range a.Paths {
			if !covered(a.Repo, p) {
				return fmt.Sprintf("%s 锚定了 %s:%s，%s 没有，没自动合并", drop.ID, a.Repo, p, keep.ID)
			}
		}
	}
	return ""
}

// MergeText 把 drop 的事实并进 keep：正文里 keep 没有的行按原小节放进“合并自”一节（代码块整块搬），
// 触发词、问法、现象、旧名取并集，drop 的 id 和旧名记进 aliases。
func MergeText(keep, drop string, dropEntry *core.Entry, date string) string {
	kfm := len(keep) - len(core.BodyOf(keep))
	kbody := StripSummary(keep[kfm:])
	have := map[string]bool{}
	for _, l := range strings.Split(kbody, "\n") {
		if t := norm(l); t != "" {
			have[t] = true
		}
	}
	var b strings.Builder
	heading := ""
	written := ""
	var fence []string
	inFence := false
	add := func(lines ...string) {
		if heading != written {
			if heading != "" {
				b.WriteString("\n### " + strings.TrimLeft(heading, "# ") + "\n\n")
			}
			written = heading
		}
		for _, l := range lines {
			b.WriteString(l + "\n")
		}
	}
	for _, l := range strings.Split(StripSummary(core.BodyOf(drop)), "\n") {
		t := strings.TrimSpace(l)
		if inFence {
			fence = append(fence, l)
			if strings.HasPrefix(t, "```") {
				inFence = false
				newBlock := false
				for _, f := range fence {
					if n := norm(f); n != "" && !strings.HasPrefix(n, "```") && !have[n] {
						newBlock = true
					}
				}
				if newBlock {
					add(fence...)
				}
				fence = nil
			}
			continue
		}
		if strings.HasPrefix(t, "```") {
			inFence, fence = true, []string{l}
			continue
		}
		if strings.HasPrefix(t, "#") {
			heading = t
			continue
		}
		if t == "" || have[norm(l)] || strings.HasPrefix(t, "> **速览**") && strings.Contains(kbody, "> **速览**") {
			continue
		}
		add(l)
	}
	merged := strings.TrimRight(keep[kfm:], "\n") + "\n"
	if extra := strings.TrimSpace(b.String()); extra != "" {
		merged += fmt.Sprintf("\n## 合并自 `%s`（%s）\n\n%s\n", dropEntry.ID, date, extra)
	}
	front := keep[:kfm]
	keepMeta := metaOf(keep)
	for _, k := range []string{"triggers", "asks", "symptoms"} {
		xs := union(core.AsList(keepMeta.Get(k)), core.AsList(dropEntry.Get(k)))
		if len(xs) > 0 {
			front = rename.SetFront(front, k, rename.FlowList(xs))
		}
	}
	aliases := union(core.AsList(keepMeta.Get("aliases")), append([]string{dropEntry.ID}, dropEntry.Aliases()...))
	front = rename.SetFront(front, "aliases", rename.FlowList(aliases))
	return front + merged
}

func metaOf(text string) *core.Map {
	fm := len(text) - len(core.BodyOf(text))
	var m *core.Map
	var err error
	if fm >= 9 { // "---\n" + yaml + "\n---\n"
		m, err = core.ParseYAMLMap(text[4 : fm-5])
	}
	if err != nil || m == nil {
		m, _ = core.ParseYAMLMap("{}")
	}
	return m
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range append(append([]string{}, a...), b...) {
		if x = strings.TrimSpace(x); x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func norm(s string) string {
	return strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(s), "-*0123456789. ")), " ")
}
