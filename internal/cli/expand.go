package cli

import (
	"fmt"
	"strconv"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/expand"
)

// expandCmd：codecairn expand [id…] [--max N] [--write]
func expandCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"write"}, []string{"max"})
	if err != nil {
		return 0, err
	}
	ws, store, err := open(root)
	if err != nil {
		return 0, err
	}
	max := 5
	if v := a.vals["max"]; v != "" {
		if max, err = strconv.Atoi(v); err != nil {
			return 0, core.Errorf("--max 要是整数")
		}
	}
	targets, err := expand.Targets(store, a.pos, max)
	if err != nil {
		return 0, err
	}
	if len(targets) == 0 {
		env.out("没有要扩写的条目（都已经有 asks；要重做就指定 id）")
		return 0, nil
	}
	ask, err := distill.Model(ws, ws.Settings.Distill.Model)
	if err != nil {
		return 0, err
	}
	env.out(fmt.Sprintf("用 %s 给 %d 条条目扩写问法……", ws.Settings.Distill.Model, len(targets)))
	ps, err := expand.Propose(ws, store, ask, targets)
	if err != nil {
		return 0, err
	}
	cost := 0.0
	for _, p := range ps {
		cost += p.Cost
		env.out(fmt.Sprintf("- %s/%s：通过 %d 句，没用 %d 句；evals.md %d → %d", p.Pack, p.ID, len(p.Asks), len(p.Dropped), p.EvalBefore, p.EvalAfter))
		for _, q := range p.Asks {
			env.out("    + " + q)
		}
		for _, q := range p.Dropped {
			env.out("    - " + core.Head(q, 90))
		}
	}
	if cost > 0 {
		env.out(fmt.Sprintf("花费约 $%.4f", cost))
	}
	if !a.bools["write"] {
		env.out(fmt.Sprintf("\n这只是提议，没有改条目。写入运行 %s expand … --write（每条单独提交，git revert 撤回）", env.Prog))
		return 0, nil
	}
	for _, p := range ps {
		commit, skipped, err := expand.Apply(ws, store, p)
		switch {
		case err != nil:
			env.out(fmt.Sprintf("%s：写入失败：%v", p.ID, err))
		case skipped != "":
			env.out(fmt.Sprintf("%s：跳过，%s", p.ID, skipped))
		default:
			env.out(fmt.Sprintf("%s：已补问法 %d 句 %s", p.ID, len(p.Asks), commit))
		}
	}
	return 0, nil
}
