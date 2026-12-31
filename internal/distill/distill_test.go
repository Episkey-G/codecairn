package distill

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/llm"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestParseResultReadsUsage(t *testing.T) {
	r := llm.ParseCLIResult([]byte(`{"type":"result","total_cost_usd":0.0123,"structured_output":{"items":[]},
		"usage":{"input_tokens":1200,"output_tokens":340,"cache_read_input_tokens":5000,"cache_creation_input_tokens":800}}`))
	out, u := r.JSON, r.Usage
	if out == nil || u.CostUSD != 0.0123 || u.InputTokens != 1200 || u.OutputTokens != 340 || u.CacheRead != 5000 || u.CacheWrite != 800 {
		t.Fatalf("%v %+v", out, u)
	}
	if r := llm.ParseCLIResult([]byte("not json")); r.Usage != (Usage{}) {
		t.Fatal("坏输出应返回零用量")
	}
}

// kb 建一个只有配置的知识库，记忆目录里放 n 个来源。
func kb(t *testing.T, config string, n int) *core.Workspace {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_SECRETS", "file")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "codecairn.yml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(ws.InboxDir(), "memory", "proj")
	_ = os.MkdirAll(dir, 0o755)
	for i := 0; i < n; i++ {
		_ = os.WriteFile(filepath.Join(dir, string(rune('a'+i))+".md"), []byte("一条项目事实"), 0o644)
	}
	return ws
}

func fakeAsk(calls *int) Asker {
	return func(string, string, map[string]any) (map[string]any, Usage) {
		*calls++
		return map[string]any{"items": []any{}}, Usage{CostUSD: 0.5, InputTokens: 100, OutputTokens: 10, CacheRead: 1000}
	}
}

func TestRunLogsTokens(t *testing.T) {
	ws := kb(t, "repos: {}\n", 2)
	calls := 0
	var log []string
	if _, err := New(ws, &core.Store{WS: ws}, fakeAsk(&calls)).Run("", 0, false, false, func(s string) { log = append(log, s) }, "codecairn"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(ws.State("distill-log.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if calls != 2 || len(lines) != 2 || !strings.Contains(lines[0], `"input_tokens":100`) || !strings.Contains(lines[0], `"cache_read_input_tokens":1000`) || !strings.Contains(lines[0], `"model":"haiku"`) {
		t.Fatalf("calls=%d log=%s", calls, data)
	}
	if got := MonthSpent(ws, time.Now()); got != 1.0 {
		t.Fatalf("MonthSpent = %v", got)
	}
	// 复核的花费也算进每月额度
	rec := fmt.Sprintf(`{"time":%q,"cost_usd":0.25}`+"\n", time.Now().UTC().Format(time.RFC3339))
	if err := os.WriteFile(ws.State("reverify-log.jsonl"), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := MonthSpent(ws, time.Now()); got != 1.25 {
		t.Fatalf("MonthSpent 没算复核 = %v", got)
	}
}

func TestMonthlyBudgetPauses(t *testing.T) {
	ws := kb(t, "repos: {}\ndistill:\n  monthly_budget_usd: 1\n", 3)
	// 上个月的花费不算，这个月已经花了 0.6
	ledger.Append(ws, "distill-log.jsonl", map[string]any{"time": time.Now().AddDate(0, -1, -1).UTC().Format(time.RFC3339), "cost_usd": 9.0})
	ledger.Append(ws, "distill-log.jsonl", map[string]any{"time": ledger.UTC(), "cost_usd": 0.6})
	calls := 0
	var log []string
	if _, err := New(ws, &core.Store{WS: ws}, fakeAsk(&calls)).Run("", 0, false, false, func(s string) { log = append(log, s) }, "codecairn"); err != nil {
		t.Fatal(err)
	}
	// 0.6 < 1 跑一个来源到 1.1，之后暂停
	if calls != 1 || !strings.Contains(strings.Join(log, "\n"), "暂停") {
		t.Fatalf("calls=%d log=%v", calls, log)
	}

	ws2 := kb(t, "repos: {}\ndistill:\n  monthly_budget_usd: 1\n  on_budget_exceeded: warn\n", 3)
	ledger.Append(ws2, "distill-log.jsonl", map[string]any{"time": ledger.UTC(), "cost_usd": 2.0})
	calls, log = 0, nil
	_, _ = New(ws2, &core.Store{WS: ws2}, fakeAsk(&calls)).Run("", 0, false, false, func(s string) { log = append(log, s) }, "codecairn")
	if calls != 3 || strings.Count(strings.Join(log, "\n"), "上限") != 1 {
		t.Fatalf("warn: calls=%d log=%v", calls, log)
	}
}

// 会话接着聊之后，只送上次之后新增的部分（带一小段重叠）；新增太少先不送。
func TestSessionsSendOnlyNewPart(t *testing.T) {
	ws := kb(t, "repos: {}\n", 0)
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	appendTurns := func(from, n int) {
		f, _ := os.OpenFile(tr, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		defer f.Close()
		for k := from; k < from+n; k++ {
			b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": fmt.Sprintf("第%03d轮", k) + strings.Repeat("内容", 50)}})
			f.Write(append(b, '\n'))
		}
	}
	appendTurns(0, 20)
	_ = os.MkdirAll(ws.StateDir(), 0o755)
	c, _ := json.Marshal(map[string]any{"time": "2099-01-01T00:00:00Z", "session_id": "sid1", "cwd": "/x", "transcript_path": tr})
	_ = os.WriteFile(ws.State("capture.jsonl"), append(c, '\n'), 0o644)

	var prompts []string
	ask := func(_, p string, _ map[string]any) (map[string]any, Usage) {
		prompts = append(prompts, p)
		return map[string]any{"items": []any{}}, Usage{}
	}
	run := func() {
		if _, err := New(ws, &core.Store{WS: ws}, ask).Run("2000-01-01", 0, false, false, func(string) {}, "codecairn"); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "第000轮") {
		t.Fatalf("第一次应送整段：%d", len(prompts))
	}
	appendTurns(20, 1) // 新增约 100 字，不够 800，先不送
	run()
	if len(prompts) != 1 {
		t.Fatal("新增太少不该调模型")
	}
	appendTurns(21, 10)
	run()
	if len(prompts) != 2 || strings.Contains(prompts[1], "第005轮") || !strings.Contains(prompts[1], "第030轮") || !strings.Contains(prompts[1], "接上次之后") {
		t.Fatalf("第二次应只送新增部分：%s", core.Head(prompts[1], 200))
	}
}

// 对照按目标条目合并成一次调用；条目里已有几乎一样的句子时不调模型。
func TestJudgeBatchedPerTarget(t *testing.T) {
	ws := kb(t, "repos: {}\n", 1)
	pack := filepath.Join(ws.PacksDir(), "p")
	_ = os.MkdirAll(filepath.Join(pack, "references"), 0o755)
	_ = os.WriteFile(filepath.Join(pack, "SKILL.md"), []byte("---\nname: p\ndescription: d\n---\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pack, "references", "e1.md"), []byte("---\ntitle: 网关超时\ntriggers: [网关]\n---\n网关默认超时是三十秒，可以在配置里改。\n"), 0o644)
	store := &core.Store{WS: ws}
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	judgeCalls := 0
	ask := func(sys, p string, schema map[string]any) (map[string]any, Usage) {
		if strings.Contains(sys, "比对") {
			judgeCalls++
			if strings.Contains(p, "网关默认超时是三十秒") && strings.Contains(p, "[2]") && !strings.Contains(p, "[3]") {
				return map[string]any{"verdicts": []any{
					map[string]any{"i": float64(1), "verdict": "conflict", "note": "条目说三十秒"},
					map[string]any{"i": float64(2), "verdict": "covered", "note": ""}}}, Usage{}
			}
			return nil, Usage{}
		}
		return map[string]any{"items": []any{
			map[string]any{"claim": "网关默认超时是三十秒，可以在配置里改", "evidence": "", "target": "e1", "confidence": "high"},
			map[string]any{"claim": "网关超时实际是六十秒，文档过时了", "evidence": "x", "target": "e1", "confidence": "high"},
			map[string]any{"claim": "重试由客户端负责，网关只转发请求", "evidence": "", "target": "e1", "confidence": "medium"},
			map[string]any{"claim": "限流阈值放在独立的配置中心里维护", "evidence": "", "target": "new", "confidence": "low"},
		}}, Usage{}
	}
	d := New(ws, store, ask)
	items, _ := d.Process(Source{Kind: "memory", Key: "k", Label: "l", Text: "t"}, index.LoadRoute(ws), nil)
	if judgeCalls != 1 {
		t.Fatalf("同一条目的候选应合并成一次对照，实际 %d 次", judgeCalls)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Verdict+":"+core.Head(it.Claim, 6))
	}
	if len(items) != 2 || items[0].Verdict != "conflict" || items[1].Target != "new" {
		t.Fatalf("%v", got)
	}
}

func TestTranscriptTextCodex(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := []string{
		`{"timestamp":"2026-12-01T00:00:00Z","type":"session_meta","payload":{"cwd":"/tmp/x"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>x</environment_context>"}]}}`,
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"网关签名为什么失败"}]}}`,
		`{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"rg Sign internal\"]}"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"签名先于鉴权"}]}}`,
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := TranscriptText(p, 0)
	want := "【用户】网关签名为什么失败\n【工具 shell】bash -lc rg Sign internal\n【助手】签名先于鉴权"
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestDecisionFiltersOnlyCoveredClaims(t *testing.T) {
	ws := kb(t, "route:\n  jev: true\n", 1)
	pack := filepath.Join(ws.PacksDir(), "p")
	tk.WriteFile(t, filepath.Join(pack, "SKILL.md"), "---\nname: p\ndescription: p\n---\n")
	tk.WriteFile(t, filepath.Join(pack, "references", "timeout.md"), "---\ntitle: Timeouts\n---\n最长等待三十秒。")
	store := &core.Store{WS: ws}
	route, err := index.WriteRoute(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODECAIRN_JEV_API_KEY", "fixture")
	tk.HTTP(t, func(r *http.Request) (int, string) {
		return 200, `{"answers":{"q0":{"type":"noul","noul":0.999},"q1":{"type":"noul","noul":0.1}},"usage":{"input_tokens":20}}`
	})
	d := New(ws, store, func(sys, p string, schema map[string]any) (map[string]any, Usage) {
		return map[string]any{"items": []any{map[string]any{"claim": "默认超时等于 30s", "target": "timeout"}, map[string]any{"claim": "新接口可以单独配置上限", "target": "timeout"}}}, Usage{}
	})
	d.Judge = func(sys, p string, schema map[string]any) (map[string]any, Usage) {
		if strings.Contains(p, "30s") || !strings.Contains(p, "新接口") {
			t.Fatal(p)
		}
		return map[string]any{"verdicts": []any{map[string]any{"i": float64(1), "verdict": "conflict"}}}, Usage{}
	}
	items, usage := d.Process(Source{Text: "candidate"}, route, nil)
	if len(items) != 1 || items[0].Verdict != "conflict" || usage.InputTokens != 20 {
		t.Fatal(items, usage)
	}
}

func TestDailyCorrectionsSurviveNearDuplicates(t *testing.T) {
	ws := kb(t, "repos: {}\n", 1)
	pack := filepath.Join(ws.PacksDir(), "p")
	tk.WriteFile(t, filepath.Join(pack, "SKILL.md"), "---\nname: p\ndescription: p\n---\n")
	const old = "导出任务调用下游服务的默认超时为 30 秒"
	tk.WriteFile(t, filepath.Join(pack, "references", "jobs.md"), "---\ntitle: 导出任务\n---\n"+old+"。\n")
	store := &core.Store{WS: ws}
	route, err := index.WriteRoute(store)
	if err != nil {
		t.Fatal(err)
	}
	update := "导出任务调用下游服务的默认超时为 60 秒"
	exception := update + "，但试用租户除外"
	d := New(ws, store, func(_, _ string, _ map[string]any) (map[string]any, Usage) {
		var items []any
		for _, s := range []string{old + "。", update, update + "。", exception} {
			items = append(items, map[string]any{"claim": s, "target": "jobs", "evidence": "jobs.go"})
		}
		items = append(items, map[string]any{"claim": "仅本次操作已执行", "target": "new", "evidence": ""})
		return map[string]any{"items": items}, Usage{}
	})
	calls := 0
	d.Judge = func(_, prompt string, _ map[string]any) (map[string]any, Usage) {
		calls++
		if !strings.Contains(prompt, "[1] "+update) || !strings.Contains(prompt, "[2] "+exception) || strings.Contains(prompt, "[3]") {
			t.Fatal(prompt)
		}
		return map[string]any{"verdicts": []any{map[string]any{"i": float64(1), "verdict": "conflict"}, map[string]any{"i": float64(2), "verdict": "new"}}}, Usage{}
	}
	got, _ := d.Process(Source{Kind: "session", Text: update}, route, []string{old})
	if calls != 1 || len(got) != 2 || got[0].Verdict != "conflict" || got[1].Claim != exception {
		t.Fatal(calls, got)
	}
}

// 长记忆文件分段全送一遍（以前只送开头 9000 字）；之后改了文件只送改过、新加的段落。
func TestMemorySendsWholeFileThenOnlyChangedParagraphs(t *testing.T) {
	ws := kb(t, "repos: {}\n", 0)
	f := filepath.Join(ws.InboxDir(), "memory", "proj", "guide.md")
	var paras []string
	for i := 0; i < 40; i++ {
		paras = append(paras, fmt.Sprintf("## 第%02d节\n\n", i)+strings.Repeat("接入说明", 100))
	}
	paras = append(paras, "## 测试环境\n\n测试环境地址 https://pm-test.example.com/mcp")
	write := func(ps []string) { _ = os.WriteFile(f, []byte(strings.Join(ps, "\n\n")), 0o644) }
	write(paras)

	var prompts []string
	ask := func(_, p string, _ map[string]any) (map[string]any, Usage) {
		prompts = append(prompts, p)
		return map[string]any{"items": []any{}}, Usage{}
	}
	run := func() {
		if _, err := New(ws, &core.Store{WS: ws}, ask).Run("2000-01-01", 0, false, false, func(string) {}, "codecairn"); err != nil {
			t.Fatal(err)
		}
	}
	run()
	all := strings.Join(prompts, "\n")
	if len(prompts) < 2 || !strings.Contains(all, "pm-test.example.com") || !strings.Contains(all, "第00节") {
		t.Fatalf("应分段送完整个文件：%d 次", len(prompts))
	}
	for _, p := range prompts {
		if n := len([]rune(p)); n > 9300 {
			t.Fatalf("一段太长：%d 字", n)
		}
	}
	n := len(prompts)
	run()
	if len(prompts) != n {
		t.Fatal("没改过不该再送")
	}
	paras[3] = "## 第03节\n\n改过的说明，端口 8443"
	write(paras)
	time.Sleep(10 * time.Millisecond)
	_ = os.Chtimes(f, time.Now().Add(time.Minute), time.Now().Add(time.Minute))
	run()
	if len(prompts) != n+1 || !strings.Contains(prompts[n], "端口 8443") || strings.Contains(prompts[n], "第10节") || !strings.Contains(prompts[n], "## 第03节") {
		t.Fatalf("改了之后应只送改过的段落：%s", core.Head(prompts[len(prompts)-1], 300))
	}
}

// 来源条数到上限时，剩下的段落下次接着送，不会因为记过修改时间而漏掉。
func TestMemoryChunksResumeAfterLimit(t *testing.T) {
	ws := kb(t, "repos: {}\ndistill:\n  limit: 1\n", 0)
	f := filepath.Join(ws.InboxDir(), "memory", "proj", "guide.md")
	var paras []string
	for i := 0; i < 30; i++ {
		paras = append(paras, fmt.Sprintf("段落%02d ", i)+strings.Repeat("内容", 300))
	}
	_ = os.WriteFile(f, []byte(strings.Join(paras, "\n\n")), 0o644)
	var prompts []string
	ask := func(_, p string, _ map[string]any) (map[string]any, Usage) {
		prompts = append(prompts, p)
		return map[string]any{"items": []any{}}, Usage{}
	}
	for i := 0; i < 10; i++ {
		if _, err := New(ws, &core.Store{WS: ws}, ask).Run("2000-01-01", 0, false, false, func(string) {}, "codecairn"); err != nil {
			t.Fatal(err)
		}
	}
	all := strings.Join(prompts, "\n")
	for i := 0; i < 30; i++ {
		if strings.Count(all, fmt.Sprintf("段落%02d ", i)) != 1 {
			t.Fatalf("段落%02d 送了 %d 次", i, strings.Count(all, fmt.Sprintf("段落%02d ", i)))
		}
	}
}

// 单段超过上限时按行切开分几次送，不能只送开头又记成送过。
func TestMemoryOversizedParagraphSentWhole(t *testing.T) {
	ws := kb(t, "repos: {}\n", 0)
	f := filepath.Join(ws.InboxDir(), "memory", "proj", "big.md")
	var lines []string
	for i := 0; i < 400; i++ {
		lines = append(lines, fmt.Sprintf("第%03d行 ", i)+strings.Repeat("说明", 30))
	}
	lines = append(lines, "末尾的测试地址 https://end.example.com/x", strings.Repeat("长", 20000))
	_ = os.WriteFile(f, []byte("## 指南\n"+strings.Join(lines, "\n")), 0o644)
	var prompts []string
	ask := func(_, p string, _ map[string]any) (map[string]any, Usage) {
		prompts = append(prompts, p)
		return map[string]any{"items": []any{}}, Usage{}
	}
	if _, err := New(ws, &core.Store{WS: ws}, ask).Run("2000-01-01", 0, false, false, func(string) {}, "codecairn"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(prompts, "\n")
	if !strings.Contains(all, "end.example.com") || !strings.Contains(all, "第399行") || strings.Count(all, "长") < 20000 {
		t.Fatalf("超长段落没送全：%d 次", len(prompts))
	}
	for _, p := range prompts {
		if n := len([]rune(p)); n > 9300 {
			t.Fatalf("一段太长：%d 字", n)
		}
	}
}

// 同一天同一来源再写卡，另起一张，不覆盖。
func TestWriteCardDoesNotOverwrite(t *testing.T) {
	ws := kb(t, "repos: {}\n", 0)
	d := New(ws, &core.Store{WS: ws}, fakeAsk(new(int)))
	src := Source{Kind: "memory", Key: "/x/guide.md", Label: "记忆 guide.md（第 1/2 段）", Part: 1}
	p1, err := d.WriteCard(src, []Item{{Claim: "甲", Target: "new", Confidence: "high", Verdict: "new"}})
	if err != nil {
		t.Fatal(err)
	}
	p2, _ := d.WriteCard(src, []Item{{Claim: "乙", Target: "new", Confidence: "high", Verdict: "new"}})
	if p1 == p2 || !core.IsFile(p1) || !core.IsFile(p2) {
		t.Fatalf("%s %s", p1, p2)
	}
}

// 按天算花费用系统时区：终端里的 TZ 不一样时，页面、手动运行和后台任务也要算出同一个数。
func TestSpentIgnoresProcessZone(t *testing.T) {
	ws, _ := core.NewWorkspace(t.TempDir(), nil)
	n := time.Now().In(core.SystemZone())
	noon := time.Date(n.Year(), n.Month(), 15, 12, 0, 0, 0, n.Location())
	for h, usd := range map[int]float64{-13: 100, -11: 1, 11: 2, 13: 100} { // 昨天 23 点、今天 1 点和 23 点、明天 1 点
		ledger.Append(ws, "x.jsonl", map[string]any{"time": noon.Add(time.Duration(h) * time.Hour).UTC().Format(time.RFC3339), "cost_usd": usd})
	}
	_, off := noon.Zone()
	old := time.Local
	defer func() { time.Local = old }()
	for _, d := range []int{0, -12, 12} {
		time.Local = time.FixedZone("shell", off+d*3600)
		if got := Spent(ws, noon, "2006-01-02", "x.jsonl"); got != 3 {
			t.Errorf("进程时区差 %d 小时：%v", d, got)
		}
	}
}
