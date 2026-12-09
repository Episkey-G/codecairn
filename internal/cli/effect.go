package cli

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/effect"
)

// effectCmd：codecairn effect [--days N] [--json]  知识库帮了多少（0 token，只读本机会话记录和路由日志）
func effectCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"json"}, []string{"days"})
	if err != nil {
		return 0, err
	}
	ws, _, err := open(root)
	if err != nil {
		return 0, err
	}
	days := 30
	if v := a.vals["days"]; v != "" {
		if days, err = strconv.Atoi(v); err != nil || days <= 0 {
			return 0, core.Errorf("--days 要是正整数")
		}
	}
	r := effect.Build(ws, time.Now(), days, time.Local)
	if a.bools["json"] {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return 0, err
		}
		env.out(string(b))
		return 0, nil
	}
	for _, l := range r.Text() {
		env.out(l)
	}
	return 0, nil
}
