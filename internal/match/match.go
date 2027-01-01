// Package match 是不调模型的匹配：给一段文本（用户提问、工具命令）找出可能相关的条目。
//
// 只依赖标准库，hook 的热路径直接用。数据来自 index 生成的路由表（route.json）。
// 打分是可解释的加权匹配：
//   - triggers：短语原样出现在文本里，越长越可信（中文一个字按 2 算）；多个命中按 0.6 的幂次递减相加；
//     片段都在打八折，中文触发词前后两半按顺序出现打七折；
//   - 命中的触发词覆盖了提问一大半时加分（短提问）；
//   - symptoms：症状描述的字符二元组被文本覆盖的比例，以及其中的数字（错误码、HTTP 码）是否出现；
//   - title：标题二元组的覆盖比例（权重低）。
//
// 中文按字二元组切分，英文和数字按词，所以中英混写的提问也能匹配。
package match

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// CodePath 是路由表里一条锚定路径。
type CodePath struct {
	Repo string `json:"repo"`
	Base string `json:"base"`
	Path string `json:"path"`
}

type Source struct {
	Flow        string   `json:"flow,omitempty"`
	Input       string   `json:"input,omitempty"`
	Branch      string   `json:"branch,omitempty"`
	Package     string   `json:"package,omitempty"`
	Calls       []string `json:"calls,omitempty"`
	End         int      `json:"end,omitempty"`
	MovedFrom   string   `json:"moved_from,omitempty"`
	Independent bool     `json:"independent,omitempty"`
	Receipt     bool     `json:"receipt,omitempty"`
	Support     []Source `json:"support,omitempty"`
	Symbol      string   `json:"symbol,omitempty"`
	Resolved    bool     `json:"resolved,omitempty"`
	Blocked     bool     `json:"blocked,omitempty"`
	ID          string   `json:"id,omitempty"`
	LineHash    string   `json:"line_hash,omitempty"`
	Text, File  string
	Line        int    `json:"line,omitempty"`
	Digest      string `json:"digest,omitempty"`
}

// Entry 是路由表里的一条。
type Entry struct {
	Symbols   []Source   `json:"symbols,omitempty"`
	Disputed  bool       `json:"disputed,omitempty"`
	Short     string     `json:"short,omitempty"`
	Sources   []Source   `json:"sources,omitempty"`
	Verified  bool       `json:"verified,omitempty"`
	ID        string     `json:"id"`
	Pack      string     `json:"pack"`
	Title     string     `json:"title"`
	Type      *string    `json:"type"`
	Kind      *string    `json:"kind"`
	Triggers  []string   `json:"triggers"`
	Symptoms  []string   `json:"symptoms"`
	CodePaths []CodePath `json:"code_paths"`
	// Scope 为 "global" 时在本库匹配的所有目录都提示；默认按锚定的仓库限定范围。
	Scope string `json:"scope,omitempty"`
	// Gist 是条目的速览（一两句结论）：命中最靠前的那条直接把它带进提示，
	// Agent 不打开条目也能看到“别从本机 curl”这类结论。
	Gist string `json:"gist,omitempty"`
}

// InScope 判断条目在当前目录下该不该参与按提问的匹配：
//   - scope: global，或没有锚点的条目：总是参与（选库这一层已经按目录隔离过）；
//   - 有锚点的条目：cwd 落在某个锚定仓库的本地目录里，或者 cwd 是装着这个仓库的上层目录
//     （多仓库的项目根目录，会话常从这里开）时参与；家目录和 / 不算上层目录；
//   - cwd 未知时参与（和以前一样）。
//
// repos 是仓库名 → 本地路径（repos.conf / codecairn.yml 的登记）；没登记本地路径的仓库永远不算匹配。
// cwd 和 repos 里的路径由调用方先转成真实路径（core.RealPath），这里只比前缀。
func InScope(e *Entry, cwd string, repos map[string]string) bool {
	if e.Scope == "global" || len(e.CodePaths) == 0 || cwd == "" {
		return true
	}
	for _, cp := range e.CodePaths {
		local := strings.TrimRight(repos[cp.Repo], "/")
		if local == "" {
			continue
		}
		if NearRepo(cwd, local) {
			return true
		}
	}
	return false
}

// NearRepo 是 cwd 在仓库 local 里，或者是装着它的项目根目录（不算 / 和家目录这么靠上的）。
func NearRepo(cwd, local string) bool {
	cwd, local = strings.TrimRight(cwd, "/"), strings.TrimRight(local, "/")
	if cwd == "" || local == "" {
		return false
	}
	return cwd == local || strings.HasPrefix(cwd, local+"/") || (!tooHigh(cwd) && strings.HasPrefix(local, cwd+"/"))
}

// tooHigh 是太靠上、不能当项目根目录的目录：/ 和家目录（及其上层）。
func tooHigh(dir string) bool {
	dir = strings.TrimRight(dir, "/")
	if dir == "" {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	return home == dir || strings.HasPrefix(home, dir+"/")
}

// SplitByScope 把条目分成当前目录下参与匹配的和范围外的。
func SplitByScope(entries []*Entry, cwd string, repos map[string]string) (in, out []*Entry) {
	for _, e := range entries {
		if InScope(e, cwd, repos) {
			in = append(in, e)
		} else {
			out = append(out, e)
		}
	}
	return in, out
}

// Hit 是一次文本匹配的结果。
type Hit struct {
	Section Section
	Score   float64
	Entry   *Entry
	Why     []string
}

// PathHit 是一次路径匹配的结果。
type PathHit struct {
	Entry *Entry
	Where string // 仓库:路径
}

var (
	asciiToken = regexp.MustCompile(`[a-z0-9][a-z0-9_.:\-/]*[a-z0-9]|[a-z0-9]`)
	asciiWord  = regexp.MustCompile(`^[a-z0-9_\-]+$`)
	digitsRe   = regexp.MustCompile(`[0-9]+`)
)

var stopBigrams = set(strings.Fields("一下 什么 怎么 这个 那个 看看 是否 是不 不是 为什 么会 可以 帮我 一个 我们 你们 他们 现在 还是 已经 如果 因为 所以 " +
	"然后 这里 那里 哪些 这些 有没 没有 需要 问题 一些 看一 查一 下这"))
var stopTokens = set(strings.Fields("the a an of to and or is in on for http https com www md " +
	"how what why do does can this that it with my we be are"))

func set(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// IsCJK 判断是不是中日韩统一表意文字（U+4E00–U+9FFF）。
func IsCJK(r rune) bool { return r >= 0x4E00 && r <= 0x9FFF }

// Norm 小写化，并把常见全角标点换成半角。
func Norm(text string) string {
	text = strings.ToLower(text)
	return normReplacer.Replace(text)
}

// normReplacer 只建一次：NewReplacer 每次都要重新建查找表，而 Norm 在打分时对每个触发词、现象都要调一次，
// 每次新建会占掉 hook 热路径一小半的 CPU。Replacer 可以并发使用。
var normReplacer = strings.NewReplacer("（", "(", "）", ")", "：", ":", "，", ",")

// Bigrams 中文按字二元组，英文和数字按词；去掉高频虚词。
func Bigrams(text string) map[string]bool {
	text = Norm(text)
	out := map[string]bool{}
	var run []rune
	flush := func() {
		if len(run) >= 2 {
			for i := 0; i+1 < len(run); i++ {
				out[string(run[i:i+2])] = true
			}
		} else if len(run) == 1 {
			out[string(run[0])] = true
		}
		run = run[:0]
	}
	for _, ch := range text {
		if IsCJK(ch) {
			run = append(run, ch)
		} else {
			flush()
		}
	}
	flush()
	for k := range stopBigrams {
		delete(out, k)
	}
	for _, t := range asciiToken.FindAllString(text, -1) {
		if !stopTokens[t] && len(t) >= 2 {
			out[t] = true
		}
	}
	return out
}

// Numbers 是文本里三位以上、前后不连着数字或小数点的数字（错误码、HTTP 码）。
func Numbers(text string) map[string]bool {
	out := map[string]bool{}
	for _, loc := range digitsRe.FindAllStringIndex(text, -1) {
		s, e := loc[0], loc[1]
		if e-s < 3 || (s > 0 && text[s-1] == '.') || (e < len(text) && text[e] == '.') {
			continue
		}
		out[text[s:e]] = true
	}
	return out
}

func subset(a, b map[string]bool) bool {
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func inter(a, b map[string]bool) int {
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}

// SplitWindow 是拆开的触发词两半之间最多隔多少字符。
const SplitWindow = 16

// effLen 中文一个字按 2 算：7 个汉字的短语比 7 个字母具体得多。
func effLen(s string) int {
	n := 0
	for _, r := range s {
		if IsCJK(r) {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// splitHit 中文触发词被拆开写：前一半和后一半按顺序出现，中间隔得不远（“产品 Foo Bar 改名”≈“产品改名”）。
func splitHit(tn, text string) bool {
	rs := []rune(tn)
	if len(rs) < 4 || !IsCJK(rs[0]) || strings.Contains(tn, " ") {
		return false
	}
	a, b := string(rs[:len(rs)/2]), string(rs[len(rs)/2:])
	for off := 0; ; {
		i := strings.Index(text[off:], a)
		if i < 0 {
			return false
		}
		i += off
		after := i + len(a)
		if j := strings.Index(text[after:], b); j >= 0 && utf8.RuneCountInString(text[after:after+j]) <= SplitWindow {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[i:])
		off = i + size
	}
}

func asciiWordHit(tn, text string) bool {
	for off := 0; ; {
		i := strings.Index(text[off:], tn)
		if i < 0 {
			return false
		}
		s := off + i
		e := s + len(tn)
		if !(s > 0 && isWordByte(text[s-1])) && !(e < len(text) && isWordByte(text[e])) {
			return true
		}
		off = s + 1
	}
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func pct(f float64) string { return fmt.Sprintf("%.0f%%", math.RoundToEven(f*100)) }

// ScoreEntry 给一条条目打分；text 需已 Norm。返回分数和依据。
func ScoreEntry(e *Entry, text string, textBi, textNums map[string]bool) (float64, []string) {
	var score float64
	var why []string
	var tw []float64
	covered := map[string]bool{}
	for _, t := range e.Triggers {
		tn := strings.TrimSpace(Norm(t))
		if utf8.RuneCountInString(tn) < 2 {
			continue
		}
		var hit bool
		if asciiWord.MatchString(tn) { // 纯英文短词按词边界匹配，避免 iam 命中 diam
			hit = asciiWordHit(tn, text)
		} else {
			hit = strings.Contains(text, tn)
		}
		w := 1.5 + math.Min(float64(effLen(tn)), 12)/4.0
		tb := Bigrams(tn)
		switch {
		case hit:
			tw = append(tw, w)
			why = append(why, "触发词:"+t)
		case len(tb) >= 2 && subset(tb, textBi): // 片段都在也算，打八折
			tw = append(tw, w*0.8)
			why = append(why, "触发词~"+t)
		case splitHit(tn, text): // 前后两半按顺序出现，打七折
			tw = append(tw, w*0.7)
			why = append(why, "触发词≈"+t)
			rs := []rune(tn)
			tb = Bigrams(string(rs[:len(rs)/2]))
			for k := range Bigrams(string(rs[len(rs)/2:])) {
				tb[k] = true
			}
		default:
			continue
		}
		for k := range tb {
			if textBi[k] {
				covered[k] = true
			}
		}
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(tw)))
	for i, w := range tw {
		score += w * math.Pow(0.6, float64(i))
	}
	// 短提问：命中的触发词覆盖了提问的一大半，说明问的就是这件事（“网关日志怎么查”）
	if len(covered) > 0 && len(textBi) > 0 {
		qcov := float64(len(covered)) / float64(len(textBi))
		if qcov >= 0.5 {
			score += 3.0 * qcov
			why = append(why, "覆盖提问"+pct(qcov))
		}
	}
	best, symWhy := 0.0, ""
	for _, s := range e.Symptoms {
		sb := Bigrams(s)
		if len(sb) < 3 {
			continue
		}
		cov := float64(inter(sb, textBi)) / float64(len(sb))
		var nums []string
		for n := range Numbers(s) {
			if textNums[n] {
				nums = append(nums, n)
			}
		}
		sort.Strings(nums)
		val := 0.0
		if cov >= 0.45 {
			val = 6.0 * cov
		}
		if len(nums) > 0 {
			val += 3.0
		}
		if val > best {
			best = val
			extra := ""
			if len(nums) > 0 {
				extra = "，数字" + strings.Join(nums, "/")
			}
			symWhy = fmt.Sprintf("现象:%s(覆盖%s%s)", head(s, 30), pct(cov), extra)
		}
	}
	if best > 0 {
		score += best
		why = append(why, symWhy)
	}
	if tb := Bigrams(e.Title); len(tb) > 0 {
		cov := float64(inter(tb, textBi)) / float64(len(tb))
		if cov >= 0.3 {
			score += 3.0 * cov
			why = append(why, "标题覆盖"+pct(cov))
		}
	}
	return score, why
}

func head(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// FindText 按分数降序返回命中的条目；只保留不低于第一名 relToTop 倍的，最多 topK 条。
func FindText(entries []*Entry, text string, topK int, minScore, relToTop float64) []Hit {
	tn := Norm(text)
	tbi, tnums := Bigrams(text), Numbers(text)
	var scored []Hit
	for _, e := range entries {
		s, why := ScoreEntry(e, tn, tbi, tnums)
		if s >= minScore {
			scored = append(scored, Hit{Score: s, Entry: e, Why: why})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	if len(scored) > 0 {
		top := scored[0].Score
		kept := scored[:0]
		for _, h := range scored {
			if h.Score >= top*relToTop {
				kept = append(kept, h)
			}
		}
		scored = kept
	}
	if len(scored) > topK {
		scored = scored[:topK]
	}
	return scored
}

var globCache = map[string]*regexp.Regexp{}

// GlobToRegex 把锚点路径模式转成正则：`**` 跨目录，`*` 不跨目录，`?` 单个字符。
func GlobToRegex(pattern string) *regexp.Regexp {
	if rx, ok := globCache[pattern]; ok {
		return rx
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 3
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i += 2
		case pattern[i] == '*':
			b.WriteString("[^/]*")
			i++
		case pattern[i] == '?':
			b.WriteString("[^/]")
			i++
		default:
			r, size := utf8.DecodeRuneInString(pattern[i:])
			b.WriteString(regexp.QuoteMeta(string(r)))
			i += size
		}
	}
	b.WriteString(`\z`)
	rx := regexp.MustCompile(b.String())
	globCache[pattern] = rx
	return rx
}

// RelativeInRepo 把绝对路径转成仓库内的相对路径：先按登记的本地路径，再按“/<仓库目录名>/”认 worktree 里的同名仓库。
func RelativeInRepo(path, repoLocal, base string) (string, bool) {
	if repoLocal != "" {
		prefix := strings.TrimRight(repoLocal, "/") + "/"
		if strings.HasPrefix(path, prefix) {
			return path[len(prefix):], true
		}
	}
	marker := "/" + base + "/"
	if base != "" && strings.Contains(path, marker) {
		return path[strings.LastIndex(path, marker)+len(marker):], true
	}
	return "", false
}

func owners(entries []*Entry) map[CodePath]map[string]bool {
	own := map[CodePath]map[string]bool{}
	for _, e := range entries {
		for _, cp := range e.CodePaths {
			k := CodePath{Base: cp.Base, Path: cp.Path}
			if own[k] == nil {
				own[k] = map[string]bool{}
			}
			own[k][e.ID] = true
		}
	}
	return own
}

// FindFiles 工具直接涉及的文件落在某条目锚点的 paths 里。repos：仓库名 → 本地路径。
// 多条条目共用同一个模式时不提示（指向不明）；每条条目最多命中一次。
func FindFiles(entries []*Entry, files []string, repos map[string]string) []PathHit {
	own := owners(entries)
	var hits []PathHit
	for _, e := range entries {
		for _, cp := range e.CodePaths {
			if len(own[CodePath{Base: cp.Base, Path: cp.Path}]) > 1 {
				continue
			}
			rx := GlobToRegex(cp.Path)
			found := ""
			for _, f := range files {
				if rel, ok := RelativeInRepo(f, repos[cp.Repo], cp.Base); ok && rx.MatchString(rel) {
					found = rel
					break
				}
			}
			if found != "" {
				hits = append(hits, PathHit{Entry: e, Where: cp.Repo + ":" + found})
				break
			}
		}
	}
	return hits
}

// FindPathsInText 命令文本里出现了条目锚点覆盖的文件。仓库目录名出现在命令或 cwd 里才算，
// 30 字符以上的长路径可以单独算；多条条目共用的文件不提示；每条条目最多命中一次。
func FindPathsInText(entries []*Entry, text, cwd string) []PathHit {
	own := owners(entries)
	var hits []PathHit
	for _, e := range entries {
		for _, cp := range e.CodePaths {
			if !strings.Contains(text, cp.Path) || len(own[CodePath{Base: cp.Base, Path: cp.Path}]) > 1 {
				continue
			}
			if strings.Contains(text, cp.Base) || strings.Contains(cwd, cp.Base) || utf8.RuneCountInString(cp.Path) >= 30 {
				hits = append(hits, PathHit{Entry: e, Where: cp.Repo + ":" + cp.Path})
				break
			}
		}
	}
	return hits
}
