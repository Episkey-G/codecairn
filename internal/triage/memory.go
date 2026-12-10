package triage

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/agentmem"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// ---------- 核对 Agent 自带的记忆（codecairn memory check） ----------
//
// Claude Code、Codex 会把自己学到的东西写成记忆笔记，下次会话照单全收；代码变了笔记不会跟着变，
// Agent 又倾向于相信自己写过的东西。这里不另造记忆，只做核实：讲代码的笔记交给便宜模型，对照远端主分支的快照判断
//
//	accurate      还对：引用的代码原文在远端主分支上逐字核对存在
//	stale         已经不对：引用逐字核对存在、引用的文件本地没有未合并的改动，且另一套提示只看代码片段独立确认矛盾
//	unverifiable  依据不在这些仓库里、引用对不上、独立复核没确认，或者拿不准
//
// memory.mode: auto 时，stale 的笔记在原文后面加一段带日期和依据的说明（不改、不删原文），
// codecairn memory undo 把加的那段原样删掉。observe（默认）只记结果不改文件，off 不核对。
// 结果记进 state/memory-check.jsonl；笔记内容不变就不重复核对。

// MemoryLog 是核对记录。
const MemoryLog = "memory-check.jsonl"

// MemoryRecord 是 memory-check.jsonl 的一行。
type MemoryRecord struct {
	Time       string   `json:"time"`
	Key        string   `json:"key"`
	Agent      string   `json:"agent"`
	File       string   `json:"file"`
	Section    string   `json:"section,omitempty"`
	Hash       string   `json:"hash"`
	Repos      []string `json:"repos,omitempty"`
	Verdict    string   `json:"verdict"` // accurate | stale | unverifiable | undo
	Claim      string   `json:"claim,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Correction string   `json:"correction,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	Quotes     []Quote  `json:"quotes,omitempty"`
	Added      string   `json:"added,omitempty"` // 加进笔记文件的那段文字（undo 原样删掉）
	CostUSD    float64  `json:"cost_usd,omitempty"`
}

// MemorySummary 是一次核对的汇总。
type MemorySummary struct {
	Checked, Accurate, Stale, Unverifiable, Annotated, Skipped int
	CostUSD                                                    float64
}

const memorySys = `你在核对一条 AI 编码助手写给自己的记忆笔记：它关于代码的说法，在给定仓库的远端主分支快照上还成不成立。
用 Read / Grep / Glob 只读快照（不要改任何文件）。判断：
- accurate：笔记里关于代码的说法都还成立。quotes 给 1–3 段代码原文佐证最关键的那条说法。
- stale：至少有一条关于代码的说法已经不成立（文件搬走了、函数改名或删掉了、默认值或逻辑变了）。claim 逐字或近乎逐字复述那条过时的说法；
  correction 用一两句话写现在的正确说法（写清文件或函数）；quotes 给 1–3 段能证明现在情况的代码原文。
- unverifiable：笔记讲的不是这些仓库里的代码（外部系统、线上运行时现状、个人习惯、操作步骤），或者你不确定。
不确定一律答 unverifiable；“代码里没找到”不等于过时，除非你找到了取代它的代码。
笔记后文已经自己改正过的旧说法不算过时（只看笔记最终的说法）。只在一个仓库里没搜到时，先看看给定的其他仓库。
quotes 里 repo 填给定的仓库名，path 是仓库内相对路径（相对快照目录），text 从文件里逐字复制 1–3 行（不要改写、不要省略号、不要加行号）。
程序会在远端主分支上逐字核对，对不上就作废。reason 用中文写一两句。只输出 JSON。`

var memorySchema = map[string]any{"type": "object", "properties": map[string]any{
	"verdict": map[string]any{"type": "string", "enum": []string{"accurate", "stale", "unverifiable"}},
	"quotes": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
		"repo": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}},
		"required": []string{"repo", "path", "text"}}},
	"claim":      map[string]any{"type": "string"},
	"correction": map[string]any{"type": "string"},
	"reason":     map[string]any{"type": "string"},
	"kind":       map[string]any{"type": "string", "enum": []string{"code", "procedure", "runtime", "external"}},
}, "required": []string{"verdict", "quotes", "reason"}}

// MemoryRule 是核对规则的版本（observe 档记“本来会怎么做”时用）。
func MemoryRule() string { return decide.Rule(memorySys, recheckClaimSys) }

// LoadMemoryLog 读核对记录。
func LoadMemoryLog(ws *core.Workspace) []MemoryRecord {
	data, err := os.ReadFile(ws.State(MemoryLog))
	if err != nil {
		return nil
	}
	var out []MemoryRecord
	for _, line := range strings.Split(string(data), "\n") {
		var r MemoryRecord
		if strings.TrimSpace(line) != "" && json.Unmarshal([]byte(line), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

// LatestMemory 是每条记忆（Key）最新的一条记录。
func LatestMemory(ws *core.Workspace) map[string]MemoryRecord {
	out := map[string]MemoryRecord{}
	for _, r := range LoadMemoryLog(ws) {
		out[r.Key] = r
	}
	return out
}

// CheckMemory 核对讲代码、对应到本库仓库、内容自上次核对后变过的记忆，最多 max 条（新改的先核）。
func (t *Triager) CheckMemory(notes []agentmem.Note, max int, out func(string)) MemorySummary {
	var sum MemorySummary
	defer t.cleanup()
	last := LatestMemory(t.WS)
	var todo []agentmem.Note
	for _, n := range notes {
		if !n.Code || len(n.Repos) == 0 {
			continue
		}
		if r, ok := last[n.Key()]; ok && r.Hash == n.Hash {
			continue
		}
		todo = append(todo, n)
	}
	sort.SliceStable(todo, func(i, j int) bool { return mtime(todo[i].File).After(mtime(todo[j].File)) })
	cfg := t.WS.Settings.Triage
	for i, n := range todo {
		if (max > 0 && i >= max) || (cfg.MaxUSDPerRun > 0 && sum.CostUSD >= cfg.MaxUSDPerRun) || t.overBudget(t.Now(), sum.CostUSD) {
			sum.Skipped = len(todo) - i
			break
		}
		r := t.checkNote(n)
		sum.Checked++
		sum.CostUSD += r.CostUSD
		switch r.Verdict {
		case "accurate":
			sum.Accurate++
		case "stale":
			sum.Stale++
			if !t.DryRun && !t.Observe {
				if added, err := annotate(n, r, t.Now()); err == nil {
					r.Added = added
					sum.Annotated++
				} else {
					r.Reason += "（没有标注：" + err.Error() + "）"
				}
			}
		default:
			sum.Unverifiable++
		}
		if !t.DryRun {
			ledger.Append(t.WS, MemoryLog, r)
		}
		if t.Observe && r.Verdict == "stale" {
			decide.Record(t.WS, decide.Decision{Action: "memory", Key: n.Key() + "@" + n.Hash, Target: n.Key(), Would: "annotate",
				What: core.Head(r.Correction, 160), Reason: r.Reason, Rule: MemoryRule(), Cost: r.CostUSD})
		}
		if out != nil {
			out(fmt.Sprintf("%s → %s：%s", n.Key(), memLabel[r.Verdict], core.Head(r.Reason, 120)))
		}
	}
	return sum
}

var memLabel = map[string]string{"accurate": "还对", "stale": "已过时", "unverifiable": "核对不了"}

func mtime(p string) time.Time {
	fi, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// checkNote 核对一条记忆，返回记录（还没写进日志）。
func (t *Triager) checkNote(n agentmem.Note) MemoryRecord {
	r := MemoryRecord{Time: ledger.UTC(), Key: n.Key(), Agent: n.Agent, File: n.File, Section: n.Section, Hash: n.Hash, Repos: n.Repos}
	unv := func(reason string) MemoryRecord { r.Verdict, r.Reason = "unverifiable", reason; return r }
	repos := map[string]string{}
	var lines, dirs []string
	for _, name := range n.Repos {
		p, ok := t.WS.Repos[name]
		if !ok || !gitx.IsRepo(p) {
			continue
		}
		repos[name] = p
		dir, ref := t.snapshot(name, p)
		dirs = append(dirs, dir)
		lines = append(lines, fmt.Sprintf("- %s：%s（%s 的快照，只读这里）", name, dir, ref))
	}
	if len(repos) == 0 {
		return unv("对应的仓库本机没有")
	}
	prompt := fmt.Sprintf("仓库：\n%s\n\n记忆笔记（%s 写的）：\n%s", strings.Join(lines, "\n"), n.Agent, core.Head(n.Text, 6000))
	raw, cost := t.Ask(memorySys, prompt, memorySchema, dirs)
	r.CostUSD = cost
	v := parseVerdict(raw)
	if v == nil {
		return unv("模型没给出结果")
	}
	r.Reason, r.Kind = v.Reason, v.Kind
	if s, _ := raw["claim"].(string); s != "" {
		r.Claim = strings.TrimSpace(s)
	}
	if s, _ := raw["correction"].(string); s != "" {
		r.Correction = strings.TrimSpace(s)
	}
	if v.Verdict == "unverifiable" {
		r.Verdict = "unverifiable"
		return r
	}
	good := t.checkQuotes(v.Quotes, repos)
	if len(good) == 0 {
		return unv("引用的代码在远端主分支上逐字核对不上：" + v.Reason)
	}
	r.Quotes = good
	if v.Verdict == "accurate" {
		r.Verdict = "accurate"
		return r
	}
	// stale：笔记可能记的是还没合进主分支的本地改动；独立复核要确认代码确实和那条说法矛盾
	if b := unmerged(good, repos); b != "" {
		return unv(b + " 引用的文件本地有还没合进主分支的改动，笔记可能说的是这些改动：" + v.Reason)
	}
	if r.Claim == "" || r.Correction == "" {
		return unv("说过时，但没给出过时的说法或现在的说法：" + v.Reason)
	}
	ans, c2 := t.recheckClaim(r.Claim, good, repos)
	r.CostUSD += c2
	if ans != "contradicts" {
		return unv("看起来过时，但独立复核没有确认矛盾（" + ans + "）：" + v.Reason)
	}
	r.Verdict = "stale"
	return r
}

// markPrefix 是加进笔记的说明开头；agentmem 读笔记时把这段去掉再算内容哈希，所以加了说明不会被当成新内容重复核对。
const markPrefix = agentmem.MarkPrefix

// annotate 在过时的笔记后面加一段说明（原文不动），返回加的文字。笔记在核对之后又被改过就不加。
func annotate(n agentmem.Note, r MemoryRecord, now time.Time) (string, error) {
	data, err := os.ReadFile(n.File)
	if err != nil {
		return "", err
	}
	text := string(data)
	var ev []string
	for _, q := range r.Quotes {
		ev = append(ev, "`"+q.Repo+":"+q.Path+"`")
	}
	add := fmt.Sprintf("\n\n%s（%s，对照远端主分支）：这条笔记里“%s”已经不对了。现在：%s 依据：%s。",
		markPrefix, now.Format("2006-01-02"), core.Head(oneLine(r.Claim), 120), oneLine(r.Correction), strings.Join(ev, "、"))
	var next string
	switch n.Agent {
	case "claude":
		if agentmem.NoteHash(agentmem.StripFront(text)) != n.Hash {
			return "", fmt.Errorf("笔记在核对之后改过")
		}
		next = strings.TrimRight(text, "\n") + add + "\n"
	default:
		// Codex：加在小节末尾（下一个标题之前）
		sec := agentmem.FindSection(text, n.Section)
		if sec == nil || agentmem.NoteHash(text[sec[0]:sec[1]]) != n.Hash {
			return "", fmt.Errorf("笔记在核对之后改过")
		}
		end := sec[0] + len(strings.TrimRight(text[sec[0]:sec[1]], "\n"))
		next = text[:end] + add + text[end:]
	}
	if err := os.WriteFile(n.File, []byte(next), 0o644); err != nil {
		return "", err
	}
	return add, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// UndoMemory 删掉加进笔记的说明：key 为空时撤回全部。返回撤回了几条。
func UndoMemory(ws *core.Workspace, key string) (int, error) {
	n := 0
	for k, r := range LatestMemory(ws) {
		if r.Added == "" || (key != "" && k != key) {
			continue
		}
		data, err := os.ReadFile(r.File)
		if err != nil {
			return n, err
		}
		text := string(data)
		if !strings.Contains(text, r.Added) {
			continue // 说明已经被人或 Agent 删掉了
		}
		if err := os.WriteFile(r.File, []byte(strings.Replace(text, r.Added, "", 1)), 0o644); err != nil {
			return n, err
		}
		ledger.Append(ws, MemoryLog, MemoryRecord{Time: ledger.UTC(), Key: k, Agent: r.Agent, File: r.File, Section: r.Section,
			Hash: r.Hash, Verdict: "undo", Reason: "撤回标注"})
		n++
	}
	return n, nil
}

// FormatMemory 是一次核对的一句话汇总。
func FormatMemory(s MemorySummary, observe, dry bool) string {
	head := "核对了"
	if dry {
		head = "（试跑，没写记录）核对了"
	}
	out := fmt.Sprintf("%s %d 条 Agent 记忆：还对 %d、已过时 %d、核对不了 %d；花费 $%.3f", head, s.Checked, s.Accurate, s.Stale, s.Unverifiable, s.CostUSD)
	if s.Annotated > 0 {
		out += fmt.Sprintf("；%d 条过时的笔记后面加了说明（codecairn memory undo 撤回）", s.Annotated)
	} else if s.Stale > 0 && observe {
		out += "；观察档没有改笔记（memory.mode: auto 才会加说明）"
	}
	if s.Skipped > 0 {
		out += fmt.Sprintf("；还有 %d 条下次再核", s.Skipped)
	}
	return out
}
