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
	readGuide = "本轮已预读资料，行号只对应标明的证据。只读问题已覆盖时直接简答，列全条件、例外及出处，不再调用工具。缺项、冲突、修改或用户要求核实时，只定点查证。"
	header    = "知识包提示（%s）："
	footer    = "资料充分时简答并给出处，不再搜索。缺证、变更或用户要求实查时定点核对。"
)

// Item 是提示里的一条：路由表条目和匹配依据。
type Item struct {
	Recent     bool // 精确查巡检发现的声明，不使用整篇知识。
	Declared   bool
	Partial    bool
	Navigation string // 仅定位，不得包含条目结论
	Located    bool
	Source     string
	Section    match.Section
	Entry      *match.Entry
	Note       string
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
	text, _ := Fit(items, reason, statuses, limit, extra)
	return text
}

// Fit 返回提示和完整展示的条目数。预算外的候选不能记为已提示。
func Fit(items []Item, reason string, statuses map[string]fresh.EntryStatus, limit int, extra string) (string, int) {
	count := 0
	located := false
	if limit <= 0 {
		limit = DefaultLimit
	}
	// 静态声明有精确的源码位置，不要把它与尚待确认的整篇文档混在一起。
	if len(items) == 1 && items[0].Declared && items[0].Located && items[0].Source != "" && extra == "" {
		it := items[0]
		st := statuses[it.Entry.ID]
		if it.Recent {
			s := "本机文件与巡检提交一致，旧文档待复核。\n" + it.Source + "\n只问声明值或判断条件时直接引用。实际生效值、修改或明确要求实查时再核对。"
			if runes(s) <= limit {
				return s, 1
			}
			return "", 0
		}
		if st.Status == "" || st.Status == fresh.Fresh || st.Status == fresh.Touched {
			s := fmt.Sprintf("知识包提示（本机预读源码，按键核对）\n%s\n已提供可引用的静态声明和源码位置。只问声明值时直接用此证据回答，不重复读文件。涉及实际生效值、缺失信息、修改或明确要求实查时，只核对相应位置。", it.Source)
			if runes(s) <= limit {
				return s, 1
			}
		}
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
		if it.Section.Heading != "" {
			it.Note = it.Section.Location()
		}
		if it.Declared {
			it.Note = "本机源码已解析，以下仅代表静态声明"
		} else if it.Partial {
			if it.Located {
				it.Note += "；只引用下列事实，其余需核对"
			} else {
				it.Note += "；部分依据需核对"
			}
		}
		safe := !it.Entry.Disputed && (st == nil || st.Status == fresh.Fresh || st.Status == fresh.Touched)
		if it.Entry.Disputed {
			it.Note += "；说法待复核，请先核对来源"
		}
		label := it.Entry.Title
		if it.Entry.Disputed {
			label = it.Entry.ID
			if it.Entry.Short != "" {
				label = it.Entry.Short
			}
		}
		if safe && it.Entry.Short != "" && count == 0 && it.Entry.Gist != "" {
			label = it.Entry.Short
		}
		line := fmt.Sprintf("- skill `%s` 的 `references/%s.md`：%s（%s%s）", it.Entry.Pack, it.Entry.ID, label, it.Note, FreshnessNote(it.Entry.ID, st, time.Now()))
		if runes(line)+1 > budget {
			break
		}
		lines = append(lines, line)
		count++
		budget -= runes(line) + 1
		if it.Entry.Disputed && it.Navigation != "" && (st == nil || st.Status == fresh.Fresh || st.Status == fresh.Touched) {
			nav := "  核对位置：" + it.Navigation
			if runes(nav)+1 <= budget-reserve(items) {
				lines = append(lines, nav)
				budget -= runes(nav) + 1
			}
		}
		// 最靠前的一条带上速览：很多时候 Agent 只看提示不打开条目，结论（比如“不要从本机 curl”）得先摆在眼前。
		// 放不下就不带，不挤掉后面的条目指针。
		steps := ""
		if safe && count == 1 {
			steps = sequence(it.Section)
		}
		// 步骤和出处优先于重复速览，预算不足时只留排名最高的核实点。
		useSteps := false
		if steps != "" {
			room := budget - reserve(items) - runes(steps) - 1
			// 长版引导只用剩余字数，不能挤掉完整步骤。
			first, _, _ := strings.Cut(it.Source, "；")
			if room >= runes(first)+runes("  指纹定位：")+1 {
				it.Source = first
				useSteps = true
			}
		}
		if safe && !useSteps && len(lines) == 1 && it.Entry.Gist != "" {
			g := "  速览：" + it.Entry.Gist
			if runes(g) <= limit/2 && runes(g)+1 <= budget-reserve(items) {
				lines = append(lines, g)
				budget -= runes(g) + 1
			}
		}
		if it.Source != "" && (safe || it.Partial && it.Located) {
			evidence := "  依据：" + it.Source
			if it.Declared {
				evidence = "  本机声明（文件:行）：" + it.Source
			} else if it.Located {
				evidence = "  指纹定位：" + it.Source
			}
			if runes(evidence)+1 <= budget-reserve(items) {
				located = located || it.Located
				lines = append(lines, evidence)
				budget -= runes(evidence) + 1
			}
		}
		// 多个互补条目各保留其与问题最相关的一条事实。
		if useSteps || (it.Section.Excerpt != "" && (count > 1 || !strings.Contains(it.Entry.Gist, it.Section.Excerpt)) && safe) {
			excerpt := "  摘录：" + it.Section.Excerpt
			// 有序步骤整体能放下时提供整组，不能就保留原来的最佳证据行。
			if useSteps {
				excerpt = steps
			}
			if runes(excerpt)+1 <= budget-reserve(items) {
				lines = append(lines, excerpt)
				budget -= runes(excerpt) + 1
			}
		}
	}
	if located && runes(readGuide)-runes(footer) <= budget {
		foot = readGuide + strings.TrimPrefix(foot, footer)
	}
	if count == 0 {
		return "", 0
	}
	return strings.Join(append(append([]string{head}, lines...), foot), "\n"), count
}

// sequence 仅展开连续编号的说明，保留每一步的限定条件。
func sequence(s match.Section) string {
	if !s.FullLines || len(s.Lines) < 2 {
		return ""
	}
	found := false
	for i, line := range s.Lines {
		if !strings.HasPrefix(line, fmt.Sprintf("%d. ", i+1)) {
			return ""
		}
		found = found || line == s.Excerpt
	}
	if !found {
		return ""
	}
	return "  步骤：" + strings.Join(s.Lines, "\n  ")
}
