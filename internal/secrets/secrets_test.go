package secrets

import (
	"os"
	"testing"
)

func TestFileBackendAndEnvWins(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CODECAIRN_SECRETS", "file")
	t.Setenv("ZZ_API_KEY", "")
	if v, src := Lookup("ZZ_API_KEY"); v != "" || src != Missing {
		t.Fatal(v, src)
	}
	if err := Set("ZZ_API_KEY", "sk-stored-11112222"); err != nil {
		t.Fatal(err)
	}
	if v, src := Lookup("ZZ_API_KEY"); v != "sk-stored-11112222" || src != FromFile {
		t.Fatal(v, src)
	}
	fi, _ := os.Stat(FilePath())
	if fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
	t.Setenv("ZZ_API_KEY", "sk-env-33334444")
	if v, src := Lookup("ZZ_API_KEY"); v != "sk-env-33334444" || src != FromEnv {
		t.Fatal("环境变量应优先", v, src)
	}
	t.Setenv("ZZ_API_KEY", "")
	if err := Delete("ZZ_API_KEY"); err != nil {
		t.Fatal(err)
	}
	if v, _ := Lookup("ZZ_API_KEY"); v != "" {
		t.Fatal("应已删除")
	}
	for _, bad := range []string{"short", "has space 123456", "new\nline12345", `quote"123456`} {
		if Set("ZZ_API_KEY", bad) == nil {
			t.Errorf("%q 应被拒", bad)
		}
	}
	if Hint("sk-abcdef123456") != "••••3456" {
		t.Fatal(Hint("sk-abcdef123456"))
	}
}
