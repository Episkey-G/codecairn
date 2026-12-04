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

func TestModelSettings(t *testing.T) {
	root := kb(t)
	t.Setenv("DEEPSEEK_API_KEY", "")
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("authorization") != "Bearer sk-test-12345678" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"bad key"}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":12,"completion_tokens":1}}`))
	}))
	defer fake.Close()
	h := (&Server{Current: root, Token: "k"}).Handler()
	do := func(name, body string) *httptest.ResponseRecorder { return post(h, "/api/act/"+name, "k", "", body) }

	// 只读页面（没有令牌）不能写
	if w := post((&Server{Current: root}).Handler(), "/api/act/model-key", "", "", `{"name":"DEEPSEEK_API_KEY","key":"sk-aaaaaaaaaaaa"}`); w.Code == 200 {
		t.Fatal("只读页面不该能存密钥")
	}
	// 存密钥：落在知识库之外、0600；接口只回末 4 位
	if w := do("model-key", `{"name":"DEEPSEEK_API_KEY","key":"sk-secret-abcd9876"}`); w.Code != 200 { // gitleaks:allow 测试用的假密钥
		t.Fatal(w.Body)
	}
	fi, err := os.Stat(secrets.FilePath())
	if err != nil || fi.Mode().Perm() != 0o600 || strings.HasPrefix(secrets.FilePath(), root) {
		t.Fatalf("密钥文件 %v %v", fi, err)
	}
	var m struct {
		Models []struct {
			Name, From, KeySource, KeyHint string
		}
		Distill map[string]string
		Bench   []string
	}
	w := get(t, h, "/api/models", &m)
	if strings.Contains(w.Body.String(), "abcd9876") && !strings.Contains(w.Body.String(), "••••9876") || strings.Contains(w.Body.String(), "sk-secret") {
		t.Fatalf("不该回传完整密钥：%s", w.Body)
	}
	if !strings.Contains(w.Body.String(), `"name":"deepseek"`) || !strings.Contains(w.Body.String(), `"key_source":"file"`) {
		t.Fatal(w.Body)
	}
	// 格式不对的密钥、名字被拒
	if w := do("model-key", `{"name":"deepseek","key":"sk-aaaaaaaaaaaa"}`); w.Code == 200 {
		t.Fatal("小写名字应被拒")
	}
	if w := do("model-key", `{"name":"X_KEY","key":"a b\nc"}`); w.Code == 200 {
		t.Fatal("带换行的密钥应被拒")
	}

	// 加端点、填密钥、测连通
	if w := do("model-save", `{"name":"fake","model":{"api":"openai","base_url":"`+strings.Replace(fake.URL, "127.0.0.1", "localhost", 1)+`","model":"m","key_env":"FAKE_API_KEY","price_in":1,"price_out":2}}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("model-test", `{"name":"fake"}`); w.Code == 200 || !strings.Contains(w.Body.String(), "FAKE_API_KEY") {
		t.Fatalf("缺密钥时测试应失败并说缺哪个：%s", w.Body)
	}
	if w := do("model-key", `{"name":"FAKE_API_KEY","key":"sk-test-12345678"}`); w.Code != 200 { // gitleaks:allow 测试用的假密钥
		t.Fatal(w.Body)
	}
	if w := do("model-test", `{"name":"fake"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "可用") {
		t.Fatal(w.Body)
	}
	if w := do("model-save", `{"name":"bad","model":{"api":"openai","base_url":"http://evil.example","model":"m"}}`); w.Code == 200 {
		t.Fatal("非 https 的远程地址应被拒")
	}

	// 选模型：写个人设置，覆盖知识库配置；不改知识库文件
	before, _ := os.ReadFile(filepath.Join(root, "codecairn.yml"))
	if w := do("model-choose", `{"distill":"fake","judge":"sonnet","bench":["fake","haiku","fake"]}`); w.Code != 200 {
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
	if ws.Settings.Distill.Model != "fake" || ws.Settings.Distill.JudgeModel != "sonnet" || ws.KBDistill.Model != "haiku" {
		t.Fatalf("%+v %+v", ws.Settings.Distill, ws.KBDistill)
	}
	get(t, h, "/api/models", &m)
	if len(m.Bench) != 2 || m.Distill["personal_model"] != "fake" {
		t.Fatalf("%+v", m)
	}
	// 删端点、删密钥
	if w := do("model-remove", `{"name":"fake"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := do("model-key", `{"name":"FAKE_API_KEY","delete":true}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if v, _ := secrets.Lookup("FAKE_API_KEY"); v != "" {
		t.Fatal("密钥应已删除")
	}
}
