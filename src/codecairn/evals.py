"""离线路由回放：拿各包 evals.md 里的题，检查不调模型的匹配会不会把提问送到对的条目。

evals.md 里第一张表头是 `| # | 类型 | 问题 | 期望 |` 的表：
  - 类型含“负例”：任何条目都不该命中；
  - 正例、回放：期望里提到的条目 id（本包条目，按词匹配）必须出现在匹配结果里；
    没提到条目、但写了“触发本包”的，命中本包任意条目即可；两者都没有的跳过（期望要人判断）。
调路由打分（阈值、权重、触发词）之前和之后各跑一次，看有没有改坏别的题。
"""
import os
import re

from . import match
from .index import load_route, write_route

HEADER = re.compile(r"^\|\s*#\s*\|\s*类型\s*\|\s*问题\s*\|\s*期望\s*\|\s*$")


def _cells(line):
    parts = [c.strip() for c in line.strip().strip("|").split("|")]
    return parts


def parse(path):
    """返回 [(编号, 类型, 问题, 期望)]。"""
    rows, inside = [], False
    with open(path, encoding="utf-8") as f:
        for line in f:
            if HEADER.match(line.strip()):
                inside = True
                continue
            if not inside:
                continue
            if not line.strip().startswith("|"):
                if rows:
                    break
                continue
            cells = _cells(line)
            if len(cells) < 4 or set(cells[0]) <= set("-: "):
                continue
            rows.append((cells[0], cells[1], cells[2].strip("`"), "|".join(cells[3:])))
    return rows


def expected_ids(text, ids):
    found = []
    for i in sorted(ids, key=len, reverse=True):  # 长 id 先匹配，避免 gw-logs 被 gw 误吞
        if re.search(r"(?<![A-Za-z0-9_-])" + re.escape(i) + r"(?![A-Za-z0-9_-])", text) and i not in found:
            found.append(i)
    return found


def run(ws, store, packs=None, out=print):
    if not os.path.isfile(ws.state("route.json")):
        write_route(store)
    cfg = ws.settings["route"]
    entries = load_route(ws).get("entries", [])
    total = passed = skipped = 0
    for pack in packs or store.pack_dirs():
        path = os.path.join(ws.packs_dir, pack, "evals.md")
        if not os.path.isfile(path):
            continue
        pack_ids = set(store.entry_ids(pack))
        out("## %s（%s）" % (pack, ws.display(path)))
        for no, kind, question, expect in parse(path):
            hits = match.find_text(entries, question, top_k=cfg["top_k"], min_score=cfg["min_score"],
                                   rel_to_top=cfg["rel_to_top"])
            got = [e["id"] for _, e, _ in hits]
            shown = "、".join("%s(%.1f)" % (e["id"], s) for s, e, _ in hits) or "无"
            if "负例" in kind:
                ok, why = not hits, "不该命中"
            else:
                want = expected_ids(expect, pack_ids)
                if want:  # 期望列了多条时命中其一即可：hook 把 Agent 引到入口，其余条目它会顺着读
                    ok, why = any(w in got for w in want), "应命中 " + "、".join(want)
                elif "触发本包" in expect:
                    ok, why = any(i in pack_ids for i in got), "应命中本包"
                else:
                    skipped += 1
                    out("  - #%s 跳过（期望里没有可判定的条目）：%s" % (no, question[:40]))
                    continue
            total += 1
            passed += ok
            out("  %s #%s [%s] %s → %s（%s）" % ("✓" if ok else "✗", no, kind, question[:50], shown, why))
    out("\n路由回放：%d 题，通过 %d，失败 %d，跳过 %d" % (total, passed, total - passed, skipped))
    return total - passed
