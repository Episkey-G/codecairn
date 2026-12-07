package lint

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/testkit"
)

const good = `
---
title: 好条目
kind: pitfall
type: ref
status: verified
triggers: [签名]
anchors:
  - repo: svc
    paths: [app/**]
    verified: abc123
supersedes: [old-one]
---
> **速览**：见 [另一条](other.md)。
`

func TestCleanKBHasNoFindings(t *testing.T) {
	root := testkit.MakeKB(t, t.TempDir(), map[string]string{"svc": "/tmp/svc"}, map[testkit.PackKey]string{
		{Pack: "demo", ID: "good"}:    good,
		{Pack: "demo", ID: "other"}:   "---\ntitle: 另一条\ntype: ref\nkind: fact\ntriggers: [x]\n---\n正文\n",
		{Pack: "demo", ID: "old-one"}: "---\ntitle: 旧的\ntype: ref\nkind: fact\nstatus: superseded\ntriggers: [y]\n---\n",
	}, "")
	ws, store := testkit.Open(t, root)
	if _, err := index.WriteIndexes(store); err != nil {
		t.Fatal(err)
	}
	fs, err := Run(ws, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 0 {
		t.Fatalf("干净的知识库不该有问题：%v", fs)
	}
	if !strings.Contains(Summary(fs), "没有问题") {
		t.Fatal(Summary(fs))
	}
}

func TestFindsStructuralProblems(t *testing.T) {
	root := testkit.MakeKB(t, t.TempDir(), map[string]string{"svc": "/tmp/svc"}, map[testkit.PackKey]string{
		{Pack: "demo", ID: "good"}:   strings.Replace(good, "repo: svc", "repo: nosuch", 1),
		{Pack: "demo", ID: "orphan"}: "---\ntitle: 孤儿\n---\n```\n[不算](missing-in-fence.md)\n```\n",
		{Pack: "b", ID: "orphan"}:    "---\ntitle: 重复\ntriggers: [z]\n---\n",
	}, "", "demo", "b")
	ws, store := testkit.Open(t, root)
	fs, err := Run(ws, store)
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for _, f := range fs {
		all += f.String() + "\n"
	}
	for _, want := range []string{
		"错误 orphan：id 在 b、demo 几个包里重复",
		"错误 demo/good：anchors 里的仓库 nosuch 没在仓库登记里",
		"错误 demo/good：链接 other.md 指向的文件不存在",
		"提醒 demo/good：supersedes 里的 old-one 不存在",
		"提醒 demo/orphan：没有 triggers、symptoms，也没有 anchors.paths",
		"提醒 demo/orphan：type: \"\"、kind: \"\" 落不进",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("缺少 %q，实际：\n%s", want, all)
		}
	}
	// 目录对不上的 SKILL.md 自动重写了，不再要人跑 index
	if strings.Contains(all, "目录和条目对不上") {
		t.Error("lint 前应自动重写 SKILL.md 目录")
	}
	if stale, _ := index.Stale(store, "demo"); stale {
		t.Error("demo/SKILL.md 应已重写")
	}
	if strings.Contains(all, "missing-in-fence") {
		t.Error("代码块里的链接不该检查")
	}
	if Errors(fs) != 3 {
		t.Errorf("错误数 %d，实际：\n%s", Errors(fs), all)
	}
	if fs[0].Level != Error {
		t.Error("错误要排在提醒前面")
	}
}

func TestPackWithoutSkill(t *testing.T) {
	root := testkit.MakeKB(t, t.TempDir(), nil, nil, "")
	testkit.WriteFile(t, filepath.Join(root, "packs", "loose", "references", "a.md"), "---\ntitle: a\ntriggers: [a]\n---\n")
	ws, store := testkit.Open(t, root)
	fs, _ := Run(ws, store)
	if len(fs) == 0 || fs[0].Where != "loose" || !strings.Contains(fs[0].Msg, "没有 SKILL.md") {
		t.Fatalf("%v", fs)
	}
	_ = core.ConfigName
}

func TestNamingAndAliases(t *testing.T) {
	cfg := "naming:\n  packs:\n    demo:\n      prefix: dm\n"
	root := testkit.MakeKB(t, t.TempDir(), nil, map[testkit.PackKey]string{
		{Pack: "demo", ID: "dm-good"}:  "---\nname: 好\ntitle: 好\ntype: ref\nkind: fact\ntriggers: [x]\naliases: [old-a, dm-other]\n---\n",
		{Pack: "demo", ID: "dm-other"}: "---\nname: 另\ntitle: 另\ntype: ref\nkind: fact\ntriggers: [y]\naliases: [old-a]\n---\n",
		{Pack: "demo", ID: "messy"}:    "---\ntitle: 乱\ntype: ref\nkind: fact\ntriggers: [z]\n---\n",
	}, cfg)
	ws, store := testkit.Open(t, root)
	if _, err := index.WriteIndexes(store); err != nil {
		t.Fatal(err)
	}
	fs, err := Run(ws, store)
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for _, f := range fs {
		all += f.String() + "\n"
	}
	for _, want := range []string{"错误 old-a：旧名 old-a 被", "错误 demo/dm-good：aliases 里的旧名 dm-other 和", "提醒 demo/messy：命名：id 要以本包的前缀 dm- 开头", "提醒 demo/messy：没有 name"} {
		if !strings.Contains(all, want) {
			t.Fatalf("缺少 %q：\n%s", want, all)
		}
	}
}

func TestOverlappingAnchors(t *testing.T) {
	mk := func(title, trig, paths, body string) string {
		return "---\ntitle: " + title + "\ntype: ref\nkind: pitfall\nstatus: verified\ntriggers: [" + trig + "]\nanchors:\n  - repo: svc\n    paths: [" + paths + "]\n    verified: abc\n---\n" + body + "\n"
	}
	root := testkit.MakeKB(t, t.TempDir(), map[string]string{"svc": "/tmp/svc"}, map[testkit.PackKey]string{
		{Pack: "demo", ID: "sig-a"}:   mk("签名一", "签名校验", "internal/auth/**", "正文"),
		{Pack: "demo", ID: "sig-b"}:   mk("签名二", "签名校验", "internal/auth/sign.go", "正文"),
		{Pack: "demo", ID: "token"}:   mk("令牌", "令牌过期", "internal/auth/**", "见 sig-a"),
		{Pack: "demo", ID: "billing"}: mk("计费", "计费", "internal/billing/**", "正文"),
		{Pack: "demo", ID: "whole"}:   mk("全仓库", "全局", "**", "正文"),
	}, "")
	ws, store := testkit.Open(t, root)
	fs, _ := Run(ws, store)
	got := map[string]string{}
	for _, f := range fs {
		if f.Kind != "" {
			got[f.Kind+" "+f.Where+" "+strings.Fields(f.Msg)[1]] = f.Msg
		}
	}
	for _, want := range []string{"overlap demo/sig-a demo/sig-b", "unlinked demo/sig-b demo/token"} {
		if _, ok := got[want]; !ok {
			t.Errorf("want %q in %v", want, got)
		}
	}
	if len(got) != 2 {
		t.Fatalf("token mentions sig-a (linked); billing and whole-repo anchors don't overlap: %v", got)
	}
}
