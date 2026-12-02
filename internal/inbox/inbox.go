// Package inbox 是候选卡收件箱：distill 生成的卡片放在 <inbox>/candidates/，周整理时逐条核实，处理完归档到 done/。
package inbox

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
)

var claimRe = regexp.MustCompile("(?m)^- \\*\\*结论\\*\\*：(.+)\n  - 目标：`([^`]+)`（([^，]+)")

// CardsDir 是候选卡目录。
func CardsDir(ws *core.Workspace) string { return filepath.Join(ws.InboxDir(), "candidates") }

type item struct{ file, claim, tag string }

// FormatPending 列出待处理的候选，按目标条目分组。
func FormatPending(ws *core.Workspace, prog string) string {
	d := CardsDir(ws)
	groups := map[string][]item{}
	var order []string
	conflicts, total := 0, 0
	entries, _ := os.ReadDir(d)
	var names []string
	for _, it := range entries {
		if strings.HasSuffix(it.Name(), ".md") && !it.IsDir() {
			names = append(names, it.Name())
		}
	}
	sort.Strings(names)
	for _, f := range names {
		data, err := os.ReadFile(filepath.Join(d, f))
		if err != nil || !strings.Contains(string(data), "status: pending") {
			continue
		}
		for _, m := range claimRe.FindAllStringSubmatch(string(data), -1) {
			if _, ok := groups[m[2]]; !ok {
				order = append(order, m[2])
			}
			groups[m[2]] = append(groups[m[2]], item{f, m[1], m[3]})
			if strings.Contains(m[3], "冲突") {
				conflicts++
			}
			total++
		}
	}
	if total == 0 {
		return "没有待处理的候选卡。"
	}
	sort.SliceStable(order, func(i, j int) bool {
		ni, nj := order[i] == "new", order[j] == "new"
		if ni != nj {
			return !ni
		}
		return len(groups[order[i]]) > len(groups[order[j]]) // 同样多时保持出现顺序
	})
	out := []string{fmt.Sprintf("待处理候选 %d 条（其中与条目冲突 %d 条），按目标条目：", total, conflicts)}
	for _, t := range order {
		its := groups[t]
		out = append(out, fmt.Sprintf("\n## %s（%d）", t, len(its)))
		for _, it := range its {
			out = append(out, fmt.Sprintf("  - [%s] %s  ← %s", it.tag, core.Head(it.claim, 90), it.file))
		}
	}
	out = append(out, fmt.Sprintf("\n周整理：逐条对照代码核实 → 改条目 / %s stamp / 提交；处理完 `%s inbox done <文件…>`。", prog, prog))
	return strings.Join(out, "\n")
}

// Archive 把处理完的卡移到 done/。
func Archive(ws *core.Workspace, names []string) []string {
	d := CardsDir(ws)
	_ = os.MkdirAll(filepath.Join(d, "done"), 0o755)
	var msgs []string
	for _, name := range names {
		src := name
		if !filepath.IsAbs(name) {
			src = filepath.Join(d, filepath.Base(name))
		}
		data, err := os.ReadFile(src)
		if err != nil {
			msgs = append(msgs, fmt.Sprintf("跳过 %s：找不到", name))
			continue
		}
		text := strings.Replace(string(data), "status: pending", "status: done", 1)
		if err := os.WriteFile(filepath.Join(d, "done", filepath.Base(src)), []byte(text), 0o644); err != nil {
			msgs = append(msgs, fmt.Sprintf("跳过 %s：%v", name, err))
			continue
		}
		_ = os.Remove(src)
		msgs = append(msgs, "已归档 "+filepath.Base(src))
	}
	return msgs
}
