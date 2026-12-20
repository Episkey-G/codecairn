package lint

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Episkey-G/codecairn/internal/core"
)

// 跨条目对照具体值：同一个键（反引号里的配置项、字段名）在不同条目里写了不同的值，至少有一条过时或说的是两回事。
// 不调模型，只看同一行里的“键 → 值”。

var (
	keyRe = regexp.MustCompile("`([A-Za-z_][A-Za-z0-9_.\\-]{3,63})`")
	// 值：URL、IP[:端口]，或紧跟在键后面的 = / : / 是 / 为 + 数字或 true/false
	valURLRe  = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `（）()，。；、]+`)
	valIPRe   = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{2,5})?\b`)
	assignRe  = regexp.MustCompile("`([A-Za-z_][A-Za-z0-9_.\\-]{3,63})`\\s*(?:=|:|：|是|为|默认|默认是|默认为)\\s*`?(-?\\d+(?:\\.\\d+)?|true|false)`?\\b")
	historyRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2} 前为`)
)

// identifierLike 排除普通英文词：要有下划线、点、连字符或驼峰。
func identifierLike(k string) bool {
	if strings.ContainsAny(k, "_.-") {
		return true
	}
	for i := 1; i < len(k); i++ {
		if k[i] >= 'A' && k[i] <= 'Z' && k[i-1] >= 'a' && k[i-1] <= 'z' {
			return true
		}
	}
	return false
}

type valueSite struct{ where, value, line string }

// keyValues 取一篇条目里“键 → 值”的说法：一行只有一个键、一个具体值时才算，免得把同一行里的两件事配错对。
// 争议区、历史值（“某日前为”）和代码块不算。
func keyValues(text string) map[string][]string {
	out := map[string][]string{}
	body := core.BodyOf(text)
	fence, skip := false, false
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			fence = !fence
			continue
		}
		if strings.HasPrefix(t, "## ") || strings.HasPrefix(t, "### ") {
			skip = strings.Contains(t, "有出入") || strings.Contains(t, "历史") || strings.Contains(t, "冲突")
			continue
		}
		if fence || skip || historyRe.MatchString(t) {
			continue
		}
		if m := assignRe.FindStringSubmatch(t); m != nil && identifierLike(m[1]) {
			out[m[1]] = appendUniq(out[m[1]], m[2])
			continue
		}
		keys := map[string]bool{}
		for _, m := range keyRe.FindAllStringSubmatch(t, -1) {
			if identifierLike(m[1]) && valIPRe.FindString(m[1]) == "" {
				keys[m[1]] = true
			}
		}
		vals := append(valURLRe.FindAllString(t, -1), valIPRe.FindAllString(t, -1)...)
		vals = dedupeContained(vals)
		if len(keys) != 1 || len(vals) != 1 {
			continue
		}
		for k := range keys {
			out[k] = appendUniq(out[k], strings.TrimRight(vals[0], ".,;:!?"))
		}
	}
	return out
}

func appendUniq(xs []string, v string) []string {
	for _, x := range xs {
		if x == v {
			return xs
		}
	}
	return append(xs, v)
}

func dedupeContained(vals []string) []string {
	var out []string
	for _, v := range vals {
		inside := false
		for _, o := range vals {
			if o != v && strings.Contains(o, v) {
				inside = true
				break
			}
		}
		if !inside {
			out = appendUniq(out, v)
		}
	}
	return out
}

// valueConflicts 是跨条目（同一个知识库内）同一个键写了不同值的地方。被取代、已退役的条目不算。
func valueConflicts(entries []*core.Entry) []Finding {
	sites := map[string][]valueSite{}
	for _, e := range entries {
		switch e.S("status") {
		case "superseded", "retired":
			continue
		}
		data, err := os.ReadFile(e.Path)
		if err != nil {
			continue
		}
		for k, vs := range keyValues(string(data)) {
			if len(vs) != 1 { // 同一篇里一个键对多个值（各环境各一个）：说的是几件事，不拿来比
				continue
			}
			sites[k] = append(sites[k], valueSite{where: e.Pack + "/" + e.ID, value: vs[0]})
		}
	}
	keys := make([]string, 0, len(sites))
	for k := range sites {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Finding
	for _, k := range keys {
		ss := sites[k]
		byVal := map[string][]string{}
		for _, s := range ss {
			byVal[s.value] = appendUniq(byVal[s.value], s.where)
		}
		if len(byVal) < 2 {
			continue
		}
		vals := make([]string, 0, len(byVal))
		for v := range byVal {
			vals = append(vals, v)
		}
		sort.Strings(vals)
		var parts []string
		for _, v := range vals {
			parts = append(parts, fmt.Sprintf("%s 写的是 %s", strings.Join(byVal[v], "、"), v))
		}
		out = append(out, Finding{Warn, byVal[vals[0]][0], fmt.Sprintf("`%s` 在几条里的值不一样：%s。核对哪个是现在的值，改掉旧的（旧值写成“某日前为 …”留在句末）；说的是不同环境就在句子里写明", k, strings.Join(parts, "；")), "value-conflict"})
	}
	return out
}

// BigEntryChars 以上的条目，开头要有“## 当前结论”：Agent 先读前几十行就能答大部分问题，其余按小节找。
const BigEntryChars = 8000

func bigEntries(entries []*core.Entry) []Finding {
	var out []Finding
	for _, e := range entries {
		data, err := os.ReadFile(e.Path)
		if err != nil {
			continue
		}
		body := core.BodyOf(string(data))
		n := utf8.RuneCountInString(body)
		if n <= BigEntryChars || HasSummary(body) {
			continue
		}
		out = append(out, Finding{Warn, e.Pack + "/" + e.ID, fmt.Sprintf("正文 %d 字，开头没有“## 当前结论”：Agent 要读很多才找得到结论。在速览后加一节当前结论（30 行以内，最常用的结论和现在的值在前），细节留在下面的小节里", n), "big-entry"})
	}
	return out
}

// HasSummary 是正文前 40 行里有没有“## 当前结论”。
func HasSummary(body string) bool {
	lines := strings.SplitN(body, "\n", 41)
	if len(lines) > 40 {
		lines = lines[:40]
	}
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "## 当前结论") {
			return true
		}
	}
	return false
}
