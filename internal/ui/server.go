// Package ui 是 `codecairn ui`：只在本机监听的网页，用来看整个知识库、审候选、看运行状态。
//
// 页面和数据都来自同一个二进制：静态文件用 go:embed 打进去，数据由 /api/* 现读知识库目录里的文件，
// 文件变了通过 /api/events（SSE）通知页面重新拉。不加数据库，不常驻，关掉就没了。
package ui

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/lint"
	"github.com/Episkey-G/codecairn/internal/organize"
	"github.com/Episkey-G/codecairn/internal/report"
	"github.com/Episkey-G/codecairn/internal/schedule"
	"github.com/Episkey-G/codecairn/internal/triage"
)

//go:embed web
var webFS embed.FS

// Server 持有启动时选中的知识库和登记过的所有知识库。
type Server struct {
	Current string // 启动时的知识库根目录
	// Token 非空时开放 /api/act/* 写操作，请求头 X-Codecairn-Token 要和它一致。
	// 只在人从终端启动 ui 时生成，令牌只出现在终端输出和打开的浏览器地址里，Agent 在子进程里启动的 ui 永远只读。
	Token string
	addr  string
}

type wsInfo struct {
	Name    string   `json:"name"`
	Root    string   `json:"root"`
	Match   []string `json:"match"`
	Owners  []string `json:"owners"` // 自动认的组织（登记仓库的 remote 推出来的）
	Current bool     `json:"current"`
}

func (s *Server) workspaces() []wsInfo {
	var out []wsInfo
	seen := map[string]bool{}
	for _, w := range core.LoadWorkspaces() {
		seen[w.Root] = true
		m := make([]string, 0, len(w.Match))
		for _, d := range w.Match {
			m = append(m, core.Display(d))
		}
		owners := core.Owners(w)
		if owners == nil {
			owners = []string{}
		}
		out = append(out, wsInfo{w.Name, w.Root, m, owners, w.Root == s.Current})
	}
	if !seen[s.Current] {
		out = append([]wsInfo{{filepath.Base(s.Current), s.Current, []string{}, []string{}, true}}, out...)
	}
	return out
}

// open 按请求里的 ws（知识库名）打开知识库；没给或找不到时用启动时的那个。
// locOf 是看页面的人所在的时区：浏览器每次请求带上 tz（IANA 名）。
// 不跟 ui 进程的 TZ 走：终端里的 TZ 可能和系统、浏览器不一样，按小时、按天分桶会整体错位。
func locOf(r *http.Request) *time.Location {
	if name := r.URL.Query().Get("tz"); name != "" {
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.Local
}

func (s *Server) open(r *http.Request) (*core.Workspace, *core.Store, error) {
	root := s.Current
	if name := r.URL.Query().Get("ws"); name != "" {
		for _, w := range s.workspaces() {
			if w.Name == name {
				root = w.Root
			}
		}
	}
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		return nil, nil, err
	}
	return ws, &core.Store{WS: ws}, nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// localOnly 只接受本机地址的 Host，挡住 DNS 重绑定；只允许 GET。
func (s *Server) localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.allowWrite(r) {
				http.Error(w, "read-only", http.StatusMethodNotAllowed)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Handler 返回整个站点的路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.workspaces()) })
	mux.HandleFunc("/api/overview", s.overview)
	mux.HandleFunc("/api/entries", s.entries)
	mux.HandleFunc("/api/entry", s.entry)
	mux.HandleFunc("/api/history", s.history)
	mux.HandleFunc("/api/inbox", s.inbox)
	mux.HandleFunc("/api/obs", s.obs)
	mux.HandleFunc("/api/usage", s.usage)
	mux.HandleFunc("/api/effect", s.effect)
	mux.HandleFunc("/api/ab", s.abResult)
	mux.HandleFunc("/api/lint", s.lint)
	mux.HandleFunc("/api/models", s.models)
	mux.HandleFunc("/api/events", s.events)
	mux.HandleFunc("/api/session", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]bool{"writable": s.Token != ""}) })
	mux.HandleFunc("/api/act/provider-models", s.actData(func(ws *core.Workspace, _ *core.Store, q actReq) (any, error) { return s.fetchModels(ws, q) }))
	for name, fn := range s.actions() {
		mux.HandleFunc("/api/act/"+name, s.act(fn))
	}
	return s.localOnly(mux)
}

func freshCounts(es []entryView) map[string]int {
	c := map[string]int{"FRESH": 0, "TOUCHED": 0, "CHANGED": 0, "GONE": 0, "UNKNOWN": 0}
	for _, e := range es {
		c[e.Fresh]++
	}
	return c
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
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
	cs := cards(ws)
	nCand, nConf := 0, 0
	for _, c := range cs {
		for _, it := range c.Items {
			nCand++
			if it.Conflict {
				nConf++
			}
		}
	}
	runs, _, _ := distillRuns(ws, locOf(r))
	var lastRun time.Time
	if len(runs) > 0 {
		lastRun, _ = parseTime(runs[0].Time)
	}
	writeJSON(w, map[string]any{
		"root": core.Display(ws.Root), "entries": len(es), "fresh": freshCounts(es),
		"candidates": nCand, "conflicts": nConf, "proposals": len(proposals(ws)),
		"captured": pendingCaptures(ws, lastRun), "last_distill": runs, "checked_at": fresh.LoadStatus(ws).CheckedAt,
		"queue": queue(es, cs), "packs": packViews(ws, store, es, time.Now()), "activity": activity(ws, 30),
	})
}

func queue(es []entryView, cs []cardView) []map[string]string {
	q := []map[string]string{}
	for _, e := range es {
		if e.Fresh == "CHANGED" || e.Fresh == "GONE" {
			q = append(q, map[string]string{"kind": "review", "title": e.Title, "id": e.ID, "pack": e.Pack})
		}
	}
	for _, c := range cs {
		for i, it := range c.Items {
			if it.Conflict {
				q = append(q, map[string]string{"kind": "conflict", "title": it.Claim, "id": fmt.Sprintf("%s#%d", c.File, i)})
			}
		}
	}
	for _, e := range es {
		if e.Status == "draft" {
			q = append(q, map[string]string{"kind": "draft", "title": e.Title, "id": e.ID, "pack": e.Pack})
		}
	}
	return q
}

func (s *Server) entries(w http.ResponseWriter, r *http.Request) {
	ws, store, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	es, err := entryViews(ws, store, true)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, es)
}

func (s *Server) entry(w http.ResponseWriter, r *http.Request) {
	ws, store, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	es, err := entryViews(ws, store, true)
	if err != nil {
		fail(w, err)
		return
	}
	id, pack := r.URL.Query().Get("id"), r.URL.Query().Get("pack")
	for _, e := range es {
		if e.ID == id && (pack == "" || e.Pack == pack) {
			writeJSON(w, e)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	ws, _, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"cards": cards(ws), "proposals": proposals(ws), "queued": inbox.Queued(ws)})
}

func (s *Server) obs(w http.ResponseWriter, r *http.Request) {
	ws, store, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	loc := locOf(r)
	runs, daily, tokens := distillRuns(ws, loc)
	days := make([]map[string]any, 0, 14)
	now := time.Now().In(loc)
	for i := 13; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format("2006-01-02")
		days = append(days, map[string]any{"day": d, "cost_usd": daily[d]})
	}
	es, _ := entryViews(ws, store, false)
	titles := map[string]string{}
	for _, e := range es {
		t := e.Title
		if e.Name != "" {
			t = e.Name
		}
		titles[e.ID] = t
		for _, a := range e.Aliases {
			titles[a] = t + "（旧名，现在是 " + e.ID + "）"
		}
	}
	stats := report.Stats(routeEvents(ws))
	sort.Slice(stats, func(i, j int) bool { return stats[i].Hinted > stats[j].Hinted })
	q := triage.LoadQueue(ws, store, now)
	tc := ws.Settings.Triage
	writeJSON(w, map[string]any{
		"triage": map[string]any{"max_usd_per_day": core.MaxUSDPerDay(), "max_items": tc.MaxItems, "mode": decide.Mode(tc.Mode, tc.Auto),
			"pending": q.Pending, "per_item": q.PerItem, "stale": q.Stale, "per_stale": q.PerStale, "today": q.Today, "timer": timerView(ws), "config": core.Display(core.UserConfigPath())},
		"hourly": hourly(ws, now, loc), "route": tail(ws.State("route-log.jsonl"), 200),
		"errors": tail(ws.State("hook-errors.jsonl"), 50), "runs": runs, "daily_cost": days,
		"has_tokens": tokens, "efficacy": stats, "titles": titles,
		"budget_per_call": ws.Settings.Distill.BudgetPerCall, "model": ws.Settings.Distill.Model,
		"month_spent": distill.MonthSpent(ws, now), "monthly_budget": ws.Settings.Distill.MonthlyBudgetUSD,
		"on_budget_exceeded": onExceeded(ws.Settings.Distill.OnBudgetExceeded),
		"days_in_month":      time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, now.Location()).Day(), "day_of_month": now.Day(),
	})
}

func onExceeded(v string) string {
	if v == "warn" {
		return "warn"
	}
	return "pause"
}

// lint 是 0 token 的结构体检：过期、草稿、没有触发词、从没被提示过、Agent 自己去读却没被提示（路由漏了）、
// 被作用域拦下的命中、和现有条目冲突的候选。
func (s *Server) lint(w http.ResponseWriter, r *http.Request) {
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
	type finding struct {
		Kind     string `json:"kind"`
		ID       string `json:"id"`
		Title    string `json:"title"`
		Detail   string `json:"detail"`
		Decision string `json:"decision,omitempty"` // 观察档的决定编号：页面上可以标同意或不同意
		// 处理到哪了：空 = 要人看；done = AI 已经处理完（写进条目、已修好、搁置或只记录）；
		// auto = 排队等 AI 处理（分诊、复核、看缺口）；wait = 只出现过一次，再出现才处理；tip = 可选的整理建议。
		// 页面默认只列空的，侧栏也只数空的
		State string `json:"state,omitempty"`
	}
	out := []finding{}
	mkFinding := func(kind, id, title, detail string) finding {
		return finding{Kind: kind, ID: id, Title: title, Detail: detail}
	}
	organic := map[string]int{}
	for _, st := range report.Stats(routeEvents(ws)) {
		organic[st.ID] = st.Organic
	}
	auto := triage.AutoReverify(ws, store)
	drafts := triage.DraftState(ws, store)
	for _, e := range es {
		// 文件有改动、锚定的那几行没变的也排队复核，要列出来，数目才和说明里的“过期条目”对得上
		if auto[e.ID] && e.Fresh == "TOUCHED" {
			f := mkFinding("stale", e.ID, e.Title, "锚定的文件有改动，排队等 AI 对照代码复核")
			f.State = "auto"
			out = append(out, f)
		}
		switch {
		case auto[e.ID] && e.Fresh == "CHANGED":
			f := mkFinding("stale", e.ID, e.Title, "锚定的代码变了，排队等 AI 对照代码复核")
			f.State = "auto"
			out = append(out, f)
		case e.Fresh == "CHANGED" || e.Fresh == "GONE":
			out = append(out, mkFinding("stale", e.ID, e.Title, "锚定的代码变了，需要复核"))
		case e.Status == "draft":
			f := mkFinding("draft", e.ID, e.Title, "草稿，还没核实")
			f.State = drafts[e.ID]
			switch f.State {
			case "done":
				f.Detail = "AI 核实过，代码和会话记录里都没找到足够的依据；Agent 用到时会看到“待核实”"
			case "auto":
				f.Detail = "草稿，排队等 AI 对照代码核实"
			}
			out = append(out, f)
		}
		if len(e.Naming) > 0 {
			out = append(out, mkFinding("naming", e.ID, e.Title, "命名不合规范："+strings.Join(e.Naming, "；")))
		}
		if len(e.Triggers) == 0 {
			out = append(out, mkFinding("no-triggers", e.ID, e.Title, "没有触发词，只能靠读写文件触发"))
		}
		if organic[e.ID] > 0 {
			out = append(out, mkFinding("missed", e.ID, e.Title, fmt.Sprintf("Agent 自己打开了 %d 次但没被提示。两个以上会话用相近的说法问过，每日巡检才会自动补触发词；只问过一次的先等着", organic[e.ID])))
		}
		if e.Hinted == 0 && organic[e.ID] == 0 && e.Status != "draft" {
			out = append(out, mkFinding("unused", e.ID, e.Title, "从没被提示或打开过"))
		}
	}
	blocked := map[string]int{}
	eachJSON(ws.State("route-log.jsonl"), func(d map[string]any) {
		if m, ok := d["out_of_scope"].(map[string]any); ok {
			for id := range m {
				blocked[id]++
			}
		}
	})
	for _, e := range es {
		if n := blocked[e.ID]; n > 0 {
			out = append(out, mkFinding("blocked", e.ID, e.Title, fmt.Sprintf("在锚定仓库之外被命中 %d 次，按作用域没有提示；如果它是通用知识，可以标 scope: global", n)))
		}
	}
	// 知识缺口（codecairn gaps 同一套统计）：没命中的提问、路由漏掉的、反复出现的问题、没地方放的新主题
	title := map[string]string{}
	for _, e := range es {
		title[e.ID] = e.Title
	}
	gr := gaps.Build(ws, time.Now(), gaps.Options{})
	for _, g := range gr.Missing {
		f := mkFinding("gap", g.Key, "“"+core.Head(g.Questions[0], 60)+"”", fmt.Sprintf("%d 个会话问过 %d 次，知识库里没有。", g.Sessions, g.Count))
		switch {
		case g.Due() && ws.Settings.Feedback.Auto:
			f.State = "auto"
			f.Detail += "每日巡检时 AI 会看这些会话：有答案就整理成知识，不是在问知识的不再列出"
		case g.Review == nil:
		case g.Review.Verdict == gaps.ReviewFound:
			f.State = "done"
			f.Detail += "AI 从会话里找到了答案，写成候选（" + g.Review.Card + "），由分诊核实后写进知识库"
		default:
			f.Detail += "AI 看过，会话里也没有有依据的答案：" + g.Review.Reason
		}
		out = append(out, f)
	}
	// 使用反馈（codecairn feedback 同一份记录）：最近 30 天知识库没用好的情况，以及现在处理到哪了。
	// 路由漏掉的（gaps 的 Routing）在这里逐条出现，不再单独列一组
	feedback.Sync(ws)
	route := index.LoadRoute(ws)
	tri := feedback.TriageByCard(ws)
	nfb := 0
	for _, r := range feedback.Recent(ws, time.Now().AddDate(0, 0, -30).UTC().Format("2006-01-02T15:04:05Z")) {
		if r.Type == "ok" {
			continue
		}
		text, state := feedback.Status(ws, r, route, tri)
		// 处理完的最多列 60 条（默认也不显示）；还没处理的全部列出
		if state != "pending" {
			if nfb >= 60 {
				continue
			}
			nfb++
		}
		t := title[r.Entry]
		if t == "" {
			t = r.Entry
		}
		detail := ""
		switch r.Type {
		case "missed":
			how := "Agent 之后自己翻到了这条"
			switch r.How {
			case "user":
				how = "用户追问知识库之后才用上这条"
			}
			detail = "“" + core.Head(r.Q, 60) + "”没命中任何条目，" + how
		case "wrong":
			detail = "“" + core.Head(r.Q, 60) + "”提示了 " + strings.Join(r.Hinted, "、") + "，一条都没打开，Agent 自己打开了这条"
		default:
			detail = r.Reason
			if len(r.Claims) > 0 {
				detail += "：" + strings.Join(r.Claims, "；")
			}
		}
		f := mkFinding("fb-"+r.Type, r.Entry, t, detail+"。→ "+text)
		switch {
		case state != "pending":
			f.State = "done"
		case !strings.Contains(text, "交给人"):
			f.State = "auto"
		}
		out = append(out, f)
	}
	for _, x := range gr.Recur {
		out = append(out, mkFinding("recur", x.ID, title[x.ID],
			fmt.Sprintf("%d 天内 %d 个会话因为类似现象找到它：问题在反复出现，看看给的是不是治标的办法，根因是不是该修了", x.Days, x.Sessions)))
	}
	for _, t := range gr.Topics {
		out = append(out, mkFinding("topic", t.Key, core.Head(t.Claims[0], 80),
			fmt.Sprintf("%d 张候选卡提到、找不到条目放（%d 条说法）。建草稿：codecairn gaps draft %s <包>/<id> --kind <种类>", t.Cards, len(t.Claims), t.Key)))
	}
	// 观察档记下、还没人看过的决定（triage、reverify、tune 的 mode: observe）
	pend := decide.Load(ws).Pending("")
	if len(pend) > 30 {
		pend = pend[:30]
	}
	for _, d := range pend {
		detail := fmt.Sprintf("%s · 本来会%s", decide.ActionLabel[d.Action], d.Label())
		if d.Action == "tune" {
			detail = "本来会" + d.What
		} else if d.What != "" {
			detail += "：" + d.What
		}
		if d.Reason != "" {
			detail += "（" + d.Reason + "）"
		}
		t := title[d.Target]
		if t == "" {
			t = d.Target
		}
		out = append(out, finding{Kind: "observe", ID: d.Target, Title: t, Detail: detail, Decision: d.ID})
	}
	// 结构问题（断链、重复 id、包缺 SKILL.md 等）用 codecairn lint 同一套检查。
	if fs, err := lint.Run(ws, store); err == nil {
		for _, f := range fs {
			kind := "structure"
			if f.Kind != "" {
				kind = f.Kind
			} else if f.Level == lint.Error {
				kind = "structure-error"
			}
			id := f.Where[strings.LastIndex(f.Where, "/")+1:]
			out = append(out, mkFinding(kind, id, f.Where, f.Msg))
		}
	}
	for _, c := range cards(ws) {
		for _, it := range c.Items {
			if it.Conflict {
				out = append(out, mkFinding("conflict", it.Target, it.Claim, "候选和现有条目冲突，来自 "+c.File))
			}
		}
	}
	// 整理判断为说法矛盾、两条都还在的条目对：要人定哪个对
	for _, c := range organize.Conflicts(ws) {
		out = append(out, mkFinding("contradiction", c.A, title[c.A]+" ↔ "+c.B, "两条说法矛盾："+c.Note+"。改对的那条后，下次整理会重新判断"))
	}
	for i := range out {
		if out[i].State == "" {
			out[i].State = lintState[out[i].Kind]
		}
	}
	writeJSON(w, out)
}

// timerView 是这个知识库的定时处理：没装、没开 --distill 或只管别的知识库时返回 nil（排队的不会自动处理）。
func timerView(ws *core.Workspace) map[string]any {
	c := schedule.Default().Load()
	if c == nil || !c.Distill || (c.Root != "" && core.RealPath(c.Root) != core.RealPath(ws.Root)) {
		return nil
	}
	return map[string]any{"at": c.At, "hourly": c.Hourly}
}

// lintState 是不看具体内容就能定下的处理状态：路由漏了要再有会话同样问才补触发词（wait），
// 缺互链、命名、从没用过、范围外命中这类是可选的整理建议（tip）。
// 反复出现只按命中次数统计、会话里也没有答案的知识缺口：也只作参考（tip）。其余的要人看。
var lintState = map[string]string{"missed": "wait",
	"blocked": "tip", "unlinked": "tip", "overlap": "tip", "naming": "tip", "structure": "tip", "no-triggers": "tip", "unused": "tip", "gap": "tip", "recur": "tip"}

// stamp 是知识库里会变的东西的最新修改时间：条目、候选卡、提议、state 下的文件。
func stamp(ws *core.Workspace) int64 {
	var latest int64
	for _, dir := range []string{ws.PacksDir(), ws.InboxDir(), ws.StateDir()} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && strings.HasPrefix(d.Name(), ".") && p != dir {
				return filepath.SkipDir
			}
			if info, err := d.Info(); err == nil && info.ModTime().UnixNano() > latest {
				latest = info.ModTime().UnixNano()
			}
			return nil
		})
	}
	return latest
}

// events 是 SSE：每 1.5 秒看一次文件有没有变，变了就推一条 change，页面收到后重新拉数据。
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ws, _, err := s.open(r)
	if err != nil {
		fail(w, err)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no streaming", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	last := stamp(ws)
	fmt.Fprintf(w, "event: ready\ndata: %d\n\n", last)
	fl.Flush()
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
			if now := stamp(ws); now != last {
				last = now
				fmt.Fprintf(w, "event: change\ndata: %d\n\n", now)
				fl.Flush()
			}
		}
	}
}

// Listen 在 127.0.0.1 上监听；port 为 0 时先试 7878，被占用就随便挑一个。
func Listen(port int) (net.Listener, error) {
	if port == 0 {
		if l, err := net.Listen("tcp", "127.0.0.1:7878"); err == nil {
			return l, nil
		}
	}
	return net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
}

// Serve 启动服务，阻塞到出错。
func Serve(l net.Listener, s *Server) error {
	s.addr = l.Addr().String()
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second}
	return srv.Serve(l)
}

// OpenBrowser 尽量用系统浏览器打开地址；失败时调用方会把地址打出来。
var OpenBrowser = func(url string) error { return OpenFile(url) }

// OpenFile 用系统默认程序打开文件或地址（macOS 的 open，Linux 的 xdg-open）。测试里可替换。
var OpenFile = func(url string) error {
	var cmd string
	switch {
	case fileExists("/usr/bin/open"):
		cmd = "/usr/bin/open"
	case fileExists("/usr/bin/xdg-open"):
		cmd = "/usr/bin/xdg-open"
	default:
		return fmt.Errorf("no opener")
	}
	p, err := os.StartProcess(cmd, []string{cmd, url}, &os.ProcAttr{Files: []*os.File{nil, nil, nil}})
	if err != nil {
		return err
	}
	return p.Release()
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
