package evals_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/evals"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const questions = "# 测试题\n\n| # | 类型 | 问题 | 期望 |\n|---|---|---|---|\n" +
	"| 1 | 正例 | 把产品 Foo 改名为 Bar 怎么做 | 读 rename |\n" +
	"| 2 | 负例 | 写一个 LRU 缓存 | 不触发 |\n" +
	"| 3 | 正例 | 随便问问 | 回答要有礼貌 |\n\n" +
	"| 日期 | AI | 1 |\n|---|---|---|\n| 2026 | x | ✅ |\n"

func TestParseAndRun(t *testing.T) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil,
		map[tk.PackKey]string{{Pack: "demo", ID: "rename"}: "---\ntitle: 产品改名\ntriggers: [产品改名]\n---\n"}, "")
	tk.WriteFile(t, filepath.Join(root, "packs/demo/evals.md"), questions)
	rows, err := evals.Parse(filepath.Join(root, "packs/demo/evals.md"))
	if err != nil || len(rows) != 3 || rows[2].No != "3" {
		t.Fatalf("%v %v", err, rows)
	}
	ws, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	var out []string
	failed, err := evals.Run(ws, st, nil, func(s string) { out = append(out, s) })
	if err != nil || failed != 0 || !strings.Contains(out[len(out)-1], "通过 2，失败 0，跳过 1") {
		t.Fatalf("%v %d\n%s", err, failed, strings.Join(out, "\n"))
	}
}

func TestExpectedIDsWordBoundary(t *testing.T) {
	got := evals.ExpectedIDs("读 gw-pod、gw-exec-env；gw 也行", []string{"gw", "gw-pod", "gw-exec-env", "pod"})
	want := map[string]bool{"gw-pod": true, "gw-exec-env": true, "gw": true}
	if len(got) != 3 {
		t.Fatalf("%v", got)
	}
	for _, g := range got {
		if !want[g] {
			t.Fatalf("%v", got)
		}
	}
}
