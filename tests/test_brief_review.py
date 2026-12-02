import os

from conftest import make_kb, sh

from codecairn import brief, sections
from codecairn.model import Store
from codecairn.workspace import Workspace

PITFALL = """\
---
title: handler 改动的坑
type: ref
kind: pitfall
status: verified
verified_at: 2026-01-01
anchors:
  - repo: svc
    paths: [app/handler.go]
    verified: {sha}
---
> **速览**：handler 里的顺序不能动。

## 不变量

- **签名校验必须在鉴权之前**：调换会放过未签名请求
- 错误码 150 只能由下游断连产生
  - 子项不算顶层要点
"""

RECIPE = """\
---
title: 新增一个 handler
type: sop
kind: change
status: verified
verified_at: 2026-01-01
anchors:
  - repo: svc
    paths: [app/**]
    watch: [app/router.go]
    verified: {sha}
---
## 步骤
1. 写 handler
## 常用写法和坑
- 路由表要同步改 `router.go`
"""


def test_sections_points_and_summary():
    body = sections.body_of(PITFALL.format(sha="x"))
    assert sections.summary(body) == "handler 里的顺序不能动。"
    pts = [p for _, p in sections.points(body)]
    assert pts == ["签名校验必须在鉴权之前", "错误码 150 只能由下游断连产生"]
    pts = [p for _, p in sections.points(sections.body_of(RECIPE.format(sha="x")))]
    assert pts == ["路由表要同步改 router.go"]


def test_pattern_hits_dirs_and_files():
    assert brief.pattern_hits("app/**", "app/x/y.go", False)
    assert not brief.pattern_hits("app/*.go", "app/x/y.go", False)
    assert brief.pattern_hits("app/handler.go", "app", True)         # 目录包含锚点
    assert brief.pattern_hits("app/**", "app/sub", True)             # 锚点覆盖目录
    assert not brief.pattern_hits("lib/x.go", "app", True)
    assert brief.pattern_hits("app/handler.go", "", True)            # 整个仓库


def _kb(tmp_path, upstream):
    sha = upstream.head()
    root = make_kb(str(tmp_path / "kb"), {"svc": upstream.local},
                   {("demo", "pit"): PITFALL.format(sha=sha), ("demo", "recipe"): RECIPE.format(sha=sha)})
    ws = Workspace(root)
    return ws, Store(ws)


def test_brief_by_file_dir_and_repo_syntax(tmp_path, upstream):
    ws, store = _kb(tmp_path, upstream)
    out = brief.brief(ws, store, [os.path.join(upstream.local, "app/handler.go")])
    assert out.index("## 怎么改") < out.index("## 坑和不变量")
    assert "签名校验必须在鉴权之前" in out and "子项" not in out
    assert "recipe" in out and "pit" in out
    out = brief.brief(ws, store, ["svc:README.md"])
    assert "还没有锚定到这里的条目" in out
    out = brief.brief(ws, store, ["app"], cwd=upstream.local)
    assert "pit" in out


def test_review_checklist_and_uncovered(tmp_path, upstream):
    ws, store = _kb(tmp_path, upstream)
    with open(os.path.join(upstream.local, "app/router.go"), "w") as f:
        f.write("package app\n")
    with open(os.path.join(upstream.local, "notes.txt"), "w") as f:
        f.write("x\n")
    out = brief.review(ws, store, cwd=upstream.local)
    assert "改了 2 个文件" in out
    assert "- [ ] 路由表要同步改 router.go" in out
    assert "pit" not in out.split("## 改完后要复核")[0].split("## 怎么改")[0]  # handler.go 没改，不该列 pit
    assert "recipe：复核正文" in out                                         # 改到了 recipe 盯的 router.go
    assert "notes.txt" in out.split("没有知识覆盖")[1]


def test_review_no_changes(tmp_path, upstream):
    ws, store = _kb(tmp_path, upstream)
    sh(upstream.local, "git", "status")
    assert "没有改动" in brief.review(ws, store, cwd=upstream.local)
