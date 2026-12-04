// Package inbox 是候选卡收件箱：distill 生成的卡片放在 <inbox>/candidates/，周整理时逐条核实，处理完归档到 done/。
package inbox

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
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

// Item 是候选卡里的一条结论。
type Item struct{ File, Claim, Tag, Evidence string }

// Group 是同一目标条目下的候选。Target 为 new 表示建议新建条目。
type Group struct {
	Target string
	Items  []Item
}

// ClaimID 是候选卡里一条结论的稳定编号：卡片文件名 + 结论原文。
func ClaimID(file, claim string) string {
	sum := sha1.Sum([]byte(filepath.Base(file) + "\n" + strings.TrimSpace(claim)))
	return hex.EncodeToString(sum[:6])
}

// TriageLog 是自动分诊的记录文件（state 目录下）。
const TriageLog = "triage-log.jsonl"

// Resolved 返回已被自动分诊处理掉（并入、作废旧说法、归档、过期、重复）的结论编号；
// 交给人的（human）不算，它们照样留在待处理里。
func Resolved(ws *core.Workspace) map[string]string {
	out := map[string]string{}
	f, err := os.Open(ws.State(TriageLog))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r struct {
			ID, Action string
		}
		if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == "" {
			continue
		}
		switch {
		case r.Action == "undo":
			delete(out, r.ID)
		case r.Action != "human" && r.Action != "":
			out[r.ID] = r.Action
		}
	}
	return out
}

// Triaged 返回每条结论最近一次分诊的处理方式（撤回过的是 undo）。
func Triaged(ws *core.Workspace) map[string]string {
	out := map[string]string{}
	f, err := os.Open(ws.State(TriageLog))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r struct{ ID, Action string }
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.ID != "" && r.Action != "" {
			out[r.ID] = r.Action
		}
	}
	return out
}

// NeedsHuman 判断一条还没被处理掉的结论现在要不要给人看。开着自动分诊（triage.auto，默认）时，
// 只有分诊交给人的、或人撤回过的才给人看；还没轮到分诊的由每天的定时任务处理，不算人的待办。
func NeedsHuman(ws *core.Workspace, triaged map[string]string, id string) bool {
	if !ws.Settings.Triage.Auto {
		return true
	}
	a := triaged[id]
	return a == "human" || a == "undo"
}

var evidenceRe = regexp.MustCompile("(?m)^  - 证据：(.*)$")

// Pending 返回要人处理的候选（按目标条目分组：已有条目在前、数量多的在前），以及冲突数和总数。
// 等自动分诊处理的不算在内，见 Queued。
func Pending(ws *core.Workspace) (groups []Group, conflicts, total int) {
	groups, conflicts, total, _ = pending(ws)
	return
}

// Queued 是等自动分诊处理的结论数（开着 triage.auto 时）。
func Queued(ws *core.Workspace) int {
	_, _, _, q := pending(ws)
	return q
}

func pending(ws *core.Workspace) (groups []Group, conflicts, total, queued int) {
	d := CardsDir(ws)
	by := map[string][]Item{}
	var order []string
	entries, _ := os.ReadDir(d)
	var names []string
	for _, it := range entries {
		if strings.HasSuffix(it.Name(), ".md") && !it.IsDir() {
			names = append(names, it.Name())
		}
	}
	sort.Strings(names)
	resolved, triaged := Resolved(ws), Triaged(ws)
	for _, f := range names {
		data, err := os.ReadFile(filepath.Join(d, f))
		if err != nil || !strings.Contains(string(data), "status: pending") {
			continue
		}
		text := string(data)
		for _, loc := range claimRe.FindAllStringSubmatchIndex(text, -1) {
			claim, target, tag := text[loc[2]:loc[3]], text[loc[4]:loc[5]], text[loc[6]:loc[7]]
			ev := ""
			if m := evidenceRe.FindStringSubmatch(text[loc[1]:]); m != nil {
				ev = m[1]
			}
			id := ClaimID(f, claim)
			if resolved[id] != "" {
				continue
			}
			if !NeedsHuman(ws, triaged, id) {
				queued++
				continue
			}
			if _, ok := by[target]; !ok {
				order = append(order, target)
			}
			by[target] = append(by[target], Item{f, claim, tag, ev})
			if strings.Contains(tag, "冲突") {
				conflicts++
			}
			total++
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		ni, nj := order[i] == "new", order[j] == "new"
		if ni != nj {
			return !ni
		}
		return len(by[order[i]]) > len(by[order[j]]) // 同样多时保持出现顺序
	})
	for _, t := range order {
		groups = append(groups, Group{t, by[t]})
	}
	return groups, conflicts, total, queued
}

// FormatPending 列出待处理的候选，按目标条目分组。
func FormatPending(ws *core.Workspace, prog string) string {
	groups, conflicts, total, queued := pending(ws)
	if total == 0 {
		if queued > 0 {
			return fmt.Sprintf("没有要你处理的候选；%d 条等自动分诊（每天的定时任务处理，或现在运行 `%s triage`）。", queued, prog)
		}
		return "没有待处理的候选卡。"
	}
	out := []string{fmt.Sprintf("待处理候选 %d 条（其中与条目冲突 %d 条），按目标条目：", total, conflicts)}
	for _, g := range groups {
		out = append(out, fmt.Sprintf("\n## %s（%d）", g.Target, len(g.Items)))
		for _, it := range g.Items {
			out = append(out, fmt.Sprintf("  - [%s] %s  ← %s", it.Tag, core.Head(it.Claim, 90), it.File))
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
