package triage_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
	"github.com/Episkey-G/codecairn/internal/triage"
)

const handler = `package app

// Timeout 是网关调用后端的超时。
const Timeout = 30 * time.Second

func Retry() int { return 3 }
`

const entry = `---
title: 网关超时
anchors:
  - repo: svc
    paths: [app/**]
    verified: SHA
---
网关调用后端的超时是 10 秒。

重试由调用方负责。
`

func card(created string, lines ...string) string {
	return "---\nstatus: pending\nsource: 会话 x\ncreated: " + created + "\ntargets: [gw]\n---\n\n# 候选\n\n" + strings.Join(lines, "\n") + "\n"
}

func item(claim, target, tag, conf, note string) string {
	if note != "" {
		note = "：" + note
	}
	return fmt.Sprintf("- **结论**：%s\n  - 目标：`%s`（%s，置信度 %s）%s\n  - 证据：app/handler.go", claim, target, tag, conf, note)
}

// fake 按候选原文给出预设的核实结果。
type fake struct {
	verify     map[string]map[string]any
	recheck    string
	claimCheck string
	practice   map[string]any
	calls      int
}

func (f *fake) ask(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
	f.calls++
	if strings.Contains(system, "会话里被实际验证过") {
		if f.practice != nil {
			return f.practice, 0.001
		}
		return map[string]any{"answer": "not_verified", "records": []any{}, "reason": "没执行"}, 0.001
	}
	if strings.Contains(system, "独立复核一条候选事实") {
		ans := f.claimCheck
		if ans == "" {
			ans = "contradicts"
		}
		return map[string]any{"answer": ans, "reason": "片段"}, 0.001
	}
	if strings.Contains(system, "独立复核") {
		return map[string]any{"answer": f.recheck, "reason": "片段"}, 0.001
	}
	for claim, v := range f.verify {
		if strings.Contains(prompt, "候选事实："+claim) {
			if len(repos) != 1 {
				panic("verify should get the anchored repo")
			}
			// 模型读的是远端主分支的快照，不是本地检出（本地检出还停在 init，没有 Retry）
			if data, err := os.ReadFile(filepath.Join(repos[0], "app", "handler.go")); err != nil || !strings.Contains(string(data), "func Retry()") {
				panic("verify should read a snapshot of origin/main")
			}
			return v, 0.01
		}
	}
	return map[string]any{"verdict": "unverifiable", "quotes": []any{}, "reason": "没找到"}, 0.01
}

func quote(text string) []any {
	return []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": text}}
}

func setup(t *testing.T) (*core.Workspace, *core.Store) {
	u := tk.NewUpstream(t)
	sha := u.Push("app/handler.go", handler, "timeout")
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "gw"}: strings.ReplaceAll(entry, "SHA", sha)}, "")
	tk.WriteFile(t, filepath.Join(root, ".gitignore"), ".state/\n_inbox/\n")
	tk.Sh(t, root, "git", "init", "-q", "-b", "main")
	tk.Sh(t, root, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "add", "-A")
	tk.Sh(t, root, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init")
	tk.Sh(t, root, "git", "config", "user.name", "t")
	tk.Sh(t, root, "git", "config", "user.email", "t@example.com")
	return tk.Open(t, root)
}

func TestTriage(t *testing.T) {
	ws, st := setup(t)
	now := time.Now()
	old := now.AddDate(0, 0, -30).Format("2006-01-02T15:04:05")
	fresh := now.Format("2006-01-02T15:04:05")
	dir := inbox.CardsDir(ws)
	tk.WriteFile(t, filepath.Join(dir, "a.md"), card(fresh,
		item("网关会重试 3 次", "gw", "补充", "medium", ""),
		item("网关超时是 30 秒", "gw", "⚠ 与条目冲突", "high", "条目说 10 秒"),
		item("重试次数写在配置里", "gw", "补充", "high", ""),
		item("返回码 170 表示签名错", "gw", "补充", "medium", ""),
	))
	tk.WriteFile(t, filepath.Join(dir, "b.md"), card(old,
		item("网关会重试 3 次。", "gw", "补充", "medium", ""), // 和 a.md 的重复
		item("后端超时可以按 API 配", "gw", "补充", "low", ""),
		item("应该新建一个限流条目", "new", "补充", "medium", ""),
	))
	tk.WriteFile(t, filepath.Join(dir, "c.md"), card(fresh,
		item("偶尔会有人说起的低置信补充", "gw", "补充", "low", ""),
	))
	f := &fake{recheck: "new", verify: map[string]map[string]any{
		"网关会重试 3 次": {"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "Retry 返回 3",
			"sentence": "网关失败后重试 3 次（`Retry`）。"},
		"网关超时是 30 秒": {"verdict": "supported", "quotes": quote("const Timeout = 30 * time.Second"), "reason": "常量是 30 秒",
			"old": "网关调用后端的超时是 10 秒。", "new": "网关调用后端的超时是 30 秒。"},
		"重试次数写在配置里":     {"verdict": "supported", "quotes": quote("retries: 3 # 写在配置里"), "reason": "编造的引用"},
		"返回码 170 表示签名错": {"verdict": "refuted", "quotes": quote("package app"), "reason": "代码里没有 170"},
	}}

	tk.WriteFile(t, filepath.Join(dir, "d.md"), card(fresh, item("网关 170 是限流", "gw", "补充", "high", "")))
	f.verify["网关 170 是限流"] = map[string]any{"verdict": "refuted", "quotes": quote("func Retry() int { return 3 }"), "reason": "没有 170"}
	entryPath := filepath.Join(ws.Root, "packs/demo/references/gw.md")
	before := tk.ReadFile(t, entryPath)

	// 预演：不写任何东西
	tr := triage.New(ws, st, f.ask)
	tr.DryRun = true
	sum, err := tr.Run(nil)
	if err != nil || sum.Count("merge") != 1 || sum.Count("supersede") != 1 {
		t.Fatalf("dry run: %+v %v", sum, err)
	}
	if tk.ReadFile(t, entryPath) != before {
		t.Fatal("dry run must not write")
	}
	if _, err := os.Stat(ws.State(inbox.TriageLog)); err == nil {
		t.Fatal("dry run must not log")
	}

	// 观察档：不写，记下“本来会怎么做”；同一规则版本下第二次不再为同一条花 token
	obs := triage.New(ws, st, f.ask)
	obs.Observe = true
	if _, err := obs.Run(nil); err != nil {
		t.Fatal(err)
	}
	if tk.ReadFile(t, entryPath) != before {
		t.Fatal("observe must not write")
	}
	ds := decide.Load(ws).Decisions
	would := map[string]int{}
	for _, d := range ds {
		would[d.Would]++
	}
	if would["merge"] != 1 || would["supersede"] != 1 || would["archive"] != 2 {
		t.Fatalf("observed decisions: %v", would)
	}
	calls := f.calls
	obs = triage.New(ws, st, f.ask)
	obs.Observe = true
	if _, err := obs.Run(nil); err != nil {
		t.Fatal(err)
	}
	if f.calls-calls > 2 { // 只有没被记成决定的（搁置的新建要再找一次归属）可能再调
		t.Fatalf("second observe run should skip observed items, made %d calls", f.calls-calls)
	}

	sum, err = triage.New(ws, st, f.ask).Run(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"merge": 1, "supersede": 1, "archive": 2, "expire": 1, "dedupe": 1, "hold": 2, "human": 0}
	for k, n := range want {
		if sum.Count(k) != n {
			t.Errorf("%s: got %d want %d (%+v)", k, sum.Count(k), n, sum.Actions)
		}
	}
	body := tk.ReadFile(t, filepath.Join(ws.Root, "packs/demo/references/gw.md"))
	if !strings.Contains(body, "## 补充（自动核实）\n- 网关失败后重试 3 次（`Retry`）。（依据：`svc:app/handler.go`）") {
		t.Errorf("merge not written:\n%s", body)
	}
	if !strings.Contains(body, "超时是 30 秒") || strings.Contains(body, "10 秒") || !strings.HasPrefix(body, "---\ntitle: 网关超时") {
		t.Errorf("supersede not written:\n%s", body)
	}
	if strings.Contains(body, "配置里") {
		t.Error("a claim whose quote is not in the code must not be written")
	}
	logmd := tk.ReadFile(t, filepath.Join(ws.Root, "log.md"))
	if !strings.Contains(logmd, "triage-supersede | gw | agent") || !strings.Contains(logmd, "旧说法：网关调用后端的超时是 10 秒。") {
		t.Errorf("journal:\n%s", logmd)
	}
	if n := strings.Count(tk.Sh(t, ws.Root, "git", "log", "--oneline"), "codecairn triage"); n != 2 {
		t.Errorf("each write should be its own commit: %d", n)
	}
	if s := tk.Sh(t, ws.Root, "git", "status", "--porcelain"); s != "" {
		t.Errorf("KB should be clean after triage: %q", s)
	}

	// 核实不了的补充搁置、不写入也不打扰人：inbox 只剩还在等的低置信补充；全部处理掉的卡归档
	groups, _, _ := inbox.Pending(ws)
	var pending []string
	for _, g := range groups {
		for _, it := range g.Items {
			pending = append(pending, it.Claim)
		}
	}
	if len(pending) != 0 || inbox.Queued(ws) != 1 { // 只剩还在等别的会话印证的低置信补充，它不算人的待办
		t.Errorf("pending after triage: %v", pending)
	}
	if _, err := os.Stat(filepath.Join(dir, "done", "d.md")); err != nil {
		t.Error("a card whose claims were all handled should be archived")
	}

	// 第二次运行：不重复处理，不花钱
	calls = f.calls
	sum, _ = triage.New(ws, st, f.ask).Run(nil)
	if f.calls != calls || sum.Count("merge")+sum.Count("supersede")+sum.Count("human") != 0 {
		t.Errorf("second run should be a no-op: %+v calls %d→%d", sum.Actions, calls, f.calls)
	}

	// 撤回：git revert，结论回到待处理
	var commit string
	for _, line := range strings.Split(tk.ReadFile(t, ws.State(inbox.TriageLog)), "\n") {
		if strings.Contains(line, `"action":"supersede"`) {
			commit = line[strings.Index(line, `"commit":"`)+10:]
			commit = commit[:12]
		}
	}
	if _, err := triage.Undo(ws, commit); err != nil {
		t.Fatal(err)
	}
	body = tk.ReadFile(t, filepath.Join(ws.Root, "packs/demo/references/gw.md"))
	if !strings.Contains(body, "超时是 10 秒") || !strings.Contains(body, "重试 3 次") {
		t.Errorf("undo should revert only that change:\n%s", body)
	}
	found := false
	groups, _, _ = inbox.Pending(ws)
	for _, g := range groups {
		for _, it := range g.Items {
			found = found || strings.Contains(it.Claim, "30 秒")
		}
	}
	if !found {
		t.Error("undone claim should be pending again")
	}
	sum, _ = triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("supersede") != 0 {
		t.Error("undone claim must not be re-applied automatically")
	}
}

func TestTriageConflictNeedsAgreementAndCleanEntry(t *testing.T) {
	ws, st := setup(t)
	dir := inbox.CardsDir(ws)
	now := time.Now().Format("2006-01-02T15:04:05")
	tk.WriteFile(t, filepath.Join(dir, "a.md"), card(now, item("网关超时是 30 秒", "gw", "⚠ 与条目冲突", "high", "")))
	v := map[string]any{"verdict": "supported", "quotes": quote("const Timeout = 30 * time.Second"), "reason": "常量",
		"old": "网关调用后端的超时是 10 秒。", "new": "网关调用后端的超时是 30 秒。"}
	f := &fake{recheck: "unclear", verify: map[string]map[string]any{"网关超时是 30 秒": v}}
	sum, _ := triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("dispute") != 1 || !strings.Contains(sum.Actions[0].Reason, "独立复核") || sum.Actions[0].Commit == "" {
		t.Fatalf("disagreeing recheck should be noted in the entry, not handed to a human: %+v", sum.Actions)
	}
	if body := tk.ReadFile(t, filepath.Join(ws.Root, "packs/demo/references/gw.md")); !strings.Contains(body, "有出入（待复核）") ||
		!strings.Contains(body, "网关超时是 30 秒（") || !strings.Contains(body, "网关调用后端的超时是 10 秒。") {
		t.Fatalf("the dispute note should keep the old sentence and add the other claim:\n%s", body)
	}
	if _, _, total := inbox.Pending(ws); total != 0 {
		t.Errorf("nothing should be left for the human: %d", total)
	}

	// 条目有未提交的改动：不动它
	tk.WriteFile(t, filepath.Join(dir, "b.md"), card(now, item("网关会重试 3 次", "gw", "补充", "high", "")))
	p := filepath.Join(ws.Root, "packs/demo/references/gw.md")
	tk.WriteFile(t, p, tk.ReadFile(t, p)+"\n人正在改。\n")
	f.verify["网关会重试 3 次"] = map[string]any{"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "Retry", "sentence": "重试 3 次"}
	sum, _ = triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("defer") != 1 || !strings.Contains(sum.Actions[0].Reason, "未提交") || strings.Contains(tk.ReadFile(t, p), "补充（自动核实）") {
		t.Fatalf("dirty entry must not be touched: %+v", sum.Actions)
	}
	// 人提交了改动之后，下一次运行接着处理（没有因为“交给人”而被跳过）
	tk.Sh(t, ws.Root, "git", "commit", "-qam", "human edit")
	sum, _ = triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("merge") != 1 {
		t.Fatalf("deferred claim should be retried once the entry is committed: %+v", sum.Actions)
	}
}

func TestTriageArchiveNeedsConfirmedContradictionAndMergedCode(t *testing.T) {
	ws, st := setup(t)
	dir := inbox.CardsDir(ws)
	now := time.Now().Format("2006-01-02T15:04:05")
	tk.WriteFile(t, filepath.Join(dir, "a.md"), card(now, item("网关 170 是限流", "gw", "补充", "high", "")))
	refuted := map[string]any{"verdict": "refuted", "quotes": quote("func Retry() int { return 3 }"), "reason": "没有 170"}
	f := &fake{claimCheck: "unclear", verify: map[string]map[string]any{"网关 170 是限流": refuted}}
	sum, _ := triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("archive") != 0 || sum.Count("hold") != 1 {
		t.Fatalf("archive needs the recheck to confirm a contradiction: %+v", sum.Actions)
	}

	// 本地有没合进主分支的提交：候选可能说的是这些改动，不归档
	tk.WriteFile(t, filepath.Join(dir, "b.md"), card(now, item("网关 171 是熔断", "gw", "补充", "high", "")))
	f.verify["网关 171 是熔断"] = refuted
	f.claimCheck = "contradicts"
	local := ws.Repos["svc"]
	tk.Sh(t, local, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "wip")
	tk.WriteFile(t, filepath.Join(local, "other.go"), "package other\n") // 和引用无关的本地改动不算
	tk.Sh(t, local, "git", "add", "other.go")
	tk.Sh(t, local, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "unrelated")
	sum, _ = triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("archive") != 1 {
		t.Fatalf("unrelated local commits should not block the archive: %+v", sum.Actions)
	}
	tk.WriteFile(t, filepath.Join(dir, "c.md"), card(now, item("网关 172 是降级", "gw", "补充", "high", "")))
	f.verify["网关 172 是降级"] = refuted
	tk.WriteFile(t, filepath.Join(local, "app", "handler.go"), handler+"\n// wip\n")
	tk.Sh(t, local, "git", "add", "app/handler.go")
	tk.Sh(t, local, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "wip on handler")
	sum, _ = triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("archive") != 0 || !strings.Contains(sum.Actions[0].Reason, "还没合进主分支") {
		t.Fatalf("unmerged local work should go to a human: %+v", sum.Actions)
	}
}

func cardFrom(created, session string, lines ...string) string {
	return strings.Replace(card(created, lines...), "source: 会话 x\n", "source: 会话 x\nsource_key: "+session+"\n", 1)
}

// 来自记忆的候选：到提到过这个记忆文件的会话里找执行记录；读写记忆的命令不能当证据。
func TestTriageMemoryCardFindsSession(t *testing.T) {
	for name, run := range map[string]struct {
		cmd  string
		want string
	}{"实际执行过": {"curl --resolve sts.test:80:10.0.0.1 http://sts.test/", "merge"}, "只读过记忆": {"cat /kb/_inbox/memory/x/sts.md", "hold"}} {
		t.Run(name, func(t *testing.T) {
			ws, st := setup(t)
			dir := t.TempDir()
			hit, other := filepath.Join(dir, "s1abcdefgh.jsonl"), filepath.Join(dir, "s2.jsonl")
			tk.WriteFile(t, hit, `{"message":{"content":[{"type":"tool_use","id":"t0","name":"Write","input":{"file_path":"/kb/_inbox/memory/x/sts.md"}},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"`+run.cmd+`"}}]}}
{"message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"HTTP/1.1 200 OK"}]}}
`)
			tk.WriteFile(t, other, `{"message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"curl --resolve"}}]}}`+"\n")
			tk.WriteFile(t, ws.State("capture.jsonl"), `{"session_id":"s1abcdefgh","transcript_path":"`+hit+`"}`+"\n"+`{"session_id":"s2","transcript_path":"`+other+`"}`+"\n")
			tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), cardFrom(time.Now().Format("2006-01-02T15:04:05"), "/kb/_inbox/memory/x/sts.md",
				item("测 STS 要用 curl --resolve", "gw", "补充", "high", "")))
			f := &fake{verify: map[string]map[string]any{"测 STS 要用 curl --resolve": {"verdict": "unverifiable", "quotes": []any{}, "reason": "代码里没有", "kind": "procedure", "sentence": "句子"}},
				practice: map[string]any{"answer": "verified", "records": []any{2.0}, "reason": "执行成功", "sentence": "测 STS 用 curl --resolve 指定入口"}}
			sum, _ := triage.New(ws, st, f.ask).Run(nil)
			if sum.Count(run.want) != 1 {
				t.Fatalf("%+v", sum.Actions)
			}
			if run.want == "merge" && !strings.Contains(tk.ReadFile(t, filepath.Join(ws.Root, "packs/demo/references/gw.md")), "会话 s1abcdef（") {
				t.Fatal("要标明是哪个会话")
			}
		})
	}
}

func TestTriageNotInCode(t *testing.T) {
	ws, st := setup(t)
	dir := inbox.CardsDir(ws)
	now := time.Now()
	day := now.Format("2006-01-02T15:04:05")
	transcript := filepath.Join(t.TempDir(), "s1.jsonl")
	tk.WriteFile(t, transcript, strings.Join([]string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"curl --resolve sts.test:80:10.0.0.1 http://sts.test/"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"HTTP/1.1 200 OK"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"curl http://10.0.0.1/"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":"400 Bad Request"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t3","name":"Edit","input":{"file_path":"/x/export.py"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":"The file has been updated"}]}}`,
	}, "\n")+"\n")
	tk.WriteFile(t, ws.State("capture.jsonl"), `{"time":"2026-12-03T00:00:00Z","session_id":"s1","cwd":"/x","transcript_path":"`+transcript+`"}`+"\n")
	if ex := triage.Execs(transcript); len(ex) != 3 || ex[0].Output != "HTTP/1.1 200 OK" || !ex[1].IsError {
		t.Fatalf("execs: %+v", ex)
	}
	tk.WriteFile(t, filepath.Join(dir, "a.md"), cardFrom(day, "s1",
		item("测 STS 要用 curl --resolve", "gw", "补充", "high", ""),
		item("直接用 IP 测会 400", "gw", "补充", "high", ""),
		item("证书 2027-01-01 到期", "gw", "补充", "high", ""),
		item("导出脚本改用 es_headers", "gw", "补充", "high", ""),
	))
	unv := func(kind string) map[string]any {
		return map[string]any{"verdict": "unverifiable", "quotes": []any{}, "reason": "代码里没有", "kind": kind, "sentence": "句子"}
	}
	f := &fake{verify: map[string]map[string]any{
		"测 STS 要用 curl --resolve": unv("procedure"),
		"直接用 IP 测会 400":           unv("procedure"),
		"证书 2027-01-01 到期":        unv("runtime"),
	}}
	// 实操验证：第一条指认成功的记录 1；第二条指认报错的记录 2（程序要拒绝）
	f.practice = map[string]any{"answer": "verified", "records": []any{1.0}, "reason": "执行成功", "sentence": "测 STS 用 curl --resolve 指定入口"}
	tr := triage.New(ws, st, f.ask)
	ask := tr.Ask
	tr.Ask = func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		if strings.Contains(system, "会话里被实际验证过") && strings.Contains(prompt, "直接用 IP") {
			return map[string]any{"answer": "verified", "records": []any{2.0}, "reason": "看起来"}, 0
		}
		if strings.Contains(system, "会话里被实际验证过") && strings.Contains(prompt, "es_headers") {
			if strings.Contains(prompt, "/x/export.py") {
				panic("edits must not be offered as execution records")
			}
			return map[string]any{"answer": "verified", "records": []any{3.0}, "reason": "改了代码"}, 0
		}
		return ask(system, prompt, schema, repos)
	}
	sum, _ := tr.Run(nil)
	if sum.Count("merge") != 2 || sum.Count("hold") != 2 || sum.Count("human") != 0 {
		t.Fatalf("%+v", sum.Actions)
	}
	body := tk.ReadFile(t, filepath.Join(ws.Root, "packs/demo/references/gw.md"))
	if !strings.Contains(body, "测 STS 用 curl --resolve 指定入口（依据：实操验证，会话 s1") || !strings.Contains(body, "`curl --resolve sts.test:80:10.0.0.1 http://sts.test/`") {
		t.Errorf("practice merge:\n%s", body)
	}
	if !strings.Contains(body, "（依据：运行时现状，以当日实测为准；会话 s1") {
		t.Errorf("runtime merge:\n%s", body)
	}
	for _, a := range sum.Actions {
		if a.Action == "hold" && !strings.Contains(a.Reason, "操作步骤：模型指认的执行记录") && !strings.Contains(a.Reason, "es_headers") && a.Item.Claim != "导出脚本改用 es_headers" {
			t.Errorf("error record must not count as verified: %s", a.Reason)
		}
	}
}

func TestTriageRuntimeHumanExpires(t *testing.T) {
	ws, st := setup(t)
	ws.Settings.Triage.Runtime = "human"
	dir := inbox.CardsDir(ws)
	tk.WriteFile(t, filepath.Join(dir, "a.md"), card(time.Now().Format("2006-01-02T15:04:05"), item("证书 2027-01-01 到期", "gw", "补充", "high", "")))
	f := &fake{verify: map[string]map[string]any{"证书 2027-01-01 到期": {"verdict": "unverifiable", "quotes": []any{}, "reason": "现状", "kind": "runtime"}}}
	sum, _ := triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("human") != 1 || !strings.HasPrefix(sum.Actions[0].Reason, "运行时现状：") {
		t.Fatalf("%+v", sum.Actions)
	}
	tr := triage.New(ws, st, f.ask)
	tr.Now = func() time.Time { return time.Now().AddDate(0, 0, 31) }
	sum, _ = tr.Run(nil)
	if sum.Count("expire") != 1 {
		t.Fatalf("runtime facts nobody handled should expire: %+v", sum.Actions)
	}
	if _, _, total := inbox.Pending(ws); total != 0 {
		t.Errorf("expired runtime fact still pending: %d", total)
	}
}

func TestTriageCountsTowardMonthlyBudget(t *testing.T) {
	ws, st := setup(t)
	ws.Settings.Distill.MonthlyBudgetUSD = 0.015 // 一次核实 0.01，第二条前就到上限
	dir := inbox.CardsDir(ws)
	now := time.Now().Format("2006-01-02T15:04:05")
	tk.WriteFile(t, filepath.Join(dir, "a.md"), card(now, item("甲事实一二三", "gw", "补充", "high", ""), item("乙事实四五六", "gw", "补充", "high", "")))
	f := &fake{verify: map[string]map[string]any{}}
	sum, _ := triage.New(ws, st, f.ask).Run(nil)
	if sum.Skipped != 1 || len(sum.Actions) != 1 {
		t.Fatalf("budget should stop the second verification: skipped %d %+v", sum.Skipped, sum.Actions)
	}
	if got := distill.MonthSpent(ws, time.Now()); got < 0.009 {
		t.Errorf("triage cost should count toward the month: %v", got)
	}
}

func TestTriageRoutesNewToExistingEntry(t *testing.T) {
	ws, st := setup(t)
	dir := inbox.CardsDir(ws)
	now := time.Now().Format("2006-01-02T15:04:05")
	tk.WriteFile(t, filepath.Join(dir, "a.md"), card(now,
		item("网关失败会重试 3 次", "new", "补充", "high", ""),
		item("限流放在独立服务里", "new", "补充", "high", ""),
		item("网关 v2 走新的鉴权", "new", "补充", "high", ""),
	))
	f := &fake{verify: map[string]map[string]any{
		"网关失败会重试 3 次": {"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "Retry", "sentence": "失败重试 3 次"},
	}}
	ws.Settings.Triage.NewEntries = "hold"
	tr := triage.New(ws, st, f.ask)
	ask := tr.Ask
	tr.Ask = func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		if strings.Contains(system, "找归属") {
			if !strings.Contains(prompt, "- gw（包 demo）") {
				panic("route should list the entries")
			}
			switch {
			case strings.Contains(prompt, "重试"):
				return map[string]any{"entry": "gw", "reason": "讲网关"}, 0.001
			case strings.Contains(prompt, "v2"):
				return map[string]any{"entry": "gw-v2", "reason": "编的"}, 0.001
			}
			return map[string]any{"entry": "", "reason": "没有讲限流的条目"}, 0.001
		}
		return ask(system, prompt, schema, repos)
	}
	sum, _ := tr.Run(nil)
	if sum.Count("merge") != 1 || sum.Count("hold") != 2 || sum.Count("human") != 0 {
		t.Fatalf("%+v", sum.Actions)
	}
	if !strings.Contains(tk.ReadFile(t, filepath.Join(ws.Root, "packs/demo/references/gw.md")), "失败重试 3 次") {
		t.Error("routed claim should be merged into the existing entry")
	}
	for _, a := range sum.Actions {
		if a.Item.Claim == "网关 v2 走新的鉴权" && !strings.Contains(a.Reason, "不存在") {
			t.Errorf("a made-up entry id must be rejected: %s", a.Reason)
		}
	}
	if _, _, total := inbox.Pending(ws); total != 0 {
		t.Errorf("nothing should be left for the human: %d", total)
	}
}

func TestTriageResettlesOldHumanRecords(t *testing.T) {
	ws, st := setup(t)
	dir := inbox.CardsDir(ws)
	now := time.Now().Format("2006-01-02T15:04:05")
	tk.WriteFile(t, filepath.Join(dir, "a.md"), card(now,
		item("网关会重试 3 次", "gw", "补充", "high", ""),
		item("网关超时是 30 秒", "gw", "⚠ 与条目冲突", "high", ""),
		item("网关 v2 走新鉴权", "gw", "补充", "high", ""),
		item("该有个限流条目", "new", "补充", "low", ""),
	))
	for claim, reason := range map[string]string{
		"该有个限流条目":   "建议新建条目，需要人决定放哪里、怎么写",
		"网关会重试 3 次": "代码里查不到依据：没找到", "网关超时是 30 秒": "代码支持新说法，但独立复核没有同意（unclear）",
		"网关 v2 走新鉴权": "条目有未提交的改动，没有自动写入（核实通过：x）"} {
		ledger.Append(ws, inbox.TriageLog, map[string]any{"time": ledger.UTC(), "id": inbox.ClaimID("a.md", claim), "card": "a.md", "target": "gw", "claim": claim, "action": "human", "reason": reason})
	}
	f := &fake{verify: map[string]map[string]any{
		"网关 v2 走新鉴权": {"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "x", "sentence": "v2 走新鉴权"}}}
	sum, _ := triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("hold") != 2 || sum.Count("merge") != 1 || sum.Count("dispute") != 1 {
		t.Fatalf("old additions should be held, the dirty one retried, the conflict noted: %+v", sum.Actions)
	}
	if _, _, total := inbox.Pending(ws); total != 0 {
		t.Errorf("nothing should stay with the human: %d", total)
	}
}

func TestTriageConflictsHumanModeKeepsHuman(t *testing.T) {
	ws, st := setup(t)
	ws.Settings.Triage.Conflicts = "human"
	now := time.Now().Format("2006-01-02T15:04:05")
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(now, item("网关超时是 30 秒", "gw", "⚠ 与条目冲突", "high", "")))
	f := &fake{recheck: "unclear", verify: map[string]map[string]any{"网关超时是 30 秒": {"verdict": "supported",
		"quotes": quote("const Timeout = 30 * time.Second"), "reason": "常量", "old": "网关调用后端的超时是 10 秒。", "new": "30 秒"}}}
	if sum, _ := triage.New(ws, st, f.ask).Run(nil); sum.Count("human") != 1 {
		t.Fatalf("triage.conflicts: human should still hand it over: %+v", sum.Actions)
	}
}

func TestTriageCreatesNewEntriesAndPromotesDrafts(t *testing.T) {
	ws, st := setup(t)
	now := time.Now().Format("2006-01-02T15:04:05")
	ledger.Append(ws, "capture.jsonl", map[string]any{"session_id": "s1", "cwd": filepath.Join(ws.Repos["svc"], "app"), "transcript_path": "/nope"})
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), "---\nstatus: pending\nsource: 会话 s1\nsource_key: s1\ncreated: "+now+
		"\ntargets: [new]\n---\n\n# 候选\n\n"+item("网关的重试次数固定为 3", "new", "补充", "high", "")+"\n"+item("限流阈值是 100 QPS", "new", "补充", "high", "")+"\n")
	f := &fake{verify: map[string]map[string]any{
		"网关的重试次数固定为 3": {"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "Retry", "sentence": "网关失败重试固定 3 次。"},
	}}
	tr := triage.New(ws, st, f.ask)
	ask := tr.Ask
	placed := 0
	tr.Ask = func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		switch {
		case strings.Contains(system, "找归属"):
			return map[string]any{"entry": "", "reason": "没有合适的"}, 0.001
		case strings.Contains(system, "新建一个条目"):
			if !strings.Contains(prompt, "包 demo") || !strings.Contains(prompt, "来自仓库：svc") {
				panic("place should see the packs and the source repo: " + prompt)
			}
			placed++
			if strings.Contains(prompt, "重试") {
				return map[string]any{"pack": "demo", "id": "GW Retry!", "name": "重试", "title": "网关重试次数", "kind": "fact", "triggers": []any{"重试"}}, 0.001
			}
			return map[string]any{"pack": "demo", "id": "gw-ratelimit", "name": "限流", "title": "限流阈值", "kind": "nope"}, 0.001
		}
		return ask(system, prompt, schema, repos)
	}
	sum, _ := tr.Run(nil)
	if sum.Count("create") != 1 || sum.Count("draft") != 1 || placed != 2 {
		t.Fatalf("one verified entry and one draft expected: %+v", sum.Actions)
	}
	ok := tk.ReadFile(t, filepath.Join(ws.Root, "packs/demo/references/gw-retry.md"))
	if !strings.Contains(ok, "status: verified") || !strings.Contains(ok, "网关失败重试固定 3 次。") || !strings.Contains(ok, "repo: svc") ||
		!strings.Contains(ok, "app/handler.go") || !strings.Contains(ok, "triggers: [重试]") {
		t.Fatalf("verified entry:\n%s", ok)
	}
	draft := filepath.Join(ws.Root, "packs/demo/references/gw-ratelimit.md")
	d := tk.ReadFile(t, draft)
	if !strings.Contains(d, "status: draft") || !strings.Contains(d, "## 待核实\n\n- 限流阈值是 100 QPS") || !strings.Contains(d, "source_repo: svc") || !strings.Contains(d, "kind: fact") {
		t.Fatalf("draft entry:\n%s", d)
	}
	if out := tk.Sh(t, ws.Root, "git", "status", "--porcelain", "--", "packs"); strings.TrimSpace(out) != "" {
		t.Errorf("new entries should be committed: %s", out)
	}
	// 同一次运行里刚核实过的草稿说法不再重复核实；之后代码支持了，下一次运行转正
	calls := f.calls
	if sum, _ := tr.Run(nil); len(sum.Actions) != 0 || f.calls != calls {
		t.Fatalf("draft line just checked should not be re-verified: %+v", sum.Actions)
	}
	tk.WriteFile(t, draft, strings.Replace(d, "- 限流阈值是 100 QPS", "- 限流阈值是 100 QPS\n- 网关会重试 3 次", 1))
	tk.Sh(t, ws.Root, "git", "commit", "-qam", "more")
	f.verify["网关会重试 3 次"] = map[string]any{"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "Retry", "sentence": "重试 3 次"}
	sum, _ = tr.Run(nil)
	if sum.Count("merge") != 1 {
		t.Fatalf("a supported draft line should be merged: %+v", sum.Actions)
	}
	d = tk.ReadFile(t, draft)
	if strings.Contains(d, "- 网关会重试 3 次\n") || !strings.Contains(d, "status: draft") || !strings.Contains(d, "限流阈值是 100 QPS") {
		t.Fatalf("the verified line moves out of 待核实, the draft stays a draft while lines remain:\n%s", d)
	}
	// 剩下的一条也核实通过：转正，“待核实”一节去掉
	tk.Sh(t, ws.Root, "git", "commit", "-qam", "x", "--allow-empty")
	ledger.Append(ws, inbox.TriageLog, map[string]any{"time": ledger.UTC(), "id": "x", "action": "noop"})
	f.verify["限流阈值是 100 QPS"] = map[string]any{"verdict": "supported", "quotes": quote("const Timeout = 30 * time.Second"), "reason": "x", "sentence": "限流 100"}
	tk.WriteFile(t, draft, strings.Replace(d, "- 限流阈值是 100 QPS", "- 限流阈值是 100 QPS。", 1))
	tk.Sh(t, ws.Root, "git", "commit", "-qam", "reword")
	sum, _ = tr.Run(nil)
	if sum.Count("promote") != 1 {
		t.Fatalf("last pending line verified should promote the draft: %+v", sum.Actions)
	}
	d = tk.ReadFile(t, draft)
	if !strings.Contains(d, "status: verified") || strings.Contains(d, "待核实") {
		t.Fatalf("promoted entry:\n%s", d)
	}
}

func TestTriageNewProjectGetsItsOwnPack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ws, st := setup(t)
	u2 := tk.NewUpstream(t)
	biz := filepath.Dir(u2.Local)
	ws.Repos["billing"] = u2.Local
	ws.Projects["billing-biz"], ws.ProjectOrder = biz, append(ws.ProjectOrder, "billing-biz")
	now := time.Now().Format("2006-01-02T15:04:05")
	ledger.Append(ws, "capture.jsonl", map[string]any{"session_id": "s2", "cwd": u2.Local, "transcript_path": "/nope"})
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), "---\nstatus: pending\nsource: 会话 s2\nsource_key: s2\ncreated: "+now+
		"\ntargets: [new]\n---\n\n# 候选\n\n"+item("账单按自然月出", "new", "补充", "high", "")+"\n")
	tr := triage.New(ws, st, (&fake{}).ask)
	ask := tr.Ask
	tr.Ask = func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		switch {
		case strings.Contains(system, "找归属"):
			return map[string]any{"entry": "", "reason": "没有"}, 0.001
		case strings.Contains(system, "新建一个条目"):
			if !strings.Contains(prompt, "pack 必须填 billing-biz") || !strings.Contains(prompt, "前缀 bi") {
				panic("a new project should get a new pack: " + prompt)
			}
			return map[string]any{"pack": "demo", "id": "cycle-month", "name": "账期", "title": "账单周期", "kind": "fact"}, 0.001
		}
		return ask(system, prompt, schema, repos)
	}
	sum, _ := tr.Run(nil)
	if sum.Count("draft") != 1 || sum.Actions[0].NewPack != "billing-biz" {
		t.Fatalf("new project → new pack with a draft: %+v", sum.Actions)
	}
	if !core.IsFile(filepath.Join(ws.Root, "packs/billing-biz/references/bi-cycle-month.md")) ||
		!strings.Contains(tk.ReadFile(t, filepath.Join(ws.Root, "packs/billing-biz/SKILL.md")), "billing-biz 项目的工程知识") {
		t.Fatal("pack and entry should be created")
	}
	ws2, err := core.NewWorkspace(ws.Root, nil)
	if err != nil || ws2.PackNaming("billing-biz").Prefix != "bi" {
		t.Fatalf("prefix should be written to codecairn.yml: %v %+v", err, ws2.Settings.Naming)
	}
	if out := tk.Sh(t, ws.Root, "git", "status", "--porcelain"); strings.TrimSpace(out) != "" {
		t.Errorf("everything should be committed: %s", out)
	}
	if _, err := os.Lstat(filepath.Join(os.Getenv("HOME"), ".claude/skills/billing-biz")); err != nil {
		t.Errorf("new pack should be linked for agents: %v", err)
	}
}

func TestVerifiedMergeStaysOutsideDispute(t *testing.T) {
	ws, st := setup(t)
	path := filepath.Join(ws.PacksDir(), "demo/references/gw.md")
	tk.WriteFile(t, path, tk.ReadFile(t, path)+"\n## 补充（自动核实）\n\n- 先前的结论\n\n## 有出入（待复核）\n\n- 等待核实的事\n")
	tk.Sh(t, ws.Root, "git", "add", "-A")
	tk.Sh(t, ws.Root, "git", "commit", "-qm", "both sections")
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "one.md"), card(time.Now().Format("2006-01-02T15:04:05"), item("网关会重试 3 次", "gw", "补充", "high", "")))
	f := &fake{verify: map[string]map[string]any{"网关会重试 3 次": {"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "Retry", "sentence": "网关失败后重试 3 次。"}}}
	if _, err := triage.New(ws, st, f.ask).Run(nil); err != nil {
		t.Fatal(err)
	}
	b := tk.ReadFile(t, path)
	if !strings.Contains(strings.Split(b, "## 有出入（待复核）")[0], "网关失败后重试 3 次。") {
		t.Fatal("verified addition in wrong section", b)
	}
}

// 第一遍判断不了、模型点了另一个登记仓库的名：带上它重查一遍，重查的仓库和花费记进分诊日志
func TestTriageRetryIsLogged(t *testing.T) {
	ws, _ := setup(t)
	auth := tk.NewUpstream(t)
	auth.Push("sign/sign.go", "package sign\n", "sign")
	tk.WriteFile(t, filepath.Join(ws.Root, "repos.conf"), "svc = "+ws.Repos["svc"]+"\nauth-svc = "+auth.Local+"\n")
	ws, st := tk.Open(t, ws.Root)
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(time.Now().Format("2006-01-02T15:04:05"), item("签名在别的服务里校验", "gw", "补充", "high", "")))
	calls := 0
	tr := triage.New(ws, st, func(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
		if !strings.Contains(prompt, "候选事实：签名在别的服务里校验") {
			return map[string]any{"answer": "not_verified", "records": []any{}, "reason": "无"}, 0.001
		}
		calls++
		if len(repos) == 1 {
			return map[string]any{"verdict": "unverifiable", "quotes": []any{}, "reason": "依据在 auth-svc 仓库里", "kind": "code"}, 0.01
		}
		return map[string]any{"verdict": "unverifiable", "quotes": []any{}, "reason": "还是没找到", "kind": "code"}, 0.02
	})
	if _, err := tr.Run(nil); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("要重查一遍：%d", calls)
	}
	found := false
	for _, l := range strings.Split(tk.ReadFile(t, ws.State(inbox.TriageLog)), "\n") {
		if strings.Contains(l, `"retry_repos":["auth-svc"]`) && strings.Contains(l, `"retry_cost_usd":0.02`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("重查要记进分诊日志：\n%s", tk.ReadFile(t, ws.State(inbox.TriageLog)))
	}
}

// 草稿不知道来自哪个仓库时，到同一个包其他条目锚定的仓库里核实；转正时补上锚点，以后代码变了巡检能发现。
// 草稿排在候选前面：候选积压、用完条数上限时也轮得到。
func TestDraftState(t *testing.T) {
	ws, st := setup(t)
	for id, body := range map[string]string{"gw-a": "## 待核实\n\n- 失败会重试 9 次\n", "gw-b": "正文\n"} {
		tk.WriteFile(t, filepath.Join(ws.Root, "packs/demo/references/"+id+".md"), "---\ntitle: 重试\nstatus: draft\nsource_repo: svc\nanchors: []\n---\n\n"+body)
	}
	tk.Sh(t, ws.Root, "git", "add", "-A")
	tk.Sh(t, ws.Root, "git", "commit", "-qm", "draft")
	state := func(id string) string { return triage.DraftState(ws, st)[id] }
	ws.Settings.Triage.Mode = "off"
	if s := state("gw-a"); s != "" {
		t.Fatalf("自动分诊关着，草稿要人看: %q", s)
	}
	ws.Settings.Triage.Mode = "auto"
	if s := state("gw-a"); s != "auto" {
		t.Fatalf("没核实过的草稿等巡检: %q", s)
	}
	f := &fake{verify: map[string]map[string]any{
		"失败会重试 9 次": {"verdict": "not_in_code", "kind": "code", "quotes": []any{}, "reason": "没找到"},
	}}
	triage.New(ws, st, f.ask).Run(nil)
	if s := state("gw-a"); s != "done" {
		t.Fatalf("核实过没通过: %q", s)
	}
	if s := state("gw-b"); s != "" {
		t.Fatalf("没有待核实说法的草稿要人看: %q", s)
	}
}

func TestDraftWithoutRepoIsVerifiedInPackRepos(t *testing.T) {
	ws, st := setup(t)
	draft := filepath.Join(ws.Root, "packs/demo/references/gw-retry.md")
	tk.WriteFile(t, draft, "---\ntitle: 重试次数\nstatus: draft\nanchors: []             # 讲的是哪段代码\n---\n\n## 待核实\n\n- 失败会重试 3 次\n")
	tk.Sh(t, ws.Root, "git", "add", "-A")
	tk.Sh(t, ws.Root, "git", "commit", "-qm", "draft")
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(time.Now().Format("2006-01-02T15:04:05"), item("别的说法", "gw", "补充", "high", "")))
	ws.Settings.Triage.MaxItems = 1
	f := &fake{verify: map[string]map[string]any{
		"失败会重试 3 次": {"verdict": "supported", "quotes": quote("func Retry() int { return 3 }"), "reason": "Retry", "sentence": "失败重试固定 3 次。"},
	}}
	sum, _ := triage.New(ws, st, f.ask).Run(nil)
	if sum.Count("promote") != 1 || sum.Skipped != 1 {
		t.Fatalf("draft should be verified first and promoted: %+v", sum)
	}
	d := tk.ReadFile(t, draft)
	if !strings.Contains(d, "status: verified") || strings.Contains(d, "anchors: []") {
		t.Fatalf("promoted entry:\n%s", d)
	}
	e, err := st.Find("gw-retry")
	if err != nil || len(e.Anchors) != 1 || e.Anchors[0].Repo != "svc" || e.Anchors[0].Verified == "" || strings.Join(e.Anchors[0].Paths, ",") != "app/handler.go" {
		t.Fatalf("anchors = %+v %v", e, err)
	}
}
