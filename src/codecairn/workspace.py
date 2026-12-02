"""工作区：一个知识库根目录，以及它的配置、仓库登记和本地状态目录。

找根目录的顺序：显式传入 → 环境变量 CODECAIRN_ROOT → 从当前目录往上找 codecairn.yml
→ 用户配置 ~/.config/codecairn/config.yml 里的 root。hook 运行时的当前目录是用户的项目，
所以 hook 一般靠环境变量或用户配置定位知识库。
"""
import copy
import os

from .errors import CairnError

CONFIG_NAME = "codecairn.yml"
ENV_ROOT = "CODECAIRN_ROOT"

DEFAULTS = {
    "packs_dir": "packs",
    "entries_dir": "references",
    "repos_file": "repos.conf",
    "repos": {},
    "state_dir": ".state",
    "inbox_dir": "_inbox",
    # 各 Agent 读取 skill 的目录；install 把每个包链接进去
    "skill_dirs": ["~/.claude/skills", "~/.agents/skills"],
    "rules": {"prefix": "cairn-"},
    # 直接 stamp 和 confirm 要求在终端里由人执行；Agent 只能 stamp --propose
    "stamp": {"require_tty": True},
    "route": {"min_score": 4.0, "rel_to_top": 0.5, "top_k": 3, "hint_limit": 900},
    "distill": {
        # 只处理 cwd 含这些片段的会话；空表示全部捕获到的会话
        "project_markers": [],
        # 抽取时告诉模型“这个知识库收什么”；空则用各包 SKILL.md 的 description 拼出来
        "scope": "",
        "model": "haiku",
        "budget_per_call": "0.2",
        "since_days": 3,
        "limit": 30,
        "max_source_chars": 9000,
    },
    "report": {
        # 判断“会话和知识库相关”的项目路径片段；空则沿用 distill.project_markers
        "projects": [],
        # 判断“提问和知识库相关”的正则；空则用全部条目的 triggers 拼出来
        "relevance": "",
        "skip_dirs": ["private-var", "private-tmp"],
    },
}


def _merge(base, over):
    out = copy.deepcopy(base)
    for k, v in (over or {}).items():
        if isinstance(v, dict) and isinstance(out.get(k), dict):
            out[k] = _merge(out[k], v)
        else:
            out[k] = v
    return out


def _load_yaml(path):
    import yaml  # 延迟导入：hook 的快路径不一定需要

    with open(path, encoding="utf-8") as f:
        data = yaml.safe_load(f) or {}
    if not isinstance(data, dict):
        raise CairnError("%s 的顶层必须是映射" % path)
    return data


def user_config_path():
    base = os.environ.get("XDG_CONFIG_HOME") or os.path.expanduser("~/.config")
    return os.path.join(base, "codecairn", "config.yml")


def discover_root(explicit=None, cwd=None):
    if explicit:
        return os.path.realpath(os.path.expanduser(explicit))
    env = os.environ.get(ENV_ROOT)
    if env:
        return os.path.realpath(os.path.expanduser(env))
    d = os.path.realpath(cwd or os.getcwd())
    while True:
        if os.path.isfile(os.path.join(d, CONFIG_NAME)):
            return d
        parent = os.path.dirname(d)
        if parent == d:
            break
        d = parent
    ucfg = user_config_path()
    if os.path.isfile(ucfg):
        root = _load_yaml(ucfg).get("root")
        if root:
            return os.path.realpath(os.path.expanduser(str(root)))
    raise CairnError("找不到知识库：设置 %s、在知识库目录里运行，或在 %s 里写 root" % (ENV_ROOT, ucfg))


def parse_repos_file(path):
    """`名字 = 路径`，# 后是注释；名字以 @ 开头的是项目根目录（install 在那里生成路径指针）。"""
    repos, projects = {}, {}
    with open(path, encoding="utf-8") as f:
        for line in f:
            line = line.split("#", 1)[0].strip()
            if not line or "=" not in line:
                continue
            name, _, p = line.partition("=")
            name, p = name.strip(), os.path.expanduser(p.strip())
            if name.startswith("@"):
                projects[name[1:]] = p
            else:
                repos[name] = p
    return repos, projects


class Workspace:
    def __init__(self, root, settings=None):
        self.root = root
        cfg = os.path.join(root, CONFIG_NAME)
        loaded = _load_yaml(cfg) if settings is None and os.path.isfile(cfg) else (settings or {})
        self.settings = _merge(DEFAULTS, loaded)
        self.repos, self.projects = {}, {}
        rf = os.path.join(root, self.settings["repos_file"])
        if os.path.isfile(rf):
            self.repos, self.projects = parse_repos_file(rf)
        for name, p in (self.settings.get("repos") or {}).items():
            target = self.projects if name.startswith("@") else self.repos
            target[name.lstrip("@")] = os.path.expanduser(str(p))

    @classmethod
    def open(cls, explicit=None, cwd=None):
        return cls(discover_root(explicit, cwd))

    # ---- 路径 ----
    def path(self, *parts):
        return os.path.join(self.root, *parts)

    @property
    def packs_dir(self):
        return self.path(self.settings["packs_dir"])

    @property
    def state_dir(self):
        return self.path(self.settings["state_dir"])

    def state(self, *parts):
        return os.path.join(self.state_dir, *parts)

    @property
    def inbox_dir(self):
        return self.path(self.settings["inbox_dir"])

    def skill_dirs(self):
        return [os.path.expanduser(d) for d in self.settings["skill_dirs"]]

    def display(self, path):
        """给人看的路径：家目录下的写成 ~/…"""
        home = os.path.expanduser("~")
        return "~" + path[len(home):] if path.startswith(home + os.sep) else path
