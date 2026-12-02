"""候选卡收件箱：distill 生成的卡片放在 <inbox>/candidates/，周整理时逐条核实，处理完归档到 done/。"""
import os
import re

CLAIM = re.compile(r"^- \*\*结论\*\*：(.+)\n  - 目标：`([^`]+)`（([^，]+)", re.M)


def cards_dir(ws):
    return os.path.join(ws.inbox_dir, "candidates")


def pending(ws):
    """返回 (按目标条目分组 {target: [(文件, 结论, 标签)]}, 冲突数, 总数)。"""
    d = cards_dir(ws)
    groups, conflicts, total = {}, 0, 0
    for f in sorted(os.listdir(d)) if os.path.isdir(d) else []:
        if not f.endswith(".md"):
            continue
        with open(os.path.join(d, f), encoding="utf-8") as fh:
            text = fh.read()
        if "status: pending" not in text:
            continue
        for m in CLAIM.finditer(text):
            groups.setdefault(m.group(2), []).append((f, m.group(1), m.group(3)))
            conflicts += "冲突" in m.group(3)
            total += 1
    return groups, conflicts, total


def format_pending(ws, prog):
    groups, conflicts, total = pending(ws)
    if not total:
        return "没有待处理的候选卡。"
    out = ["待处理候选 %d 条（其中与条目冲突 %d 条），按目标条目：" % (total, conflicts)]
    for target, items in sorted(groups.items(), key=lambda x: (x[0] == "new", -len(x[1]))):
        out.append("\n## %s（%d）" % (target, len(items)))
        for f, claim, tag in items:
            out.append("  - [%s] %s  ← %s" % (tag, claim[:90], f))
    out.append("\n周整理：逐条对照代码核实 → 改条目 / %s stamp / 提交；处理完 `%s inbox done <文件…>`。" % (prog, prog))
    return "\n".join(out)


def archive(ws, names):
    d = cards_dir(ws)
    os.makedirs(os.path.join(d, "done"), exist_ok=True)
    msgs = []
    for name in names:
        src = name if os.path.isabs(name) else os.path.join(d, os.path.basename(name))
        if not os.path.isfile(src):
            msgs.append("跳过 %s：找不到" % name)
            continue
        with open(src, encoding="utf-8") as f:
            text = f.read().replace("status: pending", "status: done", 1)
        with open(os.path.join(d, "done", os.path.basename(src)), "w", encoding="utf-8") as f:
            f.write(text)
        os.remove(src)
        msgs.append("已归档 %s" % os.path.basename(src))
    return msgs
