package core

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 条目模型：一个条目 = 一篇带 YAML frontmatter 的 Markdown，外加若干“锚点”。
//
// 锚点（Anchor）把条目钉在某个仓库的代码上，回答三个问题：
//   - paths：Agent 读写哪些文件时该想起这条知识（生成路径指针、按命令匹配、按 diff 出检查清单）；
//   - watch：哪些文件一变，这条知识就可能过期（新鲜度检查）；
//   - verified：上一次对照代码核实时，这个仓库在哪个提交。
//
// 磁盘上支持两种写法，读进来统一成 Anchor：
//   新写法  anchors: [{repo, paths, watch, verified, claims}]，watch 省略时等于 paths；
//   旧写法  code_paths / watch_paths / verified_commits 三个按仓库分组的映射。

// Claim 是一条说法和它在代码里的依据：file 里唯一的一行原文（Fingerprint）。
// 指纹按原文重新定位，不记行号：代码挪了位置照样找得到；那一行被改掉或出现不止一次，才说明说法可能不成立。
type Claim struct {
	Text, File, Fingerprint string
}

// Anchor 是条目在一个仓库上的锚点。
type Anchor struct {
	Repo     string
	Paths    []string
	Watch    []string
	Verified string // 空表示没记
	Claims   []Claim
}

func newAnchor(repo string, paths, watch []string, verified string, claims []Claim) Anchor {
	a := Anchor{Repo: repo, Paths: paths, Watch: append([]string(nil), watch...), Verified: verified, Claims: claims}
	for _, c := range claims { // 说法依据的文件一定要盯着
		if !contains(a.Watch, c.File) {
			a.Watch = append(a.Watch, c.File)
		}
	}
	return a
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func verifiedOf(v any) string {
	if !Truthy(v) {
		return ""
	}
	return PyStr(v)
}

// AnchorsFromMeta 把两种写法的锚点统一成 []Anchor，顺序稳定（旧写法里 watch_paths 的仓库在前）。
func AnchorsFromMeta(meta *Map) []Anchor {
	var out []Anchor
	if list, ok := meta.Get("anchors").([]any); ok {
		for _, item := range list {
			a, ok := item.(*Map)
			if !ok || !Truthy(a.Get("repo")) {
				continue
			}
			paths := AsList(a.Get("paths"))
			watch := paths
			if a.Has("watch") {
				watch = AsList(a.Get("watch"))
			}
			var claims []Claim
			if cl, ok := a.Get("claims").([]any); ok {
				for _, ci := range cl {
					c, ok := ci.(*Map)
					if !ok || !Truthy(c.Get("file")) || !Truthy(c.Get("fingerprint")) {
						continue
					}
					text := ""
					if c.Has("text") && c.Get("text") != nil {
						text = PyStr(c.Get("text"))
					}
					claims = append(claims, Claim{Text: text, File: PyStr(c.Get("file")), Fingerprint: PyStr(c.Get("fingerprint"))})
				}
			}
			out = append(out, newAnchor(PyStr(a.Get("repo")), paths, watch, verifiedOf(a.Get("verified")), claims))
		}
	}
	code, watch, commits := AsMap(meta.Get("code_paths")), AsMap(meta.Get("watch_paths")), AsMap(meta.Get("verified_commits"))
	order := append([]string(nil), watch.Keys...)
	for _, r := range code.Keys {
		if !watch.Has(r) {
			order = append(order, r)
		}
	}
	for _, r := range commits.Keys {
		if !watch.Has(r) && !code.Has(r) {
			order = append(order, r)
		}
	}
	for _, repo := range order {
		out = append(out, newAnchor(repo, AsList(code.Get(repo)), AsList(watch.Get(repo)), verifiedOf(commits.Get(repo)), nil))
	}
	return out
}

// Entry 是一个条目。
type Entry struct {
	ID, Pack, Path string
	Meta           *Map
	Anchors        []Anchor
	body           *string
}

// NewEntry 从解析好的 frontmatter 构造条目。
func NewEntry(id, pack, path string, meta *Map) *Entry {
	return &Entry{ID: id, Pack: pack, Path: path, Meta: meta, Anchors: AnchorsFromMeta(meta)}
}

// Get 取 frontmatter 里的值。
func (e *Entry) Get(k string) any { return e.Meta.Get(k) }

// S 取 frontmatter 里的值并转成给人看的字符串（缺失为 None）。
func (e *Entry) S(k string) string { return PyStr(e.Meta.Get(k)) }

// Title 是标题；没写时用 id。
func (e *Entry) Title() string {
	if v := e.Meta.Get("title"); v != nil {
		return PyStr(v)
	}
	return e.ID
}

// Name 是短名（列表、搜索、分组里显示）；没写时为空，界面退回显示 title。
func (e *Entry) Name() string {
	if v, ok := Str(e.Meta.Get("name")); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// Aliases 是条目改名前用过的 id：check、stamp、find 和界面遇到它们都解析到这条。
func (e *Entry) Aliases() []string { return AsList(e.Meta.Get("aliases")) }

// Triggers 是触发词列表。
func (e *Entry) Triggers() []string { return AsList(e.Meta.Get("triggers")) }

// Symptoms 是现象列表。
func (e *Entry) Symptoms() []string { return AsList(e.Meta.Get("symptoms")) }

// Asks 是“用户可能怎么问”（codecairn expand 用模型离线扩写、回放通过后写入）：路由时和现象一样按字覆盖率匹配，
// 但不进现象索引。
func (e *Entry) Asks() []string { return AsList(e.Meta.Get("asks")) }

// Watched 是参与新鲜度检查的锚点：有 watch 路径的才算。
func (e *Entry) Watched() []Anchor {
	var out []Anchor
	for _, a := range e.Anchors {
		if len(a.Watch) > 0 {
			out = append(out, a)
		}
	}
	return out
}

// Body 是去掉 frontmatter 的正文（读一次后缓存）。
func (e *Entry) Body() string {
	if e.body == nil {
		data, _ := os.ReadFile(e.Path)
		b := BodyOf(string(data))
		e.body = &b
	}
	return *e.body
}

// Identifiers 是正文里提到的代码标识符：判断一次改动有没有碰到这条知识依据的代码。
func (e *Entry) Identifiers() []string { return Identifiers(e.Body(), 60) }

var frontRe = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)

// Front 是 frontmatter 在全文里的位置。
type Front struct {
	Text       string // 全文
	Start, End int    // frontmatter 内容（两条 --- 之间）的字节范围
	Meta       *Map
}

// Inner 是 frontmatter 的原文。
func (f *Front) Inner() string { return f.Text[f.Start:f.End] }

// ReadFront 读文件并解析 frontmatter。
func ReadFront(path string) (*Front, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := string(data)
	m := frontRe.FindStringSubmatchIndex(text)
	if m == nil {
		return nil, Errorf("%s 没有 frontmatter", path)
	}
	meta, err := ParseYAMLMap(text[m[2]:m[3]])
	if err != nil {
		if err == errNotMapping {
			return nil, Errorf("%s 的 frontmatter 顶层必须是映射", path)
		}
		return nil, Errorf("%s 的 frontmatter 不是合法 YAML：%v", path, err)
	}
	return &Front{Text: text, Start: m[2], End: m[3], Meta: meta}, nil
}

// Store 是知识包目录：packs/<包>/SKILL.md 和 packs/<包>/<entries_dir>/<id>.md。
type Store struct{ WS *Workspace }

// PackDirs 列出包；requireSkill 时只算有 SKILL.md 的。
func (s *Store) PackDirs(requireSkill bool) []string {
	d := s.WS.PacksDir()
	items, err := os.ReadDir(d)
	if err != nil {
		return nil
	}
	var names []string
	for _, it := range items {
		if !IsDir(filepath.Join(d, it.Name())) {
			continue
		}
		if requireSkill && !IsFile(filepath.Join(d, it.Name(), "SKILL.md")) {
			continue
		}
		names = append(names, it.Name())
	}
	sort.Strings(names)
	return names
}

// EntriesDir 是包里放条目的目录。
func (s *Store) EntriesDir(pack string) string {
	return filepath.Join(s.WS.PacksDir(), pack, s.WS.Settings.EntriesDir)
}

// EntryIDs 列出包里的条目 id（按文件名排序）。
func (s *Store) EntryIDs(pack string) []string {
	items, err := os.ReadDir(s.EntriesDir(pack))
	if err != nil {
		return nil
	}
	var ids []string
	for _, it := range items {
		if strings.HasSuffix(it.Name(), ".md") {
			ids = append(ids, strings.TrimSuffix(it.Name(), ".md"))
		}
	}
	sort.Strings(ids)
	return ids
}

// Load 读一个条目。
func (s *Store) Load(pack, id string) (*Entry, error) {
	path := filepath.Join(s.EntriesDir(pack), id+".md")
	f, err := ReadFront(path)
	if err != nil {
		return nil, err
	}
	return NewEntry(id, pack, path, f.Meta), nil
}

// Entries 读条目；pack 为空时读所有包。
func (s *Store) Entries(pack string, requireSkill bool) ([]*Entry, error) {
	packs := []string{pack}
	if pack == "" {
		packs = s.PackDirs(requireSkill)
	}
	var out []*Entry
	for _, p := range packs {
		for _, id := range s.EntryIDs(p) {
			e, err := s.Load(p, id)
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
	}
	return out, nil
}

// Find 按 id 找条目；找不到或重复时报错。
func (s *Store) Find(id string) (*Entry, error) {
	var hits []string
	for _, p := range s.PackDirs(false) {
		if IsFile(filepath.Join(s.EntriesDir(p), id+".md")) {
			hits = append(hits, p)
		}
	}
	if len(hits) == 0 {
		if e := s.byAlias(id); e != nil {
			return e, nil
		}
		return nil, Errorf("找不到条目 %s（应在 %s/*/%s/%s.md）", id, s.WS.Settings.PacksDir, s.WS.Settings.EntriesDir, id)
	}
	if len(hits) > 1 {
		paths := make([]string, len(hits))
		for i, p := range hits {
			paths[i] = filepath.Join(s.EntriesDir(p), id+".md")
		}
		return nil, Errorf("条目 id 重复：%s", strings.Join(paths, ", "))
	}
	return s.Load(hits[0], id)
}

// byAlias 找 aliases 里写了这个旧 id 的条目（条目改过名）。多个条目都声明时返回 nil，由 lint 报冲突。
func (s *Store) byAlias(id string) *Entry {
	var hit *Entry
	for _, p := range s.PackDirs(false) {
		for _, eid := range s.EntryIDs(p) {
			e, err := s.Load(p, eid)
			if err != nil {
				continue
			}
			for _, a := range e.Aliases() {
				if a == id {
					if hit != nil {
						return nil
					}
					hit = e
				}
			}
		}
	}
	return hit
}

// Resolve 把条目 id（可能是改名前的旧 id）解析成现在的 id；找不到时原样返回。
// 给日志、报表这类按历史 id 统计的地方用。
func Resolve(entries []*Entry) func(string) string {
	cur := map[string]bool{}
	alias := map[string]string{}
	for _, e := range entries {
		cur[e.ID] = true
		for _, a := range e.Aliases() {
			alias[a] = e.ID
		}
	}
	return func(id string) string {
		if cur[id] {
			return id
		}
		if n, ok := alias[id]; ok {
			return n
		}
		return id
	}
}
