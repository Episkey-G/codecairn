package triage_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
	"github.com/Episkey-G/codecairn/internal/triage"
)

const rvEntry = `---
title: 网关超时
anchors:
  - repo: svc
    paths: [app/**]
    verified: SHA
---
网关调用后端的超时是 30 秒（` + "`Timeout`" + `）。

重试由调用方负责。
`

// rvFake 按系统提示分派：复核、只看 diff 的独立确认、改句子的独立复核。
type rvFake struct {
	verdict map[string]any
	holds   string
	recheck string
	calls   []string
}

func (f *rvFake) ask(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
	switch {
	case strings.Contains(system, "复核一个知识库条目"):
		f.calls = append(f.calls, "verify")
		if len(repos) != 1 || !strings.Contains(prompt, "核实之后的代码改动") || !strings.Contains(prompt, "60 * time.Second") {
			panic("复核要拿到快照目录和 diff")
		}
		return f.verdict, 0.01
	case strings.Contains(system, "依据的代码改了"):
		f.calls = append(f.calls, "holds")
		return map[string]any{"answer": f.holds, "reason": "x"}, 0.001
	case strings.Contains(system, "独立复核一处知识库条目的改动"):
		f.calls = append(f.calls, "recheck")
		return map[string]any{"answer": f.recheck, "reason": "x"}, 0.001
	}
	panic("unexpected prompt: " + system[:30])
}

// rvSetup 建一个 git 里的知识库，条目核实在 Timeout=30 秒，然后上游把它改成 60 秒并巡检一次。
func rvSetup(t *testing.T) (*core.Workspace, *core.Store, *tk.Upstream, string) {
	u := tk.NewUpstream(t)
	sha := u.Push("app/handler.go", handler, "timeout")
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "gw"}: strings.ReplaceAll(rvEntry, "SHA", sha)}, "")
	tk.WriteFile(t, filepath.Join(root, ".gitignore"), ".state/\n_inbox/\n")
	tk.Sh(t, root, "git", "init", "-q", "-b", "main")
	tk.Sh(t, root, "git", "config", "user.name", "t")
	tk.Sh(t, root, "git", "config", "user.email", "t@example.com")
	tk.Sh(t, root, "git", "add", "-A")
	tk.Sh(t, root, "git", "commit", "-q", "-m", "init")
	u.Push("app/handler.go", strings.ReplaceAll(handler, "30 * time.Second", "60 * time.Second"), "timeout 60")
	ws, st := tk.Open(t, root)
	if _, _, err := fresh.CheckAll(ws, st, true, false, "codecairn"); err != nil {
		t.Fatal(err)
	}
	if s := fresh.LoadStatus(ws).Entries["gw"].Status; s != fresh.Changed {
		t.Fatalf("改了 Timeout 应该是 CHANGED：%s", s)
	}
	return ws, st, u, root
}

func TestReverifyUpdatesOutdatedEntry(t *testing.T) {
	ws, st, u, root := rvSetup(t)
	path := filepath.Join(root, "packs/demo/references/gw.md")
	f := &rvFake{recheck: "new", verdict: map[string]any{"verdict": "outdated", "reason": "常量改成了 60 秒",
		"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 60 * time.Second"}},
		"edits":  []any{map[string]any{"old": "网关调用后端的超时是 30 秒（`Timeout`）。", "new": "网关调用后端的超时是 60 秒（`Timeout`）。"}}}}

	// 预演不写
	tr := triage.New(ws, st, f.ask)
	tr.DryRun = true
	sum, _ := tr.Reverify(nil, nil)
	if sum.Count("update") != 1 || strings.Contains(tk.ReadFile(t, path), "60 秒") {
		t.Fatalf("预演只报告：%+v", sum.Records)
	}

	sum, err := triage.New(ws, st, f.ask).Reverify(nil, nil)
	if err != nil || sum.Count("update") != 1 {
		t.Fatalf("%v %+v", err, sum.Records)
	}
	text := tk.ReadFile(t, path)
	if !strings.Contains(text, "超时是 60 秒") || !strings.Contains(text, "verified: "+u.Head()) || !strings.Contains(text, "verified_by: agent") {
		t.Fatalf("要改正句子并刷新核实点：\n%s", text)
	}
	if !strings.Contains(tk.ReadFile(t, filepath.Join(root, "log.md")), "reverify-update | gw | agent") {
		t.Fatal("要记进 log.md")
	}
	if s := fresh.LoadStatus(ws).Entries["gw"].Status; s != fresh.Fresh {
		t.Fatalf("写完要更新 freshness.json：%s", s)
	}
	commit := sum.Records[0].Commit
	if commit == "" || !strings.Contains(tk.Sh(t, root, "git", "log", "-1", "--format=%s"), "codecairn reverify") {
		t.Fatal("每次写入单独提交")
	}
	if _, err := triage.UndoReverify(ws, commit); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tk.ReadFile(t, path), "超时是 30 秒") {
		t.Fatal("撤回要恢复原文")
	}
}

func TestReverifyGuards(t *testing.T) {
	cases := []struct {
		name    string
		verdict map[string]any
		holds   string
		recheck string
		want    string
	}{
		{"仍成立且独立确认", map[string]any{"verdict": "valid", "reason": "重试不受影响",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "func Retry() int { return 3 }"}}}, "holds", "", "stamp"},
		{"仍成立但独立确认没同意", map[string]any{"verdict": "valid", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "func Retry() int { return 3 }"}}}, "broken", "", "human"},
		{"引用是编的", map[string]any{"verdict": "valid", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 99 * time.Second"}}}, "holds", "", "human"},
		{"原句定位不到", map[string]any{"verdict": "outdated", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 60 * time.Second"}},
			"edits":  []any{map[string]any{"old": "条目里没有这句话。", "new": "y"}}}, "", "new", "human"},
		{"改句子的独立复核没同意", map[string]any{"verdict": "outdated", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 60 * time.Second"}},
			"edits":  []any{map[string]any{"old": "网关调用后端的超时是 30 秒（`Timeout`）。", "new": "60 秒"}}}, "", "unclear", "human"},
		{"判断不了", map[string]any{"verdict": "unclear", "reason": "改动太大", "quotes": []any{}}, "", "", "human"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws, st, _, root := rvSetup(t)
			before := tk.ReadFile(t, filepath.Join(root, "packs/demo/references/gw.md"))
			f := &rvFake{verdict: c.verdict, holds: c.holds, recheck: c.recheck}
			sum, _ := triage.New(ws, st, f.ask).Reverify(nil, nil)
			if len(sum.Records) != 1 || sum.Records[0].Action != c.want {
				t.Fatalf("want %s: %+v", c.want, sum.Records)
			}
			after := tk.ReadFile(t, filepath.Join(root, "packs/demo/references/gw.md"))
			if c.want == "human" && after != before {
				t.Fatal("交给人时条目不能动")
			}
			if c.want == "human" {
				// 代码没再变：下次不重复问
				n := len(f.calls)
				sum, _ = triage.New(ws, st, f.ask).Reverify(nil, nil)
				if len(f.calls) != n || len(sum.Same) != 1 {
					t.Fatalf("代码没再变时不重复复核：%v %+v", f.calls, sum)
				}
			}
		})
	}
}

func TestReverifySkipsDormant(t *testing.T) {
	ws, st, _, _ := rvSetup(t)
	sf := fresh.LoadStatus(ws)
	e := sf.Entries["gw"]
	e.Dormant = true
	sf.Entries["gw"] = e
	if err := writeStatus(ws, sf); err != nil {
		t.Fatal(err)
	}
	f := &rvFake{}
	sum, _ := triage.New(ws, st, f.ask).Reverify(nil, nil)
	if len(f.calls) != 0 || len(sum.Dormant) != 1 {
		t.Fatalf("休眠的不花 token：%v %+v", f.calls, sum)
	}
}

func writeStatus(ws *core.Workspace, sf *fresh.StatusFile) error {
	return index.WriteJSONAtomic(ws.State("freshness.json"), sf)
}
