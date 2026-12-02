"""沉淀：把新会话和新的自动记忆里“该进知识包的事实”抽成候选卡，交给人核实。从不改知识包本身。

两步，都用便宜模型（默认 `claude -p --model haiku`，精简系统提示、不给工具、不留会话记录）：
  1. 抽取：每个来源（一条自动记忆，或一个会话的文字部分）→ 至多 5 条候选事实，带证据和目标条目；
  2. 对照：每条候选和目标条目全文比对 → 已覆盖（丢弃）/ 新信息 / 与条目冲突。
结果写到 <inbox>/candidates/<日期>-<来源>.md（不进 git），成本记到 state/distill-log.jsonl。
"""
import datetime
import glob
import json
import os
import re
import shutil
import subprocess
import time

from . import inbox, match
from .index import load_route
from .notify import notify

SECRET_PATTERNS = [
    (re.compile(r"(?i)(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|口令|密码)"
                r"(\s*[:=：]\s*|\"\s*:\s*\")([^\s\"',;]+)"), r"\1\2<已打码>"),
    (re.compile(r"eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}"), "<jwt已打码>"),
    (re.compile(r"(?<![A-Za-z0-9])(?=[A-Za-z0-9]*[A-Z])(?=[A-Za-z0-9]*[a-z])(?=[A-Za-z0-9]*\d)[A-Za-z0-9]{24,}"
                r"(?![A-Za-z0-9])"), "<疑似密钥已打码>"),
    (re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----", re.S), "<私钥已打码>"),
]

EXTRACT_RULES = """只抽“以后排障、开发或操作还会用到、能被代码/配置/命令验证”的事实：机制、配置位置、字段含义、命令用法、坑和不变量、改动步骤、现状数据。
不要抽：一次性的任务进度、个人偏好、对话礼节、人名和联系方式、任何口令/密钥/token、纯猜测。
每条事实一句话（≤120 字），写清主体；evidence 填能核实它的依据（仓库:路径、commit、命令、表名、页面），原文没有就留空；target 从给定条目清单里选最相关的 id，都不合适就填 new。最多 5 条，没有就返回空数组。只输出 JSON。"""

EXTRACT_SCHEMA = {"type": "object", "properties": {"items": {"type": "array", "items": {"type": "object", "properties": {
    "claim": {"type": "string"}, "evidence": {"type": "string"}, "target": {"type": "string"},
    "confidence": {"type": "string", "enum": ["high", "medium", "low"]}},
    "required": ["claim", "evidence", "target", "confidence"]}}}, "required": ["items"]}

JUDGE_SYS = """你在比对一条候选事实和知识库里的一篇条目。判断：
- covered：条目已经写了同样的意思（措辞不同也算）；
- new：条目没写，是补充；
- conflict：条目里有与它矛盾的说法（在 note 里引用条目原句，≤80 字）。
只输出 JSON。"""

JUDGE_SCHEMA = {"type": "object", "properties": {"verdict": {"type": "string", "enum": ["covered", "new", "conflict"]},
                                                  "note": {"type": "string"}}, "required": ["verdict", "note"]}


def redact(text):
    for pat, rep in SECRET_PATTERNS:
        text = pat.sub(rep, text)
    return text


def claude_bin():
    found = shutil.which("claude")
    if found:
        return found
    cands = sorted(glob.glob(os.path.expanduser("~/.nvm/versions/node/*/bin/claude")))
    return cands[-1] if cands else None


def scope_text(ws, store):
    cfg = ws.settings["distill"]
    if cfg.get("scope"):
        return cfg["scope"].strip()
    parts = []
    for pack in store.pack_dirs():
        try:
            from .model import read_front
            desc = read_front(os.path.join(ws.packs_dir, pack, "SKILL.md"))[2].get("description", "")
        except Exception:  # noqa: BLE001
            desc = ""
        parts.append("- %s：%s" % (pack, str(desc)[:300]))
    return "知识库收这些领域的事实：\n" + "\n".join(parts)


class Distiller:
    def __init__(self, ws, store, asker=None):
        self.ws, self.store = ws, store
        self.cfg = ws.settings["distill"]
        self.extract_sys = "你是团队知识库的候选事实抽取器。" + scope_text(ws, store) + "\n" + EXTRACT_RULES
        self.ask = asker or self._ask_claude
        self.memory_dir = os.path.join(ws.inbox_dir, "memory")

    # ---- 模型调用（可替换，测试里注入假的） ----
    def _ask_claude(self, system, prompt, schema):
        """返回 (structured_output 或 None, 花费美元)。"""
        cmd = [claude_bin(), "-p", "--model", self.cfg["model"], "--tools", "", "--system-prompt", system,
               "--no-session-persistence", "--setting-sources", "", "--json-schema", json.dumps(schema),
               "--output-format", "json", "--max-budget-usd", str(self.cfg["budget_per_call"])]
        env = dict(os.environ, CODECAIRN_DISTILL="1", KB_DISTILL="1")
        try:
            r = subprocess.run(cmd, input=prompt, capture_output=True, text=True, timeout=180, env=env, cwd=self.ws.root)
            d = json.loads(r.stdout)
        except (subprocess.TimeoutExpired, ValueError, OSError):
            return None, 0.0
        return d.get("structured_output"), float(d.get("total_cost_usd") or 0)

    # ---- 状态 ----
    def load_state(self):
        try:
            with open(self.ws.state("distill-state.json")) as f:
                return json.load(f)
        except (OSError, ValueError):
            return {"memory": {}, "sessions": {}}

    def save_state(self, state):
        os.makedirs(self.ws.state_dir, exist_ok=True)
        with open(self.ws.state("distill-state.json"), "w") as f:
            json.dump(state, f, ensure_ascii=False)

    # ---- 来源 ----
    def memory_sources(self, state, since):
        out, limit = [], self.cfg["max_source_chars"]
        for f in sorted(glob.glob(os.path.join(self.memory_dir, "*", "*.md"))):
            if os.path.basename(f) == "MEMORY.md":
                continue
            mt = os.path.getmtime(f)
            if datetime.date.fromtimestamp(mt).isoformat() < since or state["memory"].get(f) == mt:
                continue
            with open(f, encoding="utf-8", errors="ignore") as fh:
                text = fh.read()
            m = re.search(r"^\s*type:\s*(\w+)", text, re.M)
            if m and m.group(1) in ("feedback", "user"):  # 偏好和纠正留在记忆里
                continue
            out.append({"kind": "memory", "key": f, "mtime": mt,
                        "label": "记忆 " + os.path.relpath(f, self.memory_dir), "text": text[:limit]})
        return out

    def session_sources(self, state, since):
        markers = self.cfg["project_markers"]
        latest = {}
        try:
            with open(self.ws.state("capture.jsonl"), encoding="utf-8") as f:
                for line in f:
                    try:
                        c = json.loads(line)
                    except ValueError:
                        continue
                    if c["time"][:10] >= since and (not markers or any(m in c.get("cwd", "") for m in markers)):
                        latest[c["session_id"]] = c
        except OSError:
            return []
        out = []
        for sid, c in latest.items():
            tp = c["transcript_path"]
            if not os.path.isfile(tp):
                continue
            mt = os.path.getmtime(tp)
            if state["sessions"].get(sid) == mt:
                continue
            text = transcript_text(tp, self.cfg["max_source_chars"])
            if len(text) < 800:
                continue
            out.append({"kind": "session", "key": sid, "mtime": mt,
                        "label": "会话 %s（%s）" % (sid[:8], os.path.basename(c["cwd"])), "text": text})
        return out

    # ---- 处理 ----
    def entry_text(self, route, eid):
        for e in route["entries"]:
            if e["id"] == eid:
                p = os.path.join(self.store.entries_dir(e["pack"]), eid + ".md")
                try:
                    with open(p, encoding="utf-8") as f:
                        return f.read()[:16000]
                except OSError:
                    return ""
        return ""

    def process(self, src, route, existing):
        cost = 0.0
        catalog = "\n".join("- %s：%s" % (e["id"], e["title"]) for e in route["entries"])
        out, cst = self.ask(self.extract_sys, "条目清单：\n%s\n\n来源：%s\n----\n%s" % (catalog, src["label"], redact(src["text"])),
                            EXTRACT_SCHEMA)
        cost += cst
        items = (out or {}).get("items") or []
        ids = {e["id"] for e in route["entries"]}
        kept = []
        for it in items[:5]:
            claim = redact(it.get("claim", "")).strip()
            if not claim or any(similar(claim, c) >= 0.6 for c in existing + [k["claim"] for k in kept]):
                continue
            target = it.get("target") if it.get("target") in ids else None
            if not target:
                hits = match.find_text(route["entries"], claim, min_score=3)
                target = hits[0][1]["id"] if hits else "new"
            verdict, note = "new", ""
            if target != "new":
                j, cst = self.ask(JUDGE_SYS, "条目 %s 全文：\n%s\n----\n候选事实：%s" % (target, self.entry_text(route, target), claim),
                                  JUDGE_SCHEMA)
                cost += cst
                if j:
                    verdict, note = j.get("verdict", "new"), j.get("note", "")
            if verdict == "covered":
                continue
            kept.append(dict(claim=claim, evidence=redact(it.get("evidence", "")), target=target,
                             confidence=it.get("confidence", "low"), verdict=verdict, note=redact(note)))
        return kept, cost

    def write_card(self, src, items):
        d = inbox.cards_dir(self.ws)
        os.makedirs(d, exist_ok=True)
        slug = re.sub(r"[^A-Za-z0-9_-]+", "-", os.path.basename(src["key"]).replace(".md", ""))[:40].strip("-")
        path = os.path.join(d, "%s-%s-%s.md" % (datetime.date.today().isoformat(), src["kind"], slug))
        lines = ["---", "status: pending", "source: %s" % src["label"], "source_key: %s" % src["key"],
                 "created: %s" % datetime.datetime.now().isoformat(timespec="seconds"),
                 "targets: [%s]" % ", ".join(sorted({i["target"] for i in items})), "---", "",
                 "# 候选：%s" % src["label"], "",
                 "由 codecairn distill（%s）抽取，未核实。周整理时逐条对照代码核实，再改条目或丢弃。" % self.cfg["model"], ""]
        for i in items:
            tag = {"conflict": "⚠ 与条目冲突", "new": "补充"}[i["verdict"]]
            lines += ["- **结论**：%s" % i["claim"],
                      "  - 目标：`%s`（%s，置信度 %s）%s" % (i["target"], tag, i["confidence"], "：" + i["note"] if i["note"] else ""),
                      "  - 证据：%s" % (i["evidence"] or "（无，需补）")]
        with open(path, "w", encoding="utf-8") as f:
            f.write("\n".join(lines) + "\n")
        return path

    def existing_claims(self):
        claims, d = [], inbox.cards_dir(self.ws)
        for f in glob.glob(os.path.join(d, "*.md")) + glob.glob(os.path.join(d, "done", "*.md")):  # 已归档的也算，避免重复抽
            with open(f, encoding="utf-8") as fh:
                claims += re.findall(r"^- \*\*结论\*\*：(.+)$", fh.read(), re.M)
        return claims

    def run(self, since=None, limit=None, dry_run=False, do_notify=False, out=print, prog="codecairn"):
        since = since or (datetime.date.today() - datetime.timedelta(days=self.cfg["since_days"])).isoformat()
        limit = limit or self.cfg["limit"]
        state = self.load_state()
        route = load_route(self.ws)
        sources = (self.memory_sources(state, since) + self.session_sources(state, since))[:limit]
        if dry_run:
            for s in sources:
                out("%s %d" % (s["label"], len(s["text"])))
            out("共 %d 个来源" % len(sources))
            return 0
        existing = self.existing_claims()
        total, cards = 0.0, 0
        for s in sources:
            items, cost = self.process(s, route, existing)
            total += cost
            if items:
                p = self.write_card(s, items)
                cards += 1
                existing += [i["claim"] for i in items]
                out("%s → %d 条 → %s" % (s["label"], len(items), os.path.relpath(p, self.ws.root)))
            state["memory" if s["kind"] == "memory" else "sessions"][s["key"]] = s["mtime"]
            self.save_state(state)
            with open(self.ws.state("distill-log.jsonl"), "a", encoding="utf-8") as f:
                f.write(json.dumps({"time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "source": s["label"],
                                    "items": len(items), "cost_usd": round(cost, 5)}, ensure_ascii=False) + "\n")
        out("处理 %d 个来源，生成 %d 张候选卡，花费 $%.4f" % (len(sources), cards, total))
        if do_notify and cards:
            notify("%s 沉淀" % prog, "新增 %d 张候选卡，周整理时处理（%s inbox）" % (cards, prog))
        return cards


def similar(a, b):
    x, y = match.bigrams(a), match.bigrams(b)
    return len(x & y) / max(1, len(x | y))


def transcript_text(path, limit):
    """只取用户和助手的文字，加上工具调用的一行摘要；不取工具输出。取末尾 limit 个字符。"""
    parts = []
    with open(path, encoding="utf-8", errors="ignore") as f:
        for line in f:
            try:
                x = json.loads(line)
            except ValueError:
                continue
            if x.get("isMeta") or x.get("isCompactSummary"):
                continue
            msg = x.get("message") or {}
            content = msg.get("content")
            if x.get("type") == "user":
                if isinstance(content, str) and not content.lstrip().startswith("<"):
                    parts.append("【用户】" + content[:1500])
                elif isinstance(content, list):
                    for c in content:
                        if isinstance(c, dict) and c.get("type") == "text" and not c.get("text", "").lstrip().startswith("<"):
                            parts.append("【用户】" + c["text"][:1500])
            elif x.get("type") == "assistant" and isinstance(content, list):
                for c in content:
                    if not isinstance(c, dict):
                        continue
                    if c.get("type") == "text" and c.get("text", "").strip():
                        parts.append("【助手】" + c["text"][:2000])
                    elif c.get("type") == "tool_use":
                        inp = c.get("input") or {}
                        brief = inp.get("command") or inp.get("file_path") or inp.get("pattern") or ""
                        if brief:
                            parts.append("【工具 %s】%s" % (c.get("name"), str(brief)[:160]))
    return "\n".join(parts)[-limit:]
