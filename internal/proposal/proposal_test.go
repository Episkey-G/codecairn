package proposal_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/proposal"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const entry = "---\ntitle: 签名\nverified_commits:\n  svc: SHA\nwatch_paths:\n  svc: [app/handler.go]\n---\n> **速览**：`VerifySignature` 必须在鉴权之前。\n"

func setup(t *testing.T) (*core.Workspace, *core.Store, *core.Entry) {
	u := tk.NewUpstream(t)
	sha := u.Head()
	u.Push("app/handler.go", "package app\n// x\n", "comment")
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "e"}: strings.ReplaceAll(entry, "SHA", sha)}, "")
	ws, st := tk.Open(t, root)
	e, _ := st.Find("e")
	fresh.RecordReceipts(ws, fresh.CheckEntry(ws, e, false, nil)) // 照常流程：先 check 看过新提交再核实
	return ws, st, e
}

func collect(out *[]string) func(string) { return func(s string) { *out = append(*out, s) } }

func TestProposeConfirmFlow(t *testing.T) {
	ws, st, _ := setup(t)
	t.Setenv("CLAUDE_SESSION_ID", "sess-1234567890")
	msg, err := proposal.Propose(ws, st, "e", "只加了注释")
	if err != nil || !strings.Contains(msg, "codecairn confirm e") {
		t.Fatalf("%v %s", err, msg)
	}
	if p := proposal.Pending(ws); len(p) != 1 || p[0].ID != "e" {
		t.Fatalf("pending %v", p)
	}
	var out []string
	if _, err := proposal.Confirm(ws, st, nil, nil, false, "", collect(&out)); err == nil || !strings.Contains(err.Error(), "终端") {
		t.Fatalf("needs tty: %v", err)
	}
	if n, _ := proposal.Confirm(ws, st, nil, func(string) string { return "n" }, true, "", collect(&out)); n != 0 || len(proposal.Pending(ws)) != 1 {
		t.Fatal("no should keep proposal")
	}
	if !strings.Contains(strings.Join(out, "\n"), "只加了注释") {
		t.Fatal("describe should show the note")
	}
	if n, err := proposal.Confirm(ws, st, nil, func(string) string { return "y" }, true, "2026-12-03", collect(&out)); n != 1 || err != nil {
		t.Fatalf("confirm %d %v", n, err)
	}
	e, _ := st.Find("e")
	text := tk.ReadFile(t, e.Path)
	if !strings.Contains(text, "verified_by: agent-proposed+human") || !strings.Contains(text, "verified_at: 2026-12-03") {
		t.Fatal(text)
	}
	if len(proposal.Pending(ws)) != 0 {
		t.Fatal("proposal should be removed")
	}
	if s := fresh.CheckEntry(ws, e, false, nil).Status(); s != fresh.Fresh {
		t.Fatalf("after confirm %s", s)
	}
	var log map[string]any
	_ = json.Unmarshal([]byte(strings.TrimSpace(tk.ReadFile(t, ws.State("stamp-log.jsonl")))), &log)
	if log["id"] != "e" || log["by"] != "agent-proposed+human" {
		t.Fatalf("log %v", log)
	}
}

func TestConfirmRejectsEntryEditedAfterProposal(t *testing.T) {
	ws, st, e := setup(t)
	if _, err := proposal.Propose(ws, st, "e", ""); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(e.Path, os.O_APPEND|os.O_WRONLY, 0o644)
	_, _ = f.WriteString("\n提议之后偷偷改的\n")
	_ = f.Close()
	var out []string
	n, _ := proposal.Confirm(ws, st, nil, func(string) string { return "y" }, true, "", collect(&out))
	if n != 0 || !strings.Contains(strings.Join(out, "\n"), "被改过") || len(proposal.Pending(ws)) != 1 {
		t.Fatalf("n=%d %v", n, out)
	}
}

func TestAgentVerifyWritesJournal(t *testing.T) {
	ws, st, e := setup(t)
	if _, err := proposal.AgentVerify(ws, st, "e", ""); err == nil {
		t.Fatal("没写复核结论要拒绝")
	}
	msg, err := proposal.AgentVerify(ws, st, "e", "读了 1 个提交，只加了注释，说法都还成立")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "log.md") {
		t.Fatal(msg)
	}
	log := tk.ReadFile(t, ws.Path("log.md"))
	if !strings.HasPrefix(log, "# 知识库日志") || !strings.Contains(log, "] verify | e | agent\n\n读了 1 个提交") || !strings.Contains(log, "提交：svc ") {
		t.Fatal(log)
	}
	if text := tk.ReadFile(t, e.Path); !strings.Contains(text, "verified_by: agent") {
		t.Fatal(text)
	}
	// 再核实一次：追加，不重写开头
	if _, err := proposal.AgentVerify(ws, st, "e", "第二次"); err != nil {
		t.Fatal(err)
	}
	log = tk.ReadFile(t, ws.Path("log.md"))
	if strings.Count(log, "# 知识库日志") != 1 || strings.Count(log, "] verify | e | agent") != 2 {
		t.Fatal(log)
	}
}

func TestJournalCanBeDisabled(t *testing.T) {
	ws, st, _ := setup(t)
	ws.Settings.LogFile = "-"
	if _, err := proposal.AgentVerify(ws, st, "e", "结论"); err != nil {
		t.Fatal(err)
	}
	if core.IsFile(ws.Path("log.md")) {
		t.Fatal("log_file: - 时不写日志")
	}
}

// 知识库是 git 仓库时，Agent 核实要把条目和日志提交掉，不让会话里的改动只躺在工作区；别的文件不动。
func TestAgentVerifyCommitsEntry(t *testing.T) {
	ws, st, e := setup(t)
	tk.Sh(t, ws.Root, "git", "init", "-q")
	tk.Sh(t, ws.Root, "git", "-c", "user.name=t", "-c", "user.email=t@t", "add", "-A")
	tk.Sh(t, ws.Root, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init")
	tk.Sh(t, ws.Root, "git", "config", "user.name", "t")
	tk.Sh(t, ws.Root, "git", "config", "user.email", "t@t")
	tk.WriteFile(t, e.Path, tk.ReadFile(t, e.Path)+"\n会话里补的一句。\n")
	other := filepath.Join(ws.Root, "notes.txt")
	tk.WriteFile(t, other, "别动我\n")
	msg, err := proposal.AgentVerify(ws, st, "e", "补了一句，说法都还成立")
	if err != nil || !strings.Contains(msg, "已提交到知识库") {
		t.Fatalf("%s %v", msg, err)
	}
	status := tk.Sh(t, ws.Root, "git", "status", "--porcelain")
	if strings.Contains(status, filepath.Base(e.Path)) || strings.Contains(status, "log.md") || !strings.Contains(status, "notes.txt") {
		t.Fatalf("status: %q", status)
	}
	if body := tk.Sh(t, ws.Root, "git", "show", "HEAD:"+strings.TrimPrefix(e.Path, ws.Root+"/")); !strings.Contains(body, "会话里补的一句") {
		t.Fatal(body)
	}
}
