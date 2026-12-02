"""对 git 的最小封装。所有调用都不交互（GIT_TERMINAL_PROMPT=0），有超时。"""
import os
import subprocess


def is_repo(path):
    # .git 可能是目录，也可能是文件（子模块、worktree）
    return bool(path) and os.path.exists(os.path.join(path, ".git"))


def git(repo, *args, timeout=60):
    env = dict(os.environ, GIT_TERMINAL_PROMPT="0")
    return subprocess.run(["git", "-C", repo] + list(args), capture_output=True, text=True, timeout=timeout, env=env)


def has_remote(repo):
    return bool(git(repo, "remote").stdout.strip())


def ref_exists(repo, ref):
    return git(repo, "rev-parse", "--verify", "-q", ref + "^{commit}").returncode == 0


def default_branch(repo):
    """远端主分支的引用，如 origin/main；都没有时返回 None（调用方决定是否退回本地 HEAD）。

    旧实现解析不出就假定 origin/master；仓库没有这个引用时 git log 报错、输出为空，被误判成 FRESH。
    """
    r = git(repo, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
    if r.returncode == 0 and r.stdout.strip() and ref_exists(repo, r.stdout.strip()):  # 符号引用可能悬空
        return r.stdout.strip()
    for ref in ("origin/main", "origin/master"):
        if ref_exists(repo, ref):
            return ref
    return None


def fetch(repo, timeout=30):
    try:
        return git(repo, "fetch", "-q", "origin", timeout=timeout).returncode == 0
    except subprocess.TimeoutExpired:
        return False


def has_commit(repo, sha):
    return git(repo, "cat-file", "-e", sha + "^{commit}").returncode == 0


def log_paths(repo, since, until, paths):
    """since..until 之间触及 paths 的提交，每行“短哈希 日期 作者 标题”。git 出错时返回 None，不能当成“没有提交”。"""
    r = git(repo, "log", "--format=%h %cs %an %s", since + ".." + until, "--", *paths)
    if r.returncode != 0:
        return None
    return [line for line in r.stdout.splitlines() if line.strip()]


def _changed_lines(out):
    """diff 输出里真正改动的行（+/-，不含文件头）和 hunk 头里的函数上下文。"""
    keep = []
    for line in out.splitlines():
        if line.startswith(("+++", "---")):
            continue
        if line.startswith(("+", "-")):
            keep.append(line[1:])
        elif line.startswith("@@"):
            keep.append(line.split("@@", 2)[-1])
    return "\n".join(keep)


def diff_text(repo, since, until, paths):
    """since..until 之间对 paths 的改动内容。"""
    r = git(repo, "log", "-p", "--format=", "--unified=0", since + ".." + until, "--", *paths)
    return _changed_lines(r.stdout) if r.returncode == 0 else None


def diff_worktree(repo, base, paths):
    """工作区（含未提交改动）相对 base 对 paths 的改动内容。"""
    r = git(repo, "diff", "--unified=0", base, "--", *paths)
    return _changed_lines(r.stdout) if r.returncode == 0 else None


def file_at(repo, ref, path):
    r = git(repo, "show", "%s:%s" % (ref, path))
    return r.stdout if r.returncode == 0 else None


def short_head(repo, ref, length=12):
    return git(repo, "rev-parse", "--short=%d" % length, ref).stdout.strip()


def changed_files(repo, base, head="HEAD"):
    """base...head 的改动文件（相对仓库根目录）；工作区未提交的改动和未跟踪的新文件也算。"""
    files = set()
    for args in (["diff", "--name-only", base + "..." + head], ["diff", "--name-only", "HEAD"],
                 ["ls-files", "--others", "--exclude-standard"]):
        r = git(repo, *args)
        files.update(line for line in r.stdout.splitlines() if line.strip())
    return sorted(files)


def is_shallow(repo):
    return git(repo, "rev-parse", "--is-shallow-repository").stdout.strip() == "true"


GLOB_CHARS = set("*?[")


def plain_path(p):
    """去掉 `路径:符号` 里的符号部分；含通配符的返回 None（不做存在性判断）。"""
    p = p.split(":", 1)[0]
    return None if GLOB_CHARS & set(p) else p


def exists_at(repo, ref, path):
    return git(repo, "cat-file", "-e", "%s:%s" % (ref, path)).returncode == 0


def renamed_to(repo, since, until, path):
    """since..until 之间 path 被重命名成了什么；没有重命名返回 None。"""
    r = git(repo, "log", "-M", "--diff-filter=R", "--name-status", "--format=", since + ".." + until, "--", path)
    for line in r.stdout.splitlines():
        parts = line.split("\t")
        if len(parts) == 3 and parts[0].startswith("R") and parts[1] == path:
            return parts[2]
    # pathspec 只匹配旧路径时，git 可能不列出重命名；不带 pathspec 再找一次
    r = git(repo, "log", "-M", "--diff-filter=R", "--name-status", "--format=", since + ".." + until)
    for line in r.stdout.splitlines():
        parts = line.split("\t")
        if len(parts) == 3 and parts[0].startswith("R") and parts[1] == path:
            return parts[2]
    return None


def toplevel(path):
    r = git(path, "rev-parse", "--show-toplevel")
    return r.stdout.strip() if r.returncode == 0 else None
