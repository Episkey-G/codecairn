package auditrun_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/auditrun"
	"github.com/Episkey-G/codecairn/internal/inbox"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

// 两个仓库都用到、条目没讲清的名字：深审一次写成候选卡；第二天同一个名字不再问。
func TestRunCardsNewLeadsOnce(t *testing.T) {
	a, b := tk.NewUpstream(t), tk.NewUpstream(t)
	a.Push("conf/vhost.conf", "set $real_client_ip $remote_addr;\n", "a")
	b.Push("app/mapping.json", "{\"real_client_ip\": {\"type\": \"text\"}}\n", "b")
	entry := "---\ntitle: 日志字段\nverified_commits:\n  ra: " + a.Head() + "\n  rb: " + b.Head() + "\nwatch_paths:\n  ra: [conf/**]\n  rb: [app/mapping.json]\n---\n字段 `client_ip` 是来源 IP。\n"
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"ra": a.Local, "rb": b.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "f"}: entry}, "")
	ws, st := tk.Open(t, root)
	calls := 0
	ask := func(system, prompt string, schema map[string]any) (map[string]any, float64) {
		calls++
		if !strings.Contains(prompt, "只看名字 real_client_ip") || !strings.Contains(prompt, "set $real_client_ip") {
			t.Errorf("prompt lacks focus or code: %s", prompt)
		}
		return map[string]any{"items": []any{map[string]any{"claim": "real_client_ip 是用户网请求的真实来源", "evidence": "conf/vhost.conf"}}}, 0.001
	}
	sum, err := auditrun.Run(ws, st, ask, 3, nil)
	if err != nil || sum.Leads != 1 || sum.Reviewed != 1 || sum.Cards != 1 || calls != 1 {
		t.Fatalf("%+v %v calls=%d", sum, err, calls)
	}
	cards, _ := os.ReadDir(inbox.CardsDir(ws))
	if len(cards) != 1 {
		t.Fatalf("cards: %v", cards)
	}
	body, _ := os.ReadFile(filepath.Join(inbox.CardsDir(ws), cards[0].Name()))
	if !strings.Contains(string(body), "real_client_ip 是用户网请求的真实来源") {
		t.Fatal(string(body))
	}
	if sum, _ := auditrun.Run(ws, st, ask, 3, nil); sum.Reviewed != 0 || calls != 1 {
		t.Fatalf("second run should skip seen leads: %+v calls=%d", sum, calls)
	}
}
