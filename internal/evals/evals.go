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

// Run 跑回放，返回失败题数。
func Run(ws *core.Workspace, store *core.Store, packs []string, out func(string)) (int, error) {
	if !core.IsFile(ws.State("route.json")) {
		if _, err := index.WriteRoute(store); err != nil {
			return 0, err
		}
	}
	cfg := ws.Settings.Route
	entries := index.LoadRoute(ws).Entries
	if len(packs) == 0 {
		packs = store.PackDirs(true)
	}
	total, passed, skipped := 0, 0, 0
	for _, pack := range packs {
		path := filepath.Join(ws.PacksDir(), pack, "evals.md")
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
			return 0, err
		}
		out(fmt.Sprintf("## %s（%s）", pack, core.Display(path)))
		for _, r := range rows {
			hits := match.FindText(entries, r.Question, cfg.TopK, cfg.MinScore, cfg.RelToTop)
			got := map[string]bool{}
			var shown []string
			for _, h := range hits {
				got[h.Entry.ID] = true
				shown = append(shown, fmt.Sprintf("%s(%.1f)", h.Entry.ID, h.Score))
			}
			s := strings.Join(shown, "、")
			if s == "" {
				s = "无"
			}
			var ok bool
			var why string
			if strings.Contains(r.Kind, "负例") {
				ok, why = len(hits) == 0, "不该命中"
			} else if want := ExpectedIDs(r.Expect, packIDs); len(want) > 0 {
				for _, w := range want {
					ok = ok || got[w]
				}
				why = "应命中 " + strings.Join(want, "、")
			} else if strings.Contains(r.Expect, "触发本包") {
				for id := range got {
					ok = ok || inPack[id]
				}
				why = "应命中本包"
			} else {
				skipped++
				out(fmt.Sprintf("  - #%s 跳过（期望里没有可判定的条目）：%s", r.No, core.Head(r.Question, 40)))
				continue
			}
			total++
			mark := "✗"
			if ok {
				passed++
				mark = "✓"
			}
			out(fmt.Sprintf("  %s #%s [%s] %s → %s（%s）", mark, r.No, r.Kind, core.Head(r.Question, 50), s, why))
		}
	}
	out(fmt.Sprintf("\n路由回放：%d 题，通过 %d，失败 %d，跳过 %d", total, passed, total-passed, skipped))
	return total - passed, nil
}
