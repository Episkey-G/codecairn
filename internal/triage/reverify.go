package triage

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// ---------- 过期条目的后台复核（reverify） ----------
//
// 每日巡检只用 git 判断条目依据的代码有没有变（0 token）。变了的条目（CHANGED、TOUCHED）以前都等人复核；
// 这里让模型对照“核实点..远端主分支”的改动和主分支快照判断条目还对不对，沿用分诊的安全做法：
//
//	还对   → 引用的代码原文在远端主分支上逐字核对存在；CHANGED 的再由另一套提示只看 diff 独立确认，才刷新核实点
//	不对   → 只改代码能证明的句子：原句必须在条目正文里原样出现一次，引用逐字核对，每处改动都要独立复核同意
//	判断不了、改动太大、依据不在这些仓库 → 留给人（每日通知里只剩这些）
//
// 每次写入单独提交一次（条目 + log.md），codecairn reverify undo <提交号> 用 git revert 撤回。
// 休眠的条目（过期又很久没用到）不花 token；同一条目在代码没再变之前判断不了的，下次不再重复问。

// ReverifyLog 是复核记录：state/reverify-log.jsonl。
const ReverifyLog = "reverify-log.jsonl"

// ReverifyRecord 是 reverify-log.jsonl 的一行。
type ReverifyRecord struct {
	Time    string  `json:"time"`
	ID      string  `json:"id"`
	Status  string  `json:"status"`           // 复核前的状态
	Action  string  `json:"action"`           // stamp | update | human | undo
	Key     string  `json:"key"`              // 核实点和主分支提交：代码没再变时不重复复核
	Reason  string  `json:"reason"`           //
	Quotes  []Quote `json:"quotes,omitempty"` //
	Edits   []Edit  `json:"edits,omitempty"`  //
	Commit  string  `json:"commit,omitempty"` //
	CostUSD float64 `json:"cost_usd,omitempty"`
}

// Edit 是条目里的一处改正。
type Edit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

const reverifySys = `你在复核一个知识库条目：它依据的代码在上次核实之后有了改动。给你条目全文、核实点到远端主分支之间的 diff，
以及主分支的快照目录（用 Read / Grep / Glob 只读，不要改任何文件）。判断条目正文现在是否仍然成立：
- valid：条目里的说法在主分支上都还成立，改动不影响它们。quotes 给 1–3 段主分支代码原文，佐证条目里受改动影响最大的说法。
- outdated：条目里有说法已不成立，而主分支代码能明确给出正确说法。edits 列出要改的句子：old 是条目正文里原样出现的一句或一行
  （逐字复制，不含 frontmatter），new 是改正后的句子；quotes 给出支持新说法的代码原文。只改代码能证明的句子，别的不动。
- unclear：判断不了、改动太大需要重写条目、依据在给定仓库以外，或者你不确定。
不确定一律答 unclear。quotes 里 repo 填给定的仓库名，path 是仓库内相对路径，text 从文件里逐字复制 1–3 行
（不要改写、不要省略号、不要加行号）。程序会在远端主分支上逐字核对，对不上就作废。reason 用中文写一两句。只输出 JSON。`

var reverifySchema = map[string]any{"type": "object", "properties": map[string]any{
	"verdict": map[string]any{"type": "string", "enum": []string{"valid", "outdated", "unclear"}},
	"quotes": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
		"repo": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}},
		"required": []string{"repo", "path", "text"}}},
	"edits": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
		"old": map[string]any{"type": "string"}, "new": map[string]any{"type": "string"}}, "required": []string{"old", "new"}}},
	"reason": map[string]any{"type": "string"},
}, "required": []string{"verdict", "quotes", "reason"}}

const holdsSys = `你在独立复核：一个知识库条目依据的代码改了，给你条目正文、这次的代码改动（diff）和主分支上逐字取出的代码片段（已核对存在）。
只根据这些材料判断条目里的说法改动后是否仍然成立：holds = 仍然成立；broken = 至少有一句已不成立；unclear = 材料不足以判断。
拿不准就答 unclear。只输出 JSON。`

var holdsSchema = map[string]any{"type": "object", "properties": map[string]any{
	"answer": map[string]any{"type": "string", "enum": []string{"holds", "broken", "unclear"}},
	"reason": map[string]any{"type": "string"}}, "required": []string{"answer", "reason"}}

// ReverifySummary 是一次复核的结果。
type ReverifySummary struct {
	Records []ReverifyRecord
	CostUSD float64
	Skipped int      // 到了条数或花费上限，下次再做
	Dormant []string // 休眠，没复核
	Same    []string // 上次判断不了、代码之后没再变，没重复问
}

// Count 按处理方式计数。
func (s ReverifySummary) Count(action string) int {
	n := 0
	for _, r := range s.Records {
		if r.Action == action {
			n++
		}
	}
	return n
}

type candidate struct {
	id, status string
	uses       int
}

// Reverify 复核过期条目。ids 非空时只复核这些（休眠的也复核）；否则按 freshness.json 里的 CHANGED、TOUCHED，
// CHANGED 在前，再按最近 30 天被用到的次数从多到少。
func (t *Triager) Reverify(ids []string, out func(string)) (ReverifySummary, error) {
	defer t.cleanup()
	var sum ReverifySummary
	now := t.Now()
	sf := fresh.LoadStatus(t.WS)
	usage := ledger.LoadUsage(t.WS, now.AddDate(0, 0, -30))
	prev := lastReverify(t.WS)
	var cands []candidate
	if len(ids) > 0 {
		for _, id := range ids {
			cands = append(cands, candidate{id, sf.Entries[id].Status, usage.Count[id]})
		}
	} else {
		for id, st := range sf.Entries {
			if st.Status != fresh.Changed && st.Status != fresh.Touched {
				continue
			}
			if st.Dormant {
				sum.Dormant = append(sum.Dormant, id)
				continue
			}
			cands = append(cands, candidate{id, st.Status, usage.Count[id]})
		}
		sort.Strings(sum.Dormant)
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if fresh.Rank[a.status] != fresh.Rank[b.status] {
			return fresh.Rank[a.status] > fresh.Rank[b.status]
		}
		if a.uses != b.uses {
			return a.uses > b.uses
		}
		return a.id < b.id
	})
	max := t.WS.Settings.Reverify.MaxItems
	done := 0
	var observed map[string]bool
	if t.Observe {
		t.DryRun = true
		observed = decide.Load(t.WS).Observed("reverify", ReverifyRule())
	}
	for _, c := range cands {
		e, err := t.Store.Find(c.id)
		if err != nil {
			continue
		}
		key := stampKey(t.WS, e)
		if p, ok := prev[c.id]; ok && len(ids) == 0 && p.Action == "human" && p.Key == key {
			sum.Same = append(sum.Same, c.id)
			continue
		}
		if observed[c.id+"@"+key] {
			continue // 观察档：这条在这个核实点上已经判断过
		}
		if (max > 0 && done >= max) || (t.WS.Settings.Triage.MaxUSDPerRun > 0 && sum.CostUSD >= t.WS.Settings.Triage.MaxUSDPerRun) || t.overBudget(now, sum.CostUSD) {
			sum.Skipped++
			continue
		}
		done++
		r := t.reverifyOne(e, c.status, key)
		sum.CostUSD += r.CostUSD
		sum.Records = append(sum.Records, r)
		if !t.DryRun && r.Action != "defer" {
			ledger.Append(t.WS, ReverifyLog, r)
		}
		if t.Observe && r.Action != "defer" {
			what := ""
			for _, ed := range r.Edits {
				what += ed.Old + " → " + ed.New + "；"
			}
			decide.Record(t.WS, decide.Decision{Action: "reverify", Key: c.id + "@" + key, Target: c.id, Would: r.Action,
				What: core.Head(what, 300), Reason: core.Head(r.Reason, 300), Rule: ReverifyRule(), Cost: r.CostUSD})
		}
		if out != nil {
			out(fmt.Sprintf("%s（%s）→ %s：%s", c.id, c.status, reverifyLabel[r.Action], core.Head(r.Reason, 120)))
		}
	}
	return sum, nil
}

// ReverifyRule 是复核的规则版本。
func ReverifyRule() string { return decide.Rule(reverifySys, holdsSys) }

var reverifyLabel = map[string]string{"stamp": "仍然成立，已刷新核实点", "update": "已按代码改正", "human": "交给人", "defer": "下次再试"}

func (t *Triager) reverifyOne(e *core.Entry, status, key string) ReverifyRecord {
	rec := ReverifyRecord{Time: ledger.UTC(), ID: e.ID, Status: status, Key: key, Action: "human"}
	human := func(why string) ReverifyRecord { rec.Action, rec.Reason = "human", why; return rec }
	repos := map[string]string{}
	var names, dirs, lines []string
	var diff strings.Builder
	for _, a := range e.Watched() {
		local, ok := t.WS.Repos[a.Repo]
		if !ok || !gitx.IsRepo(local) || a.Verified == "" {
			continue
		}
		if _, dup := repos[a.Repo]; !dup {
			repos[a.Repo] = local
			names = append(names, a.Repo)
		}
		branch := gitx.DefaultBranch(local)
		if branch == "" {
			branch = "HEAD"
		}
		d := gitx.Run(local, append([]string{"diff", "--unified=3", a.Verified, branch, "--"}, a.Watch...)...)
		if d.OK() {
			fmt.Fprintf(&diff, "### %s %s..%s\n%s\n", a.Repo, a.Verified, branch, d.Stdout)
		}
	}
	if len(repos) == 0 {
		return human("条目锚定的仓库本机都没有")
	}
	sort.Strings(names)
	for _, n := range names {
		dir, ref := t.snapshot(n, repos[n])
		dirs = append(dirs, dir)
		lines = append(lines, fmt.Sprintf("- %s：%s（%s 的快照，只读这里）", n, dir, ref))
	}
	text := readFile(e.Path)
	body := core.BodyOf(text)
	prompt := fmt.Sprintf("仓库：\n%s\n\n条目 %s 全文：\n%s\n----\n核实之后的代码改动：\n%s", strings.Join(lines, "\n"), e.ID,
		core.Head(text, 16000), core.Head(diff.String(), 24000))
	raw, cost := t.Ask(reverifySys, prompt, reverifySchema, dirs)
	rec.CostUSD = cost
	var v struct {
		Verdict string  `json:"verdict"`
		Quotes  []Quote `json:"quotes"`
		Edits   []Edit  `json:"edits"`
		Reason  string  `json:"reason"`
	}
	if b, err := json.Marshal(raw); raw == nil || err != nil || json.Unmarshal(b, &v) != nil || v.Verdict == "" {
		return human("模型没给出结果")
	}
	rec.Reason = v.Reason
	if v.Verdict == "unclear" {
		return human("判断不了：" + v.Reason)
	}
	good := t.checkQuotes(v.Quotes, repos)
	if len(good) == 0 {
		return human("模型引用的代码在远端主分支上逐字核对不上（" + v.Reason + "）")
	}
	rec.Quotes = good
	var snippets strings.Builder
	for _, q := range good {
		fmt.Fprintf(&snippets, "### %s:%s\n%s\n\n", q.Repo, q.Path, context3(repos[q.Repo], q))
	}
	switch v.Verdict {
	case "valid":
		// 依据的标识符变了（CHANGED）时，另一套提示只看 diff 和引用独立确认，才刷新
		if status == fresh.Changed {
			raw, c2 := t.Ask(holdsSys, fmt.Sprintf("条目正文：\n%s\n\n代码改动：\n%s\n\n代码片段：\n%s", core.Head(body, 12000),
				core.Head(diff.String(), 16000), snippets.String()), holdsSchema, nil)
			rec.CostUSD += c2
			if ans, _ := raw["answer"].(string); ans != "holds" {
				if ans == "" {
					ans = "unclear"
				}
				return human("模型认为仍然成立，但独立复核没有确认（" + ans + "）：" + v.Reason)
			}
		}
		rec.Action = "stamp"
	case "outdated":
		if len(v.Edits) == 0 {
			return human("模型认为过时了，但没给出改法：" + v.Reason)
		}
		for i, ed := range v.Edits {
			ed.Old, ed.New = strings.TrimSpace(ed.Old), strings.TrimSpace(ed.New)
			if ed.Old == "" || ed.New == "" || ed.Old == ed.New || strings.Count(body, ed.Old) != 1 {
				return human("代码支持改动，但没能在条目正文里唯一定位要改的原句：" + core.Head(ed.Old, 60))
			}
			ans, c2 := t.recheck(ed.Old, ed.New, good, repos)
			rec.CostUSD += c2
			if ans != "new" {
				return human(fmt.Sprintf("改「%s」的独立复核没有同意（%s）", core.Head(ed.Old, 40), ans))
			}
			v.Edits[i] = ed
		}
		rec.Edits, rec.Action = v.Edits, "update"
	default:
		return human("模型给了不认识的结论 " + v.Verdict)
	}
	if t.DryRun {
		return rec
	}
	return t.writeReverify(e, rec, text)
}

// writeReverify 改条目、刷新核实点、记 log.md、单独提交；任何一步不成就恢复原文交给人。
func (t *Triager) writeReverify(e *core.Entry, rec ReverifyRecord, orig string) ReverifyRecord {
	root := t.WS.Root
	isGit := gitx.IsRepo(root) && gitx.TopLevel(root) != ""
	if isGit && strings.TrimSpace(gitx.Run(root, "status", "--porcelain", "--", e.Path).Stdout) != "" {
		rec.Action, rec.Reason = "defer", "条目有未提交的改动，这次不写"
		return rec
	}
	if rec.Action == "update" {
		fm := len(orig) - len(core.BodyOf(orig))
		body := orig[fm:]
		for _, ed := range rec.Edits {
			body = strings.Replace(body, ed.Old, core.WithHistory(ed.Old, ed.New, t.Now().Format("2006-01-02")), 1)
		}
		if err := os.WriteFile(e.Path, []byte(orig[:fm]+body), 0o644); err != nil {
			rec.Action, rec.Reason = "human", "写入失败："+err.Error()
			return rec
		}
	}
	heads, _, _ := fresh.PlanStamp(t.WS, e)
	if _, err := fresh.Stamp(t.WS, e, "", nil, "agent"); err != nil {
		_ = os.WriteFile(e.Path, []byte(orig), 0o644)
		rec.Action, rec.Reason = "human", "代码核实通过，但刷新核实点失败（"+core.Head(err.Error(), 120)+"）："+rec.Reason
		return rec
	}
	var rng []string
	for _, r := range heads.Repos {
		rng = append(rng, fmt.Sprintf("%s %s..%s", r, core.Head(heads.By[r].Old, 12), heads.By[r].New))
	}
	note := "复核：" + rec.Reason + "\n\n依据：" + citeOf(rec.Quotes) + "\n\n提交：" + strings.Join(rng, "，")
	if rec.Action == "update" {
		var ch []string
		for _, ed := range rec.Edits {
			ch = append(ch, "旧：「"+ed.Old+"」\n新：「"+ed.New+"」")
		}
		note = strings.Join(ch, "\n\n") + "\n\n" + note
	}
	ledger.Journal(t.WS, "", "reverify-"+rec.Action, e.ID, "agent", note)
	if isGit {
		paths := []string{e.Path}
		if lp := t.WS.Path(t.WS.Settings.LogFile); core.IsFile(lp) {
			paths = append(paths, lp)
		}
		msg := fmt.Sprintf("codecairn reverify: %s %s\n\n%s", reverifyLabel[rec.Action], e.ID, core.Head(note, 600))
		if gitx.Run(root, append([]string{"add", "--"}, paths...)...).OK() &&
			gitx.Run(root, append([]string{"commit", "-q", "--no-verify", "-m", msg, "--"}, paths...)...).OK() {
			rec.Commit = strings.TrimSpace(gitx.Run(root, "rev-parse", "--short=12", "HEAD").Stdout)
		}
	}
	if e2, err := t.Store.Find(e.ID); err == nil {
		_ = fresh.SaveStatus(t.WS, []*fresh.Result{fresh.CheckEntry(t.WS, e2, false, nil)}, false)
	}
	return rec
}

// stampKey 是条目各锚点的核实点和对应仓库远端主分支的提交：两者都没变，复核结论也不会变。
func stampKey(ws *core.Workspace, e *core.Entry) string {
	var parts []string
	for _, a := range e.Watched() {
		head := ""
		if local, ok := ws.Repos[a.Repo]; ok && gitx.IsRepo(local) {
			if b := gitx.DefaultBranch(local); b != "" {
				head = gitx.ShortHead(local, b, 12)
			}
		}
		parts = append(parts, a.Repo+"@"+a.Verified+".."+head)
	}
	return strings.Join(parts, ",")
}

// lastReverify 是每个条目最近一次复核记录。
func lastReverify(ws *core.Workspace) map[string]ReverifyRecord {
	out := map[string]ReverifyRecord{}
	data, err := os.ReadFile(ws.State(ReverifyLog))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(data), "\n") {
		var r ReverifyRecord
		if line != "" && json.Unmarshal([]byte(line), &r) == nil && r.ID != "" {
			out[r.ID] = r
		}
	}
	return out
}

// UndoReverify 撤回一次自动复核写入：git revert 那个提交。ref 是提交号（至少 7 位）。
func UndoReverify(ws *core.Workspace, ref string) (ReverifyRecord, error) {
	data, _ := os.ReadFile(ws.State(ReverifyLog))
	var hit *ReverifyRecord
	for _, line := range strings.Split(string(data), "\n") {
		var r ReverifyRecord
		if line != "" && json.Unmarshal([]byte(line), &r) == nil && r.Commit != "" && len(ref) >= 7 && strings.HasPrefix(r.Commit, ref) {
			rr := r
			hit = &rr
		}
	}
	if hit == nil || hit.Action == "undo" {
		return ReverifyRecord{}, core.Errorf("找不到可撤回的复核提交 %s", ref)
	}
	if r := gitx.Run(ws.Root, "revert", "--no-edit", hit.Commit); !r.OK() {
		return *hit, core.Errorf("git revert %s 失败：%s", hit.Commit, strings.TrimSpace(r.Stderr))
	}
	ledger.Append(ws, ReverifyLog, ReverifyRecord{Time: ledger.UTC(), ID: hit.ID, Action: "undo", Commit: hit.Commit, Reason: "撤回 " + hit.Action})
	return *hit, nil
}

// FormatReverify 是给人看的一段汇总。
func FormatReverify(s ReverifySummary, dryRun bool) string {
	head := "自动复核"
	if dryRun {
		head += "（预演，没有写入）"
	}
	var parts []string
	for _, k := range []string{"stamp", "update", "human", "defer"} {
		if n := s.Count(k); n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", reverifyLabel[k], n))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "没有要复核的条目")
	}
	line := fmt.Sprintf("%s：%s，花费 $%.4f", head, strings.Join(parts, "、"), s.CostUSD)
	if s.Skipped > 0 {
		line += fmt.Sprintf("；%d 条到了本次上限，下次再做", s.Skipped)
	}
	if len(s.Same) > 0 {
		line += fmt.Sprintf("；%d 条上次判断不了、代码没再变，没重复问", len(s.Same))
	}
	if len(s.Dormant) > 0 {
		line += fmt.Sprintf("；%d 条休眠（过期又很久没用到）没复核", len(s.Dormant))
	}
	var human []string
	for _, r := range s.Records {
		if r.Action == "human" {
			human = append(human, fmt.Sprintf("  - %s：%s", r.ID, core.Head(r.Reason, 80)))
		}
	}
	if len(human) > 0 {
		line += "\n需要人看的：\n" + strings.Join(human, "\n")
	}
	return line
}
