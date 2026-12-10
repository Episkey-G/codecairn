package triage_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/agentmem"
	"github.com/Episkey-G/codecairn/internal/core"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
	"github.com/Episkey-G/codecairn/internal/triage"
)

type memFake struct{ recheck string }

func (f *memFake) ask(system, prompt string, schema map[string]any, repos []string) (map[string]any, float64) {
	switch {
	case strings.Contains(system, "记忆笔记"):
		if len(repos) != 1 {
			panic("核对要拿到仓库快照")
		}
		if strings.Contains(prompt, "30 秒") {
			return map[string]any{"verdict": "stale", "reason": "常量改成了 60 秒", "claim": "网关超时是 30 秒",
				"correction": "app/handler.go 里 Timeout 现在是 60 秒。",
				"quotes":     []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "const Timeout = 60 * time.Second"}}}, 0.01
		}
		return map[string]any{"verdict": "accurate", "reason": "Retry 返回 3",
			"quotes": []any{map[string]any{"repo": "svc", "path": "app/handler.go", "text": "func Retry() int { return 3 }"}}}, 0.01
	case strings.Contains(system, "独立复核一条候选事实"):
		return map[string]any{"answer": f.recheck, "reason": "x"}, 0.001
	}
	panic("unexpected prompt: " + system[:30])
}

func memSetup(t *testing.T) (*core.Workspace, *core.Store, agentmem.Dirs, string, string) {
	u := tk.NewUpstream(t)
	u.Push("app/handler.go", strings.ReplaceAll(handler, "30 * time.Second", "60 * time.Second"), "timeout 60")
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "gw"}: entry}, "")
	ws, st := tk.Open(t, root)
	home := t.TempDir()
	proj := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(core.RealPath(u.Local), "-")
	claude := filepath.Join(home, "claude", "projects", proj, "memory", "timeout.md")
	tk.WriteFile(t, claude, "---\nname: timeout\ntype: project\n---\n网关超时在 `app/handler.go` 里是 30 秒。\n")
	tk.WriteFile(t, filepath.Join(home, "claude", "projects", proj, "memory", "MEMORY.md"), "- [timeout](timeout.md)\n")
	tk.WriteFile(t, filepath.Join(home, "claude", "projects", proj, "memory", "me.md"), "---\ntype: user\n---\n喜欢短回答，`go test`。\n")
	tk.WriteFile(t, filepath.Join(home, "claude", "projects", "-other-place", "memory", "x.md"), "`foo()` 在别的项目\n")
	codex := filepath.Join(home, "codex", "memories", "MEMORY.md")
	tk.WriteFile(t, codex, "# Memories\n\n## svc 重试\n\nsvc 的 `Retry()` 返回 3 次。\n\n## 习惯\n\n回答用中文。\n")
	return ws, st, agentmem.Dirs{Claude: filepath.Join(home, "claude"), Codex: filepath.Join(home, "codex")}, claude, codex
}

func TestScanAgentMemory(t *testing.T) {
	ws, _, dirs, claude, codex := memSetup(t)
	notes := agentmem.Scan(ws, dirs)
	if len(notes) != 2 {
		t.Fatalf("只要对应到本库仓库的笔记（不含索引、user 类型、别的项目、没提到仓库的 Codex 小节）：%+v", notes)
	}
	keys := []string{notes[0].Key(), notes[1].Key()}
	if keys[0] != claude || keys[1] != codex+"#svc 重试" || !notes[0].Code || !notes[1].Code || notes[0].Repos[0] != "svc" {
		t.Fatalf("%v %+v", keys, notes)
	}
}

func TestCheckMemoryObserveThenAutoThenUndo(t *testing.T) {
	ws, st, dirs, claude, _ := memSetup(t)
	before := tk.ReadFile(t, claude)
	f := &memFake{recheck: "contradicts"}

	tr := triage.New(ws, st, f.ask)
	tr.Observe = true
	sum := tr.CheckMemory(agentmem.Scan(ws, dirs), 10, nil)
	if sum.Checked != 2 || sum.Stale != 1 || sum.Accurate != 1 || sum.Annotated != 0 || tk.ReadFile(t, claude) != before {
		t.Fatalf("观察档只记结果：%+v", sum)
	}
	if sum := triage.New(ws, st, f.ask).CheckMemory(agentmem.Scan(ws, dirs), 10, nil); sum.Checked != 0 {
		t.Fatalf("内容没变不重复核对：%+v", sum)
	}

	_ = os.Remove(ws.State(triage.MemoryLog))
	sum = triage.New(ws, st, f.ask).CheckMemory(agentmem.Scan(ws, dirs), 10, nil)
	after := tk.ReadFile(t, claude)
	if sum.Annotated != 1 || !strings.HasPrefix(after, strings.TrimRight(before, "\n")) || !strings.Contains(after, agentmem.MarkPrefix) ||
		!strings.Contains(after, "60 秒") || !strings.Contains(after, "`svc:app/handler.go`") {
		t.Fatalf("auto 在原文后面加说明：%+v\n%s", sum, after)
	}
	if sum := triage.New(ws, st, f.ask).CheckMemory(agentmem.Scan(ws, dirs), 10, nil); sum.Checked != 0 {
		t.Fatalf("加了说明不算内容变了：%+v", sum)
	}
	if n, err := triage.UndoMemory(ws, ""); err != nil || n != 1 || tk.ReadFile(t, claude) != before {
		t.Fatalf("undo 原样删掉说明：%d %v\n%s", n, err, tk.ReadFile(t, claude))
	}
}

func TestCheckMemoryNeedsIndependentRecheck(t *testing.T) {
	ws, st, dirs, claude, _ := memSetup(t)
	before := tk.ReadFile(t, claude)
	sum := triage.New(ws, st, (&memFake{recheck: "unclear"}).ask).CheckMemory(agentmem.Scan(ws, dirs), 10, nil)
	if sum.Stale != 0 || sum.Unverifiable != 1 || tk.ReadFile(t, claude) != before {
		t.Fatalf("独立复核没确认就不算过时：%+v", sum)
	}
}

func TestCheckMemoryAnnotatesCodexSection(t *testing.T) {
	ws, st, dirs, claude, codex := memSetup(t)
	_ = os.Remove(claude)
	tk.WriteFile(t, codex, "# Memories\n\n## svc 超时\n\nsvc 网关超时 30 秒，见 app/handler.go。\n\n## 习惯\n\n回答用中文。\n")
	before := tk.ReadFile(t, codex)
	sum := triage.New(ws, st, (&memFake{recheck: "contradicts"}).ask).CheckMemory(agentmem.Scan(ws, dirs), 10, nil)
	after := tk.ReadFile(t, codex)
	i, j := strings.Index(after, agentmem.MarkPrefix), strings.Index(after, "## 习惯")
	if sum.Annotated != 1 || i < 0 || i > j {
		t.Fatalf("说明加在小节末尾、下一个标题之前：%+v\n%s", sum, after)
	}
	if n, _ := triage.UndoMemory(ws, codex+"#svc 超时"); n != 1 || tk.ReadFile(t, codex) != before {
		t.Fatalf("undo:\n%s", tk.ReadFile(t, codex))
	}
}
