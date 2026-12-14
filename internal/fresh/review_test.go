package fresh_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func reviewSetup(t *testing.T) (*tk.Upstream, *core.Workspace, *core.Store, string) {
	u := tk.NewUpstream(t)
	base := u.Head()
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "e"}: "---\ntitle: 签名\nverified_commits:\n  svc: " + base + "\nwatch_paths:\n  svc: [app/handler.go]\n---\n正文\n"}, "")
	ws, st := tk.Open(t, root)
	return u, ws, st, base
}

func plan(t *testing.T, ws *core.Workspace, st *core.Store, note string) (fresh.Heads, []string) {
	t.Helper()
	e, err := st.Find("e")
	if err != nil {
		t.Fatal(err)
	}
	h, _, problems := fresh.PlanStamp(ws, e)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	msgs := fresh.GateReviewed(ws, e, &h, note, time.Now())
	return h, msgs
}

func check(t *testing.T, ws *core.Workspace, st *core.Store) {
	e, _ := st.Find("e")
	fresh.RecordReceipts(ws, fresh.CheckEntry(ws, e, false, nil))
}

func TestGateHoldsUnreviewedCommits(t *testing.T) {
	u, ws, st, base := reviewSetup(t)
	c1 := u.Push("app/handler.go", "package app\n// 1\n", "c1")
	h, msgs := plan(t, ws, st, "看过了")
	if len(h.Repos) != 0 || len(msgs) != 1 || !strings.Contains(msgs[0], "留在 "+base) || !strings.Contains(msgs[0], c1[:7]) {
		t.Fatalf("no review: %+v %v", h, msgs)
	}
	// 结论里写了提交号也算看过
	if h, _ := plan(t, ws, st, "读了 "+c1[:7]+"，只加注释"); len(h.Repos) != 1 || h.By["svc"].New != c1 {
		t.Fatalf("note ack: %+v", h)
	}
	// check 列过：推到最新
	check(t, ws, st)
	if h, msgs := plan(t, ws, st, "只加注释"); len(h.Repos) != 1 || h.By["svc"].New != c1 || len(msgs) != 0 {
		t.Fatalf("receipt: %+v %v", h, msgs)
	}
}

func TestGateStopsAtWatermark(t *testing.T) {
	u, ws, st, _ := reviewSetup(t)
	c1 := u.Push("app/handler.go", "package app\n// 1\n", "c1")
	check(t, ws, st)
	c2 := u.Push("app/handler.go", "package app\n// 2\n", "c2") // check 之后才来，没人看过
	h, msgs := plan(t, ws, st, "只加注释")
	if len(h.Repos) != 1 || h.By["svc"].New != c1 || len(msgs) != 1 || !strings.Contains(msgs[0], "只推进到 "+c1) || !strings.Contains(msgs[0], c2[:7]) {
		t.Fatalf("watermark: %+v %v", h, msgs)
	}
}

func TestGateIgnoresUnwatchedCommits(t *testing.T) {
	u, ws, st, _ := reviewSetup(t)
	c := u.Push("README.md", "svc 2\n", "docs")
	if h, msgs := plan(t, ws, st, "正文改了一句"); len(h.Repos) != 1 || h.By["svc"].New != c || len(msgs) != 0 {
		t.Fatalf("unwatched: %+v %v", h, msgs)
	}
}
