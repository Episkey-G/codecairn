package cli

import (
	"fmt"
	"strconv"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/feedback"
	"github.com/Episkey-G/codecairn/internal/index"
)

// feedbackCmd：codecairn feedback [--review [--limit N] [--dry-run]] [--days N]
func feedbackCmd(rest []string, root string, env *Env) (int, error) {
	a, err := parse(rest, []string{"review", "dry-run"}, []string{"limit", "days"})
	if err != nil {
		return 0, err
	}
	if len(a.pos) > 0 {
		return 0, core.Errorf("用法：feedback [--review [--limit N] [--dry-run]] [--days N]")
	}
	ws, store, err := open(root)
	if err != nil {
		return 0, err
	}
	days := 30
	if v := a.vals["days"]; v != "" {
		if days, err = strconv.Atoi(v); err != nil {
			return 0, core.Errorf("--days 要是整数")
		}
	}
	if a.bools["review"] {
		if err := distill.Check(ws); err != nil {
			return 0, err
		}
		max := ws.Settings.Feedback.MaxItems
		if v := a.vals["limit"]; v != "" {
			if max, err = strconv.Atoi(v); err != nil {
				return 0, core.Errorf("--limit 要是整数")
			}
		}
		sum, err := feedback.Run(ws, store, feedback.DistillAsker(ws, store), max, a.bools["dry-run"], env.out)
		if err != nil {
			return 0, err
		}
		env.out(sum.String())
		env.out("")
	} else {
		feedback.Sync(ws)
	}
	start := time.Now().AddDate(0, 0, -days).UTC()
	since := start.Format(time.RFC3339)
	if rows := feedback.Usage(ws, start); len(rows) > 0 {
		env.out("单条提示后的行为（查代码仅统计首次修改前的读取和搜索，纠正需复核）")
		for _, r := range rows {
			env.out(fmt.Sprintf("%s · %d 问，未查代码 %d 问，查代码 %d 次，疑似纠正 %d 问", r.Entry, r.Questions, r.NoCode, r.Code, r.Corrections))
		}
	}
	route := index.LoadRoute(ws)
	tri := feedback.TriageByCard(ws)
	var shown int
	for _, r := range feedback.Recent(ws, since) {
		if r.Type == "ok" {
			continue
		}
		shown++
		line := fmt.Sprintf("[%s] %s", feedback.Labels[r.Type], r.Entry)
		if r.Q != "" {
			line += "  “" + core.Head(r.Q, 50) + "”"
		}
		env.out(line)
		if r.Reason != "" {
			env.out("    " + core.Head(r.Reason, 120))
		}
		env.out("    → " + feedback.Outcome(ws, r, route, tri))
	}
	if shown == 0 {
		env.out(fmt.Sprintf("最近 %d 天没有记到知识库没用好的情况。", days))
	}
	return 0, nil
}
