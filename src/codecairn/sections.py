"""从条目正文里取出给人和 Agent 用的几样东西：速览、不变量和坑。

不要求旧条目改格式：按标题关键词认“坑/不变量”小节，取其中的顶层列表项；
列表项以 **加粗** 开头时，加粗部分就是结论。新写的 pitfall 条目统一用 `## 不变量`。
"""
import re

POINT_HEADINGS = re.compile(r"不变量|坑|已知问题|注意|invariant|pitfall|gotcha|caveat", re.I)
HEADING = re.compile(r"^(#{2,6})\s+(.*)$")
BULLET = re.compile(r"^(?:[-*]|\d+[.)])\s+(.*)$")
BOLD_LEAD = re.compile(r"^\*\*(.+?)\*\*[：:，,。]?\s*(.*)$")


def body_of(text):
    """去掉 frontmatter 后的正文。"""
    if text.startswith("---\n"):
        end = text.find("\n---\n", 4)
        if end != -1:
            return text[end + 5:]
    return text


def _clean(s, limit):
    s = re.sub(r"`([^`]*)`", r"\1", s)
    s = re.sub(r"\*\*(.+?)\*\*", r"\1", s)
    s = re.sub(r"\[([^\]]+)\]\([^)]*\)", r"\1", s).strip()
    return s if len(s) <= limit else s[: limit - 1] + "…"


def summary(body, limit=160):
    """速览：`> **速览**：…` 那一行；没有就取第一段非标题文字。"""
    for line in body.splitlines():
        m = re.match(r"^>\s*\*\*(?:速览|TL;?DR|Summary)\*\*[：:]\s*(.*)$", line.strip(), re.I)
        if m:
            return _clean(m.group(1), limit)
    for line in body.splitlines():
        s = line.strip().lstrip(">").strip()
        if s and not s.startswith("#") and not BULLET.match(s) and not s.startswith("|"):
            return _clean(s, limit)
    return ""


def points(body, limit=140):
    """[(小节标题, 要点)]：坑/不变量小节里的顶层列表项。"""
    out, current, level = [], None, 0
    for line in body.splitlines():
        h = HEADING.match(line)
        if h:
            lv, title = len(h.group(1)), h.group(2).strip()
            if current and lv > level:  # 子标题仍在坑小节里
                continue
            current, level = (title, lv) if POINT_HEADINGS.search(title) else (None, 0)
            continue
        if not current or line.startswith((" ", "\t")):  # 只取顶层列表项
            continue
        b = BULLET.match(line)
        if not b:
            continue
        item = b.group(1).strip()
        m = BOLD_LEAD.match(item)
        text = m.group(1) if m else item
        out.append((current, _clean(text, limit)))
    return out
