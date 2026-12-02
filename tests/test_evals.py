from conftest import make_kb

from codecairn import evals, index
from codecairn.model import Store
from codecairn.workspace import Workspace

ENTRY = "---\ntitle: 产品改名\ntriggers: [产品改名]\n---\n"
EVALS = """# 测试题

| # | 类型 | 问题 | 期望 |
|---|---|---|---|
| 1 | 正例 | 把产品 Foo 改名为 Bar 怎么做 | 读 rename |
| 2 | 负例 | 写一个 LRU 缓存 | 不触发 |
| 3 | 正例 | 随便问问 | 回答要有礼貌 |

| 日期 | AI | 1 |
|---|---|---|
| 2026 | x | ✅ |
"""


def test_parse_and_run(tmp_path):
    root = make_kb(str(tmp_path / "kb"), {}, {("demo", "rename"): ENTRY})
    with open(root + "/packs/demo/evals.md", "w") as f:
        f.write(EVALS)
    rows = evals.parse(root + "/packs/demo/evals.md")
    assert [r[0] for r in rows] == ["1", "2", "3"]
    ws = Workspace(root)
    store = Store(ws)
    index.write_route(store)
    out = []
    assert evals.run(ws, store, out=out.append) == 0
    assert "通过 2，失败 0，跳过 1" in out[-1]
    assert any("触发词≈产品改名" in o or "rename(" in o for o in out)
