from codecairn import match
from codecairn.model import anchors_from_meta

ENTRIES = [
    {"id": "rename", "title": "产品改名", "triggers": ["产品改名", "rename product"], "symptoms": [], "code_paths": []},
    {"id": "err150", "title": "错误码 150 排查", "triggers": ["RetCode 150"],
     "symptoms": ["接口返回 RetCode 150，后端断开连接"], "code_paths": []},
    {"id": "iam", "title": "IAM 鉴权", "triggers": ["iam"], "symptoms": [], "code_paths": [
        {"repo": "gw", "base": "gateway", "path": "pkg/handler/auth.go"},
        {"repo": "gw", "base": "gateway", "path": "pkg/handler/shared.go"}]},
    {"id": "other", "title": "共用文件", "triggers": [], "symptoms": [], "code_paths": [
        {"repo": "gw", "base": "gateway", "path": "pkg/handler/shared.go"}]},
]


def test_bigrams_mixed_text():
    bi = match.bigrams("网关 RetCode 150 怎么查")
    assert {"网关", "retcode", "150"} <= bi
    assert "怎么" not in bi  # 停用词


def test_trigger_word_boundary():
    assert not match.find_text(ENTRIES, "diam 是什么")
    hits = match.find_text(ENTRIES, "iam 鉴权失败")
    assert hits and hits[0][1]["id"] == "iam"


def test_symptom_and_number():
    hits = match.find_text(ENTRIES, "接口报 150，后端断开了连接")
    assert hits[0][1]["id"] == "err150"
    assert any("数字150" in w for w in hits[0][2])


def test_fragment_trigger():
    hits = match.find_text(ENTRIES, "我想把这个产品的名字改名一下")
    assert hits == [] or hits[0][1]["id"] == "rename"
    hits = match.find_text(ENTRIES, "帮我做一次产品改名")
    assert hits[0][1]["id"] == "rename"


def test_paths_in_command():
    hits = match.find_paths_in_text(ENTRIES, "git -C gateway show origin/main:pkg/handler/auth.go")
    assert [(e["id"], p) for e, p in hits] == [("iam", "gw:pkg/handler/auth.go")]
    # 共用文件不提示；仓库名不在命令和 cwd 里也不提示（路径不够长）
    assert match.find_paths_in_text(ENTRIES, "cat gateway/pkg/handler/shared.go") == []
    assert match.find_paths_in_text(ENTRIES, "cat pkg/handler/auth.go") == []
    assert match.find_paths_in_text(ENTRIES, "cat pkg/handler/auth.go", cwd="/src/gateway")


def test_anchor_normalization():
    legacy = {"code_paths": {"a": ["x.go"], "b": ["y.go"]}, "watch_paths": {"b": ["y.go", "z.go"]},
              "verified_commits": {"b": "123", "c": "456"}}
    got = [(a.repo, a.paths, a.watch, a.verified) for a in anchors_from_meta(legacy)]
    assert got == [("b", ["y.go"], ["y.go", "z.go"], "123"), ("a", ["x.go"], [], None), ("c", [], [], "456")]
    new = {"anchors": [{"repo": "a", "paths": ["x.go"], "verified": "1"}, {"repo": "b", "paths": ["y"], "watch": []}]}
    got = [(a.repo, a.paths, a.watch, a.verified) for a in anchors_from_meta(new)]
    assert got == [("a", ["x.go"], ["x.go"], "1"), ("b", ["y"], [], None)]
