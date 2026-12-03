package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/cli"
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
