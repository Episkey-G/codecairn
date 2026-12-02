// Package gitx 是对 git 的最小封装。所有调用都不交互（GIT_TERMINAL_PROMPT=0），有超时。
package gitx

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Result 是一次 git 调用的结果。
type Result struct {
	Stdout, Stderr string
	Code           int // 超时或无法执行时为 -1
}

// OK 判断退出码是否为 0。
func (r Result) OK() bool { return r.Code == 0 }

// RunTimeout 在 repo 下执行 git。
func RunTimeout(repo string, timeout time.Duration, args ...string) Result {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		code = -1
		if ee, ok := err.(*exec.ExitError); ok && ctx.Err() == nil {
			code = ee.ExitCode()
		}
	}
	return Result{Stdout: out.String(), Stderr: errb.String(), Code: code}
}

// Run 执行 git，超时 60 秒。
func Run(repo string, args ...string) Result { return RunTimeout(repo, 60*time.Second, args...) }

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// IsRepo 判断目录是不是 git 仓库（.git 可能是目录，也可能是文件：子模块、worktree）。
func IsRepo(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

// RefExists 判断引用是否存在且指向提交。
func RefExists(repo, ref string) bool {
	return Run(repo, "rev-parse", "--verify", "-q", ref+"^{commit}").OK()
}

// HasRemote 判断有没有配置远端。
func HasRemote(repo string) bool { return strings.TrimSpace(Run(repo, "remote").Stdout) != "" }

// DefaultBranch 是远端主分支的引用（如 origin/main）；都没有时返回空串（调用方决定是否退回本地 HEAD）。
// 不再假定 origin/master：仓库没有这个引用时 git log 报错、输出为空，会被误判成 FRESH。
func DefaultBranch(repo string) string {
	r := Run(repo, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if s := strings.TrimSpace(r.Stdout); r.OK() && s != "" && RefExists(repo, s) { // 符号引用可能悬空
		return s
	}
	for _, ref := range []string{"origin/main", "origin/master"} {
		if RefExists(repo, ref) {
			return ref
		}
	}
	return ""
}

// Fetch 拉取 origin，超时 30 秒。
func Fetch(repo string) bool { return RunTimeout(repo, 30*time.Second, "fetch", "-q", "origin").OK() }

// HasCommit 判断本地有没有这个提交。
func HasCommit(repo, sha string) bool { return Run(repo, "cat-file", "-e", sha+"^{commit}").OK() }

// LogPaths 是 since..until 之间触及 paths 的提交，每行“短哈希 日期 作者 标题”。git 出错时 ok=false，不能当成“没有提交”。
func LogPaths(repo, since, until string, paths []string) ([]string, bool) {
	r := Run(repo, append([]string{"log", "--format=%h %cs %an %s", since + ".." + until, "--"}, paths...)...)
	if !r.OK() {
		return nil, false
	}
	return lines(r.Stdout), true
}

func changedLines(out string) string {
	var keep []string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
		case strings.HasPrefix(line, "+"), strings.HasPrefix(line, "-"):
			keep = append(keep, line[1:])
		case strings.HasPrefix(line, "@@"):
			parts := strings.SplitN(line, "@@", 3)
			keep = append(keep, parts[len(parts)-1])
		}
	}
	return strings.Join(keep, "\n")
}

// DiffText 是 since..until 之间对 paths 的改动内容（改动行和 hunk 所在函数）。
func DiffText(repo, since, until string, paths []string) (string, bool) {
	r := Run(repo, append([]string{"log", "-p", "--format=", "--unified=0", since + ".." + until, "--"}, paths...)...)
	if !r.OK() {
		return "", false
	}
	return changedLines(r.Stdout), true
}

// DiffWorktree 是工作区（含未提交改动）相对 base 对 paths 的改动内容。
func DiffWorktree(repo, base string, paths []string) (string, bool) {
	r := Run(repo, append([]string{"diff", "--unified=0", base, "--"}, paths...)...)
	if !r.OK() {
		return "", false
	}
	return changedLines(r.Stdout), true
}

// FileAt 是 ref 上某个文件的内容；不存在时返回 nil。
func FileAt(repo, ref, path string) *string {
	r := Run(repo, "show", ref+":"+path)
	if !r.OK() {
		return nil
	}
	return &r.Stdout
}

// ShortHead 是 ref 指向的提交的短哈希。
func ShortHead(repo, ref string, length int) string {
	return strings.TrimSpace(Run(repo, "rev-parse", "--short="+strconv.Itoa(length), ref).Stdout)
}

// ChangedFiles 是 base...head 的改动文件；工作区未提交的改动和未跟踪的新文件也算。
func ChangedFiles(repo, base string) []string {
	set := map[string]bool{}
	for _, args := range [][]string{
		{"diff", "--name-only", base + "...HEAD"},
		{"diff", "--name-only", "HEAD"},
		{"ls-files", "--others", "--exclude-standard"},
	} {
		for _, l := range lines(Run(repo, args...).Stdout) {
			set[l] = true
		}
	}
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	sortStrings(out)
	return out
}

// IsShallow 判断是不是浅克隆。
func IsShallow(repo string) bool {
	return strings.TrimSpace(Run(repo, "rev-parse", "--is-shallow-repository").Stdout) == "true"
}

// PlainPath 去掉 `路径:符号` 里的符号部分；含通配符的返回空串（不做存在性判断）。
func PlainPath(p string) string {
	if i := strings.Index(p, ":"); i >= 0 {
		p = p[:i]
	}
	if strings.ContainsAny(p, "*?[") {
		return ""
	}
	return p
}

// ExistsAt 判断 ref 上有没有这个文件。
func ExistsAt(repo, ref, path string) bool { return Run(repo, "cat-file", "-e", ref+":"+path).OK() }

func findRename(out, path string) string {
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) == 3 && strings.HasPrefix(parts[0], "R") && parts[1] == path {
			return parts[2]
		}
	}
	return ""
}

// RenamedTo 是 since..until 之间 path 被重命名成了什么；没有重命名返回空串。
func RenamedTo(repo, since, until, path string) string {
	r := Run(repo, "log", "-M", "--diff-filter=R", "--name-status", "--format=", since+".."+until, "--", path)
	if to := findRename(r.Stdout, path); to != "" {
		return to
	}
	// pathspec 只匹配旧路径时，git 可能不列出重命名；不带 pathspec 再找一次
	r = Run(repo, "log", "-M", "--diff-filter=R", "--name-status", "--format=", since+".."+until)
	return findRename(r.Stdout, path)
}

// TopLevel 是 path 所在仓库的根目录；不在仓库里时返回空串。
func TopLevel(path string) string {
	r := Run(path, "rev-parse", "--show-toplevel")
	if !r.OK() {
		return ""
	}
	return strings.TrimSpace(r.Stdout)
}
