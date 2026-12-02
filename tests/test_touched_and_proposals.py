"""说法指纹、标识符判断（TOUCHED）、两步核实。"""
import json
import os

import pytest
from conftest import make_kb

from codecairn import cli, freshness, proposals, sections
from codecairn.errors import CairnError
from codecairn.model import Claim, Store
from codecairn.workspace import Workspace

HANDLER = "package app\n\nfunc VerifySignature(req Request) error {\n\treturn nil\n}\n\nfunc Other() {}\n"

IDENT_ENTRY = """\
---
title: 签名
verified_commits:
  svc: {sha}
watch_paths:
  svc: [app/handler.go]
---
> **速览**：`VerifySignature` 必须在鉴权之前。
"""

CLAIM_ENTRY = """\
---
title: 签名
anchors:
  - repo: svc
    paths: [app/handler.go]
    verified: {sha}
    claims:
      - text: 签名校验函数存在
        file: app/handler.go
        fingerprint: "func VerifySignature(req Request) error"
---
正文
"""


def _setup(tmp_path, upstream, tmpl):
    upstream.write("app/handler.go", HANDLER)
    sha = upstream.commit("handler")
    from conftest import sh
    sh(upstream.local, "git", "fetch", "-q")
    root = make_kb(str(tmp_path / "kb"), {"svc": upstream.local}, {("demo", "e"): tmpl.format(sha=sha)})
    ws = Workspace(root)
    return ws, Store(ws)


def _push(upstream, text, msg):
    from conftest import sh
    upstream.write("app/handler.go", text)
    upstream.commit(msg)
    sh(upstream.local, "git", "fetch", "-q")


def test_identifiers_filter():
    body = "看 `checkList`、`removeExtraParam(cond)`、`AUTH_CENTER_MODE`、`status`、`name`、`controllers/api.js`、`ListCheck`"
    assert sections.identifiers(body) == ["checkList", "removeExtraParam", "AUTH_CENTER_MODE", "ListCheck"]


def test_judge_rules():
    c = Claim("说法", "a.go", "func A")
    assert freshness.judge([(c, 1)], [], None)[0] == freshness.TOUCHED
    st, why = freshness.judge([(c, 0)], [], None)
    assert st == freshness.CHANGED and "找不到" in why[0]
    assert "不再唯一" in freshness.judge([(c, 2)], [], None)[1][0]
    assert freshness.judge([], ["VerifySignature"], "x := 1")[0] == freshness.TOUCHED
    assert freshness.judge([], ["VerifySignature"], "VerifySignature(x)")[0] == freshness.CHANGED
    assert freshness.judge([], ["Verify"], "VerifySignature(x)")[0] == freshness.TOUCHED  # 按词边界
    assert freshness.judge([], [], "anything")[0] == freshness.CHANGED                      # 没有依据可判断


def test_identifier_based_touched_then_changed(tmp_path, upstream):
    ws, store = _setup(tmp_path, upstream, IDENT_ENTRY)
    _push(upstream, HANDLER + "\nfunc Unrelated() {}\n", "unrelated")
    res = freshness.check_entry(ws, store.find("e"), do_fetch=False)
    assert res.status == freshness.TOUCHED
    assert any("没有碰到条目提到的 1 个标识符" in line for line in res.lines)
    _push(upstream, HANDLER.replace("return nil", "return check()"), "touch VerifySignature body")
    res = freshness.check_entry(ws, store.find("e"), do_fetch=False)
    assert res.status == freshness.CHANGED and any("VerifySignature" in line for line in res.lines)


def test_claim_based_touched_changed_and_stamp_refusal(tmp_path, upstream):
    ws, store = _setup(tmp_path, upstream, CLAIM_ENTRY)
    _push(upstream, HANDLER.replace("return nil", "return check()"), "body change keeps signature")
    assert freshness.check_entry(ws, store.find("e"), do_fetch=False).status == freshness.TOUCHED
    _push(upstream, HANDLER.replace("VerifySignature(req Request)", "VerifySignature(ctx Ctx, req Request)"), "sig")
    res = freshness.check_entry(ws, store.find("e"), do_fetch=False)
    assert res.status == freshness.CHANGED and any("签名校验函数存在" in line for line in res.lines)
    with pytest.raises(CairnError, match="指纹对不上"):
        freshness.stamp(ws, store.find("e"))


def test_check_all_counts_touched_without_notifying(tmp_path, upstream, monkeypatch):
    ws, store = _setup(tmp_path, upstream, IDENT_ENTRY)
    _push(upstream, HANDLER + "\n// x\n", "comment")
    sent = []
    monkeypatch.setattr(freshness, "notify", lambda *a: sent.append(a))
    report, _ = freshness.check_all(ws, store, do_fetch=False, do_notify=True)
    assert "TOUCHED 1" in report and sent == []


def test_propose_confirm_flow(tmp_path, upstream, monkeypatch):
    ws, store = _setup(tmp_path, upstream, IDENT_ENTRY)
    _push(upstream, HANDLER + "\n// x\n", "comment")
    monkeypatch.setenv("CLAUDE_SESSION_ID", "sess-1234567890")
    msg = proposals.propose(ws, store, "e", note="只加了注释")
    assert "codecairn confirm e" in msg
    assert [p["id"] for p in proposals.pending(ws)] == ["e"]
    with pytest.raises(CairnError, match="终端"):
        proposals.confirm(ws, store, isatty=False, out=lambda *_: None)
    out = []
    assert proposals.confirm(ws, store, ask=lambda _: "n", isatty=True, out=out.append) == 0
    assert proposals.pending(ws) and any("只加了注释" in o for o in out)
    assert proposals.confirm(ws, store, ask=lambda _: "y", isatty=True, today="2026-12-03", out=out.append) == 1
    text = open(store.find("e").path).read()
    assert "verified_by: agent-proposed+human" in text and "verified_at: 2026-12-03" in text
    assert proposals.pending(ws) == []
    assert freshness.check_entry(ws, store.find("e"), do_fetch=False).status == freshness.FRESH
    log = [json.loads(line) for line in open(ws.state("stamp-log.jsonl"))]
    assert log[0]["id"] == "e" and log[0]["by"] == "agent-proposed+human"


def test_confirm_rejects_entry_edited_after_proposal(tmp_path, upstream):
    ws, store = _setup(tmp_path, upstream, IDENT_ENTRY)
    proposals.propose(ws, store, "e")
    with open(store.find("e").path, "a") as f:
        f.write("\n提议之后偷偷改的\n")
    out = []
    assert proposals.confirm(ws, store, ask=lambda _: "y", isatty=True, out=out.append) == 0
    assert any("被改过" in o for o in out) and proposals.pending(ws)


def test_cli_direct_stamp_needs_tty_and_fingerprint_helper(tmp_path, upstream, capsys):
    ws, _ = _setup(tmp_path, upstream, IDENT_ENTRY)
    assert cli.main(["--root", ws.root, "stamp", "e"]) == 2   # pytest 的 stdin 不是终端
    assert "propose" in capsys.readouterr().err
    with open(os.path.join(ws.root, "codecairn.yml"), "w") as f:
        f.write("stamp:\n  require_tty: false\n")
    assert cli.main(["--root", ws.root, "stamp", "e"]) == 0
    capsys.readouterr()
    assert cli.main(["--root", ws.root, "fingerprint", "svc:app/handler.go", "func VerifySignature"]) == 0
    assert "fingerprint:" in capsys.readouterr().out
    assert cli.main(["--root", ws.root, "fingerprint", "svc:app/handler.go", "func "]) == 2


def test_review_uses_claims_and_identifiers(tmp_path, upstream):
    from codecairn import brief
    ws, store = _setup(tmp_path, upstream, CLAIM_ENTRY)
    p = os.path.join(upstream.local, "app/handler.go")
    with open(p, "w") as f:
        f.write(HANDLER.replace("return nil", "return check()"))
    out = brief.review(ws, store, cwd=upstream.local)
    assert "没改到依据的条目（大概不受影响）：e" in out
    with open(p, "w") as f:
        f.write(HANDLER.replace("VerifySignature", "Verify"))
    out = brief.review(ws, store, cwd=upstream.local)
    assert "改到了它们依据的代码" in out and "签名校验函数存在" in out


def test_review_strict_exit_code(tmp_path, upstream, capsys):
    ws, store = _setup(tmp_path, upstream, CLAIM_ENTRY)
    p = os.path.join(upstream.local, "app/handler.go")
    with open(p, "w") as f:
        f.write(HANDLER.replace("return nil", "return check()"))  # 依据还在
    assert cli.main(["--root", ws.root, "review", "--repo", "svc", "--strict"]) == 0
    with open(p, "w") as f:
        f.write(HANDLER.replace("VerifySignature", "Verify"))      # 依据被改掉
    assert cli.main(["--root", ws.root, "review", "--repo", "svc", "--strict"]) == 3
    assert "--strict" in capsys.readouterr().err
