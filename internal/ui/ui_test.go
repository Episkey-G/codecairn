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
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// kb 把 examples/kb 复制到临时目录，用户配置指向空目录，不碰真实环境。
func kb(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_ROOT", "")
	t.Setenv("CODECAIRN_SECRETS", "file") // 测试不碰真的钥匙串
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
		{Claim: "打分改成按词数归一", Evidence: "match.go", Target: "cc-route-tuning", Confidence: "中", Verdict: "conflict", Note: "和条目说法相反"},
		{Claim: "hook 超时 2 秒", Target: "cc-hook-hot-path", Confidence: "高", Verdict: "new"},
		{Claim: "没有判定的也要能读", Target: "new", Confidence: "低"},
	}); err != nil {
		t.Fatal(err)
	}
	ledger.LogRoute(ws, "prompt", "s1", root, []string{"cc-route-tuning"}, map[string]any{"scores": map[string]float64{"cc-route-tuning": 3.5}})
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
	var ib struct {
		Cards  []cardView
		Queued int
	}
	// 开着自动分诊：还没分诊过的不算人的待办
	get(t, h, "/api/inbox", &ib)
	if len(ib.Cards) != 0 || ib.Queued == 0 {
		t.Fatalf("untriaged claims should wait for triage: %+v", ib)
	}
	cardName := ""
	if names, _ := filepath.Glob(filepath.Join(inbox.CardsDir(ws), "*.md")); len(names) == 1 {
		cardName = filepath.Base(names[0])
	}
	for _, c := range []string{"打分改成按词数归一", "hook 超时 2 秒", "没有判定的也要能读"} {
		ledger.Append(ws, inbox.TriageLog, map[string]any{"time": ledger.UTC(), "id": inbox.ClaimID(cardName, c), "action": "human", "reason": "代码判断不了"})
	}
	get(t, h, "/api/inbox", &ib)
	if len(ib.Cards) != 1 || len(ib.Cards[0].Items) != 3 || ib.Queued != 0 {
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
	var lint []map[string]any
	get(t, h, "/api/lint", &lint)
	kinds := map[string]bool{}
	for _, l := range lint {
		kinds[l["kind"].(string)] = true
		// 冲突要人看（没有 state），从没用过只是建议
		if st, _ := l["state"].(string); (l["kind"] == "conflict" && st != "") || (l["kind"] == "unused" && st != "tip") {
			t.Fatalf("lint state %v", l)
		}
	}
	if !kinds["conflict"] || !kinds["unused"] {
		t.Fatalf("lint = %v", lint)
	}
	if w := get(t, h, "/", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "app.js") {
		t.Fatalf("index: %d", w.Code)
	}
	for _, f := range []string{"app.css", "md.js", "graph.js", "app.js"} {
		if w := get(t, h, "/", nil); !strings.Contains(w.Body.String(), `"`+f+`"`) {
			t.Fatalf("首页没有引用 %s", f)
		}
		if w := get(t, h, "/"+f, nil); w.Code != 200 {
			t.Fatalf("%s: %d", f, w.Code)
		}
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

func post(h http.Handler, path, token, origin, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://127.0.0.1:7878"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("X-Codecairn-Token", token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestActionsNeedToken(t *testing.T) {
	root := kb(t)
	ro := (&Server{Current: root}).Handler()
	if w := post(ro, "/api/act/check", "x", "", `{"id":"cc-route-tuning"}`); w.Code != 405 {
		t.Fatalf("只读服务接受了写：%d", w.Code)
	}
	h := (&Server{Current: root, Token: "secret"}).Handler()
	for _, c := range []struct{ token, origin string }{{"", ""}, {"wrong", ""}, {"secret", "http://evil.example"}} {
		if w := post(h, "/api/act/check", c.token, c.origin, `{"id":"cc-route-tuning"}`); w.Code != 405 {
			t.Errorf("token=%q origin=%q 被放行：%d", c.token, c.origin, w.Code)
		}
	}
	if w := post(h, "/api/act/check", "secret", "http://127.0.0.1:7878", `{"id":"cc-route-tuning"}`); w.Code != 200 {
		t.Fatalf("合法请求被拒：%d %s", w.Code, w.Body)
	}
	var ses map[string]bool
	get(t, h, "/api/session", &ses)
	if !ses["writable"] {
		t.Fatal("session 没报告可写")
	}
}

func TestActions(t *testing.T) {
	root := kb(t)
	ws, _ := core.OpenWorkspace(root, "")
	d := &distill.Distiller{WS: ws}
	card, err := d.WriteCard(distill.Source{Kind: "memory", Key: "m.md", Label: "m"}, []distill.Item{{Claim: "x", Target: "new", Confidence: "低", Verdict: "new"}})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Current: root, Token: "k"}).Handler()
	do := func(name, body string) *httptest.ResponseRecorder { return post(h, "/api/act/"+name, "k", "", body) }

	// 路径穿越、不存在的卡都拒绝
	for _, f := range []string{"../codecairn.yml", "/etc/passwd", "nope.md"} {
		if w := do("archive", `{"file":"`+f+`"}`); w.Code != 500 {
			t.Errorf("archive %s = %d", f, w.Code)
		}
	}
	if w := do("archive", `{"file":"`+filepath.Base(card)+`"}`); w.Code != 200 {
		t.Fatalf("archive: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(card), "done", filepath.Base(card))); err != nil {
		t.Fatal("卡没进 done/")
	}

	// 驳回提议：删提议文件、记日志；没有提议时报错
	_ = os.MkdirAll(ws.State("proposals"), 0o755)
	_ = os.WriteFile(ws.State("proposals/cc-route-tuning.json"), []byte(`{"id":"cc-route-tuning","pack":"codecairn"}`), 0o644)
	if w := do("drop", `{"id":"cc-route-tuning"}`); w.Code != 200 {
		t.Fatalf("drop: %d %s", w.Code, w.Body)
	}
	if w := do("drop", `{"id":"cc-route-tuning"}`); w.Code != 500 {
		t.Fatalf("重复 drop = %d", w.Code)
	}
	if w := do("confirm", `{"id":"cc-route-tuning"}`); w.Code != 500 {
		t.Fatalf("没有提议时 confirm = %d", w.Code)
	}

	var opened string
	orig := OpenFile
	OpenFile = func(p string) error { opened = p; return nil }
	defer func() { OpenFile = orig }()
	if w := do("open", `{"id":"cc-route-tuning"}`); w.Code != 200 || !strings.HasSuffix(opened, "cc-route-tuning.md") {
		t.Fatalf("open: %d %s %q", w.Code, w.Body, opened)
	}
}
