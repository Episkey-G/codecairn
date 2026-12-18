package index

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/match"
	"gopkg.in/yaml.v3"
)

// 只对可机械比较的常量做选择。变量、表达式、运行时配置、字符串和注释不参与裁决。
var literal = regexp.MustCompile(`^(?:0|[1-9][0-9]*|true|false)$`)
var assignment = regexp.MustCompile("([A-Za-z_][A-Za-z_0-9]*)[`* ]*(?:=|:|：)[`* ]*(true|false|[0-9]+)(?:$|[[:space:]`，。；,;])")
var privateName = regexp.MustCompile(`(?i)password|passwd|secret|credential|token|api_?key|private_?key|access_?key`)

type declaration struct {
	name, value string
	line        int
}

// 同名声明即使只有一处可求值也必须保留，避免在多个来源中误选。
func declarations(path string, data []byte) []declaration {
	var out []declaration
	switch filepath.Ext(path) {
	case ".go":
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, path, data, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		for _, item := range f.Decls {
			d, ok := item.(*ast.GenDecl)
			if !ok || d.Tok != token.CONST && d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				v := spec.(*ast.ValueSpec)
				for _, n := range v.Names {
					line := set.PositionFor(n.Pos(), false).Line
					value := ""
					if d.Tok == token.CONST && len(v.Names) == 1 && len(v.Values) == 1 && set.PositionFor(v.End(), false).Line == line {
						switch x := v.Values[0].(type) {
						case *ast.BasicLit:
							if x.Kind == token.INT {
								value = x.Value
							}
						case *ast.Ident:
							if x.Name == "true" || x.Name == "false" {
								value = x.Name
							}
						}
					}
					out = append(out, declaration{n.Name, value, line})
				}
			}
		}
	case ".yaml", ".yml":
		dec := yaml.NewDecoder(bytes.NewReader(data))
		var doc, extra yaml.Node
		if dec.Decode(&doc) != nil || len(doc.Content) != 1 || dec.Decode(&extra) != io.EOF {
			return nil
		}
		root := doc.Content[0]
		if root.Kind != yaml.MappingNode || root.Style != 0 || root.Anchor != "" {
			return nil
		}
		seen := map[string]bool{}
		for i := 0; i < len(root.Content); i += 2 {
			k, v := root.Content[i], root.Content[i+1]
			if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || seen[k.Value] {
				return nil
			}
			seen[k.Value] = true
			val := ""
			if k.Line == v.Line && v.Style == 0 && v.Anchor == "" && (v.Tag == "!!int" || v.Tag == "!!bool") && literal.MatchString(v.Value) {
				val = v.Value
			}
			out = append(out, declaration{k.Value, val, k.Line})
		}
	case ".json":
		dec := json.NewDecoder(bytes.NewReader(data))
		if t, err := dec.Token(); err != nil || t != json.Delim('{') {
			return nil
		}
		for dec.More() {
			t, err := dec.Token()
			if err != nil {
				return nil
			}
			key, ok := t.(string)
			if !ok {
				return nil
			}
			start := dec.InputOffset()
			var v json.RawMessage
			if dec.Decode(&v) != nil {
				return nil
			}
			line := bytes.Count(data[:dec.InputOffset()], []byte("\n")) + 1
			val := ""
			if literal.Match(v) && !bytes.Contains(data[start:dec.InputOffset()], []byte("\n")) {
				val = string(v)
			}
			out = append(out, declaration{key, val, line})
		}
		if _, err := dec.Token(); err != nil {
			return nil
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil
		}
	}
	return out
}

func assignmentValues(text string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, m := range assignment.FindAllStringSubmatch(text, -1) {
		if out[m[1]] == nil {
			out[m[1]] = map[string]bool{}
		}
		out[m[1]][m[2]] = true
	}
	return out
}

// derive 只考察知识正文点名的标识符和已登记的具体路径。命中一条声明只证明其字面值。
func derive(ws *core.Workspace, e *core.Entry) []match.Source {
	if e.S("status") != "verified" {
		return nil
	}
	main, contrast, _ := strings.Cut(e.Body(), "## 有出入（待复核）")
	values := assignmentValues(main)
	other := assignmentValues(contrast)
	names := map[string]bool{}
	for _, n := range core.Identifiers(main, 60) {
		names[n] = true
	}
	for n := range values {
		names[n] = true
	}
	if len(names) == 0 {
		return nil
	}
	seen := map[string]bool{}
	count := map[string]int{}
	var src []match.Source
	for _, a := range e.Anchors {
		if a.Verified == "" {
			continue
		}
		for _, path := range append(append([]string{}, a.Paths...), a.Watch...) {
			file := a.Repo + ":" + path
			switch filepath.Ext(path) {
			case ".yaml", ".yml", ".go", ".json":
			default:
				continue
			}
			if seen[file] || strings.ContainsAny(path, "*?[") {
				continue
			}
			seen[file] = true
			b := sourceFile(ws, file)
			if len(b) == 0 {
				continue
			}
			lines := bytes.Split(b, []byte("\n"))
			for _, d := range declarations(path, b) {
				if !names[d.name] || privateName.MatchString(d.name) {
					continue
				}
				count[d.name]++
				if !literal.MatchString(d.value) {
					continue
				}
				key := d.name
				s := match.Source{File: file, Line: d.line, Text: key + " = " + d.value, Symbol: key, ID: fmt.Sprintf("%x", sha256.Sum256([]byte(file+"\x00"+key))), Digest: fmt.Sprintf("%x", sha256.Sum256(b)), LineHash: LineHash(lines[d.line-1])}
				if len(values[key])+len(other[key]) > 0 && !values[key][d.value] && !other[key][d.value] {
					s.Blocked = true
				}
				if core.ContainsWord(contrast, key) && len(other[key]) == 0 {
					s.Blocked = true
				}
				s.Resolved = !s.Blocked && (len(values[key]) > 1 || len(other[key]) > 0)
				src = append(src, s)
			}
		}
	}
	out := src[:0]
	for _, s := range src {
		if count[s.Symbol] == 1 {
			out = append(out, s)
		}
	}
	return out
}

// isolateDisputes 只在每条异议都能绑定到确定的键时，允许不相交的独立说法继续使用。
// 没有来源、无法确定主题的自然语言异议不会触发自动选边。
func isolateDisputes(body string, sources []match.Source, records []receipt) {
	main, tail, ok := strings.Cut(body, "## 有出入（待复核）")
	if !ok {
		return
	}
	affected := map[string]bool{}
	targets := map[string]bool{}
	for _, s := range strings.Split(tail, "\n") {
		line := strings.TrimSpace(s)
		if line == "" || strings.HasPrefix(line, ">") {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			break
		}
		if !strings.HasPrefix(line, "- ") {
			return
		}
		claim, _, _ := strings.Cut(strings.TrimPrefix(line, "- "), "（20")
		pairs := assignmentValues(claim)
		if len(pairs) > 0 {
			for key := range pairs {
				affected[key] = true
			}
			continue
		}
		// 不按关键词猜测自然语言争议的范围，需回执、原句和证据关系全部唯一。
		var hits []string
		for _, r := range records {
			if r.Action != "dispute" || r.Claim != claim || !strings.Contains(line, "来自 "+r.Card+"；") || strings.Count(main, r.Old) != 1 {
				continue
			}
			for _, proof := range sources {
				if proof.Text == r.Old {
					hits = append(hits, r.Old)
				}
			}
		}
		if len(hits) != 1 {
			return
		}
		targets[hits[0]] = true
	}
	if len(targets)+len(affected) == 0 {
		return
	}
	for i, s := range sources {
		if s.Symbol != "" {
			continue
		}
		if len(affected) > 0 && len(assignmentValues(s.Text)) == 0 {
			continue
		}
		independent := !targets[s.Text]
		for k := range affected {
			if core.ContainsWord(s.Text, k) {
				independent = false
			}
		}
		sources[i].Independent = independent
	}
}

// 重复的简单键值仅在同一小节内比较；示例代码、环境小节和自由文本不做推断。
var standaloneValue = regexp.MustCompile("^[`* ]*([A-Za-z_][A-Za-z_0-9]*)[`* ]*(?:=|:|：)[`* ]*(true|false|[0-9]+)[`* 。]*$")

func conflictingValues(body string) bool {
	for _, part := range match.Sections("", body, 1) {
		seen := map[string]string{}
		for _, row := range part.Section.Facts {
			pair := standaloneValue.FindStringSubmatch(row.Text)
			if pair == nil {
				continue
			}
			if v, ok := seen[pair[1]]; ok && v != pair[2] {
				return true
			}
			seen[pair[1]] = pair[2]
		}
	}
	return false
}
