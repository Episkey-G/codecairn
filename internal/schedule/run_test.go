package schedule

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/testkit"
)

func TestRunOneChecksLintsAndRecords(t *testing.T) {
	var notes []string
	orig := fresh.Notify
	fresh.Notify = func(title, msg string, ws *core.Workspace, view string) { notes = append(notes, title) }
	defer func() { fresh.Notify = orig }()

	u := testkit.NewUpstream(t)
	base := u.Head()
	root := testkit.MakeKB(t, t.TempDir(), map[string]string{"svc": u.Local}, map[testkit.PackKey]string{
		{Pack: "demo", ID: "handler"}: "---\ntitle: handler\ntype: ref\nkind: fact\ntriggers: [handler]\nanchors:\n  - repo: svc\n    paths: [app/**]\n    verified: " + base + "\n---\n`Handle` 的说明\n",
		{Pack: "demo", ID: "broken"}:  "---\ntitle: broken\ntype: ref\nkind: fact\ntriggers: [b]\nanchors:\n  - repo: nosuch\n    paths: [x]\n---\n",
	}, "")
	// 上游改了 handler 碰到的标识符：巡检要 fetch 到它（本地没 fetch）
	u.Write("app/handler.go", "package app\n\nfunc Handle() {}\n")
	u.Commit("change Handle")

	var out []string
	last, err := RunOne(root, false, "codecairn", func(s string) { out = append(out, s) })
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(out, "\n")
	if !strings.Contains(last.Check, "CHANGED 1") {
		t.Fatalf("巡检要先 fetch 再判断：%s\n%s", last.Check, all)
	}
	if !strings.Contains(last.Lint, "错误 1") || !strings.Contains(all, "仓库 nosuch 没在仓库登记里") {
		t.Fatalf("%s\n%s", last.Lint, all)
	}
	if !last.OK || last.Distill != "" {
		t.Fatalf("%+v", last)
	}
	if len(notes) != 2 {
		t.Fatalf("需要复核和体检错误各一条通知：%v", notes)
	}
	ws, _ := testkit.Open(t, root)
	if got := LoadLast(ws); got == nil || got.Check != last.Check {
		t.Fatalf("%+v", got)
	}
	log := testkit.ReadFile(t, ws.State("schedule.log"))
	if strings.Count(log, "\n") != 1 || !strings.Contains(log, "lint：") {
		t.Fatal(log)
	}
	if core.IsFile(ws.State("schedule.lock")) {
		t.Fatal("跑完要释放锁")
	}

	// 锁还在（上一次没跑完）时跳过
	_ = os.WriteFile(ws.State("schedule.lock"), []byte("1"), 0o644)
	if _, err := RunOne(root, false, "codecairn", func(string) {}); err == nil || !strings.Contains(err.Error(), "还没结束") {
		t.Fatal(err)
	}
}

func TestRunOneRejectsNonKB(t *testing.T) {
	if _, err := RunOne(t.TempDir(), false, "codecairn", func(string) {}); err == nil {
		t.Fatal("不是知识库的目录要报错")
	}
}

func TestTargetsFromUserConfig(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	a, b := t.TempDir(), t.TempDir()
	testkit.WriteFile(t, filepath.Join(cfg, "codecairn", "config.yml"),
		"workspaces:\n  - name: work\n    root: "+a+"\n  - name: dup\n    root: "+a+"\nroot: "+b+"\n")
	got := Targets("")
	if len(got) != 2 || got[0].Name != "work" || got[1].Name != "default" {
		t.Fatalf("登记的库按真实路径去重，旧写法的 root 也算：%+v", got)
	}
	if one := Targets(b); len(one) != 1 || one[0].Root != core.RealPath(b) {
		t.Fatalf("%+v", one)
	}
}

// 每小时那次：没有排队的不调模型；和巡检用同一把锁；当天花到上限就不做；不算一次巡检。
func TestDrain(t *testing.T) {
	u := testkit.NewUpstream(t)
	root := testkit.MakeKB(t, t.TempDir(), map[string]string{"svc": u.Local}, map[testkit.PackKey]string{
		{Pack: "demo", ID: "handler"}: "---\ntitle: handler\ntype: ref\nkind: fact\ntriggers: [handler]\nanchors:\n  - repo: svc\n    paths: [app/**]\n    verified: " + u.Head() + "\n---\n`Handle` 的说明\n",
	}, "")
	ws, _ := testkit.Open(t, root)
	calls := 0
	ask := func(string, string, map[string]any, []string) (map[string]any, float64) {
		calls++
		return map[string]any{"verdict": "unverifiable", "quotes": []any{}, "reason": "没找到"}, 0.01
	}
	var out []string
	drain := func() error { return Drain(root, ask, func(s string) { out = append(out, s) }) }
	if err := drain(); err != nil || calls != 0 || len(out) != 0 {
		t.Fatalf("没有排队的：%v %d %v", err, calls, out)
	}
	now := time.Now()
	testkit.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), "---\nstatus: pending\ncreated: "+now.Format(time.RFC3339)+"\n---\n\n- **结论**：处理函数会重试\n  - 目标：`handler`（补充，置信度 high）\n  - 证据：app/handler.go\n")
	_ = os.WriteFile(ws.State("schedule.lock"), []byte("1"), 0o644)
	if err := drain(); err == nil || calls != 0 {
		t.Fatalf("巡检还在跑时跳过：%v %d", err, calls)
	}
	_ = os.Remove(ws.State("schedule.lock"))
	ledger.Append(ws, inbox.TriageLog, map[string]any{"id": "x", "action": "hold", "time": now.UTC().Format(time.RFC3339), "cost_usd": 2.0})
	if err := drain(); err != nil || calls != 0 || !strings.Contains(strings.Join(out, ""), "明天接着处理") {
		t.Fatalf("今天花到上限：%v %d %v", err, calls, out)
	}
	_ = os.Remove(ws.State(inbox.TriageLog))
	if err := drain(); err != nil || calls == 0 {
		t.Fatalf("%v %d", err, calls)
	}
	n := calls
	if err := drain(); err != nil || calls != n || core.IsFile(ws.State("schedule.lock")) || LoadLast(ws) != nil {
		t.Fatalf("处理过的不重复处理：%v %d→%d", err, n, calls)
	}
}
