// Package ab 是有知识库 / 无知识库的对照测试：同一批真实提问、同一个模型、同样只给只读工具，
// 两组共用相同的省步骤引导，只有一组额外获得知识和读取权限；每题每组跑几次，看工具调用、
// 读代码步数、耗时、token、费用和答对的要点。只有这样比，两组的题目难度才一样，差别才是知识库带来的。
//
// 题目在知识库的 state 目录（只在本机，不进 git）：.state/ab-questions.jsonl，每行
// {"id":"q01","q":"提问原文","cwd":"/path/to/repo","points":["要点1","要点2"]}。
// 结果写到 .state/ab-results.json，界面“效果”页读它。
//
// 评分请另一个模型（默认同一个便宜模型）逐条判要点：它只看到题目、要点和一份回答，不知道回答来自哪一组。
// 同一份回答重评，组平均能差约 10 个点，所以界面只在区间不跨 0 时才说“更好 / 更差”。
//
// 加 --steer 时比的是“一段省步骤的引导语”有没有用：两组都一样（默认都没有知识库，--steer-on-kb 时都带知识库），
// 只差引导语。结果另存 .state/ab-steer-results.json，不覆盖“效果”页读的知识库对照结果。
package ab

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/effect"
	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/jev"
	"github.com/Episkey-G/codecairn/internal/render"
)

// Question 是一道对照测试题。
type Question struct {
	ID     string   `json:"id"`
	Q      string   `json:"q"`
	Cwd    string   `json:"cwd"`
	Points []string `json:"points"`
}

// Run 是一次运行（一题、一组、第几次）。
type Run struct {
	Searches      int              `json:"searches"`     // 代码 Grep/Glob，排除知识包
	RepeatReads   int              `json:"repeat_reads"` // 代码 Read 参数完全相同的额外次数
	Retrieval     *hooks.Retrieval `json:"retrieval,omitempty"`
	RetrievalSecs float64          `json:"retrieval_secs,omitempty"`
	Q             string           `json:"q"`
	Arm           string           `json:"arm"` // kb | nokb
	Rep           int              `json:"rep"`
	Tools         int              `json:"tools"`
	Code          int              `json:"code"`     // 读代码（Read/Grep/Glob 读的不是条目）
	KBReads       int              `json:"kb_reads"` // 读条目
	Secs          float64          `json:"secs"`
	Input         int              `json:"input_tokens,omitempty"`
	Output        int              `json:"output_tokens,omitempty"`
	CacheRead     int              `json:"cache_read_tokens,omitempty"`
	CacheWrite    int              `json:"cache_write_tokens,omitempty"`
	TotalTokens   int              `json:"total_tokens,omitempty"`
	Tokens        int              `json:"tokens"` // 输入（含写缓存）+ 输出，不含读缓存
	Cost          float64          `json:"cost"`
	Hinted        bool             `json:"hinted,omitempty"`    // 有知识库组：这题有没有注入提示（命中或目录）
	Hint          string           `json:"hint_kind,omitempty"` // hit：按提问命中条目；catalog：没命中，给了目录；""：没有提示
	Answer        string           `json:"answer,omitempty"`
	Hits          []bool           `json:"hits,omitempty"`
	Score         float64          `json:"score"`                 // 命中要点的比例
	Contra        bool             `json:"contradicts,omitempty"` // 评委认为和要点矛盾
	Err           string           `json:"error,omitempty"`
}

// ArmStat 是一组的汇总。
type ArmStat struct {
	P95         float64 `json:"p95_secs,omitempty"`
	N           int     `json:"n"`
	Tools       float64 `json:"tools"` // 中位数
	Code        float64 `json:"code"`
	Secs        float64 `json:"secs"`
	TotalTokens float64 `json:"total_tokens,omitempty"`
	Tokens      float64 `json:"tokens"`
	Cost        float64 `json:"cost"`
	Score       float64 `json:"score"` // 平均
	Full        int     `json:"full"`  // 要点全中的次数
	Contra      int     `json:"contra"`
	Total       float64 `json:"total_cost"`
}

// Diff 是按题配对后，有知识库比无知识库的变化：先把每题两组各自取平均，再对题目平均，给 90% 区间。
type Diff struct {
	Metric string     `json:"metric"`
	NoKB   float64    `json:"nokb"`
	KB     float64    `json:"kb"`
	Delta  float64    `json:"delta"` // kb - nokb
	Pct    float64    `json:"pct"`   // delta / nokb
	CI     [2]float64 `json:"ci"`
	Sig    string     `json:"sig"` // better | worse | same
}

// QStat 是一题两组的对比（每组几次的平均）。
type QStat struct {
	ID     string  `json:"id"`
	Q      string  `json:"q"`
	Hinted bool    `json:"hinted"`
	Hint   string  `json:"hint_kind,omitempty"`
	KB     ArmStat `json:"kb"`
	NoKB   ArmStat `json:"nokb"`
}

// Result 是一次对照测试的结果。
type Result struct {
	SharedSteer    bool               `json:"shared_steer,omitempty"`
	EmbeddingModel string             `json:"embedding_model,omitempty"`
	JevEnabled     bool               `json:"jev_enabled,omitempty"`
	Time           string             `json:"time"`
	Model          string             `json:"model"`
	Judge          string             `json:"judge"`
	Reps           int                `json:"reps"`
	Questions      int                `json:"questions"`
	Arms           map[string]ArmStat `json:"arms"`
	Diffs          []Diff             `json:"diffs"`
	PerQ           []QStat            `json:"per_q"`
	Runs           []Run              `json:"runs"`
	// Steer 非空表示这是引导语对照：arms 的 kb / nokb 分别是“加引导语”和“不加”
	Steer     string `json:"steer,omitempty"`
	SteerOnKB bool   `json:"steer_on_kb,omitempty"`
}

// DefaultSteer 是 --steer builtin 用的引导语，和 hook 默认注入的是同一段（render.DefaultSteer）。
const DefaultSteer = render.DefaultSteer

// SteerResultPath 是引导语对照的结果文件。
func SteerResultPath(ws *core.Workspace) string { return ws.State("ab-steer-results.json") }

// QuestionsPath 是题目文件。
func QuestionsPath(ws *core.Workspace) string { return ws.State("ab-questions.jsonl") }

// ResultPath 是最近一次结果。
func ResultPath(ws *core.Workspace) string { return ws.State("ab-results.json") }

// LoadQuestions 读题目文件。
func LoadQuestions(ws *core.Workspace) ([]Question, error) {
	f, err := os.Open(QuestionsPath(ws))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, core.Errorf("还没有对照测试题：在 %s 每行写一题 {\"id\",\"q\",\"cwd\",\"points\"}", core.Display(QuestionsPath(ws)))
		}
		return nil, err
	}
	defer f.Close()
	var qs []Question
	ids := map[string]bool{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 8*1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var q Question
		if err := json.Unmarshal([]byte(line), &q); err != nil {
			return nil, core.Errorf("%s 第 %d 行：%v", core.Display(QuestionsPath(ws)), n, err)
		}
		if q.ID == "" || q.Q == "" || q.Cwd == "" || len(q.Points) == 0 {
			return nil, core.Errorf("%s 第 %d 行：id、q、cwd、points 都要有", core.Display(QuestionsPath(ws)), n)
		}
		if ids[q.ID] {
			return nil, core.Errorf("%s 第 %d 行：题目 id %q 重复", core.Display(QuestionsPath(ws)), n, q.ID)
		}
		ids[q.ID] = true
		qs = append(qs, q)
	}
	return qs, sc.Err()
}

// LoadResult 读最近一次结果；没有时返回 nil。
func LoadResult(ws *core.Workspace) *Result {
	b, err := os.ReadFile(ResultPath(ws))
	if err != nil {
		return nil
	}
	var r Result
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

// Options 是运行参数。
type Options struct {
	Model, Judge string
	Reps         int
	Parallel     int
	Timeout      time.Duration
	Only         map[string]bool
	Bin          string                        // claude 可执行文件
	Steer        string                        // 非空时比较引导语：处理组在提示里多这一段，其余和对照组一样
	SteerOnKB    bool                          // 比较引导语时两组都带知识库提示（默认两组都不带）
	Log          func(format string, a ...any) // 进度
}

// Hint 是有知识库组这题拿到的提示：和真实 hook 的文字一样，再加一句知识库在哪
// （真实使用时知识包是装好的 skill，Agent 知道目录；测试里用 --add-dir 给它读权限）。
func Hint(ws *core.Workspace, q Question) (string, bool) {
	h, _ := HintKind(ws, q)
	return h, h != "" && !strings.HasPrefix(h, "知识包（skill）在")
}

// HintKind 和 Hint 一样，另外说明是命中（hit）、目录（catalog）还是没有提示（""）。
func HintKind(ws *core.Workspace, q Question) (string, string) {
	return formatHint(ws, hooks.Preview(ws, q.Q, q.Cwd))
}

func formatHint(ws *core.Workspace, h string) (string, string) {
	kind := ""
	switch {
	case strings.HasPrefix(h, "知识包目录"):
		kind = "catalog"
	case h != "":
		kind = "hit"
	}
	loc := fmt.Sprintf("知识包（skill）在 %s/<包>/，条目在 references/<id>.md，SKILL.md 有目录。", ws.PacksDir())
	if h == "" {
		return loc, kind
	}
	return h + "\n" + loc, kind
}

// Ask 是两组都一样附在题目后面的要求：让回答落到具体位置，评分时少些分歧。
const Ask = "\n\n（只通过阅读代码和资料回答；结论给出具体的文件、函数或配置位置。）"

// args 是一次运行的命令行：只读工具，不加载用户和项目的设置、hook、MCP、记忆，不写会话记录，
// 两组完全一样，只差提示和知识库的读权限。题目从标准输入给（--allowedTools 这类参数会吞掉后面的位置参数）。
func args(model, hint, kbRoot string) []string {
	a := []string{"-p", "--model", model, "--output-format", "stream-json", "--verbose",
		"--tools", "Read,Grep,Glob", "--allowedTools", "Read,Grep,Glob",
		"--setting-sources", "", "--settings", `{"disableAllHooks":true}`,
		"--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence"}
	if hint != "" {
		a = append(a, "--append-system-prompt", hint)
	}
	if hint != "" && kbRoot != "" { // kbRoot 为空：这一组不给知识库读权限（引导语对照的无知识库组）
		a = append(a, "--add-dir", kbRoot)
	}
	return a
}

func cmdEnv() []string {
	env := os.Environ()
	filtered := env[:0]
	for _, s := range env {
		if !strings.HasPrefix(s, "CODECAIRN_JEV_API_KEY=") {
			filtered = append(filtered, s)
		}
	}
	return append(filtered, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", "CODECAIRN_DISTILL=1")
}

// ParseStream 从 stream-json 输出里取出工具调用、耗时、token、费用和最终回答。
func ParseStream(out []byte) Run {
	reads := map[string]bool{}
	var r Run
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		var x map[string]any
		if json.Unmarshal(sc.Bytes(), &x) != nil {
			continue
		}
		switch x["type"] {
		case "assistant":
			msg, _ := x["message"].(map[string]any)
			list, _ := msg["content"].([]any)
			for _, ci := range list {
				c, _ := ci.(map[string]any)
				if c == nil || c["type"] != "tool_use" {
					continue
				}
				n, _ := c["name"].(string)
				r.Tools++
				switch k, _ := effect.Classify(n, c["input"]); k {
				case effect.KindKB:
					r.KBReads++
				case effect.KindCode:
					r.Code++
					switch n {
					case "Grep", "Glob":
						r.Searches++
					case "Read":
						if input, ok := c["input"].(map[string]any); ok && input["file_path"] != nil {
							key, _ := json.Marshal(input)
							if reads[string(key)] {
								r.RepeatReads++
							}
							reads[string(key)] = true
						}
					}
				}
			}
		case "result":
			if d, ok := x["duration_ms"].(float64); ok {
				r.Secs = d / 1000
			}
			if c, ok := x["total_cost_usd"].(float64); ok {
				r.Cost = c
			}
			if u, ok := x["usage"].(map[string]any); ok {
				r.Input, r.Output = num(u["input_tokens"]), num(u["output_tokens"])
				r.CacheRead, r.CacheWrite = num(u["cache_read_input_tokens"]), num(u["cache_creation_input_tokens"])
				r.Tokens = r.Input + r.Output + r.CacheWrite
				r.TotalTokens = r.Tokens + r.CacheRead
			}
			r.Answer, _ = x["result"].(string)
			if e, _ := x["is_error"].(bool); e && r.Err == "" {
				r.Err = "模型返回错误：" + core.Head(r.Answer, 200)
			}
		}
	}
	if r.Answer == "" && r.Err == "" {
		r.Err = "没有拿到回答"
	}
	return r
}

func num(v any) int {
	f, _ := v.(float64)
	return int(f)
}

func runOnce(ctx context.Context, opt Options, q Question, arm, hint, kbRoot string) Run {
	ctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, opt.Bin, args(opt.Model, hint, kbRoot)...)
	cmd.Dir, cmd.Env, cmd.Stdin = q.Cwd, cmdEnv(), strings.NewReader(q.Q+Ask)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	r := ParseStream(out)
	if err != nil && r.Answer == "" {
		r.Err = strings.TrimSpace(err.Error() + " " + core.Head(errb.String(), 300))
	}
	return r
}

var jsonObjRe = regexp.MustCompile(`(?s)\{.*\}`)

// judgePrompt 让评委逐条判要点；它不知道回答来自哪一组。
func judgePrompt(q Question, answer string) string {
	var b strings.Builder
	b.WriteString("你是严格的评分员。下面是一个问题、参考要点和一份回答。逐条判断回答有没有明确覆盖每个要点：")
	b.WriteString("意思对、说到了要点里的具体内容（文件、函数、配置、数值）才算，不要求原话；含糊带过、只说“可能”或“需要核实”而没给出要点内容的，不算。")
	b.WriteString("再判断回答里有没有和参考要点直接矛盾的说法。\n")
	b.WriteString("只输出一个 JSON：{\"hits\":[true/false，按要点顺序],\"contradicts\":true/false}\n\n")
	b.WriteString("问题：" + q.Q + "\n参考要点：\n")
	for i, p := range q.Points {
		fmt.Fprintf(&b, "%d. %s\n", i+1, p)
	}
	b.WriteString("\n回答：\n" + core.Head(answer, 6000))
	return b.String()
}

func judge(ctx context.Context, opt Options, q Question, answer string) ([]bool, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, opt.Bin, "-p", "--model", opt.Judge, "--output-format", "json", "--tools", "",
		"--setting-sources", "", "--settings", `{"disableAllHooks":true}`, "--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence")
	cmd.Env, cmd.Stdin, cmd.Dir = cmdEnv(), strings.NewReader(judgePrompt(q, answer)), os.TempDir()
	out, err := cmd.Output()
	if err != nil {
		return nil, false, err
	}
	var env struct {
		Result string `json:"result"`
	}
	if json.Unmarshal(out, &env) != nil {
		return nil, false, core.Errorf("评委输出不是 JSON")
	}
	var v struct {
		Hits        []bool `json:"hits"`
		Contradicts bool   `json:"contradicts"`
	}
	if err := json.Unmarshal([]byte(jsonObjRe.FindString(env.Result)), &v); err != nil {
		return nil, false, core.Errorf("评委回答解析失败：%s", core.Head(env.Result, 120))
	}
	if len(v.Hits) != len(q.Points) {
		return nil, false, core.Errorf("评委给了 %d 个判断，要点有 %d 个", len(v.Hits), len(q.Points))
	}
	return v.Hits, v.Contradicts, nil
}

// Execute 跑对照测试：每题每组 Reps 次，并行 Parallel 个；回答全部跑完后打乱顺序再逐份评分。
func Execute(ws *core.Workspace, qs []Question, opt Options) (*Result, error) {
	if opt.Bin == "" {
		opt.Bin = "claude"
	}
	if _, err := exec.LookPath(opt.Bin); err != nil {
		return nil, core.Errorf("找不到 %s：对照测试用 Claude Code 的命令行跑", opt.Bin)
	}
	if opt.Model == "" {
		opt.Model = "haiku"
	}
	if opt.Judge == "" {
		opt.Judge = opt.Model
	}
	opt.Reps = max(opt.Reps, 1)
	opt.Parallel = max(opt.Parallel, 1)
	if opt.Timeout <= 0 {
		opt.Timeout = 10 * time.Minute
	}
	if opt.Log == nil {
		opt.Log = func(string, ...any) {}
	}
	kbRoot := ws.PacksDir()
	var sel []Question
	for _, q := range qs {
		if len(opt.Only) == 0 || opt.Only[q.ID] {
			sel = append(sel, q)
		}
	}
	if len(sel) == 0 {
		return nil, core.Errorf("没有要跑的题")
	}
	type job struct {
		q    Question
		arm  string
		rep  int
		hint string
	}
	var jobs []job
	kinds := map[string]string{}
	useKB := opt.Steer == "" || opt.SteerOnKB
	if !useKB {
		kbRoot = ""
	}
	for _, q := range sel {
		h, kind := "", ""
		if useKB && opt.Steer != "" {
			h, kind = HintKind(ws, q)
		}
		kinds[q.ID] = kind
		treat, ctrl := h, ""
		if opt.Steer == "" && ws.Settings.Route.Steer != "off" {
			ctrl = hooks.SteerText(ws)
			treat = ctrl
		}
		if opt.Steer != "" {
			base := ""
			if opt.SteerOnKB {
				base = h + "\n\n"
			}
			treat, ctrl = base+opt.Steer, strings.TrimSpace(base)
		}
		for rep := 1; rep <= opt.Reps; rep++ {
			jobs = append(jobs, job{q, "kb", rep, treat}, job{q, "nokb", rep, ctrl})
		}
	}
	rand.New(rand.NewSource(time.Now().UnixNano())).Shuffle(len(jobs), func(i, j int) { jobs[i], jobs[j] = jobs[j], jobs[i] })
	runs := make([]Run, len(jobs))
	ctx := context.Background()
	var mu sync.Mutex
	done := 0
	parallel(len(jobs), opt.Parallel, func(i int) {
		j := jobs[i]
		dir := kbRoot
		if j.arm == "nokb" && opt.Steer == "" {
			dir = ""
		}
		kind := kinds[j.q.ID]
		var retrieval *hooks.Retrieval
		var elapsed float64
		if j.arm == "kb" && opt.Steer == "" {
			start := time.Now()
			hint, usage := hooks.Prepare(ws, j.q.Q, j.q.Cwd)
			retrieval = &usage
			h, k := formatHint(ws, hint)
			j.hint, kind = strings.TrimSpace(h+"\n\n"+j.hint), k
			elapsed = time.Since(start).Seconds()
		}
		r := runOnce(ctx, opt, j.q, j.arm, j.hint, dir)
		if retrieval != nil {
			r.Retrieval = retrieval
			r.RetrievalSecs = elapsed
			r.Secs += elapsed
			r.Cost += retrieval.Jev.EstimatedUSD()
			r.TotalTokens += retrieval.RerankTokens + retrieval.EmbedTokens + retrieval.Jev.Input + retrieval.Jev.Output
		}
		r.Q, r.Arm, r.Rep = j.q.ID, j.arm, j.rep
		if useKB && (j.arm == "kb" || opt.Steer != "") {
			r.Hint, r.Hinted = kind, kind != ""
		}
		runs[i] = r
		mu.Lock()
		done++
		opt.Log("[%d/%d] %s %s #%d：%d 次工具，%.0f 秒%s", done, len(jobs), r.Q, r.Arm, r.Rep, r.Tools, r.Secs, errNote(r.Err))
		mu.Unlock()
	})
	// 全部回答跑完后打乱顺序再评分：评委每次只看一份回答，不知道它来自哪一组
	order := rand.New(rand.NewSource(time.Now().UnixNano())).Perm(len(runs))
	byID := map[string]Question{}
	for _, q := range sel {
		byID[q.ID] = q
	}
	done = 0
	parallel(len(order), opt.Parallel, func(k int) {
		r := &runs[order[k]]
		if r.Err == "" {
			q := byID[r.Q]
			// 评委偶尔给错个数或输出不成 JSON：重试几次，免得整次运行被排除、两组次数不一样
			var hits []bool
			var contra bool
			var err error
			for try := 0; try < 3; try++ {
				if hits, contra, err = judge(ctx, opt, q, r.Answer); err == nil {
					break
				}
			}
			if err != nil {
				r.Err = "评分失败：" + err.Error()
			} else {
				r.Hits, r.Contra = hits, contra
				n := 0
				for _, h := range hits {
					if h {
						n++
					}
				}
				r.Score = float64(n) / float64(len(hits))
			}
		}
		mu.Lock()
		done++
		opt.Log("评分 [%d/%d]", done, len(order))
		mu.Unlock()
	})
	sort.SliceStable(runs, func(i, j int) bool {
		if runs[i].Q != runs[j].Q {
			return runs[i].Q < runs[j].Q
		}
		if runs[i].Arm != runs[j].Arm {
			return runs[i].Arm < runs[j].Arm
		}
		return runs[i].Rep < runs[j].Rep
	})
	res := Summarize(sel, runs)
	res.Time, res.Model, res.Judge, res.Reps = time.Now().UTC().Format(time.RFC3339), opt.Model, opt.Judge, opt.Reps
	res.Steer, res.SteerOnKB = opt.Steer, opt.SteerOnKB
	res.SharedSteer = opt.Steer == "" && ws.Settings.Route.Steer != "off"
	if opt.Steer == "" {
		res.EmbeddingModel = ws.Settings.Route.EmbeddingModel
		res.JevEnabled = jev.Enabled(ws)
	}
	return res, nil
}

// parallel 用最多 n 个并发跑 f(0..count-1)。
func parallel(count, n int, f func(int)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, n)
	for i := 0; i < count; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			f(i)
		}(i)
	}
	wg.Wait()
}

func errNote(e string) string {
	if e == "" {
		return ""
	}
	return "（" + core.Head(e, 80) + "）"
}

// Save 写结果。
func Save(ws *core.Workspace, r *Result) error {
	if err := os.MkdirAll(ws.StateDir(), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	p := ResultPath(ws)
	if r.Steer != "" {
		p = SteerResultPath(ws)
	}
	return os.WriteFile(p, b, 0o644)
}

func okRuns(runs []Run, f func(Run) bool) []Run {
	var out []Run
	for _, r := range runs {
		if r.Err == "" && f(r) {
			out = append(out, r)
		}
	}
	return out
}

func armStat(rs []Run) ArmStat {
	s := ArmStat{N: len(rs)}
	if len(rs) == 0 {
		return s
	}
	get := func(f func(Run) float64) []float64 {
		out := make([]float64, len(rs))
		for i, r := range rs {
			out[i] = f(r)
		}
		return out
	}
	s.Tools = median(get(func(r Run) float64 { return float64(r.Tools) }))
	s.Code = median(get(func(r Run) float64 { return float64(r.Code) }))
	secs := get(func(r Run) float64 { return r.Secs })
	sort.Float64s(secs)
	s.P95 = secs[int(math.Ceil(0.95*float64(len(secs))))-1]
	s.Secs = median(secs)
	s.TotalTokens = median(get(func(r Run) float64 { return float64(r.TotalTokens) }))
	s.Tokens = median(get(func(r Run) float64 { return float64(r.Tokens) }))
	s.Cost = median(get(func(r Run) float64 { return r.Cost }))
	s.Score = mean(get(func(r Run) float64 { return r.Score }))
	for _, r := range rs {
		s.Total += r.Cost
		if r.Contra {
			s.Contra++
		}
		if len(r.Hits) > 0 && r.Score == 1 {
			s.Full++
		}
	}
	return s
}

// Summarize 汇总：两组的中位数、按题配对的平均差和区间、逐题对比。
func Summarize(qs []Question, runs []Run) *Result {
	res := &Result{Questions: len(qs), Arms: map[string]ArmStat{}, Runs: runs}
	for _, arm := range []string{"kb", "nokb"} {
		res.Arms[arm] = armStat(okRuns(runs, func(r Run) bool { return r.Arm == arm }))
	}
	var paired []QStat
	for _, q := range qs {
		k := armStat(okRuns(runs, func(r Run) bool { return r.Q == q.ID && r.Arm == "kb" }))
		n := armStat(okRuns(runs, func(r Run) bool { return r.Q == q.ID && r.Arm == "nokb" }))
		hinted, kind := false, ""
		for _, r := range runs {
			if r.Q == q.ID && r.Hinted {
				hinted, kind = true, r.Hint
			}
		}
		qs := QStat{ID: q.ID, Q: q.Q, Hinted: hinted, Hint: kind, KB: k, NoKB: n}
		res.PerQ = append(res.PerQ, qs)
		if k.N > 0 && n.N > 0 {
			paired = append(paired, qs)
		}
	}
	// 每题内部取平均再比（题目难度一样），对题目做自助法给区间
	for _, m := range []struct {
		name   string
		f      func([]Run) float64
		higher bool // 越高越好
	}{
		{"tools", func(rs []Run) float64 {
			return mean(vals(rs, func(r Run) float64 { return float64(r.Tools) }))
		}, false},
		{"code", func(rs []Run) float64 {
			return mean(vals(rs, func(r Run) float64 { return float64(r.Code) }))
		}, false},
		{"searches", func(rs []Run) float64 { return mean(vals(rs, func(r Run) float64 { return float64(r.Searches) })) }, false},
		{"repeat_reads", func(rs []Run) float64 { return mean(vals(rs, func(r Run) float64 { return float64(r.RepeatReads) })) }, false},
		{"secs", func(rs []Run) float64 { return mean(vals(rs, func(r Run) float64 { return r.Secs })) }, false},
		{"tokens", func(rs []Run) float64 {
			return mean(vals(rs, func(r Run) float64 { return float64(r.Tokens) }))
		}, false},
		{"total_tokens", func(rs []Run) float64 { return mean(vals(rs, func(r Run) float64 { return float64(r.TotalTokens) })) }, false},
		{"cost", func(rs []Run) float64 { return mean(vals(rs, func(r Run) float64 { return r.Cost })) }, false},
		{"score", func(rs []Run) float64 { return mean(vals(rs, func(r Run) float64 { return r.Score })) }, true},
	} {
		var ks, ns []float64
		for _, p := range paired {
			ks = append(ks, m.f(okRuns(runs, func(r Run) bool { return r.Q == p.ID && r.Arm == "kb" })))
			ns = append(ns, m.f(okRuns(runs, func(r Run) bool { return r.Q == p.ID && r.Arm == "nokb" })))
		}
		if len(ks) == 0 || (m.name == "total_tokens" && mean(ks) == 0 && mean(ns) == 0) {
			continue
		}
		d := Diff{Metric: m.name, KB: mean(ks), NoKB: mean(ns)}
		d.Delta = d.KB - d.NoKB
		if d.NoKB != 0 {
			d.Pct = d.Delta / d.NoKB
		}
		d.CI = pairedCI(ks, ns)
		d.Sig = "same"
		if len(ks) >= 5 && (d.CI[0] > 0 || d.CI[1] < 0) {
			if (d.Delta > 0) == m.higher {
				d.Sig = "better"
			} else {
				d.Sig = "worse"
			}
		}
		res.Diffs = append(res.Diffs, d)
	}
	return res
}

func vals(rs []Run, f func(Run) float64) []float64 {
	out := make([]float64, len(rs))
	for i, r := range rs {
		out[i] = f(r)
	}
	return out
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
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

// pairedCI 是“每题差值的平均”的 90% 区间：按题有放回重抽 2000 次。种子固定，结果可复现。
func pairedCI(kb, nokb []float64) [2]float64 {
	n := len(kb)
	diffs := make([]float64, n)
	for i := range kb {
		diffs[i] = kb[i] - nokb[i]
	}
	r := rand.New(rand.NewSource(1))
	const B = 2000
	ms := make([]float64, B)
	for b := 0; b < B; b++ {
		s := 0.0
		for i := 0; i < n; i++ {
			s += diffs[r.Intn(n)]
		}
		ms[b] = s / float64(n)
	}
	sort.Float64s(ms)
	return [2]float64{ms[B*5/100], ms[B*95/100]}
}

// Text 是给终端看的摘要。
func (r *Result) Text() []string {
	if r == nil {
		return []string{"还没有对照测试结果：写好 .state/ab-questions.jsonl 后跑 codecairn ab run"}
	}
	k, n := r.Arms["kb"], r.Arms["nokb"]
	title, ln, lk := "对照测试", "无知识库", "有知识库"
	if r.Steer != "" {
		title, ln, lk = "引导语对照（两组都不带知识库）", "不加引导", "加引导语"
		if r.SteerOnKB {
			title = "引导语对照（两组都带知识库）"
		}
	}
	out := []string{fmt.Sprintf("%s %s：%d 题，每题每组 %d 次，模型 %s，评委 %s", title, r.Time, r.Questions, r.Reps, r.Model, r.Judge),
		fmt.Sprintf("  %-8s %4s %8s %8s %8s %9s %9s %8s %6s %6s", "", "次数", "工具调用", "读代码", "耗时秒", "token", "费用", "要点", "全中", "矛盾"),
		fmt.Sprintf("  %-8s %4d %8.0f %8.0f %8.0f %9.0f %9.4f %7.0f%% %6d %6d", ln, n.N, n.Tools, n.Code, n.Secs, n.Tokens, n.Cost, n.Score*100, n.Full, n.Contra),
		fmt.Sprintf("  %-8s %4d %8.0f %8.0f %8.0f %9.0f %9.4f %7.0f%% %6d %6d", lk, k.N, k.Tools, k.Code, k.Secs, k.Tokens, k.Cost, k.Score*100, k.Full, k.Contra),
		"按题配对（每题两组各取平均再比；区间跨 0 时不判优劣）："}
	names := map[string]string{"tools": "工具调用", "code": "读代码", "searches": "源码搜索", "repeat_reads": "相同参数重复读", "secs": "耗时", "tokens": "非缓存读 token", "total_tokens": "总 token（含缓存读）", "cost": "费用", "score": "要点命中"}
	sig := map[string]string{"better": "更好", "worse": "更差", "same": "看不出差别"}
	for _, d := range r.Diffs {
		if d.Metric == "score" {
			out = append(out, fmt.Sprintf("  %s：%.0f%% → %.0f%%（%+.0f 个点，90%% 区间 %+.0f～%+.0f），%s", names[d.Metric], d.NoKB*100, d.KB*100, d.Delta*100, d.CI[0]*100, d.CI[1]*100, sig[d.Sig]))
			continue
		}
		if d.NoKB == 0 {
			out = append(out, fmt.Sprintf("  %s：%s → %s，%s", names[d.Metric], fmtV(d.Metric, d.NoKB), fmtV(d.Metric, d.KB), sig[d.Sig]))
			continue
		}
		out = append(out, fmt.Sprintf("  %s：%s → %s（%+.0f%%），%s", names[d.Metric], fmtV(d.Metric, d.NoKB), fmtV(d.Metric, d.KB), d.Pct*100, sig[d.Sig]))
	}
	return out
}

func fmtV(metric string, v float64) string {
	switch metric {
	case "cost":
		return fmt.Sprintf("$%.4f", v)
	case "secs":
		return fmt.Sprintf("%.0f 秒", v)
	default:
		return fmt.Sprintf("%.1f", math.Round(v*10)/10)
	}
}
