package feedback_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const sig = `---
title: 网关签名校验
type: ref
kind: pitfall
status: verified
triggers: [签名校验]
---
签名用 HMAC-SHA1。
`

func at(d time.Duration) string { return time.Now().UTC().Add(-d).Format("2006-01-02T15:04:05Z") }

func lines(t *testing.T, path string, recs ...map[string]any) {
	var b strings.Builder
	for _, r := range recs {
		j, _ := json.Marshal(r)
		b.Write(j)
		b.WriteByte('\n')
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	tk.WriteFile(t, path, b.String())
}

func setup(t *testing.T) (*core.Workspace, *core.Store) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil, map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: sig}, "")
	ws, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(t.TempDir(), "s1.jsonl")
	lines(t, tr,
		map[string]any{"type": "user", "message": map[string]any{"content": "验签一直失败"}},
		map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "查了代码，现在签名是 HMAC-SHA256"}}}})
	lines(t, ws.State("route-log.jsonl"),
		map[string]any{"time": at(3 * time.Hour), "event": "prompt", "session_id": "s1", "ids": []string{}, "miss": true, "q": "验签一直失败怎么办"},
		map[string]any{"time": at(3*time.Hour - time.Minute), "event": "open", "session_id": "s1", "ids": []string{"sig"}},
		// s2 打开了但会话还没结束：不审
		map[string]any{"time": at(time.Hour), "event": "open", "session_id": "s2", "ids": []string{"sig"}})
	lines(t, ws.State("capture.jsonl"),
		map[string]any{"time": at(2 * time.Hour), "session_id": "s1", "transcript_path": tr},
		map[string]any{"time": at(2 * time.Hour), "session_id": "s2", "transcript_path": tr})
	return ws, st
}

func TestSyncIsIdempotent(t *testing.T) {
	ws, _ := setup(t)
	if n := feedback.Sync(ws); n != 1 {
		t.Fatalf("sync: %d", n)
	}
	if n := feedback.Sync(ws); n != 0 {
		t.Fatalf("resync: %d", n)
	}
	rs := feedback.Load(ws)
	if len(rs) != 1 || rs[0].Type != "missed" || rs[0].Entry != "sig" || rs[0].Q == "" {
		t.Fatalf("records: %+v", rs)
	}
	out := feedback.Outcome(ws, rs[0], index.LoadRoute(ws), nil)
	if !strings.Contains(out, "触发词") && !strings.Contains(out, "评测") {
		t.Fatalf("outcome: %s", out)
	}
}

func TestRunWritesCardForIncorrectEntry(t *testing.T) {
	ws, st := setup(t)
	if ps := feedback.Pending(ws, time.Now().AddDate(0, 0, -30)); len(ps) != 1 || ps[0].SessionID != "s1" || ps[0].Entry != "sig" {
		t.Fatalf("pending: %+v", ps)
	}
	calls := 0
	ask := func(system, prompt string, schema map[string]any) (map[string]any, float64) {
		calls++
		if !strings.Contains(prompt, "HMAC-SHA1") || !strings.Contains(prompt, "HMAC-SHA256") {
			t.Errorf("prompt lacks entry or transcript: %s", prompt)
		}
		return map[string]any{"verdict": "incorrect", "reason": "条目说 SHA1，会话里代码是 SHA256",
			"items": []any{map[string]any{"claim": "签名用 HMAC-SHA256", "evidence": "会话里读到的代码"}}}, 0.01
	}

	// 试运行：不落盘
	sum, err := feedback.Run(ws, st, ask, 5, true, nil)
	if err != nil || sum.Reviewed != 1 || sum.Cards != 0 || len(feedback.Load(ws)) != 0 {
		t.Fatalf("dry run: %+v %v %d", sum, err, len(feedback.Load(ws)))
	}

	sum, err = feedback.Run(ws, st, ask, 5, false, nil)
	if err != nil || sum.Reviewed != 1 || sum.Cards != 1 || sum.ByType["incorrect"] != 1 {
		t.Fatalf("run: %+v %v", sum, err)
	}
	var rev feedback.Record
	for _, r := range feedback.Load(ws) {
		if r.Type == "incorrect" {
			rev = r
		}
	}
	if rev.Card == "" || len(rev.Claims) != 1 {
		t.Fatalf("record: %+v", rev)
	}
	card, err := os.ReadFile(filepath.Join(inbox.CardsDir(ws), rev.Card))
	if err != nil || !strings.Contains(string(card), "HMAC-SHA256") || !strings.Contains(string(card), "sig") {
		t.Fatalf("card: %s %v", card, err)
	}
	if out := feedback.Outcome(ws, rev, index.LoadRoute(ws), nil); !strings.Contains(out, "等分诊") {
		t.Fatalf("outcome: %s", out)
	}
	if out := feedback.Outcome(ws, rev, index.LoadRoute(ws), map[string][]string{rev.Card: {"已写入"}}); !strings.Contains(out, "已写入") {
		t.Fatalf("outcome triaged: %s", out)
	}

	// 分诊做了决定就算处理完，只有交给人还算 pending
	for acts, want := range map[string]string{"已并入 384ddf30": "fixed", "搁置": "logged", "搁置、过期": "logged", "交给人": "pending", "搁置、交给人": "pending", "已并入 1234abcd、交给人": "fixed"} {
		if _, st := feedback.Status(ws, rev, index.LoadRoute(ws), map[string][]string{rev.Card: strings.Split(acts, "、")}); st != want {
			t.Fatalf("status %q = %s, want %s", acts, st, want)
		}
	}
	if _, st := feedback.Status(ws, rev, index.LoadRoute(ws), nil); st != "pending" {
		t.Fatalf("status untriaged = %s", st)
	}

	// 已审过的不再审
	calls = 0
	if _, err := feedback.Run(ws, st, ask, 5, false, nil); err != nil || calls != 0 {
		t.Fatalf("rerun calls=%d err=%v", calls, err)
	}
}

// 审过之后会话又继续了（用户后面纠正了），要再审；会话还在进行（刚 Stop 过）先不审。
func TestPendingRereviewsContinuedSession(t *testing.T) {
	ws, _ := setup(t)
	since := time.Now().AddDate(0, 0, -30)
	lines(t, ws.State(feedback.Log),
		map[string]any{"time": at(90 * time.Minute), "key": "review\x00s1\x00sig", "type": "ok", "session_id": "s1", "entry": "sig"})
	if ps := feedback.Pending(ws, since); len(ps) != 0 {
		t.Fatalf("reviewed after last stop, want none: %+v", ps)
	}
	tr := filepath.Join(t.TempDir(), "s1.jsonl")
	tk.WriteFile(t, tr, "{}\n")
	// 会话在审之后又跑了几轮，最后一次 Stop 在 40 分钟前
	lines(t, ws.State("capture.jsonl"),
		map[string]any{"time": at(40 * time.Minute), "session_id": "s1", "transcript_path": tr})
	if ps := feedback.Pending(ws, since); len(ps) != 1 || ps[0].SessionID != "s1" {
		t.Fatalf("continued session not re-reviewed: %+v", ps)
	}
	// 最后一次 Stop 才 5 分钟：会话可能还在进行，先不审
	lines(t, ws.State("capture.jsonl"),
		map[string]any{"time": at(5 * time.Minute), "session_id": "s1", "transcript_path": tr})
	if ps := feedback.Pending(ws, since); len(ps) != 0 {
		t.Fatalf("active session reviewed: %+v", ps)
	}
}
