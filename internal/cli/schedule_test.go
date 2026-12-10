package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/claim"
	"github.com/Episkey-G/codecairn/internal/cli"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/schedule"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestScheduleNeedsRegisteredKB(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(cliEnvRoot, "")
	r := run(t.TempDir(), false, "schedule", "install")
	if r.code != 2 || !strings.Contains(r.errOut, "还没有登记知识库") {
		t.Fatalf("%+v", r)
	}
	r = run(t.TempDir(), false, "schedule", "bogus")
	if r.code != 2 || !strings.Contains(r.errOut, "不认识的 schedule 子命令") {
		t.Fatalf("%+v", r)
	}
}

func TestScheduleStatusWithoutInstall(t *testing.T) {
	home := t.TempDir()
	orig := cli.Sys
	cli.Sys = func() *schedule.Sys {
		return &schedule.Sys{GOOS: "linux", Home: home, Run: func(string, string, ...string) (string, error) { return "no crontab", errNo }}
	}
	defer func() { cli.Sys = orig }()
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := run(home, false, "schedule", "status")
	if r.code != 0 || !strings.Contains(r.out, "没有安装定时巡检") || !strings.Contains(r.out, "还没有登记知识库") {
		t.Fatalf("%+v", r)
	}
}

// 每天的 schedule run 先认领没归属的仓库：文档说“每天自动认领”，之前只有 install 和 claim --auto 才做
func TestScheduleRunClaimsUnclaimedRepos(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv(cliEnvRoot, "")
	orig := cli.Sys
	cli.Sys = func() *schedule.Sys {
		return &schedule.Sys{GOOS: "linux", Home: home, Run: func(string, string, ...string) (string, error) { return "no crontab", errNo }}
	}
	defer func() { cli.Sys = orig }()
	work := filepath.Join(home, "codecairn")
	tk.MakeKB(t, work, map[string]string{}, nil, "skill_dirs: []\n")
	tk.WriteFile(t, filepath.Join(home, ".config/codecairn/config.yml"), "workspaces:\n  - name: work\n    root: "+work+"\n    remotes: [git.corp.example/acme]\nfallback: none\n")
	side := filepath.Join(home, "side-projects", "notes-app")
	_ = os.MkdirAll(side, 0o755)
	tk.Sh(t, side, "git", "init", "-q")
	tk.Sh(t, side, "git", "remote", "add", "origin", "git@github.com:someone/notes-app.git")
	side = core.RealPath(side)
	claim.Log(core.LoadUserConfig().Attribute(side), "s-1", side, "/t/s-1.jsonl")

	// --catch-up 且没有安装记录：认领完就跳过巡检，测试不碰网络
	r := run(home, false, "schedule", "run", "--catch-up")
	if r.code != 0 || !strings.Contains(r.out, "claim：") || !strings.Contains(r.out, "没有安装记录") {
		t.Fatalf("%+v", r)
	}
	if !core.IsFile(filepath.Join(home, "codecairn-someone", "repos.conf")) {
		t.Fatal("a KB for the new org should have been created by the daily run")
	}
}

func TestLintExitCode(t *testing.T) {
	root := tk.MakeKB(t, t.TempDir(), nil, map[tk.PackKey]string{
		{Pack: "demo", ID: "a"}: "---\ntitle: a\ntype: ref\nkind: fact\ntriggers: [a]\nanchors:\n  - repo: nosuch\n    paths: [x]\n---\n",
	}, "")
	r := run(root, false, "--root", root, "lint")
	if r.code != 1 || !strings.Contains(r.out, "仓库 nosuch 没在仓库登记里") {
		t.Fatalf("%+v", r)
	}
}

const cliEnvRoot = "CODECAIRN_ROOT"

var errNo = errFake("exit 1")

type errFake string

func (e errFake) Error() string { return string(e) }
