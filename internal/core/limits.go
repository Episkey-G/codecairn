package core

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// DefaultUSDPerDay 是没写 triage.max_usd_per_day 时的每天花费上限（美元）。
const DefaultUSDPerDay = 2.0

type dayLimit struct {
	Triage struct {
		MaxUSDPerDay *float64 `yaml:"max_usd_per_day"`
	} `yaml:"triage"`
}

// MaxUSDPerDay 是这台机器一天（按 SystemZone）里自动分诊和过期条目复核最多花多少美元，所有知识库合计，0 不限。
// 写在用户配置的 triage.max_usd_per_day：花的是使用者自己的钱，不放进可能多人共用的知识库配置。
func MaxUSDPerDay() float64 {
	data, _ := os.ReadFile(UserConfigPath())
	var c dayLimit
	if yaml.Unmarshal(data, &c) != nil || c.Triage.MaxUSDPerDay == nil {
		return DefaultUSDPerDay
	}
	return *c.Triage.MaxUSDPerDay
}

// SystemZone 是电脑的系统时区，不看 TZ 环境变量：终端里的 TZ 可能和系统不一样，而 launchd、cron 起的后台任务用系统时区。
// 按天、按月的花费都用它分天，页面、手动运行和后台任务才算得一致。没有 /etc/localtime 时用进程的时区。
func SystemZone() *time.Location {
	data, err := os.ReadFile("/etc/localtime")
	if err != nil {
		return time.Local
	}
	loc, err := time.LoadLocationFromTZData("Local", data)
	if err != nil {
		return time.Local
	}
	return loc
}

// SetMaxUSDPerDay 改用户配置里的 triage.max_usd_per_day（0 不限）。按文本改，注释和其他设置原样保留。
func SetMaxUSDPerDay(usd float64) error {
	if math.IsNaN(usd) || usd < 0 || usd > 1000 {
		return Errorf("花费上限要在 0 到 1000 美元之间（0 表示不限）")
	}
	val := strconv.FormatFloat(usd, 'f', -1, 64)
	return editYAML(UserConfigPath(), "max_usd_per_day", val)
}

// SetTriageMaxItems 改 codecairn.yml 里的 triage.max_items（0 只按花费停）。
func (ws *Workspace) SetTriageMaxItems(n int) error {
	if n < 0 {
		return Errorf("条数上限不能小于 0（0 表示不限）")
	}
	if n == ws.Settings.Triage.MaxItems {
		return nil
	}
	if err := editYAML(filepath.Join(ws.Root, ConfigName), "max_items", strconv.Itoa(n)); err != nil {
		return err
	}
	ws.Settings.Triage.MaxItems = n
	return nil
}

// editYAML 把 path 里的 triage.key 改成 val，文件不存在就新建。改完先解析一遍，确认只有这一项变了才写。
func editYAML(path, key, val string) error {
	orig, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	parse := func(text string) (map[string]any, any, error) {
		m := map[string]any{}
		if err := yaml.Unmarshal([]byte(text), &m); err != nil {
			return nil, nil, err
		}
		sec, _ := m["triage"].(map[string]any)
		v := sec[key]
		delete(sec, key)
		if len(sec) == 0 {
			delete(m, "triage")
		}
		return m, v, nil
	}
	before, _, err := parse(string(orig))
	if err != nil {
		return Errorf("%s 写得不对：%v", path, err)
	}
	text := setYAMLScalar(string(orig), "triage", key, val)
	after, got, err := parse(text)
	if err != nil || !reflect.DeepEqual(before, after) || fmt.Sprint(got) != val {
		return Errorf("没能自动改 %s，文件没动。请手动在 triage 下写 %s: %s", Display(path), key, val)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

// OldRunLimit 表示 codecairn.yml 里还写着已经去掉的 triage.max_usd_per_run（每次运行的上限）。
func (ws *Workspace) OldRunLimit() bool {
	data, _ := os.ReadFile(filepath.Join(ws.Root, ConfigName))
	var c struct {
		Triage map[string]any `yaml:"triage"`
	}
	_ = yaml.Unmarshal(data, &c)
	_, ok := c.Triage["max_usd_per_run"]
	return ok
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
