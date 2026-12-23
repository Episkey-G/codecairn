// Package agent 是 Agent 适配层：把各家 hook 的输入统一成 Event，把结果输出成各家要的格式。
// 新增一个 Agent 只需要实现 Adapter，核心逻辑不变。
package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
)

// Event 是一次 hook 调用统一后的样子。
//
//	Kind: prompt | tool | stop | instructions | session（会话开始）
//	Text: 用来做文本匹配的内容（提问原文，或 Bash 命令、Grep 参数）
//	Files: 这次工具调用直接涉及的文件路径（Read/Edit/Write 的 file_path，Glob/Grep 的 path）
type Event struct {
	Kind, SessionID, Cwd, Text, Tool string
	Files                            []string
	Raw                              map[string]any
}

// Adapter 是一个 Agent 的 hook 输入输出格式。
type Adapter interface {
	Parse(kind string, data map[string]any) (*Event, error)
	Emit(kind, context string) (string, error)
}

// Get 按名字取适配器。
func Get(name string) (Adapter, error) {
	switch name {
	case "claude", "claude-code", "claude_code":
		return Claude{}, nil
	case "codex":
		return Codex{}, nil
	}
	return nil, core.Errorf("unknown agent adapter: %s", name)
}

// Claude 是 Claude Code 的适配：输入是 stdin 上的一段 JSON；
// 要往模型上下文里加内容时，输出 {"hookSpecificOutput": {"hookEventName": ..., "additionalContext": ...}}。
type Claude struct{}

var eventNames = map[string]string{"prompt": "UserPromptSubmit", "tool": "PostToolUse"}

// EditTools 是会修改文件的工具（apply_patch 是 Codex 的）。
var EditTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true, "apply_patch": true}

var fileTools = map[string]bool{"Read": true, "Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

func str(m map[string]any, k string) string {
	if s, ok := m[k].(string); ok {
		return s
	}
	return ""
}

func headRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// Parse 把 Claude Code 的 hook 输入统一成 Event。
func (Claude) Parse(kind string, data map[string]any) (*Event, error) {
	ev := &Event{Kind: kind, SessionID: str(data, "session_id"), Cwd: str(data, "cwd"), Raw: data}
	switch kind {
	case "prompt":
		ev.Text = headRunes(str(data, "prompt"), 4000)
	case "tool":
		ev.Tool = str(data, "tool_name")
		inp, _ := data["tool_input"].(map[string]any)
		if inp == nil {
			inp = map[string]any{}
		}
		switch {
		case ev.Tool == "Bash":
			ev.Text = str(inp, "command")
		case ev.Tool == "Grep":
			parts := []string{}
			for _, k := range []string{"path", "glob", "pattern"} {
				parts = append(parts, anyStr(inp[k]))
			}
			ev.Text = joinSpace(parts)
			if p := str(inp, "path"); p != "" {
				ev.Files = []string{p}
			}
		case ev.Tool == "Glob":
			ev.Text = anyStr(inp["pattern"])
			if p := str(inp, "path"); p != "" {
				ev.Files = []string{p}
			}
		case fileTools[ev.Tool]:
			fp := str(inp, "file_path")
			if fp == "" {
				fp = str(inp, "notebook_path")
			}
			if fp != "" {
				ev.Files = []string{fp}
			}
		}
	case "stop", "instructions", "session", "compact", "locate":
	default:
		return nil, core.Errorf("unknown hook kind: %s", kind)
	}
	return ev, nil
}

func anyStr(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := index.MarshalJSON(v, "")
	return string(b)
}

func joinSpace(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += " "
		}
		out += p
	}
	return out
}

type hookOutput struct {
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// Emit 生成 hook 输出。
func (Claude) Emit(kind, context string) (string, error) {
	var o hookOutput
	o.HookSpecificOutput.HookEventName = eventNames[kind]
	o.HookSpecificOutput.AdditionalContext = context
	b, err := index.MarshalJSON(o, "")
	return string(b), err
}

// Codex 是 OpenAI Codex CLI 的适配。hook 的输入输出和 Claude Code 是同一套（session_id、cwd、prompt、
// tool_name、tool_input；输出 hookSpecificOutput.additionalContext），区别在工具：
//   - 跑命令的工具（Bash，统一执行的 exec_command，老版本的 shell）都按 Bash 处理，tool_input.command 可能是字符串或数组；
//   - 改文件用 apply_patch，tool_input.command 是补丁全文，从 “*** Update File: 路径” 这类行里取文件；
//   - 没有单独的 Read 工具：读文件走 Bash（cat、sed、rg），按命令里的路径匹配。
type Codex struct{}

var shellTools = map[string]bool{"Bash": true, "exec_command": true, "shell": true, "local_shell": true, "unified_exec": true}

var patchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add|Delete) File: (.+?)\s*$|^\*\*\* Move to: (.+?)\s*$`)

// Parse 把 Codex 的 hook 输入统一成 Event。
func (Codex) Parse(kind string, data map[string]any) (*Event, error) {
	ev := &Event{Kind: kind, SessionID: str(data, "session_id"), Cwd: str(data, "cwd"), Raw: data}
	switch kind {
	case "prompt":
		ev.Text = headRunes(str(data, "prompt"), 4000)
	case "tool":
		ev.Tool = str(data, "tool_name")
		inp, _ := data["tool_input"].(map[string]any)
		if inp == nil {
			inp = map[string]any{}
		}
		cmd := ""
		switch v := inp["command"].(type) {
		case string:
			cmd = v
		case []any:
			parts := make([]string, len(v))
			for i, x := range v {
				parts[i] = anyStr(x)
			}
			cmd = joinSpace(parts)
		}
		switch {
		case ev.Tool == "apply_patch" || ((ev.Tool == "Edit" || ev.Tool == "Write") && strings.Contains(cmd, "*** Begin Patch")):
			ev.Tool = "apply_patch"
			for _, m := range patchFile.FindAllStringSubmatch(cmd, -1) {
				f := m[1]
				if f == "" {
					f = m[2]
				}
				ev.Files = append(ev.Files, f)
			}
		case shellTools[ev.Tool]:
			ev.Tool, ev.Text = "Bash", cmd
			// Codex 读文件也走命令（cat、sed -n、rg …）：命令里出现的、确实存在的文件按“涉及文件”匹配锚点
			ev.Files = shellFiles(cmd, ev.Cwd)
		}
	case "stop", "session":
	case "instructions":
		return nil, core.Errorf("codex 没有 instructions 事件")
	default:
		return nil, core.Errorf("unknown hook kind: %s", kind)
	}
	return ev, nil
}

var pathTok = regexp.MustCompile(`[A-Za-z0-9_.@~+\-/]*[/.][A-Za-z0-9_.@+\-/]*`)

// shellFiles 是命令里出现的、在 cwd 下确实存在的文件路径（最多 8 个）。
func shellFiles(cmd, cwd string) []string {
	var out []string
	seen := map[string]bool{}
	for _, tok := range pathTok.FindAllString(cmd, -1) {
		tok = strings.Trim(tok, ".,;:")
		if tok == "" || seen[tok] || strings.HasPrefix(tok, "-") || !strings.ContainsAny(tok, "/.") {
			continue
		}
		seen[tok] = true
		p := tok
		if !filepath.IsAbs(p) {
			if cwd == "" {
				continue
			}
			p = filepath.Join(cwd, p)
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			out = append(out, tok)
			if len(out) == 8 {
				break
			}
		}
	}
	return out
}

// Emit 生成 hook 输出：和 Claude Code 相同的 hookSpecificOutput。
func (Codex) Emit(kind, context string) (string, error) { return Claude{}.Emit(kind, context) }

type hookCmd struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
	Async   bool   `json:"async,omitempty"`
}

type hookGroup struct {
	Matcher string    `json:"matcher,omitempty"`
	Hooks   []hookCmd `json:"hooks"`
}

// HooksConfig 是给 settings.json 用的 hooks 片段。command 是调用 codecairn 的命令前缀。
func HooksConfig(command string) any {
	h := func(sub string) []hookGroup {
		return []hookGroup{{Hooks: []hookCmd{{Type: "command", Command: command + " hook " + sub, Timeout: 5}}}}
	}
	type hooks struct {
		UserPromptSubmit   []hookGroup `json:"UserPromptSubmit"`
		PostToolUse        []hookGroup `json:"PostToolUse"`
		SessionStart       []hookGroup `json:"SessionStart"`
		Stop               []hookGroup `json:"Stop"`
		InstructionsLoaded []hookGroup `json:"InstructionsLoaded"`
	}
	return struct {
		Hooks hooks `json:"hooks"`
	}{hooks{
		UserPromptSubmit: h("prompt"),
		PostToolUse: []hookGroup{{Matcher: "Bash|Grep|Glob|Read|Edit|Write|MultiEdit",
			Hooks: []hookCmd{{Type: "command", Command: command + " hook tool", Timeout: 5}}}},
		// 会话开始时后台巡检当前项目的仓库：异步执行，fetch 再慢也不挡会话
		// 会话压缩后同步清掉已提示记录，条目能再提示一次（要赶在下一次提问之前，所以不能异步）
		SessionStart: []hookGroup{
			{Hooks: []hookCmd{{Type: "command", Command: command + " hook session", Timeout: 120, Async: true}}},
			{Matcher: "compact", Hooks: []hookCmd{{Type: "command", Command: command + " hook compact", Timeout: 5}}},
		},
		Stop:               []hookGroup{{Hooks: []hookCmd{{Type: "command", Command: command + " hook stop", Timeout: 10, Async: true}}}},
		InstructionsLoaded: h("instructions"),
	}}
}

// CodexHooksConfig 是给 Codex 的 hooks.json（~/.codex/hooks.json，或项目里受信任的 .codex/hooks.json）用的片段。
// Codex 默认开着 hooks；新加或改过的 hook 要在 Codex 里用 /hooks 审核、信任一次才会运行。
func CodexHooksConfig(command string) any {
	cmd := func(sub string, timeout int, async bool) hookCmd {
		return hookCmd{Type: "command", Command: command + " hook " + sub + " --agent codex", Timeout: timeout, Async: async}
	}
	type hooks struct {
		UserPromptSubmit []hookGroup `json:"UserPromptSubmit"`
		PostToolUse      []hookGroup `json:"PostToolUse"`
		SessionStart     []hookGroup `json:"SessionStart"`
		Stop             []hookGroup `json:"Stop"`
	}
	return struct {
		Hooks hooks `json:"hooks"`
	}{hooks{
		UserPromptSubmit: []hookGroup{{Hooks: []hookCmd{cmd("prompt", 5, false)}}},
		PostToolUse:      []hookGroup{{Matcher: "Bash|apply_patch", Hooks: []hookCmd{cmd("tool", 5, false)}}},
		SessionStart:     []hookGroup{{Matcher: "startup|resume", Hooks: []hookCmd{cmd("session", 120, true)}}},
		Stop:             []hookGroup{{Hooks: []hookCmd{cmd("stop", 10, true)}}},
	}}
}
