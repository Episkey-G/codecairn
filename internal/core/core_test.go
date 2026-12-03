package core_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func meta(t *testing.T, y string) *core.Map {
	t.Helper()
	m, err := core.ParseYAMLMap(y)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type flat struct {
	Repo, Verified string
	Paths, Watch   []string
}

func flatten(as []core.Anchor) []flat {
	var out []flat
	for _, a := range as {
		out = append(out, flat{a.Repo, a.Verified, a.Paths, a.Watch})
	}
	return out
}

func TestAnchorNormalization(t *testing.T) {
	legacy := meta(t, `
code_paths: {a: [x.go], b: [y.go]}
watch_paths: {b: [y.go, z.go]}
verified_commits: {b: "123", c: "456"}
`)
	got := flatten(core.AnchorsFromMeta(legacy))
	want := []flat{{"b", "123", []string{"y.go"}, []string{"y.go", "z.go"}}, {"a", "", []string{"x.go"}, nil}, {"c", "456", nil, nil}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy:\n got %+v\nwant %+v", got, want)
	}
	newer := meta(t, `
anchors:
  - {repo: a, paths: [x.go], verified: "1"}
  - {repo: b, paths: [y], watch: []}
  - repo: c
    paths: [p.go]
    claims:
      - {text: 说法, file: q.go, fingerprint: "func Q"}
`)
	as := core.AnchorsFromMeta(newer)
	got = flatten(as)
	want = []flat{{"a", "1", []string{"x.go"}, []string{"x.go"}}, {"b", "", []string{"y"}, nil}, {"c", "", []string{"p.go"}, []string{"p.go", "q.go"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("anchors:\n got %+v\nwant %+v", got, want)
	}
	if len(as[2].Claims) != 1 || as[2].Claims[0].Fingerprint != "func Q" {
		t.Fatalf("claims: %+v", as[2].Claims)
	}
}

func TestUnquotedColonInListIsRecovered(t *testing.T) {
	// 没加引号、含“: ”的文字会被 YAML 当成映射；还原成作者写的原文
	m := meta(t, "symptoms:\n  - RetCode 240 Permission error [Channel: <域名>]\n")
	if got := core.AsList(m.Get("symptoms")); len(got) != 1 || got[0] != "RetCode 240 Permission error [Channel: <域名>]" {
		t.Fatalf("%q", got)
	}
}

func TestSectionsPointsSummaryIdentifiers(t *testing.T) {
	body := core.BodyOf(`---
title: x
---
> **速览**：handler 里的顺序不能动。

## 不变量

- **签名校验必须在鉴权之前**：调换会放过未签名请求
- 错误码 150 只能由下游断连产生
  - 子项不算顶层要点

## 常用写法和坑
1. 路由表要同步改 ` + "`router.go`" + `
`)
	if s := core.Summary(body, 160); s != "handler 里的顺序不能动。" {
		t.Errorf("summary %q", s)
	}
	var pts []string
	for _, p := range core.Points(body, 140) {
		pts = append(pts, p.Text)
	}
	want := []string{"签名校验必须在鉴权之前", "错误码 150 只能由下游断连产生", "路由表要同步改 router.go"}
	if !reflect.DeepEqual(pts, want) {
		t.Errorf("points %q", pts)
	}
	ids := core.Identifiers("看 `checkList`、`removeExtraParam(cond)`、`AUTH_CENTER_MODE`、`status`、`name`、`controllers/api.js`、`ListCheck`、`Action`", 60)
	if !reflect.DeepEqual(ids, []string{"checkList", "removeExtraParam", "AUTH_CENTER_MODE", "ListCheck"}) {
		t.Errorf("identifiers %q", ids)
	}
	text := "a\n  func A() {\nfunc A() {}\n"
	if n := core.CountFingerprint(&text, "func A()"); n != 2 {
		t.Errorf("fingerprint count %d", n)
	}
	if !core.ContainsWord("x VerifySignature(y)", "VerifySignature") || core.ContainsWord("VerifySignature", "Verify") {
		t.Error("word boundary")
	}
}

func TestStoreFindErrors(t *testing.T) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil,
		map[tk.PackKey]string{{Pack: "demo", ID: "e1"}: "---\ntitle: x\n---\n"}, "")
	_, st := tk.Open(t, root)
	if _, err := st.Find("nope"); err == nil || !strings.Contains(err.Error(), "找不到条目 nope") {
		t.Fatalf("%v", err)
	}
	tk.WriteFile(t, filepath.Join(root, "packs/other/references/e1.md"), "---\ntitle: y\n---\n")
	if _, err := st.Find("e1"); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("%v", err)
	}
}

func TestWorkspaceSettingsAndRootDiscovery(t *testing.T) {
	root := filepath.Join(t.TempDir(), "kb")
	tk.MakeKB(t, root, map[string]string{"svc": "/src/svc", "@proj": "/src"}, nil, "rules:\n  prefix: kb-\nroute:\n  top_k: 5\n")
	ws, _ := tk.Open(t, root)
	if ws.Settings.Rules.Prefix != "kb-" || ws.Settings.Route.TopK != 5 || ws.Settings.Route.MinScore != 4.0 {
		t.Errorf("settings merge: %+v", ws.Settings)
	}
	if ws.Repos["svc"] != "/src/svc" || !reflect.DeepEqual(ws.ProjectRoots(), []string{"/src"}) {
		t.Errorf("repos: %v %v", ws.Repos, ws.ProjectRoots())
	}
	tk.WriteFile(t, filepath.Join(root, "codecairn.yml"), "repos:\n  rel: ../code/rel\n")
	ws2, _ := tk.Open(t, root)
	if got := ws2.Repos["rel"]; got != filepath.Join(filepath.Dir(root), "code", "rel") {
		t.Errorf("relative repo path: %s", got)
	}
	sub := filepath.Join(root, "packs", "demo")
	t.Setenv(core.EnvRoot, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if got, err := core.DiscoverRoot("", sub); err != nil || got != core.RealPath(root) {
		t.Errorf("walk up: %v %v", got, err)
	}
	if _, err := core.DiscoverRoot("", os.TempDir()); err == nil {
		t.Error("should fail outside a kb")
	}
}

func TestUserConfigResolve(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv(core.EnvRoot, "")
	t.Setenv("XDG_CONFIG_HOME", cfg)
	path := filepath.Join(cfg, "codecairn", "config.yml")
	base := t.TempDir()
	work, personal, nested := filepath.Join(base, "work"), filepath.Join(base, "me"), filepath.Join(base, "work", "special")
	for _, d := range []string{work, personal, nested, filepath.Join(base, "kb1"), filepath.Join(base, "kb2"), filepath.Join(base, "kb3")} {
		_ = os.MkdirAll(d, 0o755)
	}
	tk.WriteFile(t, path, "workspaces:\n"+
		"  - name: work\n    root: "+filepath.Join(base, "kb1")+"\n    match: ["+work+"]\n"+
		"  - name: special\n    root: "+filepath.Join(base, "kb3")+"\n    match: ["+nested+"]\n"+
		"  - name: me\n    root: "+filepath.Join(base, "kb2")+"\n    match: "+personal+"\n"+
		"fallback: none\n")
	uc := core.LoadUserConfig()
	cases := map[string]string{
		filepath.Join(work, "svc"):       "work",
		filepath.Join(nested, "a"):       "special",
		personal:                         "me",
		filepath.Join(base, "workshop"):  "",
		filepath.Join(base, "elsewhere"): "",
	}
	for dir, want := range cases {
		ref, _, ok := uc.Resolve(dir)
		if (want == "") == ok || (ok && ref.Name != want) {
			t.Errorf("%s: got %q ok=%v, want %q", dir, ref.Name, ok, want)
		}
	}
	if _, err := core.DiscoverRoot("", filepath.Join(base, "elsewhere")); err == nil {
		t.Error("fallback none should not find a KB")
	}
	if got, _ := core.DiscoverRoot("", filepath.Join(work, "svc")); got != core.RealPath(filepath.Join(base, "kb1")) {
		t.Errorf("match: %s", got)
	}
	// 旧写法：只有 root，当成 fallback，行为和以前一样
	tk.WriteFile(t, path, "root: "+filepath.Join(base, "kb2")+"\n")
	if got, _ := core.DiscoverRoot("", filepath.Join(base, "elsewhere")); got != core.RealPath(filepath.Join(base, "kb2")) {
		t.Errorf("legacy root: %s", got)
	}
	if ws := core.LoadWorkspaces(); len(ws) != 1 || ws[0].Name != "default" {
		t.Errorf("legacy workspaces: %+v", ws)
	}
}
