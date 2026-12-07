package ui

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/proposal"
	"github.com/Episkey-G/codecairn/internal/report"
)

// 界面读的数据全部来自知识库目录里已有的文件：条目、freshness.json、候选卡、提议、state 下的日志。
// 这里只读，不写任何东西。

type anchorView struct {
	Repo     string      `json:"repo"`
	Local    string      `json:"local"`
	Paths    []string    `json:"paths"`
	Verified string      `json:"verified"`
	Status   string      `json:"status"`
	Commits  int         `json:"commits"`
	Note     string      `json:"note"`
	Claims   []claimView `json:"claims"`
}

type claimView struct {
	Text        string `json:"text"`
	File        string `json:"file"`
	Fingerprint string `json:"fingerprint"`
}

type entryView struct {
	ID         string       `json:"id"`
	Pack       string       `json:"pack"`
	Name       string       `json:"name"`
	Title      string       `json:"title"`
	Subject    string       `json:"subject"`
	SubjectKey string       `json:"subject_key"`
	Aliases    []string     `json:"aliases"`
	Naming     []string     `json:"naming"`
	Type       string       `json:"type"`
	Kind       string       `json:"kind"`
	Status     string       `json:"status"`
	VerifiedAt string       `json:"verified_at"`
	VerifiedBy string       `json:"verified_by"`
	Fresh      string       `json:"fresh"`
	CheckedAt  string       `json:"checked_at"`
	Scope      string       `json:"scope"`
	Path       string       `json:"path"`
	Triggers   []string     `json:"triggers"`
	Anchors    []anchorView `json:"anchors"`
	Hinted     int          `json:"hinted"`
	Followed   int          `json:"followed"`
	Body       string       `json:"body,omitempty"`
}

// meta 读一个字符串字段；没写时是空串（e.S 沿用 Python 的 "None"）。
func meta(e *core.Entry, k string) string {
	if e.Meta.Get(k) == nil {
		return ""
	}
	return e.S(k)
}

func entryViews(ws *core.Workspace, store *core.Store, withBody bool) ([]entryView, error) {
	entries, err := store.Entries("", false)
	if err != nil {
		return nil, err
	}
	st := fresh.LoadStatus(ws)
	stats := map[string]report.EntryStats{}
	for _, s := range report.Stats(routeEvents(ws)) {
		stats[s.ID] = s
	}
	out := make([]entryView, 0, len(entries))
	for _, e := range entries {
		es, ok := st.Entries[e.ID]
		v := entryView{ID: e.ID, Pack: e.Pack, Title: e.Title(), Type: meta(e, "type"), Kind: meta(e, "kind"),
			Status: meta(e, "status"), VerifiedAt: meta(e, "verified_at"), VerifiedBy: meta(e, "verified_by"),
			Scope: meta(e, "scope"), Path: core.Display(e.Path), Triggers: e.Triggers(), Fresh: "UNKNOWN",
			Hinted: stats[e.ID].Hinted, Followed: stats[e.ID].Followed, Name: e.Name(), Aliases: e.Aliases(),
			Naming: ws.NamingProblems(e.Pack, e.ID)}
		v.SubjectKey, v.Subject = ws.Subject(e.Pack, e.ID)
		if v.Aliases == nil {
			v.Aliases = []string{}
		}
		if v.Naming == nil {
			v.Naming = []string{}
		}
		if v.Triggers == nil {
			v.Triggers = []string{}
		}
		if ok && es.Status != "" {
			v.Fresh, v.CheckedAt = es.Status, es.CheckedAt
		}
		byRepo := map[string]fresh.AnchorStatus{}
		if ok {
			for _, a := range es.Anchors {
				byRepo[a.Repo] = a
			}
		}
		for _, a := range e.Anchors {
			av := anchorView{Repo: a.Repo, Local: core.Display(ws.Repos[a.Repo]), Paths: a.Paths, Verified: a.Verified,
				Status: byRepo[a.Repo].Status, Commits: byRepo[a.Repo].Commits, Note: byRepo[a.Repo].Note, Claims: []claimView{}}
			if av.Paths == nil {
				av.Paths = []string{}
			}
			for _, c := range a.Claims {
				av.Claims = append(av.Claims, claimView{c.Text, c.File, c.Fingerprint})
			}
			v.Anchors = append(v.Anchors, av)
		}
		if v.Anchors == nil {
			v.Anchors = []anchorView{}
		}
		if withBody {
			v.Body = e.Body()
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pack != out[j].Pack {
			return out[i].Pack < out[j].Pack
		}
		if out[i].SubjectKey != out[j].SubjectKey {
			return out[i].SubjectKey < out[j].SubjectKey
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ---------- 候选卡和提议 ----------

type candItem struct {
	Claim      string `json:"claim"`
	Target     string `json:"target"`
	Tag        string `json:"tag"`
	Conflict   bool   `json:"conflict"`
	Confidence string `json:"confidence"`
	Note       string `json:"note"`
	Evidence   string `json:"evidence"`
	// Why 是自动分诊把它交给人的原因（代码查不到依据、建议新建条目……）；没分诊过为空
	Why string `json:"why,omitempty"`
}

type cardView struct {
	File    string     `json:"file"`
	Source  string     `json:"source"`
	Created string     `json:"created"`
	Items   []candItem `json:"items"`
}

var (
	itemRe   = regexp.MustCompile("(?m)^- \\*\\*结论\\*\\*：(.+)\n  - 目标：`([^`]+)`（([^，]*)，置信度 ([^）]+)）(?:：(.*))?\n  - 证据：(.*)")
	frontKey = regexp.MustCompile(`(?m)^(status|source|created): *(.*)$`)
)

func cards(ws *core.Workspace) []cardView {
	d := inbox.CardsDir(ws)
	des, _ := os.ReadDir(d)
	out := []cardView{}
	resolved, triaged := inbox.Resolved(ws), inbox.Triaged(ws)
	why := map[string]string{}
	eachJSON(ws.State(inbox.TriageLog), func(r map[string]any) {
		if id, _ := r["id"].(string); id != "" && r["action"] == "human" {
			why[id], _ = r["reason"].(string)
		}
	})
	for _, de := range des {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(d, de.Name()))
		if err != nil {
			continue
		}
		text := string(data)
		meta := map[string]string{}
		for _, m := range frontKey.FindAllStringSubmatch(text, 3) {
			meta[m[1]] = strings.TrimSpace(m[2])
		}
		if meta["status"] != "pending" {
			continue
		}
		cv := cardView{File: de.Name(), Source: meta["source"], Created: meta["created"], Items: []candItem{}}
		for _, m := range itemRe.FindAllStringSubmatch(text, -1) {
			id := inbox.ClaimID(de.Name(), m[1])
			if resolved[id] != "" || !inbox.NeedsHuman(ws, triaged, id) { // 自动分诊已经处理掉了，或者还在等它处理
				continue
			}
			cv.Items = append(cv.Items, candItem{Claim: m[1], Target: m[2], Tag: strings.TrimSpace(strings.TrimPrefix(m[3], "⚠")),
				Conflict: strings.Contains(m[3], "冲突"), Confidence: m[4], Note: m[5], Evidence: m[6], Why: why[id]})
		}
		if len(cv.Items) > 0 {
			out = append(out, cv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

type proposalView struct {
	ID       string `json:"id"`
	Pack     string `json:"pack"`
	Created  string `json:"created"`
	Proposer string `json:"proposer"`
	Note     string `json:"note"`
}

func proposals(ws *core.Workspace) []proposalView {
	out := []proposalView{}
	for _, p := range proposal.Pending(ws) {
		out = append(out, proposalView{p.ID, p.Pack, p.Created, p.Proposer, p.Note})
	}
	return out
}

// ---------- state 下的日志 ----------

func eachJSON(path string, fn func(map[string]any)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var d map[string]any
		if json.Unmarshal(sc.Bytes(), &d) == nil {
			fn(d)
		}
	}
}

func str(d map[string]any, k string) string { s, _ := d[k].(string); return s }

func strs(v any) []string {
	xs, _ := v.([]any)
	out := []string{}
	for _, x := range xs {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// routeEvents 读路由日志；改过名的条目，旧 id 记的提示和打开算到新 id 上。
func routeEvents(ws *core.Workspace) []report.Event {
	var evs []report.Event
	all, _ := (&core.Store{WS: ws}).Entries("", false)
	resolve := core.Resolve(all)
	eachJSON(ws.State("route-log.jsonl"), func(d map[string]any) {
		ids := strs(d["ids"])
		for i, id := range ids {
			ids[i] = resolve(id)
		}
		evs = append(evs, report.Event{Time: str(d, "time"), Kind: str(d, "event"), SessionID: str(d, "session_id"), IDs: ids})
	})
	return evs
}

// tail 读一个 jsonl 的最后 n 行（新的在前）。
func tail(path string, n int) []map[string]any {
	var all []map[string]any
	eachJSON(path, func(d map[string]any) { all = append(all, d) })
	if len(all) > n {
		all = all[len(all)-n:]
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if all == nil {
		all = []map[string]any{}
	}
	return all
}

type distillRun struct {
	Time         string  `json:"time"`
	Sources      int     `json:"sources"`
	Items        int     `json:"items"`
	CostUSD      float64 `json:"cost_usd"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CacheRead    int     `json:"cache_read_input_tokens"`
	CacheWrite   int     `json:"cache_creation_input_tokens"`
}

// distillRuns 把 distill-log 里的逐来源记录按运行聚合：相邻记录间隔不到 30 分钟算同一次运行。
func distillRuns(ws *core.Workspace, loc *time.Location) (runs []distillRun, daily map[string]float64, tokens bool) {
	daily = map[string]float64{}
	var last time.Time
	eachJSON(ws.State("distill-log.jsonl"), func(d map[string]any) {
		ts := str(d, "time")
		t, err := parseTime(ts)
		if err != nil {
			return
		}
		cost, _ := d["cost_usd"].(float64)
		items, _ := d["items"].(float64)
		num := func(k string) int { v, _ := d[k].(float64); return int(v) }
		if _, ok := d["input_tokens"]; ok {
			tokens = true
		}
		daily[t.In(loc).Format("2006-01-02")] += cost
		if len(runs) == 0 || t.Sub(last) > 30*time.Minute {
			runs = append(runs, distillRun{Time: ts})
		}
		r := &runs[len(runs)-1]
		r.Sources++
		r.Items += int(items)
		r.CostUSD += cost
		r.InputTokens += num("input_tokens")
		r.OutputTokens += num("output_tokens")
		r.CacheRead += num("cache_read_input_tokens")
		r.CacheWrite += num("cache_creation_input_tokens")
		last = t
	})
	for i, j := 0, len(runs)-1; i < j; i, j = i+1, j-1 {
		runs[i], runs[j] = runs[j], runs[i]
	}
	if runs == nil {
		runs = []distillRun{}
	}
	return runs, daily, tokens
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02T15:04:05", s, time.Local)
}

// pendingCaptures 数上次沉淀之后捕获、还没沉淀的会话。
func pendingCaptures(ws *core.Workspace, since time.Time) int {
	n := 0
	eachJSON(ws.State("capture.jsonl"), func(d map[string]any) {
		if t, err := parseTime(str(d, "time")); err == nil && t.After(since) {
			n++
		}
	})
	return n
}

// hourly 统计最近 24 小时每小时的提示次数：有条目被提示的、没有匹配的。
func hourly(ws *core.Workspace, now time.Time, loc *time.Location) []map[string]any {
	l := now.In(loc)
	start := time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), 0, 0, 0, loc).Add(-23 * time.Hour)
	hit, miss := make([]int, 24), make([]int, 24)
	eachJSON(ws.State("route-log.jsonl"), func(d map[string]any) {
		ev := str(d, "event")
		if ev != "prompt" && ev != "tool" {
			return
		}
		t, err := parseTime(str(d, "time"))
		if err != nil || t.Before(start) {
			return
		}
		i := int(t.Sub(start) / time.Hour)
		if i < 0 || i >= 24 {
			return
		}
		if len(strs(d["ids"])) > 0 {
			hit[i]++
		} else {
			miss[i]++
		}
	})
	out := make([]map[string]any, 24)
	for i := range out {
		out[i] = map[string]any{"hour": start.Add(time.Duration(i) * time.Hour).In(loc).Format("15:04"), "at": start.Add(time.Duration(i) * time.Hour).UTC().Format(time.RFC3339), "hit": hit[i], "miss": miss[i]}
	}
	return out
}
