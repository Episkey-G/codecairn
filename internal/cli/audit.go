package cli

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Episkey-G/codecairn/internal/audit"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/feedback"
)

// auditCmd：codecairn audit <id>... | --pack <包> | --all [--deep] [--days N] [--limit N]
func auditCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"all", "deep", "all-names"}, []string{"pack", "days", "limit"})
	if err != nil {
		return 0, err
	}
	ws, store, err := open(root)
	if err != nil {
		return 0, err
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
		return 0, core.Errorf("用法：audit <id>... | --pack <包> | --all [--deep] [--all-names] [--days N] [--limit N]")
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
		o.Related = related(store, e)
		r := audit.Entry(ws, e, o)
		cost += r.CostUSD
		env.out(audit.Format(r, limit, a.bools["all-names"]))
	}
	if cost > 0 {
		env.out(fmt.Sprintf("深审花费 $%.4f", cost))
	}
	return 0, nil
}

// related 是条目正文里用反引号点名的其他条目的正文。
func related(store *core.Store, e *core.Entry) string {
	var b strings.Builder
	seen := map[string]bool{e.ID: true}
	for _, m := range relatedRe.FindAllStringSubmatch(e.Body(), -1) {
		id := m[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		if o, err := store.Find(id); err == nil && o.ID == id {
			b.WriteString(o.Body())
			b.WriteString("\n")
		}
	}
	return b.String()
}

var relatedRe = regexp.MustCompile("`([a-z][a-z0-9]*(?:-[a-z0-9]+)+)`")
