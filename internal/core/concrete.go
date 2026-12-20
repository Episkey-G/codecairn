package core

import (
	"regexp"
	"strings"
)

// 具体值：URL、IP（可带端口）、反引号里的代码。转述时最容易被改写或丢掉，丢了以后 Agent 就得重新去找。
var (
	urlRe      = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `（）()，。；、]+`)
	ipRe       = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{2,5})?\b`)
	backtickRe = regexp.MustCompile("`([^`\n]{2,120})`")
)

// Concrete 按出现顺序取出文本里的具体值（去重）。打码过的片段不算。
func Concrete(text string) []string {
	type hit struct {
		at int
		s  string
	}
	var hits []hit
	add := func(re *regexp.Regexp, group int) {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			s := text[m[2*group]:m[2*group+1]]
			if group == 0 { // URL、IP 后面紧跟的标点不算值；反引号里的原样保留（`2002:` 就是 2002:）
				s = strings.TrimRight(s, ".,;:!?")
			}
			if s != "" && !strings.Contains(s, "已打码") {
				hits = append(hits, hit{m[0], s})
			}
		}
	}
	add(urlRe, 0)
	add(ipRe, 0)
	add(backtickRe, 1)
	// 按位置排序，被更长的值包含的短值（URL 里的 IP）去掉
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0 && hits[j].at < hits[j-1].at; j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, h := range hits {
		if seen[h.s] {
			continue
		}
		covered := false
		for _, o := range hits {
			if o.s != h.s && len(o.s) > len(h.s) && strings.Contains(o.s, h.s) {
				covered = true
				break
			}
		}
		if !covered {
			seen[h.s] = true
			out = append(out, h.s)
		}
	}
	return out
}

// Addresses 只取 URL 和 IP：证据栏里常是整段代码，反引号配对靠不住，里面的标识符多半也不是要记的值。
func Addresses(text string) []string {
	var out []string
	for _, v := range Concrete(text) {
		if urlRe.MatchString(v) || ipRe.FindString(v) == v {
			out = append(out, v)
		}
	}
	return out
}

// MissingConcrete 是 sources 里出现、却没有原样出现在 sentence 里的具体值。
func MissingConcrete(sentence string, sources ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, src := range sources {
		for _, v := range Concrete(src) {
			if seen[v] || strings.Contains(sentence, v) {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// KeepConcrete 把转述时丢掉的具体值原样补回句末：“……（原文：`a`、`b`）”。claim 里的所有具体值都算，
// evidence 里只算 URL 和 IP（实测证据栏补回的反引号片段大多没用）。值先打码，不把密钥带进条目。
func KeepConcrete(sentence, claim, evidence string) string {
	miss := MissingConcrete(sentence, claim)
	for _, v := range Addresses(evidence) {
		if !strings.Contains(sentence, v) && !contains(miss, v) {
			miss = append(miss, v)
		}
	}
	if len(miss) == 0 {
		return sentence
	}
	parts := make([]string, 0, len(miss))
	for _, v := range miss {
		v = Redact(v)
		if strings.Contains(v, "已打码") {
			continue
		}
		parts = append(parts, "`"+v+"`")
	}
	if len(parts) == 0 {
		return sentence
	}
	return strings.TrimRight(sentence, "。 ") + "（原文：" + strings.Join(parts, "、") + "）"
}

// WithHistory 是替换说法时的新句：旧句里有、新句里没有的具体值记在句末，“……（2026-12-14 前为 `10.10.10.10`）”。
// 被取代的值留在条目里，Agent 在日志或旧配置里看到它时能认出是旧值；整句历史仍在 log.md。
func WithHistory(oldSentence, newSentence, date string) string {
	gone := MissingConcrete(newSentence, oldSentence)
	var parts []string
	for _, v := range gone {
		if strings.Contains(Redact(v), "已打码") {
			continue
		}
		parts = append(parts, "`"+v+"`")
	}
	if len(parts) == 0 {
		return newSentence
	}
	tail := "（" + date + " 前为 " + strings.Join(parts, "、") + "）"
	if strings.Contains(newSentence, tail) {
		return newSentence
	}
	return strings.TrimRight(newSentence, "。 ") + tail
}
