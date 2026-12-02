package core

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// Map 是保序的 YAML 映射。条目 frontmatter 里键的顺序有意义（旧写法锚点的顺序取决于 watch_paths 的书写顺序），
// 所以不用 Go 的 map 直接解析。
type Map struct {
	Keys []string
	Vals map[string]any
}

// Get 取值；m 为 nil 时返回 nil。
func (m *Map) Get(k string) any {
	if m == nil {
		return nil
	}
	return m.Vals[k]
}

// Has 判断键是否存在（值为 null 也算存在）。
func (m *Map) Has(k string) bool {
	if m == nil {
		return false
	}
	_, ok := m.Vals[k]
	return ok
}

// fromNode 把 yaml.Node 转成 *Map / []any / string / nil。标量一律保留原文（日期写 2026-12-02 就得到 "2026-12-02"）。
func fromNode(n *yaml.Node) any {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil
		}
		return fromNode(n.Content[0])
	case yaml.MappingNode:
		m := &Map{Vals: map[string]any{}}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			if _, dup := m.Vals[k]; !dup {
				m.Keys = append(m.Keys, k)
			}
			m.Vals[k] = fromNode(n.Content[i+1])
		}
		return m
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			out = append(out, fromNode(c))
		}
		return out
	case yaml.AliasNode:
		if n.Alias != nil {
			return fromNode(n.Alias)
		}
		return nil
	default:
		if n.Tag == "!!null" {
			return nil
		}
		return n.Value
	}
}

// ParseYAMLMap 解析 YAML 文本，顶层必须是映射。
func ParseYAMLMap(text string) (*Map, error) {
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(text), &n); err != nil {
		return nil, err
	}
	v := fromNode(&n)
	if v == nil {
		return &Map{Vals: map[string]any{}}, nil
	}
	m, ok := v.(*Map)
	if !ok {
		return nil, errNotMapping
	}
	return m, nil
}

var errNotMapping = &Error{Msg: "顶层必须是映射"}

// Str 把标量转成字符串；不是标量（或为 nil）时 ok=false。
func Str(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// PyStr 给人看的值：nil 写成 None（和旧实现的输出保持一致），列表、映射用 YAML 风格的简写。
func PyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, PyStr(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *Map:
		// 多半是没加引号、含“: ”的文字被 YAML 当成了映射（如 `[Channel: <域名>]`）：按原样还原成 `键: 值`
		parts := make([]string, 0, len(x.Keys))
		for _, k := range x.Keys {
			if v := x.Vals[k]; v == nil {
				parts = append(parts, k+":")
			} else {
				parts = append(parts, k+": "+PyStr(v))
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

// AsList 把单个值或列表统一成字符串列表；nil 得到空列表。
func AsList(v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			out = append(out, PyStr(e))
		}
		return out
	default:
		return []string{PyStr(x)}
	}
}

// AsMap 取映射；不是映射时返回空映射。
func AsMap(v any) *Map {
	if m, ok := v.(*Map); ok {
		return m
	}
	return &Map{Vals: map[string]any{}}
}

// Truthy 对应旧实现里的 `if x:`：nil、空串、空列表、空映射为假。
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case *Map:
		return len(x.Keys) > 0
	}
	return true
}
