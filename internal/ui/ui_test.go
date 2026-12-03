package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// kb 把 examples/kb 复制到临时目录，用户配置指向空目录，不碰真实环境。
func kb(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_ROOT", "")
	dst := filepath.Join(t.TempDir(), "kb")
	src, _ := filepath.Abs("../../examples/kb")
	err := filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if fi.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func get(t *testing.T, h http.Handler, path string, v any) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "http://127.0.0.1:7878"+path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if v != nil {
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return w
}

func TestAPIOnExampleKB(t *testing.T) {
	root := kb(t)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	// 用 distill 自己的写卡函数造一张候选卡，保证界面的解析跟写入格式一致。
	d := &distill.Distiller{WS: ws}
	if _, err := d.WriteCard(distill.Source{Kind: "memory", Key: "m.md", Label: "自动记忆 m.md"}, []distill.Item{
		{Claim: "打分改成按词数归一", Evidence: "match.go", Target: "tune-routing", Confidence: "中", Verdict: "conflict", Note: "和条目说法相反"},
		{Claim: "hook 超时 2 秒", Target: "hook-hot-path", Confidence: "高", Verdict: "new"},
		{Claim: "没有判定的也要能读", Target: "new", Confidence: "低"},
	}); err != nil {
		t.Fatal(err)
	}
	ledger.LogRoute(ws, "prompt", "s1", root, []string{"tune-routing"}, map[string]any{"scores": map[string]float64{"tune-routing": 3.5}})
	ledger.Append(ws, "distill-log.jsonl", map[string]any{"time": ledger.UTC(), "source": "x", "items": 3, "cost_usd": 0.012})

	h := (&Server{Current: root}).Handler()
	var es []entryView
	get(t, h, "/api/entries", &es)
	if len(es) != 5 || es[0].Body == "" {
		t.Fatalf("entries = %d", len(es))
	}
	for _, e := range es {
		if e.VerifiedBy == "None" || e.Scope == "None" {
			t.Fatalf("没写的字段应为空串：%+v", e)
		}
	}
	var ib struct{ Cards []cardView }
	get(t, h, "/api/inbox", &ib)
	if len(ib.Cards) != 1 || len(ib.Cards[0].Items) != 3 {
		t.Fatalf("inbox = %+v", ib)
	}
	it := ib.Cards[0].Items
	if !it[0].Conflict || it[0].Note != "和条目说法相反" || it[1].Confidence != "高" || it[2].Tag != "" || it[2].Evidence == "" {
		t.Fatalf("items = %+v", it)
	}
	var ov map[string]any
	get(t, h, "/api/overview", &ov)
	if ov["candidates"].(float64) != 3 || ov["conflicts"].(float64) != 1 {
		t.Fatalf("overview = %v", ov)
	}
	var obs struct {
		Route []map[string]any
		Runs  []distillRun
	}
	get(t, h, "/api/obs", &obs)
	if len(obs.Route) != 1 || len(obs.Runs) != 1 || obs.Runs[0].Items != 3 {
		t.Fatalf("obs = %+v", obs)
	}
	var lint []map[string]string
	get(t, h, "/api/lint", &lint)
	kinds := map[string]bool{}
	for _, l := range lint {
		kinds[l["kind"]] = true
	}
	if !kinds["conflict"] || !kinds["unused"] {
		t.Fatalf("lint = %v", lint)
	}
	if w := get(t, h, "/", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "app.js") {
		t.Fatalf("index: %d", w.Code)
	}
}

func TestLocalOnly(t *testing.T) {
	h := (&Server{Current: kb(t)}).Handler()
	for _, c := range []struct {
		method, host string
		code         int
	}{{"GET", "evil.example:7878", 403}, {"POST", "127.0.0.1:7878", 405}, {"GET", "localhost:7878", 200}, {"GET", "[::1]:7878", 200}} {
		r := httptest.NewRequest(c.method, "/api/workspaces", nil)
		r.Host = c.host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code {
			t.Errorf("%s %s = %d, want %d", c.method, c.host, w.Code, c.code)
		}
	}
}
