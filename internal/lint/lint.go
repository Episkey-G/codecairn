// Package lint 是知识库的结构体检：不跑 git、不调模型，只看文件之间对不对得上。
// 查的是“写错了、断了、提示不到”这类问题；代码变没变是 check 的事，用没用到是 report 和 ui 的事。
package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
)

// 严重程度：Error 会让 lint 以退出码 1 结束，定时巡检时弹通知；Warn 只列出来。
const (
	Error = "错误"
	Warn  = "提醒"
)

// Finding 是一个问题。Where 是 包/id，或 SKILL.md 的路径。Kind 是界面上的分组（空表示一般的结构问题）。
type Finding struct {
	Level, Where, Msg, Kind string
}

func (f Finding) String() string { return fmt.Sprintf("%s %s：%s", f.Level, f.Where, f.Msg) }

// mdLink 抓 Markdown 链接的目标：[文字](目标) 里的目标，不含空格和右括号。
var mdLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)

// Run 体检整个知识库。结果按严重程度、位置排序。
func Run(ws *core.Workspace, store *core.Store) ([]Finding, error) {
	// 条目改过时先自动重写目录和路由表，“目录对不上”就不用人去跑 index
	index.Refresh(ws)
	var out []Finding
	add := func(level, where, format string, a ...any) {
		out = append(out, Finding{level, where, fmt.Sprintf(format, a...), ""})
	}
	packs := store.PackDirs(false)
	ids := map[string][]string{} // id → 所在的包
	var entries []*core.Entry
	for _, p := range packs {
		if !core.IsFile(filepath.Join(ws.PacksDir(), p, "SKILL.md")) {
			add(Error, p, "包里没有 SKILL.md：Agent 读不到这个包，index 和 install 也会跳过它")
		}
		for _, id := range store.EntryIDs(p) {
			ids[id] = append(ids[id], p)
			e, err := store.Load(p, id)
			if err != nil {
				add(Error, p+"/"+id, "frontmatter 读不出来：%v", err)
				continue
			}
			entries = append(entries, e)
		}
	}
	if ws.OldRunLimit() {
		add(Warn, core.ConfigName, "triage.max_usd_per_run 不再起作用：上限改成按天算，分诊和复核、所有知识库合计，写在 %s 的 triage.max_usd_per_day，现在是每天 $%g（0 不限）。这一行可以删掉", core.Display(core.UserConfigPath()), core.MaxUSDPerDay())
	}
	for _, id := range sortedKeys(ids) {
		if ps := ids[id]; len(ps) > 1 {
			add(Error, id, "id 在 %s 几个包里重复：check、stamp 按 id 找条目时会报错", strings.Join(ps, "、"))
		}
	}
	// 改名留下的旧 id：不能和现有 id 撞，也不能两条都认领同一个旧名，否则旧 id 解析不出唯一的条目
	aliasOf := map[string][]string{}
	for _, e := range entries {
		for _, al := range e.Aliases() {
			aliasOf[al] = append(aliasOf[al], e.Pack+"/"+e.ID)
		}
	}
	for _, al := range sortedKeys(aliasOf) {
		owners := aliasOf[al]
		if ps, ok := ids[al]; ok {
			add(Error, owners[0], "aliases 里的旧名 %s 和 %s/%s 撞了：按 id 找条目会找到那条，旧名失效", al, ps[0], al)
		} else if len(owners) > 1 {
			add(Error, al, "旧名 %s 被 %s 同时认领：按旧 id 找条目时分不清是哪条", al, strings.Join(owners, "、"))
		}
	}
	for _, e := range entries {
		where := e.Pack + "/" + e.ID
		for _, p := range ws.NamingProblems(e.Pack, e.ID) {
			add(Warn, where, "命名：%s（改名用 codecairn mv，旧 id 会留作别名）", p)
		}
		if e.Name() == "" && ws.NamingOn(e.Pack) {
			add(Warn, where, "没有 name（短名）：列表和搜索里只能显示长 title")
		}
		for _, a := range e.Anchors {
			if _, ok := ws.Repos[a.Repo]; !ok {
				add(Error, where, "anchors 里的仓库 %s 没在仓库登记里（%s）：check 对它永远是 UNKNOWN", a.Repo, ws.Settings.ReposFile)
			}
		}
		for _, old := range core.AsList(e.Get("supersedes")) {
			if _, ok := ids[old]; !ok {
				add(Warn, where, "supersedes 里的 %s 不存在：写错了 id，或者旧条目已经删了（删了就从这里去掉）", old)
			}
		}
		paths := 0
		for _, a := range e.Anchors {
			paths += len(a.Paths)
		}
		if len(e.Triggers()) == 0 && len(e.Symptoms()) == 0 && paths == 0 {
			add(Warn, where, "没有 triggers、symptoms，也没有 anchors.paths：提问和读写代码时都提示不到它，只能靠 Agent 自己翻目录")
		}
		if !index.Listed(e) {
			ty, _ := core.Str(e.Get("type"))
			kind, _ := core.Str(e.Get("kind"))
			add(Warn, where, "type: %q、kind: %q 落不进 SKILL.md 目录的任何一节，目录里不会列出它（op、troubleshoot、change 配 type: sop，其余配 type: ref）", ty, kind)
		}
		out = append(out, links(e.Path, where)...)
	}
	out = append(out, overlaps(entries)...)
	for _, p := range packs {
		skill := filepath.Join(ws.PacksDir(), p, "SKILL.md")
		if !core.IsFile(skill) {
			continue
		}
		if stale, err := index.Stale(store, p); err == nil && stale {
			add(Warn, p+"/SKILL.md", "目录和条目对不上，自动重写失败（看 SKILL.md 的生成区段标记还在不在）：运行 codecairn index 看报错")
		}
		out = append(out, links(skill, p+"/SKILL.md")...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Level != out[j].Level {
			return out[i].Level == Error
		}
		return out[i].Where < out[j].Where
	})
	return out, nil
}

// links 检查文件里指向本地文件的 Markdown 链接（相对路径）是否还在。
func links(path, where string) []Finding {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []Finding
	seen := map[string]bool{}
	inFence := false
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range mdLink.FindAllStringSubmatch(line, -1) {
			target := m[1]
			if strings.Contains(target, "://") || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "mailto:") || filepath.IsAbs(target) {
				continue
			}
			target, _, _ = strings.Cut(target, "#")
			if target == "" || seen[target] {
				continue
			}
			seen[target] = true
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), filepath.FromSlash(target))); err != nil {
				out = append(out, Finding{Error, where, fmt.Sprintf("链接 %s 指向的文件不存在", target), ""})
			}
		}
	}
	return out
}

// Summary 是一行汇总；没有问题时说明查了什么。
func Summary(fs []Finding) string {
	errs := 0
	for _, f := range fs {
		if f.Level == Error {
			errs++
		}
	}
	if len(fs) == 0 {
		return "lint：没有问题（仓库登记、重复 id、supersedes、链接、SKILL.md 目录、能否被提示到）"
	}
	return fmt.Sprintf("lint：%d 个问题（错误 %d，提醒 %d）", len(fs), errs, len(fs)-errs)
}

// Errors 数错误。
func Errors(fs []Finding) int {
	n := 0
	for _, f := range fs {
		if f.Level == Error {
			n++
		}
	}
	return n
}

func sortedKeys(m map[string][]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// anchorKey 是锚定路径去掉末尾通配之后的目录或文件：internal/auth/** → internal/auth。
func anchorKey(p string) string {
	p = strings.TrimPrefix(strings.TrimSpace(p), "./")
	for _, suf := range []string{"/**", "/*", "**", "*"} {
		p = strings.TrimSuffix(p, suf)
	}
	return strings.TrimSuffix(p, "/")
}

// sharedAnchor 返回两条条目锚定的同一处代码（同仓库，路径相同或一个在另一个下面）；没有时返回空。
// 锚定整个仓库（** 或空路径）的不算：太宽，几乎和谁都重合。
func sharedAnchor(a, b *core.Entry) string {
	for _, x := range a.Anchors {
		for _, y := range b.Anchors {
			if x.Repo != y.Repo {
				continue
			}
			for _, px := range x.Paths {
				kx := anchorKey(px)
				if kx == "" || strings.ContainsAny(kx, "*?[") {
					continue
				}
				for _, py := range y.Paths {
					ky := anchorKey(py)
					if ky == "" || strings.ContainsAny(ky, "*?[") {
						continue
					}
					if kx == ky || strings.HasPrefix(kx, ky+"/") || strings.HasPrefix(ky, kx+"/") {
						short := kx
						if len(ky) < len(kx) {
							short = ky
						}
						return x.Repo + ":" + short
					}
				}
			}
		}
	}
	return ""
}

var idChar = regexp.MustCompile(`[A-Za-z0-9_-]`)

// mentions 判断条目文件里有没有按词提到另一条的 id 或旧名。
func mentions(text string, e *core.Entry) bool {
	for _, id := range append([]string{e.ID}, e.Aliases()...) {
		for off := 0; ; {
			i := strings.Index(text[off:], id)
			if i < 0 {
				break
			}
			s, end := off+i, off+i+len(id)
			if (s == 0 || !idChar.MatchString(text[s-1:s])) && (end == len(text) || !idChar.MatchString(text[end:end+1])) {
				return true
			}
			off = s + 1
		}
	}
	return false
}

func normSet(xs []string) map[string]bool {
	out := map[string]bool{}
	for _, x := range xs {
		if x = strings.ToLower(strings.TrimSpace(x)); x != "" {
			out[x] = true
		}
	}
	return out
}

// overlaps 找锚定同一处代码的条目对（查“缺交叉引用”和“可能矛盾”，只用锚点和触发词，不调模型）：
//   - 触发词或现象有重合：同一个问题可能写了两遍，或者两条说法不一样（Kind overlap）；
//   - 否则正文互相没提到：Agent 读到一条时找不到另一条（Kind unlinked）。
//
// 用 supersedes 声明过新旧关系的不算。
// Pair 是两条锚定同一处代码的条目：Shared 是重合的位置，Triggers 是两条共有的触发词（空表示只是正文互相没提到）。
type Pair struct {
	A, B     *core.Entry
	Shared   string
	Triggers []string
}

// Pairs 是体检里“可能重复或冲突”“缺互链”两类的条目对（organize 拿它们去判断是不是重复）。
func Pairs(entries []*core.Entry) []Pair {
	return overlapPairs(entries)
}

func overlapPairs(entries []*core.Entry) []Pair {
	texts := make([]string, len(entries))
	for i, e := range entries {
		if b, err := os.ReadFile(e.Path); err == nil {
			texts[i] = string(b)
		}
	}
	var out []Pair
	for i, a := range entries {
		for j := i + 1; j < len(entries); j++ {
			b := entries[j]
			where := sharedAnchor(a, b)
			if where == "" {
				continue
			}
			sup := normSet(append(core.AsList(a.Get("supersedes")), core.AsList(b.Get("supersedes"))...))
			if sup[strings.ToLower(a.ID)] || sup[strings.ToLower(b.ID)] {
				continue
			}
			ta, tb := normSet(append(a.Triggers(), a.Symptoms()...)), normSet(append(b.Triggers(), b.Symptoms()...))
			var common []string
			for t := range ta {
				if tb[t] {
					common = append(common, t)
				}
			}
			sort.Strings(common)
			if len(common) == 0 && (mentions(texts[i], b) || mentions(texts[j], a)) {
				continue
			}
			out = append(out, Pair{A: a, B: b, Shared: where, Triggers: common})
		}
	}
	return out
}

func overlaps(entries []*core.Entry) []Finding {
	var out []Finding
	for _, p := range overlapPairs(entries) {
		pa, pb := p.A.Pack+"/"+p.A.ID, p.B.Pack+"/"+p.B.ID
		if len(p.Triggers) > 0 {
			out = append(out, Finding{Warn, pa, fmt.Sprintf("和 %s 锚定同一处代码（%s），触发词也重合（%s）：可能重复，或者两条说法不一致；合并，或在其中一条写明区别", pb, p.Shared, strings.Join(p.Triggers, "、")), "overlap"})
		} else {
			out = append(out, Finding{Warn, pa, fmt.Sprintf("和 %s 锚定同一处代码（%s），正文互相没提到：加一句链接，Agent 读到一条时能顺着找到另一条", pb, p.Shared), "unlinked"})
		}
	}
	return out
}
