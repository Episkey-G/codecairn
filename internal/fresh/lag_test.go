package fresh_test

import (
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/fresh"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestRecordLag(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, _ := kb(t, u, nil)
	u.Push("a.txt", "1", "one")
	u.Push("b.txt", "2", "two")
	fresh.RecordLag(ws, []string{"svc", "nope"}, time.Now())
	m := fresh.LoadLag(ws)
	if l := m["svc"]; l.Behind != 2 || l.Branch != "origin/main" {
		t.Fatalf("lag: %+v", m)
	}
	if _, ok := m["nope"]; ok {
		t.Fatal("unknown repo recorded")
	}
	tk.Sh(t, u.Local, "git", "merge", "-q", "--ff-only", "origin/main")
	fresh.RecordLag(ws, []string{"svc"}, time.Now())
	if l := fresh.LoadLag(ws)["svc"]; l.Behind != 0 {
		t.Fatalf("after pull: %+v", l)
	}
}
