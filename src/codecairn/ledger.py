"""账本：会话内去重和注入回执。只用标准库，写失败一律忽略（hook 不能因此出错）。

  hook-seen/<会话>.json   这个会话已经提示过的条目，同一条目只提示一次
  route-log.jsonl        每次匹配一行：事件、会话、命中条目、分数、被去重跳过的数量
"""
import json
import os
import re
import time


def _utc():
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())


def seen_filter(ws, session_id, ids):
    """返回还没提示过的 id，并把它们记为已提示。"""
    if not session_id:
        return list(ids)
    d = ws.state("hook-seen")
    os.makedirs(d, exist_ok=True)
    p = os.path.join(d, re.sub(r"[^A-Za-z0-9_-]", "", session_id) + ".json")
    try:
        with open(p) as f:
            seen = set(json.load(f))
    except (OSError, ValueError):
        seen = set()
    new = [i for i in ids if i not in seen]
    if new:
        with open(p, "w") as f:
            json.dump(sorted(seen | set(new)), f)
    return new


def append(ws, name, record):
    try:
        os.makedirs(ws.state_dir, exist_ok=True)
        with open(ws.state(name), "a", encoding="utf-8") as f:
            f.write(json.dumps(record, ensure_ascii=False) + "\n")
    except OSError:
        pass


def log_route(ws, event, session_id, cwd, ids, extra=None):
    rec = dict(time=_utc(), event=event, session_id=session_id, cwd=cwd, ids=ids)
    rec.update(extra or {})
    append(ws, "route-log.jsonl", rec)
