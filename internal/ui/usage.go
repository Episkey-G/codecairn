package ui

import (
	"github.com/Episkey-G/codecairn/internal/ab"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/effect"
	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/report"
	"github.com/Episkey-G/codecairn/internal/schedule"
	"github.com/Episkey-G/codecairn/internal/triage"
	"github.com/Episkey-G/codecairn/internal/tune"
)

// 可观测性的「知识使用」和「问题」两页：都只读本机 .state 里的日志，0 token。

type usageEntry struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Pack     string         `json:"pack"`
	Status   string         `json:"status"`
	Fresh    string         `json:"fresh"`
	Hinted   int            `json:"hinted"`   // 被提示过的会话
	Followed int            `json:"followed"` // 提示后真的打开了
	Organic  int            `json:"organic"`  // 没被提示、Agent 自己打开（路由漏了）
	Catalog  int            `json:"catalog"`  // 没按字面提示，Agent 从给的条目目录里挑中打开
	Opened   int            `json:"opened"`   // 打开过的会话
	Last     string         `json:"last"`     // 最近一次被提示或打开（整份日志里）
	Problems map[string]int `json:"problems"` // 使用反馈的类型 → 次数（窗口内）
	Undone   int            `json:"undone"`   // 窗口内被撤回的自动修改
}

type usagePack struct {
	Pack     string `json:"pack"`
	Entries  int    `json:"entries"`
	Used     int    `json:"used"`
	Hinted   int    `json:"hinted"`
	Followed int    `json:"followed"`
	Organic  int    `json:"organic"`
	Catalog  int    `json:"catalog"`
	Problems int    `json:"problems"`
}

type usageDay struct {
	Day      string `json:"day"`
	Asked    int    `json:"asked"`   // 用户的提问，下面四类之和
	Given    int    `json:"given"`   // 需要知识库，给到了
	Missed   int    `json:"missed"`  // 需要，没给到
	None     int    `json:"none"`    // 不需要，或者知识库里没有
	Unknown  int    `json:"unknown"` // 判断不了（还没开后台找原文）
	Opens    int    `json:"opens"`
	Problems int    `json:"problems"`
}

type problemView struct {
	feedback.Record
	Title   string `json:"title"`
	Outcome string `json:"outcome"`
	State   string `json:"state"` // fixed | pending | logged
}

type undoView struct {
	Time   string `json:"time"`
	Kind   string `json:"kind"` // 分诊 | 复核 | 补触发词
	Entry  string `json:"entry"`
	Title  string `json:"title"`
	What   string `json:"what"`
	Commit string `json:"commit"`
}

type failView struct {
	Time   string `json:"time"`
	Source string `json:"source"` // hook | 定时任务
	Kind   string `json:"kind"`
	Error  string `json:"error"`
}

func windowDays(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("days"))
	switch n {
	case 7, 30, 90:
		return n
	}
	return 30
}

func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	ws, store, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	es, err := entryViews(ws, store, false)
	if err != nil {
		fail(w, err)
		return
	}
	loc, days := locOf(r), windowDays(r)
	now := time.Now()
	since := now.AddDate(0, 0, -days)
	writeJSON(w, buildUsage(ws, es, now, since, days, loc))
}

// effect：知识库帮了多少。读本机的会话记录，第一次几秒，之后按文件修改时间缓存。
func (s *Server) effect(w http.ResponseWriter, r *http.Request) {
	ws, _, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, effect.Build(ws, time.Now(), windowDays(r), locOf(r)))
}

// abResult 是最近一次对照测试（codecairn ab run）的结果；没跑过时返回 {"none": true, "questions": 题数}。
func (s *Server) abResult(w http.ResponseWriter, r *http.Request) {
	ws, _, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	if res := ab.LoadResult(ws); res != nil {
		writeJSON(w, res)
		return
	}
	qs, _ := ab.LoadQuestions(ws)
	writeJSON(w, map[string]any{"none": true, "questions": len(qs), "path": core.Display(ab.QuestionsPath(ws))})
}

func buildUsage(ws *core.Workspace, es []entryView, now, since time.Time, days int, loc *time.Location) map[string]any {
	byID := map[string]*usageEntry{}
	order := []*usageEntry{}
	for _, e := range es {
		t := e.Title
		if e.Name != "" {
			t = e.Name
		}
		u := &usageEntry{ID: e.ID, Title: t, Pack: e.Pack, Status: e.Status, Fresh: e.Fresh, Problems: map[string]int{}}
		byID[e.ID] = u
		order = append(order, u)
	}
	title := func(id string) string {
		if u := byID[id]; u != nil {
			return u.Title
		}
		return ""
	}

	// 每天的格子，按浏览器所在时区
	dayIdx := map[string]int{}
	daily := make([]usageDay, 0, days)
	start := now.In(loc).AddDate(0, 0, -(days - 1))
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		dayIdx[d] = i
		daily = append(daily, usageDay{Day: d})
	}
	day := func(t time.Time) *usageDay {
		if i, ok := dayIdx[t.In(loc).Format("2006-01-02")]; ok {
			return &daily[i]
		}
		return nil
	}

	recs := gaps.Load(ws)
	needs, needFrom := gaps.Needs(recs)
	prevSince := since.AddDate(0, 0, -days) // 上一个同样长的时间段，用来比较问题变多还是变少
	locateCost := 0.0
	var evs []report.Event
	sessions := map[string]bool{}
	tot := map[string]int{}
	var logSince time.Time
	injectBySession := map[string]int{} // 每个会话 hook 注入的总字数（只算记了字数的日志）
	for i, rec := range recs {
		if logSince.IsZero() || rec.T.Before(logSince) {
			logSince = rec.T
		}
		if rec.Event == "prompt" || rec.Event == "tool" || rec.Event == "open" {
			for _, id := range rec.IDs {
				if u := byID[id]; u != nil {
					if ts := rec.T.UTC().Format(time.RFC3339); ts > u.Last {
						u.Last = ts
					}
				}
			}
		}
		if rec.T.Before(since) {
			if gaps.Asked(rec) && !rec.T.Before(prevSince) {
				tot["prev_asked"]++
			}
			continue
		}
		evs = append(evs, report.Event{Time: rec.T.UTC().Format(time.RFC3339), Kind: rec.Event, SessionID: rec.SessionID, IDs: rec.IDs})
		if len(rec.CatalogIDs) > 0 {
			evs = append(evs, report.Event{Time: rec.T.UTC().Format(time.RFC3339), Kind: "catalog", SessionID: rec.SessionID, IDs: rec.CatalogIDs})
		}
		if rec.SessionID != "" {
			sessions[rec.SessionID] = true
		}
		if rec.Chars > 0 {
			tot["inject_chars"] += rec.Chars
			tot["injects"]++
			injectBySession[rec.SessionID] += rec.Chars
		}
		d := day(rec.T)
		switch rec.Event {
		case "locate":
			tot["locate_runs"]++
			if len(rec.IDs) > 0 {
				tot["locate_found"]++
			}
			locateCost += rec.Usage.CostUSD
		case "prompt":
			tot["prompts"]++
			need := needs[i]
			if need == gaps.NeedAuto {
				tot["auto"]++
				break
			}
			tot["asked"]++
			if !rec.T.Before(needFrom) {
				tot["need_"+string(need)]++
			}
			if d != nil {
				d.Asked++
				switch need {
				case gaps.NeedGiven:
					d.Given++
				case gaps.NeedMissed:
					d.Missed++
				case gaps.NeedNone:
					d.None++
				default:
					d.Unknown++
				}
			}
		case "tool":
			if len(rec.IDs) > 0 && rec.Via == "locate" {
				tot["locate_injects"]++
			} else if len(rec.IDs) > 0 {
				tot["tool_hints"]++
			}
		case "open":
			tot["opens"]++
			if d != nil {
				d.Opens++
			}
		}
	}
	for _, st := range report.Stats(evs) {
		if u := byID[st.ID]; u != nil {
			u.Hinted, u.Followed, u.Organic, u.Catalog = st.Hinted, st.Followed, st.Organic, st.Catalog
		}
		tot["hinted"] += st.Hinted
		tot["followed"] += st.Followed
		tot["organic"] += st.Organic
		tot["catalog"] += st.Catalog
	}
	// 注入量：每个有注入的会话合计多少字，给中位数和最多的一个
	if len(injectBySession) > 0 {
		per := make([]int, 0, len(injectBySession))
		for _, n := range injectBySession {
			per = append(per, n)
		}
		sort.Ints(per)
		tot["inject_sessions"] = len(per)
		tot["inject_chars_median"] = per[len(per)/2]
		tot["inject_chars_max"] = per[len(per)-1]
	}
	// 打开过的会话数（不管提示没提示）
	type sk struct{ sid, id string }
	opened := map[sk]bool{}
	for _, e := range evs {
		if e.Kind == "open" {
			for _, id := range e.IDs {
				opened[sk{e.SessionID, id}] = true
			}
		}
	}
	for k := range opened {
		if u := byID[k.id]; u != nil {
			u.Opened++
		}
	}

	// 问题：使用反馈
	feedback.Sync(ws)
	route := index.LoadRoute(ws)
	tri := feedback.TriageByCard(ws)
	sinceS := since.UTC().Format("2006-01-02T15:04:05Z")
	problems := []problemView{}
	byType, byState, prevByType := map[string]int{}, map[string]int{}, map[string]int{}
	for _, rec := range feedback.Recent(ws, prevSince.UTC().Format("2006-01-02T15:04:05Z")) {
		if rec.Type == "ok" {
			continue
		}
		if rec.Time < sinceS {
			prevByType[rec.Type]++
			continue
		}
		text, state := feedback.Status(ws, rec, route, tri)
		byType[rec.Type]++
		byState[state]++
		if u := byID[rec.Entry]; u != nil {
			u.Problems[rec.Type]++
		}
		if t, err := parseTime(rec.Time); err == nil {
			if d := day(t); d != nil {
				d.Problems++
			}
		}
		if len(problems) < 300 {
			problems = append(problems, problemView{Record: rec, Title: title(rec.Entry), Outcome: text, State: state})
		}
	}

	// 被撤回的自动修改：AI 改错了、被人撤回的
	undos := []undoView{}
	addUndo := func(t, kind, id, what, commit string) {
		tt, err := parseTime(t)
		if err != nil || tt.Before(since) {
			return
		}
		if u := byID[id]; u != nil {
			u.Undone++
		}
		undos = append(undos, undoView{Time: t, Kind: kind, Entry: id, Title: title(id), What: what, Commit: commit})
	}
	eachJSON(ws.State(inbox.TriageLog), func(d map[string]any) {
		if str(d, "action") == "undo" {
			addUndo(str(d, "time"), "分诊", str(d, "target"), str(d, "reason")+"："+core.Head(str(d, "claim"), 80), str(d, "commit"))
		}
	})
	eachJSON(ws.State(triage.ReverifyLog), func(d map[string]any) {
		if str(d, "action") == "undo" {
			addUndo(str(d, "time"), "复核", str(d, "id"), str(d, "reason"), str(d, "commit"))
		}
	})
	eachJSON(ws.State(tune.UndoLog), func(d map[string]any) {
		addUndo(str(d, "time"), "补触发词", str(d, "id"), "撤回触发词“"+str(d, "phrase")+"”", str(d, "commit"))
	})
	sort.Slice(undos, func(i, j int) bool { return undos[i].Time > undos[j].Time })

	// 运行出错：hook（永远放行，只记在这里）和定时任务
	fails := []failView{}
	eachJSON(ws.State("hook-errors.jsonl"), func(d map[string]any) {
		if t, err := parseTime(str(d, "time")); err == nil && !t.Before(since) {
			fails = append(fails, failView{Time: str(d, "time"), Source: "hook", Kind: str(d, "kind"), Error: str(d, "error")})
		}
	})
	runs, runFails := 0, 0
	eachJSON(ws.State(schedule.RunsLog), func(d map[string]any) {
		t, err := parseTime(str(d, "at"))
		if err != nil || t.Before(since) {
			return
		}
		runs++
		if ok, _ := d["ok"].(bool); !ok {
			runFails++
			for _, e := range strings.Split(str(d, "error"), "；") {
				kind, msg, found := strings.Cut(e, "：")
				if !found {
					kind, msg = "", e
				}
				fails = append(fails, failView{Time: str(d, "at"), Source: "定时任务", Kind: kind, Error: msg})
			}
		}
	})
	if runs == 0 { // 升级前没有历次记录：至少看最近一次
		if l := schedule.LoadLast(ws); l != nil && !l.OK {
			if t, err := parseTime(l.At); err == nil && !t.Before(since) {
				runs, runFails = 1, 1
				fails = append(fails, failView{Time: l.At, Source: "定时任务", Error: l.Error})
			}
		}
	}
	sort.Slice(fails, func(i, j int) bool {
		a, _ := parseTime(fails[i].Time)
		b, _ := parseTime(fails[j].Time)
		return a.After(b)
	})
	if len(fails) > 100 {
		fails = fails[:100]
	}

	// 花费：沉淀、使用反馈、分诊、复核
	cost := map[string]float64{}
	eachJSON(ws.State("distill-log.jsonl"), func(d map[string]any) {
		if t, err := parseTime(str(d, "time")); err == nil && !t.Before(since) {
			c, _ := d["cost_usd"].(float64)
			if strings.HasPrefix(str(d, "source"), "使用反馈") {
				cost["feedback"] += c
			} else {
				cost["distill"] += c
			}
		}
	})
	cost["locate"] = locateCost
	for k, name := range map[string]string{"triage": inbox.TriageLog, "reverify": triage.ReverifyLog} {
		eachJSON(ws.State(name), func(d map[string]any) {
			if t, err := parseTime(str(d, "time")); err == nil && !t.Before(since) {
				c, _ := d["cost_usd"].(float64)
				cost[k] += c
			}
		})
	}

	// 分类
	packs := map[string]*usagePack{}
	var pnames []string
	used := 0
	for _, u := range order {
		p := packs[u.Pack]
		if p == nil {
			p = &usagePack{Pack: u.Pack}
			packs[u.Pack] = p
			pnames = append(pnames, u.Pack)
		}
		p.Entries++
		if u.Hinted+u.Opened > 0 {
			p.Used++
			used++
		}
		p.Hinted += u.Hinted
		p.Followed += u.Followed
		p.Organic += u.Organic
		p.Catalog += u.Catalog
		for _, n := range u.Problems {
			p.Problems += n
		}
	}
	packList := make([]usagePack, 0, len(pnames))
	for _, n := range pnames {
		packList = append(packList, *packs[n])
	}
	sort.SliceStable(packList, func(i, j int) bool {
		return packList[i].Hinted+packList[i].Organic > packList[j].Hinted+packList[j].Organic
	})
	entries := make([]usageEntry, 0, len(order))
	for _, u := range order {
		entries = append(entries, *u)
	}
	tot["sessions"] = len(sessions)
	tot["entries"] = len(order)
	tot["entries_used"] = used
	tot["runs"], tot["run_fails"] = runs, runFails

	stampOf := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	if logSince.IsZero() || logSince.After(prevSince) { // 上一段时间没记全，不比
		prevByType, tot["prev_asked"] = nil, 0
	}
	needS := ""
	if needFrom.After(since) {
		needS = stampOf(needFrom)
	}
	return map[string]any{
		"days": days, "since": sinceS, "log_since": stampOf(logSince), "need_since": needS, "log_prompts": ws.Settings.Route.LogPrompts,
		"dormant_days": ws.Settings.Fresh.DormantDays, "feedback_auto": ws.Settings.Feedback.Auto,
		"totals": tot, "daily": daily, "packs": packList, "entries": entries,
		"problems": problems, "by_type": byType, "prev_by_type": prevByType, "by_state": byState, "undos": undos, "fails": fails, "cost": cost,
	}
}
