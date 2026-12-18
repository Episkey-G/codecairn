package cli_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestKnowledgeSearchAndRead(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	u, root := setup(t, "")
	src := filepath.Join(root, "packs/demo/references/e.md")
	write := func(term string) {
		body := "## 发票处理\n- " + term + "：invoice_queue 每天 10 点启动。\n\n## 另一个话题\n后续内容不该加载。\n"
		tk.WriteFile(t, src, strings.Replace(entry, "正文", body, 1))
	}
	write("发票")
	mem := func(cwd string, args ...string) result {
		return run(cwd, false, append([]string{"--root", root, "memory"}, args...)...)
	}
	for _, q := range []string{"发票", "invoice_queue"} {
		r := mem(u.Local, "search", q)
		if r.code != 0 || !strings.Contains(r.out, "e.md") || !strings.Contains(r.out, "10 点") || strings.Contains(r.out, "后续内容") {
			t.Fatal(r)
		}
	}
	if r := mem(t.TempDir(), "search", "invoice_queue"); r.code != 0 || strings.Contains(r.out, "10 点") {
		t.Fatal(r)
	}
	line := strings.Count(strings.Split(tk.ReadFile(t, src), "## 发票处理")[0], "\n") + 2
	r := mem(u.Local, "read", "e", strconv.Itoa(line))
	if r.code != 0 || !strings.Contains(r.out, "10 点") || strings.Contains(r.out, "后续内容") {
		t.Fatal(r)
	}
	for _, args := range [][]string{{"read", "../e"}, {"read", "e", "-1"}, {"read", "e", "999"}, {"search", " "}} {
		if r := mem(u.Local, args...); r.code == 0 {
			t.Fatal(args, r)
		}
	}
	db := filepath.Join(root, ".state", "index.sqlite")
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	if r := mem(u.Local, "search", "invoice_queue"); !strings.Contains(r.out, "10 点") {
		t.Fatal("rebuild", r)
	}
	write("酒店")
	if r := mem(u.Local, "search", "酒店"); !strings.Contains(r.out, "10 点") {
		t.Fatal("changed", r)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if r := mem(u.Local, "search", "酒店"); r.code != 0 || strings.Contains(r.out, "10 点") {
		t.Fatal("deleted", r)
	}
}

func TestScopedSessionSearchAndHandoff(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	u, root := setup(t, "")
	other := t.TempDir()
	write := func(q string) {
		var rows []string
		for _, r := range []struct{ cwd, id, q string }{{u.Local, "cur", q}, {other, "other", "发票归档 private-other"}} {
			b, _ := json.Marshal(map[string]any{"cwd": r.cwd, "session_id": r.id, "event": "prompt", "time": "2026-12-02T00:01:00Z", "q": r.q, "ids": []string{"e"}})
			rows = append(rows, string(b))
		}
		tk.WriteFile(t, filepath.Join(root, ".state", "route-log.jsonl"), strings.Join(rows, "\n")+"\n")
	}
	mem := func(cwd string, args ...string) result {
		return run(cwd, false, append([]string{"--root", root, "memory"}, args...)...)
	}
	write("发票归档任务检查 password=fixture")
	r := mem(u.Local, "history", "发票")
	if r.code != 0 || !strings.Contains(r.out, "发票归档任务") || strings.Contains(r.out, "private-other") || strings.Contains(r.out, "fixture") {
		t.Fatal(r)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, ".state", "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM history").Scan(&n); err != nil || n != 1 {
		t.Fatal("indexed unrelated directory", n, err)
	}
	if x := mem(u.Local, "handoff", "--dry-run", "note"); x.code == 0 {
		t.Fatal("ignored unsupported flag")
	}
	if r := mem(u.Local, "handoff", "已定位，下一步确认归档时间"); r.code != 0 {
		t.Fatal(r)
	}
	if r := mem(u.Local, "resume"); r.code != 0 || !strings.Contains(r.out, "下一步确认") || !strings.Contains(r.out, "发票归档任务") {
		t.Fatal(r)
	}
	if r := mem(other, "resume"); strings.Contains(r.out, "下一步确认") || strings.Contains(r.out, "发票归档任务") {
		t.Fatal(r)
	}
	write("更正后的问题")
	if r := mem(u.Local, "history", "发票"); r.code != 0 || strings.Contains(r.out, "发票归档任务") {
		t.Fatal(r)
	}
	if r := mem(u.Local, "handoff", "--clear"); r.code != 0 {
		t.Fatal(r)
	}
	tk.WriteFile(t, filepath.Join(root, "codecairn.yml"), "route:\n  log_prompts: off\n")
	if r := mem(u.Local, "resume"); r.code != 0 || strings.Contains(r.out, "下一步确认") || strings.Contains(r.out, "更正后的问题") {
		t.Fatal(r)
	}
}

func TestAuxiliaryIndexRecovery(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	u, root := setup(t, "")
	src := filepath.Join(root, "packs/demo/references/e.md")
	write := func(term string) {
		tk.WriteFile(t, src, strings.Replace(entry, "正文", "## 发票\n"+term+" queue worker", 1))
	}
	write("before_name")
	cmd := func(args ...string) result { return run(u.Local, false, append([]string{"--root", root}, args...)...) }
	if x := cmd("index"); x.code != 0 {
		t.Fatal(x)
	}
	db := filepath.Join(root, ".state", "index.sqlite")
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	if x := cmd("memory", "history", "wait"); x.code != 0 {
		t.Fatal(x)
	}
	if x := cmd("memory", "search", "before_name"); x.code != 0 || !strings.Contains(x.out, "worker") {
		t.Fatal(x)
	}
	if err := os.Rename(db, db+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(db, 0700); err != nil {
		t.Fatal(err)
	}
	tk.WriteFile(t, src, strings.Replace(tk.ReadFile(t, src), "title: 签名", "title: 签名\ntriggers: [new-trigger-value]", 1))
	if x := cmd("find", "new-trigger-value"); x.code != 0 || !strings.Contains(x.out, "references/e.md") {
		t.Fatal("SQLite blocked primary route", x)
	}
}

func TestLargeSkillHasBoundedDirectoryAndSearchableTail(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	docs := map[tk.PackKey]string{}
	for i := 0; i < 225; i++ {
		id := "job-" + strconv.Itoa(1000+i)
		docs[tk.PackKey{Pack: "demo", ID: id}] = "---\nname: " + id + "\ntitle: " + id + "\ntype: ref\nkind: fact\nstatus: draft\ntriggers: [delivery" + strconv.Itoa(i) + "]\n---\n## Steps\nRoutine work.\n"
	}
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil, docs, "")
	if x := run(root, false, "--root", root, "index"); x.code != 0 {
		t.Fatal(x)
	}
	text := tk.ReadFile(t, filepath.Join(root, "packs/demo/SKILL.md"))
	if strings.Count(text, "\n") > 200 || len(text) > 25000 || !strings.Contains(text, "memory search") {
		t.Fatal("oversize or no search hint", len(text))
	}
	if x := run(root, false, "--root", root, "memory", "search", "delivery224"); x.code != 0 || !strings.Contains(x.out, "job-1224") {
		t.Fatal(x)
	}
}
