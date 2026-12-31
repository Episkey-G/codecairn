package feedback_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/triage"
)

// 会话里有答案的缺口写成候选卡交给分诊；不是在问知识的不再列出；看过的不重复看，调用失败的下次再看。
func TestReviewGaps(t *testing.T) {
	ws, st := setup(t)
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	lines(t, tr,
		map[string]any{"type": "user", "timestamp": at(9 * time.Hour), "message": map[string]any{"content": "更早的另一件事"}},
		map[string]any{"type": "user", "timestamp": at(5 * time.Hour), "message": map[string]any{"content": "订单导出的定时任务怎么重跑"}},
		map[string]any{"type": "assistant", "timestamp": at(5*time.Hour - time.Minute), "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "运行 export rerun 就行"}}}})
	var route, caps []map[string]any
	for i, x := range [][2]string{{"a", "订单导出的定时任务怎么重跑"}, {"b", "订单导出定时任务怎么重跑"}, {"c", "VPN 已连上，继续去掉 Stark"}, {"d", "VPN 已经连上了，继续去掉 Stark"}} {
		route = append(route, map[string]any{"time": at(5*time.Hour - time.Duration(i)*time.Second), "event": "prompt", "session_id": x[0], "ids": []string{}, "miss": true, "q": x[1]})
		caps = append(caps, map[string]any{"time": at(2 * time.Hour), "session_id": x[0], "transcript_path": tr})
	}
	lines(t, ws.State("route-log.jsonl"), route...)
	lines(t, ws.State("capture.jsonl"), caps...)
	calls, fail := 0, true
	ask := func(system, prompt string, schema map[string]any) (map[string]any, float64) {
		calls++
		if fail {
			return nil, 0
		}
		if strings.Contains(prompt, "VPN") {
			return map[string]any{"verdict": "chat", "reason": "在指挥 Agent"}, 0.01
		}
		if !strings.Contains(prompt, "export rerun") || strings.Contains(prompt, "更早的另一件事") {
			t.Errorf("只该给提问之后的会话记录：%s", prompt)
		}
		return map[string]any{"verdict": "found", "reason": "会话里跑过", "items": []any{map[string]any{"claim": "订单导出用 export rerun 重跑", "evidence": "export rerun"}}}, 0.01
	}
	out := func(string) {}
	if sum, err := feedback.ReviewGaps(ws, st, ask, out); err != nil || sum != (feedback.GapSummary{}) || calls != 2 {
		t.Fatalf("%v %+v %d", err, sum, calls)
	}
	fail = false
	sum, err := feedback.ReviewGaps(ws, st, ask, out)
	if err != nil || sum.Found != 1 || sum.Chat != 1 || calls != 4 {
		t.Fatalf("%v %+v %d", err, sum, calls)
	}
	items := triage.Load(ws)
	if len(items) != 1 || items[0].Target != "new" || items[0].Claim != "订单导出用 export rerun 重跑" || items[0].SourceKey != "b" {
		t.Fatalf("%+v", items)
	}
	if _, _ = feedback.ReviewGaps(ws, st, ask, out); calls != 4 {
		t.Fatal("看过的不重复看")
	}
	if m := gaps.Build(ws, time.Now(), gaps.Options{}).Missing; len(m) != 1 || m[0].Review == nil || m[0].Review.Card == "" {
		t.Fatalf("%+v", m)
	}
}
