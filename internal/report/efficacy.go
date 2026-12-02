package report

import (
	"fmt"
	"sort"
	"strings"
)

// Event 是路由日志里的一条：提示（prompt / tool）或打开条目（open）。
type Event struct {
	Time, Kind, SessionID string
	IDs                   []string
}

// EntryStats 是一条条目的提示效果，按“会话 × 条目”去重计数。
type EntryStats struct {
	ID                        string
	Hinted, Followed, Organic int
}

// Stats 算每条条目的提示效果：
//
//	Hinted   这个会话里被提示过
//	Followed 提示之后，同一会话里打开了这条条目（提示有用）
//	Organic  没被提示、Agent 自己打开了（路由漏掉的，该补触发词）
func Stats(events []Event) []EntryStats {
	type key struct{ sid, id string }
	firstHint, opens := map[key]string{}, map[key][]string{}
	for _, e := range events {
		if e.SessionID == "" {
			continue
		}
		for _, id := range e.IDs {
			k := key{e.SessionID, id}
			switch e.Kind {
			case "prompt", "tool":
				if t, ok := firstHint[k]; !ok || e.Time < t {
					firstHint[k] = e.Time
				}
			case "open":
				opens[k] = append(opens[k], e.Time)
			}
		}
	}
	by := map[string]*EntryStats{}
	get := func(id string) *EntryStats {
		if by[id] == nil {
			by[id] = &EntryStats{ID: id}
		}
		return by[id]
	}
	for k, t := range firstHint {
		s := get(k.id)
		s.Hinted++
		for _, o := range opens[k] {
			if o >= t {
				s.Followed++
				break
			}
		}
	}
	for k, os := range opens {
		t, hinted := firstHint[k]
		organic := !hinted
		if hinted { // 提示之前就打开过，也算自己找到的
			for _, o := range os {
				if o < t {
					organic = true
					break
				}
			}
		}
		if organic {
			get(k.id).Organic++
		}
	}
	out := make([]EntryStats, 0, len(by))
	for _, s := range by {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Efficacy 是给人看的提示效果小结；还没有“打开”记录时只给一句说明。
func Efficacy(events []Event, top int) []string {
	firstOpen := ""
	for _, e := range events {
		if e.Kind == "open" && (firstOpen == "" || e.Time < firstOpen) {
			firstOpen = e.Time
		}
	}
	if firstOpen == "" {
		return []string{"  提示效果：还没有“打开条目”的记录（hook 从这个版本起才记），用一段时间再看"}
	}
	stats := Stats(events)
	var hinted, followed, organic int
	for _, s := range stats {
		hinted += s.Hinted
		followed += s.Followed
		organic += s.Organic
	}
	rate := "—"
	if hinted > 0 {
		rate = fmt.Sprintf("%.0f%%", float64(followed)*100/float64(hinted))
	}
	lines := []string{fmt.Sprintf("  提示效果（%s 起有打开记录，按会话×条目计）：提示 %d 次，之后打开 %d 次（%s）；没提示、自己打开 %d 次",
		firstOpen[:10], hinted, followed, rate, organic)}
	noisy := append([]EntryStats(nil), stats...)
	sort.SliceStable(noisy, func(i, j int) bool { return noisy[i].Hinted-noisy[i].Followed > noisy[j].Hinted-noisy[j].Followed })
	var parts []string
	for _, s := range noisy {
		if len(parts) >= top || s.Hinted-s.Followed <= 0 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s（%d/%d 没打开）", s.ID, s.Hinted-s.Followed, s.Hinted))
	}
	if len(parts) > 0 {
		lines = append(lines, "    提示了但常不打开（触发词可能太宽）："+strings.Join(parts, "、"))
	}
	missed := append([]EntryStats(nil), stats...)
	sort.SliceStable(missed, func(i, j int) bool { return missed[i].Organic > missed[j].Organic })
	parts = nil
	for _, s := range missed {
		if len(parts) >= top || s.Organic == 0 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s（%d 次）", s.ID, s.Organic))
	}
	if len(parts) > 0 {
		lines = append(lines, "    没提示却被打开（路由漏了，考虑补触发词）："+strings.Join(parts, "、"))
	}
	return lines
}
