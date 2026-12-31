package triage_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/inbox"
	"github.com/Episkey-G/codecairn/internal/ledger"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
	"github.com/Episkey-G/codecairn/internal/triage"
)

// 默认只按花费停，不按条数；没有花费记录的（模型没价格）另有兜底，不会一口气跑完积压。
func TestRunLimits(t *testing.T) {
	ws, st := setup(t)
	if ws.Settings.Triage.MaxItems != 0 || triage.New(ws, st, nil).MaxUSDPerDay != 2 {
		t.Fatalf("默认只有花费上限：%+v", ws.Settings.Triage)
	}
	var lines []string
	for i := 0; i < 70; i++ {
		lines = append(lines, item(fmt.Sprintf("事实%c%c", rune(0x4e00+i*37), rune(0x5e00+i*53)), "gw", "补充", "high", ""))
	}
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(time.Now().Format("2006-01-02T15:04:05"), lines...))
	if n, x := triage.Backlog(ws, st, time.Now().AddDate(0, 0, -7)); n != 70 || x != 0 {
		t.Fatalf("backlog = %d %v", n, x)
	}
	for _, c := range []struct {
		cost, usd float64
		max, want int
	}{
		{0.01, 1, 0, 70}, // 花费没到：全部处理，不再停在 60 条
		{0.25, 1, 0, 4},  // 花费到了就停
		{0.25, 0, 0, 70}, // 0 不限花费
		{0, 1, 0, 60},    // 没有花费：兜底
		{0.01, 1, 5, 5},  // 写了 max_items 的照旧
		{0, 0, 65, 65},   // --limit N：以给的条数为准
	} {
		ws.Settings.Triage.MaxItems = c.max
		tr := triage.New(ws, st, func(string, string, map[string]any, []string) (map[string]any, float64) {
			return map[string]any{}, c.cost
		})
		tr.DryRun, tr.MaxUSDPerDay = true, c.usd
		sum, err := tr.Run(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := 70 - sum.Skipped; got != c.want {
			t.Errorf("%+v: 处理了 %d 条", c, got)
		}
	}
}

// 上限按天算：今天早些时候分诊和复核花掉的都算进来，昨天的不算；还有过期条目在排队时分诊只用一半。
func TestRunDayLimit(t *testing.T) {
	ask := func(string, string, map[string]any, []string) (map[string]any, float64) {
		return map[string]any{"verdict": "unverifiable", "quotes": []any{}, "reason": "x"}, 0.25
	}
	lines := func(target string) []string {
		var out []string
		for i := 0; i < 10; i++ {
			out = append(out, item(fmt.Sprintf("事实%c%c", rune(0x4e00+i*37), rune(0x5e00+i*53)), target, "补充", "high", ""))
		}
		return out
	}
	now := time.Now()
	t.Run("接着今天已花的算", func(t *testing.T) {
		ws, st := setup(t)
		tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(now.Format("2006-01-02T15:04:05"), lines("gw")...))
		ledger.Append(ws, inbox.TriageLog, map[string]any{"id": "a", "action": "hold", "time": now.UTC().Format(time.RFC3339), "cost_usd": 0.5})
		ledger.Append(ws, inbox.TriageLog, map[string]any{"id": "b", "action": "hold", "time": now.AddDate(0, 0, -1).UTC().Format(time.RFC3339), "cost_usd": 9})
		ledger.Append(ws, triage.ReverifyLog, map[string]any{"id": "x", "action": "human", "time": now.UTC().Format(time.RFC3339), "cost_usd": 0.5})
		sum, err := triage.New(ws, st, ask).Run(nil)
		if err != nil || sum.CostUSD != 1 || sum.Skipped != 6 {
			t.Fatalf("今天花过 $1、上限 $2，只该再花 $1：%v %+v", err, sum)
		}
		if sum, _ = triage.New(ws, st, ask).Run(nil); sum.CostUSD != 0 {
			t.Fatalf("到上限后同一天再跑不该花钱：%+v", sum)
		}
		if q := triage.LoadQueue(ws, st, now); q.Pending != 6 || q.Today != 2 || q.Stale != 0 {
			t.Fatalf("%+v", q)
		}
	})
	t.Run("别的知识库今天花的也算", func(t *testing.T) {
		ws, st := setup(t)
		other, _ := setup(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		tk.WriteFile(t, core.UserConfigPath(), "workspaces:\n  - name: a\n    root: "+ws.Root+"\n  - name: b\n    root: "+other.Root+"\ntriage:\n  max_usd_per_day: 5\n")
		ledger.Append(ws, inbox.TriageLog, map[string]any{"id": "a", "action": "hold", "time": now.UTC().Format(time.RFC3339), "cost_usd": 1})
		ledger.Append(other, triage.ReverifyLog, map[string]any{"id": "x", "action": "human", "time": now.UTC().Format(time.RFC3339), "cost_usd": 3})
		tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(now.Format("2006-01-02T15:04:05"), lines("gw")...))
		if sum, _ := triage.New(ws, st, ask).Run(nil); sum.CostUSD != 1 {
			t.Fatalf("两个库今天花过 $4、上限 $5，只该再花 $1：%+v", sum)
		}
	})
	t.Run("给复核留一半", func(t *testing.T) {
		ws, st, _, _ := rvSetup(t)
		tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(now.Format("2006-01-02T15:04:05"), lines("gw")...))
		if sum, _ := triage.New(ws, st, ask).Run(nil); sum.CostUSD != 1 {
			t.Fatalf("%+v", sum)
		}
	})
}

// 断网或额度用完时模型没有结果也没有花费：连续几条就停，一条都不记成处理过。
func TestRunStopsWhenModelFails(t *testing.T) {
	ws, st := setup(t)
	var lines []string
	for i := 0; i < 8; i++ {
		target := "gw"
		if i%2 == 1 {
			target = "new"
		}
		lines = append(lines, item(fmt.Sprintf("事实%c%c", rune(0x4e00+i*37), rune(0x5e00+i*53)), target, "⚠ 与条目冲突", "high", "x"))
	}
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(time.Now().Format("2006-01-02T15:04:05"), lines...))
	calls := 0
	sum, err := triage.New(ws, st, func(string, string, map[string]any, []string) (map[string]any, float64) { calls++; return nil, 0 }).Run(nil)
	if err != nil || calls != 3 || sum.Count("defer") != 3 || sum.Skipped != 5 {
		t.Fatalf("%v %d %+v", err, calls, sum)
	}
	if n := len(triage.Load(ws)); n != 8 {
		t.Fatalf("都该留在排队里，剩 %d", n)
	}
}

// 目标条目有没提交的改动：不花钱核实，条目不动，留在排队里。
func TestRunSkipsDirtyEntry(t *testing.T) {
	ws, st := setup(t)
	e, _ := st.Find("gw")
	text := tk.ReadFile(t, e.Path) + "\n正在改的一行\n"
	tk.WriteFile(t, e.Path, text)
	tk.WriteFile(t, filepath.Join(inbox.CardsDir(ws), "a.md"), card(time.Now().Format("2006-01-02T15:04:05"),
		item("网关会重试 3 次", "gw", "补充", "high", ""), item("新的说法", "new", "补充", "high", "")))
	calls := 0
	sum, _ := triage.New(ws, st, func(string, string, map[string]any, []string) (map[string]any, float64) {
		calls++
		return map[string]any{"entry": "gw", "reason": "x"}, 0.01
	}).Run(nil)
	if calls != 1 || sum.Count("defer") != 2 || len(triage.Load(ws)) != 2 || tk.ReadFile(t, e.Path) != text {
		t.Fatalf("%d %+v", calls, sum)
	}
	if _, err := os.Stat(ws.State(distill.DeferLog)); err != nil || triage.LoadQueue(ws, st, time.Now()).Today != 0.01 {
		t.Fatal("找归属花掉的钱要算进今天的花费")
	}
}
