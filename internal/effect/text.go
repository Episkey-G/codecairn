package effect

import (
	"fmt"
	"math"
)

var metricName = map[string]string{"explore": "动手前的步数", "code": "读代码的步数", "secs": "耗时（秒）", "tokens": "token", "tools": "工具调用"}
var confName = map[string]string{"high": "可信度高", "mid": "可信度中", "low": "看不出差别（区间跨 0 或样本不到 10）", "worse": "反而更多（区间不跨 0）", "none": "没有可比的数据"}

// Text 是给终端看的摘要。
func (r *Report) Text() []string {
	g := r.Groups
	out := []string{fmt.Sprintf("读了 %d 份会话记录；知识库从 %s 开始记路由日志", r.Files, or(r.Installed, "（还没有）"))}
	line := func(name string, s Stat) string {
		return fmt.Sprintf("  %-16s %4d 问  提问 %4.0f 字  动手前 %4.0f 步（读代码 %3.0f、查询 %3.0f）  工具 %4.0f 次  耗时 %5.0f 秒  token %7.0f  被纠正 %s",
			name, s.N, s.Len, s.Explore, s.Code, s.Query, s.Tools, s.Secs, s.Tokens, rate(s.Fix, s.Judged))
	}
	out = append(out, "中位数：",
		line("装之前·同类提问", g["before_related"]),
		line("装之后·同类提问", g["related"]),
		line("  其中用上知识库", g["kb"]),
		line("  其中没用上", g["missed"]),
		line("装之前·无关提问", g["before_other"]),
		line("装之后·无关提问", g["other"]))
	for _, d := range r.Deltas {
		if d.Conf == "none" {
			continue
		}
		out = append(out, fmt.Sprintf("  %s：%.0f → %.0f，%s（90%% 区间 %.0f～%.0f），扣掉无关提问的同期变化后%s（%+.0f%%），%s",
			metricName[d.Metric], d.Before, d.After, less(d.Raw), -d.CI[1], -d.CI[0], less(d.Adj), -d.Pct*100, confName[d.Conf]))
	}
	if r.Saved["secs"] > 0 {
		out = append(out, fmt.Sprintf("估计 %d 天里省下约 %.1f 小时、%.0f 步、%.0f 万 token", r.Days, r.Saved["secs"]/3600, r.Saved["explore"], r.Saved["tokens"]/1e4))
	}
	return out
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func rate(a, b int) string {
	if b == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", math.Round(float64(a)/float64(b)*100))
}

func less(x float64) string {
	if x >= 0 {
		return fmt.Sprintf("少 %.0f", x)
	}
	return fmt.Sprintf("多 %.0f", -x)
}
