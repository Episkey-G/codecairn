package fresh

import (
	"os"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
)

func TestOpenUICommand(t *testing.T) {
	root := t.TempDir() + "/it's kb"
	_ = os.MkdirAll(root, 0o755)
	_ = os.WriteFile(root+"/codecairn.yml", []byte("repos: {}\n"), 0o644)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := openUICommand(ws, "inbox")
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	data, _ := os.ReadFile(p)
	s := string(data)
	if !strings.HasPrefix(p, ws.StateDir()) || fi.Mode()&0o100 == 0 || !strings.Contains(s, `--root '`+strings.ReplaceAll(ws.Root, "'", `'\''`)+`' ui --view 'inbox'`) {
		t.Fatalf("%s (%v):\n%s", p, fi.Mode(), s)
	}
}
