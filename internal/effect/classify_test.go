package effect

import (
	"reflect"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name  string
		input any
		kind  string
		ids   []string
	}{
		{"Read", map[string]any{"file_path": "/r/api/handler.go"}, KindCode, nil},
		{"Read", map[string]any{"file_path": "/kb/packs/gw/references/gw-logs.md"}, KindKB, []string{"gw-logs"}},
		{"Bash", map[string]any{"command": "sed -n 1,80p ~/kb/packs/gw/references/gw-exec-env.md"}, KindKB, []string{"gw-exec-env"}},
		{"Bash", map[string]any{"command": "cd ~/code/api && rg -n ListGatewayConfigs | head"}, KindCode, nil},
		{"Bash", map[string]any{"command": "git log --oneline -5 -- src/"}, KindCode, nil},
		{"Bash", map[string]any{"command": "kubectl -n prod get pods | grep auth"}, KindQuery, nil},
		{"Bash", map[string]any{"command": "curl -s http://internal/api"}, KindQuery, nil},
		{"Bash", map[string]any{"command": "git push origin main"}, KindQuery, nil},
		{"mcp__kibana__search", map[string]any{"q": "x"}, KindQuery, nil},
		{"Skill", map[string]any{"skill": "gw"}, KindKB, nil},
		{"TodoWrite", map[string]any{}, KindMeta, nil},
		{"exec_command", `{"cmd":"rg -n foo src"}`, KindCode, nil},
		{"shell", map[string]any{"command": []any{"bash", "-lc", "cat packs/gw/references/gw-pod.md"}}, KindKB, []string{"gw-pod"}},
	}
	for _, c := range cases {
		k, ids := Classify(c.name, c.input)
		if k != c.kind || !reflect.DeepEqual(ids, c.ids) {
			t.Errorf("%s %v: got %s %v, want %s %v", c.name, c.input, k, ids, c.kind, c.ids)
		}
	}
}
