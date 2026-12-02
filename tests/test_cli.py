import json

from conftest import make_kb

from codecairn import cli


def test_root_set_and_show(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("XDG_CONFIG_HOME", str(tmp_path / "cfg"))
    monkeypatch.delenv("CODECAIRN_ROOT", raising=False)
    monkeypatch.chdir(tmp_path)
    kb = make_kb(str(tmp_path / "kb"), {}, {})
    assert cli.main(["root", str(tmp_path / "nope")]) == 2
    assert cli.main(["root", kb]) == 0
    capsys.readouterr()
    assert cli.main(["root"]) == 0
    assert capsys.readouterr().out.strip() == kb


def test_hooks_print_uses_given_command(capsys):
    assert cli.main(["hooks", "--print", "--command", "/opt/bin/codecairn"]) == 0
    cfg = json.loads(capsys.readouterr().out)["hooks"]
    assert cfg["UserPromptSubmit"][0]["hooks"][0]["command"] == "/opt/bin/codecairn hook prompt"


def test_unknown_entry_exit_code(tmp_path, capsys):
    kb = make_kb(str(tmp_path / "kb"), {}, {})
    assert cli.main(["--root", kb, "check", "nope", "--no-fetch"]) == 2
    assert "找不到条目 nope" in capsys.readouterr().err
