package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestRemoteKeyAndOwner(t *testing.T) {
	cases := []struct{ url, key, owner string }{
		{"git@github.com:Acme/api.git", "github.com/acme/api", "github.com/acme"},
		{"https://github.com/acme/api", "github.com/acme/api", "github.com/acme"},
		{"https://user:pw@github.com/acme/api.git/", "github.com/acme/api", "github.com/acme"},
		{"ssh://git@git.example.com:2222/team/sub/api.git", "git.example.com/team/sub/api", "git.example.com/team/sub"},
		{"git.example.com:team/api", "git.example.com/team/api", "git.example.com/team"},
		{"https://host/only", "host/only", ""},
		{"/srv/git/api.git", "", ""},
		{"../api", "", ""},
		{"file:///srv/api", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		if k, o := core.RemoteKey(c.url), core.RemoteOwner(c.url); k != c.key || o != c.owner {
			t.Errorf("%q: key %q owner %q, want %q %q", c.url, k, o, c.key, c.owner)
		}
	}
}

// fakeRepo 建一个只有 .git/config 的仓库（不需要 git 命令）。
func fakeRepo(t *testing.T, dir, remote string) string {
	t.Helper()
	cfg := "[core]\n\tbare = false\n"
	if remote != "" {
		cfg += "[remote \"upstream\"]\n\turl = https://mirror.example.com/x/y.git\n[remote \"origin\"]\n\turl = " + remote + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
	}
	tk.WriteFile(t, filepath.Join(dir, ".git", "config"), cfg)
	return core.RealPath(dir)
}

func TestAttributeByRepo(t *testing.T) {
	base := t.TempDir()
	cfgDir := t.TempDir()
	t.Setenv(core.EnvRoot, "")
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	code := filepath.Join(base, "code")
	api := fakeRepo(t, filepath.Join(code, "api"), "git@git.corp.example:platform/api.git")
	newSvc := fakeRepo(t, filepath.Join(code, "billing"), "ssh://git@git.corp.example:2222/platform/billing.git")
	otherTeam := fakeRepo(t, filepath.Join(code, "ml"), "git@git.corp.example:research/ml.git")
	apiClone := fakeRepo(t, filepath.Join(base, "tmp", "api-review"), "https://git.corp.example/platform/api")
	mine := fakeRepo(t, filepath.Join(base, "side", "blog"), "git@github.com:me/blog.git")
	newMine := fakeRepo(t, filepath.Join(base, "side", "notes"), "https://github.com/me/notes.git")
	stranger := fakeRepo(t, filepath.Join(base, "side", "fork"), "https://github.com/someone/lib.git")
	noRemote := fakeRepo(t, filepath.Join(base, "scratch"), "")
	excluded := fakeRepo(t, filepath.Join(base, "Downloads", "x"), "git@git.corp.example:platform/x.git")

	work := tk.MakeKB(t, filepath.Join(base, "kb-work"), map[string]string{"api": api}, nil, "")
	personal := tk.MakeKB(t, filepath.Join(base, "kb-me"), map[string]string{"blog": mine}, nil, "")
	tk.WriteFile(t, filepath.Join(cfgDir, "codecairn", "config.yml"),
		"workspaces:\n  - name: work\n    root: "+work+"\n  - name: me\n    root: "+personal+"\n"+
			"exclude: ["+filepath.Join(base, "Downloads")+"]\nfallback: none\n")
	uc := core.LoadUserConfig()

	cases := []struct{ dir, ws, why string }{
		{filepath.Join(api, "internal", "x"), "work", "repo"}, // 登记过的仓库（子目录也算）
		{apiClone, "work", "repo"},                            // 同一仓库克隆在别处
		{newSvc, "work", "remote"},                            // 同一组织的新仓库
		{mine, "me", "repo"},
		{newMine, "me", "remote"},
		{otherTeam, "", ""}, // 同一主机、不同组织：不猜
		{stranger, "", ""},  // 别人的 GitHub 仓库不会进个人库
		{noRemote, "", ""},
		{excluded, "", ""},
		{filepath.Join(base, "not-a-repo"), "", ""},
	}
	for _, c := range cases {
		_ = os.MkdirAll(c.dir, 0o755)
		a := uc.Attribute(c.dir)
		if a.Ref.Name != c.ws || a.Why != c.why {
			t.Errorf("%s: got %q/%q, want %q/%q", c.dir, a.Ref.Name, a.Why, c.ws, c.why)
		}
	}
	if a := uc.Attribute(stranger); a.RepoTop != stranger || a.Owner != "github.com/someone" {
		t.Errorf("unattributed should still report its repo: %+v", a)
	}
	if got := core.Owners(uc.Workspaces[0]); strings.Join(got, ",") != "git.corp.example/platform" {
		t.Errorf("owners: %v", got)
	}

	// 两个库都认同一个组织：不猜
	tk.WriteFile(t, filepath.Join(cfgDir, "codecairn", "config.yml"),
		"workspaces:\n  - name: work\n    root: "+work+"\n  - name: me\n    root: "+personal+"\n    remotes: [git.corp.example/platform]\nfallback: none\n")
	if a := core.LoadUserConfig().Attribute(newSvc); a.OK() {
		t.Errorf("ambiguous owner should not resolve: %+v", a)
	}
	// 手写的 match 优先于仓库归属；fallback 兜底
	tk.WriteFile(t, filepath.Join(cfgDir, "codecairn", "config.yml"),
		"workspaces:\n  - name: work\n    root: "+work+"\n  - name: me\n    root: "+personal+"\n    match: ["+code+"]\nfallback: work\n")
	uc = core.LoadUserConfig()
	if a := uc.Attribute(api); a.Ref.Name != "me" || a.Why != "match" {
		t.Errorf("match should override: %+v", a)
	}
	if a := uc.Attribute(stranger); a.Ref.Name != "work" || a.Why != "fallback" {
		t.Errorf("fallback: %+v", a)
	}
}

func TestAttributeWorktree(t *testing.T) {
	base := t.TempDir()
	main := fakeRepo(t, filepath.Join(base, "main"), "git@github.com:acme/app.git")
	wt := filepath.Join(base, "wt")
	gitdir := filepath.Join(main, ".git", "worktrees", "wt")
	tk.WriteFile(t, filepath.Join(gitdir, "commondir"), "../..\n")
	tk.WriteFile(t, filepath.Join(wt, ".git"), "gitdir: "+gitdir+"\n")
	if got := core.RemoteURL(core.RepoTop(filepath.Join(wt))); got != "git@github.com:acme/app.git" {
		t.Errorf("worktree remote: %q", got)
	}
}

func TestRegisterRepo(t *testing.T) {
	base := t.TempDir()
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"api": "/elsewhere/api"}, nil, "")
	tk.WriteFile(t, filepath.Join(root, "repos.conf"), "api = /elsewhere/api") // 没有结尾换行
	ws, _ := tk.Open(t, root)
	repo := fakeRepo(t, filepath.Join(base, "code", "api"), "git@github.com:acme/api.git")
	name, added, err := core.RegisterRepo(ws, repo, "github.com/acme")
	if err != nil || !added || name != "acme-api" {
		t.Fatalf("collision name: %q %v %v", name, added, err)
	}
	if again, added, _ := core.RegisterRepo(ws, repo, "github.com/acme"); again != name || added {
		t.Errorf("second register should be a no-op: %q %v", again, added)
	}
	ws2, _ := tk.Open(t, root)
	if core.RealPath(ws2.Repos["acme-api"]) != repo || ws2.Repos["api"] != "/elsewhere/api" {
		t.Errorf("repos.conf after register: %v", ws2.Repos)
	}
}
