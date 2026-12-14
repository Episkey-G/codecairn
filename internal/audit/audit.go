// Package audit 审查条目写成时就漏掉的事实。
//
// 新鲜度检查只看核实点之后的 diff：条目写成那天就没写到的东西，它原理上看不到。这里换个方向，
// 拿条目去对照代码现在的全貌：
//
//   - 回看（lookback）：核实点之前 N 天里触及关注路径的提交。条目写成时核实点直接定在当时的 HEAD，
//     这段改动从来没人对照过；只列出引入了条目里没讲到的接口名的那些提交。
//   - 覆盖（coverage）：关注文件里对外可见的名字（引号里的字段名、nginx 变量、json tag、配置键），
//     条目完全没提的，或者只在一长串名字里顺口带过、没解释含义的。
//   - 深审（deep，要调模型）：读关注文件当前全文，问“照这条做会在哪里得出错的结论”。
//
// 前两种 0 token，结果是“值得看一眼”的线索，不是结论；第三种产出候选说法，走分诊核实。
package audit

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
)

// Finding 是一条线索。
type Finding struct {
	Kind   string // lookback / missing / thin / deep
	Cross  bool   // 这个名字在条目锚定的两个以上仓库里都出现：是组件之间的接口，漏写代价大
	Repo   string
	Name   string // 标识符；deep 时为空
	Where  string // 文件或提交
	Detail string
}

// Report 是一个条目的审查结果。
type Report struct {
	Entry    *core.Entry
	Findings []Finding
	Skipped  []string
	CostUSD  float64
}

// Options 控制审查范围。
type Options struct {
	LookbackDays int       // 回看多少天，默认 90
	Now          time.Time // 测试用
	Deep         Asker     // 非空时做深审
	DeepChars    int       // 深审给模型的代码字数上限，默认 24000
	// DeepNames 是深审时最多逐个追问几个线索名字，默认 3
	DeepNames int
	// Focus 非空时深审只追问这些名字（每日巡检只问新出现的线索）
	Focus []string
	// Related 是条目正文点名引用的其他条目的正文：“字段见 gw-log-fields”这类分工，名字在那边讲清了也算讲清。
	Related string
}

func (o Options) deepNames() int {
	if o.DeepNames <= 0 {
		return 3
	}
	return o.DeepNames
}

// Asker 调一次模型，返回结果和花费。
type Asker func(system, prompt string, schema map[string]any) (map[string]any, float64)

var (
	quoted   = regexp.MustCompile(`["']([a-z][a-z0-9]*(?:_[a-z0-9]+)+)["']`)
	nginxVar = regexp.MustCompile(`\$([a-z][a-z0-9]*(?:_[a-z0-9]+)+)`)
	jsonTag  = regexp.MustCompile("json:\"([a-zA-Z][a-zA-Z0-9_]*)")
	yamlKey  = regexp.MustCompile(`(?m)^\s*([a-z][a-z0-9]*(?:_[a-z0-9]+)+):\s`)
	tick     = regexp.MustCompile("`[^`]+`")
)

// Names 抽出一段代码里对外可见的名字：引号里的 snake_case、nginx 变量、json tag、配置键。
// 不抽普通变量名：Lua、Go 里的局部变量对读条目的人没意义，只会是噪音。
func Names(text string) map[string]bool {
	out := map[string]bool{}
	for _, re := range []*regexp.Regexp{quoted, nginxVar, jsonTag, yamlKey} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if n := m[1]; len(n) >= 5 && strings.Contains(n, "_") && !builtin(n) {
				out[n] = true
			}
		}
	}
	return out
}

// nginx 自带变量：哪份配置都会用，不是这个系统自己的字段。
var nginxBuiltin = []string{"http_", "sent_http_", "upstream_", "request_", "server_", "proxy_", "ssl_", "arg_", "cookie_", "time_", "binary_", "connection_", "content_", "query_"}

func builtin(n string) bool {
	for _, p := range nginxBuiltin {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	switch n {
	case "remote_addr", "remote_user", "body_bytes_sent", "bytes_sent", "document_root", "document_uri", "host_name", "realpath_root", "ignore_above":
		return true
	}
	return false
}

// Ignored 是条目里 audit_ignore 记下的名字：看过、确认和条目无关，不再报。
// 像 lint 的忽略清单一样只增不减地收紧：新出现的名字照样会报。
func Ignored(e *core.Entry) map[string]bool {
	out := map[string]bool{}
	for _, n := range core.AsList(e.Get("audit_ignore")) {
		out[n] = true
	}
	return out
}

// NewNames 是 since..until 之间关注路径上新加、条目没提、也没被忽略的名字（只看新增行，删掉的名字不算）。
func NewNames(local, since, until string, watch []string, e *core.Entry) []string {
	r := gitx.Run(local, append([]string{"log", "-p", "--format=", "--unified=0", since + ".." + until, "--"}, watch...)...)
	if !r.OK() {
		return nil
	}
	var plus, minus strings.Builder
	for _, l := range strings.Split(r.Stdout, "\n") {
		switch {
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
		case strings.HasPrefix(l, "+"):
			plus.WriteString(l[1:] + "\n")
		case strings.HasPrefix(l, "-"):
			minus.WriteString(l[1:] + "\n")
		}
	}
	old := Names(minus.String())
	ign := Ignored(e)
	body := e.Title() + "\n" + e.Body()
	var out []string
	for n := range Names(plus.String()) {
		if !old[n] && !ign[n] && !strings.Contains(body, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// mention 判断条目怎么提到一个名字：0 没提；1 只在一长串名字里带过；2 有解释。
func mention(body, name string) int {
	best := 0
	for _, line := range strings.Split(body, "\n") {
		if !strings.Contains(line, name) {
			continue
		}
		// 一行里反引号名字很多、这个名字前后没有说明文字：算顺口带过
		if len(tick.FindAllString(line, -1)) >= 6 && !explained(line, name) {
			if best < 1 {
				best = 1
			}
			continue
		}
		return 2
	}
	return best
}

// explained：名字后面紧跟着冒号、括号、等号或“是/指/表示/记录”之类的说明。
func explained(line, name string) bool {
	i := strings.Index(line, name)
	rest := line[i+len(name):]
	rest = strings.TrimLeft(rest, "`*")
	r := []rune(rest)
	if len(r) > 12 {
		r = r[:12]
	}
	tail := string(r)
	// 括号里多半是类型（“（text + keyword）”），不算解释
	for _, w := range []string{"：", ":", "=", "是", "指", "表示", "记录", "怎么用", "含义"} {
		if strings.HasPrefix(strings.TrimSpace(tail), w) {
			return true
		}
	}
	return false
}

// files 是 ref 上匹配关注路径的文件。
func files(local, ref string, watch []string) []string {
	r := gitx.Run(local, "ls-tree", "-r", "--name-only", ref)
	if !r.OK() {
		return nil
	}
	var out []string
	for _, f := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		for _, w := range watch {
			if match(w, f) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

func match(pattern, file string) bool {
	if pattern == file {
		return true
	}
	if i := strings.Index(pattern, "**"); i >= 0 {
		return strings.HasPrefix(file, pattern[:i])
	}
	ok, _ := path.Match(pattern, file)
	return ok || strings.HasPrefix(file, strings.TrimSuffix(pattern, "/")+"/")
}

func ref(local string) string {
	b := gitx.DefaultBranch(local)
	if b == "" {
		b = "HEAD"
	}
	return b
}

// Entry 审查一个条目。
func Entry(ws *core.Workspace, e *core.Entry, opt Options) *Report {
	if opt.LookbackDays <= 0 {
		opt.LookbackDays = 90
	}
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	rep := &Report{Entry: e}
	body := e.Title() + "\n" + e.Body() + "\n" + opt.Related
	type src struct{ repo, file, text string }
	var srcs []src
	for _, a := range e.Watched() {
		local, ok := ws.Repos[a.Repo]
		if !ok || !gitx.IsRepo(local) {
			rep.Skipped = append(rep.Skipped, a.Repo+"：本机没有这个仓库")
			continue
		}
		head := ref(local)
		seen := map[string]bool{}
		// 覆盖：关注文件现在的全貌
		names := map[string]string{} // 名字 → 文件
		for _, f := range files(local, head, a.Watch) {
			t := gitx.FileAt(local, head, f)
			if t == nil {
				continue
			}
			srcs = append(srcs, src{a.Repo, f, *t})
			for n := range Names(*t) {
				if _, ok := names[n]; !ok {
					names[n] = f
				}
			}
		}
		// 回看：核实点之前 N 天的提交引入了哪些名字
		recent := map[string]string{} // 名字 → 提交
		if a.Verified != "" && gitx.HasCommit(local, a.Verified) {
			since := opt.Now.AddDate(0, 0, -opt.LookbackDays)
			if ts := strings.TrimSpace(gitx.Run(local, "show", "-s", "--format=%cI", a.Verified).Stdout); ts != "" {
				if t, err := time.Parse(time.RFC3339, ts); err == nil {
					since = t.AddDate(0, 0, -opt.LookbackDays)
				}
			}
			args := append([]string{"log", "--format=@@%h %cs %s", "-p", "--unified=0", "--since=" + since.Format("2006-01-02"), a.Verified, "--"}, a.Watch...)
			if r := gitx.Run(local, args...); r.OK() {
				cur := ""
				for _, line := range strings.Split(r.Stdout, "\n") {
					switch {
					case strings.HasPrefix(line, "@@") && !strings.HasPrefix(line, "@@ "):
						cur = strings.TrimPrefix(line, "@@")
					case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
						for n := range Names(line[1:]) {
							if _, ok := recent[n]; !ok && cur != "" {
								recent[n] = cur
							}
						}
					}
				}
			}
		}
		for n, c := range recent {
			if mention(body, n) < 2 && names[n] != "" { // 现在还在用、条目没讲清
				rep.Findings = append(rep.Findings, Finding{Kind: "lookback", Repo: a.Repo, Name: n, Where: c,
					Detail: "条目" + map[int]string{0: "没提", 1: "只顺口带过"}[mention(body, n)]})
				seen[n] = true
			}
		}
		var ns []string
		for n := range names {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		for _, n := range ns {
			if seen[n] {
				continue
			}
			switch mention(body, n) {
			case 0:
				rep.Findings = append(rep.Findings, Finding{Kind: "missing", Repo: a.Repo, Name: n, Where: names[n], Detail: "条目没提"})
			case 1:
				rep.Findings = append(rep.Findings, Finding{Kind: "thin", Repo: a.Repo, Name: n, Where: names[n], Detail: "只在一串名字里带过，没说含义"})
			}
		}
	}
	ign := Ignored(e)
	kept0 := rep.Findings[:0]
	for _, f := range rep.Findings {
		if !ign[f.Name] {
			kept0 = append(kept0, f)
		}
	}
	rep.Findings = kept0
	repos := map[string]map[string]bool{}
	for _, s := range srcs {
		for n := range Names(s.text) {
			if repos[n] == nil {
				repos[n] = map[string]bool{}
			}
			repos[n][s.repo] = true
		}
	}
	for i := range rep.Findings {
		rep.Findings[i].Cross = len(repos[rep.Findings[i].Name]) >= 2
	}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		a, b := rep.Findings[i], rep.Findings[j]
		if a.Cross != b.Cross {
			return a.Cross
		}
		return rank[a.Kind] < rank[b.Kind]
	})
	// 同一个名字在几个仓库里都报：只留最靠前的一条
	dedup := map[string]bool{}
	kept := rep.Findings[:0]
	for _, f := range rep.Findings {
		if dedup[f.Name] {
			continue
		}
		dedup[f.Name] = true
		kept = append(kept, f)
	}
	rep.Findings = kept
	if opt.Deep != nil && len(srcs) > 0 {
		max := opt.DeepChars
		if max <= 0 {
			max = 24000
		}
		entryText := core.Head(e.Title()+"\n"+e.Body(), 8000)
		pack := func(keep func(string) bool) string {
			var b strings.Builder
			for _, s := range srcs {
				if b.Len() >= max {
					break
				}
				if keep(s.text) {
					fmt.Fprintf(&b, "==== %s:%s\n%s\n", s.repo, s.file, core.Head(s.text, max-b.Len()))
				}
			}
			return b.String()
		}
		ask := func(focus, code string) {
			prompt := fmt.Sprintf("条目 %s：\n%s\n----\n条目依据的代码（远端主分支当前版本）：\n%s", e.ID, entryText, code)
			if focus != "" {
				prompt += "\n----\n" + focus
			}
			res, cost := opt.Deep(deepSys, prompt, deepSchema)
			rep.CostUSD += cost
			if res == nil {
				return
			}
			list, _ := res["items"].([]any)
			for i, x := range list {
				m, _ := x.(map[string]any)
				claim, _ := m["claim"].(string)
				ev, _ := m["evidence"].(string)
				if strings.TrimSpace(claim) == "" || i >= 3 {
					continue
				}
				rep.Findings = append(rep.Findings, Finding{Kind: "deep", Detail: strings.TrimSpace(claim), Where: strings.TrimSpace(ev)})
			}
		}
		// 有前两步的线索时，一个名字问一次，只给含这个名字的文件：一次问一串，模型会挑熟悉的讲，漏掉要紧的那个
		var flagged []Finding
		focus := map[string]bool{}
		for _, n := range opt.Focus {
			focus[n] = true
		}
		for _, f := range rep.Findings {
			if f.Cross && f.Kind != "deep" && len(flagged) < opt.deepNames() && (len(focus) == 0 || focus[f.Name]) {
				flagged = append(flagged, f)
			}
		}
		if len(flagged) == 0 {
			ask("", pack(func(string) bool { return true }))
		}
		for _, f := range flagged {
			name := f.Name
			focus := fmt.Sprintf("只看名字 %s：它在条目锚定的多个仓库里都出现（一个组件写、另一个组件读），条目没讲清它的含义。"+
				"从代码里查清它在哪写入、值从哪来、什么请求里有值，和条目里相近的字段（同样表示来源、身份、时间之类的）有什么区别。"+
				"如果照条目做的人会因为不知道它而得出错的结论，写一条 claim：说清它是什么、什么时候该用它代替条目里的做法；不会就返回空 items。", name)
			if f.Kind == "lookback" {
				focus += "它是这个提交引入的：" + f.Where
			}
			ask(focus, pack(func(t string) bool { return strings.Contains(t, name) }))
		}
	}
	return rep
}

var rank = map[string]int{"deep": 0, "lookback": 1, "thin": 2, "missing": 3}

const deepSys = `你在审一条知识库条目有没有漏掉或说偏的地方。给你条目全文和它依据的代码当前版本。
问自己：一个只读这条条目、照着去排查或改代码的人，会在哪里得出错的结论？重点找：
- 代码里有、和条目主题直接相关、条目没写的字段、分支、特殊值或例外（比如某个字段在某些请求里是固定的占位值，真实值在另一个字段）；
- 条目的说法只在部分情况下成立，却写成了普遍规律。
只写代码里有明确依据的，evidence 写文件名和关键代码原文。条目没错就返回空 items。最多 3 条。claim 写成可以直接放进条目的一句话。只输出 JSON。`

var deepSchema = map[string]any{"type": "object", "properties": map[string]any{
	"items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
		"claim": map[string]any{"type": "string"}, "evidence": map[string]any{"type": "string"}}, "required": []string{"claim", "evidence"}}}},
	"required": []string{"items"}}

// Format 把报告写成文字。默认只列深审和跨仓库的名字（漏写代价大、噪音小），其余只给个数；
// all 时全列。limit 是最多列几条（0 不限）。
func Format(r *Report, limit int, all bool) string {
	var out []string
	count := map[string]int{}
	cross, rest := 0, 0
	for _, f := range r.Findings {
		count[f.Kind]++
		if f.Kind != "deep" {
			if f.Cross {
				cross++
			} else {
				rest++
			}
		}
	}
	out = append(out, fmt.Sprintf("%s：深审 %d 条，跨仓库的名字没讲清 %d 个，其他没讲到的名字 %d 个", r.Entry.ID, count["deep"], cross, rest))
	shown := 0
	for _, f := range r.Findings {
		if f.Kind != "deep" && !f.Cross && !all {
			continue
		}
		if limit > 0 && shown >= limit {
			out = append(out, "  …")
			break
		}
		shown++
		how := map[string]string{"lookback": "核实点之前引入", "thin": "只顺口带过", "missing": "条目没提"}[f.Kind]
		switch f.Kind {
		case "deep":
			out = append(out, fmt.Sprintf("  [深审] %s（依据：%s）", f.Detail, core.Head(f.Where, 160)))
		case "lookback":
			out = append(out, fmt.Sprintf("  [%s] %s:%s，%s（%s）", how, f.Repo, f.Name, f.Detail, core.Head(f.Where, 80)))
		default:
			out = append(out, fmt.Sprintf("  [%s] %s:%s（%s）", how, f.Repo, f.Name, f.Where))
		}
	}
	for _, s := range r.Skipped {
		out = append(out, "  跳过 "+s)
	}
	return strings.Join(out, "\n")
}

// Ack 把看过、和条目无关的名字记进条目的 audit_ignore，之后回看、覆盖和新鲜度检查都不再报它。
func Ack(e *core.Entry, names []string) ([]string, error) {
	f, err := core.ReadFront(e.Path)
	if err != nil {
		return nil, err
	}
	have := Ignored(e)
	var added []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" && !have[n] {
			have[n] = true
			added = append(added, n)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	var all []string
	for n := range have {
		all = append(all, n)
	}
	sort.Strings(all)
	line := "audit_ignore: [" + strings.Join(all, ", ") + "]"
	inner := f.Inner()
	lines := strings.Split(inner, "\n")
	done := false
	for i, l := range lines {
		if strings.HasPrefix(l, "audit_ignore:") {
			lines[i], done = line, true
		}
	}
	if !done {
		inner = strings.TrimRight(inner, "\n") + "\n" + line + "\n"
	} else {
		inner = strings.Join(lines, "\n")
	}
	return added, os.WriteFile(e.Path, []byte(f.Text[:f.Start]+inner+f.Text[f.End:]), 0o644)
}

// Related 是条目正文里用反引号点名的其他条目的正文：“字段见 gw-log-fields”这类分工，名字在那边讲清了也算讲清。
func Related(store *core.Store, e *core.Entry) string {
	var b strings.Builder
	seen := map[string]bool{e.ID: true}
	for _, m := range relatedRe.FindAllStringSubmatch(e.Body(), -1) {
		id := m[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		if o, err := store.Find(id); err == nil && o.ID == id {
			b.WriteString(o.Body())
			b.WriteString("\n")
		}
	}
	return b.String()
}

var relatedRe = regexp.MustCompile("`([a-z][a-z0-9]*(?:-[a-z0-9]+)+)`")
