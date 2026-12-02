"""旧实现里被误判成 FRESH 的几种情况，以及新增的 GONE。"""
import os

from conftest import make_kb, sh

from codecairn import freshness
from codecairn.model import Store
from codecairn.workspace import Workspace

ENTRY = """\
---
title: t
verified_commits:
  svc: {sha}
watch_paths:
  svc: [{path}]
---
"""


def _check(tmp_path, repo_path, sha, path="app/handler.go"):
    root = make_kb(str(tmp_path / "kb"), {"svc": repo_path}, {("demo", "e"): ENTRY.format(sha=sha, path=path)})
    ws = Workspace(root)
    return freshness.check_entry(ws, Store(ws).find("e"), do_fetch=False)


def test_repo_without_remote_uses_local_head(tmp_path):
    repo = str(tmp_path / "local")
    os.makedirs(os.path.join(repo, "app"))
    sh(repo, "git", "init", "-q", "-b", "master")
    open(os.path.join(repo, "app/handler.go"), "w").write("x\n")
    sh(repo, "git", "add", "-A")
    sh(repo, "git", "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "-m", "init")
    sha = sh(repo, "git", "rev-parse", "--short=12", "HEAD")
    res = _check(tmp_path, repo, sha)
    assert res.status == freshness.FRESH
    assert "没有远端，对照本地 HEAD" in res.lines[0]


def test_shallow_clone_is_unknown(tmp_path, upstream):
    sha = upstream.head()
    upstream.write("app/handler.go", "y\n")
    upstream.commit("second")
    shallow = str(tmp_path / "shallow")
    sh(str(tmp_path), "git", "clone", "-q", "--depth", "1", "file://" + upstream.origin, shallow)
    res = _check(tmp_path, shallow, sha)
    assert res.status == freshness.UNKNOWN
    assert "浅克隆" in res.lines[0]


def test_deleted_file_is_gone(tmp_path, upstream):
    sha = upstream.head()
    sh(upstream.origin, "git", "rm", "-q", "app/handler.go")
    upstream.commit("drop handler")
    sh(upstream.local, "git", "fetch", "-q")
    res = _check(tmp_path, upstream.local, sha)
    assert res.status == freshness.GONE


def test_renamed_file_is_changed_with_new_path(tmp_path, upstream):
    sha = upstream.head()
    sh(upstream.origin, "git", "mv", "app/handler.go", "app/handlers.go")
    upstream.commit("rename")
    sh(upstream.local, "git", "fetch", "-q")
    res = _check(tmp_path, upstream.local, sha)
    assert res.status == freshness.CHANGED
    assert any("app/handler.go → app/handlers.go" in line for line in res.lines)


def test_freshness_json_written(tmp_path, upstream):
    root = make_kb(str(tmp_path / "kb"), {"svc": upstream.local},
                   {("demo", "e"): ENTRY.format(sha=upstream.head(), path="app/handler.go")})
    ws = Workspace(root)
    freshness.check_all(ws, Store(ws), do_fetch=False)
    st = freshness.load_status(ws)["entries"]["e"]
    assert st["status"] == "FRESH" and st["anchors"][0]["repo"] == "svc"


def test_remote_without_default_branch_is_unknown(tmp_path, upstream):
    sha = upstream.head()
    # 有远端，但远端引用都删掉了：解析不出主分支，不能猜
    sh(upstream.local, "git", "update-ref", "-d", "refs/remotes/origin/HEAD")
    for ref in sh(upstream.local, "git", "for-each-ref", "--format=%(refname)", "refs/remotes").split():
        sh(upstream.local, "git", "update-ref", "-d", ref)
    res = _check(tmp_path, upstream.local, sha)
    assert res.status == freshness.UNKNOWN
    assert "解析不出远端主分支" in res.lines[0]
