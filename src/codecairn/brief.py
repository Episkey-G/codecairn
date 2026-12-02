"""开发场景：动手前看 brief，提交前看 review。

  brief <路径…>   这块代码有哪些知识：改动配方、坑和不变量、相关链路，以及它们的新鲜度
  review          当前改动（相对远端主分支）碰到了哪些条目：不变量变成检查清单；
                  条目自己盯的路径被改了，提示改完代码后复核条目

和 hook 的区别：hook 是“碰到才提示、一个会话一次”，这里是主动、完整地列出来；
共用文件（多条条目都锚定的大文件）在这里也会列出，不像 hook 那样为了避免噪音而跳过。
"""
import os
import re

from . import freshness, match, sections, vcs
from .errors import CairnError
from .freshness import FRESH, load_status

# 展示顺序：开发时最该先看的在前
GROUPS = [
    ("怎么改", {("sop", "change")}),
    ("坑和不变量", {("ref", "pitfall")}),
    ("相关操作和排查", {("sop", "op"), ("sop", "troubleshoot")}),
    ("链路和背景", {("ref", "flow"), ("ref", "service"), ("ref", "data"), ("ref", "fact")}),
]


def _literal_prefix(pattern):
    m = re.search(r"[*?\[]", pattern)
    return pattern[: m.start()] if m else pattern


def pattern_hits(pattern, rel, is_dir):
    """锚点模式是否覆盖 rel：文件按 glob 匹配；目录按“模式落在目录里，或目录落在模式里”。"""
    pattern = pattern.split(":", 1)[0]
    if not is_dir:
        return bool(match.glob_to_regex(pattern).match(rel))
    d = rel.rstrip("/")
    if not d:
        return True
    prefix = _literal_prefix(pattern)
    return prefix.startswith(d + "/") or prefix == d or (d + "/").startswith(prefix.rstrip("/") + "/") \
        or bool(match.glob_to_regex(pattern).match(d))


# ---------- 把用户给的路径落到“哪个仓库的哪个相对路径” ----------

def locate(ws, path, cwd=None):
    """返回 [(仓库名, 相对路径, 是否目录)]。支持 `仓库名:相对路径`、绝对路径、相对当前目录的路径。"""
    if ":" in path and not os.path.isabs(path):
        name, _, rel = path.partition(":")
        if name in ws.repos:
            local = ws.repos[name]
            return [(name, rel.strip("/"), rel == "" or os.path.isdir(os.path.join(local, rel)))]
    ap = os.path.realpath(os.path.join(cwd or os.getcwd(), os.path.expanduser(path)))
    is_dir = os.path.isdir(ap)
    hits = []
    for name, local in ws.repos.items():
        root = os.path.realpath(local)
        if ap == root:
            hits.append((name, "", True))
        elif ap.startswith(root + os.sep):
            hits.append((name, ap[len(root) + 1:], is_dir))
    if hits:
        return hits
    for name, local in ws.repos.items():  # worktree 里的同名仓库
        rel = match.relative_in_repo(ap, None, os.path.basename(os.path.normpath(local)))
        if rel is not None:
            hits.append((name, rel, is_dir))
    # 路径是某几个登记仓库的上级目录（如多仓库的项目根）：算作这些仓库整体
    if not hits:
        for name, local in ws.repos.items():
            if os.path.realpath(local).startswith(ap + os.sep):
                hits.append((name, "", True))
    return hits


def entries_for(store, targets):
    """targets: [(仓库, 相对路径, 是否目录)] → {条目 id: (条目, [命中说明])}，按条目原顺序。"""
    found = {}
    for e in store.entries():
        for a in e.anchors:
            for repo, rel, is_dir in targets:
                if a.repo != repo:
                    continue
                for pat in a.paths + [w for w in a.watch if w not in a.paths]:
                    if pattern_hits(pat, rel, is_dir):
                        found.setdefault(e.id, (e, []))[1].append("%s:%s" % (repo, pat))
                        break
    return found


def _group(e):
    key = (e.get("type"), e.get("kind"))
    for i, (_, kinds) in enumerate(GROUPS):
        if key in kinds:
            return i
    return len(GROUPS) - 1


def _status_line(e, statuses):
    st = statuses.get(e.id) or {}
    s = st.get("status")
    if not s:
        return "verified %s" % (e.get("verified_at") or "?")
    if s == FRESH:
        return "%s · verified %s" % (s, e.get("verified_at"))
    if s == "TOUCHED":
        return "TOUCHED（核实后代码有改动，条目依据的代码还在）· verified %s" % e.get("verified_at")
    return "⚠ %s（%s 巡检）· verified %s：用前先对照代码" % (s, (st.get("checked_at") or "")[:10], e.get("verified_at"))


def _read_body(e):
    with open(e.path, encoding="utf-8") as f:
        return sections.body_of(f.read())


def render_entries(ws, found, max_points=6, checklist=False):
    statuses = load_status(ws).get("entries", {})
    by_group = {}
    for e, why in found.values():
        by_group.setdefault(_group(e), []).append((e, why))
    out = []
    for gi, (title, _) in enumerate(GROUPS):
        items = by_group.get(gi)
        if not items:
            continue
        out += ["", "## " + title]
        for e, _why in items:
            body = _read_body(e)
            out.append("- [%s] %s：%s（%s）" % (e.get("kind") or e.get("type") or "?", e.id, e.title, _status_line(e, statuses)))
            s = sections.summary(body)
            if s:
                out.append("    速览：" + s)
            pts = sections.points(body)
            for _, p in pts[:max_points]:
                out.append(("    - [ ] " if checklist else "    · ") + p)
            if len(pts) > max_points:
                out.append("    …另有 %d 条，见条目" % (len(pts) - max_points))
            out.append("    条目：%s" % ws.display(e.path))
    return out


def brief(ws, store, paths, cwd=None):
    targets = []
    for p in paths:
        hit = locate(ws, p, cwd)
        if not hit:
            raise CairnError("%s 不在任何登记的仓库里（看 repos 登记，或写成 仓库名:路径）" % p)
        targets += hit
    found = entries_for(store, targets)
    where = "、".join("%s:%s" % (r, rel or ".") for r, rel, _ in targets)
    if not found:
        return "brief %s：知识库里还没有锚定到这里的条目。\n踩到坑、查实了约束，可以写一条 pitfall 或 change 条目。" % where
    head = "brief %s：%d 条相关知识。改动配方和坑先看；带 ⚠ 的条目核实后代码又变过，用前先对照代码。" % (where, len(found))
    return "\n".join([head] + render_entries(ws, found))


# ---------- review：当前改动 → 检查清单 ----------

def review_targets(ws, cwd=None, repo_name=None):
    """返回 [(仓库名, 本地路径)]：指定的仓库，当前目录所在的仓库，或当前目录下所有登记的仓库。"""
    if repo_name:
        if repo_name not in ws.repos:
            raise CairnError("仓库登记里没有 %s" % repo_name)
        return [(repo_name, ws.repos[repo_name])]
    cwd = os.path.realpath(cwd or os.getcwd())
    top = vcs.toplevel(cwd)
    if top:
        top = os.path.realpath(top)
        for name, local in ws.repos.items():
            if os.path.realpath(local) == top:
                return [(name, top)]
        base = os.path.basename(top)
        for name, local in ws.repos.items():  # worktree：目录名相同就认
            if os.path.basename(os.path.normpath(local)) == base:
                return [(name, top)]
        raise CairnError("当前仓库 %s 没有登记；在 repos 登记里加一行，或用 --repo 指定" % top)
    under = [(n, p) for n, p in ws.repos.items() if os.path.realpath(p).startswith(cwd + os.sep) and vcs.is_repo(p)]
    if not under:
        raise CairnError("当前目录不在 git 仓库里，下面也没有登记的仓库；用 --repo 指定")
    return under


def review(ws, store, cwd=None, repo_name=None, base=None, max_uncovered=10):
    return review_result(ws, store, cwd, repo_name, base, max_uncovered)[0]


def review_result(ws, store, cwd=None, repo_name=None, base=None, max_uncovered=10):
    """返回 (文本, 必须复核的条目数)。--strict 按后者决定退出码。"""
    out, total_found, must_total = [], 0, 0
    for name, local in review_targets(ws, cwd, repo_name):
        b = base or vcs.default_branch(local) or "HEAD"
        files = vcs.changed_files(local, b)
        if not files:
            continue
        targets = [(name, f, False) for f in files]
        found = entries_for(store, targets)
        must, maybe = [], []  # 改到了条目依据的代码 / 碰到了盯着的文件但依据还在
        for e, _ in found.values():
            for a in e.anchors:
                hit_files = [f for f in files if a.repo == name and any(pattern_hits(w, f, False) for w in a.watch)]
                if not hit_files:
                    continue
                claims = []
                for c in a.claims:
                    p = os.path.join(local, c.file)
                    text = open(p, encoding="utf-8", errors="ignore").read() if os.path.isfile(p) else None
                    claims.append((c, sections.count_fingerprint(text, c.fingerprint)))
                blob = None if claims else vcs.diff_worktree(local, b, hit_files)
                status, reasons = freshness.judge(claims, [] if claims else e.identifiers(), blob)
                (must if status == freshness.CHANGED else maybe).append((e, reasons))
                break
        covered = {f for f in files if any(pattern_hits(p, f, False) for e, _ in found.values()
                                           for a in e.anchors if a.repo == name for p in a.paths + a.watch)}
        out.append("review %s（相对 %s）：改了 %d 个文件，涉及 %d 条知识" % (name, b, len(files), len(found)))
        total_found += len(found)
        if found:
            out.append("对照下面的不变量逐条检查这次改动；带 ⚠ 的条目核实后代码又变过，以代码为准。")
            out += render_entries(ws, found, max_points=12, checklist=True)
        must_total += len(must)
        if must:
            out += ["", "## 改完后要复核的条目（这次改动改到了它们依据的代码）"]
            for e, reasons in must:
                out.append("- %s：复核正文，改完运行 `codecairn stamp %s --propose --note \"复核结论\"`" % (e.id, e.id))
                out += ["    " + r for r in reasons]
        if maybe:
            out += ["", "碰到了盯着的文件、但没改到依据的条目（大概不受影响）：" + "、".join(e.id for e, _ in maybe)]
        rest = [f for f in files if f not in covered]
        if rest:
            out += ["", "## 没有知识覆盖的改动文件（%d 个）" % len(rest)]
            out += ["- " + f for f in rest[:max_uncovered]]
            if len(rest) > max_uncovered:
                out.append("- …另有 %d 个" % (len(rest) - max_uncovered))
        out.append("")
    if not out:
        return "review：相对远端主分支没有改动。", 0
    return "\n".join(out).rstrip(), must_total
