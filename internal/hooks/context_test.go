package hooks_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const exportEntry = `---
title: 订单导出任务
type: sop
kind: op
status: verified
verified_at: 2026-01-01
triggers: [导出任务重跑]
symptoms: ["订单导出任务失败重跑"]
anchors:
  - repo: gw
    paths: [internal/export/**]
    verified: abc
---
导出任务挂在 cron 上，重跑用 make export-retry。
`

// setup2 是带两条条目的知识库：签名校验 + 订单导出。config 追加在 noSteer 后面。
func setup2(t *testing.T, config string) (string, string) {
	t.Helper()
	base := t.TempDir()
	gw := filepath.Join(base, "gateway")
	_ = os.MkdirAll(filepath.Join(gw, ".git"), 0o755)
	root := tk.MakeKB(t, filepath.Join(base, "kb"), map[string]string{"gw": gw},
		map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: entry, {Pack: "demo", ID: "export"}: exportEntry}, noSteer+config)
	_, st := tk.Open(t, root)
	if _, err := index.WriteIndexes(st); err != nil {
		t.Fatal(err)
	}
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	return root, gw
}

func lastRoute(t *testing.T, root string) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(tk.ReadFile(t, filepath.Join(root, ".state", "route-log.jsonl"))), "\n")
	var m map[string]any
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &m)
	return m
}

func TestPromptUsesSessionContext(t *testing.T) {
	root, gw := setup2(t, "  bm25: \"off\"\n  catalog_on_miss: \"off\"\n")
	p := func(sid, text string) string {
		out := hook(t, "prompt", map[string]any{"session_id": sid, "prompt": text, "cwd": gw}, root)
		if out == "" {
			return ""
		}
		_, c := ctx(t, out)
		return c
	}
	if c := p("s1", "订单导出那个"); c != "" {
		t.Fatalf("first prompt alone should not match: %s", c)
	}
	c := p("s1", "任务失败了怎么重跑")
	if !strings.Contains(c, "references/export.md") || !strings.Contains(c, "结合本会话前面的提问") {
		t.Fatalf("follow-up should match with context: %q", c)
	}
	if m := lastRoute(t, root); m["via"] != "context" || m["miss"] != true {
		t.Fatalf("route-log should mark via context and literal miss: %v", m)
	}
	// 别的会话没有上文：同一句话不提示
	if c := p("s2", "任务失败了怎么重跑"); c != "" {
		t.Fatalf("no context in a new session: %s", c)
	}
	// 关掉以后不记也不用
	root2, gw2 := setup2(t, "  bm25: \"off\"\n  catalog_on_miss: \"off\"\n  context: \"off\"\n")
	hook(t, "prompt", map[string]any{"session_id": "s1", "prompt": "订单导出那个", "cwd": gw2}, root2)
	if out := hook(t, "prompt", map[string]any{"session_id": "s1", "prompt": "任务失败了怎么重跑", "cwd": gw2}, root2); out != "" {
		t.Fatalf("context off: %s", out)
	}
	if _, err := os.Stat(filepath.Join(root2, ".state", "hook-ctx")); err == nil {
		t.Fatal("context off should not store prompts")
	}
}

func TestPromptBM25Fallback(t *testing.T) {
	root, gw := setup2(t, "  context: \"off\"\n  catalog_on_miss: \"off\"\n  bm25_min: 1\n  bm25_min_terms: 2\n")
	out := hook(t, "prompt", map[string]any{"session_id": "b1", "prompt": "cron 上的 export-retry 是干嘛的", "cwd": gw}, root)
	if out == "" {
		t.Fatal("bm25 should find the export entry by its body")
	}
	_, c := ctx(t, out)
	if !strings.Contains(c, "references/export.md") || !strings.Contains(c, "按关键词相近程度") || strings.Contains(c, "references/sig.md") {
		t.Fatalf("hint: %s", c)
	}
	if m := lastRoute(t, root); m["via"] != "bm25" {
		t.Fatalf("route-log: %v", m)
	}
	// 默认门槛下同一句话不够格：宁可少提示
	root2, gw2 := setup2(t, "  context: \"off\"\n  catalog_on_miss: \"off\"\n")
	if out := hook(t, "prompt", map[string]any{"session_id": "b1", "prompt": "cron 上的 export-retry 是干嘛的", "cwd": gw2}, root2); out != "" {
		t.Fatalf("default threshold should be strict: %s", out)
	}
}
