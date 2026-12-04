package fresh_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestRelevantRepos(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	a, b, other := filepath.Join(proj, "a"), filepath.Join(proj, "b"), filepath.Join(base, "other")
	for _, d := range []string{a, b, other} {
		_ = os.MkdirAll(d, 0o755)
	}
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"a": a, "b": b, "other": other, "@proj": proj}, nil, "")
	ws, _ := tk.Open(t, root)
	cases := map[string]string{
		filepath.Join(a, "sub"): "a,b", // 在项目根下：同一项目的仓库都算
		proj:                    "a,b",
		other:                   "other",
		base:                    "a,b,other", // 仓库都在 cwd 下
		t.TempDir():             "",
	}
	for cwd, want := range cases {
		if got := strings.Join(fresh.RelevantRepos(ws, cwd), ","); got != want {
			t.Errorf("%s: got %q want %q", cwd, got, want)
		}
	}
}

func TestSessionCheckFetchesOnceAndMerges(t *testing.T) {
	u := tk.NewUpstream(t)
	sha := u.Head()
	ws, st := kb(t, u, map[tk.PackKey]string{
		{Pack: "demo", ID: "h"}: strings.ReplaceAll(newStyle, "SHA", sha) + "`Handle`\n",
	})
	// 每日巡检留下的旧结果里还有别的条目：会话巡检只合并，不整份替换
	_ = os.MkdirAll(ws.StateDir(), 0o755)
	_ = os.WriteFile(ws.State("freshness.json"), []byte(`{"entries":{"other":{"status":"FRESH"}}}`), 0o644)

	u.Write("app/handler.go", "package app\n\nfunc Handle() {}\n")
	u.Commit("upstream change") // 本地还没 fetch

	now := time.Now()
	res, err := fresh.SessionCheck(ws, st, u.Local, 30, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 1 || strings.Join(res.Fetched, ",") != "svc" || len(res.Skipped) != 0 {
		t.Fatalf("%+v", res)
	}
	sf := fresh.LoadStatus(ws)
	if sf.Entries["h"].Status != fresh.Changed {
		t.Fatalf("会话巡检要先 fetch 再判断：%+v", sf.Entries["h"])
	}
	if _, ok := sf.Entries["other"]; !ok {
		t.Fatal("别的条目的结果不能丢")
	}
	if core.IsFile(ws.State("session-check.lock")) {
		t.Fatal("跑完要释放锁")
	}

	// 30 分钟内再开一个会话：不再 fetch
	res, _ = fresh.SessionCheck(ws, st, u.Local, 30, now.Add(10*time.Minute))
	if len(res.Fetched) != 0 || strings.Join(res.Skipped, ",") != "svc" {
		t.Fatalf("%+v", res)
	}
	// 过了 30 分钟：再拉
	res, _ = fresh.SessionCheck(ws, st, u.Local, 30, now.Add(31*time.Minute))
	if strings.Join(res.Fetched, ",") != "svc" {
		t.Fatalf("%+v", res)
	}
}

func TestSessionCheckSkips(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "h"}: strings.ReplaceAll(newStyle, "SHA", u.Head())})
	now := time.Now()
	if res, _ := fresh.SessionCheck(ws, st, u.Local, 0, now); !strings.Contains(res.String(), "关闭") {
		t.Fatal(res)
	}
	if res, _ := fresh.SessionCheck(ws, st, t.TempDir(), 30, now); !strings.Contains(res.Reason, "无关") {
		t.Fatal(res)
	}
	_ = os.MkdirAll(ws.StateDir(), 0o755)
	_ = os.WriteFile(ws.State("schedule.lock"), []byte("1"), 0o644)
	if res, _ := fresh.SessionCheck(ws, st, u.Local, 30, now); !strings.Contains(res.Reason, "每日巡检") {
		t.Fatal(res)
	}
	_ = os.Remove(ws.State("schedule.lock"))
	_ = os.WriteFile(ws.State("session-check.lock"), []byte("1"), 0o644)
	if res, _ := fresh.SessionCheck(ws, st, u.Local, 30, now); !strings.Contains(res.Reason, "另一个会话") {
		t.Fatal(res)
	}
	// 锁超过 10 分钟当作崩了，接管
	if res, _ := fresh.SessionCheck(ws, st, u.Local, 30, now.Add(11*time.Minute)); res.Reason != "" {
		t.Fatal(res)
	}
}

func TestCheckAllRecordsFetches(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "h"}: strings.ReplaceAll(newStyle, "SHA", u.Head())})
	if _, _, err := fresh.CheckAll(ws, st, true, false, "codecairn"); err != nil {
		t.Fatal(err)
	}
	res, _ := fresh.SessionCheck(ws, st, u.Local, 30, time.Now())
	if len(res.Fetched) != 0 || len(res.Skipped) != 1 {
		t.Fatalf("每日巡检刚拉过，会话巡检不用再拉：%+v", res)
	}
}

func TestUnverifiableAging(t *testing.T) {
	u := tk.NewUpstream(t)
	old := "---\ntitle: 生产现状\ntype: ref\nkind: fact\nverified_at: 2020-01-01\nunverifiable: [线上开了灰度]\n---\n"
	recent := strings.Replace(old, "2020-01-01", time.Now().Format("2006-01-02"), 1)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "old"}: old, {Pack: "demo", ID: "new"}: recent})
	report, _, err := fresh.CheckAll(ws, st, false, false, "codecairn")
	if err != nil {
		t.Fatal(err)
	}
	if head := strings.SplitN(report, "\n", 2)[0]; !strings.HasSuffix(head, "超过 180 天没复核：old") {
		t.Fatal(report)
	}
	sf := fresh.LoadStatus(ws)
	o, n := sf.Entries["old"], sf.Entries["new"]
	if fresh.UnverifiableAge(&o, time.Now()) < 180 || fresh.UnverifiableAge(&n, time.Now()) != 0 {
		t.Fatalf("%+v %+v", o, n)
	}
	if one := fresh.FormatOne(fresh.CheckEntry(ws, find(t, st, "old"), false, nil)); !strings.Contains(one, "天没复核") {
		t.Fatal(one)
	}
}
