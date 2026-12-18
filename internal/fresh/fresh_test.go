package fresh_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/audit"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const newStyle = `---
title: handler 的坑
type: ref
kind: pitfall
status: verified
verified_at: 2026-01-01
anchors:
  - repo: svc
    paths: [app/handler.go]
    verified: SHA  # 核过 handler
---
正文
`

const legacy = `---
title: 旧写法
type: sop
kind: op
status: verified
verified_at: 2026-01-01
code_paths:
  svc: [app/handler.go]
watch_paths:
  svc: [app/handler.go]
verified_commits:
  svc: SHA  # 注释保留
---
正文
`

func kb(t *testing.T, u *tk.Upstream, entries map[tk.PackKey]string) (*core.Workspace, *core.Store) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local}, entries, "")
	return tk.Open(t, root)
}

func find(t *testing.T, s *core.Store, id string) *core.Entry {
	t.Helper()
	e, err := s.Find(id)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func anyLine(lines []string, sub string) bool {
	for _, l := range lines {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

func TestFreshThenChangedThenStamp(t *testing.T) {
	for name, tmpl := range map[string]string{"anchors": newStyle, "legacy": legacy} {
		t.Run(name, func(t *testing.T) {
			u := tk.NewUpstream(t)
			ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "e1"}: strings.ReplaceAll(tmpl, "SHA", u.Head())})
			e := find(t, st, "e1")
			if s := fresh.CheckEntry(ws, e, true, nil).Status(); s != fresh.Fresh {
				t.Fatalf("want FRESH, got %s", s)
			}
			u.Write("README.md", "unrelated\n")
			u.Commit("readme only")
			if s := fresh.CheckEntry(ws, e, true, nil).Status(); s != fresh.Fresh { // 无关路径的提交不算
				t.Fatalf("want FRESH, got %s", s)
			}
			u.Write("app/handler.go", "package app\n// changed\n")
			newSHA := u.Commit("touch handler")
			res := fresh.CheckEntry(ws, e, true, nil)
			if res.Status() != fresh.Changed || !anyLine(res.Lines(), "touch handler") || !anyLine(res.Lines(), "git -C") {
				t.Fatalf("want CHANGED with commit and diff cmd, got %s %v", res.Status(), res.Lines())
			}
			msgs, err := fresh.Stamp(ws, e, "2026-02-02", nil, "")
			if err != nil || len(msgs) != 1 || msgs[0] != "svc → "+newSHA {
				t.Fatalf("stamp: %v %v", msgs, err)
			}
			text := tk.ReadFile(t, e.Path)
			if !strings.Contains(text, "verified_at: 2026-02-02") || !strings.Contains(text, newSHA) ||
				!(strings.Contains(text, "注释保留") || strings.Contains(text, "核过 handler")) {
				t.Fatalf("stamped text wrong:\n%s", text)
			}
			if s := fresh.CheckEntry(ws, find(t, st, "e1"), true, nil).Status(); s != fresh.Fresh {
				t.Fatalf("after stamp want FRESH, got %s", s)
			}
		})
	}
}

func TestStampLegacyOnlyTouchesVerifiedCommitsBlock(t *testing.T) {
	// code_paths 写在 verified_commits 前面：旧实现会把 code_paths 那行改坏
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "e"}: strings.ReplaceAll(legacy, "SHA", u.Head())})
	u.Push("app/handler.go", "x\n", "c")
	if _, err := fresh.Stamp(ws, find(t, st, "e"), "2026-02-02", nil, ""); err != nil {
		t.Fatal(err)
	}
	if text := tk.ReadFile(t, find(t, st, "e").Path); !strings.Contains(text, "svc: [app/handler.go]") {
		t.Fatalf("code_paths changed:\n%s", text)
	}
}

func TestUnknownCases(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{
		{Pack: "demo", ID: "no-repo"}: strings.ReplaceAll(strings.ReplaceAll(legacy, "svc", "ghost"), "SHA", "abc"),
		{Pack: "demo", ID: "no-sha"}:  "---\ntitle: x\nwatch_paths:\n  svc: [app/handler.go]\n---\n",
		{Pack: "demo", ID: "bad-sha"}: strings.ReplaceAll(legacy, "SHA", "deadbeef0000"),
	})
	for id, needle := range map[string]string{"no-repo": "仓库登记里没有", "no-sha": "没有 verified", "bad-sha": "找不到 commit"} {
		res := fresh.CheckEntry(ws, find(t, st, id), false, nil)
		if res.Status() != fresh.Unknown || !strings.Contains(res.Lines()[0], needle) {
			t.Errorf("%s: %s %v", id, res.Status(), res.Lines())
		}
	}
}

func TestCheckAllWritesReport(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "e1"}: strings.ReplaceAll(newStyle, "SHA", u.Head())})
	report, _, err := fresh.CheckAll(ws, st, true, false, "kb")
	if err != nil || !strings.HasPrefix(report, "kb 巡检") || !strings.Contains(report, "FRESH 1") {
		t.Fatalf("%v %s", err, report)
	}
	if got := strings.TrimSpace(tk.ReadFile(t, ws.State("last-check.txt"))); got != report {
		t.Fatal("last-check.txt mismatch")
	}
	if st := fresh.LoadStatus(ws).Entries["e1"]; st.Status != "FRESH" || st.Anchors[0].Repo != "svc" {
		t.Fatalf("freshness.json: %+v", st)
	}
}

const edgeEntry = "---\ntitle: t\nverified_commits:\n  svc: SHA\nwatch_paths:\n  svc: [PATH]\n---\n"

func edge(t *testing.T, repo, sha, path string) *fresh.Result {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": repo},
		map[tk.PackKey]string{{Pack: "demo", ID: "e"}: strings.NewReplacer("SHA", sha, "PATH", path).Replace(edgeEntry)}, "")
	ws, st := tk.Open(t, root)
	return fresh.CheckEntry(ws, find(t, st, "e"), false, nil)
}

func TestRepoWithoutRemoteUsesLocalHead(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "local")
	tk.WriteFile(t, filepath.Join(repo, "app/handler.go"), "x\n")
	tk.Sh(t, repo, "git", "init", "-q", "-b", "master")
	tk.Sh(t, repo, "git", "add", "-A")
	tk.Sh(t, repo, "git", "commit", "-q", "-m", "init")
	res := edge(t, repo, tk.Sh(t, repo, "git", "rev-parse", "--short=12", "HEAD"), "app/handler.go")
	if res.Status() != fresh.Fresh || !strings.Contains(res.Lines()[0], "没有远端，对照本地 HEAD") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
}

func TestShallowCloneIsUnknown(t *testing.T) {
	u := tk.NewUpstream(t)
	sha := u.Head()
	u.Write("app/handler.go", "y\n")
	u.Commit("second")
	shallow := filepath.Join(t.TempDir(), "shallow")
	tk.Sh(t, filepath.Dir(shallow), "git", "clone", "-q", "--depth", "1", "file://"+u.Origin, shallow)
	if res := edge(t, shallow, sha, "app/handler.go"); res.Status() != fresh.Unknown || !strings.Contains(res.Lines()[0], "浅克隆") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
}

func TestDeletedIsGoneRenamedIsChanged(t *testing.T) {
	u := tk.NewUpstream(t)
	sha := u.Head()
	tk.Sh(t, u.Origin, "git", "rm", "-q", "app/handler.go")
	u.Commit("drop")
	u.Fetch()
	if res := edge(t, u.Local, sha, "app/handler.go"); res.Status() != fresh.Gone {
		t.Fatalf("want GONE, got %s", res.Status())
	}
	u2 := tk.NewUpstream(t)
	sha2 := u2.Head()
	tk.Sh(t, u2.Origin, "git", "mv", "app/handler.go", "app/handlers.go")
	u2.Commit("rename")
	u2.Fetch()
	res := edge(t, u2.Local, sha2, "app/handler.go")
	if res.Status() != fresh.Changed || !anyLine(res.Lines(), "app/handler.go → app/handlers.go") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
}

func TestRemoteWithoutDefaultBranchIsUnknown(t *testing.T) {
	u := tk.NewUpstream(t)
	sha := u.Head()
	tk.Sh(t, u.Local, "git", "update-ref", "-d", "refs/remotes/origin/HEAD")
	for _, ref := range strings.Fields(tk.Sh(t, u.Local, "git", "for-each-ref", "--format=%(refname)", "refs/remotes")) {
		tk.Sh(t, u.Local, "git", "update-ref", "-d", ref)
	}
	if res := edge(t, u.Local, sha, "app/handler.go"); res.Status() != fresh.Unknown || !strings.Contains(res.Lines()[0], "解析不出远端主分支") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
}

// ---------- TOUCHED：说法指纹与正文标识符 ----------

const handler = "package app\n\nfunc VerifySignature(req Request) error {\n\treturn nil\n}\n\nfunc Other() {}\n"

const identEntry = "---\ntitle: 签名\nverified_commits:\n  svc: SHA\nwatch_paths:\n  svc: [app/handler.go]\n---\n> **速览**：`VerifySignature` 必须在鉴权之前。\n"

const claimEntry = `---
title: 签名
anchors:
  - repo: svc
    paths: [app/handler.go]
    verified: SHA
    claims:
      - text: 签名校验函数存在
        file: app/handler.go
        fingerprint: "func VerifySignature(req Request) error"
---
正文
`

func setup(t *testing.T, tmpl string) (*tk.Upstream, *core.Workspace, *core.Store) {
	u := tk.NewUpstream(t)
	sha := u.Push("app/handler.go", handler, "handler")
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "e"}: strings.ReplaceAll(tmpl, "SHA", sha)})
	return u, ws, st
}

func TestJudgeRules(t *testing.T) {
	c := core.Claim{Text: "说法", File: "a.go", Fingerprint: "func A"}
	if s, _ := fresh.Judge([]fresh.ClaimCount{{c, 1}}, nil, nil); s != fresh.Touched {
		t.Error("unique fingerprint should be TOUCHED")
	}
	if s, why := fresh.Judge([]fresh.ClaimCount{{c, 0}}, nil, nil); s != fresh.Changed || !strings.Contains(why[0], "找不到") {
		t.Error("missing fingerprint should be CHANGED")
	}
	if _, why := fresh.Judge([]fresh.ClaimCount{{c, 2}}, nil, nil); !strings.Contains(why[0], "不再唯一") {
		t.Error("duplicate fingerprint")
	}
	blob := func(s string) *string { return &s }
	cases := []struct {
		idents []string
		text   string
		want   string
	}{
		{[]string{"VerifySignature"}, "x := 1", fresh.Touched},
		{[]string{"VerifySignature"}, "VerifySignature(x)", fresh.Changed},
		{[]string{"Verify"}, "VerifySignature(x)", fresh.Touched}, // 按词边界
		{nil, "anything", fresh.Changed},                          // 没有依据可判断
	}
	for _, c := range cases {
		if s, _ := fresh.Judge(nil, c.idents, blob(c.text)); s != c.want {
			t.Errorf("%v in %q: want %s got %s", c.idents, c.text, c.want, s)
		}
	}
}

func TestIdentifierBasedTouchedThenChanged(t *testing.T) {
	u, ws, st := setup(t, identEntry)
	u.Push("app/handler.go", handler+"\nfunc Unrelated() {}\n", "unrelated")
	res := fresh.CheckEntry(ws, find(t, st, "e"), false, nil)
	if res.Status() != fresh.Touched || !anyLine(res.Lines(), "没有碰到条目提到的 1 个标识符") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
	u.Push("app/handler.go", strings.Replace(handler, "return nil", "return check()", 1), "touch VerifySignature body")
	res = fresh.CheckEntry(ws, find(t, st, "e"), false, nil)
	if res.Status() != fresh.Changed || !anyLine(res.Lines(), "VerifySignature") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
}

func TestClaimBasedTouchedChangedAndStampRefusal(t *testing.T) {
	u, ws, st := setup(t, claimEntry)
	u.Push("app/handler.go", strings.Replace(handler, "return nil", "return check()", 1), "body change keeps signature")
	if s := fresh.CheckEntry(ws, find(t, st, "e"), false, nil).Status(); s != fresh.Touched {
		t.Fatalf("want TOUCHED, got %s", s)
	}
	u.Push("app/handler.go", strings.Replace(handler, "VerifySignature(req Request)", "VerifySignature(ctx Ctx, req Request)", 1), "sig")
	res := fresh.CheckEntry(ws, find(t, st, "e"), false, nil)
	if res.Status() != fresh.Changed || !anyLine(res.Lines(), "签名校验函数存在") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
	if _, err := fresh.Stamp(ws, find(t, st, "e"), "", nil, ""); err == nil || !strings.Contains(err.Error(), "指纹对不上") {
		t.Fatalf("stamp should refuse: %v", err)
	}
}

func TestCheckAllCountsTouchedWithoutNotifying(t *testing.T) {
	u, ws, st := setup(t, identEntry)
	u.Push("app/handler.go", handler+"\n// x\n", "comment")
	var sent []string
	orig := fresh.Notify
	fresh.Notify = func(title, msg string, ws *core.Workspace, view string) { sent = append(sent, title) }
	defer func() { fresh.Notify = orig }()
	report, _, err := fresh.CheckAll(ws, st, false, true, "codecairn")
	if err != nil || !strings.Contains(report, "TOUCHED 1") || len(sent) != 0 {
		t.Fatalf("%v %s %v", err, report, sent)
	}
}

func TestMain(m *testing.M) { os.Exit(m.Run()) }

// 改动没碰到条目提到的标识符，但新加了一个对外字段、条目一个字没写：不能当 TOUCHED 静默放过。
// 看过确认无关、记进 audit_ignore 后，回到 TOUCHED。
func TestNewUnexplainedNameEscalatesTouched(t *testing.T) {
	u, ws, st := setup(t, identEntry)
	u.Push("app/handler.go", handler+"\nvar logFields = map[string]string{\"real_client_ip\": \"$x\"}\n", "add field")
	res := fresh.CheckEntry(ws, find(t, st, "e"), false, nil)
	if res.Status() != fresh.Changed || !anyLine(res.Lines(), "新加了条目没写的名字：real_client_ip") {
		t.Fatalf("%s %v", res.Status(), res.Lines())
	}
	if _, err := audit.Ack(find(t, st, "e"), []string{"real_client_ip"}); err != nil {
		t.Fatal(err)
	}
	if res := fresh.CheckEntry(ws, find(t, st, "e"), false, nil); res.Status() != fresh.Touched {
		t.Fatalf("after ack: %s %v", res.Status(), res.Lines())
	}
}

func TestPerFactRemoteState(t *testing.T) {
	u := tk.NewUpstream(t)
	sha := u.Push("app/handler.go", "package app\nconst RedLimit = 3\nconst BlueLimit = 8\n", "two limits")
	entry := strings.Replace(newStyle, "verified: SHA  # 核过 handler", "verified: "+sha+`
    claims:
      - text: red count
        file: app/handler.go
        fingerprint: "RedLimit = 3"
      - text: blue count
        file: app/handler.go
        fingerprint: "BlueLimit = 8"`, 1)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "limits"}: entry})
	e := find(t, st, "limits")
	u.Push("app/handler.go", "package app\nconst RedLimit = 4\nconst BlueLimit = 8\n", "only red changed")
	r := fresh.CheckEntry(ws, e, false, nil)
	if r.Status() != fresh.Changed {
		t.Fatal(r.Status())
	}
	if err := fresh.SaveStatus(ws, []*fresh.Result{r}, true); err != nil {
		t.Fatal(err)
	}
	byFact := fresh.LoadStatus(ws).Entries["limits"].Facts
	counts := map[string]int{}
	for _, v := range byFact {
		counts[v]++
	}
	if counts[fresh.Changed] != 1 || counts[fresh.Fresh] != 1 {
		t.Fatal("lost per-fact state", byFact)
	}
}
