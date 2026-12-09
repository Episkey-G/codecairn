// Package effect 回答“知识库到底有没有帮上忙、帮了多少”：读本机的 Agent 会话记录
// （Claude Code ~/.claude/projects、Codex ~/.codex/sessions，只读 capture.jsonl 里记过的项目目录），
// 把每次提问拆出来，算工具调用、找代码的步数、耗时、token、下一句是不是在纠正，
// 再和路由日志对上，分成“用上了知识库”“相关但没用上”“和知识库无关”，跟装知识库之前同一批项目里的提问比。
//
// 全部只在本机算，0 token，不改任何文件。比较是观察数据，不是对照实验：前后的任务难度、模型版本、
// 用法都可能变了，所以同时给出“和知识库无关的提问同期变了多少”，从差值里扣掉（差中差），并给出区间和样本数。
package effect

import (
	"bufio"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

// QView 是给界面看的一次提问。
type QView struct {
	*Question
	KB      string   `json:"kb"`                 // used：打开了条目；hinted：提示了（内容已注入）没打开；"" 没用上
	IDs     []string `json:"ids,omitempty"`      // 用上的条目
	Would   []string `json:"would,omitempty"`    // 按现在的触发词会提示的条目
	Pack    string   `json:"pack,omitempty"`     // 归到哪个分类
	Period  string   `json:"period"`             // before：装知识库之前；after
	Group   string   `json:"group"`              // kb | missed | other
	Repo    string   `json:"repo,omitempty"`     // 目录名
	KBReads int      `json:"kb_reads,omitempty"` // 这一问里打开知识库条目的次数（算在找代码的步数里）
}

// Stat 是一组提问的汇总。中位数比平均数稳：个别跑了一小时的提问不会把整组拉偏。
type Stat struct {
	N       int     `json:"n"`
	Explore float64 `json:"explore"` // 中位数
	Code    float64 `json:"code"`    // 读代码步数的中位数
	Query   float64 `json:"query"`   // 执行查询步数的中位数
	Tools   float64 `json:"tools"`
	Secs    float64 `json:"secs"`
	Tokens  float64 `json:"tokens"`
	Len     float64 `json:"len"`      // 提问字数的中位数：两组任务大小差不多，比较才有意义
	KBReads float64 `json:"kb_reads"` // 平均每问打开几次知识库条目
	Judged  int     `json:"judged"`   // 有下一句、能判断成没成的
	OK      int     `json:"ok"`
	Fix     int     `json:"fix"`
	Stop    int     `json:"stop"`
}

// Delta 是“装之前的同类提问”减“装之后的同类提问”：正数是省了。同类 = 按现在的触发词会提示，只看提问文字。
type Delta struct {
	Metric string     `json:"metric"`
	Before float64    `json:"before"`
	After  float64    `json:"after"`
	Raw    float64    `json:"raw"`     // 直接相减
	Drift  float64    `json:"drift"`   // 无关提问同期少了多少（模型、习惯变化），可能为负
	Adj    float64    `json:"adj"`     // 扣掉同期变化后
	CI     [2]float64 `json:"ci"`      // 直接相减的 90% 区间（自助法）
	Pct    float64    `json:"pct"`     // Adj / Before
	Conf   string     `json:"conf"`    // high | mid | low
	HasCtl bool       `json:"has_ctl"` // 有足够的无关提问做对照
}

type PackStat struct {
	Pack    string `json:"pack"`
	Before  Stat   `json:"before"`  // 装之前的同类提问
	Related Stat   `json:"related"` // 装之后的同类提问（kb + missed）
	KB      Stat   `json:"kb"`
	Missed  Stat   `json:"missed"`
}

type Week struct {
	Week    string `json:"week"` // 周一
	Related Stat   `json:"related"`
	KB      Stat   `json:"kb"`
	Other   Stat   `json:"other"`
}

type SessionView struct {
	ID     string   `json:"id"`
	Start  string   `json:"start"`
	Repo   string   `json:"repo"`
	Period string   `json:"period"`
	N      int      `json:"n"`
	KB     int      `json:"kb"`
	Judged int      `json:"judged"`
	OK     int      `json:"ok"`
	Tools  int      `json:"tools"`
	Tokens int      `json:"tokens"`
	Secs   float64  `json:"secs"`
	Qs     []*QView `json:"qs"`
}

type Report struct {
	Installed string             `json:"installed"` // 第一次有路由日志
	Since     string             `json:"since"`
	Days      int                `json:"days"`
	Earliest  string             `json:"earliest"` // 最早一份会话记录
	Files     int                `json:"files"`
	Groups    map[string]Stat    `json:"groups"` // before_related, before_other, kb, missed, other
	Deltas    []Delta            `json:"deltas"`
	Saved     map[string]float64 `json:"saved"` // 窗口内估计一共省下的 secs / tokens / explore
	Packs     []PackStat         `json:"packs"`
	Weeks     []Week             `json:"weeks"`
	Sessions  []SessionView      `json:"sessions"`
}

// Files 找会话记录：capture.jsonl 里记过的 Claude Code 项目目录下所有会话（包括装知识库之前的），加上记过的 Codex 会话。
func Files(ws *core.Workspace, notBefore time.Time) []string {
	dirs, files := map[string]bool{}, map[string]bool{}
	f, err := os.Open(ws.State("capture.jsonl"))
	if err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for sc.Scan() {
			var c struct {
				Cwd  string `json:"cwd"`
				Path string `json:"transcript_path"`
			}
			if json.Unmarshal(sc.Bytes(), &c) != nil || c.Path == "" || inKB(ws, c.Cwd) {
				continue
			}
			if strings.Contains(filepath.ToSlash(c.Path), "/.claude/projects/") {
				dirs[filepath.Dir(c.Path)] = true
			} else {
				files[c.Path] = true
			}
		}
		f.Close()
	}
	for d := range dirs {
		ms, _ := filepath.Glob(filepath.Join(d, "*.jsonl"))
		for _, m := range ms {
			files[m] = true
		}
	}
	var out []string
	for p := range files {
		if st, err := os.Stat(p); err == nil && !st.ModTime().Before(notBefore) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func inKB(ws *core.Workspace, cwd string) bool {
	if ws.Root == "" || cwd == "" {
		return false
	}
	under := func(p, dir string) bool {
		dir = strings.TrimRight(dir, "/")
		return dir != "" && (p == dir || strings.HasPrefix(p, dir+"/"))
	}
	return under(cwd, ws.Root) || under(core.RealPath(cwd), core.RealPath(ws.Root))
}

type span struct {
	hinted, opened []string
}

// Build 算报告。days 是“装之后”看多少天；装之前的基线最多往前看 90 天。
func Build(ws *core.Workspace, now time.Time, days int, loc *time.Location) *Report {
	since := now.AddDate(0, 0, -days)
	recs := gaps.Load(ws)
	var t0 time.Time
	bySess := map[string][]gaps.Rec{}
	for _, r := range recs {
		if strings.HasPrefix(r.SessionID, "test-") {
			continue
		}
		if t0.IsZero() || r.T.Before(t0) {
			t0 = r.T
		}
		bySess[r.SessionID] = append(bySess[r.SessionID], r)
	}
	from := since
	if !t0.IsZero() && t0.AddDate(0, 0, -90).Before(from) {
		from = t0.AddDate(0, 0, -90)
	}
	route := index.LoadRoute(ws)
	packOf := map[string]string{}
	for _, e := range route.Entries {
		packOf[e.ID] = e.Pack
	}
	cfg := ws.Settings.Route
	repos := map[string]string{}
	for k, v := range ws.Repos {
		repos[k] = core.RealPath(v)
	}
	scoped := map[string][]*match.Entry{}
	inScope := func(cwd string) []*match.Entry {
		if es, ok := scoped[cwd]; ok {
			return es
		}
		in, _ := match.SplitByScope(route.Entries, core.RealPath(cwd), repos)
		scoped[cwd] = in
		return in
	}

	rep := &Report{Days: days, Since: since.UTC().Format(time.RFC3339), Groups: map[string]Stat{}, Saved: map[string]float64{}}
	if !t0.IsZero() {
		rep.Installed = t0.UTC().Format(time.RFC3339)
	}
	files := Files(ws, from)
	rep.Files = len(files)
	var all []*QView
	var earliest time.Time
	// fork 出来的会话带着父会话的历史（同样的时间、同样的提问），同一问只算一次：留工具调用最多的那份
	keep := map[string]*Question{}
	var sessions []*Session
	for _, p := range files {
		if s := ParseFile(p); s != nil {
			sessions = append(sessions, s)
			for _, q := range s.Questions {
				if k := keep[q.key]; k == nil || q.Tools > k.Tools {
					keep[q.key] = q
				}
			}
		}
	}
	for _, s := range sessions {
		if s == nil || len(s.Questions) == 0 || inKB(ws, s.Cwd) {
			continue
		}
		rs := bySess[s.ID]
		var sv *SessionView
		for i, q := range s.Questions {
			if q.Time.IsZero() || q.Time.Before(from) || keep[q.key] != q {
				continue
			}
			if earliest.IsZero() || q.Time.Before(earliest) {
				earliest = q.Time
			}
			end := now
			if i+1 < len(s.Questions) {
				end = s.Questions[i+1].Time
			}
			v := &QView{Question: q, Period: "after", Repo: filepath.Base(s.Cwd)}
			if t0.IsZero() || q.Time.Before(t0) {
				v.Period = "before"
			}
			var sp span
			for _, r := range rs {
				if r.T.Before(q.Time.Add(-3*time.Second)) || !r.T.Before(end) {
					continue
				}
				switch r.Event {
				case "open":
					sp.opened = append(sp.opened, r.IDs...)
					v.KBReads++
				case "prompt", "tool":
					sp.hinted = append(sp.hinted, r.IDs...)
				}
			}
			// 用命令（sed、cat）或子代理读的条目，hook 记不到 open；会话记录里看到了也算用上
			if len(q.KBSeen) > 0 {
				sp.opened = append(sp.opened, q.KBSeen...)
				v.KBReads = max(v.KBReads, len(q.KBSeen))
			}
			switch {
			case len(sp.opened) > 0:
				v.KB, v.IDs = "used", uniq(sp.opened)
			case len(sp.hinted) > 0:
				v.KB, v.IDs = "hinted", uniq(sp.hinted)
			}
			for _, h := range match.FindText(inScope(s.Cwd), q.Full, cfg.TopK, cfg.MinScore, cfg.RelToTop) {
				v.Would = append(v.Would, h.Entry.ID)
			}
			for _, id := range append(append([]string{}, v.IDs...), v.Would...) {
				if p := packOf[id]; p != "" {
					v.Pack = p
					break
				}
			}
			// 分组只看提问的文字（按现在的触发词会不会提示），装之前和装之后用同一把尺子；
			// 不能按“有没有打开条目”分：任务越长越可能去打开，那样比出来的是任务大小，不是知识库的作用。
			if len(v.Would) > 0 {
				v.Group = "related"
			} else {
				v.Group = "other"
			}
			all = append(all, v)
			if q.Time.Before(since) {
				continue
			}
			if sv == nil {
				sv = &SessionView{ID: s.ID, Start: q.Time.UTC().Format(time.RFC3339), Repo: v.Repo, Period: v.Period}
				rep.Sessions = append(rep.Sessions, *sv)
				sv = &rep.Sessions[len(rep.Sessions)-1]
			}
			sv.N++
			if v.KB != "" {
				sv.KB++
			}
			if q.Next != "" {
				sv.Judged++
				if q.Next == "ok" {
					sv.OK++
				}
			}
			sv.Tools += q.Tools
			sv.Tokens += q.Tokens
			sv.Secs += q.Secs
			sv.Qs = append(sv.Qs, v)
		}
	}
	if !earliest.IsZero() {
		rep.Earliest = earliest.UTC().Format(time.RFC3339)
	}
	sort.Slice(rep.Sessions, func(i, j int) bool { return rep.Sessions[i].Start > rep.Sessions[j].Start })

	pick := func(f func(*QView) bool) []*QView {
		var out []*QView
		for _, v := range all {
			if f(v) {
				out = append(out, v)
			}
		}
		return out
	}
	inWin := func(v *QView) bool { return !v.Time.Before(since) }
	before := func(g string) func(*QView) bool {
		return func(v *QView) bool { return v.Period == "before" && v.Group == g }
	}
	after := func(g string) func(*QView) bool {
		return func(v *QView) bool { return v.Period == "after" && inWin(v) && v.Group == g }
	}
	G := map[string][]*QView{
		"before_related": pick(before("related")),
		"before_other":   pick(before("other")),
		"related":        pick(after("related")),
		"other":          pick(after("other")),
		// 装之后同类提问里再分：用上了（提示或打开）和没用上。这两组互相比会被任务大小带偏，只看各自的情况
		"kb":     pick(func(v *QView) bool { return v.Period == "after" && inWin(v) && v.Group == "related" && v.KB != "" }),
		"missed": pick(func(v *QView) bool { return v.Period == "after" && inWin(v) && v.Group == "related" && v.KB == "" }),
		// 和触发词无关、但 Agent 中途按代码路径被提示或自己打开了条目的
		"kb_other": pick(func(v *QView) bool { return v.Period == "after" && inWin(v) && v.Group == "other" && v.KB != "" }),
	}
	for k, xs := range G {
		rep.Groups[k] = stat(xs)
	}

	A, B, U0, U1 := G["before_related"], G["related"], G["before_other"], G["other"]
	hasCtl := len(U0) >= 10 && len(U1) >= 10
	for _, m := range []struct {
		name string
		f    func(*QView) float64
	}{
		{"explore", func(v *QView) float64 { return float64(v.Explore) }},
		{"code", func(v *QView) float64 { return float64(v.Code) }},
		{"secs", func(v *QView) float64 { return v.Secs }},
		{"tokens", func(v *QView) float64 { return float64(v.Tokens) }},
		{"tools", func(v *QView) float64 { return float64(v.Tools) }},
	} {
		d := Delta{Metric: m.name, HasCtl: hasCtl}
		if len(A) == 0 || len(B) == 0 {
			d.Conf = "none"
			rep.Deltas = append(rep.Deltas, d)
			continue
		}
		a, b := vals(A, m.f), vals(B, m.f)
		d.Before, d.After = median(a), median(b)
		d.Raw = d.Before - d.After
		d.Adj = d.Raw
		if hasCtl {
			d.Drift = median(vals(U0, m.f)) - median(vals(U1, m.f))
			d.Adj = d.Raw - d.Drift
		}
		if d.Before > 0 {
			d.Pct = d.Adj / d.Before
		}
		d.CI = bootstrap(a, b)
		// high / mid：省了，区间不跨 0（样本够多是 high）；worse：反而更多，区间不跨 0；low：看不出差别或样本太少
		switch {
		case len(a) < 10 || len(b) < 10:
			d.Conf = "low"
		case d.CI[0] > 0 && d.Adj > 0 && len(a) >= 30 && len(b) >= 30:
			d.Conf = "high"
		case d.CI[0] > 0 && d.Adj > 0:
			d.Conf = "mid"
		case d.CI[1] < 0 && d.Adj < 0:
			d.Conf = "worse"
		default:
			d.Conf = "low"
		}
		rep.Deltas = append(rep.Deltas, d)
		if d.Conf == "high" || d.Conf == "mid" {
			rep.Saved[m.name] = d.Adj * float64(len(B))
		}
	}

	// 按分类
	packs := map[string]*PackStat{}
	var order []string
	groupBy := map[string]map[string][]*QView{}
	for _, v := range all {
		if v.Pack == "" || (v.Period == "after" && !inWin(v)) {
			continue
		}
		k := ""
		switch {
		case v.Group != "related":
			continue
		case v.Period == "before":
			k = "before"
		case v.KB != "":
			k = "kb"
		default:
			k = "missed"
		}
		if packs[v.Pack] == nil {
			packs[v.Pack] = &PackStat{Pack: v.Pack}
			groupBy[v.Pack] = map[string][]*QView{}
			order = append(order, v.Pack)
		}
		groupBy[v.Pack][k] = append(groupBy[v.Pack][k], v)
	}
	for _, p := range order {
		ps := packs[p]
		ps.Before, ps.KB, ps.Missed = stat(groupBy[p]["before"]), stat(groupBy[p]["kb"]), stat(groupBy[p]["missed"])
		ps.Related = stat(append(append([]*QView{}, groupBy[p]["kb"]...), groupBy[p]["missed"]...))
		rep.Packs = append(rep.Packs, *ps)
	}
	sort.SliceStable(rep.Packs, func(i, j int) bool { return rep.Packs[i].Related.N > rep.Packs[j].Related.N })

	// 每周趋势：相关提问（装之前是“现在会提示的”，装之后是用上 + 没用上）和无关提问
	weeks := map[string]map[string][]*QView{}
	for _, v := range all {
		wk := monday(v.Time.In(loc))
		if weeks[wk] == nil {
			weeks[wk] = map[string][]*QView{}
		}
		if v.Group == "other" {
			weeks[wk]["other"] = append(weeks[wk]["other"], v)
		} else {
			weeks[wk]["related"] = append(weeks[wk]["related"], v)
			if v.Period == "after" && v.KB != "" {
				weeks[wk]["kb"] = append(weeks[wk]["kb"], v)
			}
		}
	}
	var wks []string
	for k := range weeks {
		wks = append(wks, k)
	}
	sort.Strings(wks)
	for _, k := range wks {
		rep.Weeks = append(rep.Weeks, Week{Week: k, Related: stat(weeks[k]["related"]), KB: stat(weeks[k]["kb"]), Other: stat(weeks[k]["other"])})
	}
	if len(rep.Sessions) > 300 {
		rep.Sessions = rep.Sessions[:300]
	}
	return rep
}

func monday(t time.Time) string {
	wd := (int(t.Weekday()) + 6) % 7
	return t.AddDate(0, 0, -wd).Format("2006-01-02")
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func vals(xs []*QView, f func(*QView) float64) []float64 {
	out := make([]float64, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func stat(xs []*QView) Stat {
	st := Stat{N: len(xs)}
	if len(xs) == 0 {
		return st
	}
	st.Explore = median(vals(xs, func(v *QView) float64 { return float64(v.Explore) }))
	st.Code = median(vals(xs, func(v *QView) float64 { return float64(v.Code) }))
	st.Query = median(vals(xs, func(v *QView) float64 { return float64(v.Query) }))
	st.Tools = median(vals(xs, func(v *QView) float64 { return float64(v.Tools) }))
	st.Secs = median(vals(xs, func(v *QView) float64 { return v.Secs }))
	st.Tokens = median(vals(xs, func(v *QView) float64 { return float64(v.Tokens) }))
	st.Len = median(vals(xs, func(v *QView) float64 { return float64(v.Len) }))
	reads := 0
	for _, v := range xs {
		reads += v.KBReads
		switch v.Next {
		case "ok":
			st.OK++
		case "fix":
			st.Fix++
		case "stop":
			st.Stop++
		}
	}
	st.Judged = st.OK + st.Fix + st.Stop
	st.KBReads = float64(reads) / float64(len(xs))
	return st
}

// bootstrap 给“中位数之差”一个 90% 区间：两组各自有放回重抽 1000 次。种子固定，刷新页面数字不跳。
func bootstrap(a, b []float64) [2]float64 {
	r := rand.New(rand.NewSource(1))
	const n = 1000
	ds := make([]float64, n)
	ra, rb := make([]float64, len(a)), make([]float64, len(b))
	for i := 0; i < n; i++ {
		for j := range ra {
			ra[j] = a[r.Intn(len(a))]
		}
		for j := range rb {
			rb[j] = b[r.Intn(len(b))]
		}
		ds[i] = median(ra) - median(rb)
	}
	sort.Float64s(ds)
	return [2]float64{ds[n*5/100], ds[n*95/100]}
}
