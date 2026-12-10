package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/ab"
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

// fork 出来的会话带着父会话的历史，同一问只算一次；用命令读条目（hook 记不到 open）也算用上；
// 读条目、跑查询不算读代码。
func TestEffectForkAndCommandReads(t *testing.T) {
	root := kb(t)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	cwd := ws.Repos["codecairn"]
	proj := filepath.Join(t.TempDir(), ".claude", "projects", "-repo")
	at := time.Now().UTC().Add(-2 * 24 * time.Hour)
	var b strings.Builder
	line := func(m map[string]any) { j, _ := json.Marshal(m); b.Write(j); b.WriteByte('\n') }
	tool := func(i int, name string, in map[string]any) {
		at = at.Add(10 * time.Second)
		line(map[string]any{"type": "assistant", "sessionId": "s1", "timestamp": at.Format(time.RFC3339Nano), "message": map[string]any{"id": fmt.Sprintf("m%d", i), "content": []any{map[string]any{"type": "tool_use", "name": name, "input": in}}}})
	}
	line(map[string]any{"type": "user", "sessionId": "s1", "cwd": cwd, "timestamp": at.Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": "路由打分的最低分阈值怎么调"}})
	tool(1, "Bash", map[string]any{"command": "sed -n 1,60p " + root + "/packs/codecairn/references/cc-route-tuning.md"})
	tool(2, "Bash", map[string]any{"command": "curl -s localhost:7878/api/route"})
	tool(3, "Grep", map[string]any{"pattern": "MinScore"})
	tool(4, "Edit", map[string]any{})
	data := b.String()
	for _, n := range []string{"a.jsonl", "b-fork.jsonl"} {
		if err := os.MkdirAll(proj, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proj, n), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ledger.Append(ws, "capture.jsonl", map[string]any{"time": at.Format("2006-01-02T15:04:05Z"), "session_id": "s1", "cwd": cwd, "transcript_path": filepath.Join(proj, "a.jsonl")})
	ledger.Append(ws, "route-log.jsonl", map[string]any{"time": at.Add(-time.Hour).Format("2006-01-02T15:04:05Z"), "event": "prompt", "session_id": "x", "cwd": cwd, "ids": []string{"cc-go-text"}})

	var r effect.Report
	get(t, (&Server{Current: root}).Handler(), "/api/effect?days=30", &r)
	n := 0
	var q *effect.QView
	for _, s := range r.Sessions {
		for _, x := range s.Qs {
			n++
			q = x
		}
	}
	if n != 1 {
		t.Fatalf("fork 的同一问应只算一次，得到 %d", n)
	}
	if q.KB != "used" || len(q.IDs) != 1 || q.IDs[0] != "cc-route-tuning" {
		t.Fatalf("用 sed 读条目应算用上：%+v", q)
	}
	if q.Explore != 3 || q.Code != 1 || q.Query != 1 || q.KBSteps != 1 {
		t.Fatalf("步数拆分：explore %d code %d query %d kb %d", q.Explore, q.Code, q.Query, q.KBSteps)
	}
}

func TestABResultAPI(t *testing.T) {
	root := kb(t)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Current: root}).Handler()
	var none map[string]any
	get(t, h, "/api/ab", &none)
	if none["none"] != true {
		t.Fatalf("no result yet: %v", none)
	}
	qs := []ab.Question{{ID: "q1", Q: "x", Cwd: "/", Points: []string{"p"}}}
	res := ab.Summarize(qs, []ab.Run{{Q: "q1", Arm: "kb", Rep: 1, Tools: 3, Score: 1, Hits: []bool{true}}, {Q: "q1", Arm: "nokb", Rep: 1, Tools: 9}})
	if err := ab.Save(ws, res); err != nil {
		t.Fatal(err)
	}
	var got ab.Result
	get(t, h, "/api/ab", &got)
	if got.Arms["kb"].Tools != 3 || got.Arms["nokb"].Tools != 9 || len(got.PerQ) != 1 {
		t.Fatalf("%+v", got)
	}
}
