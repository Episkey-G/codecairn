package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/effect"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// transcript 写一份 Claude Code 格式的会话记录：每问 = 用户一句 + n 次 Read（找代码）+ 一次 Edit。
func transcript(t *testing.T, path, sid, cwd string, start time.Time, qs []string, explore []int) {
	t.Helper()
	var b strings.Builder
	line := func(m map[string]any) { j, _ := json.Marshal(m); b.Write(j); b.WriteByte('\n') }
	at := start
	for i, q := range qs {
		line(map[string]any{"type": "user", "sessionId": sid, "cwd": cwd, "timestamp": at.Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": q}})
		for k := 0; k < explore[i]; k++ {
			at = at.Add(20 * time.Second)
			line(map[string]any{"type": "assistant", "sessionId": sid, "timestamp": at.Format(time.RFC3339Nano), "message": map[string]any{"id": fmt.Sprintf("m%d-%d", i, k), "content": []any{map[string]any{"type": "tool_use", "name": "Read", "input": map[string]any{"file_path": "x.go"}}}, "usage": map[string]any{"input_tokens": 100, "output_tokens": 50}}})
			line(map[string]any{"type": "user", "sessionId": sid, "timestamp": at.Add(time.Second).Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "content": "ok"}}}})
		}
		at = at.Add(20 * time.Second)
		line(map[string]any{"type": "assistant", "sessionId": sid, "timestamp": at.Format(time.RFC3339Nano), "message": map[string]any{"id": fmt.Sprintf("e%d", i), "content": []any{map[string]any{"type": "tool_use", "name": "Edit", "input": map[string]any{}}}, "usage": map[string]any{"input_tokens": 100, "output_tokens": 50}}})
		at = at.Add(10 * time.Minute) // 人在看结果，不算进耗时
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEffect(t *testing.T) {
	root := kb(t)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	cwd := ws.Repos["codecairn"]
	proj := filepath.Join(t.TempDir(), ".claude", "projects", "-repo")
	now := time.Now().UTC()
	t0 := now.Add(-5 * 24 * time.Hour)
	stamp := func(x time.Time) string { return x.Format("2006-01-02T15:04:05Z") }

	// 装之前：路由相关的提问找了 8 步，无关的 3 步；第二问在纠正第一问
	before := now.Add(-10 * 24 * time.Hour)
	transcript(t, filepath.Join(proj, "old.jsonl"), "old", cwd, before,
		[]string{"路由打分的最低分阈值怎么调", "不对，还是匹配不到", "把 README 的错别字改一下"}, []int{8, 8, 3})
	// 装之后：用上知识库的只找 2 步；无关的还是 3 步
	after := now.Add(-2 * 24 * time.Hour)
	transcript(t, filepath.Join(proj, "new.jsonl"), "new", cwd, after,
		[]string{"路由打分的最低分阈值怎么调", "把 README 的错别字改一下"}, []int{2, 3})
	ledger.Append(ws, "capture.jsonl", map[string]any{"time": stamp(after), "session_id": "new", "cwd": cwd, "transcript_path": filepath.Join(proj, "new.jsonl")})
	ledger.Append(ws, "route-log.jsonl", map[string]any{"time": stamp(t0), "event": "prompt", "session_id": "first", "cwd": cwd, "ids": []string{"cc-go-text"}})
	ledger.Append(ws, "route-log.jsonl", map[string]any{"time": stamp(after), "event": "prompt", "session_id": "new", "cwd": cwd, "ids": []string{"cc-route-tuning"}})
	ledger.Append(ws, "route-log.jsonl", map[string]any{"time": stamp(after.Add(30 * time.Second)), "event": "open", "session_id": "new", "cwd": cwd, "ids": []string{"cc-route-tuning"}})

	var r effect.Report
	get(t, (&Server{Current: root}).Handler(), "/api/effect?days=30&tz=Asia/Shanghai", &r)
	if r.Files != 2 {
		t.Fatalf("files: %d", r.Files)
	}
	g := r.Groups
	if g["before_related"].N != 2 || g["kb"].N != 1 || g["before_other"].N != 1 || g["other"].N != 1 {
		t.Fatalf("groups: %+v", g)
	}
	if g["before_related"].Fix != 1 {
		t.Fatalf("第一问之后被纠正，应算 fix：%+v", g["before_related"])
	}
	var ex effect.Delta
	for _, d := range r.Deltas {
		if d.Metric == "explore" {
			ex = d
		}
	}
	if ex.Before != 8 || ex.After != 2 || ex.Raw != 6 {
		t.Fatalf("explore: %+v", ex)
	}
	if len(r.Sessions) != 2 || r.Sessions[0].ID != "new" || r.Sessions[0].KB != 1 {
		t.Fatalf("sessions: %+v", r.Sessions)
	}
	q := r.Sessions[0].Qs[0]
	if q.KB != "used" || q.Pack != "codecairn" || q.Explore != 2 || q.Secs != 60 {
		t.Fatalf("question: %+v %+v", q, q.Question)
	}
}

func TestIsFix(t *testing.T) {
	for _, s := range []string{"不对，还是报错", "this doesn't work", "还是没生效", "撤回刚才的修改"} {
		if !effect.IsFix(s) {
			t.Errorf("%q 应判为纠正", s)
		}
	}
	for _, s := range []string{"再加一个测试", "好的，提 PR"} {
		if effect.IsFix(s) {
			t.Errorf("%q 不该判为纠正", s)
		}
	}
}
