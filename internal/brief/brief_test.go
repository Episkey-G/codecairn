package brief_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/brief"
	"github.com/Episkey-G/codecairn/internal/core"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const pitfall = `---
title: handler 改动的坑
type: ref
kind: pitfall
status: verified
verified_at: 2026-01-01
anchors:
  - repo: svc
    paths: [app/handler.go]
    verified: SHA
---
> **速览**：handler 里的顺序不能动。

## 不变量

- **签名校验必须在鉴权之前**：调换会放过未签名请求
- 错误码 150 只能由下游断连产生
  - 子项不算顶层要点
`

const recipe = `---
title: 新增一个 handler
type: sop
kind: change
status: verified
verified_at: 2026-01-01
anchors:
  - repo: svc
    paths: [app/**]
    watch: [app/router.go]
    verified: SHA
---
## 步骤
1. 写 handler
## 常用写法和坑
- 路由表要同步改 ` + "`router.go`" + `
`

const handler = "package app\n\nfunc VerifySignature(req Request) error {\n\treturn nil\n}\n"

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

func kb(t *testing.T, u *tk.Upstream, entries map[tk.PackKey]string) (*core.Workspace, *core.Store) {
	for k, v := range entries {
		entries[k] = strings.ReplaceAll(v, "SHA", u.Head())
	}
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local}, entries, "")
	return tk.Open(t, root)
}

func TestPatternHits(t *testing.T) {
	cases := []struct {
		pat, rel  string
		dir, want bool
	}{
		{"app/**", "app/x/y.go", false, true},
		{"app/*.go", "app/x/y.go", false, false},
		{"app/handler.go", "app", true, true}, // 目录包含锚点
		{"app/**", "app/sub", true, true},     // 锚点覆盖目录
		{"lib/x.go", "app", true, false},
		{"app/handler.go", "", true, true}, // 整个仓库
	}
	for _, c := range cases {
		if got := brief.PatternHits(c.pat, c.rel, c.dir); got != c.want {
			t.Errorf("%s ~ %s (dir=%v): want %v", c.pat, c.rel, c.dir, c.want)
		}
	}
}

func TestBriefByFileDirAndRepoSyntax(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "pit"}: pitfall, {Pack: "demo", ID: "recipe"}: recipe})
	out, err := brief.Brief(ws, st, []string{filepath.Join(u.Local, "app/handler.go")}, "")
	if err != nil || strings.Index(out, "## 怎么改") > strings.Index(out, "## 坑和不变量") ||
		!strings.Contains(out, "签名校验必须在鉴权之前") || strings.Contains(out, "子项") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _ := brief.Brief(ws, st, []string{"svc:README.md"}, ""); !strings.Contains(out, "还没有锚定到这里的条目") {
		t.Fatal(out)
	}
	if out, _ := brief.Brief(ws, st, []string{"app"}, u.Local); !strings.Contains(out, "pit") {
		t.Fatal(out)
	}
	if _, err := brief.Brief(ws, st, []string{"/definitely/not/here"}, ""); err == nil {
		t.Fatal("should fail outside registered repos")
	}
}

func TestReviewChecklistUncoveredAndJudgement(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "pit"}: pitfall, {Pack: "demo", ID: "recipe"}: recipe})
	tk.WriteFile(t, filepath.Join(u.Local, "app/router.go"), "package app\n")
	tk.WriteFile(t, filepath.Join(u.Local, "notes.txt"), "x\n")
	out, must, err := brief.Review(ws, st, u.Local, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"改了 2 个文件", "- [ ] 路由表要同步改 router.go", "recipe：复核正文"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if must != 1 || !strings.Contains(strings.Split(out, "没有知识覆盖")[1], "notes.txt") {
		t.Fatalf("must=%d\n%s", must, out)
	}
}

func TestReviewUsesClaims(t *testing.T) {
	u := tk.NewUpstream(t)
	u.Push("app/handler.go", handler, "handler")
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "e"}: claimEntry})
	p := filepath.Join(u.Local, "app/handler.go")
	tk.WriteFile(t, p, strings.Replace(handler, "return nil", "return check()", 1))
	out, must, _ := brief.Review(ws, st, u.Local, "", "", 10)
	if must != 0 || !strings.Contains(out, "没改到依据的条目（大概不受影响）：e") {
		t.Fatalf("must=%d\n%s", must, out)
	}
	tk.WriteFile(t, p, strings.ReplaceAll(handler, "VerifySignature", "Verify"))
	out, must, _ = brief.Review(ws, st, u.Local, "", "", 10)
	if must != 1 || !strings.Contains(out, "改到了它们依据的代码") || !strings.Contains(out, "签名校验函数存在") {
		t.Fatalf("must=%d\n%s", must, out)
	}
}

func TestReviewNoChanges(t *testing.T) {
	u := tk.NewUpstream(t)
	ws, st := kb(t, u, map[tk.PackKey]string{{Pack: "demo", ID: "pit"}: pitfall})
	if out, _, _ := brief.Review(ws, st, u.Local, "", "", 10); !strings.Contains(out, "没有改动") {
		t.Fatal(out)
	}
}

func TestMain(m *testing.M) { os.Exit(m.Run()) }
