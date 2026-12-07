// Package evals 是离线路由回放：拿各包 evals.md 里的题，检查不调模型的匹配会不会把提问送到对的条目。
//
// evals.md 里第一张表头是 `| # | 类型 | 问题 | 期望 |` 的表：
//   - 类型含“负例”：任何条目都不该命中；
//   - 正例、回放：期望里提到的条目 id（本包条目，按词匹配）至少命中一个（hook 把 Agent 引到入口，其余条目它会顺着读）；
//     没提到条目、但写了“触发本包”的，命中本包任意条目即可；两者都没有的跳过（期望要人判断）。
//
// 调路由打分（阈值、权重、触发词）之前和之后各跑一次，看有没有改坏别的题。
package evals

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
)

var headerRe = regexp.MustCompile(`^\|\s*#\s*\|\s*类型\s*\|\s*问题\s*\|\s*期望\s*\|\s*$`)

// Row 是一道题。
type Row struct{ No, Kind, Question, Expect string }

func cells(line string) []string {
	parts := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// Parse 读 evals.md 的第一张题表。
func Parse(path string) ([]Row, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []Row
	inside := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if headerRe.MatchString(strings.TrimSpace(line)) {
			inside = true
			continue
		}
		if !inside {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			if len(rows) > 0 {
				break
			}
			continue
		}
		c := cells(line)
		if len(c) < 4 || strings.Trim(c[0], "-: ") == "" {
			continue
		}
		rows = append(rows, Row{c[0], c[1], strings.Trim(c[2], "`"), strings.Join(c[3:], "|")})
	}
	return rows, sc.Err()
}

// ExpectedIDs 是期望里提到的条目 id（长 id 先匹配）。
func ExpectedIDs(text string, ids []string) []string {
	sorted := append([]string(nil), ids...)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	var found []string
	for _, id := range sorted {
		if containsID(text, id) {
			found = append(found, id)
		}
	}
	return found
}

func containsID(text, id string) bool {
	isID := func(c byte) bool {
		return c == '_' || c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	for off := 0; ; {
		i := strings.Index(text[off:], id)
		if i < 0 {
			return false
		}
		s, e := off+i, off+i+len(id)
		if !(s > 0 && isID(text[s-1])) && !(e < len(text) && isID(text[e])) {
			return true
		}
		off = s + 1
	}
}

// Holdout 是各包里留作评测的真实提问（codecairn eval harvest 从路由日志里抽，表头和 evals.md 一样）。
// tune 补触发词时只拿 evals.md 防回退，从不看这里的题，这里的通过率才能说明路由在没见过的提问上好不好。
const Holdout = "holdout.md"

// Result 是一道题的回放结果。
type Result struct {
	Pack, No, Kind, Question string
	OK, Skipped              bool
	Got, Why                 string
}

// Key 是题在全部题里的编号：包#题号。
func (r Result) Key() string { return r.Pack + "#" + r.No }

// Replay 用给定的路由表条目回放各包 file（evals.md 或 holdout.md）里的题。entries 可以是改过的路由表（tune 试补触发词时用）。
func Replay(ws *core.Workspace, store *core.Store, entries []*match.Entry, packs []string, file string) ([]Result, error) {
	cfg := ws.Settings.Route
	if len(packs) == 0 {
		packs = store.PackDirs(true)
	}
	var out []Result
	for _, pack := range packs {
		path := filepath.Join(ws.PacksDir(), pack, file)
		if !core.IsFile(path) {
			continue
		}
		packIDs := store.EntryIDs(pack)
		inPack := map[string]bool{}
		for _, id := range packIDs {
			inPack[id] = true
		}
		rows, err := Parse(path)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			res := Result{Pack: pack, No: r.No, Kind: r.Kind, Question: r.Question}
			hits := match.FindText(entries, r.Question, cfg.TopK, cfg.MinScore, cfg.RelToTop)
			got := map[string]bool{}
			var shown []string
			for _, h := range hits {
				got[h.Entry.ID] = true
				shown = append(shown, fmt.Sprintf("%s(%.1f)", h.Entry.ID, h.Score))
			}
			res.Got = strings.Join(shown, "、")
			if res.Got == "" {
				res.Got = "无"
			}
			if strings.Contains(r.Kind, "负例") {
				res.OK, res.Why = len(hits) == 0, "不该命中"
			} else if want := ExpectedIDs(r.Expect, packIDs); len(want) > 0 {
				for _, w := range want {
					res.OK = res.OK || got[w]
				}
				res.Why = "应命中 " + strings.Join(want, "、")
			} else if strings.Contains(r.Expect, "触发本包") {
				for id := range got {
					res.OK = res.OK || inPack[id]
				}
				res.Why = "应命中本包"
			} else {
				res.Skipped = true
			}
			out = append(out, res)
		}
	}
	return out, nil
}

// Passed 是通过的题（按 Key）。
func Passed(rs []Result) map[string]bool {
	out := map[string]bool{}
	for _, r := range rs {
		if r.OK && !r.Skipped {
			out[r.Key()] = true
		}
	}
	return out
}

// Run 跑回放，返回失败题数。holdout.md 的题单独列一节，失败也计入。
func Run(ws *core.Workspace, store *core.Store, packs []string, out func(string)) (int, error) {
	if !core.IsFile(ws.State("route.json")) {
		if _, err := index.WriteRoute(store); err != nil {
			return 0, err
		}
	}
	entries := index.LoadRoute(ws).Entries
	failed := 0
	for _, file := range []string{"evals.md", Holdout} {
		rs, err := Replay(ws, store, entries, packs, file)
		if err != nil {
			return 0, err
		}
		if len(rs) == 0 && file == Holdout {
			continue
		}
		total, passed, skipped := 0, 0, 0
		pack := ""
		for _, r := range rs {
			if r.Pack != pack {
				pack = r.Pack
				out(fmt.Sprintf("## %s（%s）", pack, core.Display(filepath.Join(ws.PacksDir(), pack, file))))
			}
			if r.Skipped {
				skipped++
				out(fmt.Sprintf("  - #%s 跳过（期望里没有可判定的条目）：%s", r.No, core.Head(r.Question, 40)))
				continue
			}
			total++
			mark := "✗"
			if r.OK {
				passed++
				mark = "✓"
			}
			out(fmt.Sprintf("  %s #%s [%s] %s → %s（%s）", mark, r.No, r.Kind, core.Head(r.Question, 50), r.Got, r.Why))
		}
		label := "路由回放"
		if file == Holdout {
			label = "\n留出题（真实提问，tune 不拿它调）"
		}
		out(fmt.Sprintf("\n%s：%d 题，通过 %d，失败 %d，跳过 %d", label, total, passed, total-passed, skipped))
		failed += total - passed
	}
	return failed, nil
}
