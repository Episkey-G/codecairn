package expand_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/expand"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const exportEntry = `---
title: 报表导出
type: sop
kind: op
status: verified
triggers: [导出报表]
---
正文
`

const sigEntry = `---
title: 网关签名校验
type: ref
kind: pitfall
status: verified
triggers: [签名校验]
symptoms: ["返回 170 签名错误"]
---
正文
`

const evalsMD = `| # | 类型 | 问题 | 期望 |
|---|---|---|---|
| 1 | 正例 | 签名校验失败 | 读 sig |
| 2 | 负例 | 今天天气怎么样 | 不触发 |
`

func TestExpand(t *testing.T) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil, map[tk.PackKey]string{
		{Pack: "demo", ID: "export"}: exportEntry, {Pack: "demo", ID: "sig"}: sigEntry}, "")
	tk.WriteFile(t, filepath.Join(root, "packs", "demo", "evals.md"), evalsMD)
	tk.Sh(t, root, "git", "init", "-q")
	tk.Sh(t, root, "git", "add", "-A")
	tk.Sh(t, root, "git", "config", "user.name", "t")
	tk.Sh(t, root, "git", "config", "user.email", "t@example.com")
	tk.Sh(t, root, "git", "commit", "-qm", "init")
	ws, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var ask distill.Asker = func(system, prompt string, schema map[string]any) (map[string]any, distill.Usage) {
		calls++
		if !strings.Contains(prompt, "报表导出") {
			t.Fatalf("prompt should carry the entry: %s", prompt)
		}
		return map[string]any{"asks": []any{
			"月底对账的表格怎么拉出来",     // 新说法：要
			"接口返回 170 签名错误怎么办", // 已经路由到 sig：不要
			"短",                // 太短
			"月底对账的表格怎么拉出来",     // 重复
		}}, distill.Usage{CostUSD: 0.001}
	}
	targets, err := expand.Targets(st, []string{"export"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := expand.Propose(ws, st, ask, targets)
	if err != nil || len(ps) != 1 || calls != 1 {
		t.Fatalf("propose: %+v %v", ps, err)
	}
	p := ps[0]
	if len(p.Asks) != 1 || p.Asks[0] != "月底对账的表格怎么拉出来" || len(p.Dropped) != 2 || p.EvalAfter < p.EvalBefore {
		t.Fatalf("proposal: %+v", p)
	}
	commit, skipped, err := expand.Apply(ws, st, p)
	if err != nil || skipped != "" || commit == "" {
		t.Fatalf("apply: %q %q %v", commit, skipped, err)
	}
	if body := tk.ReadFile(t, filepath.Join(root, "packs", "demo", "references", "export.md")); !strings.Contains(body, "asks: [月底对账的表格怎么拉出来]") {
		t.Fatalf("frontmatter: %s", body)
	}
	// 写入后零模型路由就能接住这种说法；现象索引里不出现问法
	hs := match.FindText(index.LoadRoute(ws).Entries, "月底对账的表格怎么拉出来啊", 3, 4, 0.5)
	if len(hs) == 0 || hs[0].Entry.ID != "export" {
		t.Fatalf("route after expand: %+v", hs)
	}
	// 已有 asks 的不再默认挑中
	if ts, _ := expand.Targets(st, nil, 0); len(ts) != 1 || ts[0].ID != "sig" {
		t.Fatalf("targets: %v", ts)
	}
}
