package cli

import (
	"fmt"

	"github.com/Episkey-G/codecairn/internal/organize"
)

// organizeCmd 手动跑一次每天的整理；--observe 只判断不写，--conflicts 列出还没解决的条目间矛盾。
func organizeCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"observe", "conflicts"}, nil)
	if err != nil {
		return 0, err
	}
	ws, store, err := open(root)
	if err != nil {
		return 0, err
	}
	if a.bools["conflicts"] {
		cs := organize.Conflicts(ws)
		if len(cs) == 0 {
			env.out("没有还没解决的条目间矛盾")
		}
		for _, c := range cs {
			env.out(fmt.Sprintf("%s ↔ %s：%s", c.A, c.B, c.Note))
		}
		return 0, nil
	}
	o, err := organize.New(ws, store)
	if err != nil {
		return 0, err
	}
	o.Observe = a.bools["observe"]
	sum, err := o.Run(env.out)
	if err != nil {
		return 1, err
	}
	for _, n := range sum.Notes {
		env.out(n)
	}
	env.out(sum.String())
	return 0, nil
}
