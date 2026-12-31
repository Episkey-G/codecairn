package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
)

func TestSetMaxUSDPerDay(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"没有 triage 段": {"# 我的配置\nworkspaces:\n  - root: ~/kb # 库\n", "# 我的配置\nworkspaces:\n  - root: ~/kb # 库\n\ntriage:\n  max_usd_per_day: 2.5\n"},
		"改已有的值":       {"triage:\n    # 说明\n    max_usd_per_day: 1.0   # 每天\n    model: haiku\nlog_file: x.md\n", "triage:\n    # 说明\n    max_usd_per_day: 2.5   # 每天\n    model: haiku\nlog_file: x.md\n"},
		"段里没有这个键":     {"triage: # 分诊\n    model: haiku # 便宜\n", "triage: # 分诊\n    max_usd_per_day: 2.5\n    model: haiku # 便宜\n"},
		"一行的写法":       {"triage: {mode: auto, max_usd_per_day: 1}\n", "triage: {mode: auto, max_usd_per_day: 2.5}\n"},
		"一行的写法加键":     {"triage: {conflicts: \"note\"} # 中文\n", "triage: {max_usd_per_day: 2.5, conflicts: \"note\"} # 中文\n"},
		"段是空的":        {"triage:\n#  model: haiku\nlog_file: x.md", "triage:\n  max_usd_per_day: 2.5\n#  model: haiku\nlog_file: x.md"},
		"值是空的":        {"triage:\n  max_usd_per_day: # 待定\n", "triage:\n  max_usd_per_day: 2.5 # 待定\n"},
		"空文件":         {"", "\ntriage:\n  max_usd_per_day: 2.5\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			p := core.UserConfigPath()
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte(c.in), 0o644)
			if err := core.SetMaxUSDPerDay(2.5); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.ReadFile(p); string(got) != c.want || core.MaxUSDPerDay() != 2.5 {
				t.Fatalf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestMaxUSDPerDay(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if core.MaxUSDPerDay() != core.DefaultUSDPerDay {
		t.Fatal("没写时用默认值")
	}
	for _, usd := range []float64{5, 0} { // 文件不存在时新建；0 是不限
		if err := core.SetMaxUSDPerDay(usd); err != nil || core.MaxUSDPerDay() != usd {
			t.Fatal(usd, err, core.MaxUSDPerDay())
		}
	}
}

func TestSetTriageMaxItems(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	p := filepath.Join(root, "codecairn.yml")
	_ = os.WriteFile(p, []byte("triage:\n  max_items: 150 # 旧的\n  max_usd_per_run: 3\n"), 0o644)
	ws, err := core.NewWorkspace(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ws.OldRunLimit() {
		t.Fatal("要认出不再起作用的 max_usd_per_run")
	}
	if err := ws.SetTriageMaxItems(0); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != "triage:\n  max_items: 0 # 旧的\n  max_usd_per_run: 3\n" {
		t.Fatalf("%s", got)
	}
}

func TestSetLimitsRefuses(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := core.UserConfigPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	in := "x: &a {max_usd_per_day: 1}\ntriage: *a\n"
	_ = os.WriteFile(p, []byte(in), 0o644)
	if err := core.SetMaxUSDPerDay(2); err == nil || !strings.Contains(err.Error(), "文件没动") {
		t.Fatalf("改不了的写法要报错：%v", err)
	}
	if core.SetMaxUSDPerDay(-1) == nil {
		t.Fatal("负数应被拒")
	}
	if got, _ := os.ReadFile(p); string(got) != in {
		t.Fatalf("文件不该变：%s", got)
	}
}
