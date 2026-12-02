package fresh

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
)

func sortStrings(s []string) { sort.Strings(s) }

// Head 是一个仓库要刷到的提交。
type Head struct{ Old, New string }

// Heads 是仓库 → 新旧提交，保持锚点顺序。
type Heads struct {
	Repos []string
	By    map[string]Head
}

// PlanStamp 算出每个锚点要刷到哪个提交，并在那个提交上验证说法指纹。不写文件。
func PlanStamp(ws *core.Workspace, e *core.Entry) (Heads, []string, []string) {
	heads := Heads{By: map[string]Head{}}
	var skips, problems []string
	legacy := core.AsMap(e.Get("verified_commits"))
	for _, a := range e.Anchors {
		if a.Verified == "" && !legacy.Has(a.Repo) {
			continue
		}
		local, ok := ws.Repos[a.Repo]
		if !ok || !gitx.IsRepo(local) {
			skips = append(skips, fmt.Sprintf("跳过 %s：本机没有这个仓库", a.Repo))
			continue
		}
		branch := gitx.DefaultBranch(local)
		if branch == "" && !gitx.HasRemote(local) {
			branch = "HEAD"
		}
		head := ""
		if branch != "" {
			head = gitx.ShortHead(local, branch, 12)
		}
		if head == "" { // 没有远端或主分支解析不出来：保留原值，别写成空
			skips = append(skips, fmt.Sprintf("跳过 %s：解析不出远端主分支，保留原提交号", a.Repo))
			continue
		}
		for _, c := range a.Claims {
			n := core.CountFingerprint(gitx.FileAt(local, head, c.File), c.Fingerprint)
			if n != 1 {
				state := "找不到"
				if n != 0 {
					state = fmt.Sprintf("出现 %d 处", n)
				}
				text := c.Text
				if text == "" {
					text = "-"
				}
				problems = append(problems, fmt.Sprintf("%s:%s 里的指纹 `%s` %s（说法：%s）", a.Repo, c.File, c.Fingerprint, state, text))
			}
		}
		if _, dup := heads.By[a.Repo]; !dup {
			heads.Repos = append(heads.Repos, a.Repo)
		}
		heads.By[a.Repo] = Head{Old: a.Verified, New: head}
	}
	return heads, skips, problems
}

var verifiedCommitsHeader = regexp.MustCompile(`^verified_commits:\s*(#.*)?$`)

// stampLegacy 只改 verified_commits 区块里的 “  repo: sha  # 注释”，保留行尾注释。
// 旧实现在整个 frontmatter 里替换第一处 “  repo:”，code_paths 写在前面时会改错地方。
func stampLegacy(front, name, head string) (string, bool) {
	lines := strings.Split(front, "\n")
	pat := regexp.MustCompile(`^(\s+` + regexp.QuoteMeta(name) + `:\s*)\S+(\s+#.*)?$`)
	inside := false
	for i, line := range lines {
		if verifiedCommitsHeader.MatchString(line) {
			inside = true
			continue
		}
		if inside && line != "" && line[0] != ' ' && line[0] != '\t' {
			inside = false
		}
		if inside {
			if m := pat.FindStringSubmatch(line); m != nil {
				lines[i] = m[1] + head + m[2]
				return strings.Join(lines, "\n"), true
			}
		}
	}
	return front, false
}

var (
	anchorRepoRe = regexp.MustCompile(`^\s*-\s*repo:\s*['"]?([^'"\s#]+)`)
	verifiedRe   = regexp.MustCompile(`^(\s*verified:\s*)\S*(\s+#.*)?$`)
)

// stampAnchor 改 anchors 列表里 repo: name 那一项的 verified:。
func stampAnchor(front, name, head string) (string, bool) {
	lines := strings.Split(front, "\n")
	cur, done := "", false
	for i, line := range lines {
		if m := anchorRepoRe.FindStringSubmatch(line); m != nil {
			cur = m[1]
			continue
		}
		if m := verifiedRe.FindStringSubmatch(line); m != nil && cur == name && !done {
			lines[i] = m[1] + head + m[2]
			done = true
		}
	}
	return strings.Join(lines, "\n"), done
}

func setKey(front, key, value string) string {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:.*$`)
	if loc := re.FindStringIndex(front); loc != nil {
		return front[:loc[0]] + key + ": " + value + front[loc[1]:]
	}
	return front + "\n" + key + ": " + value
}

// Stamp 把核实提交写进条目。heads 为 nil 时现算（直接 stamp）；confirm 时传入提议里记下的提交。
// 说法指纹在新提交上找不到或不唯一时拒绝：先改条目再核实。只改 frontmatter，不动正文。
func Stamp(ws *core.Workspace, e *core.Entry, today string, heads *Heads, verifiedBy string) ([]string, error) {
	var msgs []string
	if heads == nil {
		h, skips, problems := PlanStamp(ws, e)
		if len(problems) > 0 {
			return nil, core.Errorf("说法指纹对不上，先改条目再核实：\n  %s", strings.Join(problems, "\n  "))
		}
		heads, msgs = &h, skips
	}
	f, err := core.ReadFront(e.Path)
	if err != nil {
		return nil, err
	}
	front := f.Inner()
	legacy := core.AsMap(f.Meta.Get("verified_commits"))
	for _, repo := range heads.Repos {
		h := heads.By[repo]
		var ok bool
		if legacy.Has(repo) {
			front, ok = stampLegacy(front, repo, h.New)
		} else {
			front, ok = stampAnchor(front, repo, h.New)
		}
		if ok {
			msgs = append(msgs, fmt.Sprintf("%s → %s", repo, h.New))
		}
	}
	if today == "" {
		today = time.Now().Format("2006-01-02")
	}
	front = setKey(front, "verified_at", today)
	if verifiedBy != "" {
		front = setKey(front, "verified_by", verifiedBy)
	}
	out := f.Text[:f.Start] + front + f.Text[f.End:]
	if err := os.WriteFile(e.Path, []byte(out), 0o644); err != nil {
		return nil, err
	}
	return msgs, nil
}
