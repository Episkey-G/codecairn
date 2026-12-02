"""hook 处理：事件 → 要注入的文本（或 None）。

热路径：只用标准库，读预编译的 route.json 和 freshness.json，不跑 git、不调模型。
任何异常都由调用方吞掉，绝不挡住用户的会话（fail-open）；失败原因记进账本。
"""
import datetime
import json
import os

from . import ledger, match, render
from .freshness import load_status
from .index import load_route

EDIT_TOOLS = ("Edit", "Write", "MultiEdit", "NotebookEdit")


def _settings(ws):
    return ws.settings["route"]


def on_prompt(ws, ev):
    if len(ev.text.strip()) < 4:
        return None
    cfg = _settings(ws)
    route = load_route(ws)
    hits = match.find_text(route.get("entries", []), ev.text, top_k=cfg["top_k"], min_score=cfg["min_score"],
                           rel_to_top=cfg["rel_to_top"])
    if not hits:
        return None
    new_ids = ledger.seen_filter(ws, ev.session_id, [e["id"] for _, e, _ in hits])
    items = [(e, "；".join(why[:2])) for _, e, why in hits if e["id"] in new_ids]
    ledger.log_route(ws, "prompt", ev.session_id, ev.cwd, [e["id"] for e, _ in items],
                     {"scores": {e["id"]: round(s, 1) for s, e, _ in hits}, "skipped_seen": len(hits) - len(items)})
    if not items:
        return None
    return render.hint(items, "按你这句话匹配到", load_status(ws).get("entries"), cfg["hint_limit"])


def on_tool(ws, ev):
    if not ev.text and not ev.files:
        return None
    route = load_route(ws).get("entries", [])
    if ev.files:
        hits = match.find_files(route, [os.path.join(ev.cwd, f) if ev.cwd and not os.path.isabs(f) else f
                                        for f in ev.files], ws.repos)
        if not hits and ev.text:
            hits = match.find_paths_in_text(route, ev.text, ev.cwd)
    else:
        hits = match.find_paths_in_text(route, ev.text, ev.cwd)
    if not hits:
        return None
    editing = ev.tool in EDIT_TOOLS and bool(ev.files)
    # 读和改分开去重：先读后改是常态，改的时候还要再提示一次（带上 brief/review 的用法）
    key = (lambda i: i + "@edit") if editing else (lambda i: i)
    new_keys = set(ledger.seen_filter(ws, ev.session_id, [key(e["id"]) for e, _ in hits]))
    fresh = [(e, p) for e, p in hits if key(e["id"]) in new_keys][:3]
    label = "要改的文件 " if editing else ("涉及文件 " if ev.files else "命令里涉及 ")
    items = [(e, label + p) for e, p in fresh]
    ledger.log_route(ws, "tool", ev.session_id, ev.cwd, [e["id"] for e, _ in items],
                     {"tool": ev.tool, "skipped_seen": len(hits) - len(items)})
    if not items:
        return None
    extra = render.dev_footer(fresh[0][1]) if editing else ""
    reason = "你要改的代码" if editing else "你刚查看的代码"
    return render.hint(items, reason, load_status(ws).get("entries"), _settings(ws)["hint_limit"], extra)


def on_stop(ws, ev):
    """只记录“这个会话有新内容”，不调模型；每日 distill 再去读会话记录。"""
    if os.environ.get("CODECAIRN_DISTILL") or os.environ.get("KB_DISTILL"):
        return None
    tp = ev.raw.get("transcript_path") or ""
    if tp:
        ledger.append(ws, "capture.jsonl", {"time": ledger._utc(), "session_id": ev.session_id, "cwd": ev.cwd,
                                            "transcript_path": tp})
    return None


def on_instructions(ws, ev):
    """记录每次 CLAUDE.md / 规则文件的加载，用来看路径指针有没有命中。只做观测。"""
    rec = {k: ev.raw.get(k) for k in ("session_id", "cwd", "file_path", "memory_type", "load_reason",
                                      "trigger_file_path", "globs")}
    rec["time"] = datetime.datetime.now().isoformat(timespec="seconds")
    ledger.append(ws, "instructions-loaded.jsonl", rec)
    return None


HANDLERS = {"prompt": on_prompt, "tool": on_tool, "stop": on_stop, "instructions": on_instructions}


def run(kind, stdin, stdout, adapter_name="claude", root=None):
    """hook 入口：读 stdin、处理、写 stdout。任何异常都静默，退出码恒为 0。"""
    from . import adapters
    from .workspace import Workspace

    try:
        data = json.load(stdin)
    except ValueError:
        return
    try:
        adapter = adapters.get(adapter_name)
        ws = Workspace.open(root)
        ev = adapter.parse(kind, data)
        out = HANDLERS[kind](ws, ev)
        if out:
            stdout.write(adapter.emit(kind, out) + "\n")
    except Exception as e:  # noqa: BLE001  hook 不能因为自己的问题影响会话
        try:
            ws  # noqa: B018
            ledger.append(ws, "hook-errors.jsonl", {"time": ledger._utc(), "kind": kind, "error": repr(e)[:300]})
        except Exception:  # noqa: BLE001
            pass
