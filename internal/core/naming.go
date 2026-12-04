package core

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// 条目命名规范。一个条目有三个名字，各管一件事：
//
//	id     文件名，<系统前缀>-<对象>-<主题>，给机器、链接和日志用，定下来就尽量不改；
//	name   短名（中文 10 字左右），列表、搜索和分组里给人看；
//	title  一句话说清范围和结论，hook 提示、brief、review 里用。
//
// 改 id 用 codecairn mv：旧 id 进 aliases，check、stamp、find、界面和报表遇到旧 id 都解析到新条目，
// 所以日志和回放题里的历史 id 不用改写。

// Naming 是 codecairn.yml 里的 naming 段。
//
//	naming:
//	  packs:
//	    payments:
//	      prefix: pay
//	      subjects: {refund: 退款, ledger: 账本}
type Naming struct {
	// MaxLen 是 id 的最大长度，默认 32
	MaxLen int `yaml:"max_len"`
	// Packs 是每个包的系统前缀和对象词表；没写的包只检查格式和长度
	Packs map[string]PackNaming `yaml:"packs"`
}

// PackNaming 是一个包的命名约定。
type PackNaming struct {
	// Prefix 是本包条目 id 的第一段，跨包唯一，提示里一眼看出是哪个系统
	Prefix string `yaml:"prefix"`
	// Subjects 是对象词表：id 的第二段 → 分组显示名
	Subjects map[string]string `yaml:"subjects"`
}

var idRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidID 判断 id 的字符是否合法：小写字母、数字，用单个连字符连接。
func ValidID(id string) bool { return idRe.MatchString(id) }

// kindWords 是不该写进 id 的类别词：kind 已经在 frontmatter 里，改类别时 id 会变成错名。
var kindWords = map[string]bool{
	"flow": true, "pitfall": true, "pitfalls": true, "troubleshoot": true, "sop": true, "ref": true,
}

var dateSeg = regexp.MustCompile(`^(19|20)\d{2}(\d{4})?$|^\d{8}$`)

// PackNaming 返回包的命名约定（没写时为空值）。
func (ws *Workspace) PackNaming(pack string) PackNaming {
	if ws == nil || ws.Settings.Naming.Packs == nil {
		return PackNaming{}
	}
	return ws.Settings.Naming.Packs[pack]
}

// NamingOn 说明这个包有没有在 codecairn.yml 的 naming 里写前缀：写了才按规范检查，没写的老知识库升级后不会冒出一片提醒。
func (ws *Workspace) NamingOn(pack string) bool { return ws.PackNaming(pack).Prefix != "" }

// NamingProblems 按命名规范检查一个 id，返回给人看的问题（空表示合规）。包没开命名规范时只查字符。
func (ws *Workspace) NamingProblems(pack, id string) []string {
	var out []string
	if !ValidID(id) {
		return []string{"id 只能用小写字母、数字和单个连字符"}
	}
	if !ws.NamingOn(pack) {
		return nil
	}
	max := ws.Settings.Naming.MaxLen
	if max <= 0 {
		max = 32
	}
	if len(id) > max {
		out = append(out, fmt.Sprintf("id 有 %d 个字符，超过 %d：细节放进 title 和正文", len(id), max))
	}
	segs := strings.Split(id, "-")
	pn := ws.PackNaming(pack)
	rest, prefixOK := id, true
	if pn.Prefix != "" {
		if !strings.HasPrefix(id, pn.Prefix+"-") {
			prefixOK = false
			out = append(out, fmt.Sprintf("id 要以本包的前缀 %s- 开头", pn.Prefix))
		} else {
			rest = strings.TrimPrefix(id, pn.Prefix+"-")
		}
	}
	if len(segs) < 2 {
		out = append(out, "id 至少两段（对象-主题），一个词看不出讲什么")
	}
	if len(pn.Subjects) > 0 && prefixOK {
		if k, _ := pn.subject(rest); k == "" {
			out = append(out, fmt.Sprintf("对象 %s 不在本包的词表里（%s）：用已有的，或在 codecairn.yml 的 naming 里加上", strings.SplitN(rest, "-", 2)[0], strings.Join(pn.SubjectKeys(), "、")))
		}
	}
	for _, s := range segs {
		if kindWords[s] {
			out = append(out, fmt.Sprintf("id 里不写类别（%s）：kind 在 frontmatter 里，界面会显示", s))
			break
		}
	}
	for _, s := range segs {
		if dateSeg.MatchString(s) {
			out = append(out, "id 里不写日期或版本号：会变的东西放进正文")
			break
		}
	}
	return out
}

// SubjectKeys 是词表里的对象，按名字排序。
func (pn PackNaming) SubjectKeys() []string {
	keys := make([]string, 0, len(pn.Subjects))
	for k := range pn.Subjects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// subject 在去掉前缀的 id 里找最长的词表对象（按段边界匹配）。
func (pn PackNaming) subject(rest string) (string, string) {
	best := ""
	for k := range pn.Subjects {
		if (rest == k || strings.HasPrefix(rest, k+"-")) && len(k) > len(best) {
			best = k
		}
	}
	if best == "" {
		return "", ""
	}
	return best, pn.Subjects[best]
}

// Subject 返回条目 id 的对象（分组键）和显示名：先按词表最长匹配，否则取去掉前缀后的第一段。
func (ws *Workspace) Subject(pack, id string) (key, label string) {
	pn := ws.PackNaming(pack)
	rest := id
	if pn.Prefix != "" && strings.HasPrefix(id, pn.Prefix+"-") {
		rest = strings.TrimPrefix(id, pn.Prefix+"-")
	}
	if k, l := pn.subject(rest); k != "" {
		return k, l
	}
	key = strings.SplitN(rest, "-", 2)[0]
	return key, key
}

// NamingGuide 是给模型的一段命名说明（distill、triage 新建条目时用）。
func (ws *Workspace) NamingGuide(pack string) string {
	pn := ws.PackNaming(pack)
	var b strings.Builder
	b.WriteString("条目 id 用小写英文和连字符，格式 <前缀>-<对象>-<主题>，不超过 32 个字符，不写类别词（flow、pitfall）、日期和版本号；操作类用动作结尾（product-rename、backend-add）。")
	if pn.Prefix != "" {
		fmt.Fprintf(&b, "本包前缀是 %s。", pn.Prefix)
	}
	if len(pn.Subjects) > 0 {
		parts := make([]string, 0, len(pn.Subjects))
		for _, k := range pn.SubjectKeys() {
			parts = append(parts, k+"（"+pn.Subjects[k]+"）")
		}
		fmt.Fprintf(&b, "对象从这些里选：%s。", strings.Join(parts, "、"))
	}
	b.WriteString("另给一个中文短名 name（10 字左右，名词短语，不带标点）。")
	return b.String()
}
