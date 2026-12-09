package effect

import (
	"bufio"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Question 是会话里的一次提问：从用户发出这句话，到下一句之前 Agent 做的所有事。
type Question struct {
	Session string    `json:"session"`
	Time    time.Time `json:"time"`
	Cwd     string    `json:"-"`
	Q       string    `json:"q"`
	Full    string    `json:"-"`       // 前 600 字，拿来按现在的触发词重新路由
	Len     int       `json:"len"`     // 提问有多少字：任务大小的粗略代理
	Tools   int       `json:"tools"`   // 工具调用次数
	Explore int       `json:"explore"` // 第一次改文件之前的工具调用（找代码、读文件、跑命令）；没改文件就是全部
	// Explore 再按用途拆开（都只算第一次改文件之前的）：运维排查的提问大半步数是在跑查询，不是找代码，
	// 只看 Explore 会把“任务变成了上机器排查”误当成“知识库没帮上找代码”。
	Code    int      `json:"code"`              // 读代码：Read / Grep / Glob，或 grep、rg、cat、sed、find 这类读文件的命令
	Query   int      `json:"query"`             // 执行查询：其他命令（curl、kubectl、ssh、数据库…）、MCP 工具、网页
	KBSteps int      `json:"kb_steps"`          // 读知识库条目（含 Skill）
	Meta    int      `json:"meta"`              // 计划、搜工具、派子代理这类
	KBSeen  []string `json:"kb_seen,omitempty"` // 会话记录里看到读了哪些条目（含用命令读、子代理读的）
	key     string   // 提问时间 + 原文：fork 出来的会话带着父会话的历史，靠它去重
	Edited  bool     `json:"edited"`
	Secs    float64  `json:"secs"`   // 提问到 Agent 最后一个动作，不含等人的时间
	Tokens  int      `json:"tokens"` // 输入（含写缓存）+ 输出，不含读缓存
	Out     int      `json:"out"`    // 输出 token
	Next    string   `json:"next"`   // ok：下一句是新话题；fix：下一句在纠正 / 重问；stop：被打断；""：会话最后一问
	NextQ   string   `json:"next_q,omitempty"`
}

// Session 是一份会话记录解析出来的提问。
type Session struct {
	ID        string
	Path      string
	Cwd       string
	Questions []*Question
}

// fixRe 粗判“下一句是在纠正或重问”：说错了、还是不行、没生效……只看开头 160 个字。
var fixRe = regexp.MustCompile(`(?i)不对|不是这样|不是这个|错了|搞错|理解错|还是不行|还是报错|还是有问题|还是没|仍然|依然|没生效|不生效|没有生效|没用啊|不行啊|并没有|你再看|再检查|重新(看|查|改|来|做)|回滚|撤销|撤回|改回|wrong|incorrect|not work|doesn'?t work|didn'?t work|still (fail|broken|not|error)|revert|undo`)

// IsFix 判断一句话是不是在纠正上一次的回答。
func IsFix(s string) bool {
	r := []rune(s)
	if len(r) > 160 {
		r = r[:160]
	}
	return fixRe.MatchString(string(r))
}

var editTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true, "apply_patch": true}

const maxQuestionSecs = 3600 // 一问超过 1 小时多半是在等人确认，按 1 小时算

type fileKey struct {
	path  string
	mtime time.Time
	size  int64
}

var (
	cacheMu sync.Mutex
	cache   = map[string]struct {
		key fileKey
		s   *Session
	}{}
)

// ParseFile 解析一份会话记录（Claude Code 或 Codex），按文件修改时间缓存。
func ParseFile(path string) *Session {
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	k := fileKey{path, st.ModTime(), st.Size()}
	cacheMu.Lock()
	if c, ok := cache[path]; ok && c.key == k {
		cacheMu.Unlock()
		return c.s
	}
	cacheMu.Unlock()
	s := parse(path)
	cacheMu.Lock()
	cache[path] = struct {
		key fileKey
		s   *Session
	}{k, s}
	cacheMu.Unlock()
	return s
}

func ts(x map[string]any) time.Time {
	s, _ := x["timestamp"].(string)
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func head(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// realPrompt 认出用户真正打的字：去掉命令回显、系统注入（以 < 开头）和工具结果。
func realPrompt(content any) (string, bool) {
	text := ""
	switch c := content.(type) {
	case string:
		text = c
	case []any:
		for _, ci := range c {
			m, _ := ci.(map[string]any)
			if m == nil {
				continue
			}
			if m["type"] == "tool_result" {
				return "", false
			}
			if t, _ := m["text"].(string); m["type"] == "text" || m["type"] == "input_text" {
				text += t
			}
		}
	}
	t := strings.TrimSpace(text)
	if t == "" || strings.HasPrefix(t, "<") || strings.HasPrefix(t, "Caveat:") {
		return "", false
	}
	return t, true
}

func parse(path string) *Session {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	s := &Session{Path: path}
	var cur *Question
	var last time.Time
	seenMsg := map[string]bool{}
	finish := func() {
		if cur != nil && !last.IsZero() {
			if d := last.Sub(cur.Time).Seconds(); d > 0 {
				cur.Secs = min(d, maxQuestionSecs)
			}
		}
	}
	start := func(t time.Time, q string) {
		finish()
		if cur != nil && cur.Next == "" {
			if IsFix(q) {
				cur.Next = "fix"
			} else {
				cur.Next = "ok"
			}
			cur.NextQ = head(q, 80)
		}
		cur = &Question{Session: s.ID, Time: t, Cwd: s.Cwd, Q: head(q, 120), Full: head(q, 600), Len: len([]rune(strings.TrimSpace(q))),
			key: t.UTC().Format(time.RFC3339Nano) + "\x00" + head(q, 200)}
		s.Questions = append(s.Questions, cur)
		last = t
	}
	tool := func(name string, input any, t time.Time) {
		if cur == nil {
			return
		}
		cur.Tools++
		kind, ids := Classify(name, input)
		cur.KBSeen = append(cur.KBSeen, ids...)
		if editTools[name] {
			cur.Edited = true
		} else if !cur.Edited {
			cur.Explore++
			switch kind {
			case KindCode:
				cur.Code++
			case KindKB:
				cur.KBSteps++
			case KindMeta:
				cur.Meta++
			default:
				cur.Query++
			}
		}
		if !t.IsZero() {
			last = t
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		var x map[string]any
		if json.Unmarshal(sc.Bytes(), &x) != nil {
			continue
		}
		if s.ID == "" {
			if id, _ := x["sessionId"].(string); id != "" {
				s.ID = id
			}
		}
		if s.Cwd == "" {
			if c, _ := x["cwd"].(string); c != "" {
				s.Cwd = c
			}
		}
		if p, ok := x["payload"].(map[string]any); ok { // Codex
			codexLine(s, x, p, &cur, &last, start, tool)
			continue
		}
		if b, _ := x["isSidechain"].(bool); b {
			// 子代理的步数不算进主线程，但它读了哪些条目要记下（条目是子代理读的，主线程也用上了）
			if cur != nil {
				cur.KBSeen = append(cur.KBSeen, sideKB(x)...)
			}
			continue
		}
		t := ts(x)
		msg, _ := x["message"].(map[string]any)
		switch x["type"] {
		case "user":
			if b, _ := x["isMeta"].(bool); b {
				continue
			}
			if b, _ := x["isCompactSummary"].(bool); b {
				continue
			}
			if q, ok := realPrompt(msg["content"]); ok {
				if strings.HasPrefix(q, "[Request interrupted by user") {
					if cur != nil {
						cur.Next = "stop"
					}
					continue
				}
				start(t, q)
			} else if cur != nil && !t.IsZero() {
				last = t // 工具结果回来了
			}
		case "assistant":
			if cur == nil {
				continue
			}
			if !t.IsZero() {
				last = t
			}
			list, _ := msg["content"].([]any)
			for _, ci := range list {
				c, _ := ci.(map[string]any)
				if c != nil && c["type"] == "tool_use" {
					n, _ := c["name"].(string)
					tool(n, c["input"], time.Time{})
				}
			}
			id, _ := msg["id"].(string)
			if u, ok := msg["usage"].(map[string]any); ok && (id == "" || !seenMsg[id]) {
				seenMsg[id] = true
				cur.Tokens += num(u["input_tokens"]) + num(u["cache_creation_input_tokens"]) + num(u["output_tokens"])
				cur.Out += num(u["output_tokens"])
			}
		}
	}
	finish()
	subagentKB(path, s.Questions)
	for _, q := range s.Questions {
		q.Session, q.Cwd = s.ID, s.Cwd
		q.KBSeen = uniqStr(q.KBSeen)
	}
	return s
}

func num(v any) int {
	f, _ := v.(float64)
	return int(f)
}

// codexLine 处理 Codex 会话记录（~/.codex/sessions/…/rollout-*.jsonl）的一行。
func codexLine(s *Session, x, p map[string]any, cur **Question, last *time.Time, start func(time.Time, string), tool func(string, any, time.Time)) {
	t := ts(x)
	switch x["type"] {
	case "session_meta":
		if id, _ := p["id"].(string); id != "" && s.ID == "" {
			s.ID = id
		}
		if c, _ := p["cwd"].(string); c != "" && s.Cwd == "" {
			s.Cwd = c
		}
	case "response_item":
		switch p["type"] {
		case "message":
			if p["role"] != "user" {
				if *cur != nil && !t.IsZero() {
					*last = t
				}
				return
			}
			if q, ok := realPrompt(p["content"]); ok {
				start(t, q)
			}
		case "function_call", "custom_tool_call", "local_shell_call":
			n, _ := p["name"].(string)
			var in any = p["arguments"]
			if in == nil {
				in = p["input"]
			}
			if in == nil {
				in = p["action"]
			}
			tool(n, in, t)
		}
	case "event_msg":
		if p["type"] == "token_count" && *cur != nil {
			info, _ := p["info"].(map[string]any)
			u, _ := info["last_token_usage"].(map[string]any)
			in := num(u["input_tokens"]) - num(u["cached_input_tokens"])
			(*cur).Tokens += max(in, 0) + num(u["output_tokens"])
			(*cur).Out += num(u["output_tokens"])
		}
	}
}
