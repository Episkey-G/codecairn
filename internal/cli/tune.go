package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/evals"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/triage"
	"github.com/Episkey-G/codecairn/internal/tune"
)

// tuneCmd：codecairn tune [--write] [--min N] | tune undo <提交号>
func tuneCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"write"}, []string{"min"})
	if err != nil {
		return 0, err
	}
	ws, store, err := open(root)
	if err != nil {
		return 0, err
	}
	if len(a.pos) == 2 && a.pos[0] == "undo" {
		if err := tune.Undo(ws, a.pos[1]); err != nil {
			return 0, err
		}
		env.out("已撤回 " + a.pos[1])
		return 0, nil
	}
	if len(a.pos) > 0 {
		return 0, core.Errorf("用法：tune [--write] [--min N] | tune undo <提交号>")
	}
	min := ws.Settings.Tune.MinSessions
	if v := a.vals["min"]; v != "" {
		if min, err = strconv.Atoi(v); err != nil {
			return 0, core.Errorf("--min 要是整数")
		}
	}
	res, err := tune.Propose(ws, store, min)
	if err != nil {
		return 0, err
	}
	for _, l := range tuneText(res) {
		env.out(l)
	}
	if !a.bools["write"] || len(res.Proposals) == 0 {
		if len(res.Proposals) > 0 {
			env.out(fmt.Sprintf("\n这只是提议，没有改条目。确认后运行 %s tune --write（每条单独提交，%s tune undo <提交号> 撤回）", env.Prog, env.Prog))
		}
		return 0, nil
	}
	for _, p := range res.Proposals {
		commit, skipped, err := tune.Apply(ws, store, p)
		switch {
		case err != nil:
			env.out(fmt.Sprintf("%s：写入失败：%v", p.ID, err))
		case skipped != "":
			env.out(fmt.Sprintf("%s：跳过，%s", p.ID, skipped))
		default:
			env.out(fmt.Sprintf("%s：已补触发词“%s” %s", p.ID, p.Phrase, commit))
		}
	}
	return 0, nil
}

func tuneText(res *tune.Result) []string {
	var out []string
	out = append(out, fmt.Sprintf("补触发词的提议 %d 条（只用没命中的真实提问，留作评测的 %d 句不拿来调）", len(res.Proposals), res.Held))
	for _, p := range res.Proposals {
		hold := ""
		if p.HoldoutTotal > 0 {
			hold = fmt.Sprintf("；留出题 %d/%d → %d/%d", p.HoldoutBefore, p.HoldoutTotal, p.HoldoutAfter, p.HoldoutTotal)
		}
		out = append(out, fmt.Sprintf("- %s/%s 加“%s”：%d 个会话的提问能路由到了；evals.md 通过 %d → %d%s", p.Pack, p.ID, p.Phrase, p.Sessions, p.EvalBefore, p.EvalAfter, hold))
		for _, q := range p.Questions {
			out = append(out, "    · "+core.Head(q, 80))
		}
	}
	if len(res.Rejected) > 0 {
		out = append(out, fmt.Sprintf("\n没给出提议的 %d 条（自己补触发词时可以参考）：", len(res.Rejected)))
		for _, r := range res.Rejected {
			out = append(out, fmt.Sprintf("- %s：%s", r.ID, r.Why))
			for _, q := range r.Questions {
				out = append(out, "    · "+core.Head(q, 80))
			}
		}
	}
	return out
}

// decisionsCmd：codecairn decisions [--action A] [--all] | decisions agree|disagree <编号> [--note "…"]
func decisionsCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"all"}, []string{"action", "note"})
	if err != nil {
		return 0, err
	}
	ws, _, err := open(root)
	if err != nil {
		return 0, err
	}
	st := decide.Load(ws)
	if len(a.pos) == 2 && (a.pos[0] == "agree" || a.pos[0] == "disagree") {
		d, err := st.Find(a.pos[1])
		if err != nil {
			return 0, err
		}
		decide.Judge(ws, d, a.pos[0] == "agree", a.vals["note"])
		word := "同意"
		if a.pos[0] == "disagree" {
			word = "不同意"
		}
		env.out(fmt.Sprintf("记下了：%s %s（%s %s → %s）", word, d.ID, decide.ActionLabel[d.Action], d.Target, d.Label()))
		return 0, nil
	}
	if len(a.pos) > 0 {
		return 0, core.Errorf("用法：decisions [--action triage|reverify|tune] [--all] | decisions agree|disagree <编号> [--note 说明]")
	}
	rules := map[string]string{"triage": triage.Rule(ws), "reverify": triage.ReverifyRule(), "tune": tune.Rule(ws.Settings.Tune.MinSessions)}
	modes := map[string]string{
		"triage":   decide.Mode(ws.Settings.Triage.Mode, ws.Settings.Triage.Auto),
		"reverify": decide.Mode(ws.Settings.Reverify.Mode, ws.Settings.Reverify.Auto),
		"tune":     decide.Mode(ws.Settings.Tune.Mode, false),
	}
	env.out("自动动作的档位（codecairn.yml 里 <动作>.mode：off / observe / auto）：")
	stats := map[string]decide.Stat{}
	for _, s := range st.Stats(rules) {
		stats[s.Action] = s
	}
	names := []string{"triage", "reverify", "tune"}
	for _, n := range names {
		s := stats[n]
		line := fmt.Sprintf("  %-8s %-7s", n, modes[n])
		if s.Observed > 0 {
			line += fmt.Sprintf(" 观察到 %d 条，你看过 %d 条", s.Observed, s.Judged)
			if s.Judged > 0 {
				line += fmt.Sprintf("，同意 %.0f%%", s.Rate()*100)
			}
			if modes[n] == decide.Observe && s.Ready() {
				line += fmt.Sprintf("：可以考虑改成 auto（%s.mode: auto）", n)
			} else if modes[n] == decide.Observe {
				line += fmt.Sprintf("（看过 %d 条、同意率 %.0f%% 以上再考虑放开）", decide.MinJudged, decide.MinRate*100)
			}
		}
		env.out(line)
	}
	list := st.Pending(a.vals["action"])
	if a.bools["all"] {
		list = st.Decisions
	}
	if len(list) == 0 {
		env.out("\n没有等你看的决定。")
		return 0, nil
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Time > list[j].Time })
	if !a.bools["all"] && len(list) > 20 {
		env.out(fmt.Sprintf("\n等你看的决定 %d 条，先列最新 20 条：", len(list)))
		list = list[:20]
	} else {
		env.out("")
	}
	for _, d := range list {
		mark := ""
		if j, ok := st.Judged[d.ID]; ok {
			mark = map[bool]string{true: " [同意]", false: " [不同意]"}[j.Agree]
		}
		env.out(fmt.Sprintf("%s %s %s → 本来会%s%s", d.ID, decide.ActionLabel[d.Action], d.Target, d.Label(), mark))
		if d.What != "" {
			env.out("    " + core.Head(d.What, 120))
		}
		if d.Reason != "" {
			env.out("    理由：" + core.Head(d.Reason, 120))
		}
	}
	env.out(fmt.Sprintf("\n%s decisions agree <编号> 或 disagree <编号> --note \"为什么\"", env.Prog))
	return 0, nil
}

// harvestCmd：codecairn eval harvest [--write]
func harvestCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"write"}, nil)
	if err != nil {
		return 0, err
	}
	ws, _, err := open(root)
	if err != nil {
		return 0, err
	}
	skip := map[string]bool{}
	maxNo := map[string]int{}
	files, _ := filepath.Glob(filepath.Join(ws.PacksDir(), "*", evals.Holdout))
	for _, f := range files {
		rows, _ := evals.Parse(f)
		pack := filepath.Base(filepath.Dir(f))
		for _, r := range rows {
			skip[gaps.NormQ(r.Question)] = true
			if n, err := strconv.Atoi(r.No); err == nil && n > maxNo[pack] {
				maxNo[pack] = n
			}
		}
	}
	samples := gaps.Harvest(ws, skip)
	if len(samples) == 0 {
		env.out("没有新的真实提问可抽（只抽提问后 Agent 打开了条目的、按哈希留作评测的五分之一）。")
		return 0, nil
	}
	byPack := map[string][]gaps.Sample{}
	for _, s := range samples {
		byPack[s.Pack] = append(byPack[s.Pack], s)
	}
	packs := make([]string, 0, len(byPack))
	for p := range byPack {
		packs = append(packs, p)
	}
	sort.Strings(packs)
	for _, p := range packs {
		path := filepath.Join(ws.PacksDir(), p, evals.Holdout)
		env.out(fmt.Sprintf("## %s（%s）", p, core.Display(path)))
		var b strings.Builder
		if !core.IsFile(path) {
			b.WriteString(holdoutHead)
		}
		for _, s := range byPack[p] {
			maxNo[p]++
			hint := "当时没提示"
			if s.Hinted {
				hint = "当时已提示"
			}
			env.out(fmt.Sprintf("  #%d %s → %s（%s）", maxNo[p], core.Head(s.Question, 60), s.Expect, hint))
			q := strings.NewReplacer("|", "｜", "\n", " ").Replace(s.Question)
			fmt.Fprintf(&b, "| %d | 真实 | %s | 读 %s |\n", maxNo[p], q, s.Expect)
		}
		if a.bools["write"] {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				return 0, err
			}
			_, err = f.WriteString(b.String())
			f.Close()
			if err != nil {
				return 0, err
			}
		}
	}
	if a.bools["write"] {
		env.out("\n已写入。这些是真实提问原文，提交进知识库的 git 之前看一眼有没有不该进去的内容。")
	} else {
		env.out(fmt.Sprintf("\n只是预览。写进各包的 %s：%s eval harvest --write", evals.Holdout, env.Prog))
	}
	return 0, nil
}

const holdoutHead = `# 留出题：真实提问

由 codecairn eval harvest 从本机路由日志里抽出：提问之后 Agent 打开了哪条条目，就期望路由到哪条。
只抽按哈希固定留出的五分之一提问，codecairn tune 补触发词时从不看它们，所以这里的通过率能说明路由在没见过的提问上好不好。
期望不对的题直接删掉或改掉。

| # | 类型 | 问题 | 期望 |
|---|---|---|---|
`
