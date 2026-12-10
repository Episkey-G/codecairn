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
	"time"
	"unicode/utf8"

	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/match"
)

// DefaultSteer 是每个会话第一次提问时附上的引导语（route.steer）：只讲怎么少走步数，不讲知识库。
// 本机 60 道真实题的对照（codecairn ab --steer builtin --steer-on-kb）：token −25%、费用 −26%，答对率不变。
const DefaultSteer = "省步骤：每次工具调用都会把整段对话重新发一遍，步数决定成本。先想清楚要找什么，用一两次有针对性的搜索定位代码；只读需要的那几段，不整文件通读；互不依赖的搜索和读取放在同一轮里一起发；证据够回答就停，不为了保险继续翻。"

// SteerMaxBytes 是自定义引导语文件的上限：它每个会话都会进上下文，太长就不是“引导”了。
const SteerMaxBytes = 4096

// DefaultLimit 是单次注入的字符上限。
const DefaultLimit = 900

const (
	header = "知识包提示（%s，零模型自动匹配，可能不相关）："
	footer = "相关就先读这条再回答或动手，条目里写了文件、函数或命令的从那里开始；条目和代码对不上时以代码为准。不相关就忽略。"
)

// Item 是提示里的一条：路由表条目和匹配依据。
type Item struct {
	Entry *match.Entry
	Note  string
}

// FreshnessNote 根据巡检结果给出一句新鲜度说明；FRESH 且前提没过期时为空。
// CHANGED 时给出复核的范围和记录方法（用时修正：只修用到的这条，修完下一个会话直接受益）。
// 写事实、不写命令：避免被当成提示注入。
func FreshnessNote(id string, st *fresh.EntryStatus, now time.Time) string {
	if st == nil {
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
	note := ""
	switch {
	case st.Status == "" || st.Status == fresh.Fresh:
	case st.Status == fresh.Touched:
		note = fmt.Sprintf("；%s 巡检：核实后相关代码有改动，但条目依据的代码还在", when)
	case st.Status == fresh.Changed && commits > 0:
		note = fmt.Sprintf("；%s 巡检：核实后有 %d 个提交改了它依据的代码，还没复核。`codecairn check %s` 列出要读的 diff，复核结论用 `codecairn stamp %s --note \"…\"` 记下", when, commits, id, id)
	default:
		note = fmt.Sprintf("；%s 巡检：%s", when, st.Status)
	}
	if days := fresh.UnverifiableAge(st, now); days > 0 {
		note += fmt.Sprintf("；条目里代码查不到的前提已 %d 天没复核，用前和用户确认", days)
	}
	return note
}

// DevFooter 在 Agent 要修改锚定的代码时，提示可以主动看全部相关的坑；不改代码时不加，省字数。
func DevFooter(target string) string {
	return fmt.Sprintf("要改这块代码：`codecairn brief %s` 列出全部相关的坑、不变量和改动配方；提交前 `codecairn review` 出检查清单。", target)
}

func runes(s string) int { return utf8.RuneCountInString(s) }

// reserve 是给第二条指针留的字数：速览不能把后面的条目挤掉。
func reserve(items []Item) int {
	if len(items) < 2 {
		return 0
	}
	return 80
}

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
		line := fmt.Sprintf("- skill `%s` 的 `references/%s.md`：%s（%s%s）", it.Entry.Pack, it.Entry.ID, it.Entry.Title, it.Note, FreshnessNote(it.Entry.ID, st, time.Now()))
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
		// 最靠前的一条带上速览：很多时候 Agent 只看提示不打开条目，结论（比如“不要从本机 curl”）得先摆在眼前。
		// 放不下就不带，不挤掉后面的条目指针。
		if len(lines) == 1 && it.Entry.Gist != "" {
			g := "  速览：" + it.Entry.Gist
			if runes(g)+1 <= budget-reserve(items) {
				lines = append(lines, g)
				budget -= runes(g) + 1
			}
		}
	}
	return strings.Join(append(append([]string{head}, lines...), foot), "\n")
}
