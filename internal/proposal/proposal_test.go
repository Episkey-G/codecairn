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
