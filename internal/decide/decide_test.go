package decide_test

import (
	"path/filepath"
	"testing"

	"github.com/Episkey-G/codecairn/internal/decide"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestMode(t *testing.T) {
	cases := []struct {
		mode string
		auto bool
		want string
	}{{"", true, "auto"}, {"", false, "off"}, {"observe", true, "observe"}, {"OFF", true, "off"}, {"auto", false, "auto"}}
	for _, c := range cases {
		if got := decide.Mode(c.mode, c.auto); got != c.want {
			t.Errorf("Mode(%q,%v)=%s want %s", c.mode, c.auto, got, c.want)
		}
	}
}

func TestRecordJudgeStats(t *testing.T) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil, nil, "")
	ws, _ := tk.Open(t, root)
	r1, r2 := decide.Rule("prompt v1"), decide.Rule("prompt v2")
	a := decide.Record(ws, decide.Decision{Action: "triage", Key: "c1", Target: "sig", Would: "merge", Rule: r1})
	decide.Record(ws, decide.Decision{Action: "triage", Key: "c2", Target: "sig", Would: "archive", Rule: r1})
	decide.Record(ws, decide.Decision{Action: "triage", Key: "c1", Target: "sig", Would: "merge", Rule: r1}) // 重复记一次，按编号去重
	decide.Record(ws, decide.Decision{Action: "triage", Key: "c3", Would: "merge", Rule: r2})
	st := decide.Load(ws)
	if len(st.Decisions) != 3 {
		t.Fatalf("dedupe by id: %+v", st.Decisions)
	}
	if obs := st.Observed("triage", r1); !obs["c1"] || !obs["c2"] || obs["c3"] {
		t.Fatalf("observed: %v", obs)
	}
	d, err := st.Find(a.ID[:5])
	if err != nil || d.Key != "c1" {
		t.Fatalf("find: %+v %v", d, err)
	}
	decide.Judge(ws, d, true, "")
	st = decide.Load(ws)
	stats := st.Stats(map[string]string{"triage": r1})
	if len(stats) != 1 || stats[0].Observed != 2 || stats[0].Judged != 1 || stats[0].Agreed != 1 || stats[0].Ready() {
		t.Fatalf("stats: %+v", stats)
	}
	if p := st.Pending("triage"); len(p) != 2 {
		t.Fatalf("pending: %+v", p)
	}
}
