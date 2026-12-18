package match

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode/utf8"
)

type FactLine struct {
	Line int
	Text string
}

// Section 的行号对应完整 Markdown 文件。索引只保留短证据，正文按需读取。
type Section struct {
	FullLines        bool // 仅当小节中没有被摘录过滤的非空行，才可整体展示步骤
	Version          string
	Heading, Excerpt string
	Lines            []string
	Facts            []FactLine
	Start, End       int
}

// SeenKey 只在有小节证据时区分版本，保留旧条目的会话去重行为。
func (s Section) SeenKey(id string) string {
	if s.Heading == "" {
		return id
	}
	return id + "#" + s.Version
}

func (s Section) Location() string {
	if s.Start == 0 {
		return ""
	}
	return fmt.Sprintf("%s L%d–%d", s.Heading, s.Start, s.End)
}

// Sections 按二、三级标题分段，保留 fenced code、表格和步骤。旧的无标题条目仍是一段。
func Sections(id, body string, first int) []BM25Fields {
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	var out []BM25Fields
	start := 0
	var sec Section
	flush := func(end int) {
		if end <= start {
			return
		}
		sec.Start, sec.End = first+start, first+end-1
		body := strings.Join(lines[start:end], "\n")
		sec.Version = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		out = append(out, BM25Fields{ID: id, Body: body, Section: sec})
	}
	fence := ""
	for i, line := range lines {
		s := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(s, fence) && strings.Trim(s, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			sec.FullLines = false
			fence = s[:len(s)-len(strings.TrimLeft(s, s[:1]))]
			continue
		}
		if strings.HasPrefix(s, "## ") || strings.HasPrefix(s, "### ") {
			flush(i)
			start = i
			sec = Section{FullLines: true, Heading: head(strings.TrimLeft(s, "# "), 70)}
			continue
		}
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "|") || strings.HasPrefix(s, "<!--") || strings.HasPrefix(s, ">") || strings.HasPrefix(s, "#") {
			sec.FullLines = false
			continue
		}
		text := strings.TrimPrefix(s, "- ")
		sec.Facts = append(sec.Facts, FactLine{first + i, text})
		if sec.Heading != "" && utf8.RuneCountInString(s) <= 200 {
			sec.Lines = append(sec.Lines, text)
		} else {
			sec.FullLines = false
		}

	}
	flush(len(lines))
	return out
}

// BestLine 只摘录与提问有共同词的完整短行，代码块和表格仅提供位置。
func (s Section) BestLine(q string) string {
	terms := Terms(q)
	best := 0
	text := ""
	for _, line := range s.Lines {
		score := 0
		for t := range Terms(line) {
			if terms[t] > 0 {
				score++
			}
		}
		if score > best {
			best, text = score, line
		}
	}
	return text
}
