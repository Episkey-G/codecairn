// Package proposal 是两步核实：Agent 提议，人确认。
//
//	stamp <id> --propose --note "…"   Agent 复核完条目后提议：记下要刷到的提交、复核结论、条目内容的哈希
//	confirm [id…]                     人在终端里逐条看提议（提交范围、结论、条目改动）后确认，才真正写进条目
//
// 闸：confirm 和直接 stamp 都要求标准输入是终端（Agent 的命令执行没有终端），配置 stamp.require_tty 可关。
// 提议之后条目又被改过（哈希对不上）就拒绝确认，要重新提议：确认的必须是提议时的那个版本。
// 提议放在本地状态目录（不进 git）；确认结果追加到 stamp-log.jsonl。
package proposal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/ledger"
)

// HeadPair 是一个仓库的新旧提交。
type HeadPair struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// Proposal 是一份核实提议。
type Proposal struct {
	ID          string              `json:"id"`
	Pack        string              `json:"pack"`
	Created     string              `json:"created"`
	Proposer    string              `json:"proposer"`
	Note        string              `json:"note"`
	Heads       map[string]HeadPair `json:"heads"`
	Order       []string            `json:"order,omitempty"`
	EntrySHA256 string              `json:"entry_sha256"`
}

func dir(ws *core.Workspace) string             { return ws.State("proposals") }
func path(ws *core.Workspace, id string) string { return filepath.Join(dir(ws), id+".json") }

func fileSHA(p string) string {
	data, _ := os.ReadFile(p)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// IsTTY 判断标准输入是不是终端。测试里可替换。
// /dev/null 也是字符设备，要单独排除：Agent 的子进程常把标准输入接到它上面。
var IsTTY = func() bool {
	fi, err := os.Stdin.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, null) {
		return false
	}
	return true
}

// RequireHuman 在配置要求时，拒绝非终端的调用。
func RequireHuman(ws *core.Workspace, what string, tty bool) error {
	if ws.Settings.Stamp.RequireTTY && !tty {
		return core.Errorf("%s 需要在终端里由人执行（Agent 请用 `codecairn stamp <id> --propose --note \"复核结论\"`）。"+
			"不需要这道闸时，在 codecairn.yml 里设 stamp.require_tty: false", what)
	}
	return nil
}

func order(p *Proposal) []string {
	if len(p.Order) == len(p.Heads) {
		return p.Order
	}
	keys := make([]string, 0, len(p.Heads))
	for k := range p.Heads {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Propose 记一份提议。
func Propose(ws *core.Workspace, store *core.Store, id, note string) (string, error) {
	e, err := store.Find(id)
	if err != nil {
		return "", err
	}
	heads, skips, problems := fresh.PlanStamp(ws, e)
	if len(problems) > 0 {
		return "", core.Errorf("说法指纹对不上，先改条目再提议：\n  %s", strings.Join(problems, "\n  "))
	}
	if len(heads.Repos) == 0 {
		reason := strings.Join(skips, "；")
		if reason == "" {
			reason = "没有 verified"
		}
		return "", core.Errorf("%s 没有可以核实的锚点（%s）", id, reason)
	}
	proposer := os.Getenv("CLAUDE_SESSION_ID")
	if proposer == "" {
		proposer = os.Getenv("CODEX_SESSION_ID")
	}
	if proposer == "" {
		proposer = "cli"
	}
	p := &Proposal{ID: e.ID, Pack: e.Pack, Created: time.Now().Format("2006-01-02T15:04:05"), Proposer: proposer,
		Note: strings.TrimSpace(note), Heads: map[string]HeadPair{}, Order: heads.Repos, EntrySHA256: fileSHA(e.Path)}
	for _, r := range heads.Repos {
		p.Heads[r] = HeadPair{heads.By[r].Old, heads.By[r].New}
	}
	if err := os.MkdirAll(dir(ws), 0o755); err != nil {
		return "", err
	}
	data, err := index.MarshalJSON(p, " ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path(ws, e.ID), data, 0o644); err != nil {
		return "", err
	}
	out := []string{"已提议核实 " + e.ID + "："}
	for _, r := range heads.Repos {
		old := heads.By[r].Old
		if old == "" {
			old = "（无）"
		}
		out = append(out, fmt.Sprintf("  %s：%s → %s", r, old, heads.By[r].New))
	}
	for _, s := range skips {
		out = append(out, "  "+s)
	}
	out = append(out, fmt.Sprintf("请用户在终端里运行 `codecairn confirm %s` 确认。", e.ID))
	return strings.Join(out, "\n"), nil
}

// Pending 列出待确认的提议（按文件名排序）。
func Pending(ws *core.Workspace) []*Proposal {
	items, err := os.ReadDir(dir(ws))
	if err != nil {
		return nil
	}
	var names []string
	for _, it := range items {
		if strings.HasSuffix(it.Name(), ".json") {
			names = append(names, it.Name())
		}
	}
	sort.Strings(names)
	var out []*Proposal
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(dir(ws), n))
		if err != nil {
			continue
		}
		var p Proposal
		if json.Unmarshal(data, &p) == nil {
			out = append(out, &p)
		}
	}
	return out
}

// Describe 给人看的提议摘要：每个仓库的提交范围里触及关注路径的提交、复核结论、条目在 git 里的未提交改动。
func Describe(ws *core.Workspace, store *core.Store, p *Proposal, maxCommits int) (string, error) {
	e, err := store.Find(p.ID)
	if err != nil {
		return "", err
	}
	who := "命令行"
	if p.Proposer != "cli" {
		who = "Agent 会话 " + headN(p.Proposer, 8)
	}
	lines := []string{fmt.Sprintf("## %s：%s", e.ID, e.Title()), fmt.Sprintf("提议：%s（%s）", p.Created, who)}
	if p.Note != "" {
		lines = append(lines, "复核结论："+p.Note)
	}
	watch := map[string][]string{}
	for _, a := range e.Anchors {
		watch[a.Repo] = a.Watch
	}
	for _, repo := range order(p) {
		h := p.Heads[repo]
		old := h.Old
		if old == "" {
			old = "（无）"
		}
		lines = append(lines, fmt.Sprintf("- %s：%s → %s", repo, old, h.New))
		local := ws.Repos[repo]
		if local != "" && h.Old != "" && h.Old != h.New && len(watch[repo]) > 0 {
			commits, _ := gitx.LogPaths(local, h.Old, h.New, watch[repo])
			for i, c := range commits {
				if i >= maxCommits {
					lines = append(lines, fmt.Sprintf("    …另有 %d 个", len(commits)-maxCommits))
					break
				}
				lines = append(lines, "    "+c)
			}
		}
	}
	if gitx.IsRepo(ws.Root) {
		r := gitx.Run(ws.Root, "diff", "--stat", "--", e.Path)
		if s := strings.TrimSpace(r.Stdout); s != "" {
			rel, _ := filepath.Rel(ws.Root, e.Path)
			lines = append(lines, fmt.Sprintf("条目有未提交的改动（`git -C %s diff -- %s` 查看）：", core.Display(ws.Root), rel))
			for _, l := range strings.Split(s, "\n") {
				lines = append(lines, "    "+l)
			}
		}
	}
	return strings.Join(lines, "\n"), nil
}

func headN(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Confirm 逐条确认。ask(prompt) 返回用户输入；返回确认的条目数。
func Confirm(ws *core.Workspace, store *core.Store, ids []string, ask func(string) string, tty bool, today string, out func(string)) (int, error) {
	if err := RequireHuman(ws, "确认核实", tty); err != nil {
		return 0, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var props []*Proposal
	for _, p := range Pending(ws) {
		if len(ids) == 0 || want[p.ID] {
			props = append(props, p)
		}
	}
	if len(props) == 0 {
		if len(ids) == 0 {
			out("没有待确认的核实提议。")
		} else {
			out("这些条目没有待确认的提议：" + strings.Join(ids, "、"))
		}
		return 0, nil
	}
	done := 0
	for _, p := range props {
		e, err := store.Find(p.ID)
		if err != nil {
			return done, err
		}
		desc, err := Describe(ws, store, p, 10)
		if err != nil {
			return done, err
		}
		out(desc)
		if fileSHA(e.Path) != p.EntrySHA256 {
			out(fmt.Sprintf("✗ 条目在提议之后又被改过，不能确认这个提议；改完后重新 `codecairn stamp %s --propose`。\n", e.ID))
			continue
		}
		answer := strings.ToLower(strings.TrimSpace(ask(fmt.Sprintf("确认核实 %s？[y/N] ", e.ID))))
		if answer != "y" && answer != "yes" && answer != "是" {
			out(fmt.Sprintf("跳过 %s（提议保留）\n", e.ID))
			continue
		}
		heads := fresh.Heads{Repos: order(p), By: map[string]fresh.Head{}}
		for r, h := range p.Heads {
			heads.By[r] = fresh.Head{Old: h.Old, New: h.New}
		}
		by := "human"
		if p.Proposer != "cli" {
			by = "agent-proposed+human"
		}
		msgs, err := fresh.Stamp(ws, e, today, &heads, by)
		if err != nil {
			return done, err
		}
		for _, m := range msgs {
			out("  " + m)
		}
		_ = os.Remove(path(ws, e.ID))
		ledger.Append(ws, "stamp-log.jsonl", map[string]any{"time": ledger.UTC(), "id": e.ID, "heads": p.Heads,
			"proposer": p.Proposer, "note": p.Note, "by": by})
		out(fmt.Sprintf("✓ 已核实 %s\n", e.ID))
		done++
	}
	return done, nil
}

// Drop 驳回一条提议：删掉提议文件，在 stamp-log 里记一笔。条目本身不动。
func Drop(ws *core.Workspace, id, by string) error {
	p := path(ws, id)
	if !core.IsFile(p) {
		return core.Errorf("%s 没有待确认的提议", id)
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	ledger.Append(ws, "stamp-log.jsonl", map[string]any{"time": ledger.UTC(), "id": id, "dropped": true, "by": by})
	return nil
}
