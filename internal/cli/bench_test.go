package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bench 走 OpenAI 兼容接口：一个假的服务端照题目回答，检查汇总表、报告和配置里只写环境变量名。
func TestBenchWithCompatibleModel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_SECRETS", "file")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"不会挡住，hook-errors.jsonl 记错误，退出码 0。"}}],"usage":{"prompt_tokens":800,"completion_tokens":30}}`))
	}))
	defer srv.Close()
	root := filepath.Join(t.TempDir(), "kb")
	if out, err := exec.Command("cp", "-r", "../../examples/kb", root).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	cfg := filepath.Join(root, "codecairn.yml")
	data, _ := os.ReadFile(cfg)
	data = append(data, []byte("models:\n  fake:\n    api: openai\n    base_url: "+srv.URL+"\n    model: m\n    api_key_env: FAKE_KEY\n    price: {input: 1, output: 2}\n")...)
	_ = os.WriteFile(cfg, data, 0o644)

	if r := run(root, false, "--root", root, "bench", "--models", "fake"); r.code != 2 || !strings.Contains(r.errOut, "FAKE_KEY") {
		t.Fatalf("缺密钥应报错：%+v", r)
	}
	t.Setenv("FAKE_KEY", "k")
	report := filepath.Join(t.TempDir(), "r.md")
	r := run(root, false, "--root", root, "bench", "--models", "fake", "--baseline", "--out", report)
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(r.out, "| fake | 知识库 |") || !strings.Contains(r.out, "| fake | 不给 |") || !strings.Contains(r.out, "路由召回 15/15") {
		t.Fatal(r.out)
	}
	rep, _ := os.ReadFile(report)
	if !strings.Contains(string(rep), "hook-errors.jsonl") || !strings.Contains(string(rep), "### codecairn #1") {
		t.Fatal(string(rep))
	}
	if r := run(root, false, "--root", root, "models"); !strings.Contains(r.out, "fake") || !strings.Contains(r.out, "知识库配置 · 可用") {
		t.Fatal(r.out)
	}
}
