"""Agent 适配层：把各家 hook 的输入统一成 Event，把结果输出成各家要的格式。

新增一个 Agent 只需要实现 parse / emit 两个函数（和可选的 install），核心逻辑不变。
"""


class Event:
    """一次 hook 调用，统一后的样子。

    kind: prompt | tool | stop | instructions
    text: 用来做文本匹配的内容（提问原文，或 Bash 命令、Grep 参数）
    files: 这次工具调用直接涉及的文件路径（Read/Edit/Write 的 file_path，Glob/Grep 的 path）
    """

    def __init__(self, kind, session_id="", cwd="", text="", tool="", files=None, raw=None):
        self.kind = kind
        self.session_id = session_id or ""
        self.cwd = cwd or ""
        self.text = text or ""
        self.tool = tool or ""
        self.files = list(files or [])
        self.raw = raw or {}


def get(name):
    if name in ("claude", "claude-code", "claude_code"):
        from . import claude_code
        return claude_code
    raise ValueError("unknown agent adapter: %s" % name)
