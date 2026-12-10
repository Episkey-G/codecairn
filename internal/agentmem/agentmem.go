// Package agentmem 读 Agent 自带的记忆：Claude Code 的自动记忆（~/.claude/projects/<项目>/memory/*.md）
// 和 Codex 的记忆（~/.codex/memories/MEMORY.md，按 ## 小节拆开）。
//
// 这些记忆是 Agent 自己写给自己的笔记，不核实、不跟代码走；代码变了它们照样被当真。
// codecairn 不再造一套记忆，而是给它们加一层核实：找出讲代码的笔记、对应到知识库登记的仓库，
// 交给 triage 对照远端主分支核对（见 internal/triage/memory.go），过时的在笔记旁边标出来。
package agentmem

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
)

// Note 是一条记忆。
type Note struct {
	Agent   string   `json:"agent"`             // claude | codex
	File    string   `json:"file"`              // 所在文件
	Section string   `json:"section,omitempty"` // Codex 的小节标题；Claude 为空（一个文件一条）
	Type    string   `json:"type,omitempty"`    // Claude 记忆 frontmatter 的 type（project、reference、feedback、user）
	Text    string   `json:"text"`              // 正文（Claude 去掉 frontmatter；Codex 是整个小节）
	Hash    string   `json:"hash"`              // 正文的哈希：内容不变就不重复核对
	Repos   []string `json:"repos,omitempty"`   // 对应到的知识库仓库名
	Code    bool     `json:"code"`              // 讲的是不是代码（路径、函数、命令、配置项）
}

// Key 是一条记忆的稳定标识：文件 + 小节。
func (n Note) Key() string {
	if n.Section == "" {
		return n.File
	}
	return n.File + "#" + n.Section
}

// Dirs 是记忆所在的目录；空字符串表示用默认位置（家目录下的 .claude、.codex）。测试里换成临时目录。
type Dirs struct {
	Claude string // ~/.claude
	Codex  string // ~/.codex
}

func (d Dirs) resolve() Dirs {
	home, _ := os.UserHomeDir()
	if d.Claude == "" {
		if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
			d.Claude = v
		} else {
			d.Claude = filepath.Join(home, ".claude")
		}
	}
	if d.Codex == "" {
		if v := os.Getenv("CODEX_HOME"); v != "" {
			d.Codex = v
		} else {
			d.Codex = filepath.Join(home, ".codex")
		}
	}
	return d
}

// Scan 找出和这个知识库登记的仓库有关的记忆：Claude 按项目目录对应仓库（会话就在仓库里或装着仓库的项目根目录），
// Codex 的记忆不分项目，按正文里提到的仓库名或目录名对应。对应不上任何仓库的不返回。
func Scan(ws *core.Workspace, dirs Dirs) []Note {
	dirs = dirs.resolve()
	repos := map[string]string{}
	for name, p := range ws.Repos {
		if p != "" {
			repos[name] = core.RealPath(core.ExpandUser(p))
		}
	}
	var out []Note
	out = append(out, scanClaude(dirs.Claude, repos)...)
	out = append(out, scanCodex(dirs.Codex, repos)...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

var (
	nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)
	frontRe  = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n?`)
	typeRe   = regexp.MustCompile(`(?m)^\s*type:\s*(\w+)`)
)

// projectKey 是 Claude Code 给项目目录起的名字：路径里非字母数字的字符都换成 -。
func projectKey(path string) string { return nonAlnum.ReplaceAllString(path, "-") }

func scanClaude(root string, repos map[string]string) []Note {
	dirs, _ := filepath.Glob(filepath.Join(root, "projects", "*", "memory"))
	sort.Strings(dirs)
	var out []Note
	for _, d := range dirs {
		proj := filepath.Base(filepath.Dir(d))
		mapped := reposForProject(proj, repos)
		if len(mapped) == 0 {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(d, "*.md"))
		sort.Strings(files)
		for _, f := range files {
			if filepath.Base(f) == "MEMORY.md" { // 索引，不是笔记
				continue
			}
			data, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			text := string(data)
			typ := ""
			if m := frontRe.FindStringSubmatch(text); m != nil {
				if t := typeRe.FindStringSubmatch(m[1]); t != nil {
					typ = t[1]
				}
			}
			if typ == "user" { // 关于人本身的偏好，和代码无关
				continue
			}
			text = StripMarks(StripFront(text))
			if text == "" {
				continue
			}
			rs := narrow(mapped, text, repos)
			out = append(out, Note{Agent: "claude", File: f, Type: typ, Text: text, Hash: hash(text), Repos: rs, Code: IsCode(text)})
		}
	}
	return out
}

// reposForProject 是 Claude 项目目录对应的仓库：会话在仓库里（或仓库的子目录里），或者在装着仓库的项目根目录。
func reposForProject(proj string, repos map[string]string) []string {
	var out []string
	for name, p := range repos {
		k := projectKey(p)
		if proj == k || strings.HasPrefix(proj, k+"-") || (len(proj) > 2 && strings.HasPrefix(k, proj+"-") && !tooHigh(proj)) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// tooHigh 是家目录或更上层的项目目录：从家目录开的会话不能算作所有仓库的项目根目录。
func tooHigh(proj string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	h := projectKey(core.RealPath(home))
	return proj == h || strings.HasPrefix(h, proj+"-") || proj == "-"
}

// narrow 在项目根目录对应多个仓库时，正文里提到的排前面，其余的跟在后面，最多 6 个。
// 不只留提到的：笔记常只点名一个仓库，说的事却跨了几个（只给一个仓库时，模型会因为“搜不到”判错）。
func narrow(cands []string, text string, repos map[string]string) []string {
	if len(cands) <= 1 {
		return cands
	}
	var hit, rest []string
	for _, n := range cands {
		if mentions(text, n, repos[n]) {
			hit = append(hit, n)
		} else {
			rest = append(rest, n)
		}
	}
	hit = append(hit, rest...)
	if len(hit) > 6 {
		hit = hit[:6]
	}
	return hit
}

func mentions(text, name, path string) bool {
	if len(name) >= 3 && strings.Contains(text, name) {
		return true
	}
	b := filepath.Base(path)
	return len(b) >= 3 && strings.Contains(text, b)
}

var codexHeading = regexp.MustCompile(`(?m)^#{2,3} +(.+)$`)

type section struct {
	name       string
	start, end int
}

// sections 把 Codex 的 MEMORY.md 按 ##、### 标题拆开；同名小节加序号，保证名字唯一。
func sections(text string) []section {
	locs := codexHeading.FindAllStringSubmatchIndex(text, -1)
	seen := map[string]int{}
	var out []section
	for i, loc := range locs {
		end := len(text)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		title := strings.TrimSpace(text[loc[2]:loc[3]])
		seen[title]++
		name := title
		if seen[title] > 1 {
			name = title + " (" + itoa(seen[title]) + ")"
		}
		out = append(out, section{name, loc[0], end})
	}
	return out
}

// FindSection 返回 Codex 记忆里某个小节的起止位置（含标题行）；找不到返回 nil。
func FindSection(text, name string) []int {
	for _, s := range sections(text) {
		if s.name == name {
			return []int{s.start, s.end}
		}
	}
	return nil
}

func scanCodex(root string, repos map[string]string) []Note {
	f := filepath.Join(root, "memories", "MEMORY.md")
	data, err := os.ReadFile(f)
	if err != nil {
		return nil
	}
	text := string(data)
	var out []Note
	for _, sec := range sections(text) {
		body := StripMarks(text[sec.start:sec.end])
		var rs []string
		for name, p := range repos {
			if mentions(body, name, p) {
				rs = append(rs, name)
			}
		}
		if len(rs) == 0 {
			continue
		}
		sort.Strings(rs)
		if len(rs) > 6 {
			rs = rs[:6]
		}
		out = append(out, Note{Agent: "codex", File: f, Section: sec.name, Text: body, Hash: hash(body), Repos: rs, Code: IsCode(body)})
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// MarkPrefix 是 codecairn 加在过时笔记后面的说明开头（见 internal/triage/memory.go）。
const MarkPrefix = "> codecairn 核实"

var markRe = regexp.MustCompile(`(?m)\n*^` + regexp.QuoteMeta(MarkPrefix) + `.*$`)

// StripMarks 去掉 codecairn 加的说明并去掉首尾空白：加了说明不算笔记内容变了。
func StripMarks(text string) string { return strings.TrimSpace(markRe.ReplaceAllString(text, "")) }

// StripFront 去掉 frontmatter。
func StripFront(text string) string {
	if m := frontRe.FindStringIndex(text); m != nil {
		return text[m[1]:]
	}
	return text
}

// NoteHash 是笔记正文（去掉 codecairn 的说明后）的哈希，和 Note.Hash 一致。
func NoteHash(text string) string { return hash(StripMarks(text)) }

func hash(s string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(h[:8])
}

var codeRes = []*regexp.Regexp{
	regexp.MustCompile(`[\w./-]+\.(go|lua|py|js|jsx|ts|tsx|vue|java|kt|rb|rs|c|h|cc|cpp|cs|php|sh|sql|ya?ml|json|toml|conf|ini|j2|tpl|proto)\b`),
	regexp.MustCompile("`[^`\\n]{3,}`"),                             // 代码片段、命令、配置项
	regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*\(\)`),              // 函数调用
	regexp.MustCompile(`\b(func|def|class|struct|interface)\s+\w+`), // 定义
	regexp.MustCompile(`\b(make|go|npm|pnpm|yarn|kubectl|docker|git) [a-z][\w:-]+`),
}

// IsCode 判断一段笔记是不是在讲代码：出现文件路径、代码片段、函数、定义或常见命令。
func IsCode(text string) bool {
	for _, re := range codeRes {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}
