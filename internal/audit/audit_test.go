package audit_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/audit"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestNamesSkipsLocalsAndNginxBuiltins(t *testing.T) {
	n := audit.Names("local ipv6_prefix_re = 1\nset $client_real_ip $remote_addr;\nproxy_set_header X $http_upgrade;\n{\"trace_line\": 1}\nType string `json:\"user_email\"`\nzone_id: 3\n")
	for _, want := range []string{"client_real_ip", "trace_line", "user_email", "zone_id"} {
		if !n[want] {
			t.Errorf("missing %s: %v", want, n)
		}
	}
	for _, bad := range []string{"ipv6_prefix_re", "remote_addr", "http_upgrade"} {
		if n[bad] {
			t.Errorf("should skip %s", bad)
		}
	}
}

// 条目写成前一个提交在两个仓库都加了同一个字段，条目只在字段清单里带了一句：回看要把它排在最前。
func TestEntryFlagsCrossRepoNameAddedBeforeVerification(t *testing.T) {
	a, b := tk.NewUpstream(t), tk.NewUpstream(t)
	a.Push("conf/vhost.conf", "set $real_client_ip $remote_addr;\n", "a: 透传")
	b.Push("app/mapping.json", "{\"real_client_ip\": {\"type\": \"text\"}, \"local_only_field\": 1}\n", "b: mapping")
	body := "条目正文：字段 `client_ip`、`remote_ip`、`trace_line`、`request_uuid`、`user_email`、`real_client_ip`（text）都能查。\n"
	entry := "---\ntitle: 日志字段\nverified_commits:\n  ra: " + a.Head() + "\n  rb: " + b.Head() + "\nwatch_paths:\n  ra: [conf/**]\n  rb: [app/mapping.json]\n---\n" + body
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"ra": a.Local, "rb": b.Local},
		map[tk.PackKey]string{{Pack: "demo", ID: "f"}: entry}, "")
	ws, st := tk.Open(t, root)
	e, err := st.Find("f")
	if err != nil {
		t.Fatal(err)
	}
	r := audit.Entry(ws, e, audit.Options{})
	if len(r.Findings) == 0 || r.Findings[0].Name != "real_client_ip" || !r.Findings[0].Cross || r.Findings[0].Kind != "lookback" {
		t.Fatalf("findings: %+v", r.Findings)
	}
	out := audit.Format(r, 0, false)
	if !strings.Contains(out, "real_client_ip") || strings.Contains(out, "local_only_field") {
		t.Fatalf("default view should list only cross-repo names:\n%s", out)
	}
	if !strings.Contains(audit.Format(r, 0, true), "local_only_field") {
		t.Fatal("all-names view should list single-repo names")
	}
	// 讲清含义以后就不报了
	explained := strings.Replace(entry, "条目正文：", "`real_client_ip` 是用户网请求的真实来源地址。\n条目正文：", 1)
	tk.WriteFile(t, e.Path, explained)
	e, _ = st.Find("f")
	for _, f := range audit.Entry(ws, e, audit.Options{}).Findings {
		if f.Name == "real_client_ip" {
			t.Fatalf("explained name still flagged: %+v", f)
		}
	}
}
