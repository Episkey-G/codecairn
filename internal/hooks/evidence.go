package hooks

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

// 将问题和原文摘录分别与已核实说法匹配。优先回答问题，再补足摘录提到的符号。
// 行号只证明对应指纹的位置，不能证明整条知识仍准确。
func evidenceFor(ws *core.Workspace, text string, h match.Hit) (string, bool, *match.Source) {
	e := h.Entry
	if !e.Verified || e.Disputed {
		return "", false, nil
	}
	if len(e.Sources) == 0 {
		return navigation(ws, text, h), false, nil
	}
	type candidate struct {
		source match.Source
		score  int
	}
	var candidates []candidate
	for _, s := range e.Sources {
		_, direct := overlap(text, s.Text+" "+s.File)
		_, support := overlap(h.Section.Excerpt, s.Text+" "+s.File)
		candidates = append(candidates, candidate{s, 2*direct + support})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	var lines []string
	point := lookup.MatchString(text) && !procedure.MatchString(text) && !strings.ContainsAny(text, "和与及、") && !strings.Contains(strings.ToLower(text), " and ")
	for _, c := range candidates {
		s := c.source
		if len(lines) > 0 && (c.score == 0 || point && c.score < candidates[0].score && !qualifier.MatchString(s.Text)) {
			continue
		}
		if s.Line == 0 {
			continue
		}
		if s.Branch != "" {
			note := fmt.Sprintf("%s:%s 包含额外条件分支，回答前请直接读取这段代码核对例外。", s.File, s.Branch)
			if s.Flow != "" {
				note = "本机代码分支（仅此范围）\n" + s.Flow + "\n"
			}
			if s.Input != "" {
				note += "同文件已核对的输入：" + core.Redact(s.Input) + "。"
			}
			return note, false, &s
		}
		lines = append(lines, fmt.Sprintf("%s:%d %s", s.File, s.Line, s.Text))
		if len(lines) == 3 {
			break
		}
	}
	if len(lines) > 0 {
		proof := strings.Join(lines, "；")
		if extra := navigation(ws, text, match.Hit{Entry: e}); extra != "" {
			proof += "；" + extra
		}
		return proof, true, nil
	}
	return sourceFor(text, e), false, nil
}

// navigation 只返回已登记源码中的符号位置。争议条目不以速览推断相关性。
func navigation(ws *core.Workspace, text string, h match.Hit) string {
	parts := []string{text, h.Section.Excerpt}
	if !h.Entry.Disputed && h.Section.Heading != "" {
		parts = append(parts, h.Entry.Gist)
	}
	for _, part := range parts {
		for _, s := range h.Entry.Symbols {
			if core.ContainsWord(part, s.Text) && index.CurrentSource(ws, s) {
				pos := fmt.Sprintf("%s:%d", s.File, s.Line)
				if s.End > s.Line {
					pos += fmt.Sprintf("-%d", s.End)
				}
				pos += " " + s.Text + "（标识符仅定位，未核实语义）"
				if len(s.Calls) > 0 && core.ContainsWord(text, s.Text) && !h.Entry.Disputed {
					pos += "，静态调用含 " + strings.Join(s.Calls[:min(len(s.Calls), 4)], "、")
				}
				return pos
			}
		}
	}
	return ""
}

// 仅将仍有效的独立说法交给渲染器。只要有一项失效，就不能再复用整段速览。
func factHit(ws *core.Workspace, text string, h match.Hit, st fresh.EntryStatus) (match.Hit, bool) {
	if len(h.Entry.Sources) == 0 {
		return h, false
	}
	old := h.Entry
	e := *old
	h.Entry = &e
	e.Sources = nil
	partial := old.Disputed || st.Status == fresh.Changed
	for _, f := range fresh.Facts(ws, old, st) {
		s := f.Source
		if !f.Usable() {
			partial = true
			continue
		}
		if s.Resolved {
			partial = true
		}
		if s.Symbol != "" {
			if !core.ContainsWord(text, s.Symbol) && !core.ContainsWord(h.Section.Excerpt, s.Symbol) {
				continue
			}
			if s.Resolved {
				partial = true
				s.Text += "（本机声明已消歧）"
			} else {
				s.Text += "（本机声明）"
			}
		}
		e.Sources = append(e.Sources, s)
	}
	if partial {
		e.Gist = ""
		e.Title = e.ID
		e.Short = ""
		h.Section.Excerpt = ""
		h.Section.Lines = nil
		h.Section.Heading = ""
		if len(e.Sources) > 0 {
			e.Verified = true
			e.Disputed = false
		}
	}
	return h, partial
}
