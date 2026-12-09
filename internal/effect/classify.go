package effect

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 工具调用的用途：只用来把“动手前的步数”拆开看，不影响别的统计。
const (
	KindCode  = "code"  // 读代码、读文件、搜索
	KindQuery = "query" // 执行查询：其他命令、MCP 工具、网页
	KindKB    = "kb"    // 读知识库条目、加载知识包
	KindMeta  = "meta"  // 计划、搜工具、派子代理
)

// kbPathRe 认出知识库条目的路径：packs/<包>/references/<id>.md；SKILL.md 算读知识库，但没有条目 id。
var kbPathRe = regexp.MustCompile(`packs/[^/\s"'` + "`" + `]+/(?:references/([A-Za-z0-9][A-Za-z0-9._-]*)\.md|SKILL\.md)`)

var codeTools = map[string]bool{"Read": true, "Grep": true, "Glob": true, "LS": true, "NotebookRead": true,
	"read_file": true, "list_dir": true, "grep_files": true, "view_image": true}

var metaTools = map[string]bool{"TodoWrite": true, "ToolSearch": true, "Task": true, "Agent": true, "ExitPlanMode": true,
	"EnterPlanMode": true, "AskUserQuestion": true, "TaskCreate": true, "TaskUpdate": true, "TaskGet": true, "TaskList": true,
	"TaskStop": true, "TaskOutput": true, "BashOutput": true, "KillShell": true, "update_plan": true}

// codeCmds 是读文件、搜代码的命令：命令行里第一个词是这些（或 git 的只读子命令）就算读代码。
var codeCmds = map[string]bool{"grep": true, "rg": true, "ag": true, "ack": true, "find": true, "fd": true, "ls": true,
	"cat": true, "head": true, "tail": true, "sed": true, "awk": true, "wc": true, "tree": true, "less": true, "bat": true,
	"nl": true, "file": true, "stat": true, "diff": true, "xxd": true, "jq": true, "yq": true}

var gitRead = map[string]bool{"log": true, "show": true, "diff": true, "blame": true, "grep": true, "ls-files": true,
	"status": true, "ls-tree": true, "rev-parse": true, "branch": true, "cat-file": true}

var envAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// Classify 判断一次工具调用的用途，并找出它读了哪些条目。
func Classify(name string, input any) (string, []string) {
	text := inputText(input)
	ids, kb := kbIDs(text)
	switch {
	case name == "Skill":
		return KindKB, ids
	case kb && (codeTools[name] || isShell(name)):
		return KindKB, ids
	case codeTools[name]:
		return KindCode, ids
	case metaTools[name]:
		return KindMeta, ids
	case isShell(name):
		if shellReads(command(input, text)) {
			return KindCode, ids
		}
		return KindQuery, ids
	}
	return KindQuery, ids
}

func isShell(name string) bool {
	switch name {
	case "Bash", "shell", "exec_command", "local_shell", "local_shell_call", "container.exec", "shell_command":
		return true
	}
	return false
}

func kbIDs(text string) ([]string, bool) {
	ms := kbPathRe.FindAllStringSubmatch(text, -1)
	var ids []string
	for _, m := range ms {
		if m[1] != "" {
			ids = append(ids, m[1])
		}
	}
	return ids, len(ms) > 0
}

// inputText 把工具参数摊成一段文字，用来找条目路径。
func inputText(input any) string {
	switch v := input.(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}

// command 取出 shell 工具要跑的命令：Claude Code 是 {"command": "…"}，Codex 是 {"command": ["bash","-lc","…"]} 或 {"cmd": "…"}（可能是 JSON 字符串）。
func command(input any, text string) string {
	m, _ := input.(map[string]any)
	if m == nil {
		if s, ok := input.(string); ok && json.Unmarshal([]byte(s), &m) != nil {
			return s
		}
	}
	if m == nil {
		return text
	}
	for _, k := range []string{"command", "cmd"} {
		switch c := m[k].(type) {
		case string:
			return c
		case []any:
			if len(c) > 0 {
				s, _ := c[len(c)-1].(string)
				return s
			}
		}
	}
	return text
}

// shellReads 判断一条命令是不是只在读文件、搜代码：按 && ; | 拆开，每一段的第一个词都是读文件的命令（cd、echo 不算）。
func shellReads(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return false
	}
	segs := regexp.MustCompile(`&&|\|\||;|\||\n`).Split(cmd, -1)
	seen := false
	for _, seg := range segs {
		f := strings.Fields(seg)
		for len(f) > 0 && envAssignRe.MatchString(f[0]) {
			f = f[1:]
		}
		if len(f) == 0 {
			continue
		}
		w := filepath.Base(f[0])
		switch {
		case w == "cd" || w == "echo" || w == "printf" || w == "true" || w == "sort" || w == "uniq" || w == "xargs" || w == "cut" || w == "tr":
			continue
		case w == "git":
			sub := ""
			for _, a := range f[1:] {
				if !strings.HasPrefix(a, "-") {
					sub = a
					break
				}
			}
			if !gitRead[sub] {
				return false
			}
		case !codeCmds[w]:
			return false
		}
		seen = true
	}
	return seen
}

// sideKB 是子代理那几行（同一份记录里 isSidechain）读了哪些条目。
func sideKB(x map[string]any) []string {
	if x["type"] != "assistant" {
		return nil
	}
	msg, _ := x["message"].(map[string]any)
	list, _ := msg["content"].([]any)
	var out []string
	for _, ci := range list {
		if c, _ := ci.(map[string]any); c != nil && c["type"] == "tool_use" {
			ids, _ := kbIDs(inputText(c["input"]))
			out = append(out, ids...)
		}
	}
	return out
}

// subagentKB 读 <会话>/subagents/*.jsonl（新版 Claude Code 把子代理的记录放在这里），
// 把子代理读过的条目按时间记到当时那一问上。
func subagentKB(path string, qs []*Question) {
	if len(qs) == 0 || !strings.HasSuffix(path, ".jsonl") {
		return
	}
	files, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents", "*.jsonl"))
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			if !kbPathRe.Match(line) {
				continue
			}
			var x map[string]any
			if json.Unmarshal(line, &x) != nil {
				continue
			}
			ids := sideKB(x)
			if len(ids) == 0 {
				continue
			}
			t := ts(x)
			i := sort.Search(len(qs), func(i int) bool { return qs[i].Time.After(t) }) - 1
			if i >= 0 && !t.Equal(time.Time{}) {
				qs[i].KBSeen = append(qs[i].KBSeen, ids...)
			}
		}
		f.Close()
	}
}

func uniqStr(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
