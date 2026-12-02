"""使用统计：各会话对知识包的使用和沉淀（读 Claude Code 与 Codex 的会话记录）。

只输出统计；逐会话明细写到 state/usage-sessions.json（含每个会话首条提问的前 60 字，不进 git）。
"""
import collections
import datetime
import glob
import json
import os
import re

WRITE_BASH = r"sed -i|>\s*\S|tee |git commit|\bcp\b|\bmv\b|\b(?:kb|codecairn) (?:stamp|index)|python3? .*<<"


class Scanner:
    def __init__(self, ws, store):
        self.ws = ws
        cfg = ws.settings["report"]
        home = os.path.expanduser("~")
        self.home = home
        packs = store.pack_dirs()
        alt = "|".join(re.escape(p) for p in packs) or "(?!)"
        ed = re.escape(ws.settings["entries_dir"])
        self.packs = set(packs)
        self.ref = re.compile(r"(?:packs|skills)/(%s)/%s/([a-z0-9-]+)\.md" % (alt, ed))
        self.skillmd = re.compile(r"(packs|skills)/(%s)/SKILL\.md" % alt)
        self.slash = re.compile(r"<command-name>/?(%s)</command-name>" % alt)
        root = ws.root
        tilde = "~" + root[len(home):] if root.startswith(home + os.sep) else None
        forms = [re.escape(root)] + ([re.escape(tilde)] if tilde else [])
        self.kbw = re.compile("(%s)(/|\\b)" % "|".join(forms))
        self.kb_edit = re.compile("(%s)[^\\s'\"]*(packs|%s|README|docs)" % (
            "|".join(forms), re.escape(ws.settings["repos_file"])))
        mem = re.escape(os.path.basename(ws.inbox_dir)) + "/memory/"
        self.memp = re.compile(mem + r"|/\.claude/projects/[^/]+/memory/")
        self.write_bash = re.compile(WRITE_BASH, re.S)
        rel = cfg.get("relevance") or ""
        if not rel:
            trig = sorted({t for e in store.entries() for t in e.triggers if len(t) >= 3}, key=len, reverse=True)
            rel = "|".join(re.escape(t) for t in trig) or "(?!)"
        self.rel = re.compile(rel, re.I)
        self.skip = re.compile("|".join(re.escape(s) for s in cfg.get("skip_dirs") or []) or "(?!)")
        self.projects = cfg.get("projects") or ws.settings["distill"]["project_markers"]
        self.skill_dirs = [d.rstrip("/") + "/" for d in ws.skill_dirs()]

    def new_sess(self, tool, sid, path):
        return dict(tool=tool, sid=sid, path=path, cwd="", start="", first="", relevant=False,
                    skill=set(), refs=collections.Counter(), kb_write=set(), mem_write=set(), tools=0)

    def scan_input(self, s, name, inp):
        s["tools"] += 1
        blob = json.dumps(inp, ensure_ascii=False)
        for m in self.ref.finditer(blob):
            s["refs"][m.group(1) + "/" + m.group(2)] += 1
        for m in self.skillmd.finditer(blob):
            s["skill"].add(m.group(2) + "(读SKILL.md)")
        if name == "Skill" and isinstance(inp, dict) and inp.get("skill") in self.packs:
            s["skill"].add(inp["skill"])
        fp = inp.get("file_path", "") if isinstance(inp, dict) else ""
        if fp and os.path.isabs(fp):
            fp = os.path.realpath(fp)  # 知识库搬过家、旧路径留了软链时，历史记录也能对上
        if name in ("Write", "Edit", "MultiEdit", "NotebookEdit"):
            in_kb = fp.startswith(self.ws.root + os.sep) or any(fp.startswith(d + p + "/") for d in self.skill_dirs
                                                                 for p in self.packs)
            if in_kb and not self.memp.search(fp):
                s["kb_write"].add(os.path.relpath(fp, self.ws.root) if fp.startswith(self.ws.root) else fp)
            if self.memp.search(fp):
                s["mem_write"].add(os.path.basename(os.path.dirname(fp)) + "/" + os.path.basename(fp))
        cmd = inp.get("command", "") if isinstance(inp, dict) else (inp if isinstance(inp, str) else "")
        if name not in ("Write", "Edit", "MultiEdit") and cmd and self.kbw.search(cmd) and self.write_bash.search(cmd):
            if self.kb_edit.search(cmd) and re.search(r"sed -i|git commit|\b(?:kb|codecairn) stamp|> *[~/]\S*|cp |mv |<<", cmd):
                s["kb_write"].add("bash:" + ("commit" if "git commit" in cmd else "edit"))
        if cmd and self.memp.search(cmd) and re.search(r">|tee|cp |mv |cat <<", cmd):
            s["mem_write"].add("bash")

    def scan_claude(self, path, sid):
        s = self.new_sess("claude", sid, path)
        files = [path] + glob.glob(os.path.join(path[:-6], "subagents", "*.jsonl"))
        for i, f in enumerate(files):
            with open(f, errors="ignore") as fh:
                for line in fh:
                    try:
                        d = json.loads(line)
                    except ValueError:
                        continue
                    if i == 0:
                        if not s["cwd"] and d.get("cwd"):
                            s["cwd"] = d["cwd"]
                        if not s["start"] and d.get("timestamp"):
                            s["start"] = d["timestamp"][:16]
                    msg = d.get("message") or {}
                    if d.get("type") == "user" and i == 0 and not d.get("isMeta"):
                        t = text_of(msg.get("content"))
                        if t and not t.startswith("<") and "tool_use_id" not in line:
                            if not s["first"]:
                                s["first"] = t.strip().replace("\n", " ")[:60]
                            if self.rel.search(t):
                                s["relevant"] = True
                        cm = self.slash.search(t or "")
                        if cm:
                            s["skill"].add(cm.group(1) + "(斜杠)")
                    if d.get("type") == "assistant":
                        for c in msg.get("content") or []:
                            if isinstance(c, dict) and c.get("type") == "tool_use":
                                self.scan_input(s, c.get("name"), c.get("input") or {})
        return s

    def scan_codex(self, path):
        s = self.new_sess("codex", os.path.basename(path)[:40], path)
        with open(path, errors="ignore") as fh:
            for line in fh:
                try:
                    d = json.loads(line)
                except ValueError:
                    continue
                p = d.get("payload") if isinstance(d.get("payload"), dict) else {}
                if not s["start"] and d.get("timestamp"):
                    s["start"] = d["timestamp"][:16]
                if d.get("type") == "session_meta" and p.get("cwd"):
                    s["cwd"] = p["cwd"]
                if d.get("type") == "world_state":
                    st = p.get("state", {}) or {}
                    dirx = (st.get("agents_md") or {}).get("directory") or st.get("cwd")
                    if dirx and not s["cwd"]:
                        s["cwd"] = dirx
                if d.get("type") == "turn_context" and p.get("cwd") and not s["cwd"]:
                    s["cwd"] = p["cwd"]
                pt = p.get("type")
                if pt == "message" and p.get("role") == "user":
                    t = "\n".join(c.get("text", "") for c in p.get("content", []) if isinstance(c, dict))
                    if t and not t.lstrip().startswith("<"):
                        if not s["first"]:
                            s["first"] = t.strip().replace("\n", " ")[:60]
                        if self.rel.search(t):
                            s["relevant"] = True
                if pt in ("custom_tool_call", "function_call", "local_shell_call"):
                    inp = p.get("input") or p.get("arguments") or p.get("action") or ""
                    if isinstance(inp, str):
                        try:
                            inp2 = json.loads(inp)
                        except ValueError:
                            inp2 = {"command": inp}
                    else:
                        inp2 = inp
                    if isinstance(inp2, dict) and isinstance(inp2.get("command"), list):
                        inp2["command"] = " ".join(inp2["command"])
                    self.scan_input(s, p.get("name") or "shell", inp2 if isinstance(inp2, dict) else {"command": str(inp2)})
        return s


def text_of(content):
    if isinstance(content, str):
        return content
    return "\n".join(c.get("text", "") for c in content or [] if isinstance(c, dict) and c.get("type") == "text")


def _recent(path, since):
    return datetime.date.fromtimestamp(os.path.getmtime(path)).isoformat() >= since


def run(ws, store, since=None, out=print):
    since = since or (datetime.date.today() - datetime.timedelta(days=7)).isoformat()
    sc = Scanner(ws, store)
    me = os.environ.get("CLAUDE_SESSION_ID", "")
    sessions = []
    for proj in glob.glob(os.path.join(sc.home, ".claude", "projects", "*")):
        if sc.skip.search(proj):
            continue
        for f in glob.glob(proj + "/*.jsonl"):
            if not _recent(f, since):
                continue
            sid = os.path.basename(f)[:-6]
            if sid == me:
                continue
            s = sc.scan_claude(f, sid)
            if s["start"] and s["start"][:10] >= since:
                sessions.append(s)
    for f in glob.glob(os.path.join(sc.home, ".codex", "sessions", "*", "*", "*", "*.jsonl")):
        if not _recent(f, since):
            continue
        s = sc.scan_codex(f)
        if s["start"] and s["start"][:10] >= since:
            sessions.append(s)

    prefix = "/rules/" + ws.settings["rules"]["prefix"]
    ptr = collections.defaultdict(set)
    try:
        with open(ws.state("instructions-loaded.jsonl"), encoding="utf-8") as fh:
            for line in fh:
                try:
                    d = json.loads(line)
                except ValueError:
                    continue
                fp = d.get("file_path") or ""
                if prefix in fp:
                    name = os.path.basename(fp)[len(ws.settings["rules"]["prefix"]):-3]
                    ptr[d["session_id"]].add(name + ("" if d.get("load_reason") == "session_start" else "*"))
    except OSError:
        pass
    for s in sessions:
        s["ptr"] = ptr.get(s["sid"], set())

    os.makedirs(ws.state_dir, exist_ok=True)
    with open(ws.state("usage-sessions.json"), "w", encoding="utf-8") as f:
        json.dump([dict(s, skill=sorted(s["skill"]), refs=dict(s["refs"]), kb_write=sorted(s["kb_write"]),
                        mem_write=sorted(s["mem_write"]), ptr=sorted(s["ptr"])) for s in sessions],
                  f, ensure_ascii=False, indent=1)
    rel = [s for s in sessions if not sc.projects or any(p in s["cwd"] for p in sc.projects)]
    out("自 %s 起：相关项目 %d 个会话" % (since, len(rel)))
    out("  触发 skill %d，读了条目 %d，写回知识包 %d，写自动记忆 %d" % (
        sum(1 for s in rel if s["skill"]), sum(1 for s in rel if s["refs"]),
        sum(1 for s in rel if s["kb_write"]), sum(1 for s in rel if s["mem_write"])))
    out("  相关但没用包：%d" % sum(1 for s in rel if s["relevant"] and not s["skill"] and not s["refs"]))
    hits = []
    try:
        with open(ws.state("route-log.jsonl"), encoding="utf-8") as fh:
            for line in fh:
                try:
                    h = json.loads(line)
                except ValueError:
                    continue
                if h.get("time", "")[:10] >= since:
                    hits.append(h)
    except OSError:
        pass
    by_sid = {s["sid"]: s for s in rel}
    inj = [h for h in hits if h.get("ids") and h.get("session_id") in by_sid]
    used = sum(1 for h in inj if set(h["ids"]) & {k.split("/")[1] for k in by_sid[h["session_id"]]["refs"]})
    out("  路由 hook 提示 %d 次（提问 %d，工具 %d），之后读了被点名条目的 %d 次" % (
        len(inj), sum(1 for h in inj if h["event"] == "prompt"), sum(1 for h in inj if h["event"] == "tool"), used))
    return sessions
