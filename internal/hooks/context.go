package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Episkey-G/codecairn/internal/agent"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/match"
)

// ctxKeep 是每个会话记住的前几次提问（只用最近两次）。
const ctxKeep = 2

// viaLead 是不同找法的提示开头（render.Hint 的 reason）。
var viaLead = map[string]string{
	"context": "这句话本身没匹配到，结合本会话前面的提问找到",
	"bm25":    "这句话没按触发词匹配到，按关键词相近程度找到",
}

var unsafeCtxID = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func ctxPath(ws *core.Workspace, sessionID string) string {
	return filepath.Join(ws.State("hook-ctx"), unsafeCtxID.ReplaceAllString(sessionID, "")+".json")
}

// ctxRemember 返回本会话之前记下的提问（旧的在前），并把这次的 q 记上。
// q 为空（log_prompts: off、斜杠命令、太短）时不记；route.context: off 时什么都不读不写。
func ctxRemember(ws *core.Workspace, sessionID, q string) []string {
	if ws.Settings.Route.Context == "off" || sessionID == "" {
		return nil
	}
	p := ctxPath(ws, sessionID)
	var prev []string
	if data, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(data, &prev)
	}
	if q == "" {
		return prev
	}
	next := append(append([]string{}, prev...), q)
	if len(next) > ctxKeep {
		next = next[len(next)-ctxKeep:]
	}
	if data, err := json.Marshal(next); err == nil && os.MkdirAll(filepath.Dir(p), 0o755) == nil {
		_ = os.WriteFile(p, data, 0o644)
	}
	return prev
}

// fallback 在提问字面没命中时再找两次：
//  1. 接上本会话前面的提问（最多两次）再按路由打分匹配：“补进去”“开 MR”自己没有业务词；
//  2. 按关键词相近程度（BM25，含正文）找，门槛设得严，宁可少提示。
//
// 只返回本会话还没提示过的条目（dry 时不看）；都提示过就当没命中，让目录照常出来。
func fallback(ws *core.Workspace, ev *agent.Event, inScope []*match.Entry, prev []string, dry bool) ([]match.Hit, string) {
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
	if cfg.Context != "off" && len(prev) > 0 {
		text := strings.Join(prev, "\n") + "\n" + ev.Text
		if hits := fresh(match.FindText(inScope, text, cfg.TopK, cfg.MinScore, cfg.RelToTop)); len(hits) > 0 {
			return hits, "context"
		}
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
