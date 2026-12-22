package hooks_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

// 假的 claude 命令：记下收到的提示，返回 $LOCATE_REPLY。
const fakeClaude = `#!/bin/sh
cat > "$LOCATE_OUT/prompt"
printf '%s\n' "$@" > "$LOCATE_OUT/args"
printf '{"result":%s,"total_cost_usd":0.001,"usage":{"cache_read_input_tokens":9}}' "$LOCATE_REPLY"
`

func locateSetup(t *testing.T) (root, gw, out string) {
	root, gw = setup2(t, "  locate_model: haiku\n  catalog_on_miss: \"off\"\n")
	out = t.TempDir()
	tk.WriteFile(t, filepath.Join(out, "claude"), fakeClaude)
	if err := os.Chmod(filepath.Join(out, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", out+":"+os.Getenv("PATH"))
	t.Setenv("LOCATE_OUT", out)
	t.Setenv("CODECAIRN_DISTILL", "")
	t.Setenv("KB_DISTILL", "")
	return root, gw, out
}

func reply(t *testing.T, picks string) {
	b, _ := json.Marshal(picks)
	t.Setenv("LOCATE_REPLY", string(b))
}

func runJob(t *testing.T, root, sid string) {
	t.Helper()
	var job map[string]any
	if err := json.Unmarshal([]byte(tk.ReadFile(t, filepath.Join(root, ".state/locate", sid+".json"))), &job); err != nil {
		t.Fatal(err)
	}
	hook(t, "locate", job, root)
}

func TestLocateDeliversOriginalLinesOnNextTool(t *testing.T) {
	root, gw, out := locateSetup(t)
	tr := filepath.Join(out, "t.jsonl")
	tk.WriteFile(t, tr, `{"type":"user","message":{"content":"导出总是超时"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"我看看窗口设置"},{"type":"tool_use","name":"Bash","input":{"command":"ls secret-dir"}}]}}
`)
	ask := func() string {
		return hook(t, "prompt", map[string]any{"session_id": "s", "cwd": gw, "prompt": "按刚才说的改一下", "transcript_path": tr}, root)
	}
	tool := func(extra ...string) string {
		p := map[string]any{"session_id": "s", "cwd": gw, "tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}
		if len(extra) > 0 {
			p["agent_id"] = extra[0]
		}
		return hook(t, "tool", p, root)
	}
	lines := strings.Split(tk.ReadFile(t, filepath.Join(root, "packs/demo/references/export.md")), "\n")
	last := len(lines) - 1 // 末尾换行前的最后一行
	reply(t, `[{"id":"nope","lines":[[1,2]]},{"id":"export","lines":[[1,999]]}]`)
	if s := ask(); s != "" {
		t.Fatalf("提问时不该有内容：%q", s)
	}
	if s := tool(); s != "" {
		t.Fatalf("还没查完：%q", s)
	}
	runJob(t, root, "s")
	prompt := tk.ReadFile(t, filepath.Join(out, "prompt"))
	if !strings.Contains(prompt, "导出总是超时") || !strings.Contains(prompt, "我看看窗口设置") || strings.Contains(prompt, "secret-dir") || !strings.Contains(prompt, "当前提问：\n按刚才说的改一下") {
		t.Fatal(prompt)
	}
	if args := tk.ReadFile(t, filepath.Join(out, "args")); !strings.Contains(args, "=== 条目 export") || strings.Contains(args, "status: verified") {
		t.Fatal(args)
	}
	if s := tool("sub"); s != "" {
		t.Fatalf("子代理不该取走：%q", s)
	}
	_, got := ctx(t, tool())
	if !strings.Contains(got, "references/export.md") || !strings.Contains(got, lines[last-1]) || strings.Contains(got, "status: verified") || strings.Contains(got, "nope") {
		t.Fatal(got)
	}
	if s := tool(); s != "" {
		t.Fatalf("只补一次：%q", s)
	}
	// 新提问作废旧结果
	reply(t, `[{"id":"export","lines":[[1,998]]}]`)
	ask()
	runJob(t, root, "s")
	ask()
	if s := tool(); s != "" {
		t.Fatalf("旧提问的结果不该补进来：%q", s)
	}
}

func TestLocateOnlyOnMiss(t *testing.T) {
	root, gw, _ := locateSetup(t)
	job := filepath.Join(root, ".state/locate/s.json")
	hook(t, "prompt", map[string]any{"session_id": "s", "cwd": gw, "prompt": "/compact 一下现在的会话"}, root)
	if _, err := os.Stat(job); err == nil {
		t.Fatal("斜杠命令不该查")
	}
	t.Setenv("CODECAIRN_DISTILL", "1")
	hook(t, "prompt", map[string]any{"session_id": "s", "cwd": gw, "prompt": "按刚才说的改一下"}, root)
	if _, err := os.Stat(job); err == nil {
		t.Fatal("沉淀会话不该查")
	}
	t.Setenv("CODECAIRN_DISTILL", "")
	if s := hook(t, "prompt", map[string]any{"session_id": "s", "cwd": gw, "prompt": "导出任务重跑怎么弄"}, root); s == "" {
		t.Fatal("触发词命中时照旧提示")
	}
	if _, err := os.Stat(job); err == nil {
		t.Fatal("触发词命中时不该查")
	}
}
