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
	if args := tk.ReadFile(t, filepath.Join(out, "args")); !strings.Contains(args, "=== 条目 export") || !strings.Contains(args, lines[last-1]) || strings.Contains(args, "status: verified") {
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

// Agent 没调工具就答完：停下前补上原文，只补本会话没给过的条目，不在自己引起的那一轮里再补
func TestLocateDeliversWhenAnswerEnds(t *testing.T) {
	root, gw, _ := locateSetup(t)
	ask := func(sid, picks string) {
		reply(t, picks)
		hook(t, "prompt", map[string]any{"session_id": sid, "cwd": gw, "prompt": "按刚才说的改一下"}, root)
		runJob(t, root, sid)
	}
	stop := func(sid string, active bool) string {
		return hook(t, "answer", map[string]any{"session_id": sid, "cwd": gw, "stop_hook_active": active}, root)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ATTENDED", "0")
	ask("s", `[{"id":"export","lines":[[1,999]]}]`)
	if s := stop("s", false); s != "" {
		t.Fatalf("claude -p 的最后一段话是结果，不能顶掉：%q", s)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ATTENDED", "1")
	if s := stop("s", true); s != "" {
		t.Fatalf("hook 引起的那一轮不补：%q", s)
	}
	event, got := ctx(t, stop("s", false))
	if event != "Stop" || !strings.Contains(got, "references/export.md") || !strings.Contains(got, "你答完之后") {
		t.Fatal(event, got)
	}
	if s := stop("s", false); s != "" {
		t.Fatalf("只补一次：%q", s)
	}
	ask("s", `[{"id":"export","lines":[[1,998]]}]`)
	if s := stop("s", false); s != "" {
		t.Fatalf("本会话给过的条目不值得让 Agent 多说一轮：%q", s)
	}
	if log := tk.ReadFile(t, filepath.Join(root, ".state/route-log.jsonl")); strings.Count(log, `"via":"locate"`)+strings.Count(log, `"via": "locate"`) != 1 {
		t.Fatal(log)
	}
}

// Agent 一轮里边调工具边说很多段话：上文只留每轮最后一段，才看得到用户前两句问的是什么。
// 当前提问已经写进会话记录时不重复给。
func TestLocateSeesEarlierQuestionsNotToolChatter(t *testing.T) {
	root, gw, out := locateSetup(t)
	tr := filepath.Join(out, "t.jsonl")
	say := func(s string) string {
		return `{"type":"assistant","message":{"content":[{"type":"text","text":"` + s + `"},{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}` + "\n"
	}
	user := func(s string) string { return `{"type":"user","message":{"content":"` + s + `"}}` + "\n" }
	tk.WriteFile(t, tr, user("导出总是超时")+say("先看配置")+say("再看日志")+say("原因是窗口太小")+
		user("那怎么调")+say("查一下参数")+say("看看代码")+say("跑个测试")+say("改 window 就行")+user("撤掉呢，会影响别的吗"))
	reply(t, `[{"id":"export","lines":[[1,999]]}]`)
	hook(t, "prompt", map[string]any{"session_id": "s", "cwd": gw, "prompt": "撤掉呢，会影响别的吗", "transcript_path": tr}, root)
	runJob(t, root, "s")
	p := tk.ReadFile(t, filepath.Join(out, "prompt"))
	for _, want := range []string{"【用户】导出总是超时", "【助手】原因是窗口太小", "【用户】那怎么调", "【助手】改 window 就行"} {
		if !strings.Contains(p, want) {
			t.Fatalf("缺 %s：%s", want, p)
		}
	}
	if strings.Contains(p, "先看配置") || strings.Contains(p, "跑个测试") || strings.Count(p, "撤掉呢") != 1 {
		t.Fatal(p)
	}
}

func TestLocateOnlyOnMiss(t *testing.T) {
	root, gw, _ := locateSetup(t)
	job := filepath.Join(root, ".state/locate/s.json")
	for _, text := range []string{"/compact 一下现在的会话", "This is an app-generated request for a suggested next user message."} {
		hook(t, "prompt", map[string]any{"session_id": "s", "cwd": gw, "prompt": text}, root)
		if _, err := os.Stat(job); err == nil {
			t.Fatalf("不是用户的提问，不该查：%s", text)
		}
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
