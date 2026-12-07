package schedule

import (
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/testkit"
)

func TestSendDigest(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var title, msg, view string
	orig := fresh.Notify
	fresh.Notify = func(ti, m string, ws *core.Workspace, v string) { title, msg, view = ti, m, v }
	defer func() { fresh.Notify = orig }()

	root := testkit.MakeKB(t, t.TempDir(), map[string]string{}, map[testkit.PackKey]string{
		{Pack: "demo", ID: "gw"}: "---\ntitle: gw\ntype: ref\nkind: fact\ntriggers: [gw]\nanchors: []\n---\n正文\n",
	}, "")
	ws, _ := testkit.Open(t, root)
	now := time.Now()
	old := now.AddDate(0, 0, -10).UTC().Format(time.RFC3339)
	recent := now.Add(-time.Hour).UTC().Format(time.RFC3339)
	for _, r := range []map[string]any{
		{"time": old, "id": "o1", "action": "merge", "cost_usd": 0.5}, // 上周的不算
		{"time": recent, "id": "a", "action": "merge", "cost_usd": 0.01},
		{"time": recent, "id": "b", "action": "merge", "cost_usd": 0.01},
		{"time": recent, "id": "b", "action": "undo"}, // 撤回的不算
		{"time": recent, "id": "c", "action": "supersede", "cost_usd": 0.02},
		{"time": recent, "id": "d", "action": "hold", "cost_usd": 0.01},
	} {
		ledger.Append(ws, inbox.TriageLog, r)
	}
	got := SendDigest(ws, "codecairn", now)
	if title != "codecairn 本周" || view != "overview" {
		t.Errorf("%s %s", title, view)
	}
	if got != msg || !strings.Contains(msg, "并入 1 条、改正 1 处、搁置 1 条没核实的（$0.05）") || !strings.Contains(msg, "没有要你处理的") {
		t.Errorf("message: %s", msg)
	}
	if DigestLast(ws) == "" {
		t.Error("digest time should be recorded")
	}
	// 下一期只算上次之后的
	if m := SendDigest(ws, "codecairn", now.Add(time.Minute)); !strings.Contains(m, "本周没有新的自动处理") {
		t.Errorf("second digest: %s", m)
	}
}
