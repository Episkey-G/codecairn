// Package llm 是调模型的一层：Claude（本机 claude -p）和第三方模型（Anthropic 兼容或 OpenAI 兼容接口，
// 如 DeepSeek、MiniMax、Kimi、通义、OpenRouter、本地 Ollama）用同一个接口。
//
// 只给沉淀（distill）和答题评测（bench）用，hook 热路径不调模型。
//
// 模型按名字找，顺序：知识库 codecairn.yml 的 models → 用户配置 ~/.config/codecairn/config.yml 的 models →
// 内置预设（Presets）→ Claude 别名（haiku、sonnet、opus、claude-*，走 claude 命令）。
// 密钥只从环境变量读；配置里写 api_key 会报错（知识库进 git）。
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/secrets"
	"gopkg.in/yaml.v3"
)

// Usage 是一次或多次调用的花费和 token 数。InputTokens 不含缓存命中的部分（和 Anthropic 的口径一致）。
type Usage struct {
	CostUSD      float64 `json:"total_cost_usd"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CacheRead    int     `json:"cache_read_input_tokens"`
	CacheWrite   int     `json:"cache_creation_input_tokens"`
	Calls        int     `json:"calls,omitempty"`
}

// Add 累加另一次调用。
func (u *Usage) Add(o Usage) {
	u.CostUSD += o.CostUSD
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CacheRead += o.CacheRead
	u.CacheWrite += o.CacheWrite
	u.Calls += o.Calls
}

// Request 是一次调用。Schema 不为空时要求模型只输出符合它的 JSON。
type Request struct {
	System, Prompt string
	Schema         map[string]any
	MaxTokens      int
}

// Response 是一次调用的结果。JSON 是从输出里解析出的对象（要了 Schema 才有）。
type Response struct {
	Text    string
	JSON    map[string]any
	Usage   Usage
	Latency time.Duration
}

// Client 调一个模型。
type Client interface {
	Ask(ctx context.Context, req Request) (*Response, error)
	Name() string
}

// Presets 是内置的第三方模型预设，可以在 models 里用同名覆盖。价格是写代码时官网的标价（高峰价，美元/百万 token），
// 会变，以服务商为准；需要准确花费就在 models 里写 price。
var Presets = map[string]core.ModelConfig{
	// DeepSeek：https://api-docs.deepseek.com/guides/anthropic_api ；Anthropic 兼容接口忽略 cache_control，前缀缓存是自动的
	"deepseek": {API: "anthropic", BaseURL: "https://api.deepseek.com/anthropic", Model: "deepseek-flash", APIKeyEnv: "DEEPSEEK_API_KEY",
		Extra: map[string]any{"thinking": map[string]any{"type": "disabled"}},
		Price: core.ModelPrice{Input: 0.3, Output: 1.2, CacheRead: 0.006}},
	"deepseek-pro": {API: "anthropic", BaseURL: "https://api.deepseek.com/anthropic", Model: "deepseek-v4-pro", APIKeyEnv: "DEEPSEEK_API_KEY",
		Extra: map[string]any{"thinking": map[string]any{"type": "disabled"}},
		Price: core.ModelPrice{Input: 1.32, Output: 3.96, CacheRead: 0.044}},
	// MiniMax：国际站 api.minimax.io，国内站 api.minimax.cn；思考关不掉，输出里的思考块会被丢掉（但计入输出 token）
	"minimax":    {API: "anthropic", BaseURL: "https://api.minimax.io/anthropic", Model: "MiniMax-M3", APIKeyEnv: "MINIMAX_API_KEY"},
	"minimax-cn": {API: "anthropic", BaseURL: "https://api.minimax.cn/anthropic", Model: "MiniMax-M3", APIKeyEnv: "MINIMAX_API_KEY"},
	// 直连 Anthropic API（没装 claude 命令、或想用 API key 计费时）
	// Haiku 5.5 默认开思考；这里关掉（只在 effort high 及以下允许，默认 medium）。价格是 10 万 token 以内的档
	"anthropic-haiku": {API: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-haiku-5-5", APIKeyEnv: "ANTHROPIC_API_KEY",
		Extra: map[string]any{"thinking": map[string]any{"type": "disabled"}},
		Price: core.ModelPrice{Input: 0.1, Output: 0.5, CacheRead: 0.01, CacheWrite: 0.125}},
	// 本地 Ollama（OpenAI 兼容），不花钱
	"ollama": {API: "openai", BaseURL: "http://localhost:11434/v1", Model: "qwen3:8b", JSONMode: true},
}

var claudeAlias = regexp.MustCompile(`^(haiku|sonnet|opus|fable)$|^claude-`)

// userModels 是个人的模型配置（不进知识库）：~/.config/codecairn/config.yml 的 models，
// 加上 models.yml（模型页写的）的 models，同名时 models.yml 优先。
func userModels() map[string]core.ModelConfig {
	out := map[string]core.ModelConfig{}
	if data, err := os.ReadFile(core.UserConfigPath()); err == nil {
		var c struct {
			Models map[string]core.ModelConfig `yaml:"models"`
		}
		if yaml.Unmarshal(data, &c) == nil {
			for k, v := range c.Models {
				out[k] = v
			}
		}
	}
	if p, err := core.LoadPersonal(); err == nil {
		for k, v := range p.Models {
			out[k] = v
		}
	}
	return out
}

// Resolve 按名字找模型配置。
func Resolve(ws *core.Workspace, name string) (core.ModelConfig, error) {
	name = strings.TrimSpace(name)
	var mc core.ModelConfig
	found := false
	if ws != nil {
		mc, found = ws.Settings.Models[name]
	}
	if !found {
		mc, found = userModels()[name]
	}
	if !found {
		mc, found = Presets[name]
	}
	if !found {
		if claudeAlias.MatchString(name) {
			return core.ModelConfig{API: "claude-cli", Model: name}, nil
		}
		return mc, core.Errorf("不认识的模型 %q：在 codecairn.yml 的 models 里配置，或用内置预设（%s），或 Claude 别名（haiku、sonnet）", name, strings.Join(PresetNames(), "、"))
	}
	// 只覆盖了部分字段时，用同名预设补齐
	if p, ok := Presets[name]; ok {
		if mc.API == "" {
			mc.API = p.API
		}
		if mc.BaseURL == "" {
			mc.BaseURL = p.BaseURL
		}
		if mc.Model == "" {
			mc.Model = p.Model
		}
		if mc.APIKeyEnv == "" {
			mc.APIKeyEnv = p.APIKeyEnv
		}
		if mc.Extra == nil {
			mc.Extra = p.Extra
		}
		if mc.Price == (core.ModelPrice{}) {
			mc.Price = p.Price
		}
	}
	if mc.APIKey != "" {
		return mc, core.Errorf("模型 %s：不要把密钥写进配置（api_key），改用 api_key_env 指向环境变量", name)
	}
	if mc.API == "" {
		mc.API = "openai"
	}
	if mc.Model == "" {
		mc.Model = name
	}
	return mc, nil
}

// PresetNames 是内置预设的名字。
func PresetNames() []string {
	var out []string
	for k := range Presets {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// New 按名字建一个 Client。dir 是 claude 命令的工作目录。
func New(ws *core.Workspace, name string) (Client, error) {
	mc, err := Resolve(ws, name)
	if err != nil {
		return nil, err
	}
	dir := ""
	if ws != nil {
		dir = ws.Root
	}
	return FromConfig(name, mc, dir)
}

// FromConfig 按配置建一个 Client。
func FromConfig(name string, mc core.ModelConfig, dir string) (Client, error) {
	switch mc.API {
	case "claude-cli":
		if ClaudeBin() == "" {
			return nil, core.Errorf("模型 %s 要用本机的 claude 命令，但没找到", name)
		}
		return &cliClient{name: name, model: mc.Model, dir: dir}, nil
	case "anthropic", "openai":
		if mc.BaseURL == "" {
			return nil, core.Errorf("模型 %s 缺 base_url", name)
		}
		key := ""
		if mc.APIKeyEnv != "" {
			key, _ = secrets.Lookup(mc.APIKeyEnv)
			if key == "" {
				return nil, core.Errorf("模型 %s 缺密钥 %s：在 codecairn ui 的“模型”页填，或 export %s=…", name, mc.APIKeyEnv, mc.APIKeyEnv)
			}
		}
		return &httpClient{name: name, cfg: mc, key: key, http: &http.Client{Timeout: 180 * time.Second}}, nil
	}
	return nil, core.Errorf("模型 %s：api 只能是 anthropic、openai 或 claude-cli，不是 %q", name, mc.API)
}

// ---- 本机 claude 命令 ----

// ClaudeBin 找 claude 命令：PATH 里，或 nvm 装的。
func ClaudeBin() string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	cands, _ := filepath.Glob(core.ExpandUser("~/.nvm/versions/node/*/bin/claude"))
	if len(cands) > 0 {
		sort.Strings(cands)
		return cands[len(cands)-1]
	}
	return ""
}

type cliClient struct {
	name, model, dir string
	// Budget 是单次调用的花费上限（美元），传给 --max-budget-usd
	Budget string
}

func (c *cliClient) Name() string { return c.name }

// SetBudget 设单次调用的花费上限（只对 claude 命令有效）。
func SetBudget(cl Client, usd string) {
	if c, ok := cl.(*cliClient); ok {
		c.Budget = usd
	}
}

func (c *cliClient) Ask(ctx context.Context, req Request) (*Response, error) {
	args := []string{"-p", "--model", c.model, "--tools", "", "--system-prompt", req.System,
		"--no-session-persistence", "--setting-sources", "", "--output-format", "json"}
	if req.Schema != nil {
		sch, _ := json.Marshal(req.Schema)
		args = append(args, "--json-schema", string(sch))
	}
	if c.Budget != "" {
		args = append(args, "--max-budget-usd", c.Budget)
	}
	cmd := exec.CommandContext(ctx, ClaudeBin(), args...)
	cmd.Env = append(os.Environ(), "CODECAIRN_DISTILL=1", "KB_DISTILL=1")
	cmd.Dir = c.dir
	cmd.Stdin = strings.NewReader(req.Prompt)
	var out bytes.Buffer
	cmd.Stdout = &out
	start := time.Now()
	runErr := cmd.Run()
	if runErr != nil && out.Len() == 0 {
		return nil, fmt.Errorf("claude -p：%v", runErr)
	}
	r := ParseCLIResult(out.Bytes())
	r.Latency = time.Since(start)
	if req.Schema != nil && r.JSON == nil {
		r.JSON = ExtractJSON(r.Text)
	}
	return r, nil
}

// ParseCLIResult 读 claude -p --output-format json 的结果：结构化输出、文字、total_cost_usd、usage。
func ParseCLIResult(data []byte) *Response {
	var res struct {
		Structured map[string]any `json:"structured_output"`
		Result     string         `json:"result"`
		Cost       float64        `json:"total_cost_usd"`
		Usage      Usage          `json:"usage"`
	}
	if json.Unmarshal(data, &res) != nil {
		return &Response{}
	}
	u := res.Usage
	u.CostUSD = res.Cost
	u.Calls = 1
	return &Response{Text: res.Result, JSON: res.Structured, Usage: u}
}

// ---- HTTP：Anthropic 兼容和 OpenAI 兼容 ----

type httpClient struct {
	name string
	cfg  core.ModelConfig
	key  string
	http *http.Client
}

func (c *httpClient) Name() string { return c.name }

// schemaInstruction 是不支持结构化输出的接口要附在系统提示后面的话。
func schemaInstruction(schema map[string]any) string {
	b, _ := json.Marshal(schema)
	return "\n\n只输出一个 JSON 对象，不要代码块、不要解释，符合这个 JSON Schema：" + string(b)
}

func (c *httpClient) Ask(ctx context.Context, req Request) (*Response, error) {
	system := req.System
	if req.Schema != nil {
		system += schemaInstruction(req.Schema)
	}
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = c.cfg.MaxTokens
	}
	if maxTok <= 0 {
		maxTok = 4096
	}
	var url string
	body := map[string]any{"model": c.cfg.Model, "max_tokens": maxTok}
	headers := map[string]string{"content-type": "application/json"}
	base := strings.TrimRight(c.cfg.BaseURL, "/")
	if c.cfg.API == "anthropic" {
		url = base + "/v1/messages"
		if strings.HasSuffix(base, "/v1") {
			url = base + "/messages"
		}
		// 系统提示放在前面并标记缓存：同一批调用共享的前缀（规则、条目清单）只按缓存价计费
		body["system"] = []map[string]any{{"type": "text", "text": system, "cache_control": map[string]any{"type": "ephemeral"}}}
		body["messages"] = []map[string]any{{"role": "user", "content": req.Prompt}}
		headers["anthropic-version"] = "2023-06-01"
		if c.key != "" {
			headers["x-api-key"] = c.key
		}
	} else {
		url = base + "/chat/completions"
		body["messages"] = []map[string]any{{"role": "system", "content": system}, {"role": "user", "content": req.Prompt}}
		if req.Schema != nil && c.cfg.JSONMode {
			body["response_format"] = map[string]any{"type": "json_object"}
		}
		if c.key != "" {
			headers["authorization"] = "Bearer " + c.key
		}
	}
	for k, v := range c.cfg.Extra {
		body[k] = v
	}
	payload, _ := json.Marshal(body)
	start := time.Now()
	var data []byte
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * 2 * time.Second):
			}
		}
		var status int
		data, status, err = c.post(ctx, url, headers, payload)
		if err == nil && status == 200 {
			break
		}
		if err == nil {
			err = fmt.Errorf("%s 返回 %d：%s", c.name, status, core.Head(strings.TrimSpace(string(data)), 300))
			if status != 429 && status < 500 {
				return nil, err
			}
		}
	}
	if err != nil {
		return nil, err
	}
	var r *Response
	if c.cfg.API == "anthropic" {
		r, err = parseAnthropic(data)
	} else {
		r, err = parseOpenAI(data)
	}
	if err != nil {
		return nil, err
	}
	r.Latency = time.Since(start)
	r.Usage.CostUSD = Cost(c.cfg.Price, r.Usage)
	if req.Schema != nil {
		r.JSON = ExtractJSON(r.Text)
	}
	return r, nil
}

func (c *httpClient) post(ctx context.Context, url string, headers map[string]string, payload []byte) ([]byte, int, error) {
	hr, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	for k, v := range headers {
		hr.Header.Set(k, v)
	}
	resp, err := c.http.Do(hr)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return data, resp.StatusCode, err
}

func parseAnthropic(data []byte) (*Response, error) {
	var res struct {
		Content []struct {
			Type, Text string
		} `json:"content"`
		Usage struct {
			Input      int `json:"input_tokens"`
			Output     int `json:"output_tokens"`
			CacheRead  int `json:"cache_read_input_tokens"`
			CacheWrite int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("读不懂返回：%v", err)
	}
	var parts []string
	for _, b := range res.Content {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return &Response{Text: StripThinking(strings.Join(parts, "")), Usage: Usage{InputTokens: res.Usage.Input, OutputTokens: res.Usage.Output,
		CacheRead: res.Usage.CacheRead, CacheWrite: res.Usage.CacheWrite, Calls: 1}}, nil
}

func parseOpenAI(data []byte) (*Response, error) {
	var res struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
			Details    struct {
				Cached int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			// DeepSeek 的 OpenAI 格式用这两个字段
			CacheHit int `json:"prompt_cache_hit_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("读不懂返回：%v", err)
	}
	if len(res.Choices) == 0 {
		return nil, fmt.Errorf("返回里没有 choices：%s", core.Head(string(data), 200))
	}
	cached := res.Usage.Details.Cached
	if res.Usage.CacheHit > cached {
		cached = res.Usage.CacheHit
	}
	in := res.Usage.Prompt - cached
	if in < 0 {
		in = 0
	}
	return &Response{Text: StripThinking(res.Choices[0].Message.Content), Usage: Usage{InputTokens: in, OutputTokens: res.Usage.Completion, CacheRead: cached, Calls: 1}}, nil
}

// Cost 按价格表算花费（美元）。
func Cost(p core.ModelPrice, u Usage) float64 {
	return (float64(u.InputTokens)*p.Input + float64(u.OutputTokens)*p.Output +
		float64(u.CacheRead)*p.CacheRead + float64(u.CacheWrite)*p.CacheWrite) / 1e6
}

var thinkRe = regexp.MustCompile(`(?s)<think>.*?</think>`)

// StripThinking 去掉部分模型（MiniMax、Qwen 等）放进正文的 <think>…</think>。
func StripThinking(s string) string {
	return strings.TrimSpace(thinkRe.ReplaceAllString(s, ""))
}

// ExtractJSON 从模型输出里取第一个完整的 JSON 对象：容忍代码块、前后的解释文字。
func ExtractJSON(s string) map[string]any {
	s = StripThinking(s)
	var m map[string]any
	if json.Unmarshal([]byte(s), &m) == nil {
		return m
	}
	for start := strings.IndexByte(s, '{'); start >= 0; {
		depth, inStr, esc := 0, false, false
		for i := start; i < len(s); i++ {
			ch := s[i]
			switch {
			case esc:
				esc = false
			case ch == '\\' && inStr:
				esc = true
			case ch == '"':
				inStr = !inStr
			case !inStr && ch == '{':
				depth++
			case !inStr && ch == '}':
				depth--
				if depth == 0 {
					if json.Unmarshal([]byte(s[start:i+1]), &m) == nil {
						return m
					}
					i = len(s)
				}
			}
		}
		next := strings.IndexByte(s[start+1:], '{')
		if next < 0 {
			break
		}
		start += next + 1
	}
	return nil
}

// Info 是一个可选模型的配置和密钥状态（给 models 命令和 ui 的模型页用）。
type Info struct {
	Name      string           `json:"name"`
	From      string           `json:"from"` // kb | personal | preset | claude
	Config    core.ModelConfig `json:"-"`
	API       string           `json:"api"`
	BaseURL   string           `json:"base_url"`
	Model     string           `json:"model"`
	KeyEnv    string           `json:"key_env"`
	KeySource string           `json:"key_source"` // env | keychain | file | ""（缺）| none（不需要）
	KeyHint   string           `json:"key_hint,omitempty"`
	Price     core.ModelPrice  `json:"price"`
	Error     string           `json:"error,omitempty"`
}

// List 列出能用的模型：知识库 models、个人 models、内置预设，再加 Claude 别名。
func List(ws *core.Workspace) []Info {
	var out []Info
	seen := map[string]bool{}
	add := func(m map[string]core.ModelConfig, from string) {
		var names []string
		for k := range m {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			if seen[k] {
				continue
			}
			seen[k] = true
			in := Info{Name: k, From: from}
			mc, err := Resolve(ws, k)
			if err != nil {
				in.Error = err.Error()
			}
			in.Config, in.API, in.BaseURL, in.Model, in.KeyEnv, in.Price = mc, mc.API, mc.BaseURL, mc.Model, mc.APIKeyEnv, mc.Price
			switch {
			case mc.API == "claude-cli":
				in.KeySource = "none"
			case mc.APIKeyEnv == "":
				in.KeySource = "none"
			default:
				v, src := secrets.Lookup(mc.APIKeyEnv)
				in.KeySource = string(src)
				if v != "" {
					in.KeyHint = secrets.Hint(v)
				}
			}
			out = append(out, in)
		}
	}
	if ws != nil {
		add(ws.Settings.Models, "kb")
	}
	add(userModels(), "personal")
	add(Presets, "preset")
	for _, a := range []string{"haiku", "sonnet", "opus"} {
		if !seen[a] {
			out = append(out, Info{Name: a, From: "claude", API: "claude-cli", Model: a, KeySource: "none"})
		}
	}
	return out
}

// Describe 列出能用的模型：知识库和用户配置的 models、内置预设，以及密钥在不在。
func Describe(ws *core.Workspace) string {
	from := map[string]string{"kb": "知识库 codecairn.yml", "personal": "个人设置", "preset": "内置预设", "claude": "claude 命令"}
	lines := []string{"模型（distill.model、bench --models 里写名字；Claude 别名 haiku / sonnet / opus 走本机 claude 命令）：", ""}
	for _, in := range List(ws) {
		state := ""
		switch {
		case in.Error != "":
			state = "配置有误：" + in.Error
		case in.API == "claude-cli":
			if ClaudeBin() == "" {
				state = "没找到 claude 命令"
			} else {
				state = "claude 命令"
			}
		case in.KeySource == "none":
			state = "不需要密钥"
		case in.KeySource == "env":
			state = "密钥已设置（环境变量 " + in.KeyEnv + "）"
		case in.KeySource == "":
			state = "缺密钥 " + in.KeyEnv + "（在 codecairn ui 的模型页填，或 export）"
		default:
			state = "密钥已设置（" + in.KeyEnv + "，存在" + secrets.BackendLabel() + "）"
		}
		price := "价格未配置，只记 token"
		if in.Price != (core.ModelPrice{}) {
			price = fmt.Sprintf("$%g / $%g 每百万输入 / 输出，缓存读 $%g", in.Price.Input, in.Price.Output, in.Price.CacheRead)
		}
		lines = append(lines, fmt.Sprintf("  %-16s %s · %s %s · %s · %s · 来自%s", in.Name, in.API, in.BaseURL, in.Model, state, price, from[in.From]))
	}
	return strings.Join(lines, "\n")
}

// Ping 发一个很小的请求，确认模型能连上、密钥对。
func Ping(ctx context.Context, ws *core.Workspace, name string) (*Response, error) {
	cl, err := New(ws, name)
	if err != nil {
		return nil, err
	}
	return cl.Ask(ctx, Request{System: "这是连通测试。", Prompt: "只回复 OK 两个字母。", MaxTokens: 1024})
}
