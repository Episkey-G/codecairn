package claim_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/claim"
	"github.com/Episkey-G/codecairn/internal/core"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func repo(t *testing.T, dir, remote string) string {
	t.Helper()
	_ = os.MkdirAll(dir, 0o755)
	tk.Sh(t, dir, "git", "init", "-q")
	tk.Sh(t, dir, "git", "remote", "add", "origin", remote)
	return core.RealPath(dir)
}

func TestAutoCreatesAKnowledgeBasePerNewOrg(t *testing.T) {
	// 家目录是个链接（像 macOS 的 /var → /private/var）：写进配置的路径照样要写成 ~/…
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(t.TempDir(), home); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	work := filepath.Join(home, "codecairn")
	tk.MakeKB(t, work, map[string]string{}, nil, "skill_dirs: []\n")
	tk.WriteFile(t, filepath.Join(home, ".config/codecairn/config.yml"), "# 我的配置\nworkspaces:\n  - name: work\n    root: "+work+"\n    remotes: [git.corp.example/acme]\nfallback: none\n")

	side := repo(t, filepath.Join(home, "side-projects", "notes-app"), "git@github.com:someone/notes-app.git")
	corp := repo(t, filepath.Join(home, "corp", "billing"), "git@git.corp.example:acme/billing.git")
	local := repo(t, filepath.Join(home, "scratch"), "/tmp/nowhere")
	uc := core.LoadUserConfig()
	for _, r := range []string{side, corp, local} {
		a := uc.Attribute(r)
		if r == corp {
			if !a.OK() {
				t.Fatal("the corp repo should already be attributed by its org")
			}
			continue
		}
		claim.Log(a, "s-"+filepath.Base(r), r, "/t/"+filepath.Base(r)+".jsonl")
	}
	msgs := claim.Auto(uc)
	if len(msgs) != 2 || !strings.Contains(msgs[0], "github.com/someone") {
		t.Fatalf("one new KB, one claim expected: %v", msgs)
	}
	kb := filepath.Join(home, "codecairn-someone")
	if !core.IsFile(filepath.Join(kb, "packs/notes-app/SKILL.md")) {
		t.Fatal("new KB should have a pack named after the project")
	}
	if !strings.Contains(tk.ReadFile(t, filepath.Join(kb, "repos.conf")), "notes-app") ||
		!strings.Contains(tk.ReadFile(t, filepath.Join(kb, ".state/capture.jsonl")), "s-notes-app") {
		t.Fatal("repo should be registered and its sessions moved")
	}
	cfg := tk.ReadFile(t, filepath.Join(home, ".config/codecairn/config.yml"))
	if !strings.Contains(cfg, "# 我的配置") || !strings.Contains(cfg, "root: ~/codecairn-someone") || !strings.Contains(cfg, "github.com/someone") {
		t.Fatalf("user config should keep comments and gain the new KB:\n%s", cfg)
	}
	uc = core.LoadUserConfig()
	if a := uc.Attribute(side); !a.OK() || a.Ref.Name != "someone" {
		t.Fatalf("the repo should now resolve to the new KB: %+v", a)
	}
	if ws, err := core.NewWorkspace(kb, nil); err != nil || ws.PackNaming("notes-app").Prefix == "" {
		t.Fatalf("new pack should get a naming prefix: %v", err)
	}
	if out := tk.Sh(t, kb, "git", "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Errorf("new KB should be committed: %s", out)
	}
	if p := claim.Pending(uc); len(p) != 1 || p[0].Path != local {
		t.Errorf("only the repo without a remote should stay unclaimed: %+v", p)
	}
	// 同一组织的第二个仓库：归进同一个库，不再新建
	other := repo(t, filepath.Join(home, "side-projects", "blog"), "https://github.com/someone/blog")
	if a := uc.Attribute(other); !a.OK() || a.Ref.Name != "someone" {
		t.Fatalf("same org should resolve without asking: %+v", a)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	tk.WriteFile(t, filepath.Join(home, ".config/codecairn/config.yml"), cfg+"auto_kb: off\n")
	if uc := core.LoadUserConfig(); uc.AutoKB {
		t.Error("auto_kb: off should turn it off")
	}
}
