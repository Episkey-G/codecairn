"""两步核实：Agent 提议，人确认。

  stamp <id> --propose --note "…"   Agent 复核完条目后提议：记下要刷到的提交、复核结论、条目内容的哈希
  confirm [id…]                     人在终端里逐条看提议（提交范围、结论、条目改动）后确认，才真正写进条目

闸：confirm 和直接 stamp 都要求标准输入是终端（Agent 的命令执行没有终端），配置 stamp.require_tty 可关。
提议之后条目又被改过（哈希对不上）就拒绝确认，要重新提议：确认的必须是提议时的那个版本。
提议放在本地状态目录（不进 git）；确认结果追加到 stamp-log.jsonl。
"""
import datetime
import hashlib
import json
import os
import sys

from . import freshness, ledger, vcs
from .errors import CairnError


def _dir(ws):
    return ws.state("proposals")


def _path(ws, entry_id):
    return os.path.join(_dir(ws), entry_id + ".json")


def _sha(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def require_human(ws, what, isatty=None):
    tty = sys.stdin.isatty() if isatty is None else isatty
    if ws.settings["stamp"]["require_tty"] and not tty:
        raise CairnError("%s 需要在终端里由人执行（Agent 请用 `codecairn stamp <id> --propose --note \"复核结论\"`）。"
                         "不需要这道闸时，在 codecairn.yml 里设 stamp.require_tty: false" % what)


def propose(ws, store, entry_id, note=""):
    entry = store.find(entry_id)
    heads, skips, problems = freshness.plan_stamp(ws, entry)
    if problems:
        raise CairnError("说法指纹对不上，先改条目再提议：\n  " + "\n  ".join(problems))
    if not heads:
        raise CairnError("%s 没有可以核实的锚点（%s）" % (entry_id, "；".join(skips) or "没有 verified"))
    data = {
        "id": entry.id, "pack": entry.pack,
        "created": datetime.datetime.now().isoformat(timespec="seconds"),
        "proposer": os.environ.get("CLAUDE_SESSION_ID") or os.environ.get("CODEX_SESSION_ID") or "cli",
        "note": note.strip(),
        "heads": {r: {"old": o, "new": n} for r, (o, n) in heads.items()},
        "entry_sha256": _sha(entry.path),
    }
    os.makedirs(_dir(ws), exist_ok=True)
    with open(_path(ws, entry.id), "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False, indent=1)
    out = ["已提议核实 %s：" % entry.id]
    out += ["  %s：%s → %s" % (r, o or "（无）", n) for r, (o, n) in heads.items()]
    out += ["  " + s for s in skips]
    out.append("请用户在终端里运行 `codecairn confirm %s` 确认。" % entry.id)
    return "\n".join(out)


def pending(ws):
    d = _dir(ws)
    out = []
    for f in sorted(os.listdir(d)) if os.path.isdir(d) else []:
        if f.endswith(".json"):
            try:
                with open(os.path.join(d, f), encoding="utf-8") as fh:
                    out.append(json.load(fh))
            except (OSError, ValueError):
                continue
    return out


def describe(ws, store, p, max_commits=10):
    """给人看的提议摘要：每个仓库的提交范围里触及关注路径的提交、复核结论、条目在 git 里的未提交改动。"""
    entry = store.find(p["id"])
    lines = ["## %s：%s" % (entry.id, entry.title),
             "提议：%s（%s）" % (p["created"], "Agent 会话 " + p["proposer"][:8] if p["proposer"] != "cli" else "命令行")]
    if p.get("note"):
        lines.append("复核结论：" + p["note"])
    watch = {a.repo: a.watch for a in entry.anchors}
    for repo, h in p["heads"].items():
        local = ws.repos.get(repo)
        lines.append("- %s：%s → %s" % (repo, h["old"] or "（无）", h["new"]))
        if local and h["old"] and h["old"] != h["new"] and watch.get(repo):
            commits = vcs.log_paths(local, h["old"], h["new"], watch[repo]) or []
            lines += ["    " + c for c in commits[:max_commits]]
            if len(commits) > max_commits:
                lines.append("    …另有 %d 个" % (len(commits) - max_commits))
    r = vcs.git(ws.root, "diff", "--stat", "--", entry.path) if vcs.is_repo(ws.root) else None
    if r is not None and r.stdout.strip():
        lines.append("条目有未提交的改动（`git -C %s diff -- %s` 查看）：" % (ws.display(ws.root), os.path.relpath(entry.path, ws.root)))
        lines += ["    " + s for s in r.stdout.strip().splitlines()]
    return "\n".join(lines)


def confirm(ws, store, ids=None, ask=input, isatty=None, today=None, out=print):
    """逐条确认。ask(prompt) 返回用户输入；测试里注入。返回确认的条目数。"""
    require_human(ws, "确认核实", isatty)
    props = [p for p in pending(ws) if not ids or p["id"] in ids]
    if not props:
        out("没有待确认的核实提议。" if not ids else "这些条目没有待确认的提议：" + "、".join(ids))
        return 0
    done = 0
    for p in props:
        entry = store.find(p["id"])
        out(describe(ws, store, p))
        if _sha(entry.path) != p["entry_sha256"]:
            out("✗ 条目在提议之后又被改过，不能确认这个提议；改完后重新 `codecairn stamp %s --propose`。\n" % entry.id)
            continue
        answer = (ask("确认核实 %s？[y/N] " % entry.id) or "").strip().lower()
        if answer not in ("y", "yes", "是"):
            out("跳过 %s（提议保留）\n" % entry.id)
            continue
        heads = {r: (h["old"], h["new"]) for r, h in p["heads"].items()}
        by = "agent-proposed+human" if p["proposer"] != "cli" else "human"
        for line in freshness.stamp(ws, entry, today=today, heads=heads, verified_by=by):
            out("  " + line)
        os.remove(_path(ws, entry.id))
        ledger.append(ws, "stamp-log.jsonl", {"time": ledger._utc(), "id": entry.id, "heads": p["heads"],
                                              "proposer": p["proposer"], "note": p.get("note", ""), "by": by})
        out("✓ 已核实 %s\n" % entry.id)
        done += 1
    return done
