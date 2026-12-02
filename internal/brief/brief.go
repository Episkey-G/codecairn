// Package brief 是开发场景：动手前看 brief，提交前看 review。
//
//	brief <路径…>   这块代码有哪些知识：改动配方、坑和不变量、相关链路，以及它们的新鲜度
//	review          当前改动（相对远端主分支）碰到了哪些条目：不变量变成检查清单；
//	                改动改到了条目依据的代码时，提示改完代码后复核条目
//
// 和 hook 的区别：hook 是“碰到才提示、一个会话一次”，这里是主动、完整地列出来；
// 共用文件（多条条目都锚定的大文件）在这里也会列出，不像 hook 那样为了避免噪音而跳过。
package brief

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/match"
)

type group struct {
	name  string
	kinds map[[2]string]bool
}

// groups 是展示顺序：开发时最该先看的在前。
var groups = []group{
	{"怎么改", map[[2]string]bool{{"sop", "change"}: true}},
	{"坑和不变量", map[[2]string]bool{{"ref", "pitfall"}: true}},
	{"相关操作和排查", map[[2]string]bool{{"sop", "op"}: true, {"sop", "troubleshoot"}: true}},
	{"链路和背景", map[[2]string]bool{{"ref", "flow"}: true, {"ref", "service"}: true, {"ref", "data"}: true, {"ref", "fact"}: true}},
}

var wildcard = regexp.MustCompile(`[*?\[]`)

func literalPrefix(pattern string) string {
	if loc := wildcard.FindStringIndex(pattern); loc != nil {
		return pattern[:loc[0]]
	}
	return pattern
}

// PatternHits 判断锚点模式是否覆盖 rel：文件按 glob 匹配；目录按“模式落在目录里，或目录落在模式里”。
func PatternHits(pattern, rel string, isDir bool) bool {
	if i := strings.Index(pattern, ":"); i >= 0 {
		pattern = pattern[:i]
	}
	if !isDir {
		return match.GlobToRegex(pattern).MatchString(rel)
	}
	d := strings.TrimRight(rel, "/")
	if d == "" {
		return true
	}
	prefix := literalPrefix(pattern)
	return strings.HasPrefix(prefix, d+"/") || prefix == d ||
		strings.HasPrefix(d+"/", strings.TrimRight(prefix, "/")+"/") || match.GlobToRegex(pattern).MatchString(d)
}

// Target 是“哪个仓库的哪个相对路径”。
type Target struct {
	Repo, Rel string
	IsDir     bool
}

// Locate 把用户给的路径落到登记的仓库上：支持 `仓库名:相对路径`、绝对路径、相对当前目录的路径。
func Locate(ws *core.Workspace, path, cwd string) []Target {
	if strings.Contains(path, ":") && !filepath.IsAbs(path) {
		name, rel, _ := strings.Cut(path, ":")
		if local, ok := ws.Repos[name]; ok {
			return []Target{{name, strings.Trim(rel, "/"), rel == "" || core.IsDir(filepath.Join(local, rel))}}
		}
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	p := core.ExpandUser(path)
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	ap := core.RealPath(p)
	isDir := core.IsDir(ap)
	names := sortedRepoNames(ws)
	var hits []Target
	for _, name := range names {
		root := core.RealPath(ws.Repos[name])
		if ap == root {
			hits = append(hits, Target{name, "", true})
		} else if strings.HasPrefix(ap, root+string(os.PathSeparator)) {
			hits = append(hits, Target{name, ap[len(root)+1:], isDir})
		}
	}
	if len(hits) > 0 {
		return hits
	}
	for _, name := range names { // worktree 里的同名仓库
		if rel, ok := match.RelativeInRepo(ap, "", filepath.Base(filepath.Clean(ws.Repos[name]))); ok {
			hits = append(hits, Target{name, rel, isDir})
		}
	}
	if len(hits) == 0 { // 路径是某几个登记仓库的上级目录（如多仓库的项目根）：算作这些仓库整体
		for _, name := range names {
			if strings.HasPrefix(core.RealPath(ws.Repos[name]), ap+string(os.PathSeparator)) {
				hits = append(hits, Target{name, "", true})
			}
		}
	}
	return hits
}

func sortedRepoNames(ws *core.Workspace) []string {
	names := make([]string, 0, len(ws.Repos))
	for n := range ws.Repos {
		names = append(names, n)
	}
	sortStrings(names)
	return names
}

// Found 是命中的条目和命中说明。
type Found struct {
	Entry *core.Entry
	Why   []string
}

// EntriesFor 找出锚点覆盖这些目标的条目，按条目原顺序。
func EntriesFor(store *core.Store, targets []Target) ([]*Found, error) {
	entries, err := store.Entries("", true)
	if err != nil {
		return nil, err
	}
	var out []*Found
	for _, e := range entries {
		var f *Found
		for _, a := range e.Anchors {
			for _, t := range targets {
				if a.Repo != t.Repo {
					continue
				}
				pats := append([]string(nil), a.Paths...)
				for _, w := range a.Watch {
					if !contains(a.Paths, w) {
						pats = append(pats, w)
					}
				}
				for _, pat := range pats {
					if PatternHits(pat, t.Rel, t.IsDir) {
						if f == nil {
							f = &Found{Entry: e}
						}
						f.Why = append(f.Why, t.Repo+":"+pat)
						break
					}
				}
			}
		}
		if f != nil {
			out = append(out, f)
		}
	}
	return out, nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func groupOf(e *core.Entry) int {
	key := [2]string{e.S("type"), e.S("kind")}
	for i, g := range groups {
		if g.kinds[key] {
			return i
		}
	}
	return len(groups) - 1
}

func statusLine(e *core.Entry, statuses map[string]fresh.EntryStatus) string {
	st, ok := statuses[e.ID]
	if !ok || st.Status == "" {
		v := e.S("verified_at")
		if v == "None" || v == "" {
			v = "?"
		}
		return "verified " + v
	}
	switch st.Status {
	case fresh.Fresh:
		return fmt.Sprintf("%s · verified %s", st.Status, e.S("verified_at"))
	case fresh.Touched:
		return fmt.Sprintf("TOUCHED（核实后代码有改动，条目依据的代码还在）· verified %s", e.S("verified_at"))
	}
	when := st.CheckedAt
	if len(when) > 10 {
		when = when[:10]
	}
	return fmt.Sprintf("⚠ %s（%s 巡检）· verified %s：用前先对照代码", st.Status, when, e.S("verified_at"))
}

// RenderEntries 按分组输出条目：速览、要点（或检查清单）、条目路径。
func RenderEntries(ws *core.Workspace, found []*Found, maxPoints int, checklist bool) []string {
	statuses := fresh.LoadStatus(ws).Entries
	byGroup := map[int][]*Found{}
	for _, f := range found {
		g := groupOf(f.Entry)
		byGroup[g] = append(byGroup[g], f)
	}
	var out []string
	for gi, g := range groups {
		items := byGroup[gi]
		if len(items) == 0 {
			continue
		}
		out = append(out, "", "## "+g.name)
		for _, f := range items {
			e := f.Entry
			body := e.Body()
			kind := e.S("kind")
			if kind == "None" {
				kind = e.S("type")
			}
			if kind == "None" {
				kind = "?"
			}
			out = append(out, fmt.Sprintf("- [%s] %s：%s（%s）", kind, e.ID, e.Title(), statusLine(e, statuses)))
			if s := core.Summary(body, 160); s != "" {
				out = append(out, "    速览："+s)
			}
			pts := core.Points(body, 140)
			for i, p := range pts {
				if i >= maxPoints {
					break
				}
				if checklist {
					out = append(out, "    - [ ] "+p.Text)
				} else {
					out = append(out, "    · "+p.Text)
				}
			}
			if len(pts) > maxPoints {
				out = append(out, fmt.Sprintf("    …另有 %d 条，见条目", len(pts)-maxPoints))
			}
			out = append(out, "    条目："+core.Display(e.Path))
		}
	}
	return out
}

// Brief 列出这些路径相关的知识。
func Brief(ws *core.Workspace, store *core.Store, paths []string, cwd string) (string, error) {
	var targets []Target
	for _, p := range paths {
		hit := Locate(ws, p, cwd)
		if len(hit) == 0 {
			return "", core.Errorf("%s 不在任何登记的仓库里（看 repos 登记，或写成 仓库名:路径）", p)
		}
		targets = append(targets, hit...)
	}
	found, err := EntriesFor(store, targets)
	if err != nil {
		return "", err
	}
	where := make([]string, len(targets))
	for i, t := range targets {
		rel := t.Rel
		if rel == "" {
			rel = "."
		}
		where[i] = t.Repo + ":" + rel
	}
	w := strings.Join(where, "、")
	if len(found) == 0 {
		return fmt.Sprintf("brief %s：知识库里还没有锚定到这里的条目。\n踩到坑、查实了约束，可以写一条 pitfall 或 change 条目。", w), nil
	}
	head := fmt.Sprintf("brief %s：%d 条相关知识。改动配方和坑先看；带 ⚠ 的条目核实后代码又变过，用前先对照代码。", w, len(found))
	return strings.Join(append([]string{head}, RenderEntries(ws, found, 6, false)...), "\n"), nil
}

// ReviewTarget 是要 review 的仓库。
type ReviewTarget struct{ Name, Local string }

// ReviewTargets 是指定的仓库，当前目录所在的仓库，或当前目录下所有登记的仓库。
func ReviewTargets(ws *core.Workspace, cwd, repoName string) ([]ReviewTarget, error) {
	if repoName != "" {
		local, ok := ws.Repos[repoName]
		if !ok {
			return nil, core.Errorf("仓库登记里没有 %s", repoName)
		}
		return []ReviewTarget{{repoName, local}}, nil
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cwd = core.RealPath(cwd)
	if top := gitx.TopLevel(cwd); top != "" {
		top = core.RealPath(top)
		names := sortedRepoNames(ws)
		for _, n := range names {
			if core.RealPath(ws.Repos[n]) == top {
				return []ReviewTarget{{n, top}}, nil
			}
		}
		for _, n := range names { // worktree：目录名相同就认
			if filepath.Base(filepath.Clean(ws.Repos[n])) == filepath.Base(top) {
				return []ReviewTarget{{n, top}}, nil
			}
		}
		return nil, core.Errorf("当前仓库 %s 没有登记；在 repos 登记里加一行，或用 --repo 指定", top)
	}
	var under []ReviewTarget
	for _, n := range sortedRepoNames(ws) {
		p := ws.Repos[n]
		if strings.HasPrefix(core.RealPath(p), cwd+string(os.PathSeparator)) && gitx.IsRepo(p) {
			under = append(under, ReviewTarget{n, p})
		}
	}
	if len(under) == 0 {
		return nil, core.Errorf("当前目录不在 git 仓库里，下面也没有登记的仓库；用 --repo 指定")
	}
	return under, nil
}

type judged struct {
	entry   *core.Entry
	reasons []string
}

// Review 返回文本和“依据被改到、必须复核”的条目数（--strict 按它决定退出码）。
func Review(ws *core.Workspace, store *core.Store, cwd, repoName, base string, maxUncovered int) (string, int, error) {
	targets, err := ReviewTargets(ws, cwd, repoName)
	if err != nil {
		return "", 0, err
	}
	var out []string
	mustTotal := 0
	for _, rt := range targets {
		b := base
		if b == "" {
			b = gitx.DefaultBranch(rt.Local)
		}
		if b == "" {
			b = "HEAD"
		}
		files := gitx.ChangedFiles(rt.Local, b)
		if len(files) == 0 {
			continue
		}
		ts := make([]Target, len(files))
		for i, f := range files {
			ts[i] = Target{rt.Name, f, false}
		}
		found, err := EntriesFor(store, ts)
		if err != nil {
			return "", 0, err
		}
		var must, maybe []judged
		for _, f := range found {
			e := f.Entry
			for _, a := range e.Anchors {
				if a.Repo != rt.Name {
					continue
				}
				var hitFiles []string
				for _, file := range files {
					for _, w := range a.Watch {
						if PatternHits(w, file, false) {
							hitFiles = append(hitFiles, file)
							break
						}
					}
				}
				if len(hitFiles) == 0 {
					continue
				}
				var claims []fresh.ClaimCount
				for _, c := range a.Claims {
					var text *string
					if data, err := os.ReadFile(filepath.Join(rt.Local, c.File)); err == nil {
						s := string(data)
						text = &s
					}
					claims = append(claims, fresh.ClaimCount{Claim: c, N: core.CountFingerprint(text, c.Fingerprint)})
				}
				var blob *string
				var idents []string
				if len(claims) == 0 {
					if t, ok := gitx.DiffWorktree(rt.Local, b, hitFiles); ok {
						blob = &t
					}
					idents = e.Identifiers()
				}
				status, reasons := fresh.Judge(claims, idents, blob)
				if status == fresh.Changed {
					must = append(must, judged{e, reasons})
				} else {
					maybe = append(maybe, judged{e, reasons})
				}
				break
			}
		}
		covered := map[string]bool{}
		for _, file := range files {
			for _, f := range found {
				for _, a := range f.Entry.Anchors {
					if a.Repo != rt.Name {
						continue
					}
					for _, p := range append(append([]string(nil), a.Paths...), a.Watch...) {
						if PatternHits(p, file, false) {
							covered[file] = true
						}
					}
				}
			}
		}
		out = append(out, fmt.Sprintf("review %s（相对 %s）：改了 %d 个文件，涉及 %d 条知识", rt.Name, b, len(files), len(found)))
		if len(found) > 0 {
			out = append(out, "对照下面的不变量逐条检查这次改动；带 ⚠ 的条目核实后代码又变过，以代码为准。")
			out = append(out, RenderEntries(ws, found, 12, true)...)
		}
		mustTotal += len(must)
		if len(must) > 0 {
			out = append(out, "", "## 改完后要复核的条目（这次改动改到了它们依据的代码）")
			for _, j := range must {
				out = append(out, fmt.Sprintf("- %s：复核正文，改完运行 `codecairn stamp %s --propose --note \"复核结论\"`", j.entry.ID, j.entry.ID))
				for _, r := range j.reasons {
					out = append(out, "    "+r)
				}
			}
		}
		if len(maybe) > 0 {
			ids := make([]string, len(maybe))
			for i, j := range maybe {
				ids[i] = j.entry.ID
			}
			out = append(out, "", "碰到了盯着的文件、但没改到依据的条目（大概不受影响）："+strings.Join(ids, "、"))
		}
		var rest []string
		for _, f := range files {
			if !covered[f] {
				rest = append(rest, f)
			}
		}
		if len(rest) > 0 {
			out = append(out, "", fmt.Sprintf("## 没有知识覆盖的改动文件（%d 个）", len(rest)))
			for i, f := range rest {
				if i >= maxUncovered {
					out = append(out, fmt.Sprintf("- …另有 %d 个", len(rest)-maxUncovered))
					break
				}
				out = append(out, "- "+f)
			}
		}
		out = append(out, "")
	}
	if len(out) == 0 {
		return "review：相对远端主分支没有改动。", 0, nil
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n "), mustTotal, nil
}
