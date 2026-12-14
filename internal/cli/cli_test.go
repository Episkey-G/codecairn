package cli_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/cli"
	"github.com/Episkey-G/codecairn/internal/core"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

type result struct {
	code        int
	out, errOut string
}

func run(cwd string, tty bool, args ...string) result {
	var out, errb bytes.Buffer
	env := &cli.Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, Prog: "codecairn", Cwd: cwd,
		TTY: func() bool { return tty }, Ask: func(string) string { return "y" }}
	code := cli.Run(args, env)
	return result{code, out.String(), errb.String()}
}

const handler = "package app\n\nfunc VerifySignature(req Request) error {\n\treturn nil\n}\n"

const entry = `---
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

func setup(t *testing.T, config string) (*tk.Upstream, string) {
	u := tk.NewUpstream(t)
	sha := u.Push("app/handler.go", handler, "handler")
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "e"}: strings.ReplaceAll(entry, "SHA", sha)}, config)
	return u, root
}

func TestRootSetAndShow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv(core.EnvRoot, "")
	tmp := t.TempDir()
	kb := tk.MakeKB(t, filepath.Join(tmp, "kb"), nil, nil, "")
	if r := run(tmp, false, "root", filepath.Join(tmp, "nope")); r.code != 2 {
		t.Fatalf("%+v", r)
	}
	if r := run(tmp, false, "root", kb); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if r := run(tmp, false, "root"); strings.TrimSpace(r.out) != core.RealPath(kb) {
		t.Fatalf("%+v", r)
	}
}

func TestHooksPrintAndUnknownEntry(t *testing.T) {
	r := run("", false, "hooks", "--print", "--command", "/opt/bin/codecairn")
	var cfg map[string]map[string][]map[string]any
	if err := json.Unmarshal([]byte(r.out), &cfg); err != nil {
		t.Fatal(err)
	}
	cmd := cfg["hooks"]["UserPromptSubmit"][0]["hooks"].([]any)[0].(map[string]any)["command"]
	if cmd != "/opt/bin/codecairn hook prompt" {
		t.Fatal(cmd)
	}
	kb := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil, nil, "")
	if r := run("", false, "--root", kb, "check", "nope", "--no-fetch"); r.code != 2 || !strings.Contains(r.errOut, "找不到条目 nope") {
		t.Fatalf("%+v", r)
	}
}

func TestDirectStampNeedsTTYAndFingerprint(t *testing.T) {
	_, root := setup(t, "")
	if r := run("", false, "--root", root, "stamp", "e"); r.code != 2 || !strings.Contains(r.errOut, "--note") {
		t.Fatalf("%+v", r)
	}
	if r := run("", true, "--root", root, "stamp", "e"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	tk.WriteFile(t, filepath.Join(root, core.ConfigName), "stamp:\n  require_tty: false\n")
	if r := run("", false, "--root", root, "stamp", "e"); r.code != 0 {
		t.Fatalf("require_tty false: %+v", r)
	}
	if r := run("", false, "--root", root, "fingerprint", "svc:app/handler.go", "func VerifySignature"); r.code != 0 || !strings.Contains(r.out, "fingerprint:") {
		t.Fatalf("%+v", r)
	}
	if r := run("", false, "--root", root, "fingerprint", "svc:app/handler.go", "e"); r.code != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestProposeThenConfirmViaCLI(t *testing.T) {
	u, root := setup(t, "stamp:\n  mode: human\n")
	u.Push("app/handler.go", handler+"\n// x\n", "comment")
	run("", false, "--root", root, "check", "e", "--no-fetch")
	if r := run("", false, "--root", root, "stamp", "e", "--propose", "--note", "只加注释"); r.code != 0 || !strings.Contains(r.out, "confirm e") {
		t.Fatalf("%+v", r)
	}
	if r := run("", false, "--root", root, "inbox"); !strings.Contains(r.out, "待确认的核实提议 1 条") {
		t.Fatalf("%+v", r)
	}
	if r := run("", true, "--root", root, "confirm"); r.code != 0 || !strings.Contains(r.out, "✓ 已核实 e") {
		t.Fatalf("%+v", r)
	}
	if r := run("", false, "--root", root, "status"); !strings.Contains(r.out, "FRESH 1") {
		t.Fatalf("freshness not refreshed after confirm: %+v", r)
	}
}

func TestReviewStrictExitCode(t *testing.T) {
	u, root := setup(t, "")
	p := filepath.Join(u.Local, "app/handler.go")
	tk.WriteFile(t, p, strings.Replace(handler, "return nil", "return check()", 1)) // 依据还在
	if r := run("", false, "--root", root, "review", "--repo", "svc", "--strict"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	tk.WriteFile(t, p, strings.ReplaceAll(handler, "VerifySignature", "Verify")) // 依据被改掉
	if r := run("", false, "--root", root, "review", "--repo", "svc", "--strict"); r.code != 3 || !strings.Contains(r.errOut, "--strict") {
		t.Fatalf("%+v", r)
	}
}

func TestFlagsAfterPositionalsAndUnknownCommand(t *testing.T) {
	_, root := setup(t, "")
	if r := run("", false, "--root", root, "check", "e", "--no-fetch"); r.code != 0 || !strings.Contains(r.out, "e（status:") {
		t.Fatalf("%+v", r)
	}
	if r := run("", false, "--root", root, "frobnicate"); r.code != 2 {
		t.Fatalf("%+v", r)
	}
	if r := run("", false, "--version"); !strings.Contains(r.out, "codecairn ") {
		t.Fatalf("%+v", r)
	}
}

func TestAgentVerifiesDirectlyByDefault(t *testing.T) {
	u, root := setup(t, "")
	newSHA := u.Push("app/handler.go", handler+"\n// x\n", "comment")
	if r := run("", false, "--root", root, "stamp", "e", "--propose"); r.code != 2 || !strings.Contains(r.errOut, "复核结论") {
		t.Fatalf("no note: %+v", r)
	}
	// 没 check 过、结论里也没写提交号：新提交没人看过，不许推进
	if r := run("", false, "--root", root, "stamp", "e", "--note", "只加注释"); r.code != 2 || !strings.Contains(r.errOut, "没复核") {
		t.Fatalf("unreviewed stamp: %+v", r)
	}
	run("", false, "--root", root, "check", "e", "--no-fetch")
	if r := run("", false, "--root", root, "stamp", "e", "--note", "只加注释"); r.code != 0 || !strings.Contains(r.out, "已核实 e") {
		t.Fatalf("%+v", r)
	}
	body := tk.ReadFile(t, filepath.Join(root, "packs", "demo", "references", "e.md"))
	if !strings.Contains(body, "verified: "+newSHA[:12]) || !strings.Contains(body, "verified_by: agent") {
		t.Fatalf("entry not stamped:\n%s", body)
	}
	if log := tk.ReadFile(t, filepath.Join(root, ".state", "stamp-log.jsonl")); !strings.Contains(log, "只加注释") || !strings.Contains(log, `"by":"agent"`) {
		t.Fatalf("log: %s", log)
	}
	if r := run("", false, "--root", root, "inbox"); strings.Contains(r.out, "待确认的核实提议") {
		t.Fatalf("no proposal expected: %+v", r)
	}
	// 说法依据的那行代码没了：拒绝核实，要先改条目
	u.Push("app/handler.go", "package app\n", "remove")
	if r := run("", false, "--root", root, "stamp", "e", "--note", "看过"); r.code != 2 || !strings.Contains(r.errOut, "指纹") {
		t.Fatalf("fingerprint gone: %+v", r)
	}
}

func TestClaimCommand(t *testing.T) {
	cfg, state := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv(core.EnvRoot, "")
	tmp := t.TempDir()
	kb := tk.MakeKB(t, filepath.Join(tmp, "kb"), nil, nil, "")
	tk.WriteFile(t, filepath.Join(cfg, "codecairn", "config.yml"), "workspaces:\n  - name: me\n    root: "+kb+"\nfallback: none\n")
	repo := filepath.Join(tmp, "side")
	tk.WriteFile(t, filepath.Join(repo, ".git", "config"), "[remote \"origin\"]\n\turl = git@github.com:me/side.git\n")
	if r := run(tmp, false, "claim"); r.code != 0 || !strings.Contains(r.out, "没有待认领") {
		t.Fatalf("%+v", r)
	}
	if r := run(repo, false, "hook", "stop"); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if r := run(tmp, false, "claim", "side", "--to", "nope"); r.code != 2 {
		t.Fatalf("unknown KB: %+v", r)
	}
	if r := run(tmp, false, "claim", "side", "--to", "me"); r.code != 0 || !strings.Contains(r.out, "登记为 side") {
		t.Fatalf("%+v", r)
	}
	if r := run(repo, false, "root"); strings.TrimSpace(r.out) != core.RealPath(kb) || !strings.Contains(r.errOut, "所在仓库登记在这个库") {
		t.Fatalf("root after claim: %+v", r)
	}
}
