package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
)

func TestExtractJSON(t *testing.T) {
	for _, in := range []string{
		`{"a":1}`,
		"```json\n{\"a\":1}\n```",
		"<think>想一想 {\"a\":2}</think>好的：{\"a\":1} 完",
		`前面 {"b": "}"} 不是 {"a":1}`,
	} {
		m := ExtractJSON(in)
		if m == nil || (m["a"] != float64(1) && m["b"] != "}") {
			t.Errorf("%q → %v", in, m)
		}
	}
	if ExtractJSON("没有 JSON") != nil {
		t.Error("应返回 nil")
	}
}

func TestResolve(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_SECRETS", "file")
	ws := &core.Workspace{Settings: core.DefaultSettings()}
	if mc, err := Resolve(ws, "haiku"); err != nil || mc.API != "claude-cli" {
		t.Fatal(mc, err)
	}
	if mc, err := Resolve(ws, "deepseek"); err != nil || mc.API != "anthropic" || mc.APIKeyEnv != "DEEPSEEK_API_KEY" {
		t.Fatal(mc, err)
	}
	// 只改了 model 的同名覆盖：其余字段沿用预设
	ws.Settings.Models = map[string]core.ModelConfig{"deepseek": {Model: "deepseek-v4-pro"}, "bad": {API: "openai", BaseURL: "x", APIKey: "sk-1"}}
	if mc, _ := Resolve(ws, "deepseek"); mc.Model != "deepseek-v4-pro" || mc.BaseURL == "" || mc.Price.Input == 0 {
		t.Fatal(mc)
	}
	if _, err := Resolve(ws, "bad"); err == nil || !strings.Contains(err.Error(), "api_key_env") {
		t.Fatal("配置里写密钥应报错", err)
	}
	if _, err := Resolve(ws, "nope"); err == nil {
		t.Fatal("不认识的名字应报错")
	}
	t.Setenv("NOKEY_ENV", "")
	if _, err := FromConfig("x", core.ModelConfig{API: "openai", BaseURL: "http://x", APIKeyEnv: "NOKEY_ENV"}, ""); err == nil {
		t.Fatal("缺密钥应报错")
	}
}

func TestAnthropicCompatible(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anthropic/v1/messages" || r.Header.Get("x-api-key") != "k" {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"content":[{"type":"thinking","thinking":"嗯"},{"type":"text","text":"结果：{\"items\":[]}"}],
			"usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":1000}}`))
	}))
	defer srv.Close()
	t.Setenv("K_ENV", "k")
	cl, err := FromConfig("t", core.ModelConfig{API: "anthropic", BaseURL: srv.URL + "/anthropic", Model: "m", APIKeyEnv: "K_ENV",
		Extra: map[string]any{"thinking": map[string]any{"type": "disabled"}}, Price: core.ModelPrice{Input: 1, Output: 10, CacheRead: 0.1}}, "")
	if err != nil {
		t.Fatal(err)
	}
	r, err := cl.Ask(context.Background(), Request{System: "sys", Prompt: "p", Schema: map[string]any{"type": "object"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.JSON == nil || r.Usage.InputTokens != 100 || r.Usage.CacheRead != 1000 {
		t.Fatalf("%+v", r)
	}
	if want := (100*1 + 20*10 + 1000*0.1) / 1e6; r.Usage.CostUSD < want-1e-12 || r.Usage.CostUSD > want+1e-12 {
		t.Fatalf("cost %v want %v", r.Usage.CostUSD, want)
	}
	sys, _ := got["system"].([]any)
	first, _ := sys[0].(map[string]any)
	if got["model"] != "m" || got["thinking"] == nil || first["cache_control"] == nil || !strings.Contains(first["text"].(string), "JSON Schema") {
		t.Fatalf("请求体：%v", got)
	}
}

func TestOpenAICompatible(t *testing.T) {
	calls := 0
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 { // 第一次限流，应重试
			w.WriteHeader(429)
			return
		}
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"<think>x</think>答案"}}],
			"usage":{"prompt_tokens":500,"completion_tokens":7,"prompt_cache_hit_tokens":300}}`))
	}))
	defer srv.Close()
	t.Setenv("K_ENV", "k")
	cl, _ := FromConfig("t", core.ModelConfig{API: "openai", BaseURL: srv.URL + "/v1", Model: "m", APIKeyEnv: "K_ENV", JSONMode: true}, "")
	r, err := cl.Ask(context.Background(), Request{System: "s", Prompt: "p", Schema: map[string]any{"type": "object"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Text != "答案" || r.Usage.InputTokens != 200 || r.Usage.CacheRead != 300 || r.Usage.OutputTokens != 7 || calls != 2 {
		t.Fatalf("%+v calls=%d", r, calls)
	}
	if got["response_format"] == nil {
		t.Fatalf("json_mode 应发 response_format：%v", got)
	}
}

func TestHTTPErrorIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":"bad model"}`))
	}))
	defer srv.Close()
	cl, _ := FromConfig("t", core.ModelConfig{API: "openai", BaseURL: srv.URL, Model: "m"}, "")
	if _, err := cl.Ask(context.Background(), Request{Prompt: "p"}); err == nil || !strings.Contains(err.Error(), "bad model") {
		t.Fatal(err)
	}
}
