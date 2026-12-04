package distill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

func TestParseResultReadsUsage(t *testing.T) {
	out, u := parseResult([]byte(`{"type":"result","total_cost_usd":0.0123,"structured_output":{"items":[]},
		"usage":{"input_tokens":1200,"output_tokens":340,"cache_read_input_tokens":5000,"cache_creation_input_tokens":800}}`))
	if out == nil || u.CostUSD != 0.0123 || u.InputTokens != 1200 || u.OutputTokens != 340 || u.CacheRead != 5000 || u.CacheWrite != 800 {
		t.Fatalf("%v %+v", out, u)
	}
	if _, u := parseResult([]byte("not json")); u != (Usage{}) {
		t.Fatal("坏输出应返回零用量")
	}
}

// kb 建一个只有配置的知识库，记忆目录里放 n 个来源。
func kb(t *testing.T, config string, n int) *core.Workspace {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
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
