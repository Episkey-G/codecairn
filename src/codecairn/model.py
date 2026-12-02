"""条目模型：一个条目 = 一篇带 YAML frontmatter 的 Markdown，外加若干“锚点”。

锚点（Anchor）把条目钉在某个仓库的代码上，回答三个问题：
  - paths：Agent 读写哪些文件时该想起这条知识（生成路径指针、按命令匹配、按 diff 出检查清单）；
  - watch：哪些文件一变，这条知识就可能过期（新鲜度检查）；
  - verified：上一次对照代码核实时，这个仓库在哪个提交。

磁盘上支持两种写法，读进来统一成 Anchor：
  新写法  anchors: [{repo, paths, watch, verified}]，watch 省略时等于 paths；
  旧写法  code_paths / watch_paths / verified_commits 三个按仓库分组的映射。
"""
import os
import re

from .errors import CairnError

FRONT = re.compile(r"^---\n(.*?)\n---\n", re.S)


class Claim:
    """一条说法和它在代码里的依据：file 里唯一的一行原文（fingerprint）。

    指纹按原文重新定位，不记行号：代码挪了位置照样找得到；那一行被改掉或出现不止一次，才说明说法可能不成立。
    """
    __slots__ = ("text", "file", "fingerprint")

    def __init__(self, text, file, fingerprint):
        self.text, self.file, self.fingerprint = text, file, fingerprint

    def __repr__(self):
        return "Claim(%r, %r, %r)" % (self.text, self.file, self.fingerprint)


class Anchor:
    __slots__ = ("repo", "paths", "watch", "verified", "claims")

    def __init__(self, repo, paths=None, watch=None, verified=None, claims=None):
        self.repo = repo
        self.paths = list(paths or [])
        self.watch = list(watch or [])
        self.verified = str(verified) if verified else None
        self.claims = list(claims or [])
        for c in self.claims:  # 说法依据的文件一定要盯着
            if c.file not in self.watch:
                self.watch.append(c.file)

    def __repr__(self):
        return "Anchor(%r, paths=%r, watch=%r, verified=%r, claims=%d)" % (
            self.repo, self.paths, self.watch, self.verified, len(self.claims))


def _as_list(v):
    if v is None:
        return []
    return [str(x) for x in (v if isinstance(v, list) else [v])]


def anchors_from_meta(meta):
    """把 frontmatter 里两种写法的锚点统一成 [Anchor]，顺序稳定（watch 的仓库在前，和旧实现一致）。"""
    out = []
    for a in meta.get("anchors") or []:
        if not isinstance(a, dict) or not a.get("repo"):
            continue
        paths = _as_list(a.get("paths"))
        watch = _as_list(a.get("watch")) if "watch" in a else list(paths)
        claims = [Claim(str(c.get("text", "")), str(c["file"]), str(c["fingerprint"]))
                  for c in a.get("claims") or [] if isinstance(c, dict) and c.get("file") and c.get("fingerprint")]
        out.append(Anchor(str(a["repo"]), paths, watch, a.get("verified"), claims))
    code = meta.get("code_paths") or {}
    watch = meta.get("watch_paths") or {}
    commits = meta.get("verified_commits") or {}
    order = list(watch) + [r for r in code if r not in watch] + [r for r in commits if r not in watch and r not in code]
    for repo in order:
        out.append(Anchor(str(repo), _as_list(code.get(repo)), _as_list(watch.get(repo)), commits.get(repo)))
    return out


class Entry:
    def __init__(self, entry_id, pack, path, meta):
        self.id = entry_id
        self.pack = pack
        self.path = path
        self.meta = meta
        self.anchors = anchors_from_meta(meta)

    def get(self, key, default=None):
        return self.meta.get(key, default)

    @property
    def title(self):
        return str(self.meta.get("title", self.id))

    @property
    def triggers(self):
        return _as_list(self.meta.get("triggers"))

    @property
    def symptoms(self):
        return _as_list(self.meta.get("symptoms"))

    def watched(self):
        """参与新鲜度检查的锚点：有 watch 路径的才算。"""
        return [a for a in self.anchors if a.watch]

    def body(self):
        from .sections import body_of

        with open(self.path, encoding="utf-8") as f:
            return body_of(f.read())

    def identifiers(self):
        """正文里提到的代码标识符：判断一次改动有没有碰到这条知识依据的代码。"""
        from .sections import identifiers

        return identifiers(self.body())


def read_front(path):
    """返回 (全文, frontmatter 的 match, 解析后的字典)。"""
    import yaml

    with open(path, encoding="utf-8") as f:
        text = f.read()
    m = FRONT.match(text)
    if not m:
        raise CairnError("%s 没有 frontmatter" % path)
    try:
        meta = yaml.safe_load(m.group(1)) or {}
    except yaml.YAMLError as e:
        raise CairnError("%s 的 frontmatter 不是合法 YAML：%s" % (path, e)) from None
    if not isinstance(meta, dict):
        raise CairnError("%s 的 frontmatter 顶层必须是映射" % path)
    return text, m, meta


class Store:
    """知识包目录：packs/<包>/SKILL.md 和 packs/<包>/<entries_dir>/<id>.md。"""

    def __init__(self, ws):
        self.ws = ws

    def pack_dirs(self, require_skill=True):
        d = self.ws.packs_dir
        if not os.path.isdir(d):
            return []
        names = sorted(n for n in os.listdir(d) if os.path.isdir(os.path.join(d, n)))
        if require_skill:
            names = [n for n in names if os.path.isfile(os.path.join(d, n, "SKILL.md"))]
        return names

    def entries_dir(self, pack):
        return os.path.join(self.ws.packs_dir, pack, self.ws.settings["entries_dir"])

    def entry_ids(self, pack):
        d = self.entries_dir(pack)
        return [f[:-3] for f in sorted(os.listdir(d)) if f.endswith(".md")] if os.path.isdir(d) else []

    def load(self, pack, entry_id):
        path = os.path.join(self.entries_dir(pack), entry_id + ".md")
        return Entry(entry_id, pack, path, read_front(path)[2])

    def entries(self, pack=None, require_skill=True):
        packs = [pack] if pack else self.pack_dirs(require_skill)
        return [self.load(p, i) for p in packs for i in self.entry_ids(p)]

    def find(self, entry_id):
        hits = [p for p in self.pack_dirs(require_skill=False)
                if os.path.isfile(os.path.join(self.entries_dir(p), entry_id + ".md"))]
        if not hits:
            raise CairnError("找不到条目 %s（应在 %s/*/%s/%s.md）" % (
                entry_id, self.ws.settings["packs_dir"], self.ws.settings["entries_dir"], entry_id))
        if len(hits) > 1:
            raise CairnError("条目 id 重复：" + ", ".join(
                os.path.join(self.entries_dir(p), entry_id + ".md") for p in hits))
        return self.load(hits[0], entry_id)
