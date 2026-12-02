"""新鲜度：条目核实之后，它锚定的代码有没有变。

每个锚点独立判断，条目的总状态取最严重的一个：
  FRESH    核实以来 watch 路径没有新提交
  UNKNOWN  无法判断：本机没有仓库、没记 verified、本地找不到那个提交、浅克隆
  CHANGED  有新提交：列出提交并给出 diff 命令，只需读这些 diff 判断条目是否受影响
  GONE     锚定的文件在远端主分支上已不存在（重命名的算 CHANGED，并给出新路径）
（TOUCHED 留给说法粒度的指纹，第二阶段实现。）

巡检结果除了给人看的文本，还写一份 freshness.json，hook 注入提示时直接读，不在热路径上跑 git。
"""
import datetime
import json
import os
import re

from . import vcs
from .notify import notify

FRESH, UNKNOWN, TOUCHED, CHANGED, GONE = "FRESH", "UNKNOWN", "TOUCHED", "CHANGED", "GONE"
RANK = {FRESH: 0, UNKNOWN: 1, TOUCHED: 2, CHANGED: 3, GONE: 4}


class AnchorResult:
    def __init__(self, repo, status, lines, commits=0, note=""):
        self.repo, self.status, self.lines, self.commits, self.note = repo, status, lines, commits, note

    def to_dict(self):
        return {"repo": self.repo, "status": self.status, "commits": self.commits, "note": self.note}


class Result:
    def __init__(self, entry):
        self.entry = entry
        self.anchors = []
        self.fetch_failed = set()

    @property
    def status(self):
        return max((a.status for a in self.anchors), key=RANK.get, default=FRESH)

    @property
    def lines(self):
        return [line for a in self.anchors for line in a.lines]

    def to_dict(self):
        e = self.entry
        return {"status": self.status, "verified_at": str(e.get("verified_at") or ""),
                "anchors": [a.to_dict() for a in self.anchors]}


def check_anchor(ws, a, do_fetch, fetched, failed):
    local = ws.repos.get(a.repo)
    if not local or not vcs.is_repo(local):
        return AnchorResult(a.repo, UNKNOWN, ["  %s: UNKNOWN（仓库登记里没有，或本机没有这个仓库）" % a.repo], note="no-repo")
    if not a.verified:
        return AnchorResult(a.repo, UNKNOWN, ["  %s: UNKNOWN（条目里没有 verified_commits）" % a.repo], note="no-verified")
    note = ""
    if do_fetch:
        if local not in fetched:
            fetched[local] = vcs.fetch(local)
        if not fetched[local]:
            failed.add(a.repo)
            note = "（fetch 失败，用的是本地已有的远端引用）"
    if vcs.is_shallow(local):
        return AnchorResult(a.repo, UNKNOWN, ["  %s: UNKNOWN（浅克隆，历史不完整，无法判断）%s" % (a.repo, note)], note="shallow")
    branch = vcs.default_branch(local)
    if branch is None:
        if vcs.has_remote(local):  # 有远端却解析不出主分支：不猜
            return AnchorResult(a.repo, UNKNOWN, ["  %s: UNKNOWN（解析不出远端主分支）%s" % (a.repo, note)],
                                note="no-default-branch")
        branch = "HEAD"  # 纯本地仓库：对照本地 HEAD，并说明
        note += "（没有远端，对照本地 HEAD）"
    if not vcs.has_commit(local, a.verified):
        return AnchorResult(a.repo, UNKNOWN, ["  %s: UNKNOWN（本地找不到 commit %s）%s" % (a.repo, a.verified, note)],
                            note="missing-commit")
    # 锚定的具体文件还在不在（通配符路径不判断）
    plain = [p for p in (vcs.plain_path(w) for w in a.watch) if p]
    missing = [p for p in plain if not vcs.exists_at(local, branch, p)]
    moved = {p: vcs.renamed_to(local, a.verified, branch, p) for p in missing}
    gone = [p for p in missing if not moved[p]]
    changed = vcs.log_paths(local, a.verified, branch, a.watch)
    if changed is None:
        return AnchorResult(a.repo, UNKNOWN, ["  %s: UNKNOWN（git log %s..%s 执行失败）%s" % (a.repo, a.verified, branch, note)],
                            note="git-error")
    lines = []
    if gone and len(gone) == len(plain) and len(plain) == len(a.watch):
        status = GONE
        lines.append("  %s: GONE，关注的文件在 %s 上都不存在了：%s%s" % (a.repo, branch, " ".join(gone), note))
    elif changed or missing:
        status = CHANGED
        lines.append("  %s: CHANGED，%s..%s 之间有 %d 个提交触及关注路径%s" % (a.repo, a.verified, branch, len(changed), note))
        lines += ["    " + c for c in changed]
        for p in missing:
            lines.append("    %s → %s" % (p, moved[p]) if moved[p] else "    %s 已删除" % p)
        lines.append("    查看：git -C %s diff %s %s -- %s" % (local, a.verified, branch, " ".join(a.watch)))
    else:
        status = FRESH
        lines.append("  %s: FRESH（%s..%s）%s" % (a.repo, a.verified, branch, note))
    return AnchorResult(a.repo, status, lines, commits=len(changed))


def check_entry(ws, entry, do_fetch=True, fetched=None):
    """fetched 记录本轮已经 fetch 过的仓库，保证一个仓库只 fetch 一次。"""
    fetched = {} if fetched is None else fetched
    res = Result(entry)
    for a in entry.watched():
        res.anchors.append(check_anchor(ws, a, do_fetch, fetched, res.fetch_failed))
    return res


def format_one(res):
    e = res.entry
    out = ["%s %s（status: %s，verified_at: %s）" % (res.status, e.id, e.get("status"), e.get("verified_at"))]
    out += res.lines
    unv = e.get("unverifiable") or []
    if unv:
        out.append("本机验证不到，需要提醒用户：")
        out += ["  - %s" % u for u in unv]
    return "\n".join(out)


# ---------- freshness.json：给 hook 读的巡检结果 ----------

def load_status(ws):
    try:
        with open(ws.state("freshness.json"), encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return {"entries": {}}


def save_status(ws, results, replace=False):
    data = {"entries": {}} if replace else load_status(ws)
    data["checked_at"] = datetime.datetime.now().isoformat(timespec="seconds")
    for r in results:
        data.setdefault("entries", {})[r.entry.id] = dict(r.to_dict(), checked_at=data["checked_at"])
    os.makedirs(ws.state_dir, exist_ok=True)
    tmp = ws.state("freshness.json.tmp")
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False)
    os.replace(tmp, ws.state("freshness.json"))


def check_all(ws, store, do_fetch=True, do_notify=False, prog="codecairn"):
    fetched, results, failed = {}, [], set()
    for entry in store.entries(require_skill=False):
        res = check_entry(ws, entry, do_fetch, fetched)
        failed |= res.fetch_failed
        results.append(res)
    stamp = datetime.datetime.now().strftime("%Y-%m-%d %H:%M")
    bad = [r for r in results if r.status != FRESH]
    counts = {s: sum(r.status == s for r in results) for s in RANK}
    head = "%s 巡检 %s：%d 条，FRESH %d，CHANGED %d，UNKNOWN %d" % (
        prog, stamp, len(results), counts[FRESH], counts[CHANGED], counts[UNKNOWN])
    if counts[GONE]:
        head += "，GONE %d" % counts[GONE]
    out = [head]
    if failed:
        out.append("fetch 失败的仓库（结果基于本地已有的远端引用，可能不是最新）：" + "、".join(sorted(failed)))
    for r in results:
        out.append("%s %s（verified_at: %s）" % (r.status, r.entry.id, r.entry.get("verified_at")))
        if r.status != FRESH:
            out += r.lines
    report = "\n".join(out)
    os.makedirs(ws.state_dir, exist_ok=True)
    report_path = ws.state("last-check.txt")
    with open(report_path, "w", encoding="utf-8") as f:
        f.write(report + "\n")
    save_status(ws, results, replace=True)
    if do_notify:
        where = ws.display(report_path)
        if bad:
            notify("%s 巡检：%d 条需要复核" % (prog, len(bad)), "、".join(r.entry.id for r in bad) + "。详情见 " + where)
        elif failed and len(failed) == len(fetched):
            notify("%s 巡检没能联网" % prog, "所有仓库 fetch 失败（VPN？），结果基于本地引用。详情见 " + where)
    return report, results


# ---------- stamp：把 verified 刷新到远端主分支当前提交 ----------

def _stamp_legacy(front, name, head):
    # 只改 verified_commits 区块里的 “  repo: sha  # 注释”，保留行尾注释。
    # 旧实现在整个 frontmatter 里替换第一处 “  repo:”，code_paths 写在前面时会改错地方。
    lines, inside = front.split("\n"), False
    pat = re.compile(r"^(\s+%s:\s*)\S+(\s+#.*)?$" % re.escape(name))
    for i, line in enumerate(lines):
        if re.match(r"^verified_commits:\s*(#.*)?$", line):
            inside = True
            continue
        if inside and line and not line[0].isspace():
            inside = False
        if inside:
            m = pat.match(line)
            if m:
                lines[i] = m.group(1) + head + (m.group(2) or "")
                return "\n".join(lines), 1
    return front, 0


def _stamp_anchor(front, name, head):
    # anchors 列表里 repo: name 那一项的 verified:
    lines, cur, n = front.split("\n"), None, 0
    for i, line in enumerate(lines):
        m = re.match(r"^\s*-\s*repo:\s*['\"]?([^'\"\s#]+)", line)
        if m:
            cur = m.group(1)
            continue
        m = re.match(r"^(\s*verified:\s*)\S*(\s+#.*)?$", line)
        if m and cur == name and n == 0:
            lines[i] = m.group(1) + head + (m.group(2) or "")
            n = 1
    return "\n".join(lines), n


def stamp(ws, entry, today=None):
    """返回打印给用户的行。只改 frontmatter，不动正文。"""
    from .model import read_front

    text, m, meta = read_front(entry.path)
    front, msgs = m.group(1), []
    legacy = set((meta.get("verified_commits") or {}).keys())
    for a in entry.anchors:
        if a.verified is None and a.repo not in legacy:
            continue
        local = ws.repos.get(a.repo)
        if not local or not vcs.is_repo(local):
            msgs.append("跳过 %s：本机没有这个仓库" % a.repo)
            continue
        branch = vcs.default_branch(local) or (None if vcs.has_remote(local) else "HEAD")
        head = vcs.short_head(local, branch) if branch else ""
        if not head:  # 没有远端或主分支解析不出来：保留原值，别写成空
            msgs.append("跳过 %s：解析不出远端主分支，保留原提交号" % a.repo)
            continue
        if a.repo in legacy:
            front, n = _stamp_legacy(front, a.repo, head)
        else:
            front, n = _stamp_anchor(front, a.repo, head)
        if n:
            msgs.append("%s → %s" % (a.repo, head))
    today = today or datetime.date.today().isoformat()
    if re.search(r"(?m)^verified_at:", front):
        front = re.sub(r"(?m)^verified_at:.*$", "verified_at: " + today, front, count=1)
    else:
        front += "\nverified_at: " + today
    with open(entry.path, "w", encoding="utf-8") as f:
        f.write(text[:m.start(1)] + front + text[m.end(1):])
    return msgs
