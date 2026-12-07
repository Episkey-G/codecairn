package tune

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/decide"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
	"github.com/Episkey-G/codecairn/internal/rename"
)

// Apply 把触发词写进条目的 frontmatter，记进 log.md；知识库是 git 仓库时单独提交一次（tune undo 可撤回）。
// 条目有没提交的改动时不写，返回原因：不和人手上的编辑混在一个提交里。
func Apply(ws *core.Workspace, store *core.Store, p Proposal) (commit, skipped string, err error) {
	e, err := store.Find(p.ID)
	if err != nil {
		return "", "", err
	}
	root := ws.Root
	isGit := gitx.IsRepo(root) && gitx.TopLevel(root) != ""
	if isGit && strings.TrimSpace(gitx.Run(root, "status", "--porcelain", "--", e.Path).Stdout) != "" {
		return "", "条目有没提交的改动，先提交再 tune", nil
	}
	data, err := os.ReadFile(e.Path)
	if err != nil {
		return "", "", err
	}
	trig := append(e.Triggers(), p.Phrase)
	text := rename.SetFront(string(data), "triggers", rename.FlowList(trig))
	if text == string(data) {
		return "", "frontmatter 写不进去（文件开头不是 ---）", nil
	}
	if err := os.WriteFile(e.Path, []byte(text), 0o644); err != nil {
		return "", "", err
	}
	index.Refresh(ws)
	note := fmt.Sprintf("补触发词“%s”：%d 个会话", p.Phrase, p.Sessions) + "这样问过、没被提示、Agent 自己打开了它；evals.md 回放没有回退"
	ledger.Journal(ws, "", "tune", e.ID, "", note)
	if !isGit {
		return "", "", nil
	}
	files := []string{e.Path}
	if lf := ws.Settings.LogFile; lf != "" && lf != "-" {
		files = append(files, ws.Path(lf))
	}
	add := append([]string{"add", "--"}, files...)
	msg := "tune: " + e.ID + " 补触发词 " + p.Phrase
	ci := append([]string{"commit", "-q", "--no-verify", "-m", msg, "--"}, files...)
	if gitx.Run(root, add...).OK() && gitx.Run(root, ci...).OK() {
		return strings.TrimSpace(gitx.Run(root, "rev-parse", "--short=12", "HEAD").Stdout), "", nil
	}
	return "（已写入，但 git 提交失败：改动留在工作区，看过 git status 后自己提交）", "", nil
}

// Undo 撤回一次 tune 的提交（git revert）。
func Undo(ws *core.Workspace, ref string) error {
	root := ws.Root
	msg := strings.TrimSpace(gitx.Run(root, "log", "-1", "--format=%s", ref).Stdout)
	if !strings.HasPrefix(msg, "tune: ") {
		return core.Errorf("%s 不是 tune 的提交（提交说明以 “tune: ” 开头）", ref)
	}
	if r := gitx.Run(root, "revert", "--no-edit", ref); !r.OK() {
		return core.Errorf("git revert 失败：%s", strings.TrimSpace(r.Stderr))
	}
	index.Refresh(ws)
	// 撤回过的不再提议
	if rest := strings.TrimPrefix(msg, "tune: "); strings.Contains(rest, " 补触发词 ") {
		id, phrase, _ := strings.Cut(rest, " 补触发词 ")
		ledger.Append(ws, UndoLog, map[string]string{"time": ledger.UTC(), "id": id, "phrase": phrase, "commit": ref})
	}
	return nil
}

// UndoLog 记撤回过的触发词：state/tune-undo.jsonl。
const UndoLog = "tune-undo.jsonl"

// blocked 是不再提议的“条目+触发词”：撤回过的，或者人在 decisions 里标了不同意的。
func blocked(ws *core.Workspace) map[string]bool {
	out := map[string]bool{}
	if b, err := os.ReadFile(ws.State(UndoLog)); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			var r struct{ ID, Phrase string }
			if json.Unmarshal([]byte(l), &r) == nil && r.ID != "" {
				out[r.ID+"+"+r.Phrase] = true
			}
		}
	}
	st := decide.Load(ws)
	for _, d := range st.Decisions {
		if j, ok := st.Judged[d.ID]; ok && d.Action == "tune" && !j.Agree {
			out[d.Key] = true
		}
	}
	return out
}
