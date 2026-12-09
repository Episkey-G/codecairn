package core

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 从条目正文里取出给人和 Agent 用的几样东西：速览、不变量和坑、提到的标识符、指纹。
//
// 不要求旧条目改格式：按标题关键词认“坑/不变量”小节，取其中的顶层列表项；
// 列表项以 **加粗** 开头时，加粗部分就是结论。新写的 pitfall 条目统一用 `## 不变量`。

var (
	pointHeadings = regexp.MustCompile(`(?i)不变量|坑|已知问题|注意|invariant|pitfall|gotcha|caveat`)
	headingRe     = regexp.MustCompile(`^(#{2,6})\s+(.*)$`)
	bulletRe      = regexp.MustCompile(`^(?:[-*]|\d+[.)])\s+(.*)$`)
	boldLeadRe    = regexp.MustCompile(`^\*\*(.+?)\*\*[：:，,。]?\s*(.*)$`)
	summaryRe     = regexp.MustCompile(`(?i)^>\s*\*\*(?:速览|TL;?DR|Summary)\*\*[：:]\s*(.*)$`)
	codeTickRe    = regexp.MustCompile("`([^`]*)`")
	boldRe        = regexp.MustCompile(`\*\*(.+?)\*\*`)
	linkRe        = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	codeSpanRe    = regexp.MustCompile("`([^`\n]+)`")
	tokenRe       = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
	camelRe       = regexp.MustCompile(`[a-z][A-Z]`)
)

// BodyOf 去掉 frontmatter 后的正文。
func BodyOf(text string) string {
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---\n"); end != -1 {
			return text[4+end+5:]
		}
	}
	return text
}

// Truncate 按字符（不是字节）截断，超出时末尾加省略号。
func Truncate(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)
	return string(r[:limit-1]) + "…"
}

// Head 取前 n 个字符。
func Head(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func clean(s string, limit int) string {
	s = codeTickRe.ReplaceAllString(s, "$1")
	s = boldRe.ReplaceAllString(s, "$1")
	s = strings.TrimSpace(linkRe.ReplaceAllString(s, "$1"))
	return Truncate(s, limit)
}

func splitLines(s string) []string {
	return strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// Gist 只取明写的速览行（`> **速览**：…`），没有就返回空：不拿正文第一段充数。
func Gist(body string, limit int) string {
	for _, line := range splitLines(body) {
		if m := summaryRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			return clean(m[1], limit)
		}
	}
	return ""
}

// Summary 速览：`> **速览**：…` 那一行；没有就取第一段非标题文字。
func Summary(body string, limit int) string {
	lines := splitLines(body)
	for _, line := range lines {
		if m := summaryRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			return clean(m[1], limit)
		}
	}
	for _, line := range lines {
		s := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), ">"))
		if s != "" && !strings.HasPrefix(s, "#") && !bulletRe.MatchString(s) && !strings.HasPrefix(s, "|") {
			return clean(s, limit)
		}
	}
	return ""
}

// Point 是“坑/不变量”小节里的一个要点。
type Point struct{ Section, Text string }

// Points 取标题含坑、不变量等关键词的小节里的顶层列表项。
func Points(body string, limit int) []Point {
	var out []Point
	current, level := "", 0
	for _, line := range splitLines(body) {
		if h := headingRe.FindStringSubmatch(line); h != nil {
			lv, title := len(h[1]), strings.TrimSpace(h[2])
			if current != "" && lv > level { // 子标题仍在坑小节里
				continue
			}
			if pointHeadings.MatchString(title) {
				current, level = title, lv
			} else {
				current, level = "", 0
			}
			continue
		}
		if current == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") { // 只取顶层列表项
			continue
		}
		b := bulletRe.FindStringSubmatch(line)
		if b == nil {
			continue
		}
		item := strings.TrimSpace(b[1])
		text := item
		if m := boldLeadRe.FindStringSubmatch(item); m != nil {
			text = m[1]
		}
		out = append(out, Point{Section: current, Text: clean(text, limit)})
	}
	return out
}

// Generic 是首字母大写但到处都是的词：当标识符会让几乎所有改动都“碰到”条目。
var Generic = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`Action Request Response Message Status Default Config Params Param String Object Number Boolean
Error Errors Result Results Value Values Context Handler Client Server Service Model Models Index Data Info Item Items
Option Options Record Records Field Fields Header Headers Method Module Promise Buffer Exception Logger Common
TODO FIXME NOTE HTTP HTTPS JSON YAML POST HEAD NULL TRUE FALSE None True False`) {
		Generic[w] = true
	}
}

func isUpperWord(s string) bool { // 等价于 Python 的 str.isupper()
	cased := false
	for _, r := range s {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsUpper(r) {
			cased = true
		}
	}
	return cased
}

// distinctive 判断标识符够不够特别：带下划线、驼峰、全大写常量、或较长的大写开头名字。
// status、params、name 这种通用词会让几乎所有改动都“碰到”条目，判断就失去意义。
func distinctive(tok string) bool {
	if len(tok) < 4 || Generic[tok] {
		return false
	}
	if strings.Contains(strings.Trim(tok, "_"), "_") {
		return true
	}
	if camelRe.MatchString(tok) {
		return true
	}
	if isUpperWord(tok) {
		return true
	}
	first, _ := utf8.DecodeRuneInString(tok)
	return unicode.IsUpper(first) && len(tok) >= 6
}

// Identifiers 是正文反引号里的代码标识符（去掉路径、通用词），按出现顺序去重。
func Identifiers(body string, limit int) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range codeSpanRe.FindAllStringSubmatch(body, -1) {
		span := m[1]
		if strings.Contains(span, "/") && !strings.Contains(span, " ") { // 纯路径：文件名由锚点管，不当标识符
			continue
		}
		for _, tok := range tokenRe.FindAllString(span, -1) {
			if distinctive(tok) && !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
				if len(out) >= limit {
					return out
				}
			}
		}
	}
	return out
}

// CountFingerprint 数指纹在文本里出现在几行（按去掉首尾空白后的子串匹配）。text 为 nil 时为 0。
func CountFingerprint(text *string, fingerprint string) int {
	fp := strings.TrimSpace(fingerprint)
	if fp == "" || text == nil {
		return 0
	}
	n := 0
	for _, line := range splitLines(*text) {
		if strings.Contains(line, fp) {
			n++
		}
	}
	return n
}

// ContainsWord 判断 word 是否在 text 里作为完整标识符出现（前后不是字母、数字、下划线）。
func ContainsWord(text, word string) bool {
	if word == "" {
		return false
	}
	for i := 0; ; {
		j := strings.Index(text[i:], word)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(word)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !(start > 0 && isWordRune(before)) && !(end < len(text) && isWordRune(after)) {
			return true
		}
		i = start + 1
	}
}

func isWordRune(r rune) bool {
	return r == '_' || (r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)))
}
