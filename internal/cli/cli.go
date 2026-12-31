// Package cli 是 codecairn 的命令行：只做参数解析和输出。
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Episkey-G/codecairn/internal/i18n"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Episkey-G/codecairn/internal/agent"
	"github.com/Episkey-G/codecairn/internal/bench"
	"github.com/Episkey-G/codecairn/internal/brief"
	"github.com/Episkey-G/codecairn/internal/claim"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/doctor"
	"github.com/Episkey-G/codecairn/internal/evals"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/install"
	"github.com/Episkey-G/codecairn/internal/jev"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/lint"
	"github.com/Episkey-G/codecairn/internal/llm"
	"github.com/Episkey-G/codecairn/internal/match"
	"github.com/Episkey-G/codecairn/internal/proposal"
	"github.com/Episkey-G/codecairn/internal/rename"
	"github.com/Episkey-G/codecairn/internal/report"
	"github.com/Episkey-G/codecairn/internal/scaffold"
	"github.com/Episkey-G/codecairn/internal/status"
	"github.com/Episkey-G/codecairn/internal/triage"
	"github.com/Episkey-G/codecairn/internal/ui"
	"gopkg.in/yaml.v3"
)

// Version 在构建时可用 -ldflags "-X github.com/Episkey-G/codecairn/internal/cli.Version=…" 覆盖。
var Version = "0.1.0-dev"

const usage = `codecairn 命令行。

  init [目录] [--pack 名字]          新建知识库骨架：配置、仓库登记、第一个包、回放题模板、.gitignore
  new <包>/<id> --kind <类别> [--repo 仓库 --path 路径[,…]] [--title 标题] [--name 短名]
                                     按类别生成条目模板；verified 自动填仓库远端主分支的当前提交
  mv <旧id> <新id> [--name 短名] | mv --map 清单 [--dry-run]
                                     条目改名：旧 id 进 aliases，包里的引用、目录、路由表、兜底规则跟着改，知识库 git 里提交一次
  check <id> [--no-fetch]            这条知识锚定的代码核实后有没有变：FRESH / TOUCHED / CHANGED / GONE / UNKNOWN
  check --all [--no-fetch] [--notify]
                                     检查全部条目（每个仓库只 fetch 一次），结果写到 state/last-check.txt 和 freshness.json
  organize [--observe] [--conflicts]
                                     整理（每天定时任务里也会跑，输入没变的不调模型）：包首页 OVERVIEW.md、长条目的当前结论、
                                     锚定同一处代码的重复条目自动合并（旧 id 留作别名）、说法矛盾的记下来（--conflicts 列出）
  audit <id>… | --pack P | --all [--deep] [--all-names] [--days N]
                                     找条目写成时就漏掉的事实：核实点之前 N 天引入、关注代码里在用、条目没讲清的名字（跨仓库的排前面）；--deep 让模型读代码全文找会误导的说法
  stamp <id> --note "…"              Agent 复核完条目后核实：刷新到各仓库远端主分支的当前提交，结论记进 stamp-log
                                     （stamp.mode: human 时只记提议，等人 confirm；--propose 是旧写法，效果相同）
  confirm [id…]                      stamp.mode: human 时，人在终端里逐条看提议后确认
  stamp <id>                         人直接核实，不写结论（要求在终端里执行）
  fingerprint 仓库:路径 "<原文>"       检查一段原文能不能当说法指纹（在远端主分支的文件里是否唯一），并给出写法
  index                              从条目 frontmatter 重新生成各包 SKILL.md 的索引和路由表
  install                            index + 把包链接进各 Agent 的 skill 目录 + 生成按路径触发的兜底规则
  recall                             给问答服务用：标准输入一段 JSON（question，可带 history），同步输出该看的条目、行号、原文和新鲜度；
                                     拿不准时由 route.recall_model 挑，出错退回触发词和关键词
  find "<问题或现象>"                 不调模型，匹配可能相关的条目（前 3 条，附打分依据）
  find --context "<问题>"            查看当前目录的完整提示，使用已启用的本机向量和可选 Jev
  brief <路径…>                      动手改这块代码前：相关的改动配方、坑和不变量、链路，以及新鲜度
                                     （路径可以是文件、目录、多仓库的项目根，或 仓库名:相对路径）
  review [--repo 名] [--base 引用] [--strict]
                                     提交前：当前改动碰到的条目，不变量列成检查清单；哪些条目改完要复核；
                                     --strict 时有条目的依据被改到就以退出码 3 结束
  lint                               结构体检（0 token）：仓库登记、重复 id、supersedes、失效链接、SKILL.md 目录、提示不到的条目；
                                     有错误时退出码 1
  sync [status|on|off|now]           按知识库开启或关闭巡检后推送，默认关闭。status 查看分支，now 立即推送已提交的内容
  schedule install [--time HH:MM] [--distill] [--scheduler launchd|systemd|cron]
                                     装每日巡检（认领仓库 + check --all --notify + lint），默认 09:00；--distill 另外抽候选（会调模型），
                                     并且每小时处理一次排队的候选和过期条目，每天的花费上限见用户配置 triage.max_usd_per_day
  schedule status | uninstall | run [--distill]
                                     看定时任务和各知识库最近一次巡检；卸载；立刻跑一次（定时器调用的就是它）
  gaps [--days N] [--min N] [--json]  知识缺口（0 token，只看本机日志）：反复被问却没有条目命中的提问、路由漏掉的、
                                     排障条目被反复找上门的、分诊时没地方放的新主题
  effect [--json]                    知识库帮了多少：最近一次对照测试的结果（同一批题有/无知识库各跑几次）
  ab [hints|run] [--model M] [--runs N] [--parallel N] [--only q1,q2] [--steer builtin|FILE [--steer-on-kb]]
                                     对照测试：.state/ab-questions.jsonl 里的真实提问，同一模型、只读工具，
                                     一组带 hook 提示和知识库、一组不带，比工具调用、读代码、耗时、token、费用和答对的要点
                                     --steer：改成比较一段省步骤的引导语（builtin 或文件），两组只差这段话；
                                     默认两组都不带知识库，--steer-on-kb 时都带；结果另存 ab-steer-results.json
  gaps draft <编号> <包>/<id> --kind K [--repo R --path P]
                                     把一个新主题或知识缺口建成草稿条目（status: draft，说法放进“待核实”）
  eval [包…]                         离线路由回放：用各包 evals.md 的题（和 holdout.md 的留出题）检查不调模型的匹配；有失败时退出码 1
  eval harvest [--write]             从本机路由日志抽真实提问做留出题（固定五分之一，tune 从不拿它们调），写进各包 holdout.md
  tune [--write] [--min N] | tune undo <提交号>
                                     按真实提问补触发词（0 token）：没命中、Agent 随后自己打开了某条的提问，多个会话都这样时
                                     提议给它补一个短语，evals.md 回放不回退才提议；--write 写进条目，每条单独提交
  expand [id…] [--max N] [--write]  用模型离线扩写“用户可能怎么问”（doc2query），写进条目的 asks，路由时和现象一样匹配；
                                     已被别的条目接住的问法不要，evals.md 回放不回退才写；默认挑还没有 asks 的 5 条，每条单独提交
  feedback [--review [--limit N]] [--days N]
                                     知识库没用好的情况和处理结果：该用没用、用错条目（看路由日志，tune 补触发词）；
                                     --review 让模型看会话里打开过的条目有没有说错、不全（写成候选卡，分诊核实后写进条目）
  decisions [--action A] [--all] | decisions agree|disagree <编号> [--note 说明]
                                     自动动作（triage、reverify、tune）的档位和观察档记下的“本来会怎么做”；
                                     逐条标同意或不同意，同意率够高再把 <动作>.mode 改成 auto
  bench [包…] --models M1,M2 [--baseline] [--judge M] [--out 报告.md] [--workers N]
                                     答题评测：把各包 evals.md 里的答题题目交给几个模型（haiku，或模型页配的 服务商/模型，
                                     或 codecairn.yml 的 models 里配的），按要点打分，对比效果、token 和花费；
                                     --baseline 另跑一遍不给知识库的；--judge 再请一个模型逐条判要点（会花钱）
  models                             列出能用的模型：内置预设、models 里配的，以及密钥在不在
  status [--html [--open] [--out 文件]]
                                     一屏看全貌：有哪些知识、哪些过期、流水线走到哪、哪些在等你处理、提示效果；
                                     --html 生成本地网页（默认 state/status.html，只在本机）
  inbox [done <文件…>]               列出待处理的候选卡和待确认的核实提议；done 归档处理完的卡
  distill [--since D] [--limit N] [--dry-run] [--notify]
                                     从新会话和自动记忆里抽候选事实（便宜模型），生成候选卡
  triage [--dry-run | --observe] [--limit N] | triage undo <提交号>
                                     候选卡自动分诊：对照代码核实，能判定的直接并入条目或归档（进 git、可撤回），
                                     只把代码查不到的留给人；--dry-run 只看会怎么处理（仍会调模型）
  reverify [<id>…] [--dry-run | --observe] [--limit N] | reverify undo <提交号>
                                     复核过期条目（CHANGED、TOUCHED）：对照代码改动判断，还成立就刷新核实点，
                                     不成立就按代码改正（逐字引用核对 + 独立复核，进 git、可撤回），判断不了的留给人
  memory repairs [id] [--json]     查看本地修复建议和独立复核结果
  memory facts <id> [--json]        查看逐条说法的核实状态、本地代码位置和自动指纹
  memory search "<关键词>"           本机检索知识事实、来源和行号，限定当前项目
  memory read <id> [行号]            默认只列速览和目录，给出行号时只展开所在小节
  memory history "<关键词>"          仅搜索当前目录已经记录的提问和提示条目
  memory handoff "<进度和下一步>" | memory handoff --clear | memory resume
                                     保存、清除或查看本机当前目录的交接，resume 同时列出最近提问
  memory [--json] | memory check [--limit N] [--dry-run] [--observe|--auto] | memory undo <记忆>|--all
                                     核对 Agent 自带的记忆（Claude Code 自动记忆、Codex 记忆）里讲代码的笔记还对不对；
                                     memory.mode: auto 时在过时的笔记后面加一段带依据的说明（原文不动、可撤回）
  report [起始日期]                   各会话对知识包的使用和沉淀统计
  hook <prompt|tool|stop|instructions|session> [--agent claude|codex]
                                     给 Agent 的 hook 调用：从 stdin 读事件，往 stdout 写要注入的内容
  hooks install codex                备份并合并用户级 hooks.json，然后在 Codex CLI 里用 /hooks 审核信任
  hooks --print [--agent codex] [--command CMD]
                                     打印 Claude Code settings.json 的 hooks 片段（--agent codex：Codex 的 ~/.codex/hooks.json；
                                     命令默认用绝对路径）
  doctor                             自检：二进制、git、当前目录用哪个知识库、仓库登记（浅克隆、远端）、路由表、
                                     Claude Code 和 Codex 的 hook 有没有接上或重复、hook 报错、模型密钥、定时任务
  ui [--port N] [--no-open] [--read-only] [--view inbox|entries|lint|obs]
                                     打开本机网页：浏览知识库、看待核实和需复核的条目、看运行状态；
                                     在终端里启动时可以在页面上归档候选、确认或驳回提议、核实条目
  claim [目录 --to 库名 | --ignore | --auto]
                                     认不出归属的仓库：不带参数列出（有会话但哪个库都不认的仓库）；
                                     --to 归到某个库（登记进 repos.conf，之前的会话补进沉淀）；--ignore 以后不再记；
                                     --auto 自动认领（每日巡检也会做）：同组织归到认它的库，新组织新建一个库
  root [路径]                         显示当前用哪个知识库；带路径时设为默认（hook 在项目目录里运行，靠它找到知识库）

全局：--root <知识库目录>（也可用环境变量 CODECAIRN_ROOT）。
输出语言：CODECAIRN_LANG=zh|en，或 ~/.config/codecairn/config.yml 里的 lang:，否则看系统语言。
退出码：0 正常（不论新鲜度结果），2 用法或数据错误。
`

// args 是解析后的参数：标志可以写在位置参数前后（和 argparse 一样）。
type args struct {
	pos   []string
	bools map[string]bool
	vals  map[string]string
}

func parse(in []string, boolFlags, valFlags []string) (*args, error) {
	a := &args{bools: map[string]bool{}, vals: map[string]string{}}
	isBool, isVal := map[string]bool{}, map[string]bool{}
	for _, f := range boolFlags {
		isBool[f] = true
	}
	for _, f := range valFlags {
		isVal[f] = true
	}
	for i := 0; i < len(in); i++ {
		s := in[i]
		if !strings.HasPrefix(s, "--") || s == "--" {
			a.pos = append(a.pos, s)
			continue
		}
		name, val, hasVal := strings.Cut(s[2:], "=")
		switch {
		case isBool[name]:
			a.bools[name] = true
		case isVal[name]:
			if !hasVal {
				if i+1 >= len(in) {
					return nil, core.Errorf("--%s 需要一个值", name)
				}
				i++
				val = in[i]
			}
			a.vals[name] = val
		default:
			return nil, core.Errorf("不认识的参数 --%s", name)
		}
	}
	return a, nil
}

// Env 是命令运行的环境（测试里替换输入输出）。
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Prog           string
	Cwd            string
	TTY            func() bool
	Ask            func(prompt string) string
}

func (env *Env) out(s string) { fmt.Fprintln(env.Stdout, s) }

func open(root string) (*core.Workspace, *core.Store, error) {
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		return nil, nil, err
	}
	return ws, &core.Store{WS: ws}, nil
}

// Main 是入口，返回退出码。
func Main(argv []string) int {
	prog := os.Getenv("CODECAIRN_PROG")
	if prog == "" {
		prog = filepath.Base(os.Args[0])
	}
	env := &Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Prog: prog, TTY: proposal.IsTTY}
	reader := bufio.NewReader(os.Stdin)
	env.Ask = func(p string) string {
		fmt.Fprint(os.Stdout, p)
		line, _ := reader.ReadString('\n')
		return line
	}
	return Run(argv, env)
}

// Run 执行一条命令。
func Run(argv []string, env *Env) int {
	root := ""
	for len(argv) > 0 && strings.HasPrefix(argv[0], "-") {
		switch {
		case argv[0] == "-h" || argv[0] == "--help":
			fmt.Fprint(env.Stdout, usageText())
			return 0
		case argv[0] == "--version":
			env.out("codecairn " + Version)
			return 0
		case argv[0] == "--root" && len(argv) > 1:
			root, argv = argv[1], argv[2:]
		case strings.HasPrefix(argv[0], "--root="):
			root, argv = strings.TrimPrefix(argv[0], "--root="), argv[1:]
		default:
			fmt.Fprintf(env.Stderr, i18n.T("%s: 不认识的参数 %s\n", "%s: unknown option %s\n"), env.Prog, argv[0])
			return 2
		}
	}
	if len(argv) == 0 {
		fmt.Fprint(env.Stdout, usageText())
		return 0
	}
	code, err := dispatch(argv[0], argv[1:], root, env)
	if err != nil {
		var ce *core.Error
		if errors.As(err, &ce) {
			fmt.Fprintf(env.Stderr, "%s: %s\n", env.Prog, ce.Msg)
			return 2
		}
		fmt.Fprintf(env.Stderr, "%s: %v\n", env.Prog, err)
		return 2
	}
	return code
}

func dispatch(cmd string, rest []string, root string, env *Env) (int, error) {
	switch cmd {
	case "check":
		a, err := parse(rest, []string{"all", "no-fetch", "notify"}, nil)
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		if a.bools["all"] {
			report, _, err := fresh.CheckAll(ws, store, !a.bools["no-fetch"], a.bools["notify"], env.Prog)
			if err != nil {
				return 0, err
			}
			env.out(report)
			return 0, nil
		}
		if len(a.pos) == 0 {
			fmt.Fprint(env.Stdout, usageText())
			return 0, nil
		}
		e, err := store.Find(a.pos[0])
		if err != nil {
			return 0, err
		}
		res := fresh.CheckEntry(ws, e, !a.bools["no-fetch"], nil)
		_ = fresh.SaveStatus(ws, []*fresh.Result{res}, false)
		fresh.RecordReceipts(ws, res) // stamp 只推进到这里列出过的提交
		env.out(fresh.FormatOne(res))
		return 0, nil

	case "stamp":
		a, err := parse(rest, []string{"propose"}, []string{"note"})
		if err != nil {
			return 0, err
		}
		if len(a.pos) != 1 {
			return 0, core.Errorf("用法：stamp <id> --note \"复核结论\"")
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		if a.bools["propose"] || a.vals["note"] != "" {
			id := a.pos[0]
			if !proposal.AgentMode(ws) {
				msg, err := proposal.Propose(ws, store, id, a.vals["note"])
				if err != nil {
					return 0, err
				}
				env.out(msg)
				return 0, nil
			}
			msg, err := proposal.AgentVerify(ws, store, id, a.vals["note"])
			if err != nil {
				return 0, err
			}
			env.out(msg)
			if e, err := store.Find(id); err == nil { // 立刻重算新鲜度，status 和提示不用等下次巡检
				_ = fresh.SaveStatus(ws, []*fresh.Result{fresh.CheckEntry(ws, e, false, nil)}, false)
			}
			return 0, nil
		}
		if err := proposal.RequireHuman(ws, "直接 stamp", env.TTY()); err != nil {
			return 0, err
		}
		e, err := store.Find(a.pos[0])
		if err != nil {
			return 0, err
		}
		msgs, err := fresh.Stamp(ws, e, "", nil, "human")
		if err != nil {
			return 0, err
		}
		ledger.Journal(ws, "", "verify", e.ID, "human", a.vals["note"])
		for _, m := range msgs {
			env.out(m)
		}
		return 0, nil

	case "confirm":
		a, err := parse(rest, nil, nil)
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		before := proposal.Pending(ws)
		_, err = proposal.Confirm(ws, store, a.pos, env.Ask, env.TTY(), "", env.out)
		left := map[string]bool{}
		for _, p := range proposal.Pending(ws) {
			left[p.ID] = true
		}
		var results []*fresh.Result // 确认了的立刻重算新鲜度，status 和提示不用等下次巡检
		for _, p := range before {
			if e, ferr := store.Find(p.ID); ferr == nil && !left[p.ID] {
				results = append(results, fresh.CheckEntry(ws, e, false, nil))
			}
		}
		if len(results) > 0 {
			_ = fresh.SaveStatus(ws, results, false)
		}
		return 0, err

	case "fingerprint":
		a, err := parse(rest, nil, nil)
		if err != nil {
			return 0, err
		}
		if len(a.pos) != 2 {
			return 0, core.Errorf("用法：fingerprint 仓库名:相对路径 \"原文\"")
		}
		return fingerprint(root, a.pos[0], a.pos[1], env)

	case "index":
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		done, err := index.WriteIndexes(store)
		if err != nil {
			return 0, err
		}
		for _, d := range done {
			env.out(fmt.Sprintf("index %s：%d 条", d.Pack, d.N))
		}
		route, err := index.Rebuild(store)
		if err == nil {
			rows, err := repairReport(ws, route.Entries)
			if err != nil {
				return 0, err
			}
			if err := index.WriteJSONAtomic(ws.State("repairs.json"), rows); err != nil {
				return 0, err
			}
			if len(rows) > 0 {
				env.out(fmt.Sprintf("memory repairs · %d", len(rows)))
			}
		}
		if err == nil && route.SQLiteError != "" {
			return 0, core.Errorf("Markdown and BM25 ready, SQLite index unavailable: %s", route.SQLiteError)
		}
		if err == nil && ws.Settings.Route.EmbeddingModel != "" {
			var added int
			added, err = index.WriteVectors(ws, route)
			if err == nil {
				env.out(fmt.Sprintf("Ollama %s：新增 %d 个小节向量", ws.Settings.Route.EmbeddingModel, added))
			}
		}
		return 0, err

	case "install":
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		msgs, err := install.Install(ws, store)
		for _, m := range msgs {
			env.out(m)
		}
		return 0, err

	case "find":
		a, err := parse(rest, []string{"context"}, nil)
		if err != nil {
			return 0, err
		}
		if len(a.pos) == 0 {
			return 0, core.Errorf("用法：find \"<问题或现象>\"")
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		if a.bools["context"] {
			cwd := env.Cwd
			if cwd == "" {
				cwd, err = os.Getwd()
				if err != nil {
					return 0, err
				}
			}
			hint, usage := hooks.Prepare(ws, strings.Join(a.pos, " "), cwd)
			if hint != "" {
				env.out(hint)
			} else {
				env.out("没有需要注入的知识")
			}
			if usage.EmbedError != "" {
				env.out("向量检索不可用：" + usage.EmbedError)
			}
			if usage.EmbedTokens > 0 {
				env.out(fmt.Sprintf("本机向量检索：%d tokens", usage.EmbedTokens))
			}
			if usage.RerankStatus != "" {
				env.out(fmt.Sprintf("Ollama rerank: %s (%d tokens)", usage.RerankStatus, usage.RerankTokens))
			}
			if ws.Settings.Route.Jev && ws.Settings.Route.RerankModel == "" {
				status := usage.Jev.Status
				if !jev.Enabled(ws) {
					status = "未设置 CODECAIRN_JEV_API_KEY，使用本地检索"
				} else if status == "" {
					status = "无需判断"
				}
				env.out("Jev: " + status)
			}
			return 0, nil
		}
		if !core.IsFile(ws.State("route.json")) {
			if _, err := index.WriteRoute(store); err != nil {
				return 0, err
			}
		}
		cfg := ws.Settings.Route
		hits := match.FindText(index.LoadRoute(ws).Entries, strings.Join(a.pos, " "), cfg.TopK, cfg.MinScore, cfg.RelToTop)
		if len(hits) == 0 {
			env.out(fmt.Sprintf("没有匹配的条目（零模型匹配，阈值 %.0f）。可以直接读 SKILL.md 的目录。", cfg.MinScore))
			return 0, nil
		}
		for _, h := range hits {
			p := filepath.Join(store.EntriesDir(h.Entry.Pack), h.Entry.ID+".md")
			env.out(fmt.Sprintf("%.1f  %s/%s  %s\n     %s\n     依据：%s", h.Score, h.Entry.Pack, h.Entry.ID, h.Entry.Title, core.Display(p), strings.Join(h.Why, "；")))
		}
		return 0, nil

	case "recall":
		if len(rest) > 0 {
			return 0, core.Errorf("用法：echo '{\"question\":\"…\",\"history\":[{\"role\":\"user\",\"content\":\"…\"}]}' | codecairn recall")
		}
		var ask hooks.Ask
		if err := json.NewDecoder(env.Stdin).Decode(&ask); err != nil {
			return 0, core.Errorf("recall 从标准输入读 JSON：%v", err)
		}
		if strings.TrimSpace(ask.Question) == "" {
			return 0, core.Errorf("recall 缺 question")
		}
		ws, _, err := open(root)
		if err != nil {
			return 0, err
		}
		b, err := index.MarshalJSON(hooks.Recall(context.Background(), ws, ask), "")
		if err != nil {
			return 0, err
		}
		env.out(strings.TrimSpace(string(b)))
		return 0, nil

	case "brief":
		a, err := parse(rest, nil, nil)
		if err != nil {
			return 0, err
		}
		if len(a.pos) == 0 {
			return 0, core.Errorf("用法：brief <路径…>")
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		text, err := brief.Brief(ws, store, a.pos, env.Cwd)
		if err != nil {
			return 0, err
		}
		env.out(text)
		return 0, nil

	case "review":
		a, err := parse(rest, []string{"strict"}, []string{"repo", "base"})
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		text, must, err := brief.Review(ws, store, env.Cwd, a.vals["repo"], a.vals["base"], 10)
		if err != nil {
			return 0, err
		}
		env.out(text)
		if a.bools["strict"] && must > 0 {
			fmt.Fprintf(env.Stderr, "\nreview --strict：%d 条知识的依据被这次改动改到了，复核并提议核实后再提交。\n", must)
			return 3, nil
		}
		return 0, nil

	case "eval":
		if len(rest) > 0 && rest[0] == "harvest" {
			return harvestCmd(rest[1:], root, env)
		}
		a, err := parse(rest, nil, nil)
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		failed, err := evals.Run(ws, store, a.pos, env.out)
		if err != nil {
			return 0, err
		}
		if failed > 0 {
			return 1, nil
		}
		return 0, nil

	case "bench":
		a, err := parse(rest, []string{"baseline"}, []string{"models", "judge", "out", "workers"})
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		var models []string
		for _, m := range strings.Split(a.vals["models"], ",") {
			if m = strings.TrimSpace(m); m != "" {
				models = append(models, m)
			}
		}
		if len(models) == 0 {
			if p, err := core.LoadPersonal(); err == nil {
				models = p.Bench.Models
			}
		}
		if len(models) == 0 {
			return 0, core.Errorf("bench 要用 --models 指定模型，比如 --models haiku,deepseek/deepseek-flash（`%s models` 列出能用的）", env.Prog)
		}
		qs, err := bench.Load(ws, store, a.pos)
		if err != nil {
			return 0, err
		}
		if len(qs) == 0 {
			return 0, core.Errorf("没有答题题目：在包的 evals.md 里加一张 `| # | 类型 | 问题 | 条目 | 要点 |` 表")
		}
		workers := 0
		if v := a.vals["workers"]; v != "" {
			if _, err := fmt.Sscanf(v, "%d", &workers); err != nil {
				return 0, core.Errorf("--workers 要是整数")
			}
		}
		env.out(fmt.Sprintf("%d 道题 × %d 个模型%s", len(qs), len(models), map[bool]string{true: " × 2（知识库 / 不给）", false: ""}[a.bools["baseline"]]))
		answers, err := bench.Run(ws, store, qs, bench.Options{Models: models, Baseline: a.bools["baseline"], Judge: a.vals["judge"], Workers: workers, Out: env.out})
		if err != nil {
			return 0, err
		}
		ok, n := bench.RouteRecall(qs, answers)
		env.out(fmt.Sprintf("\n路由召回 %d/%d\n", ok, n))
		env.out(bench.Table(bench.Summarize(answers), bench.Kinds(qs)))
		if p, err := bench.Save(ws, answers); err == nil {
			env.out("\n原始结果：" + core.Display(p))
		}
		if out := a.vals["out"]; out != "" {
			if err := os.WriteFile(out, []byte(bench.Report(qs, answers)), 0o644); err != nil {
				return 0, err
			}
			env.out("报告：" + out)
		}
		return 0, nil

	case "models":
		ws, _, err := open(root)
		if err != nil {
			ws = nil
		}
		env.out(llm.Describe(ws))
		return 0, nil

	case "inbox":
		a, err := parse(rest, nil, nil)
		if err != nil {
			return 0, err
		}
		ws, _, err := open(root)
		if err != nil {
			return 0, err
		}
		if len(a.pos) > 0 && a.pos[0] == "done" {
			for _, m := range inbox.Archive(ws, a.pos[1:]) {
				env.out(m)
			}
			return 0, nil
		}
		env.out(inbox.FormatPending(ws, env.Prog))
		if props := proposal.Pending(ws); len(props) > 0 {
			ids := make([]string, len(props))
			for i, p := range props {
				ids[i] = p.ID
			}
			env.out(fmt.Sprintf("\n待确认的核实提议 %d 条（`%s confirm` 逐条确认）：%s", len(props), env.Prog, strings.Join(ids, "、")))
		}
		return 0, nil

	case "triage":
		a, err := parse(rest, []string{"dry-run", "observe"}, []string{"limit"})
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		if v := a.vals["limit"]; v != "" {
			if _, err := fmt.Sscanf(v, "%d", &ws.Settings.Triage.MaxItems); err != nil || ws.Settings.Triage.MaxItems < 1 {
				return 0, core.Errorf("--limit 要是大于 0 的整数")
			}
		}
		if len(a.pos) == 2 && a.pos[0] == "undo" {
			r, err := triage.Undo(ws, a.pos[1])
			if err != nil {
				return 0, err
			}
			env.out(fmt.Sprintf("已撤回对 %s 的自动处理（%s），这条结论回到待处理，以后不再自动处理", r.Target, r.Action))
			return 0, nil
		}
		if len(a.pos) > 0 {
			return 0, core.Errorf("用法：triage [--dry-run] | triage undo <提交号或结论编号>")
		}
		if distill.ClaudeBin() == "" {
			return 0, core.Errorf("triage：找不到 claude 命令")
		}
		t := triage.New(ws, store, nil)
		t.DryRun, t.Observe = a.bools["dry-run"], a.bools["observe"]
		if a.vals["limit"] != "" {
			t.MaxUSDPerDay = 0 // 显式给了条数，就不再按当天花费截断
		}
		sum, err := t.Run(env.out)
		if err != nil {
			return 0, err
		}
		env.out(triage.Format(sum, t.DryRun))
		return 0, nil

	case "memory":
		return runMemory(env, root, rest)

	case "reverify":
		a, err := parse(rest, []string{"dry-run", "observe"}, []string{"limit"})
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		if len(a.pos) == 2 && a.pos[0] == "undo" {
			r, err := triage.UndoReverify(ws, a.pos[1])
			if err != nil {
				return 0, err
			}
			env.out(fmt.Sprintf("已撤回对 %s 的自动复核（%s）。下次巡检它会重新显示为需要复核", r.ID, r.Action))
			return 0, nil
		}
		if v := a.vals["limit"]; v != "" {
			if _, err := fmt.Sscanf(v, "%d", &ws.Settings.Reverify.MaxItems); err != nil {
				return 0, core.Errorf("--limit 要是整数")
			}
		}
		if distill.ClaudeBin() == "" {
			return 0, core.Errorf("reverify：找不到 claude 命令")
		}
		t := triage.New(ws, store, nil)
		t.DryRun, t.Observe = a.bools["dry-run"], a.bools["observe"]
		if a.vals["limit"] != "" {
			t.MaxUSDPerDay = 0
		}
		sum, err := t.Reverify(a.pos, env.out)
		if err != nil {
			return 0, err
		}
		env.out(triage.FormatReverify(sum, t.DryRun))
		return 0, nil

	case "distill":
		a, err := parse(rest, []string{"dry-run", "notify"}, []string{"since", "limit"})
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		if !a.bools["dry-run"] {
			if err := distill.Check(ws); err != nil {
				return 0, core.Errorf("distill：%s", err.Error())
			}
		}
		limit := 0
		if v := a.vals["limit"]; v != "" {
			if _, err := fmt.Sscanf(v, "%d", &limit); err != nil {
				return 0, core.Errorf("--limit 要是整数")
			}
		}
		_, err = distill.New(ws, store, nil).Run(a.vals["since"], limit, a.bools["dry-run"], a.bools["notify"], env.out, env.Prog)
		return 0, err

	case "report":
		a, err := parse(rest, nil, nil)
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		since := ""
		if len(a.pos) > 0 {
			since = a.pos[0]
		}
		return 0, report.Run(ws, store, since, env.out)

	case "hook":
		a, err := parse(rest, nil, []string{"agent"})
		if err != nil || len(a.pos) != 1 {
			return 0, nil // hook 永远不报错
		}
		ag := a.vals["agent"]
		if ag == "" {
			ag = "claude"
		}
		hooks.Run(a.pos[0], env.Stdin, env.Stdout, ag, root)
		return 0, nil

	case "hooks":
		if len(rest) == 2 && rest[0] == "install" && rest[1] == "codex" {
			return 0, installCodexHooks(env)
		}
		a, err := parse(rest, []string{"print"}, []string{"command", "agent"})
		if err != nil {
			return 0, err
		}
		if !a.bools["print"] || len(a.pos) != 0 {
			return 0, core.Errorf("用法：hooks install codex | hooks --print [--agent claude|codex] [--command CMD]")
		}
		command := a.vals["command"]
		if command == "" {
			command = DefaultCommand()
		}
		cfg := agent.HooksConfig(command)
		switch a.vals["agent"] {
		case "", "claude", "claude-code":
		case "codex":
			cfg = agent.CodexHooksConfig(command)
		default:
			return 0, core.Errorf("--agent 只支持 claude 和 codex")
		}
		b, err := index.MarshalJSON(cfg, "  ")
		if err != nil {
			return 0, err
		}
		env.out(string(b))
		return 0, nil

	case "init":
		a, err := parse(rest, nil, []string{"pack"})
		if err != nil {
			return 0, err
		}
		dir := "."
		if len(a.pos) > 0 {
			dir = a.pos[0]
		}
		if env.Cwd != "" && !filepath.IsAbs(dir) {
			dir = filepath.Join(env.Cwd, dir)
		}
		made, err := scaffold.Init(dir, a.vals["pack"])
		if err != nil {
			return 0, err
		}
		for _, m := range made {
			env.out(m)
		}
		pack := a.vals["pack"]
		if pack == "" {
			pack = "main"
		}
		kb := core.Display(core.RealPath(dir))
		if len(a.pos) > 0 && !filepath.IsAbs(a.pos[0]) { // 用户给的是相对路径就原样显示，好复制
			kb = a.pos[0]
		} else if len(a.pos) == 0 {
			kb = "."
		}
		env.out(fmt.Sprintf(`
知识库建好了：%s。接下来：
  1. 在 repos.conf 里登记代码仓库（名字 = 本地路径）
  2. 改 packs/%s/SKILL.md 的 description：写用户实际会怎么问（系统名、报错原文、现象）
  3. 写第一条：codecairn --root %s new %s/<id> --kind pitfall --repo <仓库名> --path <路径>
  4. codecairn root %s          设为默认知识库（hook 靠它找到这里）
  5. codecairn install          链接 skill 目录。接入 Codex 可再运行 codecairn hooks install codex
  6. 建议 git init，把知识库当代码管理（.state/ 和 _inbox/ 已在 .gitignore 里）`, kb, pack, kb, pack, kb))
		return 0, nil

	case "new":
		a, err := parse(rest, []string{"force"}, []string{"kind", "repo", "path", "title", "name"})
		if err != nil {
			return 0, err
		}
		if len(a.pos) != 1 || !strings.Contains(a.pos[0], "/") || a.vals["kind"] == "" {
			return 0, core.Errorf("用法：new <包>/<id> --kind <op|troubleshoot|change|pitfall|flow|service|data|fact> [--repo 仓库名 --path 路径[,路径…]] [--title 一句话标题] [--name 短名] [--force]\n  id 格式 <前缀>-<对象>-<主题>，见 spec/ENTRY-FORMAT.md 的“命名”")
		}
		ws, _, err := open(root)
		if err != nil {
			return 0, err
		}
		pack, id, _ := strings.Cut(a.pos[0], "/")
		var paths []string
		for _, p := range strings.Split(a.vals["path"], ",") {
			if p = strings.TrimSpace(p); p != "" {
				paths = append(paths, p)
			}
		}
		p, notes, err := scaffold.New(ws, scaffold.NewOptions{Pack: pack, ID: id, Kind: a.vals["kind"], Title: a.vals["title"],
			Name: a.vals["name"], Force: a.bools["force"], Repo: a.vals["repo"], Paths: paths})
		if err != nil {
			return 0, err
		}
		ledger.Journal(ws, "", "new", id, "", strings.TrimSpace(a.vals["title"]+"（包 "+pack+"）"))
		env.out("新建 " + core.Display(p))
		for _, n := range notes {
			env.out("  " + n)
		}
		return 0, nil

	case "mv":
		a, err := parse(rest, []string{"dry-run"}, []string{"map", "name"})
		if err != nil {
			return 0, err
		}
		var moves []rename.Move
		switch {
		case a.vals["map"] != "" && len(a.pos) == 0:
			if moves, err = rename.ParseMap(a.vals["map"]); err != nil {
				return 0, err
			}
		case a.vals["map"] == "" && len(a.pos) == 2:
			moves = []rename.Move{{Old: a.pos[0], New: a.pos[1], Name: a.vals["name"]}}
		default:
			return 0, core.Errorf("用法：mv <旧id> <新id> [--name 短名] [--dry-run]  或  mv --map 清单文件 [--dry-run]\n  清单每行 “旧id 新id [短名]”；新旧 id 相同时只改短名")
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		plan, err := rename.Prepare(ws, store, moves)
		if err != nil {
			return 0, err
		}
		for _, l := range plan.Describe() {
			env.out(l)
		}
		if a.bools["dry-run"] {
			env.out("（--dry-run：没有改任何文件）")
			return 0, nil
		}
		res, err := rename.Apply(ws, store, plan)
		if err != nil {
			return 0, err
		}
		for _, n := range res.Notes {
			env.out(n)
		}
		if res.Commit != "" {
			env.out("已提交 " + res.Commit + "（撤回：git revert " + res.Commit + "）")
		}
		env.out("旧 id 记在各条的 aliases 里：check、stamp、find、界面和报表照样认。日志里的历史 id 不改写")
		return 0, nil

	case "status":
		a, err := parse(rest, []string{"html", "open"}, []string{"out"})
		if err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		s, err := status.Collect(ws, store)
		if err != nil {
			return 0, err
		}
		if !a.bools["html"] && !a.bools["open"] {
			env.out(s.Text(env.Prog))
			return 0, nil
		}
		page, err := s.HTML()
		if err != nil {
			return 0, err
		}
		out := a.vals["out"]
		if out == "" {
			out = ws.State("status.html") // 状态目录不进 git：页面里是知识库内容
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(out, []byte(page), 0o600); err != nil {
			return 0, err
		}
		env.out("已生成 " + core.Display(out) + "（只在本机）")
		if a.bools["open"] {
			opener := "xdg-open"
			if runtime.GOOS == "darwin" {
				opener = "open"
			}
			_ = exec.Command(opener, out).Start()
		}
		return 0, nil

	case "ui":
		a, err := parse(rest, []string{"no-open", "read-only"}, []string{"port", "view"})
		if err != nil {
			return 0, err
		}
		view := a.vals["view"]
		switch view {
		case "", "overview", "inbox", "entries", "lint", "obs":
		default:
			return 0, core.Errorf("--view 只能是 overview、inbox、entries、lint、obs")
		}
		r, err := core.DiscoverRoot(root, env.Cwd)
		note := ""
		if err != nil {
			// 界面能在页面里切换知识库，所以不在任何知识库目录里时，先打开登记的第一个，而不是报错。
			ws := core.LoadWorkspaces()
			if len(ws) == 0 {
				return 0, err
			}
			r = ws[0].Root
			if len(ws) > 1 {
				note = fmt.Sprintf("当前目录不属于任何知识库，先打开 %s；页面左上角可以切换到其他 %d 个", ws[0].Name, len(ws)-1)
			}
		}
		port := 0
		if v := a.vals["port"]; v != "" {
			if _, err := fmt.Sscanf(v, "%d", &port); err != nil {
				return 0, core.Errorf("--port 要一个数字")
			}
		}
		l, err := ui.Listen(port)
		if err != nil {
			return 0, err
		}
		srv := &ui.Server{Current: r}
		url := "http://" + l.Addr().String() + "/"
		mode := "只读：不是在终端里启动的"
		// 只有人在终端里启动时才开放写操作；令牌只给这一次打开的浏览器。
		if env.TTY() && !a.bools["read-only"] {
			srv.Token = ui.NewToken()
			url += "?t=" + srv.Token
			mode = "可以在页面上归档候选、确认提议、核实条目"
		} else if a.bools["read-only"] {
			mode = "只读"
		}
		if view != "" {
			url += "#" + view
		}
		env.out(fmt.Sprintf("codecairn ui：%s\n知识库 %s，只在本机，%s。Ctrl-C 退出", url, core.Display(r), mode))
		if note != "" {
			env.out(note)
		}
		if !a.bools["no-open"] {
			_ = ui.OpenBrowser(url)
		}
		return 0, ui.Serve(l, srv)

	case "lint":
		if _, err := parse(rest, nil, nil); err != nil {
			return 0, err
		}
		ws, store, err := open(root)
		if err != nil {
			return 0, err
		}
		fs, err := lint.Run(ws, store)
		if err != nil {
			return 0, err
		}
		env.out(lint.Summary(fs))
		for _, f := range fs {
			env.out("  " + f.String())
		}
		if lint.Errors(fs) > 0 {
			return 1, nil
		}
		return 0, nil

	case "sync":
		return syncCmd(rest, root, env)

	case "schedule":
		return scheduleCmd(rest, root, env)

	case "gaps":
		return gapsCmd(rest, root, env)

	case "effect":
		return effectCmd(rest, root, env)

	case "ab":
		return abCmd(rest, root, env)

	case "tune":
		return tuneCmd(rest, root, env)

	case "expand":
		return expandCmd(rest, root, env)

	case "feedback":
		return feedbackCmd(rest, root, env)

	case "audit":
		return auditCmd(rest, root, env)

	case "organize":
		return organizeCmd(rest, root, env)

	case "decisions":
		return decisionsCmd(rest, root, env)

	case "doctor":
		if _, err := parse(rest, nil, nil); err != nil {
			return 0, err
		}
		fails := 0
		mark := map[string]string{doctor.OK: "✓", doctor.Warn: "!", doctor.Fail: "✗", doctor.Info: "·"}
		for _, c := range doctor.Run(doctor.Options{Root: root, Prog: env.Prog}) {
			env.out(fmt.Sprintf("%s %s"+i18n.T("：", ": ")+"%s", mark[c.Level], c.Name, c.Msg))
			if c.Fix != "" {
				env.out("    → " + c.Fix)
			}
			if c.Level == doctor.Fail {
				fails++
			}
		}
		if fails > 0 {
			return 1, nil
		}
		return 0, nil

	case "claim":
		a, err := parse(rest, []string{"ignore", "auto"}, []string{"to"})
		if err != nil {
			return 0, err
		}
		return 0, claimCmd(a, env)

	case "root":
		a, err := parse(rest, nil, nil)
		if err != nil {
			return 0, err
		}
		return 0, rootCmd(root, a.pos, env)
	}
	fmt.Fprintf(env.Stderr, "%s: 不认识的命令 %s\n", env.Prog, cmd)
	fmt.Fprint(env.Stderr, usageText())
	return 2, nil
}

// DefaultCommand 是 hook、定时任务里调用 codecairn 的命令：优先用绝对路径。
// Agent 桌面端、launchd 启动的进程 PATH 往往不含 ~/.local/bin，写裸命令名会让 hook 静默失效。
func DefaultCommand() string {
	if p, err := exec.LookPath("codecairn"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	if exe, err := os.Executable(); err == nil && filepath.Base(exe) == "codecairn" {
		return exe
	}
	return "codecairn"
}

func fingerprint(root, target, text string, env *Env) (int, error) {
	ws, _, err := open(root)
	if err != nil {
		return 0, err
	}
	repo, p, _ := strings.Cut(target, ":")
	local, ok := ws.Repos[repo]
	if p == "" || !ok {
		return 0, core.Errorf("写成 仓库名:相对路径（仓库名要在仓库登记里）")
	}
	ref := gitx.DefaultBranch(local)
	if ref == "" {
		ref = "HEAD"
	}
	content := gitx.FileAt(local, ref, p)
	if content == nil {
		return 0, core.Errorf("%s 上没有 %s", ref, p)
	}
	fp := strings.TrimSpace(text)
	type hit struct {
		n    int
		line string
	}
	var hits []hit
	for i, line := range strings.Split(*content, "\n") {
		if strings.Contains(line, fp) {
			hits = append(hits, hit{i + 1, line})
		}
	}
	env.out(fmt.Sprintf("%s:%s @ %s：`%s` 出现在 %d 行", repo, p, ref, fp, len(hits)))
	for i, h := range hits {
		if i >= 10 {
			break
		}
		env.out(fmt.Sprintf("  %d: %s", h.n, core.Head(strings.TrimSpace(h.line), 160)))
	}
	if len(hits) == 1 {
		q, _ := json.Marshal(fp)
		env.out(fmt.Sprintf("\n可以写进条目（anchors 里 repo: %s 那一项）：\n    claims:\n      - text: <这行代码支撑的说法>\n"+
			"        file: %s\n        fingerprint: %s", repo, p, string(q)))
		return 0, nil
	}
	if len(hits) > 0 {
		env.out("\n指纹要在文件里唯一：换一段更长、更特别的原文")
	} else {
		env.out("\n指纹要在文件里唯一：原文对不上，从文件里复制一段")
	}
	return 2, nil
}

func claimCmd(a *args, env *Env) error {
	uc := core.LoadUserConfig()
	if a.bools["auto"] {
		msgs := claim.Auto(uc)
		if len(msgs) == 0 {
			env.out("没有可以自动认领的仓库（没有 remote 的本地仓库不动；auto_kb: off 时不做）")
		}
		for _, m := range msgs {
			env.out(m)
		}
		return nil
	}
	if len(a.pos) == 0 {
		pending := claim.Pending(uc)
		if len(pending) == 0 {
			env.out("没有待认领的仓库：最近的会话都归到了某个知识库，或者在不是 git 仓库的目录里。")
			return nil
		}
		env.out("这些仓库里有会话，但哪个知识库都不认（会话已记下，没出提示、没花 token）：")
		for _, r := range pending {
			who := r.Owner
			if who == "" {
				who = "没有 remote"
			}
			last := r.Last
			if len(last) >= 10 {
				last = last[:10]
			}
			env.out(fmt.Sprintf("  %-40s %d 次会话，最近 %s（%s）", core.Display(r.Path), r.Sessions, last, who))
		}
		var names []string
		for _, w := range uc.Workspaces {
			names = append(names, w.Name)
		}
		env.out(fmt.Sprintf("\n归到某个库：codecairn claim <目录> --to <%s>；不再记：codecairn claim <目录> --ignore", strings.Join(names, "|")))
		return nil
	}
	dir := a.pos[0]
	if env.Cwd != "" && !filepath.IsAbs(core.ExpandUser(dir)) {
		dir = filepath.Join(env.Cwd, dir)
	}
	switch {
	case a.bools["ignore"]:
		n, err := claim.Ignore(dir)
		if err != nil {
			return err
		}
		env.out(fmt.Sprintf("已忽略 %s，删掉了 %d 条待认领的会话", core.Display(core.RealPath(dir)), n))
	case a.vals["to"] != "":
		var ref *core.WorkspaceRef
		for i, w := range uc.Workspaces {
			if w.Name == a.vals["to"] {
				ref = &uc.Workspaces[i]
			}
		}
		if ref == nil {
			return core.Errorf("没有叫 %s 的知识库（%s 的 workspaces 里登记）", a.vals["to"], uc.Path)
		}
		ws, err := core.NewWorkspace(ref.Root, nil)
		if err != nil {
			return err
		}
		name, moved, err := claim.To(ws, dir)
		if err != nil {
			return err
		}
		env.out(fmt.Sprintf("已归到 %s：repos.conf 里登记为 %s，之前的 %d 次会话下次沉淀时处理", ref.Name, name, moved))
	default:
		return core.Errorf("用法：claim [<目录> --to <库名> | <目录> --ignore]")
	}
	return nil
}

func rootCmd(root string, pos []string, env *Env) error {
	if len(pos) == 0 {
		r, attr, err := core.DiscoverRootFor(root, env.Cwd)
		if err != nil {
			return err
		}
		why := map[string]string{
			"match":    "目录在 match 里",
			"repo":     "所在仓库登记在这个库",
			"remote":   "所在仓库和库里的仓库同属 " + attr.Owner,
			"fallback": "哪个库都不认，用 fallback",
		}[attr.Why]
		env.out(r) // 标准输出只有路径，脚本可以直接用 $(codecairn root)
		if why != "" && attr.Ref.Name != "" {
			fmt.Fprintf(env.Stderr, "（%s：%s）\n", attr.Ref.Name, why)
		}
		return nil
	}
	p := core.RealPath(pos[0])
	if !core.IsFile(filepath.Join(p, core.ConfigName)) {
		return core.Errorf("%s 里没有 %s，不像一个知识库", p, core.ConfigName)
	}
	cfg := core.UserConfigPath()
	data := map[string]any{}
	if b, err := os.ReadFile(cfg); err == nil {
		_ = yaml.Unmarshal(b, &data)
		if data == nil {
			data = map[string]any{}
		}
	}
	home, _ := os.UserHomeDir()
	val := p
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		val = "~" + p[len(home):]
	}
	data["root"] = val
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		return err
	}
	b, err := yaml.Marshal(data)
	if err != nil {
		return err
	}
	if err := os.WriteFile(cfg, b, 0o644); err != nil {
		return err
	}
	env.out(fmt.Sprintf("默认知识库：%s（写入 %s）", val, cfg))
	return nil
}
