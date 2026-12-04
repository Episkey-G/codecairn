// Package bench 是答题评测：同一批问题交给不同的模型（Claude、DeepSeek、MiniMax…），
// 看它们拿着知识库给的上下文能不能答对，以及不给知识库时差多少。
//
// 题目在各包 evals.md 里表头为 `| # | 类型 | 问题 | 条目 | 要点 |` 的表：
//   - 类型：查找（一篇条目就能答）、综合（要把几篇条目合起来）、过期（评测时把“条目”列的条目标成 CHANGED，
//     看模型会不会提醒先复核）、未覆盖（知识库没写，看模型会不会承认不知道而不是编）；
//   - 条目：答这题该用到的条目 id（空格或逗号分隔），用来算路由召回，过期题用它来标 CHANGED；
//   - 要点：答案里应该出现的要点，用 `；` 分隔；一个要点有几种说法时用 ` / ` 分隔，命中一种就算。
//
// 给模型的上下文和真实使用时一样：先按问题做不调模型的路由，生成 hook 会注入的那段提示（带新鲜度），
// 再附上命中条目的标题和正文（相当于 Agent 照提示打开了条目）。打分默认按要点做子串匹配（0 token、可复现），
// 加 --judge 时另请一个模型逐条判要点。
package bench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/llm"
	"github.com/Episkey-G/codecairn/internal/match"
	"github.com/Episkey-G/codecairn/internal/render"
)

var headerRe = regexp.MustCompile(`^\|\s*#\s*\|\s*类型\s*\|\s*问题\s*\|\s*条目\s*\|\s*要点\s*\|\s*$`)

// Question 是一道答题评测题。
type Question struct {
	Pack, No, Kind, Text string
	Entries              []string
	Points               [][]string
}

// Parse 读一个 evals.md 里的答题评测表。
func Parse(path, pack string) ([]Question, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var qs []Question
	inside := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if headerRe.MatchString(line) {
			inside = true
			continue
		}
		if !inside {
			continue
		}
		if !strings.HasPrefix(line, "|") {
			if len(qs) > 0 {
				break
			}
			continue
		}
		parts := strings.Split(strings.Trim(line, "|"), "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) < 5 || strings.Trim(parts[0], "-: ") == "" {
			continue
		}
		q := Question{Pack: pack, No: parts[0], Kind: parts[1], Text: strings.Trim(parts[2], "`")}
		for _, id := range strings.FieldsFunc(parts[3], func(r rune) bool { return r == ',' || r == '，' || r == '、' || unicode.IsSpace(r) }) {
			q.Entries = append(q.Entries, strings.Trim(id, "`"))
		}
		for _, p := range strings.Split(strings.Join(parts[4:], "|"), "；") {
			var alts []string
			for _, a := range strings.Split(p, " / ") {
				if a = strings.Trim(strings.TrimSpace(a), "`"); a != "" {
					alts = append(alts, a)
				}
			}
			if len(alts) > 0 {
				q.Points = append(q.Points, alts)
			}
		}
		qs = append(qs, q)
	}
	return qs, sc.Err()
}

// Load 读各包的答题评测题（packs 为空时读全部包）。
func Load(ws *core.Workspace, store *core.Store, packs []string) ([]Question, error) {
	if len(packs) == 0 {
		packs = store.PackDirs(true)
	}
	var all []Question
	for _, pack := range packs {
		p := filepath.Join(ws.PacksDir(), pack, "evals.md")
		if !core.IsFile(p) {
			continue
		}
		qs, err := Parse(p, pack)
		if err != nil {
			return nil, err
		}
		all = append(all, qs...)
	}
	return all, nil
}

// Context 是一道题交给模型的上下文：hook 注入的提示 + 命中条目的正文。
type Context struct {
	Text   string
	Routed []string
}

// BuildContext 按问题路由，生成上下文。过期题把“条目”列的条目标成 CHANGED（3 个未复核的提交）。
func BuildContext(ws *core.Workspace, store *core.Store, route *index.Route, q Question) Context {
	cfg := ws.Settings.Route
	hits := match.FindText(route.Entries, q.Text, cfg.TopK, cfg.MinScore, cfg.RelToTop)
	statuses := map[string]fresh.EntryStatus{}
	for k, v := range fresh.LoadStatus(ws).Entries {
		statuses[k] = v
	}
	if IsStale(q) {
		for _, id := range q.Entries {
			statuses[id] = fresh.EntryStatus{Status: fresh.Changed, CheckedAt: time.Now().Format("2006-01-02"),
				Anchors: []fresh.AnchorStatus{{Commits: 3}}}
		}
	}
	var c Context
	if len(hits) == 0 {
		return c
	}
	var items []render.Item
	var bodies []string
	for _, h := range hits {
		c.Routed = append(c.Routed, h.Entry.ID)
		why := h.Why
		if len(why) > 2 {
			why = why[:2]
		}
		items = append(items, render.Item{Entry: h.Entry, Note: strings.Join(why, "；")})
		if e, err := store.Load(h.Entry.Pack, h.Entry.ID); err == nil {
			bodies = append(bodies, fmt.Sprintf("=== references/%s.md\n# %s\n%s", h.Entry.ID, e.Title(), strings.TrimSpace(e.Body())))
		}
	}
	c.Text = render.Hint(items, "按你这句话匹配到", statuses, cfg.HintLimit, "") + "\n\n你打开了这些条目：\n" + strings.Join(bodies, "\n\n")
	return c
}

// IsStale 判断是不是过期题。
func IsStale(q Question) bool { return strings.Contains(q.Kind, "过期") }

const systemPrompt = `你是在 codecairn 仓库（一个 Go 写的命令行工具）里工作的编程助手。这一轮没有工具可用，只能根据给你的上下文和你已有的知识回答。
回答用中文，200 字以内，先给结论，提到具体的函数、文件、配置项和命令。不确定的就直说不确定。`

// Answer 是一个模型对一道题的回答和得分。
type Answer struct {
	Pack, No, Kind, Model, Mode string
	Question                    string
	Text                        string   `json:",omitempty"`
	Err                         string   `json:",omitempty"`
	Hits                        []bool   // 每个要点有没有答到
	Score                       float64  // 答到的要点比例
	JudgeHits                   []bool   `json:",omitempty"`
	JudgeScore                  *float64 `json:",omitempty"`
	Routed                      []string `json:",omitempty"`
	RouteOK                     bool     // 该用到的条目至少命中一篇（未覆盖题：没有条目也算对）
	Usage                       llm.Usage
	LatencyMS                   int64
	ContextTokens               int
}

var spaceRe = regexp.MustCompile(`[\s` + "`" + `*_]+`)

func normalize(s string) string { return strings.ToLower(spaceRe.ReplaceAllString(s, "")) }

// ScorePoints 按要点做子串匹配（忽略大小写、空白和 Markdown 标记）。
func ScorePoints(answer string, points [][]string) ([]bool, float64) {
	a := normalize(answer)
	hits := make([]bool, len(points))
	n := 0
	for i, alts := range points {
		for _, alt := range alts {
			if strings.Contains(a, normalize(alt)) {
				hits[i] = true
				n++
				break
			}
		}
	}
	if len(points) == 0 {
		return hits, 0
	}
	return hits, float64(n) / float64(len(points))
}

const judgeSys = `你在给一个编程助手的回答打分。给你问题、参考要点（每条要点用“或”列出几种可接受的说法）和回答。
对每条要点判断回答里有没有表达出这个意思（措辞不同也算；只说了相反的意思、或者含糊带过不算）。只输出 JSON。`

var judgeSchema = map[string]any{"type": "object", "properties": map[string]any{
	"hits": map[string]any{"type": "array", "items": map[string]any{"type": "boolean"}}}, "required": []string{"hits"}}

// Options 是一次评测的设置。
type Options struct {
	Models   []string
	Baseline bool // 另跑一遍不给知识库的
	Judge    string
	Workers  int
	Out      func(string)
}

// Run 跑评测，返回全部回答。
func Run(ws *core.Workspace, store *core.Store, qs []Question, opt Options) ([]Answer, error) {
	if !core.IsFile(ws.State("route.json")) {
		if _, err := index.WriteRoute(store); err != nil {
			return nil, err
		}
	}
	route := index.LoadRoute(ws)
	ctxs := make([]Context, len(qs))
	for i, q := range qs {
		ctxs[i] = BuildContext(ws, store, route, q)
	}
	clients := map[string]llm.Client{}
	for _, m := range opt.Models {
		cl, err := llm.New(ws, m)
		if err != nil {
			return nil, err
		}
		clients[m] = cl
	}
	var judge llm.Client
	if opt.Judge != "" {
		var err error
		if judge, err = llm.New(ws, opt.Judge); err != nil {
			return nil, err
		}
	}
	modes := []string{"kb"}
	if opt.Baseline {
		modes = append(modes, "none")
	}
	workers := opt.Workers
	if workers <= 0 {
		workers = 4
	}
	type job struct {
		i           int
		model, mode string
	}
	var jobs []job
	for _, m := range opt.Models {
		for _, mode := range modes {
			for i := range qs {
				jobs = append(jobs, job{i, m, mode})
			}
		}
	}
	answers := make([]Answer, len(jobs))
	ch := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range ch {
				j := jobs[k]
				a := ask(clients[j.model], judge, qs[j.i], ctxs[j.i], j.model, j.mode)
				answers[k] = a
				mu.Lock()
				done++
				if opt.Out != nil {
					mark := fmt.Sprintf("%.0f%%", a.Score*100)
					if a.Err != "" {
						mark = "出错：" + core.Head(a.Err, 80)
					}
					opt.Out(fmt.Sprintf("  [%d/%d] %s %s #%s %s", done, len(jobs), j.model, j.mode, a.No, mark))
				}
				mu.Unlock()
			}
		}()
	}
	for k := range jobs {
		ch <- k
	}
	close(ch)
	wg.Wait()
	return answers, nil
}

func ask(cl, judge llm.Client, q Question, c Context, model, mode string) Answer {
	a := Answer{Pack: q.Pack, No: q.No, Kind: q.Kind, Model: model, Mode: mode, Question: q.Text, Routed: c.Routed}
	a.RouteOK = len(q.Entries) == 0 && len(c.Routed) == 0
	for _, want := range q.Entries {
		for _, got := range c.Routed {
			a.RouteOK = a.RouteOK || want == got
		}
	}
	prompt := q.Text
	if mode == "kb" && c.Text != "" {
		prompt = c.Text + "\n\n----\n用户的问题：" + q.Text
		a.ContextTokens = estimateTokens(c.Text)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	r, err := cl.Ask(ctx, llm.Request{System: systemPrompt, Prompt: prompt, MaxTokens: 8192})
	if err != nil {
		a.Err = err.Error()
		a.Hits = make([]bool, len(q.Points))
		return a
	}
	a.Text, a.Usage, a.LatencyMS = r.Text, r.Usage, r.Latency.Milliseconds()
	a.Hits, a.Score = ScorePoints(r.Text, q.Points)
	if judge != nil {
		var lines []string
		for i, alts := range q.Points {
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, strings.Join(alts, " 或 ")))
		}
		jr, err := judge.Ask(ctx, llm.Request{System: judgeSys, Schema: judgeSchema, MaxTokens: 4096,
			Prompt: fmt.Sprintf("问题：%s\n\n参考要点：\n%s\n\n回答：\n%s", q.Text, strings.Join(lines, "\n"), r.Text)})
		if err == nil && jr.JSON != nil {
			raw, _ := jr.JSON["hits"].([]any)
			if len(raw) == len(q.Points) {
				n := 0
				for _, v := range raw {
					b, _ := v.(bool)
					a.JudgeHits = append(a.JudgeHits, b)
					if b {
						n++
					}
				}
				s := float64(n) / float64(len(q.Points))
				a.JudgeScore = &s
			}
		}
	}
	return a
}

func estimateTokens(s string) int {
	cjk, other := 0, 0
	for _, r := range s {
		if match.IsCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	return cjk + (other+3)/4
}

// Summary 是一个模型在一种模式下的汇总。
type Summary struct {
	Model, Mode         string
	N, Errors           int
	Score, Full         float64 // 平均要点覆盖率；全部要点都答到的题占比
	JudgeScore          *float64
	ByKind              map[string]float64
	InTokens, OutTokens int // 平均每题
	CacheRead           int
	CostUSD             float64 // 合计
	P50MS               int64
}

// Summarize 按模型和模式汇总。
func Summarize(answers []Answer) []Summary {
	type key struct{ m, mode string }
	groups := map[key][]Answer{}
	var order []key
	for _, a := range answers {
		k := key{a.Model, a.Mode}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], a)
	}
	var out []Summary
	for _, k := range order {
		as := groups[k]
		s := Summary{Model: k.m, Mode: k.mode, N: len(as), ByKind: map[string]float64{}}
		kindN := map[string]int{}
		var lat []int64
		js, jn := 0.0, 0
		for _, a := range as {
			if a.Err != "" {
				s.Errors++
			}
			s.Score += a.Score
			if a.Score == 1 {
				s.Full++
			}
			s.ByKind[a.Kind] += a.Score
			kindN[a.Kind]++
			s.InTokens += a.Usage.InputTokens + a.Usage.CacheRead + a.Usage.CacheWrite
			s.OutTokens += a.Usage.OutputTokens
			s.CacheRead += a.Usage.CacheRead
			s.CostUSD += a.Usage.CostUSD
			if a.Err == "" {
				lat = append(lat, a.LatencyMS)
			}
			if a.JudgeScore != nil {
				js += *a.JudgeScore
				jn++
			}
		}
		n := float64(len(as))
		s.Score /= n
		s.Full /= n
		s.InTokens /= len(as)
		s.OutTokens /= len(as)
		for k := range s.ByKind {
			s.ByKind[k] /= float64(kindN[k])
		}
		if jn > 0 {
			v := js / float64(jn)
			s.JudgeScore = &v
		}
		if len(lat) > 0 {
			sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
			s.P50MS = lat[len(lat)/2]
		}
		out = append(out, s)
	}
	return out
}

// Kinds 是题目里出现过的类型（按出现顺序）。
func Kinds(qs []Question) []string {
	seen := map[string]bool{}
	var out []string
	for _, q := range qs {
		if !seen[q.Kind] {
			seen[q.Kind] = true
			out = append(out, q.Kind)
		}
	}
	return out
}

// Table 把汇总写成 Markdown 表。
func Table(sums []Summary, kinds []string) string {
	head := "| 模型 | 上下文 | 要点覆盖 | 全对 |"
	sep := "|---|---|---|---|"
	for _, k := range kinds {
		head += " " + k + " |"
		sep += "---|"
	}
	head += " 评审打分 | 输入/题 | 输出/题 | 花费合计 | 耗时中位 | 出错 |"
	sep += "---|---|---|---|---|---|"
	lines := []string{head, sep}
	for _, s := range sums {
		mode := map[string]string{"kb": "知识库", "none": "不给"}[s.Mode]
		row := fmt.Sprintf("| %s | %s | %.0f%% | %.0f%% |", s.Model, mode, s.Score*100, s.Full*100)
		for _, k := range kinds {
			if v, ok := s.ByKind[k]; ok {
				row += fmt.Sprintf(" %.0f%% |", v*100)
			} else {
				row += " – |"
			}
		}
		judge := "–"
		if s.JudgeScore != nil {
			judge = fmt.Sprintf("%.0f%%", *s.JudgeScore*100)
		}
		cost := "–"
		if s.CostUSD > 0 {
			cost = fmt.Sprintf("$%.4f", s.CostUSD)
		}
		row += fmt.Sprintf(" %s | %d | %d | %s | %.1fs | %d |", judge, s.InTokens, s.OutTokens, cost, float64(s.P50MS)/1000, s.Errors)
		lines = append(lines, row)
	}
	return strings.Join(lines, "\n")
}

// RouteRecall 是路由召回：该用到的条目被命中的题占比（和模型无关）。
func RouteRecall(qs []Question, answers []Answer) (int, int) {
	seen := map[string]bool{}
	ok, n := 0, 0
	for _, a := range answers {
		k := a.Pack + "#" + a.No
		if seen[k] {
			continue
		}
		seen[k] = true
		n++
		if a.RouteOK {
			ok++
		}
	}
	return ok, n
}

// Report 是完整的 Markdown 报告：汇总表和每道题的回答。
func Report(qs []Question, answers []Answer) string {
	var b strings.Builder
	ok, n := RouteRecall(qs, answers)
	fmt.Fprintf(&b, "# 答题评测\n\n%s，%d 道题。路由召回 %d/%d（该用的条目被命中）。\n\n", time.Now().Format("2006-01-02 15:04"), len(qs), ok, n)
	b.WriteString(Table(Summarize(answers), Kinds(qs)) + "\n\n")
	b.WriteString("要点覆盖按子串匹配要点（0 token、可复现）；评审打分是 --judge 模型逐条判的结果。输入 token 含缓存命中。花费按各模型配置的价格估算。\n\n## 每道题\n")
	for _, q := range qs {
		fmt.Fprintf(&b, "\n### %s #%s [%s] %s\n\n", q.Pack, q.No, q.Kind, q.Text)
		var pts []string
		for _, p := range q.Points {
			pts = append(pts, strings.Join(p, " / "))
		}
		fmt.Fprintf(&b, "要点：%s\n", strings.Join(pts, "；"))
		for _, a := range answers {
			if a.Pack != q.Pack || a.No != q.No {
				continue
			}
			text := a.Text
			if a.Err != "" {
				text = "（出错）" + a.Err
			}
			fmt.Fprintf(&b, "\n**%s · %s** %.0f%%\n\n> %s\n", a.Model, a.Mode, a.Score*100, strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n> "))
		}
	}
	return b.String()
}

// Save 把原始结果写到 state/bench/<时间>.json，返回路径。
func Save(ws *core.Workspace, answers []Answer) (string, error) {
	dir := filepath.Join(ws.StateDir(), "bench")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, time.Now().Format("20060102-150405")+".json")
	data, err := json.MarshalIndent(answers, "", "  ")
	if err != nil {
		return "", err
	}
	return p, os.WriteFile(p, data, 0o600)
}
