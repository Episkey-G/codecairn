package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestHistoryShowsEntryChangesWithContent(t *testing.T) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{}, map[tk.PackKey]string{
		{Pack: "demo", ID: "gw"}: "---\ntitle: 网关超时\n---\n网关超时是 10 秒。\n"}, "")
	git := func(args ...string) {
		tk.Sh(t, root, append([]string{"git", "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	}
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "init")
	p := filepath.Join(root, "packs/demo/references/gw.md")
	tk.WriteFile(t, p, strings.Replace(tk.ReadFile(t, p), "10 秒", "30 秒", 1)+"\n## 有出入（待复核）\n\n- 另一种说法\n")
	git("commit", "-qam", "codecairn triage: 改掉旧说法 gw\n\n依据：app/handler.go")
	_ = os.WriteFile(filepath.Join(root, "log.md"), []byte("x\n"), 0o644)
	git("add", "-A")
	git("commit", "-qm", "only the log")

	h := (&Server{Current: root}).Handler()
	for _, url := range []string{"/api/history?id=gw", "/api/history"} {
		var got struct {
			Commits []commitView `json:"commits"`
		}
		get(t, h, url, &got)
		if len(got.Commits) != 2 {
			t.Fatalf("%s: two commits touch the entry, the log-only one is left out: %+v", url, got.Commits)
		}
		c := got.Commits[0]
		if c.Kind != "triage" || c.Undo == "" || c.Body != "依据：app/handler.go" || len(c.Files) != 1 || c.Files[0].Entry != "gw" || c.Files[0].Pack != "demo" {
			t.Fatalf("%s: %+v", url, c)
		}
		var plus, minus bool
		for _, l := range c.Files[0].Lines {
			plus = plus || (l.K == "+" && strings.Contains(l.T, "30 秒"))
			minus = minus || (l.K == "-" && strings.Contains(l.T, "10 秒"))
		}
		if !plus || !minus || !got.Commits[1].Files[0].New {
			t.Fatalf("%s: the diff should show the old and new sentence: %+v", url, c.Files[0].Lines)
		}
	}
}
