package hooks

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"

	"github.com/Episkey-G/codecairn/internal/match"
)

var numbered = regexp.MustCompile(`^\d+\. `)
var lookup = regexp.MustCompile(`(?i)多少|哪[里个]|在哪|什么值|默认|上限|下限|\b(where|which|how many|how much|default|limit)\b`)
var verification = regexp.MustCompile(`(?i)验证|查证|验收|检查清单|\b(verify|verification|validate|validation|checklist|tests?)\b`)
var procedure = regexp.MustCompile(`(?i)步骤|流程|顺序|哪些地方|怎么改|如何改|怎么做|\b(steps?|procedure|walkthrough)\b`)
var qualifier = regexp.MustCompile(`(?i)例外|除非|不适用|仅当|只在|前提|但[是，]|注意|否则|\b(except|unless|only if|however|otherwise)\b`)

// Focus a point lookup only when a complete line answers it. Keep conditions
// together with the answer and never turn a partial list into a procedure.
func focus(q string, s *match.Section) string {
	if len(s.Lines) < 2 || !s.FullLines {
		return ""
	}
	if verification.MatchString(q) && verification.MatchString(s.Heading) && !numbered.MatchString(s.Lines[0]) {
		s.Excerpt = strings.Join(s.Lines, "\n  ")
		return "@checks"
	}
	if procedure.MatchString(q) {
		if s.Excerpt == "" && strings.HasPrefix(s.Lines[0], "1. ") {
			s.Excerpt = s.Lines[0]
		}
		return ""
	}
	if s.Excerpt == "" || !lookup.MatchString(q) {
		return ""
	}
	_, best := overlap(q, s.Excerpt)
	if best == 0 {
		return ""
	}
	var chosen []string
	var key string
	for i, line := range s.Lines {
		_, score := overlap(q, line)
		if score >= best || qualifier.MatchString(line) {
			chosen = append(chosen, line)
			key += fmt.Sprintf(".%d", i)
		}
	}
	if len(chosen) == len(s.Lines) {
		return ""
	}
	s.Excerpt = strings.Join(chosen, "\n  ")
	s.FullLines = false
	return "@selection" + key
}

// A small bilingual vocabulary for the directory only. It never promotes a
// loose match to a route hit, changes thresholds, or supplies a factual value.
var glossary = map[string]string{
	"retry": "重试", "retries": "重试", "threshold": "阈值", "default": "默认", "limit": "上限 限制", "limited": "限制 上限", "size": "大小 长度",
	"timeout": "超时", "cache": "缓存", "session": "会话", "request": "请求", "response": "响应", "error": "错误", "failed": "失败 出错", "failure": "失败", "handler": "处理函数",
	"event": "事件", "adapter": "适配", "assistant": "助手 agent", "interface": "接口", "register": "注册", "support": "支持 接入", "configuration": "配置", "config": "配置",
	"file": "文件", "directory": "目录", "path": "路径", "upload": "上传", "download": "下载", "delete": "删除", "reset": "重置", "database": "数据库", "index": "索引",
	"query": "查询", "search": "搜索", "match": "匹配", "score": "打分 分数", "routing": "路由", "weight": "权重", "filter": "过滤", "sort": "排序", "order": "顺序 保序",
	"encoding": "编码", "text": "文本", "character": "字符", "bytes": "字节", "comments": "注释", "key": "键名", "parse": "解析", "update": "更新", "write": "写入",
}

func directoryTerms(text string) string {
	var b strings.Builder
	b.WriteString(text)
	for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return r < 'a' || r > 'z' }) {
		if extra := glossary[word]; extra != "" {
			b.WriteString(" " + extra)
		}
	}
	return b.String()
}

var acronym = regexp.MustCompile(`\b[A-Z][A-Z0-9]{2,}\b`)
var explicitSymbol = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*[a-z](?:[A-Z]|_)[A-Za-z0-9_]+`)

func mentionsSymbols(q string, h match.Hit) bool {
	if excludedExample(q, h.Section.Excerpt) {
		return false
	}
	for _, name := range append(explicitSymbol.FindAllString(q, -1), acronym.FindAllString(q, -1)...) {
		if core.ContainsWord(h.Section.Excerpt, name) || core.ContainsWord(h.Entry.Gist, name) || core.ContainsWord(h.Entry.Title, name) {
			continue
		}
		found := false
		for _, s := range h.Entry.Sources {
			if core.ContainsWord(s.Text, name) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func catalogDetail(ws *core.Workspace, text, terms string, hit match.Hit, st fresh.EntryStatus) string {
	if st.Status != "" && st.Status != fresh.Fresh || fresh.UnverifiableAge(&st, time.Now()) > 0 {
		return ""
	}
	h, partial := factHit(ws, terms, hit, st)
	if partial || !mentionsSymbols(text, h) {
		return ""
	}
	_, relevance := overlap(terms, h.Entry.Gist+" "+h.Section.Excerpt+" "+h.Entry.Title)
	if relevance < 2 {
		return ""
	}
	extract := h.Section.Excerpt
	label := "相关条款"
	if extract == "" || numbered.MatchString(extract) && !lookup.MatchString(text) {
		extract = h.Entry.Gist
		label = "速览"
	}
	if _, n := overlap(terms, extract); n == 0 {
		return ""
	}
	loc, ok, _ := evidenceFor(ws, terms, h)
	if !ok {
		return ""
	}
	return "\n  指纹定位：" + loc + "\n  " + label + "：" + extract
}
