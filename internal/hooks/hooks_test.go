package hooks_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/agent"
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

func setup(t *testing.T) (*core.Workspace, *core.Store, string, string) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	gw := filepath.Join(proj, "gateway")
	_ = os.MkdirAll(filepath.Join(gw, ".git"), 0o755)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"gw": gw, "@proj": proj},
		map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: entry}, "")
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
	var opens []string
	for _, line := range strings.Split(strings.TrimSpace(tk.ReadFile(t, ws.State("route-log.jsonl"))), "\n") {
		var ev map[string]any
		_ = json.Unmarshal([]byte(line), &ev)
		if ev["event"] == "open" {
			opens = append(opens, ev["session_id"].(string))
		}
	}
	if !reflect.DeepEqual(opens, []string{"o", "o2", "o3"}) {
		t.Fatalf("opens: %v", opens)
	}
}
