package match_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/match"
)

var entries = []*match.Entry{
	{ID: "rename", Title: "产品改名", Triggers: []string{"产品改名", "rename product"}},
	{ID: "err150", Title: "错误码 150 排查", Triggers: []string{"RetCode 150"}, Symptoms: []string{"接口返回 RetCode 150，后端断开连接"}},
	{ID: "iam", Title: "IAM 鉴权", Triggers: []string{"iam"}, CodePaths: []match.CodePath{
		{Repo: "gw", Base: "gateway", Path: "pkg/handler/auth.go"},
		{Repo: "gw", Base: "gateway", Path: "pkg/handler/shared.go"}}},
	{ID: "other", Title: "共用文件", CodePaths: []match.CodePath{{Repo: "gw", Base: "gateway", Path: "pkg/handler/shared.go"}}},
	{ID: "logs", Title: "网关排障的日志地图：去哪查、字段含义、能不能信", Triggers: []string{"网关日志", "查日志"}},
}

func ids(hits []match.Hit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.Entry.ID)
	}
	return out
}

func find(text string) []match.Hit { return match.FindText(entries, text, 3, 4.0, 0.5) }

func TestBigramsMixedText(t *testing.T) {
	bi := match.Bigrams("网关 RetCode 150 怎么查")
	for _, k := range []string{"网关", "retcode", "150"} {
		if !bi[k] {
			t.Errorf("missing %s", k)
		}
	}
	if bi["怎么"] {
		t.Error("stop bigram kept")
	}
}

func TestTriggerWordBoundary(t *testing.T) {
	if len(find("diam 是什么")) != 0 {
		t.Error("iam should not match diam")
	}
	if h := find("iam 鉴权失败"); len(h) == 0 || h[0].Entry.ID != "iam" {
		t.Errorf("got %v", ids(h))
	}
}

func TestSymptomAndNumber(t *testing.T) {
	h := find("接口报 150，后端断开了连接")
	if len(h) == 0 || h[0].Entry.ID != "err150" || !strings.Contains(strings.Join(h[0].Why, ""), "数字150") {
		t.Fatalf("%v", h)
	}
}

func TestSplitTriggerAndShortQueryCoverage(t *testing.T) {
	if h := find("帮我做一次产品改名"); len(h) == 0 || h[0].Entry.ID != "rename" {
		t.Errorf("exact: %v", ids(h))
	}
	h := find("出一份把产品 Foo Bar 改名为 FooBar 的执行单")
	if len(h) == 0 || h[0].Entry.ID != "rename" || !strings.Contains(strings.Join(h[0].Why, ""), "触发词≈产品改名") {
		t.Errorf("split: %v", h)
	}
	if h := find("网关日志怎么查"); len(h) == 0 || h[0].Entry.ID != "logs" {
		t.Errorf("short query: %v", ids(h))
	}
	for _, q := range []string{"写一个 Go 的 LRU 缓存", "产品经理怎么写 PRD", "今天天气怎么样"} {
		if h := find(q); len(h) != 0 {
			t.Errorf("%q should not match: %v", q, ids(h))
		}
	}
}

func TestPathsInCommandAndFiles(t *testing.T) {
	h := match.FindPathsInText(entries, "git -C gateway show origin/main:pkg/handler/auth.go", "")
	if len(h) != 1 || h[0].Entry.ID != "iam" || h[0].Where != "gw:pkg/handler/auth.go" {
		t.Fatalf("%v", h)
	}
	if len(match.FindPathsInText(entries, "cat gateway/pkg/handler/shared.go", "")) != 0 { // 共用文件不提示
		t.Error("shared file should not hint")
	}
	if len(match.FindPathsInText(entries, "cat pkg/handler/auth.go", "")) != 0 { // 仓库名不在命令和 cwd 里
		t.Error("needs repo name")
	}
	if len(match.FindPathsInText(entries, "cat pkg/handler/auth.go", "/src/gateway")) != 1 {
		t.Error("cwd should count")
	}
	f := match.FindFiles(entries, []string{"/wt/x/gateway/pkg/handler/auth.go"}, map[string]string{})
	if len(f) != 1 || f[0].Where != "gw:pkg/handler/auth.go" {
		t.Errorf("worktree: %v", f)
	}
}

func TestGlob(t *testing.T) {
	for pat, cases := range map[string]map[string]bool{
		"app/**":      {"app/x/y.go": true, "app/a.go": true, "lib/a.go": false},
		"app/*.go":    {"app/a.go": true, "app/x/y.go": false},
		"**/b.go":     {"b.go": true, "a/b.go": true, "a/c.go": false},
		"src/a?.go":   {"src/ab.go": true, "src/a.go": false},
		"x.(y)[z].md": {"x.(y)[z].md": true},
	} {
		for p, want := range cases {
			if got := match.GlobToRegex(pat).MatchString(p); got != want {
				t.Errorf("%s ~ %s: want %v", pat, p, want)
			}
		}
	}
}

func TestInScopeProjectRoot(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir()) // 调用方传的是真实路径
	t.Setenv("HOME", home)
	repo := home + "/code/proj/api"
	e := &match.Entry{ID: "x", CodePaths: []match.CodePath{{Repo: "api"}}}
	repos := map[string]string{"api": repo}
	for cwd, want := range map[string]bool{
		repo:                  true,
		repo + "/internal":    true,
		home + "/code/proj":   true, // 装着仓库的项目根目录
		home + "/code":        true,
		home:                  false, // 家目录太靠上
		"/":                   false,
		home + "/code/other":  false,
		home + "/code/proj/a": false,
	} {
		if got := match.InScope(e, cwd, repos); got != want {
			t.Errorf("InScope(%q) = %v, want %v", cwd, got, want)
		}
	}
}

func TestBM25Search(t *testing.T) {
	idx := match.BuildBM25([]match.BM25Fields{
		{ID: "a", Title: "订单导出任务", Body: "导出任务挂在 cron 上，重跑用 make export-retry。"},
		{ID: "b", Title: "网关签名校验", Body: "签名错误返回 170。"},
	})
	hits := idx.Search("export-retry 怎么重跑", nil, 0.1, 2, 3)
	if len(hits) != 1 || hits[0].ID != "a" {
		t.Fatalf("%+v", hits)
	}
	if hits := idx.Search("export-retry 怎么重跑", map[string]bool{"b": true}, 0.1, 1, 3); len(hits) != 0 {
		t.Fatalf("allowed filter: %+v", hits)
	}
	if hits := idx.Search("export-retry", nil, 0.1, 2, 3); len(hits) != 0 {
		t.Fatalf("min terms: %+v", hits)
	}
}
