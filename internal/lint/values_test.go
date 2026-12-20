package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
)

func entryAt(t *testing.T, dir, id, body string) *core.Entry {
	t.Helper()
	p := filepath.Join(dir, id+".md")
	if err := os.WriteFile(p, []byte("---\nname: "+id+"\nstatus: verified\n---\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := core.ParseYAMLMap("name: " + id + "\nstatus: verified\n")
	if err != nil {
		t.Fatal(err)
	}
	return core.NewEntry(id, "gw", p, meta)
}

func TestValueConflicts(t *testing.T) {
	dir := t.TempDir()
	a := entryAt(t, dir, "gw-logs", "## 日志\n- 内网入口 `intranet_gateway` 在 10.10.10.10\n- `BatchSize` = 16\n")
	b := entryAt(t, dir, "gw-exec-env", "## 环境\n- 内网入口 `intranet_gateway` 在 10.20.0.5\n- `BatchSize` = 16\n")
	c := entryAt(t, dir, "gw-old", "## 历史\n- `intranet_gateway` 在 10.0.0.1\n")
	fs := valueConflicts([]*core.Entry{a, b, c})
	if len(fs) != 1 || fs[0].Kind != "value-conflict" || !strings.Contains(fs[0].Msg, "10.20.0.5") || strings.Contains(fs[0].Msg, "10.0.0.1") {
		t.Fatalf("got %+v", fs)
	}
}

func TestValueConflictsSkipHistoryAndMultiEnv(t *testing.T) {
	dir := t.TempDir()
	a := entryAt(t, dir, "a", "- `api_host` 是 https://a.example.com（2026-12-14 前为 `https://old.example.com`）\n")
	b := entryAt(t, dir, "b", "- 测试 `api_host` 是 https://t.example.com\n- 生产 `api_host` 是 https://a.example.com\n")
	if fs := valueConflicts([]*core.Entry{a, b}); len(fs) != 0 {
		t.Fatalf("got %+v", fs)
	}
}

func TestBigEntries(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("一段很长的说明。\n", 1200)
	a := entryAt(t, dir, "big", "> **速览**：x\n\n## 细节\n"+long)
	b := entryAt(t, dir, "big-ok", "> **速览**：x\n\n## 当前结论\n- y\n\n## 细节\n"+long)
	fs := bigEntries([]*core.Entry{a, b})
	if len(fs) != 1 || fs[0].Where != "gw/big" {
		t.Fatalf("got %+v", fs)
	}
}
