package scaffold

import (
	"encoding/json"
	"strings"

	"gopkg.in/yaml.v3"
)

// scalar 是写进 frontmatter 的一个值：原样能读回来就不加引号，否则加双引号（“: ”、#、{}、开头的 - ? 之类）。
func scalar(s string) string {
	var back struct{ V string }
	if yaml.Unmarshal([]byte("v: "+s), &back) == nil && back.V == s {
		return s
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// flow 是行内列表 [a, "b: c"]：每个元素在流式列表里读回来不一样就加引号（{}、[]、逗号、? 和 # 都会出事）。
func flow(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = x
		var back []string
		if strings.ContainsAny(x, ",[]{}\"'") || yaml.Unmarshal([]byte("["+x+"]"), &back) != nil || len(back) != 1 || back[0] != x {
			b, _ := json.Marshal(x)
			q[i] = string(b)
		}
	}
	return "[" + strings.Join(q, ", ") + "]"
}
