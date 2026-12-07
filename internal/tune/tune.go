// Package tune 按真实提问给条目补触发词，不调模型。
//
// 依据：hook 记下的没命中的提问（见 internal/gaps），以及之后同一会话里 Agent 自己打开了哪条条目。
// 多个会话都是“问了、没提示、自己翻到同一条”，就说明那条缺一个用户真会说的短语。
//
// 每个提议都先在内存里试：加上这个触发词后，那些提问能不能路由到这条条目；各包 evals.md 的题有没有被改坏
// （原来通过的必须仍然通过，负例不能被命中）。留作评测的提问（gaps.Holdout）永远不拿来调，只在报告里看前后变化。
package tune

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/evals"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

// Proposal 是给一条条目补触发词的提议。
type Proposal struct {
	ID        string   `json:"id"`
	Pack      string   `json:"pack"`
	Phrase    string   `json:"phrase"`
	Questions []string `json:"questions"` // 这些提问加上触发词后能路由到它
	Sessions  int      `json:"sessions"`
	// 回放：evals.md 通过数，加之前 / 之后；holdout.md 同样（只看，不作为条件）
	EvalBefore, EvalAfter       int
	HoldoutBefore, HoldoutAfter int
	HoldoutTotal                int
}

// Rejected 是试过但没提议的：说明为什么，方便人自己补。
type Rejected struct {
	ID, Why   string
	Questions []string
}

// Result 是一次 tune 的结果。
type Result struct {
	Proposals []Proposal
	Rejected  []Rejected
	Held      int // 留作评测、没拿来调的提问数
}

// Rule 是 tune 的规则版本（观察档按它去重）。
func Rule(min int) string { return decide.Rule("tune-v1", fmt.Sprint(min)) }

type ask struct {
	q, sid string
}

var asciiTok = regexp.MustCompile(`[a-z][a-z0-9_.\-/]{2,}`)

// phrases 是一句提问里的片段：中文连续 3–16 个字的子串，英文 3 个字符以上的词。
func phrases(q string) map[string]bool {
	out := map[string]bool{}
	n := match.Norm(q)
	var run []rune
	flush := func() {
		for l := 3; l <= 16 && l <= len(run); l++ {
			for i := 0; i+l <= len(run); i++ {
				out[string(run[i:i+l])] = true
			}
		}
		run = run[:0]
	}
	for _, r := range n {
		if match.IsCJK(r) {
			run = append(run, r)
		} else {
			flush()
		}
	}
	flush()
	for _, t := range asciiTok.FindAllString(n, -1) {
		out[strings.Trim(t, ".-/")] = true
	}
	return out
}

// effLen 中文一个字按 2 算（和 match 一致）。
func effLen(s string) int {
	n := 0
	for _, r := range s {
		if match.IsCJK(r) {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// edge 是不该出现在触发词头尾的字：虚词、语气词、量词，“任务卡住了”“怎么重跑”这类切法不像人会说的短语。
const edge = "的了吗呢吧啊呀么怎是在和与或把被给这那个下一也就都还"

// generic 是太泛或切得不像话的片段：二元组全是虚词，或者头尾是虚词。
func generic(p string) bool {
	rs := []rune(p)
	if len(rs) < 3 || len(match.Bigrams(p)) == 0 {
		return true
	}
	return strings.ContainsRune(edge, rs[0]) || strings.ContainsRune(edge, rs[len(rs)-1])
}

// segments 在虚词处把片段切开，返回 3 个字以上的段（英文词原样返回）。
func segments(p string) []string {
	rs := []rune(p)
	if len(rs) == 0 || !match.IsCJK(rs[0]) {
		return []string{p}
	}
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) >= 3 {
			out = append(out, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range rs {
		if strings.ContainsRune(edge, r) {
			flush()
			continue
		}
		cur = append(cur, r)
	}
	flush()
	return out
}

// stops 是片段里被当成虚词去掉的二元组个数（“怎么”“一下”）：越少越像一个具体的说法。
func stops(p string) int {
	rs := []rune(p)
	if len(rs) < 2 || !match.IsCJK(rs[0]) {
		return 0
	}
	kept := match.Bigrams(p)
	n := 0
	for i := 0; i+1 < len(rs); i++ {
		if !kept[string(rs[i:i+2])] {
			n++
		}
	}
	return n
}

func clone(entries []*match.Entry) []*match.Entry {
	out := make([]*match.Entry, len(entries))
	for i, e := range entries {
		c := *e
		c.Triggers = append([]string(nil), e.Triggers...)
		out[i] = &c
	}
	return out
}

func routes(ws *core.Workspace, entries []*match.Entry, q, id string) bool {
	cfg := ws.Settings.Route
	for _, h := range match.FindText(entries, q, cfg.TopK, cfg.MinScore, cfg.RelToTop) {
		if h.Entry.ID == id {
			return true
		}
	}
	return false
}

// Propose 算补触发词的提议。minSessions 是至少几个会话（默认 2）。
func Propose(ws *core.Workspace, store *core.Store, minSessions int) (*Result, error) {
	if minSessions <= 0 {
		minSessions = 2
	}
	route := index.Refresh(ws)
	if route == nil || len(route.Entries) == 0 {
		route = index.LoadRoute(ws)
	}
	base := route.Entries
	byID := map[string]*match.Entry{}
	for _, e := range base {
		byID[e.ID] = e
	}
	recs := gaps.Load(ws)
	opened := gaps.OpenedAfter(recs)
	res := &Result{}
	asks := map[string][]ask{}
	for i, r := range recs {
		if !r.Miss || r.Q == "" {
			continue
		}
		ids := opened[i]
		if len(ids) == 0 {
			continue
		}
		if gaps.Holdout(r.Q) {
			res.Held++
			continue
		}
		for _, id := range ids {
			if byID[id] != nil {
				asks[id] = append(asks[id], ask{r.Q, r.SessionID})
			}
		}
	}
	evalBase, err := evals.Replay(ws, store, base, nil, "evals.md")
	if err != nil {
		return nil, err
	}
	holdBase, err := evals.Replay(ws, store, base, nil, evals.Holdout)
	if err != nil {
		return nil, err
	}
	passBase, holdPass := evals.Passed(evalBase), evals.Passed(holdBase)
	no := blocked(ws)

	ids := make([]string, 0, len(asks))
	for id := range asks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		as := asks[id]
		sessions := map[string]bool{}
		var qs []string
		for _, a := range as {
			sessions[a.sid] = true
			if !contains(qs, a.q) {
				qs = append(qs, a.q)
			}
		}
		if len(sessions) < minSessions {
			continue
		}
		// 已经能路由到的（触发词后来补过了）不算
		var open []ask
		for _, a := range as {
			if !routes(ws, base, a.q, id) {
				open = append(open, a)
			}
		}
		if len(open) == 0 {
			continue
		}
		// 每个片段被几个会话的提问说到
		support := map[string]map[string]bool{}
		for _, a := range open {
			for p := range phrases(a.q) {
				if support[p] == nil {
					support[p] = map[string]bool{}
				}
				support[p][a.sid] = true
			}
		}
		have := map[string]bool{}
		for _, t := range byID[id].Triggers {
			have[strings.TrimSpace(match.Norm(t))] = true
		}
		for k := range no {
			if p, ok := strings.CutPrefix(k, id+"+"); ok {
				have[p] = true // 撤回过或人不同意的，当作已经有了，不再提
			}
		}
		// 多个会话共有的片段里，只留“最长的”（再往外扩一个字，共有的会话就变少），
		// 再在虚词处切开：“订单汇总任务卡住了怎么重跑” → “订单汇总任务卡住”“重跑”，切出来的才像人会说的短语
		var shared []string
		for p, s := range support {
			if len(s) >= minSessions {
				shared = append(shared, p)
			}
		}
		cset := map[string]int{}
		for _, p := range shared {
			maximal := true
			for _, q := range shared {
				if len(q) > len(p) && strings.Contains(q, p) && len(support[q]) == len(support[p]) {
					maximal = false
					break
				}
			}
			if !maximal {
				continue
			}
			for _, seg := range segments(p) {
				if !have[seg] && !generic(seg) && len(support[seg]) > cset[seg] {
					cset[seg] = len(support[seg])
				}
			}
		}
		var cands []string
		for p := range cset {
			cands = append(cands, p)
		}
		sort.Slice(cands, func(i, j int) bool {
			a, b := cands[i], cands[j]
			if len(support[a]) != len(support[b]) {
				return len(support[a]) > len(support[b])
			}
			if stops(a) != stops(b) {
				return stops(a) < stops(b)
			}
			// 6 个汉字左右最好：再长打分也不再加（见 match.ScoreEntry），只会让用户换个说法就匹配不上
			ea, eb := min(effLen(a), 12), min(effLen(b), 12)
			if ea != eb {
				return ea > eb
			}
			if effLen(a) != effLen(b) {
				return effLen(a) < effLen(b)
			}
			return a < b
		})
		if len(cands) > 30 {
			cands = cands[:30]
		}
		why := "提问里没有多个会话共有的、足够具体的短语"
		done := false
		for _, p := range cands {
			trial := clone(base)
			for _, e := range trial {
				if e.ID == id {
					e.Triggers = append(e.Triggers, p)
				}
			}
			fixed := map[string]bool{}
			var fixedQs []string
			for _, a := range open {
				if routes(ws, trial, a.q, id) {
					fixed[a.sid] = true
					if !contains(fixedQs, a.q) {
						fixedQs = append(fixedQs, a.q)
					}
				}
			}
			if len(fixed) < minSessions {
				why = fmt.Sprintf("试了“%s”等短语，加上后仍然路由不到（分数不够或被别的条目压过）", cands[0])
				continue
			}
			after, err := evals.Replay(ws, store, trial, nil, "evals.md")
			if err != nil {
				return nil, err
			}
			passAfter := evals.Passed(after)
			var broke []string
			for k := range passBase {
				if !passAfter[k] {
					broke = append(broke, k)
				}
			}
			if len(broke) > 0 {
				sort.Strings(broke)
				why = fmt.Sprintf("“%s”会把 evals.md 里原来通过的题改坏（%s）", p, strings.Join(broke, "、"))
				continue
			}
			hAfter, _ := evals.Replay(ws, store, trial, nil, evals.Holdout)
			total := 0
			for _, r := range hAfter {
				if !r.Skipped {
					total++
				}
			}
			res.Proposals = append(res.Proposals, Proposal{ID: id, Pack: byID[id].Pack, Phrase: p, Questions: fixedQs, Sessions: len(fixed),
				EvalBefore: len(passBase), EvalAfter: len(passAfter), HoldoutBefore: len(holdPass), HoldoutAfter: len(evals.Passed(hAfter)), HoldoutTotal: total})
			done = true
			break
		}
		if !done {
			res.Rejected = append(res.Rejected, Rejected{ID: id, Why: why, Questions: qs})
		}
	}
	return res, nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
