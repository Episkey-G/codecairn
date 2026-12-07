package gaps

import (
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

// Sample 是从路由日志里抽出的一道真实评测题：提问之后 Agent 打开了 Expect 这条条目。
type Sample struct {
	Pack, Question, Expect string
	Hinted                 bool // 当时路由已经命中了它
}

// Harvest 从路由日志里抽留作评测的真实提问（gaps.Holdout 为真的那五分之一，tune 从不拿它们调）。
// 期望的条目是提问之后同一会话里第一个被打开的条目。skip 是已经在 holdout.md 里的提问（按 match.Norm 比较）。
func Harvest(ws *core.Workspace, skip map[string]bool) []Sample {
	pack := map[string]string{}
	for _, e := range index.LoadRoute(ws).Entries {
		pack[e.ID] = e.Pack
	}
	recs := Load(ws)
	opened := OpenedAfter(recs)
	seen := map[string]bool{}
	var out []Sample
	for i, r := range recs {
		if r.Event != "prompt" || r.Q == "" || !Holdout(r.Q) || len(opened[i]) == 0 {
			continue
		}
		x := opened[i][0]
		k := strings.Join(strings.Fields(match.Norm(r.Q)), " ")
		if pack[x] == "" || seen[k] || skip[k] {
			continue
		}
		seen[k] = true
		out = append(out, Sample{Pack: pack[x], Question: r.Q, Expect: x, Hinted: contains(r.IDs, x)})
	}
	return out
}

// NormQ 是比较提问是否相同用的写法。
func NormQ(q string) string { return strings.Join(strings.Fields(match.Norm(q)), " ") }
