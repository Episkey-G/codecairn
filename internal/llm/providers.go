package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/secrets"
)

// 服务商（provider）：和 Cherry Studio、LobeChat 这类客户端一样，先选一个服务商、填它的地址和密钥，
// 再从它的模型列表里挑要用的模型。模型用 “服务商/模型 ID” 来指：deepseek/deepseek-flash、minimax-cn/MiniMax-M3。
//
// 内置服务商只带地址和密钥名，不写死模型：模型列表从服务商那里拉（GET /v1/models 或 /models），拉不到再手填。
// 每个服务商一把密钥（MiniMax 国际站和国内站是两个账号体系，密钥也分开）。

// ProviderDef 是一个服务商的完整配置：内置的默认值加上个人设置里改过的部分。
type ProviderDef struct {
	ID string `json:"id"`
	core.Provider
	// DefaultBaseURL 是内置的默认地址（自己加的服务商为空）
	DefaultBaseURL string `json:"default_base_url,omitempty"`
	// ModelsURL 是列模型的地址（OpenAI 格式），为空时按接口格式推
	ModelsURL string `json:"-"`
	Builtin   bool   `json:"builtin"`
	// Site 是拿密钥的地方
	Site string `json:"site,omitempty"`
	// NoKey 表示不需要密钥（本地 Ollama）
	NoKey bool `json:"no_key,omitempty"`
}

// builtinProviders 是内置服务商，顺序就是页面上的顺序。地址是各家文档写的，会变，可以在页面上改。
var builtinProviders = []ProviderDef{
	// https://api-docs.deepseek.com/guides/anthropic_api ：Anthropic 兼容接口忽略 cache_control，前缀缓存是自动的；
	// 列模型在 OpenAI 格式的 https://api.deepseek.com/models
	{ID: "deepseek", Provider: core.Provider{Name: "DeepSeek", API: "anthropic", BaseURL: "https://api.deepseek.com/anthropic", KeyEnv: "DEEPSEEK_API_KEY",
		Extra: map[string]any{"thinking": map[string]any{"type": "disabled"}}},
		ModelsURL: "https://api.deepseek.com/models", Site: "https://platform.deepseek.com/api_keys"},
	// MiniMax 国际站和国内站：两个账号体系，两把密钥。思考关不掉，输出里的思考块会被丢掉（但计入输出 token）
	{ID: "minimax", Provider: core.Provider{Name: "MiniMax 国际站", API: "anthropic", BaseURL: "https://api.minimax.io/anthropic", KeyEnv: "MINIMAX_API_KEY"},
		Site: "https://platform.minimax.io"},
	{ID: "minimax-cn", Provider: core.Provider{Name: "MiniMax 国内站", API: "anthropic", BaseURL: "https://api.minimax.cn/anthropic", KeyEnv: "MINIMAX_CN_API_KEY"},
		Site: "https://platform.minimaxi.com"},
	{ID: "anthropic", Provider: core.Provider{Name: "Anthropic", API: "anthropic", BaseURL: "https://api.anthropic.com", KeyEnv: "ANTHROPIC_API_KEY"},
		Site: "https://console.anthropic.com"},
	{ID: "openai", Provider: core.Provider{Name: "OpenAI", API: "openai", BaseURL: "https://api.openai.com/v1", KeyEnv: "OPENAI_API_KEY"},
		Site: "https://platform.openai.com/api-keys"},
	{ID: "openrouter", Provider: core.Provider{Name: "OpenRouter", API: "openai", BaseURL: "https://openrouter.ai/api/v1", KeyEnv: "OPENROUTER_API_KEY"},
		Site: "https://openrouter.ai/keys"},
	{ID: "moonshot", Provider: core.Provider{Name: "Kimi（月之暗面）", API: "openai", BaseURL: "https://api.moonshot.cn/v1", KeyEnv: "MOONSHOT_API_KEY"},
		Site: "https://platform.moonshot.cn"},
	{ID: "dashscope", Provider: core.Provider{Name: "通义千问（阿里云百炼）", API: "openai", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", KeyEnv: "DASHSCOPE_API_KEY"},
		Site: "https://bailian.console.aliyun.com"},
	{ID: "ollama", Provider: core.Provider{Name: "Ollama（本机）", API: "openai", BaseURL: "http://localhost:11434/v1", JSONMode: true}, NoKey: true},
}

// KnownPrices 是写代码时服务商公布的价格（美元 / 百万 token，高峰价），按模型 ID。会变，以服务商为准；
// 个人设置里 providers.<id>.prices 可以覆盖。没有价格的模型只记 token，不算钱。
var KnownPrices = map[string]core.ModelPrice{
	"deepseek-flash":   {Input: 0.3, Output: 1.2, CacheRead: 0.006},
	"deepseek-v4-pro":  {Input: 1.32, Output: 3.96, CacheRead: 0.044},
	"claude-haiku-5-5": {Input: 0.1, Output: 0.5, CacheRead: 0.01, CacheWrite: 0.125},
}

// modelExtra 是个别模型要并进请求体的参数。Haiku 5.5 默认开思考，这里关掉
var modelExtra = map[string]map[string]any{
	"claude-haiku-5-5": {"thinking": map[string]any{"type": "disabled"}},
}

// Aliases 是旧版本的模型名，继续能用：distill.model: deepseek 等于 deepseek/deepseek-flash。
var Aliases = map[string]string{
	"deepseek":        "deepseek/deepseek-flash",
	"deepseek-pro":    "deepseek/deepseek-v4-pro",
	"minimax":         "minimax/MiniMax-M3",
	"minimax-cn":      "minimax-cn/MiniMax-M3",
	"anthropic-haiku": "anthropic/claude-haiku-5-5",
	"ollama":          "ollama/qwen3:8b",
}

var (
	providerIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	modelIDRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$`)
)

// ValidProviderID 检查服务商 ID。
func ValidProviderID(id string) error {
	if !providerIDRe.MatchString(id) {
		return core.Errorf("服务商 ID 只能用小写字母、数字和 -，字母开头，32 个字符以内：%q", id)
	}
	return nil
}

// ValidModelID 检查模型 ID。
func ValidModelID(id string) error {
	if !modelIDRe.MatchString(id) {
		return core.Errorf("模型 ID 只能有字母、数字和 ._:/@+-：%q", id)
	}
	return nil
}

// KeyEnvFor 是自己加的服务商的密钥名：my-proxy → MY_PROXY_API_KEY。
func KeyEnvFor(id string) string {
	return strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_API_KEY"
}

// Providers 列出所有服务商：内置的（合上个人改过的地址和启用的模型），再加自己加的。
func Providers() []ProviderDef {
	p, _ := core.LoadPersonal()
	var out []ProviderDef
	seen := map[string]bool{}
	for _, b := range builtinProviders {
		d := b
		d.Builtin = true
		d.DefaultBaseURL = b.BaseURL
		if o, ok := p.Providers[b.ID]; ok {
			if o.BaseURL != "" {
				d.BaseURL = o.BaseURL
			}
			if o.API != "" {
				d.API = o.API
			}
			d.Models = o.Models
			if o.Prices != nil {
				d.Prices = o.Prices
			}
			if o.Extra != nil {
				d.Extra = o.Extra
			}
			d.JSONMode = d.JSONMode || o.JSONMode
		}
		seen[b.ID] = true
		out = append(out, d)
	}
	var custom []string
	for id := range p.Providers {
		if !seen[id] && ValidProviderID(id) == nil {
			custom = append(custom, id)
		}
	}
	sort.Strings(custom)
	for _, id := range custom {
		d := ProviderDef{ID: id, Provider: p.Providers[id]}
		if d.Name == "" {
			d.Name = id
		}
		if d.API == "" {
			d.API = "openai"
		}
		if d.KeyEnv == "" {
			d.KeyEnv = KeyEnvFor(id)
		}
		out = append(out, d)
	}
	return out
}

// FindProvider 按 ID 找服务商。
func FindProvider(id string) (ProviderDef, bool) {
	for _, d := range Providers() {
		if d.ID == id {
			return d, true
		}
	}
	return ProviderDef{}, false
}

// IsBuiltinProvider 说明 id 是不是内置服务商。
func IsBuiltinProvider(id string) bool {
	for _, b := range builtinProviders {
		if b.ID == id {
			return true
		}
	}
	return false
}

// ModelConfig 是这个服务商下一个模型的接入配置。
func (d ProviderDef) ModelConfig(model string) core.ModelConfig {
	mc := core.ModelConfig{API: d.API, BaseURL: d.BaseURL, Model: model, APIKeyEnv: d.KeyEnv, JSONMode: d.JSONMode}
	if len(d.Extra) > 0 || len(modelExtra[model]) > 0 {
		mc.Extra = map[string]any{}
		for k, v := range d.Extra {
			mc.Extra[k] = v
		}
		if d.API == "anthropic" {
			for k, v := range modelExtra[model] {
				mc.Extra[k] = v
			}
		}
	}
	if pr, ok := d.Prices[model]; ok {
		mc.Price = pr
	} else {
		mc.Price = KnownPrices[model]
	}
	return mc
}

// KeyState 是服务商密钥的状态：env | keychain | file | ""（缺）| none（不需要），以及末 4 位。
func (d ProviderDef) KeyState() (string, string) {
	if d.NoKey || d.KeyEnv == "" {
		return "none", ""
	}
	v, src := secrets.Lookup(d.KeyEnv)
	if v == "" {
		return "", ""
	}
	return string(src), secrets.Hint(v)
}

// RemoteModel 是服务商模型列表里的一个模型。
type RemoteModel struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// FetchModels 向服务商要模型列表。Anthropic 格式先试 GET {base}/v1/models（x-api-key），
// OpenAI 格式试 GET {base}/models（Bearer）；都不行时再试另一种。服务商不提供列表时返回错误，页面上改成手填。
func FetchModels(ctx context.Context, d ProviderDef) ([]RemoteModel, error) {
	key := ""
	if !d.NoKey && d.KeyEnv != "" {
		key, _ = secrets.Lookup(d.KeyEnv)
		if key == "" {
			return nil, core.Errorf("%s 还没有密钥：先填 %s", d.Name, d.KeyEnv)
		}
	}
	base := strings.TrimRight(d.BaseURL, "/")
	type try struct{ url, style string }
	var tries []try
	if d.ModelsURL != "" && d.BaseURL == d.DefaultBaseURL {
		tries = append(tries, try{d.ModelsURL, "openai"})
	}
	anth := base + "/v1/models"
	if strings.HasSuffix(base, "/v1") {
		anth = base + "/models"
	}
	if d.API == "anthropic" {
		tries = append(tries, try{anth, "anthropic"})
		if u, err := url.Parse(base); err == nil {
			tries = append(tries, try{u.Scheme + "://" + u.Host + "/v1/models", "openai"})
		}
	} else {
		tries = append(tries, try{base + "/models", "openai"}, try{anth, "anthropic"})
	}
	hc := &http.Client{Timeout: 20 * time.Second}
	var firstErr error
	seen := map[string]bool{}
	for _, t := range tries {
		if seen[t.url+t.style] {
			continue
		}
		seen[t.url+t.style] = true
		ms, err := listModels(ctx, hc, t.url, t.style, key)
		if err == nil && len(ms) > 0 {
			sort.Slice(ms, func(i, j int) bool { return ms[i].ID < ms[j].ID })
			return ms, nil
		}
		if err == nil {
			err = fmt.Errorf("%s 返回了空列表", t.url)
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, firstErr
}

func listModels(ctx context.Context, hc *http.Client, u, style, key string) ([]RemoteModel, error) {
	var out []RemoteModel
	after := ""
	for page := 0; page < 10; page++ {
		full := u
		if style == "anthropic" {
			full += "?limit=1000"
			if after != "" {
				full += "&after_id=" + url.QueryEscape(after)
			}
		}
		req, err := http.NewRequestWithContext(ctx, "GET", full, nil)
		if err != nil {
			return nil, err
		}
		if key != "" {
			if style == "anthropic" {
				req.Header.Set("x-api-key", key)
				req.Header.Set("anthropic-version", "2023-06-01")
			} else {
				req.Header.Set("authorization", "Bearer "+key)
			}
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("%s 返回 %d：%s", u, resp.StatusCode, core.Head(strings.TrimSpace(string(data)), 200))
		}
		var res struct {
			Data []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := json.Unmarshal(data, &res); err != nil {
			return nil, fmt.Errorf("%s 返回的不是模型列表", u)
		}
		for _, m := range res.Data {
			if ValidModelID(m.ID) != nil {
				continue
			}
			n := m.DisplayName
			if n == "" {
				n = m.Name
			}
			if n == m.ID {
				n = ""
			}
			out = append(out, RemoteModel{ID: m.ID, Name: n})
		}
		if !res.HasMore || res.LastID == "" || res.LastID == after {
			break
		}
		after = res.LastID
	}
	return out, nil
}

// CheckProvider 确认地址和密钥对：先拉模型列表（不花 token）；服务商不给列表时，用第一个启用的模型发个很小的请求。
func CheckProvider(ctx context.Context, d ProviderDef) (string, error) {
	ms, err := FetchModels(ctx, d)
	if err == nil {
		return fmt.Sprintf("%s 连通，密钥可用：有 %d 个模型", d.Name, len(ms)), nil
	}
	if len(d.Models) == 0 {
		return "", core.Errorf("%s 连不上或不提供模型列表：%s。手动加一个模型后再检查", d.Name, core.Head(err.Error(), 240))
	}
	cl, cerr := FromConfig(d.ID+"/"+d.Models[0], d.ModelConfig(d.Models[0]), "")
	if cerr != nil {
		return "", cerr
	}
	r, aerr := cl.Ask(ctx, Request{System: "这是连通测试。", Prompt: "只回复 OK 两个字母。", MaxTokens: 1024})
	if aerr != nil {
		return "", core.Errorf("%s 连不上：%s", d.Name, core.Head(aerr.Error(), 300))
	}
	return fmt.Sprintf("%s 连通，密钥可用（不提供模型列表；用 %s 试了一次，%.1f 秒）", d.Name, d.Models[0], r.Latency.Seconds()), nil
}
