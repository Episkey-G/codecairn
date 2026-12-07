// Package decide 管自动动作的放权：每种会改知识库的自动动作（triage 分诊、reverify 复核、tune 补触发词）
// 分三档（借鉴 DeepSeek dsh-superagent 的 accept modes：先观察，看对了再放开）：
//
//	off      不做
//	observe  照常判断，但只把“本来会怎么做”记进 state/decisions.jsonl，不写知识库；人可以逐条标同意或不同意
//	auto     直接做（写入进 git、可撤回）
//
// 每条决定记下当时的规则版本（提示词和相关配置的哈希）：规则改了，旧的同意率就不再算数，同一条会重新观察。
// 观察过的（同一动作、同一对象、同一规则版本）不再重复判断，不会每天为同一条重复花 token。
package decide

import (
	"bufio"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// 三档。
const (
	Off     = "off"
	Observe = "observe"
	Auto    = "auto"
)

// Log 是决定记录：state/decisions.jsonl。
const Log = "decisions.jsonl"

// Mode 解析一个动作的档位：写了 mode 就用它；没写时沿用旧的 auto 开关（true → auto，false → off）。
func Mode(mode string, legacyAuto bool) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case Off, "false", "no":
		return Off
	case Observe, "dry-run", "dryrun":
		return Observe
	case Auto, "true", "yes", "on":
		return Auto
	}
	if legacyAuto {
		return Auto
	}
	return Off
}

// Rule 是规则版本：提示词、阈值等决定判断结果的东西拼起来的哈希。
func Rule(parts ...string) string {
	h := fnv.New32a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return fmt.Sprintf("r%08x", h.Sum32())
}

// Decision 是一条“本来会怎么做”的记录。
type Decision struct {
	Time   string  `json:"time"`
	ID     string  `json:"id"`     // 稳定编号：动作 + 对象 + 规则版本的哈希，标同意时用
	Action string  `json:"action"` // triage | reverify | tune
	Key    string  `json:"key"`    // 动作内部的对象编号（候选结论 id、条目 + 核实点、条目 + 触发词）
	Target string  `json:"target"` // 人看得懂的对象：条目 id
	Would  string  `json:"would"`  // 本来会做的事：merge、archive、stamp、update、add-trigger、human……
	What   string  `json:"what"`   // 一句话：改什么
	Reason string  `json:"reason"`
	Rule   string  `json:"rule"`
	Cost   float64 `json:"cost_usd,omitempty"`
}

// Judgment 是人对一条决定的评价。
type Judgment struct {
	Time  string `json:"time"`
	Judge string `json:"judge"` // 决定的 ID
	Agree bool   `json:"agree"`
	Note  string `json:"note,omitempty"`
}

// Record 记一条观察到的决定。
func Record(ws *core.Workspace, d Decision) Decision {
	if d.Time == "" {
		d.Time = ledger.UTC()
	}
	d.ID = id(d.Action, d.Key, d.Rule)
	ledger.Append(ws, Log, d)
	return d
}

func id(parts ...string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.Join(parts, "\x00")))
	return fmt.Sprintf("d%07x", h.Sum32()&0xfffffff)
}

// State 是决定记录读出来的样子：每个编号最新的一条决定，以及人对它的评价。
type State struct {
	Decisions []Decision          // 去重后，按时间从新到旧
	Judged    map[string]Judgment // 决定 ID → 最近一次评价
}

// Load 读 decisions.jsonl。
func Load(ws *core.Workspace) *State {
	st := &State{Judged: map[string]Judgment{}}
	f, err := os.Open(ws.State(Log))
	if err != nil {
		return st
	}
	defer f.Close()
	byID := map[string]Decision{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var raw map[string]any
		if json.Unmarshal(sc.Bytes(), &raw) != nil {
			continue
		}
		if _, ok := raw["judge"]; ok {
			var j Judgment
			if json.Unmarshal(sc.Bytes(), &j) == nil && j.Judge != "" {
				st.Judged[j.Judge] = j
			}
			continue
		}
		var d Decision
		if json.Unmarshal(sc.Bytes(), &d) == nil && d.ID != "" {
			byID[d.ID] = d
		}
	}
	for _, d := range byID {
		st.Decisions = append(st.Decisions, d)
	}
	sort.SliceStable(st.Decisions, func(i, j int) bool {
		if st.Decisions[i].Time != st.Decisions[j].Time {
			return st.Decisions[i].Time > st.Decisions[j].Time
		}
		return st.Decisions[i].ID < st.Decisions[j].ID
	})
	return st
}

// Observed 是某个动作在某个规则版本下已经观察过的对象（Key）。
func (st *State) Observed(action, rule string) map[string]bool {
	out := map[string]bool{}
	for _, d := range st.Decisions {
		if d.Action == action && d.Rule == rule {
			out[d.Key] = true
		}
	}
	return out
}

// Find 按编号（可以只给前几位）找决定。
func (st *State) Find(prefix string) (Decision, error) {
	var hits []Decision
	for _, d := range st.Decisions {
		if d.ID == prefix {
			return d, nil
		}
		if strings.HasPrefix(d.ID, prefix) {
			hits = append(hits, d)
		}
	}
	switch len(hits) {
	case 0:
		return Decision{}, core.Errorf("没有编号为 %s 的决定（codecairn decisions 列出编号）", prefix)
	case 1:
		return hits[0], nil
	}
	return Decision{}, core.Errorf("编号 %s 对应好几条决定，多写几位", prefix)
}

// Judge 记下人对一条决定的评价。
func Judge(ws *core.Workspace, d Decision, agree bool, note string) {
	ledger.Append(ws, Log, Judgment{Time: ledger.UTC(), Judge: d.ID, Agree: agree, Note: strings.TrimSpace(note)})
}

// Stat 是一个动作在当前规则版本下的观察结果。
type Stat struct {
	Action   string `json:"action"`
	Rule     string `json:"rule"`
	Observed int    `json:"observed"`
	Judged   int    `json:"judged"`
	Agreed   int    `json:"agreed"`
}

// Rate 是同意率（没人评价过时为 -1）。
func (s Stat) Rate() float64 {
	if s.Judged == 0 {
		return -1
	}
	return float64(s.Agreed) / float64(s.Judged)
}

// Ready 判断可以考虑放开成 auto：人至少看过 MinJudged 条，同意率不低于 MinRate。
func (s Stat) Ready() bool { return s.Judged >= MinJudged && s.Rate() >= MinRate }

// 放开的建议门槛。
const (
	MinJudged = 20
	MinRate   = 0.9
)

// Stats 按动作统计；rules 是各动作当前的规则版本，只统计当前版本的决定。
func (st *State) Stats(rules map[string]string) []Stat {
	by := map[string]*Stat{}
	for _, d := range st.Decisions {
		if r, ok := rules[d.Action]; ok && r != d.Rule {
			continue
		}
		s := by[d.Action]
		if s == nil {
			s = &Stat{Action: d.Action, Rule: d.Rule}
			by[d.Action] = s
		}
		s.Observed++
		if j, ok := st.Judged[d.ID]; ok {
			s.Judged++
			if j.Agree {
				s.Agreed++
			}
		}
	}
	var out []Stat
	for _, s := range by {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Action < out[j].Action })
	return out
}

// Pending 是还没人评价过的决定（新的在前）；action 为空时不限动作。
func (st *State) Pending(action string) []Decision {
	var out []Decision
	for _, d := range st.Decisions {
		if _, ok := st.Judged[d.ID]; ok {
			continue
		}
		if action == "" || d.Action == action {
			out = append(out, d)
		}
	}
	return out
}

// ActionLabel 和 WouldLabel 是给人看的说法。
var (
	ActionLabel = map[string]string{"triage": "分诊", "reverify": "复核", "tune": "补触发词"}
	WouldLabel  = map[string]string{"add-trigger": "补触发词", "merge": "并入条目", "supersede": "替换原句", "archive": "归档候选",
		"expire": "过期归档", "hold": "搁置", "human": "交给人", "stamp": "刷新核实点", "create": "新建条目", "draft": "新建草稿", "dispute": "标注有出入", "promote": "草稿转正", "update": "按代码改正", "dedupe": "去重"}
)

// Label 是“本来会做什么”的说法。
func (d Decision) Label() string {
	if l := WouldLabel[d.Would]; l != "" {
		return l
	}
	return d.Would
}
