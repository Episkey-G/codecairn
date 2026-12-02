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


# 首字母大写但到处都是的词：当标识符会让几乎所有改动都“碰到”条目
GENERIC = set("""Action Request Response Message Status Default Config Params Param String Object Number Boolean
Error Errors Result Results Value Values Context Handler Client Server Service Model Models Index Data Info Item Items
Option Options Record Records Field Fields Header Headers Method Module Promise Buffer Exception Logger Common
TODO FIXME NOTE HTTP HTTPS JSON YAML POST HEAD NULL TRUE FALSE None True False""".split())

CODE_SPAN = re.compile(r"`([^`\n]+)`")
TOKEN = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")


def _distinctive(tok):
    """够特别、不会在任意 diff 里随手出现的标识符：带下划线、驼峰、全大写常量、或较长的大写开头名字。

    status、params、name 这种通用词会让几乎所有改动都“碰到”条目，判断就失去意义。
    """
    if len(tok) < 4 or tok in GENERIC:
        return False
    if "_" in tok.strip("_"):
        return True
    if re.search(r"[a-z][A-Z]", tok):
        return True
    if tok.isupper() and len(tok) >= 4 and any(c.isalpha() for c in tok):
        return True
    return tok[0].isupper() and len(tok) >= 6 and not tok.isupper()


def identifiers(body, limit=60):
    """正文反引号里的代码标识符（去掉路径、命令里的普通词），按出现顺序去重。"""
    out = []
    for span in CODE_SPAN.findall(body):
        if "/" in span and " " not in span:  # 纯路径：文件名由锚点管，不当标识符
            continue
        for tok in TOKEN.findall(span):
            if _distinctive(tok) and tok not in out:
                out.append(tok)
                if len(out) >= limit:
                    return out
    return out


def count_fingerprint(text, fingerprint):
    """fingerprint 在 text 里出现在几行（按去掉首尾空白后的子串匹配）。"""
    fp = fingerprint.strip()
    if not fp or text is None:
        return 0
    return sum(1 for line in text.splitlines() if fp in line)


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
