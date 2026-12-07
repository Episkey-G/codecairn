package tune_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gaps"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/match"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
	"github.com/Episkey-G/codecairn/internal/tune"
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
---
正文
`

const evalsMD = `| # | 类型 | 问题 | 期望 |
|---|---|---|---|
| 1 | 正例 | 签名校验失败 | 读 sig |
| 2 | 负例 | 今天天气怎么样 | 不触发 |
`

func at(d time.Duration) string { return time.Now().UTC().Add(-d).Format("2006-01-02T15:04:05Z") }

// nonHoldout 找几句不会被留作评测的同义提问（留出是按哈希定的）。
func nonHoldout(t *testing.T, n int) []string {
	var out []string
	for _, pre := range []string{"", "请问", "麻烦看下", "想知道", "问一下", "帮忙查下", "我想问", "那个"} {
		q := pre + "订单汇总任务卡住了怎么重跑"
		if !gaps.Holdout(q) {
			out = append(out, q)
		}
		if len(out) == n {
			return out
		}
	}
	t.Fatal("not enough non-holdout questions")
	return nil
}

func setup(t *testing.T, qs []string) (*core.Workspace, *core.Store) {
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
	var b strings.Builder
	for i, q := range qs {
		sid := string(rune('a' + i))
		for _, r := range []map[string]any{
			{"time": at(time.Duration(10-i) * time.Hour), "event": "prompt", "session_id": sid, "ids": []string{}, "miss": true, "q": q},
			{"time": at(time.Duration(10-i)*time.Hour - 3*time.Minute), "event": "open", "session_id": sid, "ids": []string{"export"}},
		} {
			j, _ := json.Marshal(r)
			b.Write(j)
			b.WriteByte('\n')
		}
	}
	_ = os.MkdirAll(ws.StateDir(), 0o755)
	tk.WriteFile(t, ws.State("route-log.jsonl"), b.String())
	return ws, st
}

func TestProposeAndApply(t *testing.T) {
	qs := nonHoldout(t, 2)
	ws, st := setup(t, qs)
	res, err := tune.Propose(ws, st, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Proposals) != 1 {
		t.Fatalf("want one proposal: %+v rejected %+v", res.Proposals, res.Rejected)
	}
	p := res.Proposals[0]
	if p.ID != "export" || p.Sessions != 2 || p.EvalAfter != p.EvalBefore || !strings.Contains(qs[0], p.Phrase) {
		t.Fatalf("proposal: %+v", p)
	}
	t.Logf("phrase=%q", p.Phrase)
	commit, skipped, err := tune.Apply(ws, st, p)
	if err != nil || skipped != "" || commit == "" || strings.Contains(commit, "失败") {
		t.Fatalf("apply: %q %q %v", commit, skipped, err)
	}
	cfg := ws.Settings.Route
	hits := match.FindText(index.LoadRoute(ws).Entries, qs[0], cfg.TopK, cfg.MinScore, cfg.RelToTop)
	if len(hits) == 0 || hits[0].Entry.ID != "export" {
		t.Fatalf("after apply the question should route to export: %+v", hits)
	}
	if !strings.Contains(tk.ReadFile(t, ws.Path("log.md")), "tune | export") {
		t.Fatal("journal")
	}
	// 再提议：已经能路由到，不再提
	res, _ = tune.Propose(ws, st, 2)
	if len(res.Proposals) != 0 {
		t.Fatalf("already routed: %+v", res.Proposals)
	}
	if err := tune.Undo(ws, commit); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tk.ReadFile(t, filepath.Join(ws.PacksDir(), "demo", "references", "export.md")), p.Phrase) {
		t.Fatal("undo should remove the trigger")
	}
	res, _ = tune.Propose(ws, st, 2)
	for _, q := range res.Proposals {
		if q.Phrase == p.Phrase {
			t.Fatalf("an undone phrase must not be proposed again: %+v", q)
		}
	}
}

func TestOneSessionIsNotEnough(t *testing.T) {
	ws, st := setup(t, nonHoldout(t, 1))
	res, _ := tune.Propose(ws, st, 2)
	if len(res.Proposals) != 0 {
		t.Fatalf("one session: %+v", res.Proposals)
	}
}

func TestRegressionBlocksProposal(t *testing.T) {
	qs := nonHoldout(t, 2)
	ws, st := setup(t, qs)
	// 负例里也出现提问里的短语：补上它会让负例被命中，必须拒绝
	neg := evalsMD + "| 3 | 负例 | 订单汇总任务卡住了 | 不触发 |\n| 4 | 负例 | 汇总任务卡住了怎么重跑 | 不触发 |\n| 5 | 负例 | 订单汇总任务 | 不触发 |\n| 6 | 负例 | 卡住了怎么重跑 | 不触发 |\n"
	tk.WriteFile(t, filepath.Join(ws.PacksDir(), "demo", "evals.md"), neg)
	res, _ := tune.Propose(ws, st, 2)
	for _, p := range res.Proposals {
		for _, n := range []string{"订单汇总任务卡住了", "汇总任务卡住了怎么重跑", "订单汇总任务", "卡住了怎么重跑"} {
			if strings.Contains(match.Norm(n), p.Phrase) {
				t.Fatalf("phrase %q would hit negative %q", p.Phrase, n)
			}
		}
	}
}
