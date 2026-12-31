package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
)

func TestSetTriageLimits(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"没有 triage 段": {"# 我的配置\nroute:\n  top_k: 5 # 多给几条\n", "# 我的配置\nroute:\n  top_k: 5 # 多给几条\n\ntriage:\n  max_usd_per_run: 2.5\n"},
		"改已有的值":       {"triage:\n    # 说明\n    max_usd_per_run: 1.0   # 每次\n    model: haiku\nlog_file: x.md\n", "triage:\n    # 说明\n    max_usd_per_run: 2.5   # 每次\n    model: haiku\nlog_file: x.md\n"},
		"段里没有这个键":     {"triage: # 分诊\n    model: haiku # 便宜\n", "triage: # 分诊\n    max_usd_per_run: 2.5\n    model: haiku # 便宜\n"},
		"去掉条数上限":      {"triage:\n  max_items: 150\n  max_usd_per_run: 3\n", "triage:\n  max_items: 0\n  max_usd_per_run: 2.5\n"},
		"一行的写法":       {"triage: {mode: auto, max_usd_per_run: 1}\n", "triage: {mode: auto, max_usd_per_run: 2.5}\n"},
		"一行的写法加键":     {"triage: {conflicts: \"note\"} # 中文\n", "triage: {max_usd_per_run: 2.5, conflicts: \"note\"} # 中文\n"},
		"段是空的":        {"triage:\n#  model: haiku\nlog_file: x.md", "triage:\n  max_usd_per_run: 2.5\n#  model: haiku\nlog_file: x.md"},
		"值是空的":        {"triage:\n  max_usd_per_run: # 待定\n", "triage:\n  max_usd_per_run: 2.5 # 待定\n"},
		"空文件":         {"", "\ntriage:\n  max_usd_per_run: 2.5\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			root := t.TempDir()
			p := filepath.Join(root, "codecairn.yml")
			_ = os.WriteFile(p, []byte(c.in), 0o644)
			ws, err := core.NewWorkspace(root, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := ws.SetTriageLimits(2.5, 0); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(p); string(got) != c.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestSetTriageLimitsRefuses(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	p := filepath.Join(root, "codecairn.yml")
	in := "x: &a {max_usd_per_run: 1}\ntriage: *a\n"
	_ = os.WriteFile(p, []byte(in), 0o644)
	ws, err := core.NewWorkspace(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.SetTriageLimits(2, 0); err == nil || !strings.Contains(err.Error(), "文件没动") {
		t.Fatalf("改不了的写法要报错：%v", err)
	}
	if ws.SetTriageLimits(-1, 0) == nil || ws.SetTriageLimits(1, -1) == nil {
		t.Fatal("负数应被拒")
	}
	if got, _ := os.ReadFile(p); string(got) != in {
		t.Fatalf("文件不该变：%s", got)
	}
}
