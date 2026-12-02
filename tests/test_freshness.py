import pytest
from conftest import make_kb, sh

from codecairn import freshness
from codecairn.errors import CairnError
from codecairn.model import Store, read_front
from codecairn.workspace import Workspace

NEW_STYLE = """\
---
title: handler 的坑
type: ref
kind: pitfall
status: verified
verified_at: 2026-01-01
anchors:
  - repo: svc
    paths: [app/handler.go]
    verified: {sha}  # 核过 handler
---
正文
"""

LEGACY = """\
---
title: 旧写法
type: sop
kind: op
status: verified
verified_at: 2026-01-01
code_paths:
  svc: [app/handler.go]
watch_paths:
  svc: [app/handler.go]
verified_commits:
  svc: {sha}  # 注释保留
---
正文
"""


def _ws(tmp_path, upstream, entries):
    root = make_kb(str(tmp_path / "kb"), {"svc": upstream.local}, entries)
    ws = Workspace(root)
    return ws, Store(ws)


@pytest.mark.parametrize("tmpl", [NEW_STYLE, LEGACY], ids=["anchors", "legacy"])
def test_fresh_then_changed_then_stamp(tmp_path, upstream, tmpl):
    sha = upstream.head()
    ws, store = _ws(tmp_path, upstream, {("demo", "e1"): tmpl.format(sha=sha)})
    e = store.find("e1")
    assert freshness.check_entry(ws, e).status == freshness.FRESH

    upstream.write("README.md", "unrelated\n")
    upstream.commit("readme only")
    assert freshness.check_entry(ws, e).status == freshness.FRESH  # 无关路径的提交不算

    upstream.write("app/handler.go", "package app\n// changed\n")
    new = upstream.commit("touch handler")
    res = freshness.check_entry(ws, e)
    assert res.status == freshness.CHANGED
    assert any("touch handler" in line for line in res.lines)
    assert any("git -C" in line and "diff" in line for line in res.lines)

    msgs = freshness.stamp(ws, e, today="2026-02-02")
    assert msgs == ["svc → " + new]
    _, _, meta = read_front(e.path)
    assert str(meta["verified_at"]) == "2026-02-02"
    text = open(e.path).read()
    assert new in text and ("注释保留" in text or "核过 handler" in text)
    assert freshness.check_entry(ws, store.find("e1")).status == freshness.FRESH


def test_unknown_cases(tmp_path, upstream):
    entries = {
        ("demo", "no-repo"): LEGACY.replace("svc", "ghost").format(sha="abc"),
        ("demo", "no-sha"): "---\ntitle: x\nwatch_paths:\n  svc: [app/handler.go]\n---\n",
        ("demo", "bad-sha"): LEGACY.format(sha="deadbeef0000"),
    }
    ws, store = _ws(tmp_path, upstream, entries)
    for eid, needle in [("no-repo", "仓库登记里没有"), ("no-sha", "没有 verified"), ("bad-sha", "找不到 commit")]:
        res = freshness.check_entry(ws, store.find(eid), do_fetch=False)
        assert res.status == freshness.UNKNOWN, eid
        assert needle in res.lines[0]


def test_check_all_writes_report(tmp_path, upstream):
    ws, store = _ws(tmp_path, upstream, {("demo", "e1"): NEW_STYLE.format(sha=upstream.head())})
    report, results = freshness.check_all(ws, store, do_fetch=True, prog="kb")
    assert report.startswith("kb 巡检")
    assert "FRESH 1" in report
    assert open(ws.state("last-check.txt")).read().strip() == report


def test_find_errors(tmp_path, upstream):
    ws, store = _ws(tmp_path, upstream, {("demo", "e1"): NEW_STYLE.format(sha="x")})
    with pytest.raises(CairnError, match="找不到条目 nope"):
        store.find("nope")
    sh(str(tmp_path), "mkdir", "-p", str(tmp_path / "kb/packs/other/references"))
    sh(str(tmp_path), "cp", store.find("e1").path, str(tmp_path / "kb/packs/other/references/e1.md"))
    with pytest.raises(CairnError, match="重复"):
        store.find("e1")
