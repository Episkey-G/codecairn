package gaps

import (
	"encoding/json"

	"github.com/Episkey-G/codecairn/internal/core"
)

// ReviewLog 是 AI 对缺口的判断：state/gap-reviews.jsonl，一次一行。
const ReviewLog = "gap-reviews.jsonl"

// 判断结果。
const (
	ReviewChat  = "chat"  // 不是在问知识：指挥 Agent、汇报进度，或只和当次任务有关
	ReviewNone  = "none"  // 是在问知识，但会话里没有得到有依据的答案
	ReviewFound = "found" // 会话里有答案，已写成候选卡交给分诊核实
)

// Review 是 ReviewLog 的一行。
type Review struct {
	Time     string   `json:"time"`
	Keys     []string `json:"keys"` // 这一类里每条提问的编号：最早的提问过了统计窗口，还能认出是同一类
	Sessions int      `json:"sessions"`
	Verdict  string   `json:"verdict"`
	Card     string   `json:"card,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	CostUSD  float64  `json:"cost_usd,omitempty"`
}

// Keys 是这一类里每条提问的编号。
func (g *Gap) Keys() []string {
	out := make([]string, len(g.Questions))
	for i, q := range g.Questions {
		out[i] = key(q)
	}
	return out
}

// Due 表示这一类要让 AI 看：没看过，或者上次没找到答案、之后又有新会话问过。
func (g *Gap) Due() bool {
	return g.Review == nil || (g.Review.Verdict == ReviewNone && g.Sessions > g.Review.Sessions)
}

// reviews 是每个提问编号最近一次的判断。
func reviews(ws *core.Workspace) map[string]*Review {
	out := map[string]*Review{}
	eachLine(ws.State(ReviewLog), func(b []byte) {
		var r Review
		if json.Unmarshal(b, &r) != nil {
			return
		}
		for _, k := range r.Keys {
			out[k] = &r
		}
	})
	return out
}
