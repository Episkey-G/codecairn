package brand

import (
	"bytes"
	"os"
	"testing"
)

func TestIconPath(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	p, err := IconPath()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(b, IconPNG) {
		t.Fatalf("icon not written correctly at %s: %v", p, err)
	}
	if !bytes.HasPrefix(IconPNG, []byte("\x89PNG")) || !bytes.Contains(LogoSVG, []byte("<svg")) {
		t.Fatal("embedded assets look wrong")
	}
}
