package scaffold_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/scaffold"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestInitThenNewThenCheck(t *testing.T) {
	u := tk.NewUpstream(t)
	dir := filepath.Join(t.TempDir(), "kb")
	made, err := scaffold.Init(dir, "payments")
	if err != nil || len(made) != 5 {
		t.Fatalf("%v %v", err, made)
	}
	if _, err := scaffold.Init(dir, "payments"); err == nil {
		t.Fatal("second init should refuse")
	}
	tk.WriteFile(t, filepath.Join(dir, "repos.conf"), "svc = "+u.Local+"\n")
	ws, st := tk.Open(t, dir)
	p, notes, err := scaffold.New(ws, scaffold.NewOptions{Pack: "payments", ID: "refund-idempotency", Kind: "pitfall",
		Title: "退款必须幂等", Repo: "svc", Paths: []string{"app/handler.go"}, Today: "2026-12-02"})
	if err != nil {
		t.Fatal(err)
	}
	text := tk.ReadFile(t, p)
	for _, want := range []string{"type: ref", "kind: pitfall", "status: draft", "verified: " + u.Head(), "## 不变量", "> **速览**"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if len(notes) == 0 {
		t.Error("should print next steps")
	}
	// 生成的条目是合法的：能建索引、能检查新鲜度
	if _, err := index.WriteIndexes(st); err != nil {
		t.Fatal(err)
	}
	e, err := st.Find("refund-idempotency")
	if err != nil {
		t.Fatal(err)
	}
	if s := fresh.CheckEntry(ws, e, false, nil).Status(); s != fresh.Fresh {
		t.Fatalf("new entry should be FRESH, got %s", s)
	}
	if skill := tk.ReadFile(t, filepath.Join(dir, "packs/payments/SKILL.md")); !strings.Contains(skill, "## 坑和不变量") {
		t.Fatal(skill)
	}
	if gi := tk.ReadFile(t, filepath.Join(dir, ".gitignore")); !strings.Contains(gi, ".state/") {
		t.Fatal(gi)
	}
}

func TestNewValidation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kb")
	if _, err := scaffold.Init(dir, ""); err != nil {
		t.Fatal(err)
	}
	ws, _ := tk.Open(t, dir)
	cases := []scaffold.NewOptions{
		{Pack: "main", ID: "x", Kind: "nope"},
		{Pack: "Main", ID: "x", Kind: "op"},
		{Pack: "missing", ID: "x", Kind: "op"},
		{Pack: "main", ID: "x", Kind: "op", Repo: "ghost"},
	}
	for _, c := range cases {
		if _, _, err := scaffold.New(ws, c); err == nil {
			t.Errorf("should fail: %+v", c)
		}
	}
	p, notes, err := scaffold.New(ws, scaffold.NewOptions{Pack: "main", ID: "no-anchor", Kind: "troubleshoot"})
	if err != nil || !strings.Contains(tk.ReadFile(t, p), "symptoms: []") || !strings.Contains(strings.Join(notes, ""), "没有锚定") {
		t.Fatalf("%v %v", err, notes)
	}
	if _, _, err := scaffold.New(ws, scaffold.NewOptions{Pack: "main", ID: "no-anchor", Kind: "op"}); err == nil {
		t.Fatal("duplicate id should fail")
	}
	_ = os.Remove(p)
	_ = core.Display(p)
}

func TestNewFollowsNaming(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kb")
	if _, err := scaffold.Init(dir, ""); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, core.ConfigName)
	tk.WriteFile(t, cfg, tk.ReadFile(t, cfg)+"\nnaming:\n  packs:\n    main:\n      prefix: mn\n")
	ws, _ := tk.Open(t, dir)
	if _, _, err := scaffold.New(ws, scaffold.NewOptions{Pack: "main", ID: "flow-refund", Kind: "flow"}); err == nil || !strings.Contains(err.Error(), "mn-") {
		t.Fatalf("不合规范的 id 要拦下：%v", err)
	}
	p, notes, err := scaffold.New(ws, scaffold.NewOptions{Pack: "main", ID: "flow-refund", Kind: "flow", Force: true})
	if err != nil || !strings.Contains(strings.Join(notes, ""), "命名") {
		t.Fatalf("--force 照样建，但要提醒：%v %v", err, notes)
	}
	_ = os.Remove(p)
	p, _, err = scaffold.New(ws, scaffold.NewOptions{Pack: "main", ID: "mn-refund", Kind: "flow", Name: "退款链路"})
	if err != nil || !strings.Contains(tk.ReadFile(t, p), "name: 退款链路\n") {
		t.Fatalf("%v", err)
	}
}

// 触发词、标题里有 {}、“: ”、# 这类字符时，生成的 frontmatter 也要能读回原样（triage 自动建条目时写坏过整条）。
func TestNewQuotesSpecialFrontmatter(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kb")
	if _, err := scaffold.Init(dir, "gw"); err != nil {
		t.Fatal(err)
	}
	ws, st := tk.Open(t, dir)
	trig := []string{"Resource URN", "ucs:{type}:{area}", "a, b", "#23", "RetCode: 170"}
	if _, _, err := scaffold.New(ws, scaffold.NewOptions{Pack: "gw", ID: "urn", Kind: "fact", Title: "URN 格式: ucs:{type}", Triggers: trig, Today: "2026-12-10"}); err != nil {
		t.Fatal(err)
	}
	e, err := st.Find("urn")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Triggers(); strings.Join(got, "|") != strings.Join(trig, "|") {
		t.Fatalf("triggers: %q", got)
	}
	if e.Title() != "URN 格式: ucs:{type}" {
		t.Fatalf("title: %q", e.Title())
	}
}
