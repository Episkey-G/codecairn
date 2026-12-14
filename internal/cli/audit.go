package cli

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Episkey-G/codecairn/internal/audit"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/feedback"
)

// auditCmd：codecairn audit <id>... | --pack <包> | --all [--deep] [--days N] [--limit N]
func auditCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"all", "deep", "all-names"}, []string{"pack", "days", "limit", "ack"})
	if err != nil {
		return 0, err
	}
	ws, store, err := open(root)
	if err != nil {
		return 0, err
	}
	if v := a.vals["ack"]; v != "" {
		if len(a.pos) != 1 {
			return 0, core.Errorf("用法：audit <id> --ack 名字1,名字2")
		}
		e, err := store.Find(a.pos[0])
		if err != nil {
			return 0, err
		}
		added, err := audit.Ack(e, strings.Split(v, ","))
		if err != nil {
			return 0, err
		}
		env.out(fmt.Sprintf("%s：记下 %d 个无关的名字（audit_ignore），之后不再报", e.ID, len(added)))
		return 0, nil
	}
	var entries []*core.Entry
	switch {
	case len(a.pos) > 0:
		for _, id := range a.pos {
			e, err := store.Find(id)
			if err != nil {
				return 0, err
			}
			entries = append(entries, e)
		}
	case a.vals["pack"] != "" || a.bools["all"]:
		for _, d := range store.PackDirs(false) {
			if p := filepath.Base(d); a.vals["pack"] == "" || p == a.vals["pack"] {
				es, err := store.Entries(p, false)
				if err != nil {
					return 0, err
				}
				entries = append(entries, es...)
			}
		}
	default:
		return 0, core.Errorf("用法：audit <id>... | --pack <包> | --all [--deep] [--all-names] [--days N] [--limit N]；audit <id> --ack 名字,…")
	}
	opt := audit.Options{DeepChars: 60000}
	if v := a.vals["days"]; v != "" {
		if opt.LookbackDays, err = strconv.Atoi(v); err != nil {
			return 0, core.Errorf("--days 要是整数")
		}
	}
	limit := 20
	if v := a.vals["limit"]; v != "" {
		if limit, err = strconv.Atoi(v); err != nil {
			return 0, core.Errorf("--limit 要是整数")
		}
	}
	if a.bools["deep"] {
		if err := distill.Check(ws); err != nil {
			return 0, err
		}
		ask := feedback.DistillAsker(ws, store)
		opt.Deep = audit.Asker(ask)
	}
	cost := 0.0
	for _, e := range entries {
		if len(e.Watched()) == 0 {
			continue
		}
		o := opt
		o.Related = audit.Related(store, e)
		r := audit.Entry(ws, e, o)
		cost += r.CostUSD
		env.out(audit.Format(r, limit, a.bools["all-names"]))
	}
	if cost > 0 {
		env.out(fmt.Sprintf("深审花费 $%.4f", cost))
	}
	return 0, nil
}
