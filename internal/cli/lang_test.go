package cli_test

import (
	"os"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/i18n"
)

// 现有断言按中文写：测试默认用中文输出，英文另有专门的测试。
func TestMain(m *testing.M) {
	os.Setenv("CODECAIRN_LANG", "zh")
	os.Exit(m.Run())
}

func TestEnglishHelpAndDoctor(t *testing.T) {
	t.Setenv("CODECAIRN_LANG", "en")
	i18n.Reset()
	defer func() { os.Setenv("CODECAIRN_LANG", "zh"); i18n.Reset() }()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_ROOT", "")
	r := run(t.TempDir(), false, "--help")
	if r.code != 0 || !strings.Contains(r.out, "verified, code-anchored engineering knowledge") {
		t.Fatalf("%+v", r)
	}
	r = run(t.TempDir(), false, "doctor")
	if !strings.Contains(r.out, "this directory belongs to no knowledge base") {
		t.Fatalf("%+v", r)
	}
}
