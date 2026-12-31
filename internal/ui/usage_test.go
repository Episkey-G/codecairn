package ui

import (
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/schedule"
)

func TestUsageAndProblems(t *testing.T) {
	root := kb(t)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	at := func(d time.Duration) string { return time.Now().UTC().Add(-d).Format("2006-01-02T15:04:05Z") }
	for _, r := range []map[string]any{
		// s1：提示了 cc-route-tuning，之后打开了
		{"time": at(5 * time.Hour), "event": "prompt", "session_id": "s1", "ids": []string{"cc-route-tuning"}, "q": "路由打分怎么调", "chars": 300},
		{"time": at(5*time.Hour - time.Minute), "event": "open", "session_id": "s1", "ids": []string{"cc-route-tuning"}},
		// s2：没命中，Agent 自己打开了 cc-hook-hot-path（该用没用）
		{"time": at(3 * time.Hour), "event": "prompt", "session_id": "s2", "ids": []string{}, "miss": true, "q": "钩子为什么这么慢"},
		{"time": at(3*time.Hour - time.Minute), "event": "open", "session_id": "s2", "ids": []string{"cc-hook-hot-path"}},
		// 注入字数：s1 再注入一次，s3 只有一次
		{"time": at(4 * time.Hour), "event": "tool", "session_id": "s1", "ids": []string{"cc-hook-hot-path"}, "chars": 200},
		{"time": at(2 * time.Hour), "event": "tool", "session_id": "s3", "ids": []string{"cc-hook-hot-path"}, "chars": 100},
		// 40 天前：7 天窗口里不算
		{"time": at(40 * 24 * time.Hour), "event": "prompt", "session_id": "old", "ids": []string{"cc-route-tuning"}, "q": "旧的"},
	} {
		ledger.Append(ws, "route-log.jsonl", r)
	}
	ledger.Append(ws, feedback.Log, feedback.Record{Time: at(time.Hour), Key: "review\x00s1\x00cc-route-tuning", Type: "incomplete", SessionID: "s1", Entry: "cc-route-tuning", Reason: "缺了一个参数", Claims: []string{"还要调 rel_to_top"}, Card: "x.md"})
	ledger.Append(ws, inbox.TriageLog, map[string]any{"time": at(time.Hour), "card": "x.md", "target": "cc-route-tuning", "action": "merge", "commit": "abc12345"})
	ledger.Append(ws, inbox.TriageLog, map[string]any{"time": at(30 * time.Minute), "card": "y.md", "target": "cc-hook-hot-path", "claim": "超时 2 秒", "action": "undo", "reason": "撤回 merge", "commit": "def"})
	ledger.Append(ws, "hook-errors.jsonl", map[string]any{"time": at(2 * time.Hour), "kind": "prompt", "error": "boom"})
	ledger.Append(ws, schedule.RunsLog, map[string]any{"at": time.Now().Add(-time.Hour).Format(time.RFC3339), "ok": false, "error": "distill：没有 claude，跳过；tune：x"})
	ledger.Append(ws, "distill-log.jsonl", map[string]any{"time": at(time.Hour), "source": "使用反馈 cc-route-tuning", "cost_usd": 0.01})

	h := (&Server{Current: root}).Handler()
	var u struct {
		Totals   map[string]int `json:"totals"`
		Entries  []usageEntry   `json:"entries"`
		Packs    []usagePack    `json:"packs"`
		Daily    []usageDay     `json:"daily"`
		Problems []problemView  `json:"problems"`
		ByType   map[string]int `json:"by_type"`
		ByState  map[string]int `json:"by_state"`
		Undos    []undoView     `json:"undos"`
		Fails    []failView     `json:"fails"`
		Cost     map[string]float64
	}
	get(t, h, "/api/usage?days=7&tz=Asia/Shanghai", &u)
	if u.Totals["asked"] != 2 || u.Totals["need_given"] != 1 || u.Totals["need_missed"] != 1 || u.Totals["followed"] != 1 || u.Totals["organic"] != 1 {
		t.Fatalf("totals: %+v", u.Totals)
	}
	if u.Totals["inject_chars"] != 600 || u.Totals["injects"] != 3 || u.Totals["inject_sessions"] != 2 || u.Totals["inject_chars_median"] != 500 || u.Totals["inject_chars_max"] != 500 {
		t.Fatalf("inject totals: %+v", u.Totals)
	}
	if len(u.Daily) != 7 {
		t.Fatalf("daily: %d", len(u.Daily))
	}
	by := map[string]usageEntry{}
	for _, e := range u.Entries {
		by[e.ID] = e
	}
	if e := by["cc-route-tuning"]; e.Hinted != 1 || e.Followed != 1 || e.Problems["incomplete"] != 1 || e.Last == "" {
		t.Fatalf("route-tuning: %+v", e)
	}
	if e := by["cc-hook-hot-path"]; e.Organic != 1 || e.Problems["missed"] != 1 || e.Undone != 1 {
		t.Fatalf("hook-hot-path: %+v", e)
	}
	if u.ByType["missed"] != 1 || u.ByType["incomplete"] != 1 || u.ByState["fixed"] != 1 {
		t.Fatalf("problems: %+v %+v %+v", u.ByType, u.ByState, u.Problems)
	}
	if len(u.Undos) != 1 || u.Undos[0].Entry != "cc-hook-hot-path" {
		t.Fatalf("undos: %+v", u.Undos)
	}
	if len(u.Fails) != 3 || u.Totals["run_fails"] != 1 {
		t.Fatalf("fails: %+v", u.Fails)
	}
	if u.Cost["feedback"] != 0.01 {
		t.Fatalf("cost: %+v", u.Cost)
	}
}

// 后台找原文（route.locate_model）补进条目的提问算给到了，返回空的算不需要，次数和花费单独列出
func TestUsageCountsLocate(t *testing.T) {
	root := kb(t)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	at := func(d time.Duration) string { return time.Now().UTC().Add(-d).Format("2006-01-02T15:04:05Z") }
	for _, r := range []map[string]any{
		{"time": at(3 * time.Hour), "event": "prompt", "session_id": "s", "ids": []string{}, "miss": true, "q": "钩子为什么这么慢"},
		{"time": at(3*time.Hour - 10*time.Second), "event": "locate", "session_id": "s", "ids": []string{"cc-hook-hot-path"}, "usage": map[string]any{"total_cost_usd": 0.01}},
		{"time": at(3*time.Hour - 20*time.Second), "event": "tool", "session_id": "s", "ids": []string{"cc-hook-hot-path"}, "via": "locate", "chars": 800},
		{"time": at(2 * time.Hour), "event": "prompt", "session_id": "s", "ids": []string{}, "miss": true, "q": "再看看别的"},
		{"time": at(2*time.Hour - 10*time.Second), "event": "locate", "session_id": "s", "ids": []string{}, "usage": map[string]any{"total_cost_usd": 0.005}},
	} {
		ledger.Append(ws, "route-log.jsonl", r)
	}
	h := (&Server{Current: root}).Handler()
	var u struct {
		Totals map[string]int `json:"totals"`
		Daily  []usageDay     `json:"daily"`
		Cost   map[string]float64
	}
	get(t, h, "/api/usage?days=7&tz=Asia/Shanghai", &u)
	if u.Totals["asked"] != 2 || u.Totals["need_given"] != 1 || u.Totals["need_none"] != 1 || u.Totals["locate_runs"] != 2 || u.Totals["locate_found"] != 1 || u.Totals["locate_injects"] != 1 || u.Totals["tool_hints"] != 0 {
		t.Fatalf("totals: %+v", u.Totals)
	}
	if c := u.Cost["locate"]; c < 0.0149 || c > 0.0151 {
		t.Fatalf("locate cost: %v", u.Cost)
	}
	given, none := 0, 0
	for _, d := range u.Daily {
		given += d.Given
		none += d.None
	}
	if given != 1 || none != 1 {
		t.Fatalf("daily: %+v", u.Daily)
	}
}
