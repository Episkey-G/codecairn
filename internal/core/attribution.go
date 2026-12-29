package core

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// 按仓库归属选库：会话在哪个 git 仓库里，就看这个仓库归哪个知识库管，不需要用户手写目录。
//
// 判断顺序（Attribute）：
//  1. 用户配置的 exclude：这些目录永远不用任何库；
//  2. 手写的 match：目录前缀，最长的胜出（仍然支持，作为覆盖）；
//  3. 登记过的仓库：cwd 落在某个库 repos.conf 里登记的仓库或项目根下，或者 cwd 所在仓库的 remote
//     和某个登记仓库的 remote 是同一个（同一仓库克隆在别处）；
//  4. 同一归属方：cwd 所在仓库 remote 的“主机/组织”和某个库已登记仓库的一致（或写在那个库的 remotes 里），
//     而且只有这一个库认它。个人 GitHub 账号下的仓库不会因此进公司库：主机或组织对不上；
//  5. fallback。
//
// 都不是时不用任何库：宁可之后问一次，也不猜。

// Attribution 是一次选库的结果。
type Attribution struct {
	Ref     WorkspaceRef
	Why     string // match | repo | remote | fallback；空表示没选中
	RepoTop string // cwd 所在 git 仓库的根目录（不在仓库里时为空）
	Remote  string // 那个仓库的 remote 地址
	Owner   string // remote 的“主机/组织”
}

// OK 表示选中了某个库。
func (a Attribution) OK() bool { return a.Why != "" }

// RepoTop 往上找 .git（目录或文件），返回 git 仓库根目录；不在仓库里返回空。
func RepoTop(dir string) string {
	d := RealPath(dir)
	for {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}

// gitConfigPath 找仓库的 config 文件：.git 是目录就在里面；是文件（worktree、submodule）就跟着 gitdir 走，
// worktree 的 config 在 commondir 里。
func gitConfigPath(top string) string {
	dotgit := filepath.Join(top, ".git")
	fi, err := os.Stat(dotgit)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return filepath.Join(dotgit, "config")
	}
	data, err := os.ReadFile(dotgit)
	if err != nil {
		return ""
	}
	gitdir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
	if gitdir == "" {
		return ""
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(top, gitdir)
	}
	if c, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common := strings.TrimSpace(string(c))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
		return filepath.Join(filepath.Clean(common), "config")
	}
	return filepath.Join(gitdir, "config")
}

var remoteSectionRe = regexp.MustCompile(`^\[remote\s+"([^"]+)"\]$`)

// RemoteURL 读仓库的 remote 地址：优先 origin，没有就取第一个。直接读 config 文件，不起 git 进程（hook 要快）。
func RemoteURL(top string) string {
	if top == "" {
		return ""
	}
	f, err := os.Open(gitConfigPath(top))
	if err != nil {
		return ""
	}
	defer f.Close()
	cur, first, origin := "", "", ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			cur = ""
			if m := remoteSectionRe.FindStringSubmatch(line); m != nil {
				cur = m[1]
			}
			continue
		}
		if cur == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "url" {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		if cur == "origin" && origin == "" {
			origin = v
		}
		if first == "" {
			first = v
		}
	}
	if origin != "" {
		return origin
	}
	return first
}

var scpLikeRe = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)

// RemoteKey 把 remote 地址规范成“主机/路径”（小写，去掉 .git、用户名、端口和协议），
// 同一个仓库的 ssh 和 https 地址得到同一个键。解析不了返回空。
func RemoteKey(url string) string {
	url = strings.TrimSpace(url)
	if url == "" {
		return ""
	}
	var host, path string
	if i := strings.Index(url, "://"); i >= 0 {
		rest := url[i+3:]
		if strings.HasPrefix(url, "file://") {
			return ""
		}
		host, path, _ = strings.Cut(rest, "/")
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		if c := strings.Index(host, ":"); c >= 0 {
			host = host[:c]
		}
	} else if m := scpLikeRe.FindStringSubmatch(url); m != nil && !strings.HasPrefix(url, "/") && !strings.HasPrefix(url, ".") {
		host, path = m[1], m[2]
	} else {
		return "" // 本地路径
	}
	path = strings.Trim(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if host == "" || path == "" {
		return ""
	}
	return strings.ToLower(host + "/" + path)
}

// RemoteOwner 是 remote 的“主机/组织”：RemoteKey 去掉最后一段（GitLab 的子组保留）。只有主机没有组织时返回空。
func RemoteOwner(url string) string {
	key := RemoteKey(url)
	i := strings.LastIndex(key, "/")
	if i < 0 || !strings.Contains(key[:i], "/") {
		return ""
	}
	return key[:i]
}

// 一个库的归属信息：登记的仓库和项目根目录（真实路径）、这些仓库的 remote 和组织。
type wsClaims struct {
	paths   []string
	remotes map[string]bool
	owners  map[string]bool
}

func claimsOf(ref WorkspaceRef) wsClaims {
	c := wsClaims{remotes: map[string]bool{}, owners: map[string]bool{}}
	for _, o := range ref.Remotes {
		if o = strings.ToLower(strings.Trim(strings.TrimSpace(o), "/")); o != "" {
			c.owners[o] = true
		}
	}
	ws, err := NewWorkspace(ref.Root, nil)
	if err != nil {
		return c
	}
	add := func(p string) {
		if p == "" {
			return
		}
		rp := RealPath(p)
		c.paths = append(c.paths, rp)
		url := RemoteURL(RepoTop(rp))
		if RepoTop(rp) != rp { // 登记的是项目根目录或仓库里的子目录：不拿它推断组织
			return
		}
		if k := RemoteKey(url); k != "" {
			c.remotes[k] = true
		}
		if o := RemoteOwner(url); o != "" {
			c.owners[o] = true
		}
	}
	for _, name := range sortedKeys(ws.Repos) {
		add(ws.Repos[name])
	}
	for _, name := range ws.ProjectOrder {
		add(ws.Projects[name])
	}
	return c
}

// Excluded 判断目录是否在用户配置的 exclude 里。
func (uc UserConfig) Excluded(cwd string) bool {
	d := RealPath(cwd)
	for _, x := range uc.Exclude {
		if within(d, x) {
			return true
		}
	}
	return false
}

// Attribute 按上面的顺序给目录选库。
func (uc UserConfig) Attribute(cwd string) Attribution {
	var a Attribution
	if cwd == "" || uc.Excluded(cwd) {
		return a
	}
	d := RealPath(cwd)
	a.RepoTop = RepoTop(d)
	a.Remote = RemoteURL(a.RepoTop)
	a.Owner = RemoteOwner(a.Remote)
	key := RemoteKey(a.Remote)

	best := -1
	for _, w := range uc.Workspaces {
		for _, m := range w.Match {
			if within(d, m) && len(m) > best {
				a.Ref, best = w, len(m)
			}
		}
	}
	if best >= 0 {
		a.Why = "match"
		return a
	}

	claims := make([]wsClaims, len(uc.Workspaces))
	for i, w := range uc.Workspaces {
		claims[i] = claimsOf(w)
	}
	for i, w := range uc.Workspaces {
		for _, p := range claims[i].paths {
			if within(d, p) && len(p) > best {
				a.Ref, best = w, len(p)
			}
		}
	}
	if best >= 0 {
		a.Why = "repo"
		return a
	}
	if key != "" {
		for i, w := range uc.Workspaces {
			if claims[i].remotes[key] {
				a.Ref, a.Why = w, "repo"
				return a
			}
		}
	}
	if a.Owner != "" {
		var hits []int
		for i := range uc.Workspaces {
			if claims[i].owners[a.Owner] {
				hits = append(hits, i)
			}
		}
		if len(hits) == 1 { // 两个库都认这个组织时不猜
			a.Ref, a.Why = uc.Workspaces[hits[0]], "remote"
			return a
		}
	}
	if uc.Fallback == "" || uc.Fallback == "none" {
		return a
	}
	for _, w := range uc.Workspaces {
		if w.Name == uc.Fallback {
			a.Ref, a.Why = w, "fallback"
			return a
		}
	}
	return a
}

// Owners 列出一个库认的组织（登记仓库的 remote 推出来的，加上手写的 remotes），给界面和命令行展示。
func Owners(ref WorkspaceRef) []string {
	c := claimsOf(ref)
	out := make([]string, 0, len(c.owners))
	for o := range c.owners {
		out = append(out, o)
	}
	sort.Strings(out)
	return out
}

var repoNameRe = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

// RegisterRepo 把仓库登记进知识库的 repos.conf（追加一行，不动已有内容），返回用的名字。
// 已经登记过（同一路径）就返回原名字。名字默认取目录名，重名时前面加上组织的最后一段。
func RegisterRepo(ws *Workspace, top, owner string) (string, bool, error) {
	top = RealPath(top)
	for name, p := range ws.Repos {
		if RealPath(p) == top {
			return name, false, nil
		}
	}
	name := strings.Trim(repoNameRe.ReplaceAllString(filepath.Base(top), "-"), "-")
	if name == "" {
		name = "repo"
	}
	if _, taken := ws.Repos[name]; taken {
		prefix := owner
		if i := strings.LastIndex(prefix, "/"); i >= 0 {
			prefix = prefix[i+1:]
		}
		if prefix != "" {
			name = repoNameRe.ReplaceAllString(prefix, "-") + "-" + name
		}
		for i, base := 2, name; ; i++ {
			if _, taken := ws.Repos[name]; !taken {
				break
			}
			name = base + "-" + strconv.Itoa(i)
		}
	}
	rf := filepath.Join(ws.Root, ws.Settings.ReposFile)
	prev, _ := os.ReadFile(rf)
	line := name + " = " + Display(top) + "    # codecairn 按仓库归属自动登记\n"
	if len(prev) > 0 && prev[len(prev)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(rf, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		return "", false, err
	}
	ws.Repos[name] = top
	return name, true, nil
}

// Ephemeral 判断仓库目录是不是临时的：git worktree，或 Claude 桌面应用的临时工作区。这类目录用完就删，不登记。
func Ephemeral(top string) bool {
	if strings.Contains(filepath.ToSlash(top), "/Claude/scratch-workspaces/") {
		return true
	}
	data, err := os.ReadFile(filepath.Join(top, ".git")) // 普通仓库的 .git 是目录，读不出内容
	return err == nil && strings.Contains(filepath.ToSlash(string(data)), "/worktrees/")
}

// UserStateDir 是用户级的状态目录（不属于任何知识库）：放待认领的会话等。
func UserStateDir() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		base = ExpandUser("~/.local/state")
	}
	return filepath.Join(base, "codecairn")
}
