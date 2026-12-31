// Package distill 是沉淀：把新会话和新的自动记忆里“该进知识包的事实”抽成候选卡，交给人核实。从不改知识包本身。
//
// 两步，默认用便宜模型（`claude -p --model haiku`，精简系统提示、不给工具、不留会话记录），
// 也可以用第三方模型（distill.model 写 deepseek、minimax 或 models 里配的名字，见 internal/llm）：
//  1. 抽取：每个来源（一条自动记忆，或一个会话里上次沉淀之后的新内容）→ 至多 5 条候选事实，带证据和目标条目；
//  2. 对照：先不调模型，条目里已经有相同的句子就算已覆盖；剩下的按目标条目分组，每个条目调一次，
//     一次比对它名下的全部候选 → 已覆盖（丢弃）/ 新信息 / 与条目冲突。
//
// 省 token 的做法：规则和条目清单放在系统提示里、每次调用一字不差（服务端前缀缓存按缓存价计费）；
// 会话只送新增的部分；对照按条目合并调用；条目全文去掉 frontmatter 再送。
//
// 结果写到 <inbox>/candidates/<日期>-<来源>.md（不进 git），成本记到 state/distill-log.jsonl。
package distill

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/jev"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/llm"
	"github.com/Episkey-G/codecairn/internal/match"
)

var (
	frontTypeRe = regexp.MustCompile(`(?m)^\s*type:\s*(\w+)`)
	claimLineRe = regexp.MustCompile(`(?m)^- \*\*结论\*\*：(.+)$`)
	slugRe      = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
)

// Redact 用于过滤模型输入和日志。
func Redact(text string) string { return core.Redact(text) }

const extractRules = `只抽“以后排障、开发或操作还会用到、能被代码/配置/命令验证”的事实：机制、配置位置、字段含义、命令用法、坑和不变量、改动步骤、现状数据。
不要抽：一次性的任务进度、还没合并的分支或 MR 的内容和状态、还没定的方案、某次发布进行到哪一步、个人偏好、对话礼节、人名和联系方式、任何口令/密钥/token、纯猜测。
每条事实一句话（≤120 字），写清主体；URL、IP、端口、命令、字段名、表名、配置键这类具体值从原文逐字照抄，不改写、不省略，长度不够就少写解释；
环境地址（测试、预发、生产的入口 URL）、接入方式和账号从哪申请这类以后要直接拿来用的值，原文里有就优先抽，每个环境单独一条；
不写全局否定（“X 不存在”“没有 Y”），只写在哪里没找到（“在 <仓库/文件> 里没找到 Y”）；只是助手推断、没有命令输出或用户原话支持的，confidence 填 low；evidence 填能核实它的依据（仓库:路径、commit、命令、表名、页面），原文没有就留空；target 从给定条目清单里选最相关的 id，都不合适就填 new。最多 5 条，没有就返回空数组。只输出 JSON。`

const judgeSys = `你在比对几条候选事实和知识库里的一篇条目。对每条候选（按编号 i）判断：
- covered：条目已经写了同样的意思（措辞不同也算）；
- new：条目没写，是补充；
- conflict：条目里有与它矛盾的说法（在 note 里引用条目原句，≤80 字）。
note 只在 conflict 时填。只输出 JSON。`

var extractSchema = map[string]any{"type": "object", "properties": map[string]any{"items": map[string]any{"type": "array", "items": map[string]any{
	"type": "object", "properties": map[string]any{
		"claim": map[string]any{"type": "string"}, "evidence": map[string]any{"type": "string"}, "target": map[string]any{"type": "string"},
		"confidence": map[string]any{"type": "string", "enum": []string{"high", "medium", "low"}}},
	"required": []string{"claim", "evidence", "target", "confidence"}}}}, "required": []string{"items"}}

var judgeSchema = map[string]any{"type": "object", "properties": map[string]any{"verdicts": map[string]any{"type": "array", "items": map[string]any{
	"type": "object", "properties": map[string]any{
		"i":       map[string]any{"type": "integer"},
		"verdict": map[string]any{"type": "string", "enum": []string{"covered", "new", "conflict"}},
		"note":    map[string]any{"type": "string"}},
	"required": []string{"i", "verdict", "note"}}}}, "required": []string{"verdicts"}}

// ClaudeBin 找 claude 命令。
func ClaudeBin() string { return llm.ClaudeBin() }

// Usage 是一次或多次模型调用的花费和 token 数。
type Usage = llm.Usage

// Asker 调一次模型：返回结构化输出（可能为 nil）和用量。
type Asker func(system, prompt string, schema map[string]any) (map[string]any, Usage)

// Distiller 跑沉淀。
type Distiller struct {
	WS    *core.Workspace
	Store *core.Store
	Ask   Asker
	// Judge 是对照用的模型；nil 时用 Ask
	Judge      Asker
	extractSys string
	memoryDir  string
	initErr    error
	lastFailed bool
}

// ScopeText 是告诉模型“这个知识库收什么”的一段话。
func ScopeText(ws *core.Workspace, store *core.Store) string {
	if s := strings.TrimSpace(ws.Settings.Distill.Scope); s != "" {
		return s
	}
	var parts []string
	for _, pack := range store.PackDirs(true) {
		desc := ""
		if f, err := core.ReadFront(filepath.Join(ws.PacksDir(), pack, "SKILL.md")); err == nil {
			if d := f.Meta.Get("description"); d != nil {
				desc = core.PyStr(d)
			}
		}
		parts = append(parts, fmt.Sprintf("- %s：%s", pack, core.Head(desc, 300)))
	}
	return "知识库收这些领域的事实：\n" + strings.Join(parts, "\n")
}

// New 构造 Distiller；ask 为 nil 时按 distill.model / distill.judge_model 建模型（建不出来时 Run 报错）。
func New(ws *core.Workspace, store *core.Store, ask Asker) *Distiller {
	d := &Distiller{WS: ws, Store: store, Ask: ask, memoryDir: filepath.Join(ws.InboxDir(), "memory")}
	d.extractSys = "你是团队知识库的候选事实抽取器。" + ScopeText(ws, store) + "\n" + extractRules
	if d.Ask == nil {
		cfg := ws.Settings.Distill
		d.Ask, d.initErr = Model(ws, cfg.Model)
		if d.initErr == nil && cfg.JudgeModel != "" && cfg.JudgeModel != cfg.Model {
			d.Judge, d.initErr = Model(ws, cfg.JudgeModel)
		}
	}
	return d
}

// Check 检查沉淀用的模型能不能用（claude 命令在不在、密钥在不在），不调模型。
func Check(ws *core.Workspace) error {
	cfg := ws.Settings.Distill
	for _, name := range []string{cfg.Model, cfg.JudgeModel} {
		if name == "" {
			continue
		}
		if _, err := llm.New(ws, name); err != nil {
			return err
		}
	}
	return nil
}

// Model 把一个模型名包成 Asker。
func Model(ws *core.Workspace, name string) (Asker, error) {
	cl, err := llm.New(ws, name)
	if err != nil {
		return nil, err
	}
	llm.SetBudget(cl, ws.Settings.Distill.BudgetPerCall)
	return func(system, prompt string, schema map[string]any) (map[string]any, Usage) {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		r, err := cl.Ask(ctx, llm.Request{System: system, Prompt: prompt, Schema: schema, MaxTokens: 8192})
		if err != nil || r == nil {
			return nil, Usage{}
		}
		return r.JSON, r.Usage
	}, nil
}

func (d *Distiller) judge() Asker {
	if d.Judge != nil {
		return d.Judge
	}
	return d.Ask
}

type state struct {
	Memory   map[string]float64 `json:"memory"`
	Sessions map[string]float64 `json:"sessions"`
	// SessionChars 是每个会话上次沉淀时文字部分有多长（字符）：会话接着聊之后只送新增的部分
	SessionChars map[string]int `json:"session_chars,omitempty"`
	// MemoryParas 是每个记忆文件已经送给模型的段落（摘要）：文件改了之后只送没送过的段落
	MemoryParas map[string][]string `json:"memory_paras,omitempty"`
}

func (d *Distiller) loadState() *state {
	s := &state{Memory: map[string]float64{}, Sessions: map[string]float64{}}
	if data, err := os.ReadFile(d.WS.State("distill-state.json")); err == nil {
		_ = json.Unmarshal(data, s)
	}
	if s.Memory == nil {
		s.Memory = map[string]float64{}
	}
	if s.Sessions == nil {
		s.Sessions = map[string]float64{}
	}
	if s.SessionChars == nil {
		s.SessionChars = map[string]int{}
	}
	if s.MemoryParas == nil {
		s.MemoryParas = map[string][]string{}
	}
	return s
}

func (d *Distiller) saveState(s *state) {
	_ = os.MkdirAll(d.WS.StateDir(), 0o755)
	if data, err := index.MarshalJSON(s, ""); err == nil {
		_ = os.WriteFile(d.WS.State("distill-state.json"), data, 0o644)
	}
}

// Source 是一个待处理的来源。Chars 是会话文字部分的总长度（处理完记进状态）。
// 记忆文件按段落送：Paras 是这一段送的段落摘要，Last 表示这是这个文件这次的最后一段（处理完才记下修改时间）。
type Source struct {
	Kind, Key, Label, Text string
	MTime                  float64
	Chars                  int
	Paras                  []string
	Last                   bool
	Part                   int // 记忆文件分段送时的段号（从 1 起；不分段时为 0）
}

// minNewChars 是会话新增内容少于这么多字符时先不处理，等攒多了再一起送（同样的规则也用在新会话上）。
const minNewChars = 800

// overlapChars 是续上的会话往前多带的字符数，让模型看到新内容的上下文。
const overlapChars = 600

func mtime(p string) (float64, time.Time, bool) {
	fi, err := os.Stat(p)
	if err != nil {
		return 0, time.Time{}, false
	}
	t := fi.ModTime()
	return float64(t.UnixNano()) / 1e9, t, true
}

func sameMtime(a, b float64) bool { d := a - b; return d < 1e-6 && d > -1e-6 }

func (d *Distiller) memorySources(s *state, since string) []Source {
	files, _ := filepath.Glob(filepath.Join(d.memoryDir, "*", "*.md"))
	sort.Strings(files)
	var out []Source
	limit := d.WS.Settings.Distill.MaxSourceChars
	for _, f := range files {
		if filepath.Base(f) == "MEMORY.md" {
			continue
		}
		mt, t, ok := mtime(f)
		if !ok || t.Format("2006-01-02") < since {
			continue
		}
		if prev, seen := s.Memory[f]; seen && sameMtime(prev, mt) {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		text := string(data)
		if m := frontTypeRe.FindStringSubmatch(text); m != nil && (m[1] == "feedback" || m[1] == "user") { // 偏好和纠正留在记忆里
			continue
		}
		rel, _ := filepath.Rel(d.memoryDir, f)
		out = append(out, memoryChunks(f, rel, mt, text, s.MemoryParas[f], limit)...)
	}
	return out
}

// memoryParagraph 是记忆文件里的一段：所在小节的标题和正文。
type memoryParagraph struct{ heading, text, hash string }

func paraHash(heading, text string) string {
	h := sha1.Sum([]byte(heading + "\n" + strings.Join(strings.Fields(text), " ")))
	return hex.EncodeToString(h[:6])
}

// splitMemory 按空行把记忆文件切成段落，记下每段所在的小节标题；frontmatter 单独算一段。
// 超过 limit 字的段落按行再切（单行也超长就按字切），每块单独记，保证每块都能整块送出去。
func splitMemory(text string, limit int) []memoryParagraph {
	if limit <= 0 {
		limit = 9000
	}
	room := limit - 200 // 给小节标题留位置
	if room < 100 {
		room = limit
	}
	var out []memoryParagraph
	heading := ""
	add := func(b string) {
		out = append(out, memoryParagraph{heading: heading, text: b, hash: paraHash(heading, b)})
	}
	for _, block := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		b := strings.TrimSpace(block)
		if b == "" {
			continue
		}
		if first := strings.SplitN(b, "\n", 2)[0]; strings.HasPrefix(first, "#") {
			heading = first
		}
		if len([]rune(b)) <= room {
			add(b)
			continue
		}
		var cur []rune
		for _, line := range strings.Split(b, "\n") {
			r := []rune(line)
			for len(r) > room {
				if len(cur) > 0 {
					add(string(cur))
					cur = nil
				}
				add(string(r[:room]))
				r = r[room:]
			}
			if len(cur) > 0 && len(cur)+1+len(r) > room {
				add(string(cur))
				cur = nil
			}
			if len(cur) > 0 {
				cur = append(cur, '\n')
			}
			cur = append(cur, r...)
		}
		if len(cur) > 0 {
			add(string(cur))
		}
	}
	return out
}

// memoryChunks 把记忆文件里还没送过的段落切成不超过 limit 字的几段来源。
// 以前只送文件开头 limit 字：长文件后面的内容（例如接入指南末尾的测试环境地址）从来没送过。
func memoryChunks(f, rel string, mt float64, text string, sent []string, limit int) []Source {
	done := map[string]bool{}
	for _, h := range sent {
		done[h] = true
	}
	var fresh []memoryParagraph
	if limit <= 0 {
		limit = 9000
	}
	for _, p := range splitMemory(text, limit) {
		if !done[p.hash] {
			fresh = append(fresh, p)
		}
	}
	if len(fresh) == 0 {
		return []Source{{Kind: "memory", Key: f, MTime: mt, Label: "记忆 " + rel, Last: true}}
	}
	var out []Source
	var b strings.Builder
	var hashes []string
	cur := ""
	flush := func() {
		if b.Len() > 0 {
			out = append(out, Source{Kind: "memory", Key: f, MTime: mt, Text: b.String(), Paras: hashes})
		}
		b.Reset()
		hashes, cur = nil, ""
	}
	for _, p := range fresh {
		piece := p.text
		if p.heading != "" && p.heading != cur && !strings.HasPrefix(p.text, p.heading) {
			piece = p.heading + "\n" + piece // 带上小节标题，模型知道这段在讲什么
		}
		n := len([]rune(piece))
		if b.Len() > 0 && len([]rune(b.String()))+n+2 > limit {
			flush()
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(core.Head(piece, limit))
		hashes = append(hashes, p.hash)
		cur = p.heading
	}
	flush()
	for i := range out {
		out[i].Label = "记忆 " + rel
		if len(out) > 1 {
			out[i].Label += fmt.Sprintf("（第 %d/%d 段）", i+1, len(out))
			out[i].Part = i + 1
		}
	}
	out[len(out)-1].Last = true
	return out
}

type capture struct {
	Time           string `json:"time"`
	SessionID      string `json:"session_id"`
	Cwd            string `json:"cwd"`
	TranscriptPath string `json:"transcript_path"`
}

func (d *Distiller) sessionSources(s *state, since string) []Source {
	markers := d.WS.Settings.Distill.ProjectMarkers
	f, err := os.Open(d.WS.State("capture.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	latest := map[string]capture{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		var c capture
		if json.Unmarshal(sc.Bytes(), &c) != nil || len(c.Time) < 10 || c.Time[:10] < since {
			continue
		}
		hit := len(markers) == 0 || d.ownsDir(c.Cwd)
		for _, m := range markers {
			if strings.Contains(c.Cwd, m) {
				hit = true
			}
		}
		if !hit {
			continue
		}
		if _, ok := latest[c.SessionID]; !ok {
			order = append(order, c.SessionID)
		}
		latest[c.SessionID] = c
	}
	var out []Source
	for _, sid := range order {
		c := latest[sid]
		mt, _, ok := mtime(c.TranscriptPath)
		if !ok {
			continue
		}
		if prev, seen := s.Sessions[sid]; seen && sameMtime(prev, mt) {
			continue
		}
		full := []rune(TranscriptText(c.TranscriptPath, 0))
		done := s.SessionChars[sid]
		if done > len(full) { // 会话被压缩或改写过：当成新的
			done = 0
		}
		if len(full)-done < minNewChars {
			continue
		}
		label := fmt.Sprintf("会话 %s（%s）", core.Head(sid, 8), filepath.Base(c.Cwd))
		from := 0
		if done > 0 {
			from = done - overlapChars
			if from < 0 {
				from = 0
			}
			label += "，接上次之后的新内容"
		}
		text := full[from:]
		if limit := d.WS.Settings.Distill.MaxSourceChars; limit > 0 && len(text) > limit {
			text = text[len(text)-limit:]
		}
		out = append(out, Source{Kind: "session", Key: sid, MTime: mt, Text: string(text), Chars: len(full), Label: label})
	}
	return out
}

// ownsDir 判断目录在不在这个库登记的仓库或项目根下：这些会话本来就归这个库，不受 project_markers 限制
// （按仓库归属自动登记的新仓库不用再去改 project_markers）。
func (d *Distiller) ownsDir(cwd string) bool {
	for _, m := range []map[string]string{d.WS.Repos, d.WS.Projects} {
		for _, p := range m {
			if core.Within(cwd, p) {
				return true
			}
		}
	}
	return false
}

// TranscriptText 只取用户和助手的文字，加上工具调用的一行摘要；不取工具输出。取末尾 limit 个字符（0 不限）。
func TranscriptText(path string, limit int) string {
	return TranscriptWindow(path, limit, time.Time{}, time.Time{})
}

// TranscriptWindow limits a correction review to the original and follow-up turns.
func TranscriptWindow(path string, limit int, from, end time.Time) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var parts []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		var x map[string]any
		if json.Unmarshal(sc.Bytes(), &x) != nil {
			continue
		}
		if !from.IsZero() {
			raw, _ := x["timestamp"].(string)
			ts, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil || ts.Before(from) || !ts.Before(end) {
				continue
			}
			if side, _ := x["isSidechain"].(bool); side {
				continue
			}
		}
		if b, _ := x["isMeta"].(bool); b {
			continue
		}
		if b, _ := x["isCompactSummary"].(bool); b {
			continue
		}
		if p, ok := x["payload"].(map[string]any); ok { // Codex 的会话记录（~/.codex/sessions/…/rollout-*.jsonl）
			parts = append(parts, codexPart(x, p)...)
			continue
		}
		msg, _ := x["message"].(map[string]any)
		content := msg["content"]
		switch x["type"] {
		case "user":
			if s, ok := content.(string); ok && !strings.HasPrefix(strings.TrimLeft(s, " \t\n"), "<") {
				parts = append(parts, "【用户】"+core.Head(s, 1500))
			} else if list, ok := content.([]any); ok {
				for _, ci := range list {
					c, _ := ci.(map[string]any)
					if t, _ := c["text"].(string); c["type"] == "text" && !strings.HasPrefix(strings.TrimLeft(t, " \t\n"), "<") {
						parts = append(parts, "【用户】"+core.Head(t, 1500))
					}
				}
			}
		case "assistant":
			list, _ := content.([]any)
			for _, ci := range list {
				c, _ := ci.(map[string]any)
				if c == nil {
					continue
				}
				if t, _ := c["text"].(string); c["type"] == "text" && strings.TrimSpace(t) != "" {
					parts = append(parts, "【助手】"+core.Head(t, 2000))
				} else if c["type"] == "tool_use" {
					inp, _ := c["input"].(map[string]any)
					brief := ""
					for _, k := range []string{"command", "file_path", "pattern"} {
						if v, ok := inp[k]; ok && v != nil && fmt.Sprint(v) != "" {
							brief = fmt.Sprint(v)
							break
						}
					}
					if brief != "" {
						parts = append(parts, fmt.Sprintf("【工具 %v】%s", c["name"], core.Head(brief, 160)))
					}
				}
			}
		}
	}
	r := []rune(strings.Join(parts, "\n"))
	if limit > 0 && len(r) > limit {
		r = r[len(r)-limit:]
	}
	return string(r)
}

// codexPart 把 Codex 会话记录的一行转成和 Claude 一样的“【用户】【助手】【工具】”片段。
func codexPart(x, p map[string]any) []string {
	if x["type"] != "response_item" {
		return nil
	}
	switch p["type"] {
	case "message":
		var out []string
		list, _ := p["content"].([]any)
		for _, ci := range list {
			c, _ := ci.(map[string]any)
			t, _ := c["text"].(string)
			if strings.TrimSpace(t) == "" || strings.HasPrefix(strings.TrimLeft(t, " \t\n"), "<") {
				continue
			}
			switch p["role"] {
			case "user":
				out = append(out, "【用户】"+core.Head(t, 1500))
			case "assistant":
				out = append(out, "【助手】"+core.Head(t, 2000))
			}
		}
		return out
	case "function_call", "custom_tool_call", "local_shell_call":
		raw := p["arguments"]
		if raw == nil {
			raw = p["input"]
		}
		if raw == nil {
			raw = p["action"]
		}
		brief := ""
		switch v := raw.(type) {
		case string:
			var m map[string]any
			if json.Unmarshal([]byte(v), &m) == nil {
				raw = m
			} else {
				brief = v
			}
		}
		if m, ok := raw.(map[string]any); ok {
			switch c := m["command"].(type) {
			case string:
				brief = c
			case []any:
				ps := make([]string, len(c))
				for i, y := range c {
					ps[i] = fmt.Sprint(y)
				}
				brief = strings.Join(ps, " ")
			}
		}
		if brief == "" {
			return nil
		}
		name, _ := p["name"].(string)
		if name == "" {
			name = "shell"
		}
		return []string{fmt.Sprintf("【工具 %s】%s", name, core.Head(brief, 160))}
	}
	return nil
}

// entryText 是条目的标题和正文：frontmatter（锚点、提交号、指纹）对判断“写没写过”没用，不送。
func (d *Distiller) entryText(route *index.Route, id string) string {
	for _, e := range route.Entries {
		if e.ID == id {
			ent, err := d.Store.Load(e.Pack, id)
			if err != nil {
				return ""
			}
			return core.Head("# "+ent.Title()+"\n"+strings.TrimSpace(ent.Body()), 8000)
		}
	}
	return ""
}

var sentenceSplit = regexp.MustCompile(`[。！？\n]+`)

// SameClaim 只消除排版差异。相似度无法区分数值、否定和新增例外。
func SameClaim(a, b string) bool {
	normalize := func(s string) string { return strings.TrimSuffix(strings.TrimSpace(s), "。") }
	return normalize(a) == normalize(b)
}

// coveredLocally 在本机跳过正文里已有的相同说法。
func coveredLocally(claim, entry string) bool {
	for _, s := range sentenceSplit.Split(entry, -1) {
		s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "- "))
		if len([]rune(s)) >= 8 && SameClaim(claim, s) {
			return true
		}
	}
	return false
}

// Catalog 是条目清单（id：标题），放在抽取的系统提示里。
func Catalog(route *index.Route) string {
	var cat []string
	for _, e := range route.Entries {
		cat = append(cat, fmt.Sprintf("- %s：%s", e.ID, e.Title))
	}
	return "条目清单（target 从这里选）：\n" + strings.Join(cat, "\n")
}

// Item 是一条候选。
type Item struct{ Claim, Evidence, Target, Confidence, Verdict, Note string }

func str(m map[string]any, k string) string {
	if s, ok := m[k].(string); ok {
		return s
	}
	return ""
}

// Similar 是两句话的字符二元组 Jaccard 相似度。
func Similar(a, b string) float64 {
	x, y := match.Bigrams(a), match.Bigrams(b)
	inter, union := 0, len(y)
	for k := range x {
		if y[k] {
			inter++
		} else {
			union++
		}
	}
	if union == 0 {
		union = 1
	}
	return float64(inter) / float64(union)
}

func usageForDecision(u jev.Usage) Usage {
	if u.Status != "ok" {
		return Usage{}
	}
	return Usage{InputTokens: u.Input, OutputTokens: u.Output, Calls: 1, CostUSD: u.EstimatedUSD()}
}

// Process 处理一个来源。
//
// 系统提示 = 规则 + 条目清单，同一次沉淀里每次调用都一样，命中服务端的前缀缓存；来源只放在用户消息里。
func (d *Distiller) Process(src Source, route *index.Route, existing []string) ([]Item, Usage) {
	var cost Usage
	ids := map[string]bool{}
	for _, e := range route.Entries {
		ids[e.ID] = true
	}
	out, c := d.Ask(d.extractSys+"\n\n"+Catalog(route), fmt.Sprintf("来源：%s\n----\n%s", src.Label, Redact(src.Text)), extractSchema)
	cost.Add(c)
	d.lastFailed = out == nil
	rawItems, _ := out["items"].([]any)
	var kept []Item
	for i, ri := range rawItems {
		if i >= 5 {
			break
		}
		it, _ := ri.(map[string]any)
		claim := strings.TrimSpace(Redact(str(it, "claim")))
		evidence := strings.TrimSpace(Redact(str(it, "evidence")))
		if claim == "" || (src.Kind == "session" && evidence == "") {
			continue
		}
		dup := false
		for _, e := range existing {
			dup = dup || SameClaim(claim, e)
		}
		for _, k := range kept {
			dup = dup || SameClaim(claim, k.Claim)
		}
		if dup {
			continue
		}
		target := str(it, "target")
		if !ids[target] {
			target = "new"
			if hits := match.FindText(route.Entries, claim, 3, 3, 0.5); len(hits) > 0 {
				target = hits[0].Entry.ID
			}
		}
		conf := str(it, "confidence")
		if conf == "" {
			conf = "low"
		}
		kept = append(kept, Item{Claim: claim, Evidence: evidence, Target: target, Confidence: conf, Verdict: "new"})
	}
	// 对照：按目标条目分组，每个条目一次调用
	byTarget := map[string][]int{}
	var targets []string
	texts := map[string]string{}
	for i, it := range kept {
		if it.Target == "new" {
			continue
		}
		if _, ok := texts[it.Target]; !ok {
			texts[it.Target] = d.entryText(route, it.Target)
		}
		if coveredLocally(it.Claim, texts[it.Target]) {
			kept[i].Verdict = "covered"
			continue
		}
		if len(byTarget[it.Target]) == 0 {
			targets = append(targets, it.Target)
		}
		byTarget[it.Target] = append(byTarget[it.Target], i)
	}
	for _, t := range targets {
		// 仅跳过明显重复的候选。补充、冲突和不确定的判断仍由原流程核查。
		if jev.Enabled(d.WS) {
			var checks []string
			for _, i := range byTarget[t] {
				checks = append(checks, "资料是否完整包含以下事实，包括数值、适用范围和例外？有新增、冲突或无法判断均为否。"+kept[i].Claim)
			}
			scores, u := jev.Ask(d.WS, texts[t], checks)
			cost.Add(usageForDecision(u))
			if scores != nil {
				var remaining []int
				for j, i := range byTarget[t] {
					if scores[j] >= 0.98 {
						kept[i].Verdict = "covered"
					} else {
						remaining = append(remaining, i)
					}
				}
				byTarget[t] = remaining
				if len(remaining) == 0 {
					continue
				}
			}
		}
		var lines []string
		for n, i := range byTarget[t] {
			lines = append(lines, fmt.Sprintf("[%d] %s", n+1, kept[i].Claim))
		}
		j, c := d.judge()(judgeSys, fmt.Sprintf("条目 %s：\n%s\n----\n候选事实：\n%s", t, texts[t], strings.Join(lines, "\n")), judgeSchema)
		cost.Add(c)
		vs, _ := j["verdicts"].([]any)
		for _, vi := range vs {
			v, _ := vi.(map[string]any)
			n, ok := v["i"].(float64)
			if !ok || int(n) < 1 || int(n) > len(byTarget[t]) {
				continue
			}
			i := byTarget[t][int(n)-1]
			if verdict := str(v, "verdict"); verdict == "covered" || verdict == "new" || verdict == "conflict" {
				kept[i].Verdict = verdict
			}
			kept[i].Note = Redact(str(v, "note"))
		}
	}
	var res []Item
	for _, it := range kept {
		if it.Verdict != "covered" {
			res = append(res, it)
		}
	}
	return res, cost
}

// WriteCard 写一张候选卡。
func (d *Distiller) WriteCard(src Source, items []Item) (string, error) {
	dir := inbox.CardsDir(d.WS)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	slug := strings.Trim(core.Head(slugRe.ReplaceAllString(strings.TrimSuffix(filepath.Base(src.Key), ".md"), "-"), 40), "-")
	if src.Part > 0 {
		slug += fmt.Sprintf("-p%d", src.Part)
	}
	base := fmt.Sprintf("%s-%s-%s", time.Now().Format("2006-01-02"), src.Kind, slug)
	p := filepath.Join(dir, base+".md")
	for n := 2; core.IsFile(p); n++ { // 同一天同一来源再抽一次（文件又改了、分段续送）：另起一张，不覆盖没处理的卡
		p = filepath.Join(dir, fmt.Sprintf("%s-%d.md", base, n))
	}
	tset := map[string]bool{}
	for _, i := range items {
		tset[i.Target] = true
	}
	targets := make([]string, 0, len(tset))
	for t := range tset {
		targets = append(targets, t)
	}
	sort.Strings(targets)
	lines := []string{"---", "status: pending", "source: " + src.Label, "source_key: " + src.Key,
		"created: " + time.Now().Format(time.RFC3339), "targets: [" + strings.Join(targets, ", ") + "]", "---", "",
		"# 候选：" + src.Label, "", fmt.Sprintf("由 codecairn distill（%s）抽取，未核实。周整理时逐条对照代码核实，再改条目或丢弃。", d.WS.Settings.Distill.Model), ""}
	for _, i := range items {
		tag := map[string]string{"conflict": "⚠ 与条目冲突", "new": "补充"}[i.Verdict]
		note := ""
		if i.Note != "" {
			note = "：" + i.Note
		}
		ev := i.Evidence
		if ev == "" {
			ev = "（无，需补）"
		}
		lines = append(lines, "- **结论**："+i.Claim, fmt.Sprintf("  - 目标：`%s`（%s，置信度 %s）%s", i.Target, tag, i.Confidence, note), "  - 证据："+ev)
	}
	if tset["new"] {
		// 建议新建的条目：把命名规范带上，人或 Agent 用 codecairn new 建时直接起对名字
		guide := d.WS.NamingGuide("")
		var pre []string
		for _, p := range sortedPacks(d.WS.Settings.Naming.Packs) {
			if pn := d.WS.Settings.Naming.Packs[p]; pn.Prefix != "" {
				pre = append(pre, p+" 用 "+pn.Prefix+"-")
			}
		}
		if len(pre) > 0 {
			guide += "各包前缀：" + strings.Join(pre, "，") + "。"
		}
		lines = append(lines, "", "> 目标是 `new` 的要新建条目：`codecairn new <包>/<id> --kind <类别> --name <短名>`。"+guide)
	}
	return p, os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func (d *Distiller) existingClaims() []string {
	dir := inbox.CardsDir(d.WS)
	a, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	b, _ := filepath.Glob(filepath.Join(dir, "done", "*.md")) // 已归档的也算，避免重复抽
	var claims []string
	for _, f := range append(a, b...) {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, m := range claimLineRe.FindAllStringSubmatch(string(data), -1) {
			claims = append(claims, m[1])
		}
	}
	return claims
}

// PendingSources 是下次沉淀会处理的来源（since 为空时用配置的天数），不调模型、不写文件。
func (d *Distiller) PendingSources(since string) []Source {
	if since == "" {
		since = time.Now().AddDate(0, 0, -d.WS.Settings.Distill.SinceDays).Format("2006-01-02")
	}
	st := d.loadState()
	return append(d.memorySources(st, since), d.sessionSources(st, since)...)
}

// Run 处理新来源，返回生成的卡数。
func (d *Distiller) Run(since string, limit int, dryRun, doNotify bool, out func(string), prog string) (int, error) {
	cfg := d.WS.Settings.Distill
	if since == "" {
		since = time.Now().AddDate(0, 0, -cfg.SinceDays).Format("2006-01-02")
	}
	if limit <= 0 {
		limit = cfg.Limit
	}
	st := d.loadState()
	route := index.LoadRoute(d.WS)
	sources := append(d.memorySources(st, since), d.sessionSources(st, since)...)
	if len(sources) > limit {
		sources = sources[:limit]
	}
	if dryRun {
		est := EstimateTokens(d.extractSys + Catalog(route))
		total := 0
		for _, s := range sources {
			if strings.TrimSpace(s.Text) == "" {
				continue
			}
			t := EstimateTokens(s.Text)
			total += t
			out(fmt.Sprintf("%s %d 字符，约 %d tokens", s.Label, len([]rune(s.Text)), t))
		}
		out(fmt.Sprintf("共 %d 个来源；抽取约送 %d tokens 的来源，外加每次调用约 %d tokens 的固定前缀（规则和条目清单，可命中缓存）；对照另算", len(sources), total, est))
		return 0, nil
	}
	if d.initErr != nil {
		return 0, d.initErr
	}
	failures := 0
	existing := d.existingClaims()
	var total Usage
	cards := 0
	spent := MonthSpent(d.WS, time.Now())
	paused := false
	for _, s := range sources {
		if b := cfg.MonthlyBudgetUSD; b > 0 && spent >= b {
			msg := fmt.Sprintf("本月沉淀已花 $%.2f，到了上限 $%.2f", spent, b)
			if cfg.OnBudgetExceeded != "warn" {
				out(msg + "，暂停到下个月（改 distill.monthly_budget_usd 或设 on_budget_exceeded: warn）")
				paused = true
				break
			}
			out(msg + "，按 on_budget_exceeded: warn 继续")
			cfg.MonthlyBudgetUSD = 0
		}
		if s.Kind == "memory" && strings.TrimSpace(s.Text) == "" { // 只是改了没送过的段落以外的地方：记下修改时间，不调模型
			st.Memory[s.Key] = s.MTime
			d.saveState(st)
			continue
		}
		items, cost := d.Process(s, route, existing)
		total.Add(cost)
		spent += cost.CostUSD
		if d.lastFailed {
			// 调用失败（密钥不对、网络、限流）：这个来源下次再处理；连着失败就停，免得白跑
			failures++
			out(s.Label + "：模型调用失败，下次再处理")
			if failures >= 3 {
				out("连续 3 次调用失败，停止这次沉淀；检查模型配置和密钥（distill.model = " + cfg.Model + "）")
				break
			}
			continue
		}
		failures = 0
		if len(items) > 0 {
			p, err := d.WriteCard(s, items)
			if err != nil {
				return cards, err
			}
			cards++
			for _, i := range items {
				existing = append(existing, i.Claim)
			}
			rel, _ := filepath.Rel(d.WS.Root, p)
			out(fmt.Sprintf("%s → %d 条 → %s", s.Label, len(items), rel))
		}
		if s.Kind == "memory" {
			st.MemoryParas[s.Key] = append(st.MemoryParas[s.Key], s.Paras...)
			if s.Last {
				st.Memory[s.Key] = s.MTime
				st.MemoryParas[s.Key] = keepCurrent(s.Key, st.MemoryParas[s.Key], cfg.MaxSourceChars)
			}
		} else {
			st.Sessions[s.Key] = s.MTime
			st.SessionChars[s.Key] = s.Chars
		}
		d.saveState(st)
		ledger.Append(d.WS, "distill-log.jsonl", struct {
			Time         string  `json:"time"`
			Source       string  `json:"source"`
			Model        string  `json:"model"`
			Items        int     `json:"items"`
			CostUSD      float64 `json:"cost_usd"`
			InputTokens  int     `json:"input_tokens"`
			OutputTokens int     `json:"output_tokens"`
			CacheRead    int     `json:"cache_read_input_tokens"`
			CacheWrite   int     `json:"cache_creation_input_tokens"`
		}{ledger.UTC(), s.Label, cfg.Model, len(items), roundTo(cost.CostUSD, 5), cost.InputTokens, cost.OutputTokens, cost.CacheRead, cost.CacheWrite})
	}
	out(fmt.Sprintf("处理 %d 个来源，生成 %d 张候选卡，花费 $%.4f（输入 %d、输出 %d、缓存读 %d tokens）", len(sources), cards, total.CostUSD, total.InputTokens, total.OutputTokens, total.CacheRead))
	if paused && doNotify {
		fresh.Notify(prog+" 沉淀", fmt.Sprintf("本月沉淀花费到了上限 $%.2f，已暂停", cfg.MonthlyBudgetUSD), d.WS, "obs")
	}
	if doNotify && cards > 0 {
		fresh.Notify(prog+" 沉淀", fmt.Sprintf("新增 %d 张候选卡，点开逐条核实", cards), d.WS, "inbox")
	}
	return cards, nil
}

// keepCurrent 只留文件里现在还在的段落摘要，状态文件不随改动无限变长。
func keepCurrent(f string, hashes []string, limit int) []string {
	data, err := os.ReadFile(f)
	if err != nil {
		return hashes
	}
	now := map[string]bool{}
	for _, p := range splitMemory(string(data), limit) {
		now[p.hash] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, h := range hashes {
		if now[h] && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// DeferLog 记分诊推迟到下次的结论已经花掉的钱：结论本身不进 triage-log（下次还要处理），花费不能漏。
const DeferLog = "triage-defer.jsonl"

// MonthSpent 是 now 所在自然月（系统时区）里的花费：沉淀、自动分诊和自动复核共用每月额度。
func MonthSpent(ws *core.Workspace, now time.Time) float64 {
	return Spent(ws, now, "2006-01", "distill-log.jsonl", "triage-log.jsonl", "reverify-log.jsonl", DeferLog)
}

// Spent 把这些日志里和 now 同一时段（系统时区，layout 是时段的格式，如 2006-01-02 按天）的花费加起来。
func Spent(ws *core.Workspace, now time.Time, layout string, logs ...string) float64 {
	zone := core.SystemZone()
	period := now.In(zone).Format(layout)
	sum := 0.0
	for _, name := range logs {
		f, err := os.Open(ws.State(name))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var r struct {
				Time string  `json:"time"`
				Cost float64 `json:"cost_usd"`
			}
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				continue
			}
			if t, err := time.Parse(time.RFC3339, r.Time); err == nil && t.In(zone).Format(layout) == period {
				sum += r.Cost
			}
		}
		f.Close()
	}
	return sum
}

func roundTo(f float64, n int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'f', n, 64), 64)
	return v
}

// EstimateTokens 粗估 token 数：汉字约一个字一个 token，其余约四个字符一个 token。只用于 --dry-run 的预估。
func EstimateTokens(s string) int {
	cjk, other := 0, 0
	for _, r := range s {
		if match.IsCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	return cjk + (other+3)/4
}

func sortedPacks(m map[string]core.PackNaming) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
