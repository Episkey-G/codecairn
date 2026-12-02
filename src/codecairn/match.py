"""不调模型的匹配：给一段文本（用户提问、工具命令）找出可能相关的条目。

只依赖标准库，hook 的热路径直接用。数据来自 index 生成的路由表（route.json）。
打分是可解释的加权匹配：
  - triggers：短语原样出现在文本里，越长越可信；多个命中按 0.6 的幂次递减相加；
  - symptoms：症状描述的字符二元组被文本覆盖的比例，以及其中的数字（错误码、HTTP 码）是否出现；
  - title：标题二元组的覆盖比例（权重低）。
中文按字二元组切分，英文和数字按词，所以中英混写的提问也能匹配。
"""
import re

CJK = re.compile(r"[一-鿿]")
ASCII_TOKEN = re.compile(r"[a-z0-9][a-z0-9_.:\-/]*[a-z0-9]|[a-z0-9]")
STOP_BIGRAMS = set(
    "一下 什么 怎么 这个 那个 看看 是否 是不 不是 为什 么会 可以 帮我 一个 我们 你们 他们 现在 还是 已经 如果 因为 所以 "
    "然后 这里 那里 哪些 这些 有没 没有 需要 问题 一些 看一 查一 下这".split())
STOP_TOKENS = {"the", "a", "an", "of", "to", "and", "or", "is", "in", "on", "for", "http", "https", "com", "www", "md",
               "how", "what", "why", "do", "does", "can", "this", "that", "it", "with", "my", "we", "be", "are"}


def norm(text):
    text = (text or "").lower()
    return text.replace("（", "(").replace("）", ")").replace("：", ":").replace("，", ",")


def bigrams(text):
    """中文按字二元组，英文和数字按词；去掉高频虚词。"""
    text = norm(text)
    out, run = set(), []
    for ch in text:
        if CJK.match(ch):
            run.append(ch)
            continue
        if len(run) >= 2:
            out.update(a + b for a, b in zip(run, run[1:]))
        elif len(run) == 1:
            out.add(run[0])
        run = []
    if len(run) >= 2:
        out.update(a + b for a, b in zip(run, run[1:]))
    out -= STOP_BIGRAMS
    out.update(t for t in ASCII_TOKEN.findall(text) if t not in STOP_TOKENS and len(t) >= 2)
    return out


def numbers(text):
    return set(re.findall(r"(?<![\d.])\d{3,}(?![\d.])", text or ""))


SPLIT_WINDOW = 16  # 拆开的触发词，两半之间最多隔多少字符


def _eff_len(s):
    """中文一个字按 2 算：7 个汉字的短语比 7 个字母具体得多。"""
    return sum(2 if CJK.match(ch) else 1 for ch in s)


def _split_hit(tn, text):
    """中文触发词被拆开写：前一半和后一半按顺序出现，中间隔得不远（“产品 Foo Bar 改名”≈“产品改名”）。"""
    if len(tn) < 4 or not CJK.match(tn[0]) or " " in tn:
        return False
    a, b = tn[: len(tn) // 2], tn[len(tn) // 2:]
    i = text.find(a)
    while i != -1:
        j = text.find(b, i + len(a))
        if j != -1 and j - (i + len(a)) <= SPLIT_WINDOW:
            return True
        i = text.find(a, i + 1)
    return False


def score_entry(e, text, text_bi, text_nums):
    """e 是路由表里的一条（dict）。返回 (分数, 依据列表)。text 需已 norm。"""
    score, why, tw, covered = 0.0, [], [], set()
    for t in e.get("triggers") or []:
        tn = norm(t).strip()
        if len(tn) < 2:
            continue
        if re.fullmatch(r"[a-z0-9_\-]+", tn):  # 纯英文短词按词边界匹配，避免 iam 命中 diam
            hit = re.search(r"(?<![a-z0-9_])" + re.escape(tn) + r"(?![a-z0-9_])", text) is not None
        else:
            hit = tn in text
        w = 1.5 + min(_eff_len(tn), 12) / 4.0
        tb = bigrams(tn)
        if hit:
            tw.append(w)
            why.append("触发词:" + t)
        elif len(tb) >= 2 and tb <= text_bi:  # 片段都在也算（“新增一个 internal backend” 命中 “新增 backend”），打八折
            tw.append(w * 0.8)
            why.append("触发词~" + t)
        elif _split_hit(tn, text):  # 前后两半按顺序出现，打七折
            tw.append(w * 0.7)
            why.append("触发词≈" + t)
            tb = bigrams(tn[: len(tn) // 2]) | bigrams(tn[len(tn) // 2:])
        else:
            continue
        covered |= tb & text_bi
    score += sum(w * 0.6 ** i for i, w in enumerate(sorted(tw, reverse=True)))
    # 短提问：命中的触发词覆盖了提问的一大半，说明问的就是这件事（“网关日志怎么查”）
    if covered and text_bi:
        qcov = len(covered) / len(text_bi)
        if qcov >= 0.5:
            score += 3.0 * qcov
            why.append("覆盖提问%.0f%%" % (qcov * 100))
    best_sym, sym_why = 0.0, ""
    for s in e.get("symptoms") or []:
        sb = bigrams(s)
        if len(sb) < 3:
            continue
        cov = len(sb & text_bi) / len(sb)
        nums = numbers(s) & text_nums
        val = (6.0 * cov if cov >= 0.45 else 0.0) + (3.0 if nums else 0.0)
        if val > best_sym:
            best_sym = val
            sym_why = "现象:%s(覆盖%.0f%%%s)" % (s[:30], cov * 100, "，数字" + "/".join(sorted(nums)) if nums else "")
    if best_sym:
        score += best_sym
        why.append(sym_why)
    tb = bigrams(e.get("title", ""))
    if tb:
        cov = len(tb & text_bi) / len(tb)
        if cov >= 0.3:
            score += 3.0 * cov
            why.append("标题覆盖%.0f%%" % (cov * 100))
    return score, why


def find_text(entries, text, top_k=3, min_score=4.0, rel_to_top=0.5):
    """返回 [(分数, 条目, 依据)]，按分数降序；只保留不低于第一名 rel_to_top 倍的。"""
    text_n = norm(text)
    text_bi, text_nums = bigrams(text), numbers(text)
    scored = []
    for e in entries:
        s, why = score_entry(e, text_n, text_bi, text_nums)
        if s >= min_score:
            scored.append((s, e, why))
    scored.sort(key=lambda x: -x[0])
    if scored:
        top = scored[0][0]
        scored = [x for x in scored if x[0] >= top * rel_to_top]
    return scored[:top_k]


_GLOB_CACHE = {}


def glob_to_regex(pattern):
    """`**` 跨目录，`*` 不跨目录，`?` 单个字符。结果缓存。"""
    rx = _GLOB_CACHE.get(pattern)
    if rx is None:
        out, i = [], 0
        while i < len(pattern):
            c = pattern[i]
            if pattern.startswith("**/", i):
                out.append("(?:.*/)?")
                i += 3
                continue
            if pattern.startswith("**", i):
                out.append(".*")
                i += 2
                continue
            out.append({"*": "[^/]*", "?": "[^/]"}.get(c, re.escape(c)))
            i += 1
        rx = _GLOB_CACHE[pattern] = re.compile("".join(out) + r"\Z")
    return rx


def relative_in_repo(path, repo_local, base):
    """绝对路径 → 仓库内相对路径。先按登记的本地路径，再按“/<仓库目录名>/”认 worktree 里的同名仓库。"""
    if repo_local:
        prefix = repo_local.rstrip("/") + "/"
        if path.startswith(prefix):
            return path[len(prefix):]
    marker = "/" + base + "/"
    if base and marker in path:
        return path.rsplit(marker, 1)[1]
    return None


def find_files(entries, files, repos):
    """工具直接涉及的文件落在某条目锚点的 paths 里。repos: {仓库名: 本地路径}。

    和文本匹配一样：多条条目共用同一个模式时不提示；每条条目最多命中一次。
    """
    owners = {}
    for e in entries:
        for cp in e.get("code_paths") or []:
            owners.setdefault((cp["base"], cp["path"]), set()).add(e["id"])
    hits = []
    for e in entries:
        for cp in e.get("code_paths") or []:
            if len(owners[(cp["base"], cp["path"])]) > 1:
                continue
            rx = glob_to_regex(cp["path"])
            hit = None
            for f in files:
                rel = relative_in_repo(f, repos.get(cp["repo"]), cp["base"])
                if rel is not None and rx.match(rel):
                    hit = rel
                    break
            if hit:
                hits.append((e, cp["repo"] + ":" + hit))
                break
    return hits


def find_paths_in_text(entries, text, cwd=""):
    """命令文本里出现了条目锚点覆盖的文件。

    仓库目录名出现在命令或 cwd 里才算，30 字符以上的长路径可以单独算；
    多条条目共用的文件（如 handler.go）指向不明，不提示。每条条目最多命中一次。
    """
    owners = {}
    for e in entries:
        for cp in e.get("code_paths") or []:
            owners.setdefault((cp["base"], cp["path"]), set()).add(e["id"])
    hits = []
    for e in entries:
        for cp in e.get("code_paths") or []:
            path, base = cp["path"], cp["base"]
            if path not in text or len(owners[(base, path)]) > 1:
                continue
            if base in text or base in cwd or len(path) >= 30:
                hits.append((e, cp["repo"] + ":" + path))
                break
    return hits
