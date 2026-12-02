// Package render 生成注入给 Agent 的文本。
//
// 规则（来自调研的设计陷阱）：
//   - 写事实，不写命令式，避免被当成提示注入；
//   - 带新鲜度：Agent 自己判断要不要先复核；
//   - 有硬上限（按字符计），超出时整条剔除，不截断半句（hook 输出超过上限会被静默截断成预览）。
package render

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/match"
)

// DefaultLimit 是单次注入的字符上限。
const DefaultLimit = 900

const (
	header = "知识包提示（%s，零模型自动匹配，可能不相关）："
	footer = "相关就先读这条再回答或动手；条目和代码对不上时以代码为准。不相关就忽略。"
)

// Item 是提示里的一条：路由表条目和匹配依据。
type Item struct {
	Entry *match.Entry
	Note  string
}

// FreshnessNote 根据巡检结果给出一句新鲜度说明；FRESH 或没有记录时为空。
func FreshnessNote(st *fresh.EntryStatus) string {
	if st == nil || st.Status == "" || st.Status == fresh.Fresh {
		return ""
	}
	when := st.CheckedAt
	if len(when) > 10 {
		when = when[:10]
	}
	commits := 0
	for _, a := range st.Anchors {
		commits += a.Commits
	}
	if st.Status == fresh.Touched {
		return fmt.Sprintf("；%s 巡检：核实后相关代码有改动，但条目依据的代码还在", when)
	}
	if st.Status == fresh.Changed && commits > 0 {
		return fmt.Sprintf("；%s 巡检：核实后有 %d 个提交触及相关代码，用前先对照代码", when, commits)
	}
	return fmt.Sprintf("；%s 巡检：%s", when, st.Status)
}

// DevFooter 在 Agent 要修改锚定的代码时，提示可以主动看全部相关的坑；不改代码时不加，省字数。
func DevFooter(target string) string {
	return fmt.Sprintf("要改这块代码：`codecairn brief %s` 列出全部相关的坑、不变量和改动配方；提交前 `codecairn review` 出检查清单。", target)
}

func runes(s string) int { return utf8.RuneCountInString(s) }

// Hint 生成提示文本。按顺序放，放不下的整条剔除。
func Hint(items []Item, reason string, statuses map[string]fresh.EntryStatus, limit int, extra string) string {
	if limit <= 0 {
		limit = DefaultLimit
	}
	head, foot := fmt.Sprintf(header, reason), footer
	if extra != "" {
		foot += "\n" + extra
	}
	budget := limit - runes(head) - runes(foot) - 2
	var lines []string
	for _, it := range items {
		var st *fresh.EntryStatus
		if s, ok := statuses[it.Entry.ID]; ok {
			st = &s
		}
		line := fmt.Sprintf("- skill `%s` 的 `references/%s.md`：%s（%s%s）", it.Entry.Pack, it.Entry.ID, it.Entry.Title, it.Note, FreshnessNote(st))
		if runes(line)+1 > budget {
			if len(lines) == 0 { // 第一条就放不下：截断这一条，总比什么都不给好
				n := budget - 1
				if n < 0 {
					n = 0
				}
				r := []rune(line)
				if n > len(r) {
					n = len(r)
				}
				lines = append(lines, string(r[:n])+"…")
			}
			break
		}
		lines = append(lines, line)
		budget -= runes(line) + 1
	}
	return strings.Join(append(append([]string{head}, lines...), foot), "\n")
}
