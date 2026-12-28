package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

// 每个测试使用独立的本地裸仓库，不访问网络或依赖开发机的 Git 配置。
func syncRepo(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	tk.Sh(t, base, "git", "init", "--bare", "-q", "-b", "published", remote)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), nil, nil, "")
	tk.Sh(t, root, "git", "init", "-q", "-b", "work")
	tk.Sh(t, root, "git", "add", ".")
	tk.Sh(t, root, "git", "commit", "-qm", "initial")
	tk.Sh(t, root, "git", "remote", "add", "team", remote)
	tk.Sh(t, root, "git", "push", "-qu", "team", "work:published")
	return root, remote
}

func TestSyncScheduleOptIn(t *testing.T) {
	root, remote := syncRepo(t)
	cmd := func(args ...string) string {
		t.Helper()
		r := run(root, false, append([]string{"--root", root}, args...)...)
		if r.code != 0 {
			t.Fatalf("%v: %+v", args, r)
		}
		return r.out
	}
	head := func(dir string) string { return tk.Sh(t, dir, "git", "rev-parse", "HEAD") }
	before := head(remote)
	tk.Sh(t, root, "git", "commit", "--allow-empty", "-qm", "local")
	tk.Sh(t, root, "git", "tag", "-a", "private", "-m", "local tag")
	tk.Sh(t, root, "git", "config", "push.followTags", "true")
	tk.WriteFile(t, filepath.Join(root, "draft"), "draft")
	tk.Sh(t, root, "git", "add", "draft")
	if s := cmd("sync", "status"); !strings.Contains(s, "关闭") || !strings.Contains(s, "team/published") || !strings.Contains(s, "1 个") {
		t.Fatal(s)
	}
	cmd("schedule", "run")
	if head(remote) != before {
		t.Fatal("pushed without consent")
	}
	cmd("sync", "on")
	if head(remote) != before {
		t.Fatal("enabling must not push")
	}
	if s := cmd("schedule", "run"); !strings.Contains(s, "team/published") || head(remote) != head(root) {
		t.Fatal(s)
	}
	if s := tk.Sh(t, root, "git", "diff", "--cached", "--name-only"); s != "draft" {
		t.Fatal(s)
	}
	if s := tk.Sh(t, remote, "git", "tag"); s != "" {
		t.Fatal(s)
	}
	// 即使定时器面向所有登记的库，显式 --root 也应能独立查看这个库。
	tk.WriteFile(t, filepath.Join(os.Getenv("XDG_STATE_HOME"), "codecairn", "schedule.json"), `{"scheduler":"launchd","at":"09:00"}`)
	if s := cmd("schedule", "status"); !strings.Contains(s, "team/published") {
		t.Fatal(s)
	}
	tk.Sh(t, root, "git", "commit", "--allow-empty", "-qm", "manual")
	cmd("sync", "now")
	if head(remote) != head(root) {
		t.Fatal("manual sync failed")
	}
	cmd("sync", "off")
	cmd("sync", "off")
	before = head(remote)
	tk.Sh(t, root, "git", "commit", "--allow-empty", "-qm", "later")
	cmd("schedule", "run")
	if head(remote) != before {
		t.Fatal("pushed after disabling")
	}
}

func TestSyncRejectsChangedTargetAndDivergence(t *testing.T) {
	root, remote := syncRepo(t)
	call := func(want int, args ...string) {
		t.Helper()
		r := run(root, false, append([]string{"--root", root}, args...)...)
		if r.code != want {
			t.Fatalf("%v: %+v", args, r)
		}
	}
	call(2, "sync", "now")
	call(2, "sync", "on", "extra")
	call(0, "sync", "on")
	tk.Sh(t, root, "git", "checkout", "-qb", "other", "--track", "team/published")
	call(2, "sync", "now")
	tk.Sh(t, root, "git", "checkout", "-q", "work")
	tk.Sh(t, root, "git", "remote", "set-url", "--push", "team", remote+"/")
	call(2, "sync", "now")
	tk.Sh(t, root, "git", "remote", "set-url", "--push", "team", remote)
	peer := t.TempDir()
	tk.Sh(t, peer, "git", "clone", "-q", remote, ".")
	tk.Sh(t, peer, "git", "commit", "--allow-empty", "-qm", "peer")
	tk.Sh(t, peer, "git", "push")
	tk.Sh(t, root, "git", "commit", "--allow-empty", "-qm", "local")
	orig := fresh.Notify
	defer func() { fresh.Notify = orig }()
	notified := false
	fresh.Notify = func(title, msg string, ws *core.Workspace, view string) { notified = true }
	call(1, "schedule", "run")
	if !notified || tk.Sh(t, remote, "git", "rev-parse", "HEAD") != tk.Sh(t, peer, "git", "rev-parse", "HEAD") {
		t.Fatal("remote overwritten or no warning")
	}
	tk.Sh(t, root, "git", "branch", "--unset-upstream")
	call(2, "sync", "on")
	call(0, "sync", "off")
}

func TestSyncSkipsLintErrors(t *testing.T) {
	root, remote := syncRepo(t)
	orig := fresh.Notify
	defer func() { fresh.Notify = orig }()
	fresh.Notify = func(string, string, *core.Workspace, string) {}
	before := tk.Sh(t, remote, "git", "rev-parse", "HEAD")
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/bad.md"), "---\ntitle: broken\ntype: ref\nkind: fact\ntriggers: [abc]\nanchors:\n  - repo: missing\n    paths: [x]\n---\n")
	tk.Sh(t, root, "git", "add", "packs")
	tk.Sh(t, root, "git", "commit", "-qm", "broken")
	if r := run(root, false, "--root", root, "sync", "on"); r.code != 0 {
		t.Fatal(r)
	}
	r := run(root, false, "--root", root, "schedule", "run")
	if !strings.Contains(r.out, "同步跳过") || before != tk.Sh(t, remote, "git", "rev-parse", "HEAD") {
		t.Fatalf("%+v", r)
	}
}
