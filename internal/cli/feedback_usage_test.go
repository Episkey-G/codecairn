package cli_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestFeedbackReportsMatchedTurnsWithoutPrintingContents(t *testing.T) {
	_, root := setup(t, "")
	tr := filepath.Join(t.TempDir(), "s.jsonl")
	when := func(m int) string { return time.Now().UTC().Add(-time.Duration(m) * time.Minute).Format(time.RFC3339) }
	write := func(path string, rows ...map[string]any) {
		var lines strings.Builder
		for _, r := range rows {
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			lines.Write(b)
			lines.WriteByte('\n')
		}
		tk.WriteFile(t, path, lines.String())
	}
	entry := func(q string, stamp string) map[string]any {
		return map[string]any{"event": "prompt", "session_id": "s", "time": stamp, "q": q, "ids": []string{"e"}}
	}
	user := func(text, stamp string) map[string]any {
		return map[string]any{"timestamp": stamp, "sessionId": "s", "type": "user", "message": map[string]any{"content": text}}
	}
	ask, second, fix := "first confidential question", "second confidential question", "不对，再查一下"
	a, b := when(100), when(90)
	write(filepath.Join(root, ".state/route-log.jsonl"), entry(ask, a), entry(ask, a), entry(second, b))
	write(filepath.Join(root, ".state/capture.jsonl"), map[string]any{"session_id": "s", "time": when(45), "transcript_path": tr})
	write(tr, user(ask, a), map[string]any{"timestamp": when(98), "type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "first answer"}}}},
		user(second, b), map[string]any{"timestamp": when(88), "type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "name": "Grep"}, map[string]any{"type": "tool_use", "name": "Read"}}}}, user(fix, when(85)))
	x := run(root, false, "--root", root, "feedback")
	if x.code != 0 || !strings.Contains(x.out, "e · 2 问") || !strings.Contains(x.out, "未查代码 1") || !strings.Contains(x.out, "查代码 2 次") || !strings.Contains(x.out, "疑似纠正 1") || strings.Contains(x.out, "confidential") {
		t.Fatal(x)
	}
}
