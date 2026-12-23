package hooks

import (
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

// snapshot 是一次提问里用到的本地状态，每份最多读一遍：路由表、新鲜度和关键词索引。
// 原来同一次提问会把 freshness.json 解析到 4 次、bm25.gob 解析到 3 次、route.json 解析 2 次，
// 条目一多这些重复解析就占了 hook 耗时的一大块。只在一次 hook 调用里有效，不跨调用缓存，
// 所以不会读到旧数据，也不影响 SaveStatus 这类会改返回值的调用方。
type snapshot struct {
	ws      *core.Workspace
	route   *index.Route
	status  *fresh.StatusFile
	bm25    *match.BM25
	bm25Set bool
}

func newSnapshot(ws *core.Workspace) *snapshot { return &snapshot{ws: ws} }

// routes 是路由表（必要时先重建，见 index.LoadRoute）。
func (s *snapshot) routes() *index.Route {
	if s.route == nil {
		s.route = index.LoadRoute(s.ws)
	}
	return s.route
}

// statuses 是巡检记下的条目新鲜度。
func (s *snapshot) statuses() map[string]fresh.EntryStatus {
	if s.status == nil {
		s.status = fresh.LoadStatus(s.ws)
	}
	return s.status.Entries
}

// keywords 是关键词索引；读不到时是 nil，和 index.LoadBM25 一样。
func (s *snapshot) keywords() *match.BM25 {
	if !s.bm25Set {
		s.bm25, s.bm25Set = index.LoadBM25(s.ws), true
	}
	return s.bm25
}
