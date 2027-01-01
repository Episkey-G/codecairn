package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
)

// 说明里“排队的过期条目”有几条，体检的“排队中”就要列出几条。
func TestLintListsEveryQueuedStaleEntry(t *testing.T) {
	root := kb(t)
	ws, err := core.OpenWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	st := `{"entries":{"cc-route-tuning":{"status":"TOUCHED"},"cc-hook-hot-path":{"status":"CHANGED"}}}`
	if err := os.MkdirAll(filepath.Dir(ws.State("freshness.json")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ws.State("freshness.json"), []byte(st), 0o644); err != nil {
		t.Fatal(err)
	}
	h := (&Server{Current: root}).Handler()
	var o struct {
		Triage struct{ Stale int }
	}
	get(t, h, "/api/obs", &o)
	var fs []struct{ Kind, ID, State string }
	get(t, h, "/api/lint", &fs)
	n := 0
	for _, f := range fs {
		if f.Kind == "stale" && f.State == "auto" {
			n++
		}
	}
	if o.Triage.Stale != 2 || n != 2 {
		t.Fatalf("queued stale: obs %d, lint %d, want 2", o.Triage.Stale, n)
	}
}
