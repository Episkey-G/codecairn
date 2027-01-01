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
		// 去读了条目覆盖的代码：碰代码时 hook 已经提示了，不算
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
	if len(cs) != 2 {
		t.Fatalf("cases: %+v", cs)
	}
	if c := got["a"]; c.Type != "missed" || c.Entry != "sig" || c.How != "open" {
		t.Fatalf("a: %+v", c)
	}
	if c := got["c"]; c.Type != "wrong" || c.Entry != "sig" || len(c.Hinted) != 1 || c.Hinted[0] != "export" {
		t.Fatalf("c: %+v", c)
	}
	if got["a"].Key() == got["c"].Key() {
		t.Fatal("keys collide")
	}
}

// 用户追问“知识库里没有吗”：上一句没命中、Agent 也没翻知识库，追问之后才打开的条目算上一句该用没用
func TestCasesUserComplaint(t *testing.T) {
	now := time.Now()
	recs := []gaps.Rec{
		{Event: "prompt", SessionID: "f", Q: "调用情报接口查一下这个ip", Miss: true, T: now.Add(-60 * time.Minute)},
		{Event: "prompt", SessionID: "f", Q: "这个之前知识库里没有吗？这个域名只能在跳板机上调用", IDs: []string{"exec"}, T: now.Add(-57 * time.Minute)},
		{Event: "open", SessionID: "f", IDs: []string{"exec"}, T: now.Add(-56 * time.Minute)},
		// 追问不是在说知识库：不算
		{Event: "prompt", SessionID: "g", Q: "这个告警今天出现多少次", Miss: true, T: now.Add(-40 * time.Minute)},
		{Event: "prompt", SessionID: "g", Q: "再看看昨天的", T: now.Add(-38 * time.Minute)},
		{Event: "open", SessionID: "g", IDs: []string{"logs"}, T: now.Add(-37 * time.Minute)},
		// 追问提示了条目、但 Agent 没打开：用提示的那条
		{Event: "prompt", SessionID: "h", Q: "按 IP 查机器负责人", Miss: true, T: now.Add(-20 * time.Minute)},
		{Event: "prompt", SessionID: "h", Q: "为什么没先查知识库？", IDs: []string{"exec"}, T: now.Add(-18 * time.Minute)},
	}
	for i := range recs {
		recs[i].Time = recs[i].T.UTC().Format("2006-01-02T15:04:05Z")
	}
	got := map[string]gaps.Case{}
	for _, c := range gaps.Cases(recs, time.Time{}) {
		got[c.SessionID+"|"+c.Q] = c
	}
	if c, ok := got["f|调用情报接口查一下这个ip"]; !ok || c.Type != "missed" || c.Entry != "exec" || c.How != "user" {
		t.Fatalf("f: %+v", got)
	}
	if _, ok := got["g|这个告警今天出现多少次"]; ok {
		t.Fatalf("g should not count: %+v", got)
	}
	if c, ok := got["h|按 IP 查机器负责人"]; !ok || c.Entry != "exec" || c.How != "user" {
		t.Fatalf("h: %+v", got)
	}
}

// 本会话已经提示过 / 打开过、或给过的目录里有的条目，之后再打开不算该用没用。
func TestCasesSkipKnownInSession(t *testing.T) {
	ws, _ := kb(t)
	logLines(t, ws, "route-log.jsonl",
		// a：先命中提示了 sig，后面一句没命中、Agent 又打开 sig：上下文里早就有了
		map[string]any{"time": at(5 * time.Hour), "event": "prompt", "session_id": "a", "ids": []string{"sig"}, "q": "网关签名校验怎么做"},
		map[string]any{"time": at(4 * time.Hour), "event": "prompt", "session_id": "a", "ids": []string{}, "miss": true, "q": "那这个报错是哪里来的"},
		map[string]any{"time": at(4*time.Hour - time.Minute), "event": "open", "session_id": "a", "ids": []string{"sig"}},
		// b：没命中但给了 demo 包的目录，Agent 从目录挑中 sig：目录起作用了
		map[string]any{"time": at(3 * time.Hour), "event": "prompt", "session_id": "b", "ids": []string{}, "miss": true, "catalog": []string{"demo"}, "q": "这个报错是哪里来的"},
		map[string]any{"time": at(3*time.Hour - time.Minute), "event": "open", "session_id": "b", "ids": []string{"sig"}},
		// c：没提示、没目录，Agent 自己翻到：才是该用没用
		map[string]any{"time": at(2 * time.Hour), "event": "prompt", "session_id": "c", "ids": []string{}, "miss": true, "q": "这个报错是哪里来的"},
		map[string]any{"time": at(2*time.Hour - time.Minute), "event": "open", "session_id": "c", "ids": []string{"sig"}},
	)
	cs := gaps.Cases(gaps.Load(ws), time.Time{})
	if len(cs) != 1 || cs[0].SessionID != "c" || cs[0].Type != "missed" {
		t.Fatalf("got %+v", cs)
	}
}

// 在知识库目录里开的会话（改条目、调 codecairn）和用 Edit 改条目都不算使用。
func TestLoadDropsMaintenance(t *testing.T) {
	ws, _ := kb(t)
	logLines(t, ws, "route-log.jsonl",
		map[string]any{"time": at(3 * time.Hour), "event": "prompt", "session_id": "m", "cwd": ws.Root, "ids": []string{}, "miss": true, "q": "把这条条目拆开"},
		map[string]any{"time": at(3*time.Hour - time.Minute), "event": "open", "session_id": "m", "cwd": ws.Root + "/packs", "ids": []string{"sig"}, "tool": "Read"},
		map[string]any{"time": at(2 * time.Hour), "event": "prompt", "session_id": "w", "cwd": "/code/app", "ids": []string{}, "miss": true, "q": "顺手把知识库补一下"},
		map[string]any{"time": at(2*time.Hour - time.Minute), "event": "open", "session_id": "w", "cwd": "/code/app", "ids": []string{"sig"}, "tool": "Edit"},
	)
	recs := gaps.Load(ws)
	if len(recs) != 1 || recs[0].SessionID != "w" || recs[0].Event != "prompt" {
		t.Fatalf("got %+v", recs)
	}
}

// 后台找原文（route.locate_model）补进来的条目：原文已经给了 Agent，之后读它的代码或打开它都不算该用没用
func TestCasesLocatedIsNotMissed(t *testing.T) {
	ws, _ := kb(t)
	logLines(t, ws, "route-log.jsonl",
		map[string]any{"time": at(3 * time.Hour), "event": "prompt", "session_id": "a", "ids": []string{}, "miss": true, "q": "这个报错是哪里来的"},
		map[string]any{"time": at(3*time.Hour - 20*time.Second), "event": "locate", "session_id": "a", "ids": []string{"sig"}, "usage": map[string]any{"total_cost_usd": 0.008}},
		map[string]any{"time": at(3*time.Hour - 30*time.Second), "event": "tool", "session_id": "a", "ids": []string{"sig"}, "via": "locate", "chars": 900},
		map[string]any{"time": at(3*time.Hour - time.Minute), "event": "tool", "session_id": "a", "ids": []string{"sig"}},
		map[string]any{"time": at(3*time.Hour - 2*time.Minute), "event": "open", "session_id": "a", "ids": []string{"sig"}},
		// 没补原文：照旧算
		map[string]any{"time": at(2 * time.Hour), "event": "prompt", "session_id": "b", "ids": []string{}, "miss": true, "q": "这个报错是哪里来的"},
		map[string]any{"time": at(2*time.Hour - time.Minute), "event": "open", "session_id": "b", "ids": []string{"sig"}},
	)
	recs := gaps.Load(ws)
	cs := gaps.Cases(recs, time.Time{})
	if len(cs) != 1 || cs[0].SessionID != "b" || cs[0].How != "open" {
		t.Fatalf("got %+v", cs)
	}
	located := 0
	for i, a := range gaps.AfterPrompt(recs) {
		if recs[i].SessionID == "a" && len(a.Located) == 1 && a.Located[0] == "sig" {
			located++
		}
	}
	if located != 1 {
		t.Fatal("后台补进的条目要记在那条提问上")
	}
	for _, r := range recs {
		if r.Event == "locate" && r.Usage.CostUSD != 0.008 {
			t.Fatalf("locate 的花费要读出来：%+v", r)
		}
	}
}

// 指挥 Agent 的话和客户端自己发的提示不是知识缺口。
func TestClustersSkipDirectives(t *testing.T) {
	ws, _ := kb(t)
	var recs []map[string]any
	for _, sid := range []string{"a", "b"} {
		for _, q := range []string{"已登录，继续", "This is an app-generated request for a suggested next user message.", "订单导出的定时任务怎么重跑"} {
			recs = append(recs, map[string]any{"time": at(time.Hour), "event": "prompt", "session_id": sid, "ids": []string{}, "miss": true, "q": q})
		}
	}
	logLines(t, ws, "route-log.jsonl", recs...)
	r := gaps.Build(ws, time.Now(), gaps.Options{})
	if len(r.Missing) != 1 || r.Missing[0].Questions[0] != "订单导出的定时任务怎么重跑" {
		t.Fatalf("missing = %+v", r.Missing)
	}
}

// 每条提问需不需要知识库、给到了没有
func TestNeeds(t *testing.T) {
	ws, _ := kb(t)
	now := time.Now().UTC() // 只取一次：每次现取的话，写日志和比较跨过整秒就对不上
	at := func(m int) string {
		return now.Add(time.Duration(m-600) * time.Minute).Format("2006-01-02T15:04:05Z")
	}
	ask := func(m int, sid, q string, extra map[string]any) map[string]any {
		r := map[string]any{"time": at(m), "event": "prompt", "session_id": sid, "ids": []string{}, "miss": true, "q": q}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	ev := func(m int, sid, event string, ids ...string) map[string]any {
		return map[string]any{"time": at(m), "event": event, "session_id": sid, "ids": append([]string{}, ids...)}
	}
	loc := func(m int, sid string, ids ...string) map[string]any {
		r := ev(m, sid, "tool", ids...)
		r["via"] = "locate"
		return r
	}
	lines := []struct {
		rec  map[string]any
		want gaps.Need
	}{
		{ask(0, "old", "报表导出为什么失败", nil), gaps.NeedUnknown}, // 还没开后台找原文
		{ask(1, "old", "已登录，继续", nil), gaps.NeedNone},
		{ask(10, "a", "验签报错怎么排查", nil), gaps.NeedGiven},
		{ev(11, "a", "locate", "sig"), ""},
		{loc(12, "a", "sig"), ""},
		{ask(20, "a", "那签名长度呢", nil), gaps.NeedGiven}, // 找到的条目本会话给过
		{ev(21, "a", "locate", "sig"), ""},
		{ask(30, "b", "签名用什么算法", nil), gaps.NeedMissed}, // 找到了，没来得及给
		{ev(31, "b", "locate", "sig"), ""},
		{ask(40, "b", "表格再宽一点", nil), gaps.NeedNone},
		{ev(41, "b", "locate"), ""},
		{ask(50, "c", "这个报错是哪里来的", nil), gaps.NeedMissed}, // 模型说没有，Agent 自己翻到了
		{ev(51, "c", "locate"), ""},
		{ev(52, "c", "open", "sig"), ""},
		{ask(60, "d", "验签", map[string]any{"ids": []string{"sig"}}), gaps.NeedGiven},
		{ask(70, "d", "再看验签", map[string]any{"skipped_seen": 1}), gaps.NeedGiven},
		{ask(80, "d", "", map[string]any{"skipped_seen": 1}), gaps.NeedAuto},
		{ask(90, "d", "Review the current code changes (staged, unstaged, and untracked files) and report.", nil), gaps.NeedAuto},
	}
	var recs []map[string]any
	for _, l := range lines {
		recs = append(recs, l.rec)
	}
	logLines(t, ws, "route-log.jsonl", recs...)
	got := gaps.Load(ws)
	needs, from := gaps.Needs(got)
	if from.UTC().Format("2006-01-02T15:04:05Z") != at(10) {
		t.Fatalf("from = %v", from)
	}
	for i, l := range lines {
		if needs[i] != l.want {
			t.Errorf("%v %q: got %q want %q", got[i].SessionID, got[i].Q, needs[i], l.want)
		}
	}
}

// 后台已经把原文补给 Agent 的不算缺口；AI 看过、不是在问知识的不再列出；会话里没答案的，有新会话再问才重看。
func TestMissingUsesNeedsAndReview(t *testing.T) {
	ws, _ := kb(t)
	ask := func(h int, sid, q string) map[string]any {
		return map[string]any{"time": at(time.Duration(h) * time.Hour), "event": "prompt", "session_id": sid, "ids": []string{}, "miss": true, "q": q}
	}
	recs := []map[string]any{
		ask(9, "a", "VPN 已连上，继续去掉 Stark"), ask(8, "b", "VPN 已经连上了，继续去掉 Stark"),
		ask(7, "c", "订单导出的定时任务怎么重跑"), ask(6, "d", "订单导出定时任务怎么重跑"),
		ask(5, "e", "验签密钥放在哪里配置"), {"time": at(5*time.Hour - time.Minute), "event": "tool", "via": "locate", "session_id": "e", "ids": []string{"sig"}},
		ask(4, "f", "验签密钥放在哪配置"), {"time": at(4*time.Hour - time.Minute), "event": "tool", "via": "locate", "session_id": "f", "ids": []string{"sig"}},
	}
	logLines(t, ws, "route-log.jsonl", recs...)
	missing := gaps.Build(ws, time.Now(), gaps.Options{}).Missing
	if len(missing) != 2 || !missing[0].Due() || !missing[1].Due() || len(missing[0].Asked) != 2 {
		t.Fatalf("%+v", missing)
	}
	var reviews []map[string]any
	for _, g := range missing {
		v := gaps.ReviewNone
		if strings.Contains(g.Questions[0], "VPN") {
			v = gaps.ReviewChat
		}
		reviews = append(reviews, map[string]any{"keys": g.Keys(), "sessions": g.Sessions, "verdict": v})
	}
	logLines(t, ws, gaps.ReviewLog, reviews...)
	missing = gaps.Build(ws, time.Now(), gaps.Options{}).Missing
	if len(missing) != 1 || !strings.Contains(missing[0].Questions[0], "订单") || missing[0].Due() {
		t.Fatalf("%+v", missing)
	}
	logLines(t, ws, "route-log.jsonl", append(recs, ask(1, "g", "订单导出的定时任务怎么重跑"))...)
	if missing = gaps.Build(ws, time.Now(), gaps.Options{}).Missing; len(missing) != 1 || !missing[0].Due() {
		t.Fatalf("%+v", missing)
	}
}
