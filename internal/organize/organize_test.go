package organize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/testkit"
)

func gitKB(t *testing.T, entries map[testkit.PackKey]string) (string, *core.Workspace, *core.Store) {
	t.Helper()
	root := testkit.MakeKB(t, t.TempDir(), map[string]string{"svc": "/tmp/svc"}, entries, "organize:\n  summary_chars: 300\n")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	testkit.Sh(t, root, "git", "init", "-q")
	testkit.Sh(t, root, "git", "add", "-A")
	testkit.Sh(t, root, "git", "commit", "-q", "-m", "init")
	ws, store := testkit.Open(t, root)
	return root, ws, store
}

func entry(title, trig, paths, body string) string {
	return "---\ntitle: " + title + "\ntype: ref\nkind: pitfall\nstatus: verified\ntriggers: [" + trig + "]\nanchors:\n  - repo: svc\n    paths: [" + paths + "]\n    verified: abc\n---\n" + body + "\n"
}

type fake struct {
	calls  map[string]int
	answer func(system, prompt string) map[string]any
}

func (f *fake) ask(system, prompt string, _ map[string]any) (map[string]any, float64) {
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	kind := "other"
	switch {
	case strings.HasPrefix(system, overviewSys[:30]):
		kind = "overview"
	case system == summarySys:
		kind = "summary"
	case system == judgeSys:
		kind = "judge"
	}
	f.calls[kind]++
	return f.answer(kind, prompt), 0.01
}

func org(ws *core.Workspace, store *core.Store, f *fake) *Organizer {
	return &Organizer{WS: ws, Store: store, Ask: f.ask, Judge: f.ask, Now: func() time.Time { return time.Date(2026, 12, 21, 10, 0, 0, 0, time.Local) }}
}

func commits(t *testing.T, root string) int {
	return len(strings.Split(strings.TrimSpace(testkit.Sh(t, root, "git", "log", "--oneline")), "\n"))
}

func TestOverviewWrittenOnceUntilEntriesChange(t *testing.T) {
	es := map[testkit.PackKey]string{}
	for i, id := range []string{"a-pod", "a-logs", "a-deploy", "a-cfg"} {
		es[testkit.PackKey{Pack: "demo", ID: id}] = entry("标题"+id, "词"+id, "dir"+string(rune('a'+i))+"/**", "> **速览**："+id+" 的要点")
	}
	root, ws, store := gitKB(t, es)
	f := &fake{answer: func(kind, _ string) map[string]any {
		return map[string]any{"areas": []any{
			map[string]any{"name": "上线", "entries": []any{
				map[string]any{"id": "a-deploy", "answers": "怎么发布"},
				map[string]any{"id": "made-up", "answers": "不存在的条目"},
			}},
			map[string]any{"name": "空组", "entries": []any{}},
		}}
	}}
	sum, err := org(ws, store, f).Run(func(string) {})
	if err != nil || sum.Overviews != 1 {
		t.Fatalf("要写一个首页：%+v %v", sum, err)
	}
	got := testkit.ReadFile(t, filepath.Join(root, "packs/demo", OverviewName))
	if !strings.Contains(got, "## 上线") || !strings.Contains(got, "[`a-deploy`](references/a-deploy.md)：怎么发布") {
		t.Fatalf("首页内容不对：\n%s", got)
	}
	if strings.Contains(got, "made-up") || strings.Contains(got, "空组") {
		t.Fatalf("编出来的 id 和空组要去掉：\n%s", got)
	}
	n := commits(t, root)
	if n != 2 {
		t.Fatalf("首页要单独提交：%d", n)
	}
	// 没变：不调模型
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["overview"] != 1 {
		t.Fatalf("条目没变不该再调模型：%v %v", f.calls, err)
	}
	// 改了一条的速览：重写
	p := filepath.Join(root, "packs/demo/references/a-pod.md")
	testkit.WriteFile(t, p, strings.Replace(testkit.ReadFile(t, p), "的要点", "的新要点", 1))
	testkit.Sh(t, root, "git", "commit", "-qam", "edit")
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["overview"] != 2 {
		t.Fatalf("速览变了要重写：%v %v", f.calls, err)
	}
}

func TestSummaryGroundedAndRewrittenWhenBodyChanges(t *testing.T) {
	long := "> **速览**：网关怎么接入。\n\n## 环境\n\n测试环境入口 `https://test.example.com/api`，端口 `8080`。\n\n## 细节\n\n" + strings.Repeat("很长的细节说明。", 60)
	root, ws, store := gitKB(t, map[testkit.PackKey]string{
		{Pack: "demo", ID: "gw-big"}:   entry("大条目", "网关", "gw/**", long),
		{Pack: "demo", ID: "gw-small"}: entry("小条目", "别的", "other/**", "> **速览**：短。"),
	})
	f := &fake{answer: func(kind, _ string) map[string]any {
		return map[string]any{"lines": []any{
			"测试环境入口是 `https://test.example.com/api`",
			"生产入口是 `https://prod.example.com`", // 正文没有：要丢掉
			"- 端口 `8080`",
			"其余小节：环境、细节",
		}}
	}}
	sum, err := org(ws, store, f).Run(func(string) {})
	if err != nil || sum.Summaries != 1 || f.calls["summary"] != 1 {
		t.Fatalf("只给长条目写当前结论：%+v %v %v", sum, f.calls, err)
	}
	p := filepath.Join(root, "packs/demo/references/gw-big.md")
	got := testkit.ReadFile(t, p)
	if strings.Contains(got, "prod.example.com") {
		t.Fatalf("正文没有的值要丢掉：\n%s", got)
	}
	gi, si, ei := strings.Index(got, "**速览**"), strings.Index(got, SummaryHeading), strings.Index(got, "## 环境")
	if !(gi >= 0 && gi < si && si < ei) {
		t.Fatalf("当前结论要在速览后、第一节前：\n%s", got)
	}
	if !strings.Contains(got, "- 端口 `8080`\n") || strings.Contains(got, "- - 端口") {
		t.Fatalf("列表项要统一：\n%s", got)
	}
	if StripSummary(core.BodyOf(got)) != core.BodyOf(long+"\n") && !strings.Contains(StripSummary(core.BodyOf(got)), "## 环境") {
		t.Fatalf("StripSummary 要还原正文")
	}
	if strings.Contains(StripSummary(core.BodyOf(got)), SummaryHeading) {
		t.Fatalf("StripSummary 要去掉生成的一节")
	}
	// 只改了生成的那节以外的东西没变：再跑不调模型
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["summary"] != 1 {
		t.Fatalf("正文没变不该重写：%v", f.calls)
	}
	// 正文改了：重写，且只有一节当前结论
	testkit.WriteFile(t, p, strings.Replace(got, "端口 `8080`。", "端口 `9090`（2026-12-20 前为 `8080`）。", 1))
	testkit.Sh(t, root, "git", "commit", "-qam", "edit")
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["summary"] != 2 {
		t.Fatalf("正文变了要重写：%v", f.calls)
	}
	got = testkit.ReadFile(t, p)
	if strings.Count(got, SummaryHeading) != 1 {
		t.Fatalf("只能有一节当前结论：\n%s", got)
	}
}

func TestSummaryLeavesHumanWrittenSectionAlone(t *testing.T) {
	body := "> **速览**：x。\n\n## 当前结论\n\n- 人写的\n\n## 细节\n\n" + strings.Repeat("细节。", 200)
	_, ws, store := gitKB(t, map[testkit.PackKey]string{{Pack: "demo", ID: "gw-h"}: entry("人写", "x", "x/**", body)})
	f := &fake{answer: func(string, string) map[string]any { return map[string]any{"lines": []any{"a", "b", "c"}} }}
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["summary"] != 0 {
		t.Fatalf("人写了当前结论就不动：%v %v", f.calls, err)
	}
}

func TestDuplicateMergedAndContradictionRecorded(t *testing.T) {
	root, ws, store := gitKB(t, map[testkit.PackKey]string{
		{Pack: "demo", ID: "co-version"}: entry("版本", "版本号", "cmd/**", "> **速览**：查版本。\n\n## 用法\n\n- 跑 `co --version`"),
		{Pack: "demo", ID: "co-ver-old"}: entry("版本旧", "查版本", "cmd/version.go", "> **速览**：查版本。\n\n## 用法\n\n- 跑 `co --version`\n- 输出里有 commit\n\n```sh\nco version --json\n```"),
		{Pack: "demo", ID: "pay-a"}:      entry("付款一", "付款", "pay/**", "超时 30 秒"),
		{Pack: "demo", ID: "pay-b"}:      entry("付款二", "付款", "pay/**", "超时 60 秒"),
		{Pack: "demo", ID: "ref"}:        entry("引用", "无关", "z/**", "见 co-ver-old"),
	})
	f := &fake{answer: func(kind, prompt string) map[string]any {
		if strings.Contains(prompt, "pay-a") {
			return map[string]any{"verdict": "contradictory", "note": "A 说 30 秒，B 说 60 秒"}
		}
		return map[string]any{"verdict": "subset", "survivor": "co-version"}
	}}
	var log []string
	sum, err := org(ws, store, f).Run(func(s string) { log = append(log, s) })
	if err != nil {
		t.Fatal(err)
	}
	if sum.Merged != 1 || sum.Contradictions != 1 {
		t.Fatalf("要合并一对、记一对矛盾：%+v\n%s", sum, strings.Join(log, "\n"))
	}
	if core.IsFile(filepath.Join(root, "packs/demo/references/co-ver-old.md")) {
		t.Fatal("被并掉的条目要删掉")
	}
	got := testkit.ReadFile(t, filepath.Join(root, "packs/demo/references/co-version.md"))
	for _, want := range []string{"aliases: [co-ver-old]", "查版本", "## 合并自 `co-ver-old`", "- 输出里有 commit", "co version --json"} {
		if !strings.Contains(got, want) {
			t.Fatalf("合并后缺 %q：\n%s", want, got)
		}
	}
	if strings.Count(got, "跑 `co --version`") != 1 {
		t.Fatalf("重复的行不要再抄一遍：\n%s", got)
	}
	if ref := testkit.ReadFile(t, filepath.Join(root, "packs/demo/references/ref.md")); !strings.Contains(ref, "见 co-version") {
		t.Fatalf("别的条目里的引用要改成保留的那篇：\n%s", ref)
	}
	if !strings.Contains(testkit.Sh(t, root, "git", "log", "--format=%s"), "合并 co-ver-old → co-version") {
		t.Fatal("合并要单独提交")
	}
	cs := Conflicts(ws)
	if len(cs) != 1 || cs[0].A != "pay-a" || cs[0].B != "pay-b" || !strings.Contains(cs[0].Note, "30 秒") {
		t.Fatalf("矛盾要记下来：%+v", cs)
	}
	// 再跑：矛盾那对没变，不再判断
	judged := f.calls["judge"]
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["judge"] != judged {
		t.Fatalf("没变的对不该再判断：%v", f.calls)
	}
	if len(Conflicts(ws)) != 1 {
		t.Fatal("矛盾没解决之前要一直在")
	}
}

func TestMergeBlockedWhenLoserAnchorsMore(t *testing.T) {
	root, ws, store := gitKB(t, map[testkit.PackKey]string{
		{Pack: "demo", ID: "keep"}: entry("留", "部署", "deploy/a.go", "正文一"),
		{Pack: "demo", ID: "drop"}: "---\ntitle: 并\ntype: ref\nkind: pitfall\nstatus: verified\ntriggers: [部署]\nanchors:\n  - repo: svc\n    paths: [deploy/a.go, deploy/b.go]\n    verified: abc\n---\n正文二\n",
	})
	f := &fake{answer: func(string, string) map[string]any {
		return map[string]any{"verdict": "duplicate", "survivor": "keep"}
	}}
	sum, err := org(ws, store, f).Run(func(string) {})
	if err != nil || sum.Merged != 0 {
		t.Fatalf("锚点更多的那篇不能自动并掉：%+v %v", sum, err)
	}
	if !core.IsFile(filepath.Join(root, "packs/demo/references/drop.md")) {
		t.Fatal("没合并就不能删")
	}
	if st := LoadState(ws); !strings.Contains(st.Pairs["drop|keep"].Blocked, "deploy/b.go") {
		t.Fatalf("要记下没合并的原因：%+v", st.Pairs)
	}
	// 没变：不再判断
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["judge"] != 1 {
		t.Fatalf("被拦下的对没变就不再判断：%v", f.calls)
	}
}

func TestObserveWritesNothing(t *testing.T) {
	es := map[testkit.PackKey]string{
		{Pack: "demo", ID: "a"}: entry("一", "同", "x/**", "正文"),
		{Pack: "demo", ID: "b"}: entry("二", "同", "x/**", "正文"),
		{Pack: "demo", ID: "c"}: entry("三", "别", "y/**", strings.Repeat("长。", 400)),
		{Pack: "demo", ID: "d"}: entry("四", "别2", "z/**", "正文"),
	}
	root, ws, store := gitKB(t, es)
	f := &fake{answer: func(kind, _ string) map[string]any {
		switch kind {
		case "judge":
			return map[string]any{"verdict": "duplicate", "survivor": "a"}
		case "summary":
			return map[string]any{"lines": []any{"一", "二", "三"}}
		}
		return map[string]any{"areas": []any{map[string]any{"name": "组", "entries": []any{map[string]any{"id": "a", "answers": "x"}}}}}
	}}
	o := org(ws, store, f)
	o.Observe = true
	if _, err := o.Run(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if out := testkit.Sh(t, root, "git", "status", "--porcelain", "--", "packs"); strings.TrimSpace(out) != "" {
		t.Fatalf("观察档不能改文件：%s", out)
	}
	if _, err := os.Stat(filepath.Join(root, "packs/demo", OverviewName)); err == nil {
		t.Fatal("观察档不写首页")
	}
}

func TestSummaryKeepsTitleGistAndIntro(t *testing.T) {
	long := "# 网关接入\n\n> **速览**：网关怎么接入。\n\n引言段：先看环境。\n\n## 环境\n\n入口 `https://t.example.com`。\n\n## 细节\n\n" + strings.Repeat("细节说明。", 80)
	root, ws, store := gitKB(t, map[testkit.PackKey]string{{Pack: "demo", ID: "gw-h1"}: entry("大", "网关", "gw/**", long)})
	f := &fake{answer: func(string, string) map[string]any {
		return map[string]any{"lines": []any{"入口 `https://t.example.com`", "先看环境", "其余小节：环境、细节"}}
	}}
	p := filepath.Join(root, "packs/demo/references/gw-h1.md")
	check := func(round string) string {
		got := testkit.ReadFile(t, p)
		for _, want := range []string{"# 网关接入", "> **速览**：网关怎么接入。", "引言段：先看环境。", "## 环境", "## 细节"} {
			if !strings.Contains(got, want) {
				t.Fatalf("%s：%q 不能丢：\n%s", round, want, got)
			}
		}
		if strings.Count(got, SummaryHeading) != 1 {
			t.Fatalf("%s：只能有一节当前结论：\n%s", round, got)
		}
		if h, g, c, i := strings.Index(got, "# 网关接入"), strings.Index(got, "**速览**"), strings.Index(got, SummaryHeading), strings.Index(got, "引言段"); !(h < g && g < c && c < i) {
			t.Fatalf("%s：当前结论要在标题和速览后面：\n%s", round, got)
		}
		return got
	}
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil {
		t.Fatal(err)
	}
	first := check("第一次")
	if StripSummary(core.BodyOf(first)) != long+"\n" {
		t.Fatalf("去掉当前结论要还原原文：\n%q\n%q", StripSummary(core.BodyOf(first)), long+"\n")
	}
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["summary"] != 1 {
		t.Fatalf("没变不重写：%v", f.calls)
	}
	testkit.WriteFile(t, p, strings.Replace(first, "细节说明。", "新细节。", 1))
	testkit.Sh(t, root, "git", "commit", "-qam", "edit")
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil || f.calls["summary"] != 2 {
		t.Fatalf("正文变了要重写：%v", f.calls)
	}
	check("第二次")
}

func TestMergeIgnoresUnrelatedDirtyFilesAndRetriesWhenBusy(t *testing.T) {
	root, ws, store := gitKB(t, map[testkit.PackKey]string{
		{Pack: "demo", ID: "keep"}:  entry("留", "部署", "deploy/**", "正文一"),
		{Pack: "demo", ID: "drop"}:  entry("并", "部署", "deploy/a.go", "正文二"),
		{Pack: "demo", ID: "other"}: entry("别的", "别的", "z/**", "正文"),
	})
	testkit.WriteFile(t, filepath.Join(root, "log.md"), "# log\n")
	testkit.Sh(t, root, "git", "add", "log.md")
	testkit.Sh(t, root, "git", "commit", "-qm", "log")
	f := &fake{answer: func(string, string) map[string]any { return map[string]any{"verdict": "duplicate", "survivor": "keep"} }}
	keep := filepath.Join(root, "packs/demo/references/keep.md")
	// 保留那篇有人没提交的改动：这次不合并，也不记成“没合并”
	testkit.WriteFile(t, keep, testkit.ReadFile(t, keep)+"人改了一半\n")
	sum, err := org(ws, store, f).Run(func(string) {})
	if err != nil || sum.Merged != 0 {
		t.Fatalf("要改的文件不干净时不合并：%+v %v", sum, err)
	}
	if st := LoadState(ws); st.Pairs["drop|keep"].Blocked != "" {
		t.Fatalf("没提交的改动是暂时的，不能记成永久不合并：%+v", st.Pairs)
	}
	testkit.Sh(t, root, "git", "commit", "-qam", "人提交了")
	// 别的条目和 log.md 有没提交的改动：照样合并，但不带进提交
	other := filepath.Join(root, "packs/demo/references/other.md")
	testkit.WriteFile(t, other, testkit.ReadFile(t, other)+"别人的草稿\n")
	testkit.WriteFile(t, filepath.Join(root, "log.md"), "# log\n人写的\n")
	sum, err = org(ws, store, f).Run(func(string) {})
	if err != nil || sum.Merged != 1 {
		t.Fatalf("和别的文件无关，要合并：%+v %v", sum, err)
	}
	if f.calls["judge"] != 1 {
		t.Fatalf("判断过的对不用再判断：%v", f.calls)
	}
	files := testkit.Sh(t, root, "git", "show", "--name-only", "--format=", "HEAD")
	if strings.Contains(files, "other.md") || strings.Contains(files, "log.md") {
		t.Fatalf("别人没提交的文件不能带进合并提交：\n%s", files)
	}
	if !strings.Contains(testkit.Sh(t, root, "git", "status", "--porcelain"), "other.md") {
		t.Fatal("别人的改动要留在工作区")
	}
}

func TestSummaryIgnoresDisputedSection(t *testing.T) {
	body := "> **速览**：x。\n\n## 用法\n\n端口 `8080`。" + strings.Repeat("细节。", 120) + "\n\n## 有出入（待复核）\n\n- 另一说：端口 `9090`\n"
	_, ws, store := gitKB(t, map[testkit.PackKey]string{{Pack: "demo", ID: "gw-d"}: entry("d", "x", "x/**", body)})
	var seen string
	f := &fake{answer: func(_, prompt string) map[string]any {
		seen = prompt
		return map[string]any{"lines": []any{"端口 `8080`", "b", "c"}}
	}}
	if _, err := org(ws, store, f).Run(func(string) {}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seen, "9090") {
		t.Fatalf("有出入一节不送给模型：%s", seen)
	}
	if got := testkit.ReadFile(t, ws.PacksDir()+"/demo/references/gw-d.md"); !strings.Contains(got, "见“有出入”一节") || !strings.Contains(got, "另一说：端口 `9090`") {
		t.Fatalf("要提一句有出入，原节保留：\n%s", got)
	}
}
