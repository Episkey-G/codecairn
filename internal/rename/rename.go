// Package rename 给条目改 id（codecairn mv）：改文件名，旧 id 记进 aliases，
// 包里所有 Markdown 对旧 id 的引用改成新 id，再重建目录、路由表和兜底规则。
//
// 日志（stamp-log、route-log、log.md）和回放记录里的旧 id 不改写：aliases 让 check、stamp、find、
// 界面和报表都把旧 id 解析到新条目，历史保持原样。
package rename

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/install"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"gopkg.in/yaml.v3"
)

// Move 是一次改名。New 和 Old 相同时只改短名。
type Move struct {
	Old, New string
	// Name 非空时写进条目的 name（短名）
	Name string
}

// Plan 是校验过的改名计划。
type Plan struct {
	Moves   []Move
	entries map[string]*core.Entry // 旧 id → 条目
	// Refs 是会被改写的文件 → 改了几处（相对知识库根目录）
	Refs map[string]int
	// Warnings 是不挡改名、但要让人知道的事
	Warnings []string
}

// ParseMap 读改名清单：每行 “旧id 新id [短名…]”，# 开头是注释。短名可以含空格。
func ParseMap(path string) ([]Move, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Move
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fs := strings.Fields(line)
		if len(fs) < 2 {
			return nil, core.Errorf("%s 第 %d 行：要写 “旧id 新id [短名]”", path, n)
		}
		m := Move{Old: fs[0], New: fs[1]}
		if len(fs) > 2 {
			m.Name = strings.Join(fs[2:], " ")
		}
		out = append(out, m)
	}
	return out, sc.Err()
}

// Prepare 校验改名并算出要改写的引用。不写任何文件。
func Prepare(ws *core.Workspace, store *core.Store, moves []Move) (*Plan, error) {
	p := &Plan{entries: map[string]*core.Entry{}, Refs: map[string]int{}}
	all, err := store.Entries("", false)
	if err != nil {
		return nil, err
	}
	taken := map[string]string{} // 现有 id 和旧名 → 说明
	for _, e := range all {
		taken[e.ID] = "现有条目"
		for _, a := range e.Aliases() {
			taken[a] = "条目 " + e.ID + " 的旧名"
		}
	}
	news := map[string]bool{}
	for _, m := range moves {
		if _, dup := p.entries[m.Old]; dup {
			return nil, core.Errorf("清单里 %s 出现了两次", m.Old)
		}
		var e *core.Entry
		for _, x := range all {
			if x.ID == m.Old {
				e = x
			}
		}
		if e == nil {
			return nil, core.Errorf("找不到条目 %s", m.Old)
		}
		if !core.ValidID(m.New) {
			return nil, core.Errorf("新 id %s 只能用小写字母、数字和单个连字符", m.New)
		}
		if m.New != m.Old {
			if why, ok := taken[m.New]; ok {
				return nil, core.Errorf("新 id %s 已被占用（%s）", m.New, why)
			}
			if news[m.New] {
				return nil, core.Errorf("清单里两条都改成了 %s", m.New)
			}
			if core.IsFile(ws.State("proposals", m.Old+".json")) {
				return nil, core.Errorf("%s 有一条等确认的核实提议：先 codecairn confirm 或驳回，再改名", m.Old)
			}
			for _, w := range ws.NamingProblems(e.Pack, m.New) {
				p.Warnings = append(p.Warnings, m.New+"："+w)
			}
		}
		news[m.New] = true
		p.entries[m.Old] = e
		p.Moves = append(p.Moves, m)
	}
	re := p.pattern()
	if re == nil {
		return p, nil
	}
	err = filepath.WalkDir(ws.PacksDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if n := len(re.FindAllStringIndex(string(data), -1)); n > 0 {
			rel, _ := filepath.Rel(ws.Root, path)
			p.Refs[rel] = n
		}
		return nil
	})
	return p, err
}

// pattern 匹配所有要改的旧 id，前后不能紧挨字母、数字、下划线和连字符（gw-pod 不会匹配 gw-pod-x 或 x-gw-pod）。
func (p *Plan) pattern() *regexp.Regexp {
	var olds []string
	for _, m := range p.Moves {
		if m.New != m.Old {
			olds = append(olds, regexp.QuoteMeta(m.Old))
		}
	}
	if len(olds) == 0 {
		return nil
	}
	sort.Slice(olds, func(i, j int) bool { return len(olds[i]) > len(olds[j]) })
	return regexp.MustCompile(`(^|[^A-Za-z0-9_-])(` + strings.Join(olds, "|") + `)($|[^A-Za-z0-9_-])`)
}

func (p *Plan) rewrite(text string) string {
	re := p.pattern()
	if re == nil {
		return text
	}
	to := map[string]string{}
	for _, m := range p.Moves {
		to[m.Old] = m.New
	}
	// 相邻的两个 id 共用一个分隔符，一遍替换会漏掉第二个，所以替换到不再变化
	for {
		next := re.ReplaceAllStringFunc(text, func(s string) string {
			sm := re.FindStringSubmatch(s)
			return sm[1] + to[sm[2]] + sm[3]
		})
		if next == text {
			return text
		}
		text = next
	}
}

// Describe 是给人看的计划。
func (p *Plan) Describe() []string {
	var out []string
	for _, m := range p.Moves {
		switch {
		case m.New == m.Old && m.Name != "":
			out = append(out, fmt.Sprintf("  %s  短名 → %s", m.Old, m.Name))
		case m.Name != "":
			out = append(out, fmt.Sprintf("  %s → %s  （%s）", m.Old, m.New, m.Name))
		default:
			out = append(out, fmt.Sprintf("  %s → %s", m.Old, m.New))
		}
	}
	if len(p.Refs) > 0 {
		files := make([]string, 0, len(p.Refs))
		for f := range p.Refs {
			files = append(files, f)
		}
		sort.Strings(files)
		out = append(out, "改写引用：")
		for _, f := range files {
			out = append(out, fmt.Sprintf("  %s：%d 处", f, p.Refs[f]))
		}
	}
	for _, w := range p.Warnings {
		out = append(out, "命名提醒 "+w)
	}
	return out
}

// Result 是执行结果。
type Result struct {
	Commit string
	Notes  []string
}

// Apply 执行计划：改引用、改文件名、写 aliases 和 name、搬 freshness.json 的记录、重建目录、路由表和兜底规则，
// 知识库是 git 仓库且 packs 改名前没有未提交的改动时提交一次（git revert 就能整体撤回）。
func Apply(ws *core.Workspace, store *core.Store, p *Plan) (*Result, error) {
	res := &Result{}
	root := ws.Root
	isGit := gitx.IsRepo(root) && gitx.TopLevel(root) != ""
	clean := isGit && strings.TrimSpace(gitx.Run(root, "status", "--porcelain", "--", ws.Settings.PacksDir).Stdout) == ""
	if isGit && !clean {
		res.Notes = append(res.Notes, "packs 里有没提交的改动：这次改名不自动提交，自己看过 git diff 后再提交")
	}
	// 1. 改写包里所有 Markdown 的引用（含 frontmatter 的 supersedes、id 字段，正文、SKILL.md、evals.md）
	for rel := range p.Refs {
		path := filepath.Join(root, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, []byte(p.rewrite(string(data))), 0o644); err != nil {
			return nil, err
		}
	}
	// 2. 每条：写 aliases、name，改文件名
	for _, m := range p.Moves {
		e := p.entries[m.Old]
		data, err := os.ReadFile(e.Path)
		if err != nil {
			return nil, err
		}
		text := string(data)
		if m.New != m.Old {
			aliases := append([]string{}, e.Aliases()...)
			if !contains(aliases, m.Old) {
				aliases = append(aliases, m.Old)
			}
			text = setFront(text, "aliases", "["+strings.Join(aliases, ", ")+"]")
		}
		if m.Name != "" {
			text = setFront(text, "name", yamlScalar(m.Name))
		}
		dst := filepath.Join(filepath.Dir(e.Path), m.New+".md")
		if err := os.WriteFile(e.Path, []byte(text), 0o644); err != nil {
			return nil, err
		}
		if dst != e.Path {
			if err := os.Rename(e.Path, dst); err != nil {
				return nil, err
			}
			ledger.Journal(ws, "", "mv", m.New, "", "旧 id "+m.Old)
		}
	}
	// 3. 新鲜度记录跟着搬，界面不用等下次 check 才显示
	moveFreshness(ws, p.Moves)
	// 4. 目录、路由表、兜底规则
	if _, err := index.WriteIndexes(store); err != nil {
		res.Notes = append(res.Notes, "重写 SKILL.md 目录失败："+err.Error())
	}
	if _, err := index.WriteRoute(store); err != nil {
		res.Notes = append(res.Notes, "重建路由表失败："+err.Error())
	}
	if len(ws.ProjectRoots()) > 0 {
		if msgs, err := install.WriteRules(ws, store); err != nil {
			res.Notes = append(res.Notes, "重写兜底规则失败（之后跑 codecairn install）："+err.Error())
		} else {
			res.Notes = append(res.Notes, msgs...)
		}
	}
	if isGit && clean {
		paths := []string{ws.Settings.PacksDir}
		if lf := ws.Settings.LogFile; lf != "" && lf != "-" && core.IsFile(ws.Path(lf)) {
			paths = append(paths, lf)
		}
		var names []string
		for _, m := range p.Moves {
			if m.New != m.Old {
				names = append(names, m.Old+" → "+m.New)
			}
		}
		msg := fmt.Sprintf("codecairn mv: %d 个条目改名，%d 个改短名\n\n%s", len(names), len(p.Moves)-len(names), strings.Join(names, "\n"))
		add := append([]string{"add", "-A", "--"}, paths...)
		commit := append([]string{"commit", "-q", "--no-verify", "-m", msg, "--"}, paths...)
		if gitx.Run(root, add...).OK() && gitx.Run(root, commit...).OK() {
			res.Commit = strings.TrimSpace(gitx.Run(root, "rev-parse", "--short=12", "HEAD").Stdout)
		} else {
			res.Notes = append(res.Notes, "git 提交失败：改动留在工作区，看过 git status 后自己提交")
		}
	}
	return res, nil
}

func moveFreshness(ws *core.Workspace, moves []Move) {
	path := ws.State("freshness.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var sf map[string]any
	if json.Unmarshal(data, &sf) != nil {
		return
	}
	es, ok := sf["entries"].(map[string]any)
	if !ok {
		return
	}
	for _, m := range moves {
		if v, ok := es[m.Old]; ok && m.New != m.Old {
			es[m.New] = v
			delete(es, m.Old)
		}
	}
	if out, err := json.MarshalIndent(sf, "", "  "); err == nil {
		_ = os.WriteFile(path, out, 0o644)
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

var plainScalar = regexp.MustCompile(`^[^\s:#?\[\]{},&*!|>'"%@` + "`" + `-][^:#]*$`)

// yamlScalar 在需要时给字符串加引号。
func yamlScalar(s string) string {
	if plainScalar.MatchString(s) && !strings.HasSuffix(s, " ") {
		return s
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// setFront 在 frontmatter 里设置一个顶层键：已有时整段替换（含块列表的续行），没有时插到最前面。
func setFront(text, key, value string) string {
	if !strings.HasPrefix(text, "---\n") {
		return text
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return text
	}
	front, rest := text[4:4+end], text[4+end:]
	lines := strings.Split(front, "\n")
	var out []string
	done := false
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if strings.HasPrefix(l, key+":") {
			out = append(out, key+": "+value)
			done = true
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], " ") || strings.HasPrefix(lines[i+1], "-")) {
				i++
			}
			continue
		}
		out = append(out, l)
	}
	if !done {
		out = append([]string{key + ": " + value}, out...)
	}
	return "---\n" + strings.Join(out, "\n") + rest
}

// SetFront 在条目 frontmatter 里设置一个顶层键（见 setFront），给其他包用。
func SetFront(text, key, value string) string { return setFront(text, key, value) }

// FlowList 把字符串列表写成 YAML 的行内列表：[a, "b: c"]。
func FlowList(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		if strings.ContainsAny(x, ",[]{}") { // 流式列表里这些字符会截断元素，一律加引号
			b, _ := json.Marshal(x)
			q[i] = string(b)
			continue
		}
		q[i] = yamlScalar(x)
		// 流式列表比块里更挑剔（? 和 # 这类在这里会写坏整段 frontmatter）：读回来不一样就加引号
		var back []string
		if yaml.Unmarshal([]byte("["+q[i]+"]"), &back) != nil || len(back) != 1 || back[0] != x {
			b, _ := json.Marshal(x)
			q[i] = string(b)
		}
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// Merge 把条目 loser 并进 survivor：survivor 写成 merged（调用方已把 loser 的事实并进正文、旧 id 写进 aliases），
// 删掉 loser 的文件，包里所有 Markdown 对 loser 的引用改成 survivor，丢掉 loser 的新鲜度记录，
// 重建目录、路由表和兜底规则；知识库是 git 仓库且 packs 没有别的未提交改动时单独提交一次（git revert 撤回）。
func Merge(ws *core.Workspace, store *core.Store, loser, survivor *core.Entry, merged, why string) (*Result, error) {
	res := &Result{}
	root := ws.Root
	isGit := gitx.IsRepo(root) && gitx.TopLevel(root) != ""
	if core.IsFile(ws.State("proposals", loser.ID+".json")) || core.IsFile(ws.State("proposals", survivor.ID+".json")) {
		return nil, Busy("有等确认的核实提议，这次不合并")
	}
	// 先算出要改哪些文件：只要求这些文件干净，只提交这些文件（packs 里别处有人没提交的改动不碍事，也不会被带进提交）
	p := &Plan{Moves: []Move{{Old: loser.ID, New: survivor.ID}}}
	next := map[string]string{survivor.Path: survivorText(p, loser.ID, merged)}
	err := filepath.WalkDir(ws.PacksDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") || path == survivor.Path || path == loser.Path {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if n := p.rewrite(string(data)); n != string(data) {
			next[path] = n
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	touched := []string{loser.Path}
	for path := range next {
		touched = append(touched, path)
	}
	for _, pack := range []string{survivor.Pack, loser.Pack} {
		touched = append(touched, filepath.Join(ws.PacksDir(), pack, "SKILL.md"), filepath.Join(ws.PacksDir(), pack, index.SymptomsFile))
	}
	logPath := ""
	if lf := ws.Settings.LogFile; lf != "" && lf != "-" {
		logPath = ws.Path(lf)
	}
	logClean := true
	if isGit {
		if dirty := gitx.Run(root, append([]string{"status", "--porcelain", "--"}, touched...)...).Stdout; strings.TrimSpace(dirty) != "" {
			return nil, Busy("要改的文件有没提交的改动，这次不合并：" + strings.TrimSpace(dirty))
		}
		logClean = logPath == "" || strings.TrimSpace(gitx.Run(root, "status", "--porcelain", "--", logPath).Stdout) == ""
	}
	for path, text := range next {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return nil, err
		}
	}
	if err := os.Remove(loser.Path); err != nil {
		return nil, err
	}
	dropFreshness(ws, loser.ID)
	ledger.Journal(ws, "", "merge-entry", survivor.ID, "agent", "并入 "+loser.ID+"："+why)
	if _, err := index.WriteIndexes(store); err != nil {
		res.Notes = append(res.Notes, "重写 SKILL.md 目录失败："+err.Error())
	}
	if _, err := index.WriteRoute(store); err != nil {
		res.Notes = append(res.Notes, "重建路由表失败："+err.Error())
	}
	if len(ws.ProjectRoots()) > 0 {
		if msgs, err := install.WriteRules(ws, store); err == nil {
			res.Notes = append(res.Notes, msgs...)
		}
	}
	if isGit {
		var paths []string
		for _, path := range touched { // 不存在的路径（比如没有 SYMPTOMS.md）会让 git add 报错
			if path == loser.Path || core.IsFile(path) {
				paths = append(paths, path)
			}
		}
		if logClean && logPath != "" && core.IsFile(logPath) { // log.md 本来有人没提交的改动时不带进来
			paths = append(paths, logPath)
		}
		msg := fmt.Sprintf("codecairn organize: 合并 %s → %s\n\n%s", loser.ID, survivor.ID, why)
		add := append([]string{"add", "-A", "--"}, paths...)
		commit := append([]string{"commit", "-q", "--no-verify", "-m", msg, "--"}, paths...)
		if gitx.Run(root, add...).OK() && gitx.Run(root, commit...).OK() {
			res.Commit = strings.TrimSpace(gitx.Run(root, "rev-parse", "--short=12", "HEAD").Stdout)
		} else {
			res.Notes = append(res.Notes, "git 提交失败：改动留在工作区")
		}
	}
	return res, nil
}

// survivorText 把正文里对旧 id 的引用改成保留的那篇；aliases 和“合并自 `旧 id`”这一行留着。
func survivorText(p *Plan, loser, text string) string {
	fm := len(text) - len(core.BodyOf(text))
	var b strings.Builder
	for _, l := range strings.SplitAfter(text[fm:], "\n") {
		if strings.HasPrefix(l, "## 合并自 `"+loser+"`") {
			b.WriteString(l)
		} else {
			b.WriteString(p.rewrite(l))
		}
	}
	return text[:fm] + b.String()
}

// BusyError 是这次不能合并、过后可能就行的原因（文件有没提交的改动、有等确认的提议）：下次再试。
type BusyError struct{ Msg string }

func (e *BusyError) Error() string { return e.Msg }

// Busy 建一个 BusyError。
func Busy(msg string) error { return &BusyError{Msg: msg} }

func dropFreshness(ws *core.Workspace, id string) {
	path := ws.State("freshness.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var sf map[string]any
	if json.Unmarshal(data, &sf) != nil {
		return
	}
	if es, ok := sf["entries"].(map[string]any); ok {
		delete(es, id)
		if out, err := json.MarshalIndent(sf, "", "  "); err == nil {
			_ = os.WriteFile(path, out, 0o644)
		}
	}
}
