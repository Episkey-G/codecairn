package hooks_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestHostMessagesPreserveFirstRealQuestion(t *testing.T) {
	ws, _, cwd, _ := setup(t)
	send := func(id, text string) string {
		return hook(t, "prompt", map[string]any{"session_id": id, "cwd": cwd, "prompt": text}, ws.Root)
	}
	notice := "<system-reminder>签名校验 " + strings.Repeat("x", 4100) + "</system-reminder><side-sessions-event>done</side-sessions-event>"
	if out := send("a", notice); out != "" {
		t.Fatal("status consumed the first hint")
	}
	for i, q := range []string{"签名校验", "<system-reminder>signed</system-reminder>签名校验", notice + "签名校验"} {
		if !strings.Contains(send("session"+string(rune(i+65)), q), "references/sig.md") {
			t.Fatal("lost real question")
		}
	}
	if !strings.Contains(send("a", "签名校验"), "references/sig.md") {
		t.Fatal("real question skipped")
	}
}

func TestOnlyDisplayedItemsAreSeen(t *testing.T) {
	base := t.TempDir()
	root := tk.MakeKB(t, filepath.Join(base, "kb"), nil, map[tk.PackKey]string{
		{Pack: "demo", ID: "first"}: entry, {Pack: "demo", ID: "second"}: strings.Replace(entry, "internal/auth/**", "internal/**", 1)}, noSteer+"  hint_limit: 145\n")
	_, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"prompt", "tool"} {
		shown := map[string]bool{}
		for i := 0; i < 2; i++ {
			out := hook(t, kind, map[string]any{"session_id": kind, "prompt": "接口返回 170 签名错误怎么办", "tool_name": "Read", "tool_input": map[string]any{"file_path": "/test/gw/internal/auth/x.go"}}, root)
			if strings.Count(out, "references/") != 1 {
				t.Fatalf("%s round %d: %q", kind, i, out)
			}
			ids := lastRoute(t, root)["ids"].([]any)
			if len(ids) != 1 || shown[ids[0].(string)] || !strings.Contains(out, "references/"+ids[0].(string)+".md") {
				t.Fatal(ids, out)
			}
			shown[ids[0].(string)] = true
		}
	}
}

func TestSectionAfterLongBodyAndFencedHeading(t *testing.T) {
	root, gw := setup2(t, "  bm25_min: 0.5\n  bm25_min_terms: 2\n")
	body := exportEntry + strings.Repeat("a", 6400) + "\n## 归档作业\n~~~\n## 假小节\n~~~\noldrecords cleanupqueue 使用周末窗口。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), body)
	_, store := tk.Open(t, root)
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	_, hint := ctx(t, hook(t, "prompt", map[string]any{"session_id": "long", "cwd": gw, "prompt": "oldrecords cleanupqueue"}, root))
	if !strings.Contains(hint, "归档作业 L") || !strings.Contains(hint, "周末窗口") || strings.Contains(hint, "假小节") {
		t.Fatal(hint)
	}
}

func TestOptionalJevRouting(t *testing.T) {
	root, gw := setup2(t, "  jev: true\n")
	calls := 0
	response := `{"answers":{"q0":{"type":"noul","noul":0.99},"q1":{"type":"noul","noul":0.9},"q2":{"type":"noul","noul":0.02},"q3":{"type":"noul","noul":0.02}},"usage":{"input_tokens":140}}`
	tk.HTTP(t, func(r *http.Request) (int, string) {
		calls++
		if r.URL.String() != "https://api.typesafe.ai/v1/systemone" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unexpected request")
		}
		var payload struct {
			State     string
			Questions map[string]any
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload.Questions) != 4 || strings.Contains(payload.State, "password=") {
			t.Error("invalid shared request")
		}
		return 200, response
	})
	ask := func(q string) string { return hook(t, "prompt", map[string]any{"cwd": gw, "prompt": q}, root) }
	q := "签名校验与导出任务重跑的关系"
	t.Setenv("CODECAIRN_JEV_API_KEY", "")
	if strings.Count(ask(q), "references/") != 2 || calls != 0 {
		t.Fatal("missing key must keep local hints")
	}
	t.Setenv("CODECAIRN_JEV_API_KEY", "fixture")
	if strings.Count(ask(q), "references/") != 1 || strings.Count(ask(q), "references/") != 1 || calls != 1 {
		t.Fatal("selection or cache", calls)
	}
	if strings.Count(ask(q+" password=secret"), "references/") != 2 || calls != 1 {
		t.Fatal("sensitive input was sent")
	}
	response = `{"answers":{"q0":{"type":"noul","noul":2}}}`
	if strings.Count(ask(q+" 再查"), "references/") != 2 || calls != 2 {
		t.Fatal("invalid response should preserve local candidates")
	}
	response = `{"answers":{"q0":{"type":"noul","noul":0},"q1":{"type":"noul","noul":0},"q2":{"type":"noul","noul":0},"q3":{"type":"noul","noul":0}}}`
	if ask(q+" 无关") != "" || calls != 3 {
		t.Fatal("rejected hints must not reappear in catalog")
	}
	if ask("签名校验") == "" || calls != 3 {
		t.Fatal("unambiguous hit called Jev")
	}
}

func TestRepeatIrrelevantDemotesAmbiguousEntry(t *testing.T) {
	root, gw := setup2(t, "")
	ws, _ := tk.Open(t, root)
	text := "签名校验与导出任务重跑的关系"
	top := func() string {
		hook(t, "prompt", map[string]any{"cwd": gw, "prompt": text}, root)
		return lastRoute(t, root)["ids"].([]any)[0].(string)
	}
	first := top()
	add := func(sid, verdict string) {
		ledger.Append(ws, feedback.Log, feedback.Record{Key: "review-" + sid, SessionID: sid, Type: verdict, Entry: first, Q: text, Time: ledger.UTC()})
		feedback.Sync(ws)
	}
	add("a", "irrelevant")
	if top() != first {
		t.Fatal("one opinion changed ordering")
	}
	add("b", "irrelevant")
	if top() == first {
		t.Fatal("repeat mismatch had no effect")
	}
	add("b", "ok")
	if top() != first {
		t.Fatal("superseded feedback still counted")
	}
}

func TestFollowupCanUseAnotherSection(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	write := func(s string) {
		tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), exportEntry+"\n## jobstart queueopen\njobstart queueopen starts here.\n## jobstop queueclose\njobstop queueclose "+s+"\n")
		if _, err := index.WriteRoute(store); err != nil {
			t.Fatal(err)
		}
	}
	write("stops here.")
	ask := func(q string) string {
		return hook(t, "prompt", map[string]any{"session_id": "sections", "prompt": "导出任务重跑 " + q, "cwd": gw}, ws.Root)
	}
	if !strings.Contains(ask("jobstart queueopen"), "starts here.") {
		t.Fatal("missing first section")
	}
	if !strings.Contains(ask("jobstop queueclose"), "stops here.") {
		t.Fatal("second section suppressed")
	}
	if ask("jobstop queueclose") != "" {
		t.Fatal("same section delivered twice")
	}
	write("updated.")
	if !strings.Contains(ask("jobstop queueclose"), "updated.") {
		t.Fatal("stale section")
	}
}

func TestFTSLocalEvidenceAndScoping(t *testing.T) {
	root, gw := setup2(t, "  catalog_on_miss: off\n")
	ws, store := tk.Open(t, root)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), exportEntry+"\n## Receipt\n- 归档冷启动延迟是两分钟，查询 export.go。\n- 不相关内容。\n")
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	ask := func(cwd string) string {
		return hook(t, "prompt", map[string]any{"cwd": cwd, "prompt": "归档冷启动延迟", "session_id": "local"}, root)
	}
	if out := ask(t.TempDir()); out != "" {
		t.Fatal("cross scope", out)
	}
	if out := ask(gw); !strings.Contains(out, "两分钟") || strings.Contains(out, "不相关内容") {
		t.Fatal(out)
	}
	if out := ask(gw); out != "" {
		t.Fatal("repeated", out)
	}
	if _, err := os.Stat(ws.State("index.sqlite")); err != nil {
		t.Fatal(err)
	}
}

func TestAnchoredFactHasSourceAndShortCatalog(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	body := strings.Replace(exportEntry, "title:", "name: 订单导出\ntitle:", 1)
	body = strings.Replace(body, "    verified: abc", "    verified: abc\n    claims:\n      - text: 导出任务重跑前先检查批次号\n        file: internal/export/retry.go\n        fingerprint: checkBatchID(order)", 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), body)
	if _, err := index.WriteIndexes(store); err != nil {
		t.Fatal(err)
	}
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	s := tk.ReadFile(t, filepath.Join(root, "packs/demo/SKILL.md"))
	if !strings.Contains(s, "[订单导出]") || strings.Contains(s, "2026-01-01") {
		t.Fatal(s)
	}
	ask := func() string { return hooks.Preview(ws, "导出任务重跑怎么检查批次号", gw) }
	if s := ask(); !strings.Contains(s, "internal/export/retry.go") || !strings.Contains(s, "检查批次号") {
		t.Fatal(s)
	}
	tk.WriteFile(t, ws.State("freshness.json"), `{"entries":{"export":{"status":"CHANGED"}}}`)
	if strings.Contains(ask(), "internal/export/retry.go") {
		t.Fatal("stale claim presented as evidence")
	}
}

func TestDisputedAndOutdatedEvidenceIsNotPresentedAsSettled(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	original := exportEntry + "\n> **速览**：一律周末执行。\n"
	write := func(body string) {
		tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), body)
		if _, err := index.WriteRoute(store); err != nil {
			t.Fatal(err)
		}
	}
	write(original + "\n## 有出入（待复核）\n有人反馈应改在工作日执行。\n")
	out := hooks.Preview(ws, "导出任务重跑", gw)
	if strings.Contains(out, "一律周末") || !strings.Contains(out, "待复核") {
		t.Fatal(out)
	}
	write(original)
	tk.WriteFile(t, ws.State("freshness.json"), `{"entries":{"export":{"status":"CHANGED"}}}`)
	if out = hooks.Preview(ws, "导出任务重跑", gw); strings.Contains(out, "一律周末") || !strings.Contains(out, "CHANGED") {
		t.Fatal(out)
	}
	write(strings.Replace(original, "status: verified", "status: retired", 1))
	if out = hooks.Preview(ws, "导出任务重跑", gw); strings.Contains(out, "references/export.md") {
		t.Fatal(out)
	}
}

func TestOptionalLocalReranker(t *testing.T) {
	root, gw := setup2(t, "  rerank_model: local-ranker\n")
	ws, _ := tk.Open(t, root)
	q := "签名校验与导出任务重跑的关系"
	calls := 0
	result := `{"message":{"content":"{\"choice\":2,\"sufficient\":true}"},"prompt_eval_count":40,"eval_count":7}`
	tk.HTTP(t, func(r *http.Request) (int, string) {
		calls++
		if r.URL.String() != "http://127.0.0.1:11434/api/chat" {
			t.Error(r.URL)
		}
		return 200, result
	})
	base := hooks.Preview(ws, q, gw)
	if calls != 0 || strings.Count(base, "references/") != 2 {
		t.Fatal(base)
	}
	out, _ := hooks.Prepare(ws, q, gw)
	if calls != 1 || strings.Count(out, "references/") != 1 || !strings.Contains(out, strings.Split(strings.Split(base, "references/")[2], ".md")[0]+".md") {
		t.Fatal(calls, out)
	}
	result = `{"message":{"content":"{\"choice\":-1,\"sufficient\":true}"}}`
	if out, _ = hooks.Prepare(ws, q, gw); out != base {
		t.Fatal("invalid choice changed ranking", out)
	}
}

func TestSourceLocatorWhenQuestionUsesSynonym(t *testing.T) {
	root, gw := setup2(t, "")
	_, store := tk.Open(t, root)
	body := strings.Replace(exportEntry, "    verified: abc", "    verified: abc\n    claims:\n      - text: 作业检查游标\n        file: internal/export/retry.go\n        fingerprint: checkBatchID(order)", 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), body)
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	out := hook(t, "prompt", map[string]any{"cwd": gw, "prompt": "导出任务重跑"}, root)
	if !strings.Contains(out, "internal/export/retry.go") || strings.Contains(out, "checkBatchID(") {
		t.Fatal(out)
	}
}
