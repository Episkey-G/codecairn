package hooks

import (
	"fmt"
	"strings"

	"github.com/Episkey-G/codecairn/internal/agent"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/match"
)

// viaLead 是不同找法的提示开头（render.Hint 的 reason）。
var viaLead = map[string]string{
	"bm25": "这句话没按触发词匹配到，按关键词相近程度找到",
}

// fallback 在提问字面没命中时按关键词相近程度（BM25，含正文）再找一次，门槛设得严，宁可少提示。
// 只返回本会话还没提示过的条目（dry 时不看）；都提示过就当没命中，让目录照常出来。
//
// 试过“接上本会话前两次提问再匹配”（“补进去”“开 MR”这类短句）：30 天真实提问回放里只触发 5 次、一次没指对，
// 因为这类追问要的条目多半前面已经提示过了，所以没有做。
func fallback(ws *core.Workspace, ev *agent.Event, inScope []*match.Entry, dry bool) ([]match.Hit, string) {
	cfg := ws.Settings.Route
	fresh := func(hits []match.Hit) []match.Hit {
		if dry || ev.SessionID == "" || len(hits) == 0 {
			return hits
		}
		seen := ledger.Seen(ws, ev.SessionID)
		var out []match.Hit
		for _, h := range hits {
			if !seen[h.Entry.ID] {
				out = append(out, h)
			}
		}
		return out
	}
	if cfg.BM25 == "off" {
		return nil, ""
	}
	idx := index.LoadBM25(ws)
	if idx == nil {
		return nil, ""
	}
	byID := map[string]*match.Entry{}
	allowed := map[string]bool{}
	for _, e := range inScope {
		byID[e.ID], allowed[e.ID] = e, true
	}
	var hits []match.Hit
	for _, h := range idx.Search(ev.Text, allowed, cfg.BM25Min, cfg.BM25MinTerms, cfg.TopK) {
		if len(hits) > 0 && h.Score < hits[0].Score*cfg.RelToTop {
			break
		}
		hits = append(hits, match.Hit{Score: h.Score, Entry: byID[h.ID], Why: []string{"关键词:" + strings.Join(h.Terms, "/"), fmt.Sprintf("BM25 %.1f", h.Score)}})
	}
	if hits = fresh(hits); len(hits) > 0 {
		return hits, "bm25"
	}
	return nil, ""
}
