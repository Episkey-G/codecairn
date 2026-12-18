package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/agentmem"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/triage"
)

// runMemory 是 codecairn memory：核对 Agent 自带的记忆（Claude Code 自动记忆、Codex 记忆）。
//
//	memory [--json]                 列出和本库仓库有关的记忆、讲代码的有几条、最近的核对结果
//	memory check [--limit N] [--dry-run] [--observe|--auto]
//	memory undo [<记忆>|--all]       删掉 codecairn 加在笔记后面的说明
func runMemory(env *Env, root string, rest []string) (int, error) {
	a, err := parse(rest, []string{"json", "dry-run", "observe", "auto", "all", "clear"}, []string{"limit"})
	if err != nil {
		return 0, err
	}
	ws, store, err := open(root)
	if err != nil {
		return 0, err
	}
	sub := ""
	if len(a.pos) > 0 {
		sub = a.pos[0]
	}
	if a.bools["clear"] && sub != "handoff" {
		return 0, core.Errorf("--clear requires handoff")
	}
	switch sub {
	case "repairs", "facts", "search", "read", "history", "resume", "handoff":
		for flag := range a.bools {
			if flag != "clear" && !((sub == "facts" || sub == "repairs") && flag == "json") {
				return 0, core.Errorf("memory %s: unsupported --%s", sub, flag)
			}
		}
		if len(a.vals) > 0 {
			return 0, core.Errorf("memory %s: unsupported --limit", sub)
		}
		return localMemory(env, store, sub, a.pos[1:], a.bools["clear"], a.bools["json"])
	case "", "list", "scan":
		notes := agentmem.Scan(ws, agentmem.Dirs{})
		if a.bools["json"] {
			data, _ := json.MarshalIndent(struct {
				Notes  []agentmem.Note                `json:"notes"`
				Latest map[string]triage.MemoryRecord `json:"latest"`
			}{notes, triage.LatestMemory(ws)}, "", "  ")
			env.out(string(data))
			return 0, nil
		}
		env.out(formatMemory(notes, triage.LatestMemory(ws), decide.Mode(ws.Settings.Memory.Mode, false)))
		return 0, nil

	case "check":
		mode := decide.Mode(ws.Settings.Memory.Mode, false)
		switch {
		case a.bools["auto"]:
			mode = decide.Auto
		case a.bools["observe"]:
			mode = decide.Observe
		}
		if mode == decide.Off {
			return 0, core.Errorf("memory.mode 是 off；要核对就加 --observe（只记结果）或 --auto（过时的笔记后面加说明）")
		}
		max := ws.Settings.Memory.MaxItems
		if v := a.vals["limit"]; v != "" {
			if _, err := fmt.Sscanf(v, "%d", &max); err != nil {
				return 0, core.Errorf("--limit 要是整数")
			}
		}
		if distill.ClaudeBin() == "" {
			return 0, core.Errorf("memory check：找不到 claude 命令")
		}
		t := triage.New(ws, store, nil)
		t.DryRun, t.Observe = a.bools["dry-run"], mode == decide.Observe
		sum := t.CheckMemory(agentmem.Scan(ws, agentmem.Dirs{}), max, env.out)
		env.out(triage.FormatMemory(sum, t.Observe, t.DryRun))
		return 0, nil

	case "undo":
		key := ""
		if len(a.pos) == 2 {
			key = a.pos[1]
		} else if !a.bools["all"] {
			return 0, core.Errorf("用法：memory undo <记忆> | memory undo --all")
		}
		n, err := triage.UndoMemory(ws, key)
		if err != nil {
			return 0, err
		}
		env.out(fmt.Sprintf("撤回了 %d 处说明", n))
		return 0, nil
	}
	return 0, core.Errorf("用法：memory [--json] | memory check [--limit N] [--dry-run] [--observe|--auto] | memory undo <记忆>|--all")
}

func formatMemory(notes []agentmem.Note, latest map[string]triage.MemoryRecord, mode string) string {
	byAgent := map[string][2]int{}
	verdicts := map[string]int{}
	var stale []triage.MemoryRecord
	for _, n := range notes {
		c := byAgent[n.Agent]
		c[0]++
		if n.Code {
			c[1]++
		}
		byAgent[n.Agent] = c
		if r, ok := latest[n.Key()]; ok && r.Hash == n.Hash {
			verdicts[r.Verdict]++
			if r.Verdict == "stale" {
				stale = append(stale, r)
			}
		}
	}
	var b strings.Builder
	if len(notes) == 0 {
		return "没有找到和本库仓库有关的 Agent 记忆（Claude Code：~/.claude/projects/*/memory；Codex：~/.codex/memories/MEMORY.md）"
	}
	agents := make([]string, 0, len(byAgent))
	for k := range byAgent {
		agents = append(agents, k)
	}
	sort.Strings(agents)
	for _, k := range agents {
		fmt.Fprintf(&b, "%s：%d 条和本库仓库有关，其中 %d 条讲代码\n", k, byAgent[k][0], byAgent[k][1])
	}
	fmt.Fprintf(&b, "已核对（内容没变的）：还对 %d、已过时 %d、核对不了 %d（memory.mode: %s）\n",
		verdicts["accurate"], verdicts["stale"], verdicts["unverifiable"], mode)
	for _, r := range stale {
		mark := "未标注"
		if r.Added != "" {
			mark = "已标注"
		}
		fmt.Fprintf(&b, "- 过时（%s）%s：%s → %s\n", mark, r.Key, core.Head(r.Claim, 60), core.Head(r.Correction, 80))
	}
	return strings.TrimRight(b.String(), "\n")
}
