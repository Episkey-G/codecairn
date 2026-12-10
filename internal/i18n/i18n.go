// Package i18n picks the language of codecairn's own output: Chinese or English.
//
// Order: CODECAIRN_LANG, then `lang:` in the user config (~/.config/codecairn/config.yml),
// then the locale (LC_ALL, LC_MESSAGES, LANG). zh* means Chinese; anything else, or nothing, means English.
// The user config is read with a line scan so this package depends on nothing else in codecairn,
// and hooks and timers (which often run without a locale) still follow the user's choice.
package i18n

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	once sync.Once
	zh   bool
)

// ZH reports whether output should be Chinese.
func ZH() bool {
	once.Do(func() { zh = detect() == "zh" })
	return zh
}

// T returns zhText or enText for the current language.
func T(zhText, enText string) string {
	if ZH() {
		return zhText
	}
	return enText
}

// Reset re-reads the environment and user config (for tests).
func Reset() { once = sync.Once{} }

func detect() string {
	if l := norm(os.Getenv("CODECAIRN_LANG")); l != "" {
		return l
	}
	if l := norm(fromConfig()); l != "" {
		return l
	}
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" && v != "C" && v != "POSIX" {
			if l := norm(v); l != "" {
				return l
			}
			return "en"
		}
	}
	return "en"
}

func norm(v string) string {
	v = strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"'`)))
	switch {
	case v == "":
		return ""
	case strings.HasPrefix(v, "zh"):
		return "zh"
	case strings.HasPrefix(v, "en"):
		return "en"
	}
	return ""
}

func fromConfig() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		base = filepath.Join(home, ".config")
	}
	f, err := os.Open(filepath.Join(base, "codecairn", "config.yml"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "lang:") {
			continue
		}
		v := strings.TrimPrefix(line, "lang:")
		if i := strings.Index(v, "#"); i >= 0 {
			v = v[:i]
		}
		return v
	}
	return ""
}
