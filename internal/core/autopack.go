package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// 新业务自动成为新分类：知识按“项目”归到知识包，项目是业务那一层，不是单个仓库。
//
// 一个登记仓库属于哪个项目（ProjectOf）：
//  1. 落在 repos.conf 的 @项目根目录下 → 那个项目名；
//  2. 落在用户配置里这个库的 match 目录下 → match 下面的第一级目录（~/code/NewBiz/svc → NewBiz）；
//  3. 都不是 → 仓库自己就是一个项目（目录名）。

var slugJunk = regexp.MustCompile(`[^a-z0-9]+`)

// Slug 把名字变成包名可用的形式：小写字母、数字和单个连字符。
func Slug(s string) string {
	return strings.Trim(slugJunk.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// ProjectOf 返回仓库所属项目的名字（已 Slug）；不认识的仓库返回空。
func (ws *Workspace) ProjectOf(repo string) string {
	p, ok := ws.Repos[repo]
	if !ok || p == "" {
		return ""
	}
	return ws.ProjectOfPath(p)
}

// ProjectOfPath 同 ProjectOf，按路径。
func (ws *Workspace) ProjectOfPath(p string) string {
	d := RealPath(p)
	best, name := -1, ""
	for _, n := range ws.ProjectOrder {
		if r := RealPath(ws.Projects[n]); within(d, r) && len(r) > best {
			best, name = len(r), n
		}
	}
	if name != "" {
		return Slug(name)
	}
	root := RealPath(ws.Root)
	for _, w := range LoadUserConfig().Workspaces {
		if w.Root != root {
			continue
		}
		for _, m := range w.Match {
			m = strings.TrimRight(m, string(os.PathSeparator))
			if d == m || !within(d, m) {
				continue
			}
			rel := strings.TrimPrefix(d, m+string(os.PathSeparator))
			first := strings.SplitN(rel, string(os.PathSeparator), 2)[0]
			if s := Slug(first); s != "" && len(m) > best {
				best, name = len(m), s
			}
		}
	}
	if name != "" {
		return name
	}
	return Slug(filepath.Base(d))
}

// Prefixes 是所有包已用的命名前缀。
func (ws *Workspace) Prefixes() map[string]string {
	out := map[string]string{}
	for p, pn := range ws.Settings.Naming.Packs {
		if pn.Prefix != "" {
			out[pn.Prefix] = p
		}
	}
	return out
}

// NewPrefix 给新包挑一个不和别的包重复的前缀：包名去掉连字符取前 2、3、4… 个字符。
func (ws *Workspace) NewPrefix(pack string) string {
	used := ws.Prefixes()
	flat := strings.ReplaceAll(Slug(pack), "-", "")
	if flat == "" {
		flat = "p"
	}
	for n := 2; n <= len(flat); n++ {
		if _, taken := used[flat[:n]]; !taken {
			return flat[:n]
		}
	}
	for i := 2; ; i++ {
		c := flat + strconv.Itoa(i)
		if _, taken := used[c]; !taken {
			return c
		}
	}
}

var topNamingRe = regexp.MustCompile(`(?m)^naming:\s*(#.*)?$`)
var packsLineRe = regexp.MustCompile(`(?m)^([ \t]+)packs:\s*(#.*)?$`)

// AddPackNaming 在 codecairn.yml 的 naming.packs 里加一个包的前缀（按文本插入，不重写文件，注释和格式不动）。
// 写完重新解析确认生效，不生效就恢复原文件并报错。包已经有前缀时什么都不做。
func (ws *Workspace) AddPackNaming(pack, prefix string) error {
	if ws.PackNaming(pack).Prefix != "" {
		return nil
	}
	path := filepath.Join(ws.Root, ConfigName)
	orig, _ := os.ReadFile(path)
	text := string(orig)
	entry := func(indent string) string { return indent + pack + ":\n" + indent + "  prefix: " + prefix + "\n" }
	switch loc := topNamingRe.FindStringIndex(text); {
	case loc == nil:
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += "\n# codecairn 自动建包时加的命名前缀\nnaming:\n  packs:\n" + entry("    ")
	default:
		// naming: 段从 loc[1] 到下一个顶格的键
		rest := text[loc[1]:]
		end := len(rest)
		if m := regexp.MustCompile(`(?m)^[^\s#]`).FindStringIndex(rest); m != nil {
			end = m[0]
		}
		sec := rest[:end]
		if pl := packsLineRe.FindStringSubmatchIndex(sec); pl != nil {
			ind := sec[pl[2]:pl[3]]
			child := ind + "  "
			// 沿用已有子项的缩进
			if m := regexp.MustCompile(`(?m)^([ \t]+)\S`).FindStringSubmatch(sec[pl[1]:]); m != nil && len(m[1]) > len(ind) {
				child = m[1]
			}
			at := loc[1] + pl[1] + 1
			if at > len(text) {
				text += "\n"
				at = len(text)
			}
			text = text[:at] + entry(child) + text[at:]
		} else {
			at := loc[1] + 1
			if at > len(text) {
				text += "\n"
				at = len(text)
			}
			text = text[:at] + "  packs:\n" + entry("    ") + text[at:]
		}
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return err
	}
	s := DefaultSettings()
	if err := yaml.Unmarshal([]byte(text), &s); err != nil || s.Naming.Packs[pack].Prefix != prefix {
		_ = os.WriteFile(path, orig, 0o644)
		return Errorf("没能把 %s 的命名前缀写进 %s，请手动在 naming.packs 下加 %s: {prefix: %s}", pack, path, pack, prefix)
	}
	if ws.Settings.Naming.Packs == nil {
		ws.Settings.Naming.Packs = map[string]PackNaming{}
	}
	ws.Settings.Naming.Packs[pack] = PackNaming{Prefix: prefix}
	return nil
}

// AddWorkspace 在用户配置的 workspaces 里登记一个知识库（按 yaml 节点改，保留注释）。同名或同目录已存在时什么都不做。
func AddWorkspace(name, root string, remotes []string) error {
	path := UserConfigPath()
	for _, w := range LoadUserConfig().Workspaces {
		if w.Name == name || w.Root == RealPath(root) {
			return nil
		}
	}
	var doc yaml.Node
	data, _ := os.ReadFile(path)
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return err
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode {
		return Errorf("%s 不是 yaml 映射", path)
	}
	// 旧写法的 root 不动：LoadUserConfig 照样把它当成名叫 default 的库
	var list *yaml.Node
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value == "workspaces" {
			list = top.Content[i+1]
		}
	}
	if list == nil {
		list = &yaml.Node{Kind: yaml.SequenceNode}
		top.Content = append(top.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "workspaces"}, list)
	}
	// 写成 ~/… 更好读；家目录本身可能是链接（macOS 的 /var → /private/var），两种写法都认
	disp := root
	if home, _ := os.UserHomeDir(); home != "" {
		for _, h := range []string{home, RealPath(home)} {
			if strings.HasPrefix(root, h+string(os.PathSeparator)) {
				disp = "~" + root[len(h):]
				break
			}
		}
	}
	item := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "name"}, {Kind: yaml.ScalarNode, Value: name},
		{Kind: yaml.ScalarNode, Value: "root"}, {Kind: yaml.ScalarNode, Value: disp},
	}}
	if len(remotes) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, r := range remotes {
			seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: r})
		}
		item.Content = append(item.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "remotes"}, seq)
	}
	item.HeadComment = "codecairn 按组织自动建的知识库"
	list.Content = append(list.Content, item)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
