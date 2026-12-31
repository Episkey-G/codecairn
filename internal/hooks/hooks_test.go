package hooks_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/agent"
	"github.com/Episkey-G/codecairn/internal/claim"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/install"
	"github.com/Episkey-G/codecairn/internal/match"
	"github.com/Episkey-G/codecairn/internal/render"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const entry = `---
title: 网关签名校验
type: ref
kind: pitfall
status: verified
verified_at: 2026-01-01
triggers: [签名校验]
symptoms: ["返回 170 签名错误"]
anchors:
  - repo: gw
    paths: [internal/auth/**]
    verified: abc
---
正文
`

// noSteer 关掉每会话一次的引导语，别的测试只看条目提示；引导语单独测（TestSteerOncePerSession）。
const noSteer = "route:\n  steer: \"off\"\n"

func setup(t *testing.T) (*core.Workspace, *core.Store, string, string) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	gw := filepath.Join(proj, "gateway")
	_ = os.MkdirAll(filepath.Join(gw, ".git"), 0o755)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"gw": gw, "@proj": proj},
		map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: entry}, noSteer)
	ws, st := tk.Open(t, root)
	if _, err := index.WriteIndexes(st); err != nil {
		t.Fatal(err)
	}
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	return ws, st, gw, base
}

func hook(t *testing.T, kind string, payload any, root string) string {
	t.Helper()
	data, _ := json.Marshal(payload)
	var out bytes.Buffer
	hooks.Run(kind, bytes.NewReader(data), &out, "claude", root)
	return out.String()
}

func ctx(t *testing.T, out string) (string, string) {
	t.Helper()
	var o struct {
		H struct {
			Name string `json:"hookEventName"`
			Ctx  string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("bad output %q: %v", out, err)
	}
	return o.H.Name, o.H.Ctx
}

func TestPromptHintOncePerSession(t *testing.T) {
	ws, _, _, _ := setup(t)
	p := map[string]any{"session_id": "s", "prompt": "接口返回 170 签名错误怎么办"}
	name, c := ctx(t, hook(t, "prompt", p, ws.Root))
	if name != "UserPromptSubmit" || !strings.Contains(c, "references/sig.md") {
		t.Fatalf("%s %s", name, c)
	}
	if out := hook(t, "prompt", p, ws.Root); out != "" {
		t.Fatalf("second time should be silent: %s", out)
	}
	lines := strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n")
	var first, second map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &first)
	_ = json.Unmarshal([]byte(lines[1]), &second)
	if !reflect.DeepEqual(first["ids"], []any{"sig"}) || second["skipped_seen"] != float64(1) {
		t.Fatalf("log: %v / %v", first, second)
	}
}

func TestPromptHintAgainAfterCompact(t *testing.T) {
	ws, _, _, _ := setup(t)
	p := map[string]any{"session_id": "s", "prompt": "接口返回 170 签名错误怎么办"}
	if _, c := ctx(t, hook(t, "prompt", p, ws.Root)); !strings.Contains(c, "references/sig.md") {
		t.Fatal(c)
	}
	// 普通的 resume 不清记录
	hook(t, "session", map[string]any{"session_id": "s", "source": "resume", "hook_event_name": "SessionStart"}, ws.Root)
	if out := hook(t, "prompt", p, ws.Root); out != "" {
		t.Fatalf("resume 后仍应去重: %s", out)
	}
	// 同步的 compact hook：不是压缩时不动记录
	if out := hook(t, "compact", map[string]any{"session_id": "s", "source": "startup", "hook_event_name": "SessionStart"}, ws.Root); out != "" {
		t.Fatalf("compact hook 不输出：%q", out)
	}
	if out := hook(t, "prompt", p, ws.Root); out != "" {
		t.Fatalf("startup 不清记录: %s", out)
	}
	// 压缩后条目正文已不在上下文里，要能再提示一次，之后照常去重；同步 hook 和旧的异步 session hook 都能清
	for _, kind := range []string{"compact", "session"} {
		hook(t, kind, map[string]any{"session_id": "s", "source": "compact", "hook_event_name": "SessionStart"}, ws.Root)
		if _, c := ctx(t, hook(t, "prompt", p, ws.Root)); !strings.Contains(c, "references/sig.md") {
			t.Fatalf("%s: compact 后应再提示: %s", kind, c)
		}
		if out := hook(t, "prompt", p, ws.Root); out != "" {
			t.Fatalf("%s: 再提示后应去重: %s", kind, out)
		}
	}
}

func TestToolHookReadEditAndWorktree(t *testing.T) {
	ws, _, gw, _ := setup(t)
	f := gw + "/internal/auth/chain.go"
	_, c := ctx(t, hook(t, "tool", map[string]any{"session_id": "a", "tool_name": "Read", "tool_input": map[string]any{"file_path": f}}, ws.Root))
	if !strings.Contains(c, "references/sig.md") || strings.Contains(c, "codecairn brief") {
		t.Fatalf("read: %s", c)
	}
	_, c = ctx(t, hook(t, "tool", map[string]any{"session_id": "a", "tool_name": "Edit", "tool_input": map[string]any{"file_path": f}}, ws.Root))
	if !strings.Contains(c, "你要改的代码") || !strings.Contains(c, "codecairn brief gw:internal/auth/chain.go") || !strings.Contains(c, "codecairn review") {
		t.Fatalf("edit after read should hint again with brief: %s", c)
	}
	if out := hook(t, "tool", map[string]any{"session_id": "a", "tool_name": "Edit", "tool_input": map[string]any{"file_path": f}}, ws.Root); out != "" {
		t.Fatal("second edit should be silent")
	}
	_, c = ctx(t, hook(t, "tool", map[string]any{"session_id": "b", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": "/elsewhere/wt/gateway/internal/auth/x.go"}}, ws.Root))
	if !strings.Contains(c, "references/sig.md") {
		t.Fatalf("worktree: %s", c)
	}
	if out := hook(t, "tool", map[string]any{"session_id": "c", "tool_name": "Read", "tool_input": map[string]any{"file_path": gw + "/cmd/main.go"}}, ws.Root); out != "" {
		t.Fatalf("unanchored file: %s", out)
	}
}

func TestHookFailsOpen(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(core.EnvRoot, "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	if out := hook(t, "prompt", map[string]any{"prompt": "随便问问随便问问"}, filepath.Join(dir, "nope")); out != "" {
		t.Fatal(out)
	}
	var out bytes.Buffer
	hooks.Run("prompt", strings.NewReader("not json"), &out, "claude", dir)
	if out.Len() != 0 {
		t.Fatal(out.String())
	}
}

func TestCaptureAndInstructions(t *testing.T) {
	ws, _, _, _ := setup(t)
	hook(t, "stop", map[string]any{"session_id": "s", "cwd": "/x", "transcript_path": "/x/t.jsonl"}, ws.Root)
	if !strings.Contains(tk.ReadFile(t, ws.State("capture.jsonl")), `"transcript_path":"/x/t.jsonl"`) {
		t.Fatal("capture")
	}
	t.Setenv("CODECAIRN_DISTILL", "1")
	hook(t, "stop", map[string]any{"session_id": "s2", "transcript_path": "/y"}, ws.Root)
	if n := strings.Count(tk.ReadFile(t, ws.State("capture.jsonl")), "\n"); n != 1 {
		t.Fatalf("distill runs must not be captured: %d", n)
	}
	hook(t, "instructions", map[string]any{"session_id": "s", "file_path": "/r.md", "load_reason": "path_glob_match"}, ws.Root)
	if !strings.Contains(tk.ReadFile(t, ws.State("instructions-loaded.jsonl")), `"load_reason":"path_glob_match"`) {
		t.Fatal("instructions")
	}
}

func TestInstallLinksRulesAndRelinksAfterMove(t *testing.T) {
	ws, st, _, base := setup(t)
	skills := filepath.Join(base, "skills")
	ws.Settings.SkillDirs = []string{skills}
	rdir := filepath.Join(base, "proj", ".claude", "rules")
	tk.WriteFile(t, filepath.Join(rdir, "cairn-old-gone.md"), "<!-- generated by codecairn install; do not edit. -->")
	tk.WriteFile(t, filepath.Join(rdir, "cairn-mine.md"), "hand written")
	_ = os.MkdirAll(skills, 0o755)
	_ = os.Symlink("/somewhere/else/other", filepath.Join(skills, "other"))
	msgs, err := install.Install(ws, st)
	if err != nil {
		t.Fatal(err)
	}
	if dest, _ := os.Readlink(filepath.Join(skills, "demo")); dest != filepath.Join(ws.PacksDir(), "demo") {
		t.Fatalf("link: %s", dest)
	}
	items, _ := os.ReadDir(rdir)
	var names []string
	for _, it := range items {
		names = append(names, it.Name())
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"cairn-demo-sig.md", "cairn-mine.md"}) { // 只清理自己生成的
		t.Fatalf("rules: %v", names)
	}
	rule := tk.ReadFile(t, filepath.Join(rdir, "cairn-demo-sig.md"))
	if !strings.Contains(rule, `"gateway/internal/auth/**"`) || !strings.Contains(rule, `"**/gateway/internal/auth/**"`) {
		t.Fatalf("rule globs: %s", rule)
	}
	if !strings.Contains(strings.Join(msgs, "\n"), "指针") {
		t.Fatal(msgs)
	}
	skill := tk.ReadFile(t, filepath.Join(ws.PacksDir(), "demo", "SKILL.md"))
	if !strings.Contains(skill, "## 坑和不变量") || !strings.Contains(skill, "## 现象索引") {
		t.Fatal(skill)
	}
	// 现象表在 SYMPTOMS.md，SKILL.md 只留一句指针
	if strings.Contains(skill, "| 看到这些 |") || !strings.Contains(skill, "(SYMPTOMS.md)") {
		t.Fatalf("SKILL.md should only point to SYMPTOMS.md: %s", skill)
	}
	if sym := tk.ReadFile(t, filepath.Join(ws.PacksDir(), "demo", "SYMPTOMS.md")); !strings.Contains(sym, "| 返回 170 签名错误 | [sig](references/sig.md) |") {
		t.Fatalf("SYMPTOMS.md: %s", sym)
	}
	// 知识库搬家：旧链接改指到当前位置；别人的链接不动
	_ = os.Remove(filepath.Join(skills, "demo"))
	_ = os.Symlink("/old/place/kb/packs/demo", filepath.Join(skills, "demo"))
	msgs = install.LinkSkills(ws, []string{"demo"})
	if dest, _ := os.Readlink(filepath.Join(skills, "demo")); dest != filepath.Join(ws.PacksDir(), "demo") || !strings.HasPrefix(msgs[0], "更新") {
		t.Fatalf("relink: %s %v", dest, msgs)
	}
	if dest, _ := os.Readlink(filepath.Join(skills, "other")); dest != "/somewhere/else/other" {
		t.Fatal("foreign link touched")
	}
}

func TestRenderBudgetAndFreshness(t *testing.T) {
	var items []render.Item
	for i := 0; i < 10; i++ {
		items = append(items, render.Item{Entry: &match.Entry{Pack: "p", ID: "e" + string(rune('0'+i)), Title: strings.Repeat("标题", 20)}, Note: "依据"})
	}
	text := render.Hint(items, "测试", nil, 400, "")
	if n := len([]rune(text)); n > 400 || strings.Count(text, "- skill") >= 10 || strings.Contains(text, "…") {
		t.Fatalf("budget: %d runes\n%s", n, text)
	}
	one := []render.Item{{Entry: &match.Entry{Pack: "p", ID: "e", Title: "t"}, Note: "why"}}
	st := map[string]fresh.EntryStatus{"e": {Status: "CHANGED", CheckedAt: "2026-12-01T10:00:00", Anchors: []fresh.AnchorStatus{{Commits: 2}}}}
	if !strings.Contains(render.Hint(one, "r", st, 0, ""), "2 个提交") {
		t.Error("changed note")
	}
	if strings.Contains(render.Hint(one, "r", map[string]fresh.EntryStatus{"e": {Status: "FRESH"}}, 0, ""), "巡检") {
		t.Error("fresh should add nothing")
	}
}

func TestHooksConfigSnippet(t *testing.T) {
	b, _ := index.MarshalJSON(agent.HooksConfig("/x/codecairn"), "  ")
	var cfg map[string]map[string][]map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	h := cfg["hooks"]
	if !strings.HasPrefix(h["PostToolUse"][0]["matcher"].(string), "Bash|Grep") {
		t.Error("matcher")
	}
	stop := h["Stop"][0]["hooks"].([]any)[0].(map[string]any)
	if stop["async"] != true || stop["command"] != "/x/codecairn hook stop" {
		t.Errorf("stop: %v", stop)
	}
	ans := h["Stop"][0]["hooks"].([]any)[1].(map[string]any)
	if ans["async"] != nil || ans["command"] != "/x/codecairn hook answer" { // 异步 hook 的输出进不了这一轮
		t.Errorf("answer: %v", ans)
	}
	sess := h["SessionStart"][0]["hooks"].([]any)[0].(map[string]any)
	if sess["async"] != true || sess["command"] != "/x/codecairn hook session" {
		t.Errorf("session: %v", sess)
	}
	cg := h["SessionStart"][1]
	cmp := cg["hooks"].([]any)[0].(map[string]any)
	if cg["matcher"] != "compact" || cmp["async"] != nil || cmp["command"] != "/x/codecairn hook compact" {
		t.Errorf("compact: %v", cg)
	}
}

func TestRecordsEntryOpens(t *testing.T) {
	ws, _, _, base := setup(t)
	entryFile := filepath.Join(ws.PacksDir(), "demo", "references", "sig.md")
	skills := filepath.Join(base, "skills")
	_ = os.MkdirAll(skills, 0o755)
	_ = os.Symlink(filepath.Join(ws.PacksDir(), "demo"), filepath.Join(skills, "demo"))
	hook(t, "tool", map[string]any{"session_id": "o", "tool_name": "Read", "tool_input": map[string]any{"file_path": entryFile}}, ws.Root)
	hook(t, "tool", map[string]any{"session_id": "o2", "tool_name": "Read",
		"tool_input": map[string]any{"file_path": filepath.Join(skills, "demo", "references", "sig.md")}}, ws.Root) // 经 skill 目录的软链读
	hook(t, "tool", map[string]any{"session_id": "o3", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "sed -n 1,40p ~/.claude/skills/demo/references/sig.md"}}, ws.Root)
	hook(t, "tool", map[string]any{"session_id": "o4", "tool_name": "Bash",
		"tool_input": map[string]any{"command": "cat packs/demo/references/unknown.md"}}, ws.Root) // 不存在的条目不记
	hook(t, "tool", map[string]any{"session_id": "o5", "tool_name": "Bash", // 先 cd 进条目目录再用文件名
		"tool_input": map[string]any{"command": "cd " + filepath.Join(skills, "demo", "references") + "; grep -n x other.md sig.md | head"}}, ws.Root)
	hook(t, "tool", map[string]any{"session_id": "o6", "tool_name": "Bash", // cd 进包目录再用 references/<id>.md
		"tool_input": map[string]any{"command": "cd \"" + filepath.Join(skills, "demo") + "\" && sed -n 1,9p references/sig.md"}}, ws.Root)
	hook(t, "tool", map[string]any{"session_id": "o7", "tool_name": "Bash", // cd 到别处，同名文件不算
		"tool_input": map[string]any{"command": "cd " + base + "; cat sig.md"}}, ws.Root)
	var opens []string
	for _, line := range strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n") {
		var ev map[string]any
		_ = json.Unmarshal([]byte(line), &ev)
		if ev["event"] == "open" {
			opens = append(opens, ev["session_id"].(string))
		}
	}
	if !reflect.DeepEqual(opens, []string{"o", "o2", "o3", "o5", "o6"}) {
		t.Fatalf("opens: %v", opens)
	}
}

func TestPromptScopedToAnchoredRepo(t *testing.T) {
	ws, _, gw, base := setup(t)
	p := map[string]any{"session_id": "s1", "prompt": "接口返回 170 签名错误怎么办", "cwd": filepath.Join(gw, "internal")}
	if _, c := ctx(t, hook(t, "prompt", p, ws.Root)); !strings.Contains(c, "references/sig.md") {
		t.Fatalf("inside the anchored repo it should hint: %s", c)
	}
	p = map[string]any{"session_id": "s1r", "prompt": "接口返回 170 签名错误怎么办", "cwd": filepath.Dir(gw)}
	if _, c := ctx(t, hook(t, "prompt", p, ws.Root)); !strings.Contains(c, "references/sig.md") {
		t.Fatalf("at the project root holding the anchored repo it should hint: %s", c)
	}
	other := filepath.Join(base, "personal")
	_ = os.MkdirAll(other, 0o755)
	p = map[string]any{"session_id": "s2", "prompt": "接口返回 170 签名错误怎么办", "cwd": other}
	if out := hook(t, "prompt", p, ws.Root); out != "" {
		t.Fatalf("outside the anchored repo it should stay silent: %s", out)
	}
	lines := strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n")
	var last map[string]any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &last)
	if oos, _ := last["out_of_scope"].(map[string]any); oos["sig"] == nil {
		t.Fatalf("blocked hit should be logged: %v", last)
	}
}

func TestPromptGlobalScope(t *testing.T) {
	base := t.TempDir()
	gw := filepath.Join(base, "gateway")
	_ = os.MkdirAll(gw, 0o755)
	global := strings.Replace(entry, "status: verified", "status: verified\nscope: global", 1)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"gw": gw},
		map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: global}, "")
	_, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	p := map[string]any{"session_id": "s", "prompt": "接口返回 170 签名错误怎么办", "cwd": base}
	if _, c := ctx(t, hook(t, "prompt", p, root)); !strings.Contains(c, "references/sig.md") {
		t.Fatalf("scope: global should hint anywhere: %s", c)
	}
}

func TestHookPicksKBByDirectory(t *testing.T) {
	ws, _, gw, base := setup(t)
	cfg := t.TempDir()
	t.Setenv(core.EnvRoot, "")
	t.Setenv("XDG_CONFIG_HOME", cfg)
	tk.WriteFile(t, filepath.Join(cfg, "codecairn", "config.yml"),
		"workspaces:\n  - name: work\n    root: "+ws.Root+"\n    match: ["+filepath.Join(base, "proj")+"]\nfallback: none\n")
	p := map[string]any{"session_id": "a", "prompt": "接口返回 170 签名错误怎么办", "cwd": gw}
	if _, c := ctx(t, hook(t, "prompt", p, "")); !strings.Contains(c, "references/sig.md") {
		t.Fatalf("matched directory should use the work KB: %s", c)
	}
	p = map[string]any{"session_id": "b", "prompt": "接口返回 170 签名错误怎么办", "cwd": t.TempDir()}
	if out := hook(t, "prompt", p, ""); out != "" {
		t.Fatalf("unmatched directory with fallback none should do nothing: %s", out)
	}
}

func TestFreshnessNoteReadRepairAndAging(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	changed := &fresh.EntryStatus{Status: "CHANGED", CheckedAt: "2026-12-03T09:00:00", Anchors: []fresh.AnchorStatus{{Commits: 3}}}
	n := render.FreshnessNote("gw-sig", changed, now)
	for _, want := range []string{"3 个提交", "`codecairn check gw-sig`", "`codecairn stamp gw-sig --note"} {
		if !strings.Contains(n, want) {
			t.Errorf("缺少 %q：%s", want, n)
		}
	}
	aged := &fresh.EntryStatus{Status: "FRESH", VerifiedAt: "2026-01-01", Unverifiable: 2, UnverifiableDays: 180}
	if n := render.FreshnessNote("x", aged, now); !strings.Contains(n, "代码查不到的前提已 336 天没复核") {
		t.Fatal(n)
	}
	aged.UnverifiableDays = 0
	if n := render.FreshnessNote("x", aged, now); n != "" {
		t.Fatalf("阈值为 0 不提醒：%s", n)
	}
}

func TestSessionHookChecksInBackground(t *testing.T) {
	u := tk.NewUpstream(t)
	sha := u.Head()
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "h"}: strings.Replace(strings.Replace(entry, "repo: gw", "repo: svc", 1), "verified: abc", "verified: "+sha, 1)}, "")
	u.Push("README.md", "changed\n", "docs")
	if out := hook(t, "session", map[string]any{"session_id": "s1", "cwd": u.Local, "hook_event_name": "SessionStart"}, root); out != "" {
		t.Fatalf("session hook 不注入内容：%q", out)
	}
	ws, _ := tk.Open(t, root)
	if _, ok := fresh.LoadStatus(ws).Entries["h"]; !ok {
		t.Fatal("会话巡检要写 freshness.json")
	}
	if log := tk.ReadFile(t, ws.State("session-check.jsonl")); !strings.Contains(log, `"repos":["svc"]`) {
		t.Fatal(log)
	}
}

func TestHookAttributesByRepoAndLogsUnclaimed(t *testing.T) {
	ws, _, gw, base := setup(t)
	tk.WriteFile(t, filepath.Join(gw, ".git", "config"), "[remote \"origin\"]\n\turl = git@git.corp.example:platform/gateway.git\n")
	cfg, state := t.TempDir(), t.TempDir()
	t.Setenv(core.EnvRoot, "")
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_STATE_HOME", state)
	tk.WriteFile(t, filepath.Join(cfg, "codecairn", "config.yml"), "workspaces:\n  - name: work\n    root: "+ws.Root+"\nfallback: none\n")

	// 同组织的新仓库：自动归到 work，并登记进 repos.conf
	billing := filepath.Join(base, "billing")
	tk.WriteFile(t, filepath.Join(billing, ".git", "config"), "[remote \"origin\"]\n\turl = https://git.corp.example/platform/billing.git\n")
	hook(t, "stop", map[string]any{"session_id": "s1", "cwd": billing, "transcript_path": "/t/1.jsonl"}, "")
	if !strings.Contains(tk.ReadFile(t, ws.State("capture.jsonl")), `"session_id":"s1"`) {
		t.Fatal("same-org repo should be captured in the work KB")
	}
	if !strings.Contains(tk.ReadFile(t, filepath.Join(ws.Root, "repos.conf")), "billing = ") {
		t.Fatal("same-org repo should be registered")
	}
	if !strings.Contains(tk.ReadFile(t, filepath.Join(ws.Root, "log.md")), "自动登记仓库") {
		t.Fatal("auto registration should be journaled")
	}

	// 临时目录（worktree、桌面应用的临时工作区）照样归到 work，但不登记；会话开始的 hook 也不登记
	wt := filepath.Join(base, "billing-wt")
	tk.WriteFile(t, filepath.Join(billing, ".git", "worktrees", "wt", "commondir"), "../..\n")
	tk.WriteFile(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.Join(billing, ".git", "worktrees", "wt")+"\n")
	scratch := filepath.Join(base, "Claude", "scratch-workspaces", "x", "tmp-repo")
	tk.WriteFile(t, filepath.Join(scratch, ".git", "config"), "[remote \"origin\"]\n\turl = https://git.corp.example/platform/tmp-repo.git\n")
	fresh := filepath.Join(base, "ledger")
	tk.WriteFile(t, filepath.Join(fresh, ".git", "config"), "[remote \"origin\"]\n\turl = https://git.corp.example/platform/ledger.git\n")
	hook(t, "stop", map[string]any{"session_id": "s8", "cwd": wt, "transcript_path": "/t/8.jsonl"}, "")
	hook(t, "stop", map[string]any{"session_id": "s9", "cwd": scratch, "transcript_path": "/t/9.jsonl"}, "")
	hook(t, "instructions", map[string]any{"session_id": "s7", "cwd": fresh}, "")
	if c := tk.ReadFile(t, ws.State("capture.jsonl")); !strings.Contains(c, `"session_id":"s8"`) || !strings.Contains(c, `"session_id":"s9"`) {
		t.Fatal("temporary checkouts should still be captured")
	}
	if r := tk.ReadFile(t, filepath.Join(ws.Root, "repos.conf")); strings.Contains(r, "billing-wt") || strings.Contains(r, "tmp-repo") || strings.Contains(r, "ledger") {
		t.Fatalf("temporary checkouts should not be registered:\n%s", r)
	}

	// 认不出的仓库：不出提示，会话记进待认领区
	side := filepath.Join(base, "side")
	tk.WriteFile(t, filepath.Join(side, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:me/side.git\n")
	if out := hook(t, "prompt", map[string]any{"session_id": "s2", "prompt": "接口返回 170 签名错误怎么办", "cwd": side}, ""); out != "" {
		t.Fatalf("unclaimed repo should get no hints: %s", out)
	}
	hook(t, "stop", map[string]any{"session_id": "s2", "cwd": side, "transcript_path": "/t/2.jsonl"}, "")
	hook(t, "stop", map[string]any{"session_id": "s3", "cwd": t.TempDir(), "transcript_path": "/t/3.jsonl"}, "") // 不是仓库：不记
	pending := claim.Pending(core.LoadUserConfig())
	if len(pending) != 1 || pending[0].Path != core.RealPath(side) || pending[0].Sessions != 1 || pending[0].Owner != "github.com/me" {
		t.Fatalf("pending: %+v", pending)
	}

	// 认领：登记进库，会话补进沉淀队列
	name, moved, err := claim.To(ws, filepath.Join(side, "sub"))
	if err != nil || name != "side" || moved != 1 {
		t.Fatalf("claim: %q %d %v", name, moved, err)
	}
	if !strings.Contains(tk.ReadFile(t, ws.State("capture.jsonl")), `"session_id":"s2"`) {
		t.Fatal("claimed sessions should move into the KB")
	}
	if p := claim.Pending(core.LoadUserConfig()); len(p) != 0 {
		t.Fatalf("nothing should be pending after claim: %+v", p)
	}

	// 忽略：以后不再记
	other := filepath.Join(base, "other")
	tk.WriteFile(t, filepath.Join(other, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:someone/other.git\n")
	hook(t, "stop", map[string]any{"session_id": "s4", "cwd": other, "transcript_path": "/t/4.jsonl"}, "")
	if n, err := claim.Ignore(other); err != nil || n != 1 {
		t.Fatalf("ignore: %d %v", n, err)
	}
	hook(t, "stop", map[string]any{"session_id": "s5", "cwd": other, "transcript_path": "/t/5.jsonl"}, "")
	if p := claim.Pending(core.LoadUserConfig()); len(p) != 0 {
		t.Fatalf("ignored repo should not be pending: %+v", p)
	}
}

func TestPromptMissLogged(t *testing.T) {
	ws, _, gw, _ := setup(t)
	cwd := filepath.Join(gw, "internal")
	hook(t, "prompt", map[string]any{"session_id": "m1", "prompt": "订单导出的定时任务怎么重跑", "cwd": cwd}, ws.Root)
	hook(t, "prompt", map[string]any{"session_id": "m1", "prompt": "/compact", "cwd": cwd}, ws.Root)
	hook(t, "prompt", map[string]any{"session_id": "m1", "prompt": "接口返回 170 签名错误怎么办", "cwd": cwd}, ws.Root)
	lines := strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n")
	if len(lines) != 2 {
		t.Fatalf("want a miss line and a hit line (slash commands not logged): %v", lines)
	}
	var miss, hit map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &miss)
	_ = json.Unmarshal([]byte(lines[1]), &hit)
	if miss["miss"] != true || miss["q"] != "订单导出的定时任务怎么重跑" {
		t.Fatalf("miss: %v", miss)
	}
	if hit["miss"] != nil || hit["q"] != "接口返回 170 签名错误怎么办" {
		t.Fatalf("hit: %v", hit)
	}
}

func TestPromptMissOff(t *testing.T) {
	ws, _, gw, _ := setup(t)
	tk.WriteFile(t, ws.Path("codecairn.yml"), "route:\n  steer: \"off\"\n  log_prompts: \"off\"\n")
	hook(t, "prompt", map[string]any{"session_id": "m1", "prompt": "订单导出的定时任务怎么重跑", "cwd": gw}, ws.Root)
	if _, err := os.Stat(ws.State("route-log.jsonl")); err == nil {
		t.Fatalf("log_prompts off: nothing should be logged: %s", tk.ReadFile(t, ws.State("route-log.jsonl")))
	}
}

func codexHook(t *testing.T, kind string, payload any, root string) string {
	t.Helper()
	data, _ := json.Marshal(payload)
	var out bytes.Buffer
	hooks.Run(kind, bytes.NewReader(data), &out, "codex", root)
	return out.String()
}

func TestCodexHooks(t *testing.T) {
	ws, _, gw, _ := setup(t)
	cwd := filepath.Join(gw, "internal")
	name, c := ctx(t, codexHook(t, "prompt", map[string]any{"session_id": "x1", "hook_event_name": "UserPromptSubmit", "prompt": "接口返回 170 签名错误怎么办", "cwd": cwd, "turn_id": "t1"}, ws.Root))
	if name != "UserPromptSubmit" || !strings.Contains(c, "references/sig.md") {
		t.Fatalf("codex prompt: %s %s", name, c)
	}
	patch := "*** Begin Patch\n*** Update File: internal/auth/sign.go\n@@\n-a\n+b\n*** End Patch\n"
	name, c = ctx(t, codexHook(t, "tool", map[string]any{"session_id": "x2", "cwd": gw, "tool_name": "apply_patch", "tool_input": map[string]any{"command": patch}}, ws.Root))
	if name != "PostToolUse" || !strings.Contains(c, "references/sig.md") || !strings.Contains(c, "你要改的代码") {
		t.Fatalf("codex apply_patch should hint as an edit: %s %s", name, c)
	}
	tk.WriteFile(t, filepath.Join(gw, "internal", "auth", "sign.go"), "package auth\n")
	_, c = ctx(t, codexHook(t, "tool", map[string]any{"session_id": "x3", "cwd": gw, "tool_name": "Bash", "tool_input": map[string]any{"command": []any{"bash", "-lc", "sed -n 1,40p internal/auth/sign.go"}}}, ws.Root))
	if !strings.Contains(c, "references/sig.md") {
		t.Fatalf("codex shell read: %s", c)
	}
}

func TestCodexHooksConfig(t *testing.T) {
	b, _ := json.Marshal(agent.CodexHooksConfig("/bin/codecairn"))
	s := string(b)
	for _, want := range []string{`"UserPromptSubmit"`, `"matcher":"Bash|apply_patch"`, `hook prompt --agent codex`, `"async":true`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if strings.Contains(s, "InstructionsLoaded") {
		t.Error("codex has no InstructionsLoaded")
	}
}

// 没命中时给当前项目相关包的目录：每个会话每个包一次，项目外不给，可以关掉
func TestCatalogOnMiss(t *testing.T) {
	ws, _, gw, base := setup(t)
	miss := func(sid, q, cwd string) string {
		return hook(t, "prompt", map[string]any{"session_id": sid, "prompt": q, "cwd": cwd}, ws.Root)
	}
	out := miss("s", "调用情报接口查一下这个ip的地区", gw)
	if out == "" {
		t.Fatal("miss inside an anchored repo should give the catalog")
	}
	if _, c := ctx(t, out); !strings.Contains(c, "知识包目录") || !strings.Contains(c, "`sig`：网关签名校验") || !strings.Contains(c, "skill `demo`") {
		t.Fatalf("catalog: %s", c)
	}
	lines := strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n")
	var last map[string]any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &last)
	if last["miss"] != true || fmt.Sprint(last["catalog"]) != "[demo]" {
		t.Fatalf("route-log: %v", last)
	}
	if out := miss("p", "调用情报接口查一下这个ip的地区", filepath.Dir(gw)); out == "" { // 多仓库的项目根目录
		t.Fatal("project root holding the anchored repo should give the catalog")
	}
	if out := miss("s", "再查一下另一个机器是谁负责", gw); out != "" {
		t.Fatalf("once per session: %s", out)
	}
	other := filepath.Join(base, "personal")
	_ = os.MkdirAll(other, 0o755)
	if out := miss("s2", "调用情报接口查一下这个ip的地区", other); out != "" {
		t.Fatalf("outside the anchored repos: %s", out)
	}
	tk.WriteFile(t, filepath.Join(ws.Root, core.ConfigName), "route:\n  steer: \"off\"\n  catalog_on_miss: off\n")
	if out := miss("s3", "调用情报接口查一下这个ip的地区", gw); out != "" {
		t.Fatalf("catalog_on_miss: off: %s", out)
	}
}

// 最靠前的一条带速览；放不下时不带，也不挤掉后面的条目。
func TestHintGist(t *testing.T) {
	a := &match.Entry{ID: "a", Pack: "p", Title: "A", Gist: "办公网出口调内网接口会被拒，不要从本机 curl"}
	b := &match.Entry{ID: "b", Pack: "p", Title: "B", Gist: "第二条的速览不出现"}
	text := render.Hint([]render.Item{{Entry: a}, {Entry: b}}, "r", nil, 0, "")
	if !strings.Contains(text, "速览：办公网出口") || strings.Contains(text, "第二条的速览") || !strings.Contains(text, "references/b.md") {
		t.Fatalf("hint:\n%s", text)
	}
	a.Gist = strings.Repeat("长", 700)
	if text := render.Hint([]render.Item{{Entry: a}, {Entry: b}}, "r", nil, 0, ""); strings.Contains(text, "速览") || !strings.Contains(text, "references/b.md") {
		t.Fatalf("速览太长应不带：\n%s", text)
	}
}

// 命中条目锚定的仓库本机检出明显落后远端时，提示里说明以远端为准；落后少时不说。
func TestHintLagNote(t *testing.T) {
	ws, _, gw, _ := setup(t)
	write := func(n int) {
		tk.WriteFile(t, filepath.Join(ws.Root, core.ConfigName), "route:\n  steer: \"off\"\n  lag_note: \"on\"\n")
		b, _ := json.Marshal(map[string]any{"gw": map[string]any{"path": gw, "branch": "origin/master", "behind": n}})
		tk.WriteFile(t, ws.State("repo-lag.json"), string(b))
	}
	write(143)
	_, c := ctx(t, hook(t, "prompt", map[string]any{"session_id": "l1", "prompt": "接口返回 170 签名错误怎么办", "cwd": gw}, ws.Root))
	if !strings.Contains(c, "`gw` 落后 origin/master 143 个提交") || !strings.Contains(c, "show origin/master:<文件>") || !strings.Contains(c, "按远端核实") {
		t.Fatalf("lag note missing:\n%s", c)
	}
	write(3)
	_, c = ctx(t, hook(t, "prompt", map[string]any{"session_id": "l2", "prompt": "接口返回 170 签名错误怎么办", "cwd": gw}, ws.Root))
	if strings.Contains(c, "落后") {
		t.Fatalf("small lag should not be mentioned:\n%s", c)
	}
	write(143)
	tk.WriteFile(t, filepath.Join(ws.Root, core.ConfigName), noSteer)
	_, c = ctx(t, hook(t, "prompt", map[string]any{"session_id": "l3", "prompt": "接口返回 170 签名错误怎么办", "cwd": gw}, ws.Root))
	if strings.Contains(c, "落后") {
		t.Fatalf("lag_note defaults to off:\n%s", c)
	}
}

// Preview 和真实 hook 文字一样，但不写 route-log、不记“已提示过”。
func TestPreviewNoSideEffects(t *testing.T) {
	ws, _, gw, _ := setup(t)
	p := hooks.Preview(ws, "接口返回 170 签名错误怎么办", gw)
	if !strings.Contains(p, "references/sig.md") {
		t.Fatalf("preview: %s", p)
	}
	if _, err := os.Stat(ws.State("route-log.jsonl")); err == nil {
		t.Fatal("preview wrote route-log")
	}
	if _, c := ctx(t, hook(t, "prompt", map[string]any{"session_id": "s", "prompt": "接口返回 170 签名错误怎么办", "cwd": gw}, ws.Root)); c != p {
		t.Fatalf("hook text differs from preview:\n%s\n---\n%s", c, p)
	}
}

// 注入的字数记进 route-log；改文件时 brief / review 的用法每个会话只说一次。
func TestInjectCharsLoggedAndDevFooterOnce(t *testing.T) {
	base := t.TempDir()
	gw := filepath.Join(base, "gateway")
	_ = os.MkdirAll(filepath.Join(gw, ".git"), 0o755)
	db := strings.Replace(strings.Replace(entry, "internal/auth/**", "internal/db/**", 1), "网关签名校验", "数据库连接池", 1)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"gw": gw},
		map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: entry, {Pack: "demo", ID: "pool"}: db}, noSteer)
	ws, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	edit := func(f string) string {
		_, c := ctx(t, hook(t, "tool", map[string]any{"session_id": "s", "tool_name": "Edit", "tool_input": map[string]any{"file_path": gw + f}}, ws.Root))
		return c
	}
	c1 := edit("/internal/auth/chain.go")
	if !strings.Contains(c1, "references/sig.md") || !strings.Contains(c1, "codecairn brief") {
		t.Fatalf("first edit: %s", c1)
	}
	c2 := edit("/internal/db/pool.go")
	if !strings.Contains(c2, "references/pool.md") || strings.Contains(c2, "codecairn brief") {
		t.Fatalf("second edit should drop the brief/review footer: %s", c2)
	}
	lines := strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n")
	for i, want := range []string{c1, c2} {
		var rec map[string]any
		_ = json.Unmarshal([]byte(lines[i]), &rec)
		if rec["chars"] != float64(len([]rune(want))) {
			t.Fatalf("line %d chars = %v, want %d", i, rec["chars"], len([]rune(want)))
		}
	}
	// 提问命中也记字数
	_, c := ctx(t, hook(t, "prompt", map[string]any{"session_id": "p", "prompt": "接口返回 170 签名错误怎么办"}, ws.Root))
	lines = strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n")
	var rec map[string]any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &rec)
	if rec["event"] != "prompt" || rec["chars"] != float64(len([]rune(c))) {
		t.Fatalf("prompt chars: %v vs %d", rec, len([]rune(c)))
	}
}

// 引导语：每个会话第一次提问附一次，只在知识库登记的仓库里；steer_file 可换文本；off 关闭。
func TestSteerOncePerSession(t *testing.T) {
	base := t.TempDir()
	gw := filepath.Join(base, "gateway")
	_ = os.MkdirAll(filepath.Join(gw, ".git"), 0o755)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"gw": gw},
		map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: entry}, "")
	ws, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	ask := func(sid, q, cwd string) string {
		out := hook(t, "prompt", map[string]any{"session_id": sid, "prompt": q, "cwd": cwd}, ws.Root)
		if out == "" {
			return ""
		}
		_, c := ctx(t, out)
		return c
	}
	c := ask("s1", "接口返回 170 签名错误怎么办", gw)
	if !strings.Contains(c, "references/sig.md") || !strings.Contains(c, render.DefaultSteer) {
		t.Fatalf("first prompt should carry hint + steer: %s", c)
	}
	if c := ask("s1", "这个函数在哪里定义的呢", gw); strings.Contains(c, "省步骤") {
		t.Fatalf("steer only once per session: %s", c)
	}
	if c := ask("s2", "随便问一句别的事情", gw); !strings.HasSuffix(c, "\n\n"+render.DefaultSteer) {
		t.Fatalf("steer after the catalog when nothing matches: %q", c)
	}
	if c := ask("s3", "随便问一句别的事情", base); !strings.Contains(c, "省步骤") {
		t.Fatalf("project root holding a registered repo: steer: %q", c)
	}
	if c := ask("s3b", "随便问一句别的事情", t.TempDir()); strings.Contains(c, "省步骤") {
		t.Fatalf("unrelated directory: no steer: %q", c)
	}
	var steers int
	for _, line := range strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n") {
		var rec map[string]any
		_ = json.Unmarshal([]byte(line), &rec)
		if rec["event"] == "steer" {
			steers++
			if rec["chars"] != float64(len([]rune(render.DefaultSteer))) {
				t.Fatalf("steer chars: %v", rec)
			}
		}
	}
	if steers != 3 {
		t.Fatalf("steer events: %d", steers)
	}
	tk.WriteFile(t, filepath.Join(ws.Root, "steer.txt"), "  团队自己的引导语  \n")
	tk.WriteFile(t, filepath.Join(ws.Root, core.ConfigName), "route:\n  catalog_on_miss: off\n  steer_file: steer.txt\n")
	if c := ask("s4", "随便问一句别的事情", gw); c != "团队自己的引导语" {
		t.Fatalf("steer_file: %q", c)
	}
	tk.WriteFile(t, filepath.Join(ws.Root, core.ConfigName), "route:\n  catalog_on_miss: off\n  steer_file: missing.txt\n")
	if c := ask("s5", "随便问一句别的事情", gw); c != render.DefaultSteer || !strings.Contains(tk.ReadFile(t, ws.State("hook-errors.jsonl")), "steer_file") {
		t.Fatalf("bad steer_file falls back to default and logs: %q", c)
	}
	tk.WriteFile(t, filepath.Join(ws.Root, core.ConfigName), "route:\n  steer: \"off\"\n")
	if c := ask("s6", "随便问一句别的事情", gw); strings.Contains(c, "省步骤") {
		t.Fatalf("steer off: %q", c)
	}
}

// 长会话：条目第一次提示时还是新鲜的，之后巡检发现它依据的代码有了新提交，要在下一轮提问时说一次，
// 同样的状态不重复说，再多了提交再说。
func TestChangedAfterHintAlertsOnce(t *testing.T) {
	ws, _, _, _ := setup(t)
	p := map[string]any{"session_id": "s", "prompt": "接口返回 170 签名错误怎么办"}
	if _, c := ctx(t, hook(t, "prompt", p, ws.Root)); !strings.Contains(c, "references/sig.md") || strings.Contains(c, "刚有新提交") {
		t.Fatalf("first hint: %s", c)
	}
	writeChanged := func(n int) {
		tk.WriteFile(t, ws.State("freshness.json"), fmt.Sprintf(`{"entries":{"sig":{"status":"CHANGED","verified_at":"2026-01-01","checked_at":"2026-01-02T00:00:00Z","anchors":[{"repo":"gw","status":"CHANGED","commits":%d}]}}}`, n))
	}
	writeChanged(1)
	other := map[string]any{"session_id": "s", "prompt": "那这个 key 后来还有别的 IP 调吗"}
	_, c := ctx(t, hook(t, "prompt", other, ws.Root))
	if !strings.Contains(c, "刚有新提交") || !strings.Contains(c, "`sig`：gw 1 个提交") || !strings.Contains(c, "codecairn check") {
		t.Fatalf("changed alert missing: %s", c)
	}
	if out := hook(t, "prompt", other, ws.Root); strings.Contains(out, "刚有新提交") {
		t.Fatalf("same state alerted twice: %s", out)
	}
	writeChanged(2)
	if _, c := ctx(t, hook(t, "prompt", other, ws.Root)); !strings.Contains(c, "gw 2 个提交") {
		t.Fatalf("more commits should alert again: %s", c)
	}
	// 别的会话没用过这条：不提醒
	if out := hook(t, "prompt", map[string]any{"session_id": "s2", "prompt": "那这个 key 后来还有别的 IP 调吗"}, ws.Root); strings.Contains(out, "刚有新提交") {
		t.Fatalf("unrelated session alerted: %s", out)
	}
}

// 第一次提示时条目已经是 CHANGED：提示里已带巡检说明，下一轮不再单独提醒。
func TestChangedAtHintNotRepeated(t *testing.T) {
	ws, _, _, _ := setup(t)
	tk.WriteFile(t, ws.State("freshness.json"), `{"entries":{"sig":{"status":"CHANGED","verified_at":"2026-01-01","checked_at":"2026-01-02T00:00:00Z","anchors":[{"repo":"gw","status":"CHANGED","commits":1}]}}}`)
	if _, c := ctx(t, hook(t, "prompt", map[string]any{"session_id": "s", "prompt": "接口返回 170 签名错误怎么办"}, ws.Root)); !strings.Contains(c, "还没复核") || strings.Contains(c, "刚有新提交") {
		t.Fatalf("first hint: %s", c)
	}
	if out := hook(t, "prompt", map[string]any{"session_id": "s", "prompt": "那这个 key 后来还有别的 IP 调吗"}, ws.Root); strings.Contains(out, "刚有新提交") {
		t.Fatalf("repeated: %s", out)
	}
}
