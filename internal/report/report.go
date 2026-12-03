// Package report 统计各会话对知识包的使用和沉淀（读 Claude Code 与 Codex 的会话记录）。
// 只输出统计；逐会话明细写到 state/usage-sessions.json（含每个会话首条提问的前 60 字，不进 git）。
package report

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

const writeBash = `(?s)sed -i|>\s*\S|tee |git commit|\bcp\b|\bmv\b|\b(?:kb|codecairn) (?:stamp|index)|python3? .*<<`

// Session 是一个会话的统计。
type Session struct {
	Tool     string         `json:"tool"`
	SID      string         `json:"sid"`
	Path     string         `json:"path"`
	Cwd      string         `json:"cwd"`
	Start    string         `json:"start"`
	First    string         `json:"first"`
	Relevant bool           `json:"relevant"`
	Skill    []string       `json:"skill"`
	Refs     map[string]int `json:"refs"`
	KBWrite  []string       `json:"kb_write"`
	MemWrite []string       `json:"mem_write"`
	Tools    int            `json:"tools"`
	Ptr      []string       `json:"ptr"`

	skill, kbWrite, memWrite, ptr map[string]bool
}

type scanner struct {
	ws                                                       *core.Workspace
	home                                                     string
	packs                                                    map[string]bool
	ref, skillmd, slash, kbw, kbEdit, memp, write, rel, skip *regexp.Regexp
	projects                                                 []string
	skillDirs                                                []string
}

func quoteAll(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = regexp.QuoteMeta(x)
	}
	return strings.Join(q, "|")
}

func newScanner(ws *core.Workspace, store *core.Store) (*scanner, error) {
	cfg := ws.Settings.Report
	home, _ := os.UserHomeDir()
	packs := store.PackDirs(true)
	alt := quoteAll(packs)
	if alt == "" {
		alt = "^$x" // 不会命中
	}
	ed := regexp.QuoteMeta(ws.Settings.EntriesDir)
	s := &scanner{ws: ws, home: home, packs: map[string]bool{}}
	for _, p := range packs {
		s.packs[p] = true
	}
	s.ref = regexp.MustCompile(fmt.Sprintf(`(?:packs|skills)/(%s)/%s/([a-z0-9-]+)\.md`, alt, ed))
	s.skillmd = regexp.MustCompile(fmt.Sprintf(`(packs|skills)/(%s)/SKILL\.md`, alt))
	s.slash = regexp.MustCompile(fmt.Sprintf(`<command-name>/?(%s)</command-name>`, alt))
	forms := []string{regexp.QuoteMeta(ws.Root)}
	if strings.HasPrefix(ws.Root, home+string(os.PathSeparator)) {
		forms = append(forms, regexp.QuoteMeta("~"+ws.Root[len(home):]))
	}
	f := strings.Join(forms, "|")
	s.kbw = regexp.MustCompile(fmt.Sprintf(`(%s)(/|\b)`, f))
	s.kbEdit = regexp.MustCompile(fmt.Sprintf(`(%s)[^\s'"]*(packs|%s|README|docs)`, f, regexp.QuoteMeta(ws.Settings.ReposFile)))
	s.memp = regexp.MustCompile(regexp.QuoteMeta(filepath.Base(ws.InboxDir())) + `/memory/|/\.claude/projects/[^/]+/memory/`)
	s.write = regexp.MustCompile(writeBash)
	rel := cfg.Relevance
	if rel == "" {
		entries, err := store.Entries("", true)
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for _, e := range entries {
			for _, t := range e.Triggers() {
				if len([]rune(t)) >= 3 {
					set[t] = true
				}
			}
		}
		trig := make([]string, 0, len(set))
		for t := range set {
			trig = append(trig, t)
		}
		sort.Slice(trig, func(i, j int) bool {
			return len(trig[i]) > len(trig[j]) || (len(trig[i]) == len(trig[j]) && trig[i] < trig[j])
		})
		rel = quoteAll(trig)
		if rel == "" {
			rel = "^$x"
		}
	}
	var err error
	if s.rel, err = regexp.Compile("(?i)" + rel); err != nil {
		return nil, core.Errorf("report.relevance 不是合法的正则：%v", err)
	}
	skip := quoteAll(cfg.SkipDirs)
	if skip == "" {
		skip = "^$x"
	}
	s.skip = regexp.MustCompile(skip)
	s.projects = cfg.Projects
	if len(s.projects) == 0 {
		s.projects = ws.Settings.Distill.ProjectMarkers
	}
	for _, d := range ws.SkillDirs() {
		s.skillDirs = append(s.skillDirs, strings.TrimRight(d, "/")+"/")
	}
	return s, nil
}

func newSess(tool, sid, path string) *Session {
	return &Session{Tool: tool, SID: sid, Path: path, Refs: map[string]int{},
		skill: map[string]bool{}, kbWrite: map[string]bool{}, memWrite: map[string]bool{}, ptr: map[string]bool{}}
}

var (
	editCmdRe = regexp.MustCompile(`sed -i|git commit|\b(?:kb|codecairn) stamp|> *[~/]\S*|cp |mv |<<`)
	memCmdRe  = regexp.MustCompile(`>|tee|cp |mv |cat <<`)
)

func (s *scanner) scanInput(ss *Session, name string, inp map[string]any) {
	ss.Tools++
	blob, _ := index.MarshalJSON(inp, "")
	b := string(blob)
	for _, m := range s.ref.FindAllStringSubmatch(b, -1) {
		ss.Refs[m[1]+"/"+m[2]]++
	}
	for _, m := range s.skillmd.FindAllStringSubmatch(b, -1) {
		ss.skill[m[2]+"(读SKILL.md)"] = true
	}
	if sk, _ := inp["skill"].(string); name == "Skill" && s.packs[sk] {
		ss.skill[sk] = true
	}
	fp, _ := inp["file_path"].(string)
	if fp != "" && filepath.IsAbs(fp) {
		fp = core.RealPath(fp) // 知识库搬过家、旧路径留了软链时，历史记录也能对上
	}
	switch name {
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		inKB := strings.HasPrefix(fp, s.ws.Root+string(os.PathSeparator))
		for _, d := range s.skillDirs {
			for p := range s.packs {
				inKB = inKB || strings.HasPrefix(fp, d+p+"/")
			}
		}
		if inKB && !s.memp.MatchString(fp) {
			v := fp
			if strings.HasPrefix(fp, s.ws.Root) {
				v, _ = filepath.Rel(s.ws.Root, fp)
			}
			ss.kbWrite[v] = true
		}
		if s.memp.MatchString(fp) {
			ss.memWrite[filepath.Base(filepath.Dir(fp))+"/"+filepath.Base(fp)] = true
		}
	}
	cmd, _ := inp["command"].(string)
	if name != "Write" && name != "Edit" && name != "MultiEdit" && cmd != "" && s.kbw.MatchString(cmd) && s.write.MatchString(cmd) {
		if s.kbEdit.MatchString(cmd) && editCmdRe.MatchString(cmd) {
			if strings.Contains(cmd, "git commit") {
				ss.kbWrite["bash:commit"] = true
			} else {
				ss.kbWrite["bash:edit"] = true
			}
		}
	}
	if cmd != "" && s.memp.MatchString(cmd) && memCmdRe.MatchString(cmd) {
		ss.memWrite["bash"] = true
	}
}

func textOf(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	var out []string
	list, _ := content.([]any)
	for _, ci := range list {
		c, _ := ci.(map[string]any)
		if c["type"] == "text" {
			t, _ := c["text"].(string)
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

func eachLine(path string, fn func(line []byte)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 64*1024*1024)
	for sc.Scan() {
		fn(sc.Bytes())
	}
}

func oneLine(s string, n int) string {
	return core.Head(strings.ReplaceAll(strings.TrimSpace(s), "\n", " "), n)
}

func (s *scanner) scanClaude(path, sid string) *Session {
	ss := newSess("claude", sid, path)
	subs, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents", "*.jsonl"))
	for i, f := range append([]string{path}, subs...) {
		eachLine(f, func(line []byte) {
			var d map[string]any
			if json.Unmarshal(line, &d) != nil {
				return
			}
			if i == 0 {
				if cwd, _ := d["cwd"].(string); ss.Cwd == "" && cwd != "" {
					ss.Cwd = cwd
				}
				if ts, _ := d["timestamp"].(string); ss.Start == "" && ts != "" {
					ss.Start = core.Head(ts, 16)
				}
			}
			msg, _ := d["message"].(map[string]any)
			meta, _ := d["isMeta"].(bool)
			if d["type"] == "user" && i == 0 && !meta {
				t := textOf(msg["content"])
				if t != "" && !strings.HasPrefix(t, "<") && !strings.Contains(string(line), "tool_use_id") {
					if ss.First == "" {
						ss.First = oneLine(t, 60)
					}
					if s.rel.MatchString(t) {
						ss.Relevant = true
					}
				}
				if m := s.slash.FindStringSubmatch(t); m != nil {
					ss.skill[m[1]+"(斜杠)"] = true
				}
			}
			if d["type"] == "assistant" {
				list, _ := msg["content"].([]any)
				for _, ci := range list {
					c, _ := ci.(map[string]any)
					if c["type"] == "tool_use" {
						name, _ := c["name"].(string)
						inp, _ := c["input"].(map[string]any)
						if inp == nil {
							inp = map[string]any{}
						}
						s.scanInput(ss, name, inp)
					}
				}
			}
		})
	}
	return ss
}

func (s *scanner) scanCodex(path string) *Session {
	ss := newSess("codex", core.Head(filepath.Base(path), 40), path)
	eachLine(path, func(line []byte) {
		var d map[string]any
		if json.Unmarshal(line, &d) != nil {
			return
		}
		p, _ := d["payload"].(map[string]any)
		if p == nil {
			p = map[string]any{}
		}
		if ts, _ := d["timestamp"].(string); ss.Start == "" && ts != "" {
			ss.Start = core.Head(ts, 16)
		}
		if cwd, _ := p["cwd"].(string); d["type"] == "session_meta" && cwd != "" {
			ss.Cwd = cwd
		}
		if d["type"] == "world_state" {
			st, _ := p["state"].(map[string]any)
			am, _ := st["agents_md"].(map[string]any)
			dirx, _ := am["directory"].(string)
			if dirx == "" {
				dirx, _ = st["cwd"].(string)
			}
			if dirx != "" && ss.Cwd == "" {
				ss.Cwd = dirx
			}
		}
		if cwd, _ := p["cwd"].(string); d["type"] == "turn_context" && cwd != "" && ss.Cwd == "" {
			ss.Cwd = cwd
		}
		pt, _ := p["type"].(string)
		if pt == "message" && p["role"] == "user" {
			var parts []string
			list, _ := p["content"].([]any)
			for _, ci := range list {
				if c, ok := ci.(map[string]any); ok {
					t, _ := c["text"].(string)
					parts = append(parts, t)
				}
			}
			t := strings.Join(parts, "\n")
			if t != "" && !strings.HasPrefix(strings.TrimLeft(t, " \t\n"), "<") {
				if ss.First == "" {
					ss.First = oneLine(t, 60)
				}
				if s.rel.MatchString(t) {
					ss.Relevant = true
				}
			}
		}
		if pt == "custom_tool_call" || pt == "function_call" || pt == "local_shell_call" {
			var raw any = p["input"]
			if raw == nil || raw == "" {
				raw = p["arguments"]
			}
			if raw == nil || raw == "" {
				raw = p["action"]
			}
			inp := map[string]any{}
			switch v := raw.(type) {
			case string:
				if json.Unmarshal([]byte(v), &inp) != nil {
					inp = map[string]any{"command": v}
				}
			case map[string]any:
				inp = v
			}
			if list, ok := inp["command"].([]any); ok {
				parts := make([]string, len(list))
				for i, x := range list {
					parts[i] = fmt.Sprint(x)
				}
				inp["command"] = strings.Join(parts, " ")
			}
			name, _ := p["name"].(string)
			if name == "" {
				name = "shell"
			}
			s.scanInput(ss, name, inp)
		}
	})
	return ss
}

func recent(path, since string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.ModTime().Format("2006-01-02") >= since
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Run 统计 since 以来的会话。
func Run(ws *core.Workspace, store *core.Store, since string, out func(string)) error {
	if since == "" {
		since = time.Now().AddDate(0, 0, -7).Format("2006-01-02")
	}
	sc, err := newScanner(ws, store)
	if err != nil {
		return err
	}
	me := os.Getenv("CLAUDE_SESSION_ID")
	var sessions []*Session
	projs, _ := filepath.Glob(filepath.Join(sc.home, ".claude", "projects", "*"))
	for _, proj := range projs {
		if sc.skip.MatchString(proj) {
			continue
		}
		files, _ := filepath.Glob(proj + "/*.jsonl")
		for _, f := range files {
			if !recent(f, since) {
				continue
			}
			sid := strings.TrimSuffix(filepath.Base(f), ".jsonl")
			if sid == me {
				continue
			}
			if ss := sc.scanClaude(f, sid); ss.Start != "" && core.Head(ss.Start, 10) >= since {
				sessions = append(sessions, ss)
			}
		}
	}
	cfiles, _ := filepath.Glob(filepath.Join(sc.home, ".codex", "sessions", "*", "*", "*", "*.jsonl"))
	for _, f := range cfiles {
		if !recent(f, since) {
			continue
		}
		if ss := sc.scanCodex(f); ss.Start != "" && core.Head(ss.Start, 10) >= since {
			sessions = append(sessions, ss)
		}
	}
	prefix := ws.Settings.Rules.Prefix
	ptr := map[string]map[string]bool{}
	eachLine(ws.State("instructions-loaded.jsonl"), func(line []byte) {
		var d map[string]any
		if json.Unmarshal(line, &d) != nil {
			return
		}
		fp, _ := d["file_path"].(string)
		if strings.Contains(fp, "/rules/"+prefix) {
			sid, _ := d["session_id"].(string)
			name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(fp), prefix), ".md")
			if d["load_reason"] != "session_start" {
				name += "*"
			}
			if ptr[sid] == nil {
				ptr[sid] = map[string]bool{}
			}
			ptr[sid][name] = true
		}
	})
	for _, ss := range sessions {
		ss.ptr = ptr[ss.SID]
		ss.Skill, ss.KBWrite, ss.MemWrite, ss.Ptr = keys(ss.skill), keys(ss.kbWrite), keys(ss.memWrite), keys(ss.ptr)
	}
	if err := os.MkdirAll(ws.StateDir(), 0o755); err != nil {
		return err
	}
	if data, err := index.MarshalJSON(sessions, " "); err == nil {
		_ = os.WriteFile(ws.State("usage-sessions.json"), data, 0o644)
	}
	var rel []*Session
	for _, ss := range sessions {
		ok := len(sc.projects) == 0
		for _, p := range sc.projects {
			ok = ok || strings.Contains(ss.Cwd, p)
		}
		if ok {
			rel = append(rel, ss)
		}
	}
	count := func(f func(*Session) bool) int {
		n := 0
		for _, ss := range rel {
			if f(ss) {
				n++
			}
		}
		return n
	}
	out(fmt.Sprintf("自 %s 起：相关项目 %d 个会话", since, len(rel)))
	out(fmt.Sprintf("  触发 skill %d，读了条目 %d，写回知识包 %d，写自动记忆 %d",
		count(func(s *Session) bool { return len(s.Skill) > 0 }), count(func(s *Session) bool { return len(s.Refs) > 0 }),
		count(func(s *Session) bool { return len(s.KBWrite) > 0 }), count(func(s *Session) bool { return len(s.MemWrite) > 0 })))
	out(fmt.Sprintf("  相关但没用包：%d", count(func(s *Session) bool { return s.Relevant && len(s.Skill) == 0 && len(s.Refs) == 0 })))
	bySID := map[string]*Session{}
	for _, ss := range rel {
		bySID[ss.SID] = ss
	}
	type hit struct {
		Time      string   `json:"time"`
		Event     string   `json:"event"`
		SessionID string   `json:"session_id"`
		IDs       []string `json:"ids"`
	}
	var inj, all []hit
	eachLine(ws.State("route-log.jsonl"), func(line []byte) {
		var h hit
		if json.Unmarshal(line, &h) != nil || core.Head(h.Time, 10) < since {
			return
		}
		all = append(all, h)
		if len(h.IDs) > 0 && bySID[h.SessionID] != nil && (h.Event == "prompt" || h.Event == "tool") {
			inj = append(inj, h)
		}
	})
	used, prompts, tools := 0, 0, 0
	for _, h := range inj {
		switch h.Event {
		case "prompt":
			prompts++
		case "tool":
			tools++
		}
		read := map[string]bool{}
		for k := range bySID[h.SessionID].Refs {
			if parts := strings.SplitN(k, "/", 2); len(parts) == 2 {
				read[parts[1]] = true
			}
		}
		for _, id := range h.IDs {
			if read[id] {
				used++
				break
			}
		}
	}
	out(fmt.Sprintf("  路由 hook 提示 %d 次（提问 %d，工具 %d），之后读了被点名条目的 %d 次", len(inj), prompts, tools, used))
	evs := make([]Event, 0, len(all))
	for _, h := range all {
		evs = append(evs, Event{h.Time, h.Event, h.SessionID, h.IDs})
	}
	for _, line := range Efficacy(evs, 5, ledger.ReadMark(ws, ledger.OpensTrackedSince)) {
		out(line)
	}
	return nil
}
