"""注入给 Agent 的文本。

规则（来自调研的设计陷阱）：
  - 写事实，不写命令式，避免被当成提示注入；
  - 带新鲜度：Agent 自己判断要不要先复核；
  - 有硬上限，超出时整条剔除，不截断半句（hook 输出超过上限会被静默截断成预览）。
"""
from .freshness import FRESH

DEFAULT_LIMIT = 900

HEADER = "知识包提示（%s，零模型自动匹配，可能不相关）："
FOOTER = "相关就先读这条再回答或动手；条目和代码对不上时以代码为准。不相关就忽略。"


def freshness_note(status):
    """status 是 freshness.json 里的一条；没有巡检记录时返回空串。"""
    if not status:
        return ""
    s = status.get("status")
    when = (status.get("checked_at") or "")[:10]
    if s == FRESH:
        return ""  # 默认就是新鲜的，不占字数
    commits = sum(a.get("commits", 0) for a in status.get("anchors") or [])
    if s == "TOUCHED":
        return "；%s 巡检：核实后相关代码有改动，但条目依据的代码还在" % when
    if s == "CHANGED" and commits:
        return "；%s 巡检：核实后有 %d 个提交触及相关代码，用前先对照代码" % (when, commits)
    return "；%s 巡检：%s" % (when, s)


def dev_footer(target):
    """Agent 要修改锚定的代码时，提示可以主动看全部相关的坑；不改代码时不加，省字数。"""
    return "要改这块代码：`codecairn brief %s` 列出全部相关的坑、不变量和改动配方；提交前 `codecairn review` 出检查清单。" % target


def hint(items, reason, statuses=None, limit=DEFAULT_LIMIT, extra=""):
    """items: [(路由表里的条目, 匹配依据)]。按顺序放，放不下的整条剔除。"""
    statuses = statuses or {}
    head, foot = HEADER % reason, FOOTER + ("\n" + extra if extra else "")
    budget = limit - len(head) - len(foot) - 2
    lines = []
    for e, note in items:
        line = "- skill `%s` 的 `references/%s.md`：%s（%s%s）" % (
            e["pack"], e["id"], e.get("title", ""), note, freshness_note(statuses.get(e["id"])))
        if len(line) + 1 > budget:
            if not lines:  # 第一条就放不下：截断这一条，总比什么都不给好
                lines.append(line[:max(0, budget - 1)] + "…")
            break
        lines.append(line)
        budget -= len(line) + 1
    return "\n".join([head] + lines + [foot])
