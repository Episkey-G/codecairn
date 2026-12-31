package triage_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
	"github.com/Episkey-G/codecairn/internal/triage"
)

const rvEntry = `---
title: 网关超时
anchors:
  - repo: svc
    paths: [app/**]
    verified: SHA
---
网关调用后端的超时是 30 秒（` + "`Timeout`" + `）。

重试由调用方负责。
`

// rvFake 按系统提示分派：复核、只看 diff 的独立确认、改句子的独立复核。
type rvFake struct {
	verdict map[string]any
	holds   string
	recheck string
	requote []any // 重新取的引用
	answers []any // 第二遍对每处改动的独立复核
	calls   []string
}

func (f *rvFake) ask(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
	switch {
	case strings.Contains(system, "只重新取引用"):
		f.calls = append(f.calls, "requote")
		return map[string]any{"quotes": f.requote}, 0.001
	case strings.Contains(system, "复核对一个知识库条目的多处改动"):
		f.calls = append(f.calls, "recheckAll")
		return map[string]any{"answers": f.answers}, 0.001
	case strings.Contains(system, "复核一个知识库条目"):
		f.calls = append(f.calls, "verify")
		if len(repos) != 1 || !strings.Contains(prompt, "核实之后的代码改动") || !strings.Contains(prompt, "60 * time.Second") {
			panic("复核要拿到快照目录和 diff")
		}
		return f.verdict, 0.01
	case strings.Contains(system, "依据的代码改了"):
		f.calls = append(f.calls, "holds")
		return map[string]any{"answer": f.holds, "reason": "x"}, 0.001
	case strings.Contains(system, "独立复核一处知识库条目的改动"):
		f.calls = append(f.calls, "recheck")
		return map[string]any{"answer": f.recheck, "reason": "x"}, 0.001
	}
	panic("unexpected prompt: " + system[:30])
}

// rvSetup 建一个 git 里的知识库，条目核实在 Timeout=30 秒，然后上游把它改成 60 秒并巡检一次。
func rvSetup(t *testing.T) (*core.Workspace, *core.Store, *tk.Upstream, string) {
	u := tk.NewUpstream(t)
	sha := u.Push("app/handler.go", handler, "timeout")
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "gw"}: strings.ReplaceAll(rvEntry, "SHA", sha)}, "")
	tk.WriteFile(t, filepath.Join(root, ".gitignore"), ".state/\n_inbox/\n")
	tk.Sh(t, root, "git", "init", "-q", "-b", "main")
	tk.Sh(t, root, "git", "config", "user.name", "t")
	tk.Sh(t, root, "git", "config", "user.email", "t@example.com")
	tk.Sh(t, root, "git", "add", "-A")
	tk.Sh(t, root, "git", "commit", "-q", "-m", "init")
	u.Push("app/handler.go", strings.ReplaceAll(handler, "30 * time.Second", "60 * time.Second"), "timeout 60")
	ws, st := tk.Open(t, root)
	if _, _, err := fresh.CheckAll(ws, st, true, false, "codecairn"); err != nil {
		t.Fatal(err)
	}
	if s := fresh.LoadStatus(ws).Entries["gw"].Status; s != fresh.Changed {
		t.Fatalf("改了 Timeout 应该是 CHANGED：%s", s)
	}
	return ws, st, u, root
}

func TestReverifyUpdatesOutdatedEntry(t *testing.T) {
	ws, st, u, root := rvSetup(t)
	path := filepath.Join(root, "packs/demo/references/gw.md")
	f := &rvFake{recheck: "new", verdict: map[string]any{"verdict": "outdated", "reason": "常量改成了 60 秒",
		"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 60 * time.Second"}},
		"edits":  []any{map[string]any{"old": "网关调用后端的超时是 30 秒（`Timeout`）。", "new": "网关调用后端的超时是 60 秒（`Timeout`）。"}}}}

	// 预演不写
	tr := triage.New(ws, st, f.ask)
	tr.DryRun = true
	sum, _ := tr.Reverify(nil, nil)
	if sum.Count("update") != 1 || strings.Contains(tk.ReadFile(t, path), "60 秒") {
		t.Fatalf("预演只报告：%+v", sum.Records)
	}

	sum, err := triage.New(ws, st, f.ask).Reverify(nil, nil)
	if err != nil || sum.Count("update") != 1 {
		t.Fatalf("%v %+v", err, sum.Records)
	}
	text := tk.ReadFile(t, path)
	if !strings.Contains(text, "超时是 60 秒") || !strings.Contains(text, "verified: "+u.Head()) || !strings.Contains(text, "verified_by: agent") {
		t.Fatalf("要改正句子并刷新核实点：\n%s", text)
	}
	if !strings.Contains(tk.ReadFile(t, filepath.Join(root, "log.md")), "reverify-update | gw | agent") {
		t.Fatal("要记进 log.md")
	}
	if s := fresh.LoadStatus(ws).Entries["gw"].Status; s != fresh.Fresh {
		t.Fatalf("写完要更新 freshness.json：%s", s)
	}
	commit := sum.Records[0].Commit
	if commit == "" || !strings.Contains(tk.Sh(t, root, "git", "log", "-1", "--format=%s"), "codecairn reverify") {
		t.Fatal("每次写入单独提交")
	}
	if _, err := triage.UndoReverify(ws, commit); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tk.ReadFile(t, path), "超时是 30 秒") {
		t.Fatal("撤回要恢复原文")
	}
}

func TestReverifyGuards(t *testing.T) {
	cases := []struct {
		name    string
		verdict map[string]any
		holds   string
		recheck string
		want    string
	}{
		{"仍成立且独立确认", map[string]any{"verdict": "valid", "reason": "重试不受影响",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "func Retry() int { return 3 }"}}}, "holds", "", "stamp"},
		{"仍成立但独立确认没同意", map[string]any{"verdict": "valid", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "func Retry() int { return 3 }"}}}, "broken", "", "human"},
		{"引用是编的", map[string]any{"verdict": "valid", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 99 * time.Second"}}}, "holds", "", "human"},
		{"原句定位不到", map[string]any{"verdict": "outdated", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 60 * time.Second"}},
			"edits":  []any{map[string]any{"old": "条目里没有这句话。", "new": "y"}}}, "", "new", "human"},
		{"改句子的独立复核没同意", map[string]any{"verdict": "outdated", "reason": "x",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 60 * time.Second"}},
			"edits":  []any{map[string]any{"old": "网关调用后端的超时是 30 秒（`Timeout`）。", "new": "60 秒"}}}, "", "unclear", "human"},
		{"判断不了", map[string]any{"verdict": "unclear", "reason": "改动太大", "quotes": []any{}}, "", "", "human"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws, st, _, root := rvSetup(t)
			before := tk.ReadFile(t, filepath.Join(root, "packs/demo/references/gw.md"))
			f := &rvFake{verdict: c.verdict, holds: c.holds, recheck: c.recheck}
			sum, _ := triage.New(ws, st, f.ask).Reverify(nil, nil)
			if len(sum.Records) != 1 || sum.Records[0].Action != c.want {
				t.Fatalf("want %s: %+v", c.want, sum.Records)
			}
			after := tk.ReadFile(t, filepath.Join(root, "packs/demo/references/gw.md"))
			if c.want == "human" && after != before {
				t.Fatal("交给人时条目不能动")
			}
			if c.want == "human" {
				// 代码没再变：下次不重复问
				n := len(f.calls)
				sum, _ = triage.New(ws, st, f.ask).Reverify(nil, nil)
				if len(f.calls) != n || len(sum.Same) != 1 {
					t.Fatalf("代码没再变时不重复复核：%v %+v", f.calls, sum)
				}
			}
		})
	}
}

func TestReverifySkipsDormant(t *testing.T) {
	ws, st, _, _ := rvSetup(t)
	sf := fresh.LoadStatus(ws)
	e := sf.Entries["gw"]
	e.Dormant = true
	sf.Entries["gw"] = e
	if err := writeStatus(ws, sf); err != nil {
		t.Fatal(err)
	}
	f := &rvFake{}
	sum, _ := triage.New(ws, st, f.ask).Reverify(nil, nil)
	if len(f.calls) != 0 || len(sum.Dormant) != 1 {
		t.Fatalf("休眠的不花 token：%v %+v", f.calls, sum)
	}
}

func writeStatus(ws *core.Workspace, sf *fresh.StatusFile) error {
	return index.WriteJSONAtomic(ws.State("freshness.json"), sf)
}

func rvQuote(text string) []any {
	return []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": text}}
}

// 引文抄错时带着错的引文重取一次，取对了就照常往下走；只重取一次。
func TestReverifyRequotes(t *testing.T) {
	ws, st, _, _ := rvSetup(t)
	f := &rvFake{holds: "holds", requote: rvQuote("func Retry() int { return 3 }"),
		verdict: map[string]any{"verdict": "valid", "reason": "x", "quotes": rvQuote("func Retry() int { return 4 }")}}
	sum, _ := triage.New(ws, st, f.ask).Reverify(nil, nil)
	if sum.Count("stamp") != 1 || strings.Join(f.calls, ",") != "verify,requote,holds" {
		t.Fatalf("%v %+v", f.calls, sum.Records)
	}
}

// 第一遍判断不了的，换更强的模型再看一遍：可以一次改多处，每一处独立复核都同意才写。
func TestReverifySecondModel(t *testing.T) {
	unclear := map[string]any{"verdict": "unclear", "reason": "改动太大", "quotes": []any{}}
	outdated := map[string]any{"verdict": "outdated", "reason": "超时和重试都变了", "quotes": rvQuote("const Timeout = 60 * time.Second"),
		"edits": []any{
			map[string]any{"old": "网关调用后端的超时是 30 秒（`Timeout`）。", "new": "网关调用后端的超时是 60 秒（`Timeout`）。"},
			map[string]any{"old": "重试由调用方负责。", "new": "网关自己重试 3 次。"}}}
	yes := func(n int) any { return map[string]any{"n": n, "answer": "new", "reason": "x"} }
	run := func(t *testing.T, answers []any, budget, monthly float64) (triage.ReverifySummary, *rvFake, string) {
		ws, st, _, root := rvSetup(t)
		ws.Settings.Distill.MonthlyBudgetUSD = monthly
		first, second := &rvFake{verdict: unclear}, &rvFake{verdict: outdated, answers: answers}
		tr := triage.New(ws, st, first.ask)
		tr.Ask2, tr.MaxUSDPerDay = second.ask, budget
		sum, err := tr.Reverify(nil, nil)
		if err != nil || len(sum.Records) != 1 {
			t.Fatalf("%v %+v", err, sum)
		}
		return sum, second, tk.ReadFile(t, filepath.Join(root, "packs/demo/references/gw.md"))
	}
	t.Run("都同意就一次改完", func(t *testing.T) {
		sum, _, text := run(t, []any{yes(1), yes(2)}, 1, 0)
		if r := sum.Records[0]; r.Action != "update" || !r.Second || !strings.Contains(text, "超时是 60 秒") || !strings.Contains(text, "网关自己重试 3 次") {
			t.Fatalf("%+v\n%s", r, text)
		}
	})
	t.Run("有一处没同意就都不改", func(t *testing.T) {
		sum, _, text := run(t, []any{yes(1), map[string]any{"n": 2, "answer": "unclear", "reason": "片段里没有"}}, 1, 0)
		if r := sum.Records[0]; r.Action != "human" || !strings.Contains(r.Reason, "第一遍：") || !strings.Contains(text, "30 秒") {
			t.Fatalf("%+v\n%s", r, text)
		}
	})
	t.Run("有一处没给结果也不改", func(t *testing.T) {
		if sum, _, _ := run(t, []any{yes(1)}, 1, 0); sum.Records[0].Action != "human" {
			t.Fatalf("%+v", sum.Records)
		}
	})
	t.Run("到花费上限就留到下次", func(t *testing.T) {
		for _, limit := range [][2]float64{{0.001, 0}, {0, 0.001}} { // 每天的、每月的
			sum, second, _ := run(t, nil, limit[0], limit[1])
			if sum.Records[0].Action != "defer" || len(second.calls) != 0 {
				t.Fatalf("%v %v %+v", limit, second.calls, sum.Records)
			}
		}
	})
}

// 第二遍等第一遍都看完才做：一条花光额度时，其余条目的第一遍已经写进去了。
func TestReverifySecondPassWaits(t *testing.T) {
	ws, st, _, root := rvSetup(t)
	src := tk.ReadFile(t, filepath.Join(root, "packs/demo/references/gw.md"))
	for _, id := range []string{"a1", "z1"} {
		tk.WriteFile(t, filepath.Join(root, "packs/demo/references", id+".md"), strings.Replace(src, "id: gw", "id: "+id, 1))
	}
	tk.Sh(t, root, "git", "add", "-A")
	tk.Sh(t, root, "git", "commit", "-q", "-m", "more")
	ws, st = tk.Open(t, root)
	if _, _, err := fresh.CheckAll(ws, st, true, false, "codecairn"); err != nil {
		t.Fatal(err)
	}
	var order []string
	tr := triage.New(ws, st, func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		if strings.Contains(system, "依据的代码改了") {
			return map[string]any{"answer": "holds", "reason": "x"}, 0.001
		}
		order = append(order, "first")
		if strings.Contains(prompt, "条目 z1 全文") {
			return map[string]any{"verdict": "valid", "reason": "没影响", "quotes": rvQuote("const Timeout = 60 * time.Second")}, 0.01
		}
		return map[string]any{"verdict": "unclear", "reason": "改动太大", "quotes": []any{}}, 0.01
	})
	tr.MaxUSDPerDay = 1
	tr.Ask2 = func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		order = append(order, "second")
		return map[string]any{"verdict": "unclear", "reason": "还是不行", "quotes": []any{}}, 0.98
	}
	sum, err := tr.Reverify(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(order, " "); got != "first first first second" {
		t.Fatal(got)
	}
	if sum.Count("stamp") != 1 || sum.Count("human") != 1 || sum.Count("defer") != 1 || sum.Skipped != 0 || sum.CostUSD > 1.02 || sum.CostUSD < 1.01 {
		t.Fatalf("%+v", sum)
	}
}

// 页面上“AI 接着处理”的过期条目：没复核过的算；判断不了、代码没再变的不算；代码又变了重新算；关掉自动复核时都不算。
func TestAutoReverify(t *testing.T) {
	ws, st, u, _ := rvSetup(t)
	if !triage.AutoReverify(ws, st)["gw"] {
		t.Fatal("还没复核过，下次巡检会复核")
	}
	f := &rvFake{verdict: map[string]any{"verdict": "unclear", "reason": "判断不了", "quotes": []any{}}}
	ws.Settings.Reverify.SecondModel = ""
	if sum, _ := triage.New(ws, st, f.ask).Reverify(nil, nil); sum.Count("human") != 1 {
		t.Fatalf("%+v", sum)
	}
	if triage.AutoReverify(ws, st)["gw"] {
		t.Fatal("判断不了、代码没再变，要人看")
	}
	u.Push("app/handler.go", strings.ReplaceAll(handler, "30 * time.Second", "90 * time.Second"), "timeout 90")
	if _, _, err := fresh.CheckAll(ws, st, true, false, "codecairn"); err != nil {
		t.Fatal(err)
	}
	if !triage.AutoReverify(ws, st)["gw"] {
		t.Fatal("代码又变了，会再复核")
	}
	ws.Settings.Reverify.Mode = "off"
	if len(triage.AutoReverify(ws, st)) != 0 {
		t.Fatal("关掉自动复核时都要人看")
	}
}

// 模型调用失败、条目有没提交的改动：都留在排队里，不交给人，也不动条目。
func TestReverifyLeavesInQueue(t *testing.T) {
	ws, st, _, root := rvSetup(t)
	sum, _ := triage.New(ws, st, func(string, string, map[string]any, []string) (map[string]any, float64) { return nil, 0 }).Reverify(nil, nil)
	if sum.Count("defer") != 1 || !triage.AutoReverify(ws, st)["gw"] {
		t.Fatalf("%+v", sum)
	}
	p := filepath.Join(root, "packs/demo/references/gw.md")
	text := tk.ReadFile(t, p) + "\n正在改的一行\n"
	tk.WriteFile(t, p, text)
	f := &rvFake{}
	sum, _ = triage.New(ws, st, f.ask).Reverify(nil, nil)
	if sum.Count("defer") != 1 || len(f.calls) != 0 || tk.ReadFile(t, p) != text || !triage.AutoReverify(ws, st)["gw"] {
		t.Fatalf("%v %+v", f.calls, sum)
	}
}
