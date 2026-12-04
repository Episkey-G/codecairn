package ui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/secrets"
)

// 测试用的假密钥：低熵、一看就是假的
const (
	fakeKeyA = "test-aaaa-bbbb-1111" // gitleaks:allow
	fakeKeyB = "test-cccc-dddd-2222" // gitleaks:allow
)

func TestProviderSettings(t *testing.T) {
	root := kb(t)
	for _, k := range []string{"DEEPSEEK_API_KEY", "MINIMAX_API_KEY", "MINIMAX_CN_API_KEY", "MYPROXY_API_KEY"} {
		t.Setenv(k, "")
	}
	// 假的服务商：OpenAI 格式，GET /v1/models 列模型，POST /v1/chat/completions 答题
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") != "Bearer "+fakeKeyA {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"bad key"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"qwen-plus","object":"model"},{"id":"qwen-max","object":"model"}]}`))
		case "/v1/chat/completions":
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":12,"completion_tokens":1}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer fake.Close()
	base := strings.Replace(fake.URL, "127.0.0.1", "localhost", 1) + "/v1"
	h := (&Server{Current: root, Token: "k"}).Handler()
	do := func(name, body string) *httptest.ResponseRecorder { return post(h, "/api/act/"+name, "k", "", body) }

	// 只读页面（没有令牌）不能写、不能拉模型列表
	ro := (&Server{Current: root}).Handler()
	if w := post(ro, "/api/act/model-key", "", "", `{"name":"DEEPSEEK_API_KEY","key":"`+fakeKeyA+`"}`); w.Code == 200 {
		t.Fatal("只读页面不该能存密钥")
	}
	if w := post(ro, "/api/act/provider-models", "", "", `{"id":"deepseek"}`); w.Code == 200 {
		t.Fatal("只读页面不该能拉模型列表")
	}

	// 每个服务商一把密钥：MiniMax 国际站和国内站分开存，只填一个也能保存
	if w := do("model-key", `{"name":"MINIMAX_CN_API_KEY","key":"`+fakeKeyB+`"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	var m struct {
		Providers []struct {
			ID        string `json:"id"`
			KeyEnv    string `json:"key_env"`
			KeySource string `json:"key_source"`
		}
		Choices []struct {
			Name  string
			Ready bool
		}
		Distill map[string]string `json:"distill"`
		Bench   []string          `json:"bench"`
	}
	w := get(t, h, "/api/models", &m)
	if strings.Contains(w.Body.String(), fakeKeyB) {
		t.Fatalf("不该回传完整密钥：%s", w.Body)
	}
	state := map[string]string{}
	for _, p := range m.Providers {
		state[p.ID] = p.KeyEnv + ":" + p.KeySource
	}
	if state["minimax-cn"] != "MINIMAX_CN_API_KEY:file" || state["minimax"] != "MINIMAX_API_KEY:" {
		t.Fatalf("国际站和国内站的密钥应分开：%v", state)
	}
	fi, err := os.Stat(secrets.FilePath())
	if err != nil || fi.Mode().Perm() != 0o600 || strings.HasPrefix(secrets.FilePath(), root) {
		t.Fatalf("密钥文件 %v %v", fi, err)
	}

	// 加一个自己的服务商 → 填密钥 → 拉模型列表 → 启用 → 测试
	if w := do("provider-save", `{"new":true,"id":"myproxy","label":"我的中转","api":"openai","base_url":"http://evil.example"}`); w.Code == 200 {
		t.Fatal("非 https 的远程地址应被拒")
	}
	if w := do("provider-save", `{"new":true,"id":"deepseek","base_url":"https://x"}`); w.Code == 200 {
		t.Fatal("不能和内置服务商重名")
	}
	if w := do("provider-save", `{"new":true,"id":"myproxy","label":"我的中转","api":"openai","base_url":"`+base+`"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("provider-models", `{"id":"myproxy"}`); w.Code == 200 || !strings.Contains(w.Body.String(), "MYPROXY_API_KEY") {
		t.Fatalf("没密钥时应说缺哪个：%s", w.Body)
	}
	if w := do("model-key", `{"name":"MYPROXY_API_KEY","key":"`+fakeKeyA+`"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("provider-check", `{"id":"myproxy"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "2 个模型") {
		t.Fatal(w.Body)
	}
	w = do("provider-models", `{"id":"myproxy"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"qwen-max"`) {
		t.Fatal(w.Body)
	}
	if w := do("provider-model", `{"id":"myproxy","model_id":"qwen-plus"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("provider-model", `{"id":"myproxy","model_id":"bad id"}`); w.Code == 200 {
		t.Fatal("带空格的模型 ID 应被拒")
	}
	if w := do("model-test", `{"name":"myproxy/qwen-plus"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "可用") {
		t.Fatal(w.Body)
	}
	// 内置服务商只改地址；恢复默认后个人设置里不留地址
	if w := do("provider-save", `{"id":"deepseek","base_url":"https://proxy.example.com/anthropic"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("provider-save", `{"id":"deepseek","base_url":""}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if p, _ := core.LoadPersonal(); p.Providers["deepseek"].BaseURL != "" || len(p.Providers["myproxy"].Models) != 1 {
		t.Fatalf("%+v", p.Providers)
	}

	// 选模型：写个人设置，覆盖知识库配置；不改知识库文件
	before, _ := os.ReadFile(filepath.Join(root, "codecairn.yml"))
	if w := do("model-choose", `{"distill":"myproxy/qwen-plus","judge":"sonnet","bench":["myproxy/qwen-plus","haiku","myproxy/qwen-plus"]}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("model-choose", `{"distill":"nope"}`); w.Code == 200 {
		t.Fatal("不认识的模型应被拒")
	}
	after, _ := os.ReadFile(filepath.Join(root, "codecairn.yml"))
	if string(before) != string(after) {
		t.Fatal("不该改知识库的 codecairn.yml")
	}
	ws, _ := core.OpenWorkspace(root, "")
	if ws.Settings.Distill.Model != "myproxy/qwen-plus" || ws.Settings.Distill.JudgeModel != "sonnet" || ws.KBDistill.Model != "haiku" {
		t.Fatalf("%+v %+v", ws.Settings.Distill, ws.KBDistill)
	}
	get(t, h, "/api/models", &m)
	ready := false
	for _, c := range m.Choices {
		ready = ready || (c.Name == "myproxy/qwen-plus" && c.Ready)
	}
	if len(m.Bench) != 2 || m.Distill["personal_model"] != "myproxy/qwen-plus" || !ready {
		t.Fatalf("%+v", m)
	}

	// 停用模型、删服务商、删密钥
	if w := do("provider-model", `{"id":"myproxy","model_id":"qwen-plus","delete":true}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("provider-remove", `{"id":"deepseek"}`); w.Code == 200 {
		t.Fatal("内置服务商不能删")
	}
	if w := do("provider-remove", `{"id":"myproxy"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("model-key", `{"name":"MYPROXY_API_KEY","delete":true}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if v, _ := secrets.Lookup("MYPROXY_API_KEY"); v != "" {
		t.Fatal("密钥应已删除")
	}
	// 格式不对的密钥、名字被拒
	if w := do("model-key", `{"name":"deepseek","key":"`+fakeKeyA+`"}`); w.Code == 200 {
		t.Fatal("小写名字应被拒")
	}
	if w := do("model-key", `{"name":"X_KEY","key":"a b\nc"}`); w.Code == 200 {
		t.Fatal("带换行的密钥应被拒")
	}
}
