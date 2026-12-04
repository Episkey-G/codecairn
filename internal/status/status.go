// Package status 汇总知识库的全貌和各环节进度：有哪些知识、哪些过期了、流水线走到哪了、哪些在等人处理。
//
//	知识      各包条目按类别、状态统计；巡检得出的新鲜度；需要复核的、还是草稿的
//	捕获      Stop hook 记下、下次 distill 会处理的会话和自动记忆
//	沉淀      上次 distill 的时间、累计次数和花费
//	待核实    候选卡（按目标条目分组，标出冲突）
//	待确认    Agent 提议的核实
//	效果      提示之后有没有打开、路由漏了哪些
package status

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/proposal"
	"github.com/Episkey-G/codecairn/internal/report"
)

// Entry 是一条条目的概况。
type Entry struct {
	Pack, ID, Title, Type, Kind, Status, VerifiedAt, Fresh, Path string
	Anchored                                                     bool
	Hinted, Followed, Organic                                    int
}

// Status 是知识库的全貌。
type Status struct {
	Root          string
	Packs         []string
	Entries       []Entry
	CheckedAt     string
	Sources       []distill.Source
	DistillRuns   int
	DistillLast   string
	DistillCost   float64
	DistillItems  int
	Candidates    []inbox.Group
	Conflicts     int
	CandidateN    int
	Queued        int // 等自动分诊处理的候选
	Proposals     []*proposal.Proposal
	Efficacy      []string
	FirstOpenSeen bool
}

// Collect 收集全部信息。只读，不调模型、不跑 git。
func Collect(ws *core.Workspace, store *core.Store) (*Status, error) {
	s := &Status{Root: ws.Root, Packs: store.PackDirs(true)}
	entries, err := store.Entries("", true)
	if err != nil {
		return nil, err
	}
	st := fresh.LoadStatus(ws)
	s.CheckedAt = st.CheckedAt
	events := routeEvents(ws)
	since := ledger.ReadMark(ws, ledger.OpensTrackedSince)
	stats := map[string]report.EntryStats{}
	for _, es := range report.Stats(report.SinceOpens(events, since)) {
		stats[es.ID] = es
	}
	for _, e := range entries {
		f := "未巡检"
		if v, ok := st.Entries[e.ID]; ok && v.Status != "" {
			f = v.Status
		}
		anchored := false
		for _, a := range e.Anchors {
			anchored = anchored || len(a.Paths) > 0 || len(a.Watch) > 0
		}
		es := stats[e.ID]
		s.Entries = append(s.Entries, Entry{Pack: e.Pack, ID: e.ID, Title: e.Title(), Type: e.S("type"), Kind: e.S("kind"),
			Status: e.S("status"), VerifiedAt: e.S("verified_at"), Fresh: f, Path: e.Path, Anchored: anchored,
			Hinted: es.Hinted, Followed: es.Followed, Organic: es.Organic})
	}
	s.Sources = distill.New(ws, store, func(string, string, map[string]any) (map[string]any, distill.Usage) { return nil, distill.Usage{} }).PendingSources("")
	eachJSON(ws.State("distill-log.jsonl"), func(d map[string]any) {
		s.DistillRuns++
		if t, _ := d["time"].(string); t > s.DistillLast {
			s.DistillLast = t
		}
		if c, ok := d["cost_usd"].(float64); ok {
			s.DistillCost += c
		}
		if n, ok := d["items"].(float64); ok {
			s.DistillItems += int(n)
		}
	})
	s.Candidates, s.Conflicts, s.CandidateN = inbox.Pending(ws)
	s.Queued = inbox.Queued(ws)
	s.Proposals = proposal.Pending(ws)
	s.Efficacy = report.Efficacy(events, 5, since)
	for _, e := range events {
		s.FirstOpenSeen = s.FirstOpenSeen || e.Kind == "open"
	}
	return s, nil
}

func eachJSON(path string, fn func(map[string]any)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		var d map[string]any
		if json.Unmarshal(sc.Bytes(), &d) == nil {
			fn(d)
		}
	}
}

func routeEvents(ws *core.Workspace) []report.Event {
	var out []report.Event
	eachJSON(ws.State("route-log.jsonl"), func(d map[string]any) {
		var ids []string
		if list, ok := d["ids"].([]any); ok {
			for _, x := range list {
				if s, ok := x.(string); ok {
					ids = append(ids, s)
				}
			}
		}
		t, _ := d["time"].(string)
		k, _ := d["event"].(string)
		sid, _ := d["session_id"].(string)
		out = append(out, report.Event{Time: t, Kind: k, SessionID: sid, IDs: ids})
	})
	return out
}

// NeedsReview 是巡检认为需要人看的条目（CHANGED、GONE、UNKNOWN）。
func (s *Status) NeedsReview() []Entry {
	var out []Entry
	for _, e := range s.Entries {
		if e.Fresh == fresh.Changed || e.Fresh == fresh.Gone || e.Fresh == fresh.Unknown {
			out = append(out, e)
		}
	}
	return out
}

// Drafts 是还没确认的条目。
func (s *Status) Drafts() []Entry {
	var out []Entry
	for _, e := range s.Entries {
		if e.Status == "draft" {
			out = append(out, e)
		}
	}
	return out
}

func countBy(entries []Entry, key func(Entry) string) string {
	m := map[string]int{}
	for _, e := range entries {
		m[key(e)]++
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return m[keys[i]] > m[keys[j]] || (m[keys[i]] == m[keys[j]] && keys[i] < keys[j]) })
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %d", k, m[k])
	}
	return strings.Join(parts, "、")
}

func ids(es []Entry, n int) string {
	var parts []string
	for i, e := range es {
		if i >= n {
			parts = append(parts, fmt.Sprintf("…共 %d 条", len(es)))
			break
		}
		parts = append(parts, e.ID)
	}
	return strings.Join(parts, "、")
}

// Text 是给终端看的概览。
func (s *Status) Text(prog string) string {
	var out []string
	out = append(out, fmt.Sprintf("知识库 %s：%d 个包，%d 条", core.Display(s.Root), len(s.Packs), len(s.Entries)))
	for _, p := range s.Packs {
		var es []Entry
		for _, e := range s.Entries {
			if e.Pack == p {
				es = append(es, e)
			}
		}
		out = append(out, fmt.Sprintf("  %s %d 条：%s ｜ %s", p, len(es), countBy(es, func(e Entry) string { return e.Status }),
			countBy(es, func(e Entry) string { return e.Kind })))
	}
	when := "还没巡检过"
	if s.CheckedAt != "" {
		when = "上次巡检 " + strings.Replace(core.Head(s.CheckedAt, 16), "T", " ", 1)
	}
	out = append(out, fmt.Sprintf("  新鲜度（%s）：%s", when, countBy(s.Entries, func(e Entry) string { return e.Fresh })))
	if nr := s.NeedsReview(); len(nr) > 0 {
		var parts []string
		for _, e := range nr {
			parts = append(parts, e.ID+"（"+e.Fresh+"）")
		}
		out = append(out, "  需要复核："+strings.Join(parts, "、")+fmt.Sprintf(" → `%s check <id>`", prog))
	}
	if d := s.Drafts(); len(d) > 0 {
		out = append(out, fmt.Sprintf("  草稿 %d 条，确认后改成 verified：%s", len(d), ids(d, 8)))
	}

	out = append(out, "", "流水线")
	var sess, mem int
	for _, src := range s.Sources {
		if src.Kind == "session" {
			sess++
		} else {
			mem++
		}
	}
	out = append(out, fmt.Sprintf("  1 捕获：下次沉淀会处理 %d 个来源（会话 %d，自动记忆 %d）", len(s.Sources), sess, mem))
	if s.DistillRuns == 0 {
		out = append(out, fmt.Sprintf("  2 沉淀：还没运行过（`%s distill`，或交给每天的定时任务）", prog))
	} else {
		out = append(out, fmt.Sprintf("  2 沉淀：上次 %s，累计处理 %d 个来源、抽出 %d 条候选，花费 $%.4f",
			strings.Replace(core.Head(s.DistillLast, 16), "T", " ", 1), s.DistillRuns, s.DistillItems, s.DistillCost))
	}
	if s.CandidateN == 0 {
		line := "  3 要你核实的候选：没有"
		if s.Queued > 0 {
			line += fmt.Sprintf("（%d 条等自动分诊）", s.Queued)
		}
		out = append(out, line)
	} else {
		var parts []string
		for i, g := range s.Candidates {
			if i >= 6 {
				parts = append(parts, "…")
				break
			}
			parts = append(parts, fmt.Sprintf("%s %d", g.Target, len(g.Items)))
		}
		line := fmt.Sprintf("  3 要你核实的候选 %d 条（与条目冲突 %d）：%s → `%s inbox`", s.CandidateN, s.Conflicts, strings.Join(parts, "、"), prog)
		if s.Queued > 0 {
			line += fmt.Sprintf("；另有 %d 条等自动分诊", s.Queued)
		}
		out = append(out, line)
	}
	if len(s.Proposals) == 0 {
		out = append(out, "  4 待确认的核实提议：没有")
	} else {
		var parts []string
		for _, p := range s.Proposals {
			parts = append(parts, p.ID)
		}
		out = append(out, fmt.Sprintf("  4 待确认的核实提议 %d 条：%s → `%s confirm`", len(s.Proposals), strings.Join(parts, "、"), prog))
	}
	out = append(out, "")
	out = append(out, s.Efficacy...)
	out = append(out, "", fmt.Sprintf("明细：`%s status --html --open` 生成本地网页（只在本机，不上传）", prog))
	return strings.Join(out, "\n")
}
