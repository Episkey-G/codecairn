package hooks_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/hooks"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func recall(t *testing.T, root string, ask hooks.Ask) hooks.Recalled {
	t.Helper()
	ws, _ := tk.Open(t, root)
	return hooks.Recall(context.Background(), ws, ask)
}

func recalledIDs(r hooks.Recalled) string {
	var ids []string
	for _, e := range r.Entries {
		ids = append(ids, e.ID)
	}
	return strings.Join(ids, ",")
}

func recallSetup(t *testing.T) (root, out string) {
	root, _, out = locateSetup(t)
	conf := filepath.Join(root, "codecairn.yml")
	tk.WriteFile(t, conf, strings.Replace(tk.ReadFile(t, conf), "locate_model: haiku", "recall_model: haiku", 1))
	return root, out
}

// 触发词唯一命中时不调模型；同一句话带着上文就是追问，交给模型，模型能看到上文。
func TestRecallAsksModelOnlyWhenUnsure(t *testing.T) {
	root, out := recallSetup(t)
	reply(t, `[{"id":"nope","lines":[[1,2]]},{"id":"export","lines":[[1,999]]},{"id":"export","lines":[[1,2]]}]`)
	if r := recall(t, root, hooks.Ask{Question: "导出任务重跑怎么弄"}); r.Via != "trigger" || r.Model != nil || recalledIDs(r) != "export" {
		t.Fatalf("%+v", r)
	}
	r := recall(t, root, hooks.Ask{Question: "那以后想撤掉呢", History: []hooks.Turn{{Role: "user", Content: "导出总是超时"}, {Role: "assistant", Content: "调大窗口"}}})
	if r.Via != "model" || r.Error != "" || recalledIDs(r) != "export" || r.Model == nil {
		t.Fatalf("%+v", r)
	}
	if s := r.Entries[0].Sections; len(s) != 1 || strings.Contains(s[0].Text, "status: verified") || s[0].Text == "" {
		t.Fatalf("%+v", s)
	}
	if p := tk.ReadFile(t, filepath.Join(out, "prompt")); !strings.Contains(p, "导出总是超时") || !strings.Contains(p, "调大窗口") || !strings.Contains(p, "当前提问：\n那以后想撤掉呢") {
		t.Fatal(p)
	}
}

// 模型答得不合格式时退回触发词和关键词的结果，并说明原因。
func TestRecallFallsBackWhenModelFails(t *testing.T) {
	root, _ := recallSetup(t)
	reply(t, `我觉得应该看 export`)
	r := recall(t, root, hooks.Ask{Question: "导出任务重跑怎么弄", History: []hooks.Turn{{Role: "user", Content: "你好"}}})
	if r.Via != "trigger" || r.Error == "" || recalledIDs(r) != "export" {
		t.Fatalf("%+v", r)
	}
}

// 便宜模型写错括号时，条目和行号照样认出来（实测里出现过的几种写法）。
func TestRecallToleratesBrokenBrackets(t *testing.T) {
	root, _ := recallSetup(t)
	for _, text := range []string{`[{"id":"export","lines":[[1,999]]}`, `[{"id":"export","lines":[1,999]}]`, `[{"id":"export","lines":[[[1,999]]]}]`, `[{"id":"export","lines":[["1","999"]]}]`} {
		reply(t, text)
		r := recall(t, root, hooks.Ask{Question: "那以后呢", History: []hooks.Turn{{Role: "user", Content: "导出"}}})
		if r.Via != "model" || r.Error != "" || recalledIDs(r) != "export" || len(r.Entries[0].Sections) != 1 {
			t.Fatalf("%s: %+v", text, r)
		}
	}
}

// 没有会话 id 就没有下一次工具 hook 来取后台结果：设了 locate_model 也要照旧用关键词匹配。
func TestPromptWithoutSessionKeepsKeywordFallback(t *testing.T) {
	root, gw := setup2(t, "  locate_model: haiku\n  catalog_on_miss: \"off\"\n  bm25_min: 1\n  bm25_min_terms: 2\n")
	out := hook(t, "prompt", map[string]any{"session_id": "", "prompt": "cron 上的 export-retry 是干嘛的", "cwd": gw}, root)
	if !strings.Contains(out, "references/export.md") {
		t.Fatalf("%q", out)
	}
}

// 巡检结果比条目旧：巡检之后又核实过的条目，不能再报核实之前的结论。
func TestRecallDropsStatusOlderThanVerification(t *testing.T) {
	root, _ := recallSetup(t)
	ws, _ := tk.Open(t, root)
	got := func(checked string) hooks.RecalledEntry {
		t.Helper()
		tk.WriteFile(t, ws.State("freshness.json"), `{"entries":{"export":{"status":"CHANGED","verified_at":"`+checked+`","checked_at":"2026-01-01T00:00:00Z","anchors":[{"repo":"gw","status":"CHANGED","commits":3}]}}}`)
		r := recall(t, root, hooks.Ask{Question: "导出任务重跑怎么弄"})
		if recalledIDs(r) != "export" || r.Entries[0].VerifiedAt == "" {
			t.Fatalf("%+v", r)
		}
		return r.Entries[0]
	}
	if e := got("2000-01-01"); e.Freshness != "" || e.Commits != 0 || e.CheckedAt != "" {
		t.Fatalf("%+v", e)
	}
	if e := got("2999-01-01"); e.Freshness != "CHANGED" || e.Commits != 3 {
		t.Fatalf("%+v", e)
	}
	if e := got(got("2000-01-01").VerifiedAt); e.Freshness != "CHANGED" {
		t.Fatalf("%+v", e)
	}
}

// 触发词只命中一条，但提问的其余内容在讲另一条：不能直接采用，要交给模型。
func TestRecallAsksModelWhenKeywordsDisagreeWithTrigger(t *testing.T) {
	root, _ := recallSetup(t)
	reply(t, `[{"id":"export","lines":[[1,999]]}]`)
	r := recall(t, root, hooks.Ask{Question: "签名校验改完之后，cron 上的 make export-retry 重跑导出任务要改吗"})
	// 模型挑的排前面，触发词命中的那条附在后面：两边都可能是对的
	if r.Via != "model" || r.Error != "" || recalledIDs(r) != "export,sig" {
		t.Fatalf("%+v", r)
	}
	// 模型一条都没给时，保留触发词命中的那条；带上文的追问没有这个保底
	reply(t, `[]`)
	r = recall(t, root, hooks.Ask{Question: "签名校验改完之后，cron 上的 make export-retry 重跑导出任务要改吗"})
	if r.Via != "trigger" || r.Model == nil || r.Error != "" || recalledIDs(r) != "sig" {
		t.Fatalf("%+v", r)
	}
	if r := recall(t, root, hooks.Ask{Question: "签名校验", History: []hooks.Turn{{Role: "user", Content: "你好"}}}); r.Via != "model" || len(r.Entries) != 0 {
		t.Fatalf("%+v", r)
	}
	if r := recall(t, root, hooks.Ask{Question: "网关签名校验怎么改"}); r.Via != "trigger" || r.Model != nil || recalledIDs(r) != "sig" {
		t.Fatalf("%+v", r)
	}
}
