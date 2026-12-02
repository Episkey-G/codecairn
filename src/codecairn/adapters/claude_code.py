"""Claude Code 适配：hook 输入输出格式，以及 install 时生成的文件。

hook 输入是 stdin 上的一段 JSON；要往模型上下文里加内容时，输出
{"hookSpecificOutput": {"hookEventName": ..., "additionalContext": ...}}。
"""
import json

from . import Event

EVENT_NAMES = {"prompt": "UserPromptSubmit", "tool": "PostToolUse"}
FILE_TOOLS = ("Read", "Edit", "Write", "MultiEdit", "NotebookEdit")


def parse(kind, data):
    sid, cwd = data.get("session_id", ""), data.get("cwd", "")
    if kind == "prompt":
        return Event("prompt", sid, cwd, text=(data.get("prompt") or "")[:4000], raw=data)
    if kind == "tool":
        tool = data.get("tool_name", "")
        inp = data.get("tool_input") or {}
        if tool == "Bash":
            return Event("tool", sid, cwd, text=inp.get("command") or "", tool=tool, raw=data)
        if tool == "Grep":
            text = " ".join(str(inp.get(k) or "") for k in ("path", "glob", "pattern"))
            return Event("tool", sid, cwd, text=text, tool=tool, files=[inp["path"]] if inp.get("path") else [], raw=data)
        if tool == "Glob":
            return Event("tool", sid, cwd, text=str(inp.get("pattern") or ""), tool=tool,
                         files=[inp["path"]] if inp.get("path") else [], raw=data)
        if tool in FILE_TOOLS:
            fp = inp.get("file_path") or inp.get("notebook_path") or ""
            return Event("tool", sid, cwd, tool=tool, files=[fp] if fp else [], raw=data)
        return Event("tool", sid, cwd, tool=tool, raw=data)
    if kind == "stop":
        return Event("stop", sid, cwd, raw=data)
    if kind == "instructions":
        return Event("instructions", sid, cwd, raw=data)
    raise ValueError("unknown hook kind: %s" % kind)


def emit(kind, context):
    return json.dumps({"hookSpecificOutput": {"hookEventName": EVENT_NAMES[kind], "additionalContext": context}},
                      ensure_ascii=False)


def hooks_config(command):
    """给 settings.json 用的 hooks 片段。command 是调用 codecairn 的命令前缀。"""
    def h(sub, **kw):
        d = {"type": "command", "command": "%s hook %s" % (command, sub), "timeout": 5}
        d.update(kw)
        return [{"hooks": [d]}]

    return {"hooks": {
        "UserPromptSubmit": h("prompt"),
        "PostToolUse": [{"matcher": "Bash|Grep|Glob|Read|Edit|Write|MultiEdit",
                         "hooks": [{"type": "command", "command": "%s hook tool" % command, "timeout": 5}]}],
        "Stop": h("stop", **{"async": True, "timeout": 10}),
        "InstructionsLoaded": h("instructions"),
    }}
