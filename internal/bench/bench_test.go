package bench

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
)

func exampleKB(t *testing.T) (*core.Workspace, *core.Store) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_SECRETS", "file")
	root := t.TempDir()
	if out, err := exec.Command("cp", "-r", "../../examples/kb/.", root).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	store := &core.Store{WS: ws}
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	return ws, store
}

func TestExampleQuestionsParseAndRoute(t *testing.T) {
	ws, store := exampleKB(t)
	qs, err := Load(ws, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(qs) < 12 {
		t.Fatalf("只读到 %d 道题", len(qs))
	}
	route := index.LoadRoute(ws)
	for _, q := range qs {
		c := BuildContext(ws, store, route, q)
		if len(q.Points) == 0 {
			t.Errorf("#%s 没有要点", q.No)
		}
		t.Logf("#%s [%s] routed=%v want=%v", q.No, q.Kind, c.Routed, q.Entries)
		if IsStale(q) && !strings.Contains(c.Text, "还没复核") {
			t.Errorf("#%s 过期题的上下文里应带 CHANGED 提示：%s", q.No, c.Text)
		}
	}
}

func TestScorePoints(t *testing.T) {
	hits, s := ScorePoints("不会挡住，错误记进 `hook-errors.jsonl`，退出码永远是 0", [][]string{{"不会", "放行"}, {"hook-errors.jsonl"}, {"900"}})
	if !hits[0] || !hits[1] || hits[2] || s < 0.66 || s > 0.67 {
		t.Fatalf("%v %v", hits, s)
	}
}
