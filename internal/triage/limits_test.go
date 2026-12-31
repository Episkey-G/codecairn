package triage_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/inbox"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
	"github.com/Episkey-G/codecairn/internal/triage"
)

// 默认只按花费停，不按条数；没有花费记录的（模型没价格、调用失败）另有兜底，不会一口气跑完积压。
func TestRunLimits(t *testing.T) {
	ws, st := setup(t)
	if ws.Settings.Triage.MaxItems != 0 || ws.Settings.Triage.MaxUSDPerRun != 1 {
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
		ws.Settings.Triage.MaxUSDPerRun, ws.Settings.Triage.MaxItems = c.usd, c.max
		tr := triage.New(ws, st, func(string, string, map[string]any, []string) (map[string]any, float64) { return nil, c.cost })
		tr.DryRun = true
		sum, err := tr.Run(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := 70 - sum.Skipped; got != c.want {
			t.Errorf("%+v: 处理了 %d 条", c, got)
		}
	}
}
