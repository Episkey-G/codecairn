// Package agent 是 Agent 适配层：把各家 hook 的输入统一成 Event，把结果输出成各家要的格式。
// 新增一个 Agent 只需要实现 Adapter，核心逻辑不变。
package agent

import (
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
	}
	return nil, core.Errorf("unknown agent adapter: %s", name)
}

// Claude 是 Claude Code 的适配：输入是 stdin 上的一段 JSON；
// 要往模型上下文里加内容时，输出 {"hookSpecificOutput": {"hookEventName": ..., "additionalContext": ...}}。
type Claude struct{}

var eventNames = map[string]string{"prompt": "UserPromptSubmit", "tool": "PostToolUse"}

// EditTools 是会修改文件的工具。
var EditTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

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
	case "stop", "instructions", "session":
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
		SessionStart:       []hookGroup{{Hooks: []hookCmd{{Type: "command", Command: command + " hook session", Timeout: 120, Async: true}}}},
		Stop:               []hookGroup{{Hooks: []hookCmd{{Type: "command", Command: command + " hook stop", Timeout: 10, Async: true}}}},
		InstructionsLoaded: h("instructions"),
	}}
}
