package gaps_test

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
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

const entry = `---
title: 网关签名校验
type: ref
kind: troubleshoot
status: verified
triggers: [签名校验]
---
正文
`

func kb(t *testing.T) (*core.Workspace, *core.Store) {
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), nil, map[tk.PackKey]string{{Pack: "demo", ID: "sig"}: entry}, "")
	ws, st := tk.Open(t, root)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	return ws, st
}

func logLines(t *testing.T, ws *core.Workspace, name string, recs ...map[string]any) {
	var b strings.Builder
	for _, r := range recs {
		j, _ := json.Marshal(r)
		b.Write(j)
		b.WriteByte('\n')
	}
	_ = os.MkdirAll(ws.StateDir(), 0o755)
	tk.WriteFile(t, ws.State(name), b.String())
}

func at(d time.Duration) string { return time.Now().UTC().Add(-d).Format("2006-01-02T15:04:05Z") }

func TestClustersAndRouting(t *testing.T) {
	ws, _ := kb(t)
	logLines(t, ws, "route-log.jsonl",
		map[string]any{"time": at(5 * time.Hour), "event": "prompt", "session_id": "a", "ids": []string{}, "miss": true, "q": "订单导出的定时任务怎么重跑"},
		map[string]any{"time": at(4 * time.Hour), "event": "prompt", "session_id": "b", "ids": []string{}, "miss": true, "q": "订单导出定时任务失败了怎么重跑一下"},
		map[string]any{"time": at(3 * time.Hour), "event": "prompt", "session_id": "c", "ids": []string{}, "miss": true, "q": "网关验签一直报错是什么原因"},
		map[string]any{"time": at(3*time.Hour - 5*time.Minute), "event": "open", "session_id": "c", "ids": []string{"sig"}},
		map[string]any{"time": at(2 * time.Hour), "event": "prompt", "session_id": "d", "ids": []string{}, "miss": true, "q": "网关验签报错原因是什么"},
		map[string]any{"time": at(2*time.Hour - 10*time.Minute), "event": "open", "session_id": "d", "ids": []string{"sig"}},
		map[string]any{"time": at(1 * time.Hour), "event": "prompt", "session_id": "e", "ids": []string{}, "miss": true, "q": "完全无关的一个孤立问题"},
	)
	r := gaps.Build(ws, time.Now(), gaps.Options{})
	if len(r.Missing) != 1 || r.Missing[0].Sessions != 2 || !strings.Contains(r.Missing[0].Questions[0], "订单导出") {
		t.Fatalf("missing: %+v", r.Missing)
	}
	if len(r.Routing) != 1 || r.Routing[0].TopOpened() != "sig" {
		t.Fatalf("routing: %+v", r.Routing)
	}
	if !r.Logged {
		t.Fatal("logged")
	}
}

func TestRecurring(t *testing.T) {
	ws, _ := kb(t)
	var recs []map[string]any
	for i, s := range []string{"a", "b", "c"} {
		recs = append(recs, map[string]any{"time": at(time.Duration(i+1) * 24 * time.Hour), "event": "prompt", "session_id": s, "ids": []string{"sig"}, "q": "签名校验又失败了"})
	}
	recs = append(recs, map[string]any{"time": at(40 * 24 * time.Hour), "event": "prompt", "session_id": "old", "ids": []string{"sig"}})
	logLines(t, ws, "route-log.jsonl", recs...)
	r := gaps.Build(ws, time.Now(), gaps.Options{})
	if len(r.Recur) != 1 || r.Recur[0].ID != "sig" || r.Recur[0].Sessions != 3 {
		t.Fatalf("recur: %+v", r.Recur)
	}
	r = gaps.Build(ws, time.Now(), gaps.Options{RecurMin: 4})
	if len(r.Recur) != 0 {
		t.Fatalf("threshold: %+v", r.Recur)
	}
}

func TestNewTopics(t *testing.T) {
	ws, _ := kb(t)
	held := "没有合适的已有条目可以放（都不相关），先搁置，没有写入"
	logLines(t, ws, "triage-log.jsonl",
		map[string]any{"time": "2026-12-01T01:00:00Z", "id": "1", "card": "c1.md", "target": "new", "claim": "报表服务每天凌晨两点全量重算订单汇总", "action": "hold", "reason": held},
		map[string]any{"time": "2026-12-02T01:00:00Z", "id": "2", "card": "c2.md", "target": "new", "claim": "报表服务凌晨两点全量重算订单汇总表", "action": "hold", "reason": held},
		map[string]any{"time": "2026-12-02T01:00:00Z", "id": "3", "card": "c3.md", "target": "new", "claim": "一条只出现一次的说法关于缓存", "action": "hold", "reason": held},
		map[string]any{"time": "2026-12-02T01:00:00Z", "id": "4", "card": "c4.md", "target": "sig", "claim": "报表服务凌晨两点全量重算订单汇总", "action": "merge", "reason": "ok"},
	)
	ts := gaps.NewTopics(ws, 2)
	if len(ts) != 1 || ts[0].Cards != 2 || len(ts[0].Claims) != 2 {
		t.Fatalf("topics: %+v", ts)
	}
	if gaps.FindTopic(ws, ts[0].Key) == nil {
		t.Fatal("find topic by key")
	}
}

func TestHoldoutStable(t *testing.T) {
	n := 0
	for i := 0; i < 200; i++ {
		q := strings.Repeat("问", i%7+1) + string(rune('a'+i%26)) + string(rune('0'+i%10)) + time.Duration(i).String()
		if gaps.Holdout(q) {
			n++
		}
		if gaps.Holdout(q) != gaps.Holdout("  "+strings.ToUpper(q)+" ") {
			t.Fatalf("holdout must ignore case and surrounding space: %q", q)
		}
	}
	if n < 20 || n > 70 {
		t.Fatalf("about a fifth should be holdout, got %d/200", n)
	}
}

func TestHarvest(t *testing.T) {
	ws, _ := kb(t)
	var qs []string
	for _, pre := range []string{"", "请问", "麻烦看下", "想知道", "问一下", "帮忙查下", "我想问", "那个", "再问", "顺便问", "另外", "还有"} {
		if q := pre + "网关签名校验失败怎么排查"; gaps.Holdout(q) {
			qs = append(qs, q)
		}
	}
	if len(qs) == 0 {
		t.Skip("no holdout question among variants")
	}
	logLines(t, ws, "route-log.jsonl",
		map[string]any{"time": at(2 * time.Hour), "event": "prompt", "session_id": "a", "ids": []string{"sig"}, "q": qs[0]},
		map[string]any{"time": at(2*time.Hour - time.Minute), "event": "open", "session_id": "a", "ids": []string{"sig"}},
	)
	got := gaps.Harvest(ws, nil)
	if len(got) != 1 || got[0].Expect != "sig" || got[0].Pack != "demo" || !got[0].Hinted {
		t.Fatalf("harvest: %+v", got)
	}
	if len(gaps.Harvest(ws, map[string]bool{gaps.NormQ(qs[0]): true})) != 0 {
		t.Fatal("skip existing")
	}
}

func TestCases(t *testing.T) {
	recs := []gaps.Rec{
		{Event: "prompt", SessionID: "a", Q: "验签报错", Miss: true, T: time.Now().Add(-3 * time.Hour)},
		{Event: "open", SessionID: "a", IDs: []string{"sig"}, T: time.Now().Add(-3*time.Hour + time.Minute)},
		{Event: "prompt", SessionID: "b", Q: "改网关代码", Miss: true, T: time.Now().Add(-2 * time.Hour)},
		{Event: "tool", SessionID: "b", IDs: []string{"sig"}, T: time.Now().Add(-2*time.Hour + time.Minute)},
		{Event: "prompt", SessionID: "c", Q: "导出报表失败", IDs: []string{"export"}, T: time.Now().Add(-time.Hour)},
		{Event: "open", SessionID: "c", IDs: []string{"sig"}, T: time.Now().Add(-time.Hour + time.Minute)},
		// 提示了也打开了：不算用错
		{Event: "prompt", SessionID: "d", Q: "签名校验", IDs: []string{"sig"}, T: time.Now().Add(-30 * time.Minute)},
		{Event: "open", SessionID: "d", IDs: []string{"sig"}, T: time.Now().Add(-29 * time.Minute)},
		// 超过窗口才打开：不算
		{Event: "prompt", SessionID: "e", Q: "别的", Miss: true, T: time.Now().Add(-10 * time.Hour)},
		{Event: "open", SessionID: "e", IDs: []string{"sig"}, T: time.Now().Add(-8 * time.Hour)},
	}
	for i := range recs {
		recs[i].Time = recs[i].T.UTC().Format("2006-01-02T15:04:05Z")
	}
	cs := gaps.Cases(recs, time.Time{})
	got := map[string]gaps.Case{}
	for _, c := range cs {
		got[c.SessionID] = c
	}
	if len(cs) != 3 {
		t.Fatalf("cases: %+v", cs)
	}
	if c := got["a"]; c.Type != "missed" || c.Entry != "sig" || c.How != "open" {
		t.Fatalf("a: %+v", c)
	}
	if c := got["b"]; c.Type != "missed" || c.Entry != "sig" || c.How != "code" {
		t.Fatalf("b: %+v", c)
	}
	if c := got["c"]; c.Type != "wrong" || c.Entry != "sig" || len(c.Hinted) != 1 || c.Hinted[0] != "export" {
		t.Fatalf("c: %+v", c)
	}
	if got["a"].Key() == got["b"].Key() {
		t.Fatal("keys collide")
	}
}
