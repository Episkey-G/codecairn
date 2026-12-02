"""codecairn 命令行。

  check <id> [--no-fetch]            这条知识锚定的代码核实后有没有变：FRESH / CHANGED / GONE / UNKNOWN
  check --all [--no-fetch] [--notify]
                                     检查全部条目（每个仓库只 fetch 一次），结果写到 state/last-check.txt 和 freshness.json
  stamp <id> --propose --note "…"    复核完条目后提议核实（Agent 用这个）：记下要刷到的提交和复核结论
  confirm [id…]                      人在终端里逐条看提议后确认，才写进条目（verified_by 记为 agent-proposed+human）
  stamp <id>                         人直接核实：把 verified 刷新到各仓库远端主分支的当前提交（要求在终端里执行）
  fingerprint 仓库:路径 "<原文>"       检查一段原文能不能当说法指纹（在远端主分支的文件里是否唯一），并给出写法
  index                              从条目 frontmatter 重新生成各包 SKILL.md 的索引和路由表
  install                            index + 把包链接进各 Agent 的 skill 目录 + 生成按路径触发的兜底规则
  find "<问题或现象>"                 不调模型，匹配可能相关的条目（前 3 条，附打分依据）
  brief <路径…>                      动手改这块代码前：相关的改动配方、坑和不变量、链路，以及新鲜度
                                     （路径可以是文件、目录、多仓库的项目根，或 仓库名:相对路径）
  review [--repo 名] [--base 引用] [--strict]
                                     提交前：当前改动碰到的条目，不变量列成检查清单；哪些条目改完要复核；
                                     --strict 时有条目的依据被改到就以退出码 3 结束
  eval [包…]                         离线路由回放：用各包 evals.md 的题检查不调模型的匹配；有失败时退出码 1
  inbox [done <文件…>]               列出待处理的候选卡；done 归档处理完的卡
  distill [--since D] [--limit N] [--dry-run] [--notify]
                                     从新会话和自动记忆里抽候选事实（便宜模型），生成候选卡
  report [起始日期]                   各会话对知识包的使用和沉淀统计
  hook <prompt|tool|stop|instructions> [--agent claude]
                                     给 Agent 的 hook 调用：从 stdin 读事件，往 stdout 写要注入的内容
  hooks --print [--command CMD]      打印 Claude Code settings.json 的 hooks 片段（命令默认用绝对路径）
  root [路径]                         显示当前用哪个知识库；带路径时设为默认（hook 在项目目录里运行，靠它找到知识库）

全局：--root <知识库目录>（也可用环境变量 CODECAIRN_ROOT）。
退出码：0 正常（不论新鲜度结果），2 用法或数据错误。
"""
import argparse
import json
import os
import sys

from . import __version__
from .errors import CairnError


def _prog():
    return os.environ.get("CODECAIRN_PROG") or os.path.basename(sys.argv[0]) or "codecairn"


def _open(args):
    from .model import Store
    from .workspace import Workspace

    ws = Workspace.open(args.root)
    return ws, Store(ws)


def cmd_check(args):
    from . import freshness

    ws, store = _open(args)
    if args.all or args.id == "--all":
        report, _ = freshness.check_all(ws, store, do_fetch=not args.no_fetch, do_notify=args.notify, prog=_prog())
        print(report)
        return 0
    if not args.id:
        print(__doc__)
        return 0
    res = freshness.check_entry(ws, store.find(args.id), do_fetch=not args.no_fetch)
    freshness.save_status(ws, [res])
    print(freshness.format_one(res))
    return 0


def cmd_stamp(args):
    from . import freshness, proposals

    ws, store = _open(args)
    if args.propose:
        print(proposals.propose(ws, store, args.id, args.note or ""))
        return 0
    proposals.require_human(ws, "直接 stamp")
    for line in freshness.stamp(ws, store.find(args.id), verified_by="human"):
        print(line)
    return 0


def cmd_confirm(args):
    from . import proposals

    ws, store = _open(args)
    proposals.confirm(ws, store, ids=args.ids or None)
    return 0


def cmd_fingerprint(args):
    from . import sections, vcs

    ws, _ = _open(args)
    repo, _, path = args.target.partition(":")
    local = ws.repos.get(repo)
    if not path or not local:
        raise CairnError("写成 仓库名:相对路径（仓库名要在仓库登记里）")
    ref = vcs.default_branch(local) or "HEAD"
    text = vcs.file_at(local, ref, path)
    if text is None:
        raise CairnError("%s 上没有 %s" % (ref, path))
    fp = args.text.strip()
    hits = [(i, line) for i, line in enumerate(text.splitlines(), 1) if fp in line]
    print("%s:%s @ %s：`%s` 出现在 %d 行" % (repo, path, ref, fp, len(hits)))
    for i, line in hits[:10]:
        print("  %d: %s" % (i, line.strip()[:160]))
    if len(hits) == 1:
        print("\n可以写进条目（anchors 里 repo: %s 那一项）：\n    claims:\n      - text: <这行代码支撑的说法>\n"
              "        file: %s\n        fingerprint: %s" % (repo, path, json.dumps(fp, ensure_ascii=False)))
    else:
        print("\n指纹要在文件里唯一：%s" % ("换一段更长、更特别的原文" if hits else "原文对不上，从文件里复制一段"))
    return 0 if len(hits) == 1 and sections.count_fingerprint(text, fp) == 1 else 2


def cmd_index(args):
    from . import index

    ws, store = _open(args)
    for pack, n in index.write_indexes(store):
        print("index %s：%d 条" % (pack, n))
    index.write_route(store)
    return 0


def cmd_install(args):
    from . import install

    ws, store = _open(args)
    for line in install.install(ws, store):
        print(line)
    return 0


def cmd_find(args):
    from . import index, match

    ws, store = _open(args)
    text = " ".join(args.text)
    if not os.path.isfile(ws.state("route.json")):
        index.write_route(store)
    cfg = ws.settings["route"]
    hits = match.find_text(index.load_route(ws).get("entries", []), text, top_k=cfg["top_k"],
                           min_score=cfg["min_score"], rel_to_top=cfg["rel_to_top"])
    if not hits:
        print("没有匹配的条目（零模型匹配，阈值 %.0f）。可以直接读 SKILL.md 的目录。" % cfg["min_score"])
        return 0
    for s, e, why in hits:
        path = os.path.join(store.entries_dir(e["pack"]), e["id"] + ".md")
        print("%.1f  %s/%s  %s\n     %s\n     依据：%s" % (s, e["pack"], e["id"], e["title"], ws.display(path), "；".join(why)))
    return 0


def cmd_inbox(args):
    from . import inbox, proposals

    ws, _ = _open(args)
    if args.rest and args.rest[0] == "done":
        for line in inbox.archive(ws, args.rest[1:]):
            print(line)
    else:
        print(inbox.format_pending(ws, _prog()))
        props = proposals.pending(ws)
        if props:
            print("\n待确认的核实提议 %d 条（`%s confirm` 逐条确认）：%s" % (
                len(props), _prog(), "、".join(p["id"] for p in props)))
    return 0


def cmd_distill(args):
    from . import distill

    ws, store = _open(args)
    if not args.dry_run and not distill.claude_bin():
        raise CairnError("distill：找不到 claude 命令")
    distill.Distiller(ws, store).run(since=args.since, limit=args.limit, dry_run=args.dry_run,
                                     do_notify=args.notify, prog=_prog())
    return 0


def cmd_report(args):
    from . import report

    ws, store = _open(args)
    report.run(ws, store, since=args.since)
    return 0


def cmd_brief(args):
    from . import brief

    ws, store = _open(args)
    print(brief.brief(ws, store, args.paths))
    return 0


def cmd_review(args):
    from . import brief

    ws, store = _open(args)
    text, must = brief.review_result(ws, store, repo_name=args.repo, base=args.base)
    print(text)
    if args.strict and must:
        print("\nreview --strict：%d 条知识的依据被这次改动改到了，复核并提议核实后再提交。" % must, file=sys.stderr)
        return 3
    return 0


def cmd_eval(args):
    from . import evals

    ws, store = _open(args)
    failed = evals.run(ws, store, packs=args.packs or None)
    return 1 if failed else 0


def cmd_hook(args):
    from . import hooks

    hooks.run(args.kind, sys.stdin, sys.stdout, adapter_name=args.agent, root=args.root)
    return 0


def default_command():
    """hook、定时任务里调用 codecairn 的命令：优先用绝对路径。

    Agent 桌面端、launchd 启动的进程 PATH 往往不含 ~/.local/bin，写裸命令名会让 hook 静默失效。
    """
    import shutil

    found = shutil.which("codecairn")
    return found or "codecairn"


def cmd_hooks(args):
    from .adapters import claude_code

    print(json.dumps(claude_code.hooks_config(args.command or default_command()), ensure_ascii=False, indent=2))
    return 0


def cmd_root(args):
    """不带参数：显示当前会用哪个知识库；带路径：把它设为默认（写进用户配置）。"""
    import yaml

    from .workspace import CONFIG_NAME, discover_root, user_config_path

    if not args.path:
        print(discover_root(args.root))
        return 0
    path = os.path.realpath(os.path.expanduser(args.path))
    if not os.path.isfile(os.path.join(path, CONFIG_NAME)):
        raise CairnError("%s 里没有 %s，不像一个知识库" % (path, CONFIG_NAME))
    cfg_path = user_config_path()
    data = {}
    if os.path.isfile(cfg_path):
        with open(cfg_path, encoding="utf-8") as f:
            data = yaml.safe_load(f) or {}
    home = os.path.expanduser("~")
    data["root"] = "~" + path[len(home):] if path.startswith(home + os.sep) else path
    os.makedirs(os.path.dirname(cfg_path), exist_ok=True)
    with open(cfg_path, "w", encoding="utf-8") as f:
        yaml.safe_dump(data, f, allow_unicode=True, sort_keys=False)
    print("默认知识库：%s（写入 %s）" % (data["root"], cfg_path))
    return 0


def build_parser():
    p = argparse.ArgumentParser(prog=_prog(), description="锚定在代码上、经过核实的项目知识。",
                                formatter_class=argparse.RawDescriptionHelpFormatter, epilog=__doc__)
    p.add_argument("--root", help="知识库目录（默认：CODECAIRN_ROOT，或从当前目录往上找 codecairn.yml）")
    p.add_argument("--version", action="version", version="codecairn " + __version__)
    sub = p.add_subparsers(dest="cmd")

    s = sub.add_parser("check")
    s.add_argument("id", nargs="?")
    s.add_argument("--all", action="store_true")
    s.add_argument("--no-fetch", action="store_true")
    s.add_argument("--notify", action="store_true")
    s.set_defaults(func=cmd_check)

    s = sub.add_parser("stamp")
    s.add_argument("id")
    s.add_argument("--propose", action="store_true", help="只提议，等人用 confirm 确认（Agent 用这个）")
    s.add_argument("--note", help="复核结论：看了哪些改动、为什么条目仍然成立或改了什么")
    s.set_defaults(func=cmd_stamp)

    s = sub.add_parser("confirm")
    s.add_argument("ids", nargs="*")
    s.set_defaults(func=cmd_confirm)

    s = sub.add_parser("fingerprint")
    s.add_argument("target", help="仓库名:相对路径")
    s.add_argument("text", help="要当指纹的那行代码里的一段原文")
    s.set_defaults(func=cmd_fingerprint)

    sub.add_parser("index").set_defaults(func=cmd_index)
    sub.add_parser("install").set_defaults(func=cmd_install)

    s = sub.add_parser("find")
    s.add_argument("text", nargs="+")
    s.set_defaults(func=cmd_find)

    s = sub.add_parser("brief")
    s.add_argument("paths", nargs="+")
    s.set_defaults(func=cmd_brief)

    s = sub.add_parser("review")
    s.add_argument("--repo", help="登记的仓库名（默认：当前目录所在的仓库，或当前目录下所有登记的仓库）")
    s.add_argument("--base", help="对比的基准（默认：远端主分支）")
    s.add_argument("--strict", action="store_true", help="有条目的依据被改到时退出码 3（接 pre-push 或 CI）")
    s.set_defaults(func=cmd_review)

    s = sub.add_parser("eval")
    s.add_argument("packs", nargs="*")
    s.set_defaults(func=cmd_eval)

    s = sub.add_parser("inbox")
    s.add_argument("rest", nargs="*")
    s.set_defaults(func=cmd_inbox)

    s = sub.add_parser("distill")
    s.add_argument("--since")
    s.add_argument("--limit", type=int)
    s.add_argument("--dry-run", action="store_true")
    s.add_argument("--notify", action="store_true")
    s.set_defaults(func=cmd_distill)

    s = sub.add_parser("report")
    s.add_argument("since", nargs="?")
    s.set_defaults(func=cmd_report)

    s = sub.add_parser("hook")
    s.add_argument("kind", choices=["prompt", "tool", "stop", "instructions"])
    s.add_argument("--agent", default="claude")
    s.set_defaults(func=cmd_hook)

    s = sub.add_parser("hooks")
    s.add_argument("--print", action="store_true", required=True)
    s.add_argument("--command", help="调用 codecairn 的命令（默认：当前安装位置的绝对路径）")
    s.set_defaults(func=cmd_hooks)

    s = sub.add_parser("root")
    s.add_argument("path", nargs="?")
    s.set_defaults(func=cmd_root)
    return p


def main(argv=None):
    argv = sys.argv[1:] if argv is None else argv
    parser = build_parser()
    if not argv or argv[0] in ("-h", "--help"):
        print(__doc__)
        return 0
    args = parser.parse_args(argv)
    if not getattr(args, "func", None):
        print(__doc__)
        return 0
    try:
        return args.func(args) or 0
    except CairnError as e:
        print("%s: %s" % (_prog(), e), file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
