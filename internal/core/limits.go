package core

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// SetTriageLimits 改 codecairn.yml 里的 triage.max_usd_per_run（0 不限）和 triage.max_items（0 只按花费停），只写变了的那项。
// 按文本改，注释和其他设置原样保留；改完的内容先解析一遍，确认只有这两项变了才写文件。
func (ws *Workspace) SetTriageLimits(usd float64, items int) error {
	if math.IsNaN(usd) || usd < 0 || usd > 1000 {
		return Errorf("花费上限要在 0 到 1000 美元之间（0 表示不限）")
	}
	if items < 0 {
		return Errorf("条数上限不能小于 0（0 表示不限）")
	}
	path := filepath.Join(ws.Root, ConfigName)
	orig, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	want := DefaultSettings()
	if err := yaml.Unmarshal(orig, &want); err != nil {
		return Errorf("%s 写得不对：%v", path, err)
	}
	text := string(orig)
	usdText := strconv.FormatFloat(usd, 'f', -1, 64)
	if want.Triage.MaxUSDPerRun != usd {
		text = setYAMLScalar(text, "triage", "max_usd_per_run", usdText)
	}
	if want.Triage.MaxItems != items {
		text = setYAMLScalar(text, "triage", "max_items", strconv.Itoa(items))
	}
	want.Triage.MaxUSDPerRun, want.Triage.MaxItems = usd, items
	got := DefaultSettings()
	if err := yaml.Unmarshal([]byte(text), &got); err != nil || !reflect.DeepEqual(got, want) {
		return Errorf("没能自动改 %s，文件没动。请手动在 triage 下写 max_usd_per_run: %s、max_items: %d", Display(path), usdText, items)
	}
	if text != string(orig) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return err
		}
	}
	ws.Settings.Triage.MaxUSDPerRun, ws.Settings.Triage.MaxItems = usd, items
	return nil
}

var yamlPairRe = regexp.MustCompile(`^("[^"\n]*"|'[^'\n]*'|[\w.-]+)([ \t]*:)([ \t]*)("[^"\n]*"|'[^'\n]*'|[^\s,#{}\[\]]+)?`)

// setYAMLScalar 把 section.key 的值换成 val：键在就换值，不在就加一行，段不在就加在文件末尾。
// 遇到认不出的写法（锚点、别名等）可能改不对，调用方要重新解析确认。
func setYAMLScalar(text, section, key, val string) string {
	var doc yaml.Node
	_ = yaml.Unmarshal([]byte(text), &doc)
	var secKey, sec *yaml.Node
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		secKey, sec = yamlChild(doc.Content[0], section)
	}
	if secKey == nil {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		return text + "\n" + section + ":\n  " + key + ": " + val + "\n"
	}
	if k, _ := yamlChild(sec, key); k != nil {
		at := yamlOffset(text, k)
		m := yamlPairRe.FindStringSubmatchIndex(text[at:])
		if m == nil {
			return text
		}
		if m[8] >= 0 {
			return text[:at+m[8]] + val + text[at+m[9]:]
		}
		return text[:at+m[5]] + " " + val + text[at+m[5]:]
	}
	if sec.Kind == yaml.MappingNode && sec.Style&yaml.FlowStyle != 0 {
		at := yamlOffset(text, sec) + 1
		sep := ""
		if len(sec.Content) > 0 {
			sep = ", "
		}
		return text[:at] + key + ": " + val + sep + text[at:]
	}
	// 块写法（或只有 `triage:` 一行）：插在段名下一行，缩进跟已有的子项
	indent := "  "
	if sec.Kind == yaml.MappingNode && len(sec.Content) > 0 {
		indent = strings.Repeat(" ", sec.Content[0].Column-1)
	}
	at := yamlOffset(text, secKey)
	if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
		at += i + 1
	} else {
		text += "\n"
		at = len(text)
	}
	return text[:at] + indent + key + ": " + val + "\n" + text[at:]
}

// yamlChild 在映射节点里找一个键，返回键和值两个节点；没有时都是 nil。
func yamlChild(n *yaml.Node, key string) (k, v *yaml.Node) {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i], n.Content[i+1]
		}
	}
	return nil, nil
}

// yamlOffset 是节点在 text 里的字节位置（yaml 的列按字符数，不是字节数）。
func yamlOffset(text string, n *yaml.Node) int {
	at := 0
	for l := 1; l < n.Line; l++ {
		i := strings.IndexByte(text[at:], '\n')
		if i < 0 {
			return len(text)
		}
		at += i + 1
	}
	col := 1
	for i := range text[at:] {
		if col == n.Column {
			return at + i
		}
		col++
	}
	return len(text)
}
