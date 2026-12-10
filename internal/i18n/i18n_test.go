package i18n

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetect(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	for _, c := range []struct{ env, conf, lcAll, lang, want string }{
		{"", "", "", "", "en"},
		{"", "", "", "zh_CN.UTF-8", "zh"},
		{"", "", "", "en_US.UTF-8", "en"},
		{"", "", "C", "zh_CN.UTF-8", "zh"}, // LC_ALL=C is skipped
		{"", "", "en_US.UTF-8", "zh_CN.UTF-8", "en"},
		{"", "zh", "", "en_US.UTF-8", "zh"},   // user config beats locale
		{"en", "zh", "", "zh_CN.UTF-8", "en"}, // env beats everything
		{"zh", "", "", "", "zh"},
	} {
		t.Setenv("CODECAIRN_LANG", c.env)
		t.Setenv("LC_ALL", c.lcAll)
		t.Setenv("LC_MESSAGES", "")
		t.Setenv("LANG", c.lang)
		p := filepath.Join(cfg, "codecairn", "config.yml")
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		body := "workspaces: []\n"
		if c.conf != "" {
			body += "lang: " + c.conf + "   # 输出语言\n"
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		Reset()
		if got := T("zh", "en"); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}
