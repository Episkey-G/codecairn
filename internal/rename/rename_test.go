package rename

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/testkit"
	"gopkg.in/yaml.v3"
)

const cfg = `
naming:
  packs:
    demo:
      prefix: dm
      subjects: {pod: 实例, logs: 日志}
`

func kb(t *testing.T) string {
	root := testkit.MakeKB(t, t.TempDir(), nil, map[testkit.PackKey]string{
		{Pack: "demo", ID: "gw-pod"}: "---\nid: gw-pod\ntitle: Pod 结构\ntype: ref\nkind: service\ntriggers: [pod]\n---\n> **速览**：日志见 gw-logs.md，排查用 `codecairn check gw-pod`。\n",
		{Pack: "demo", ID: "gw-logs"}: "---\ntitle: 日志地图\ntype: ref\nkind: data\ntriggers: [日志]\nsupersedes: [gw-pod-old]\n---\n" +
			"见 [Pod](gw-pod.md)、gw-pod,gw-logs；不是 x-gw-pod 也不是 gw-pod-old。\n",
		{Pack: "demo", ID: "gw-pod-old"}: "---\ntitle: 旧\ntype: ref\nkind: fact\nstatus: superseded\ntriggers: [z]\n---\n",
	}, testkit.Dedent(cfg))
	testkit.WriteFile(t, filepath.Join(root, "packs", "demo", "evals.md"), "| 1 | 正例 | pod 怎么看 | 读 gw-pod |\n")
	return root
}

func TestMoveRewritesReferencesAndKeepsOldID(t *testing.T) {
	root := kb(t)
	testkit.Sh(t, root, "git", "init", "-q")
	testkit.Sh(t, root, "git", "add", "-A")
	testkit.Sh(t, root, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "init")
	ws, store := testkit.Open(t, root)
	_ = os.MkdirAll(ws.StateDir(), 0o755)
	testkit.WriteFile(t, ws.State("freshness.json"), `{"entries":{"gw-pod":{"status":"FRESH"}}}`)

	plan, err := Prepare(ws, store, []Move{{Old: "gw-pod", New: "dm-pod", Name: "Pod 结构"}, {Old: "gw-logs", New: "dm-logs"}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Refs["packs/demo/evals.md"] != 1 {
		t.Fatalf("evals.md 里的引用要算进去：%v", plan.Refs)
	}
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	res, err := Apply(ws, store, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit == "" {
		t.Fatalf("干净的 git 知识库要提交一次：%v", res.Notes)
	}
	if core.IsFile(filepath.Join(root, "packs/demo/references/gw-pod.md")) {
		t.Fatal("旧文件还在")
	}
	pod := testkit.ReadFile(t, filepath.Join(root, "packs/demo/references/dm-pod.md"))
	for _, want := range []string{"aliases: [gw-pod]", "name: Pod 结构", "id: dm-pod", "见 dm-logs.md", "check dm-pod"} {
		if !strings.Contains(pod, want) {
			t.Fatalf("dm-pod 里没有 %q：\n%s", want, pod)
		}
	}
	logs := testkit.ReadFile(t, filepath.Join(root, "packs/demo/references/dm-logs.md"))
	for _, want := range []string{"[Pod](dm-pod.md)", "dm-pod,dm-logs", "x-gw-pod", "gw-pod-old。", "supersedes: [gw-pod-old]"} {
		if !strings.Contains(logs, want) {
			t.Fatalf("dm-logs 里没有 %q：\n%s", want, logs)
		}
	}
	if !strings.Contains(testkit.ReadFile(t, filepath.Join(root, "packs/demo/evals.md")), "读 dm-pod") {
		t.Fatal("evals.md 没改")
	}
	if !strings.Contains(testkit.ReadFile(t, ws.State("freshness.json")), "dm-pod") {
		t.Fatal("freshness.json 的记录没跟着搬")
	}
	// 旧 id 照样找得到
	e, err := store.Find("gw-pod")
	if err != nil || e.ID != "dm-pod" {
		t.Fatalf("旧 id 应解析到新条目：%v %v", e, err)
	}
	if got := core.Resolve(mustEntries(t, store))("gw-logs"); got != "dm-logs" {
		t.Fatal(got)
	}
	// 再改一次，旧名累积
	plan, err = Prepare(ws, store, []Move{{Old: "dm-pod", New: "dm-pod-spec"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ws, store, plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(testkit.ReadFile(t, filepath.Join(root, "packs/demo/references/dm-pod-spec.md")), "aliases: [gw-pod, dm-pod]") {
		t.Fatal("第二次改名要保留第一次的旧名")
	}
}

func TestPrepareRefusesConflicts(t *testing.T) {
	root := kb(t)
	ws, store := testkit.Open(t, root)
	cases := []struct {
		moves []Move
		want  string
	}{
		{[]Move{{Old: "nope", New: "dm-x"}}, "找不到"},
		{[]Move{{Old: "gw-pod", New: "gw-logs"}}, "已被占用"},
		{[]Move{{Old: "gw-pod", New: "Bad_Name"}}, "只能用"},
		{[]Move{{Old: "gw-pod", New: "dm-a"}, {Old: "gw-logs", New: "dm-a"}}, "两条都改成"},
		{[]Move{{Old: "gw-pod", New: "dm-a"}, {Old: "gw-pod", New: "dm-b"}}, "两次"},
	}
	for _, c := range cases {
		if _, err := Prepare(ws, store, c.moves); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v：要报 %q，得到 %v", c.moves, c.want, err)
		}
	}
	_ = os.MkdirAll(ws.State("proposals"), 0o755)
	testkit.WriteFile(t, ws.State("proposals", "gw-pod.json"), "{}")
	if _, err := Prepare(ws, store, []Move{{Old: "gw-pod", New: "dm-pod"}}); err == nil || !strings.Contains(err.Error(), "提议") {
		t.Fatalf("有等确认的提议时不能改名：%v", err)
	}
	p, err := Prepare(ws, store, []Move{{Old: "gw-logs", New: "logs"}})
	if err != nil || len(p.Warnings) == 0 {
		t.Fatalf("不合规范的新名要提醒：%v %v", p, err)
	}
}

func TestParseMapAndSetFront(t *testing.T) {
	p := filepath.Join(t.TempDir(), "map.txt")
	testkit.WriteFile(t, p, "# 注释\n\ngw-pod  dm-pod  网关 Pod 结构\ngw-logs gw-logs\n")
	ms, err := ParseMap(p)
	if err != nil || len(ms) != 2 || ms[0].Name != "网关 Pod 结构" || ms[1].New != "gw-logs" {
		t.Fatalf("%+v %v", ms, err)
	}
	in := "---\ntitle: t\naliases:\n  - a\n  - b\nkind: op\n---\nbody\n"
	out := setFront(in, "aliases", "[a, b, c]")
	if out != "---\ntitle: t\naliases: [a, b, c]\nkind: op\n---\nbody\n" {
		t.Fatalf("%q", out)
	}
	if got := setFront("---\ntitle: t\n---\n", "name", "短名"); got != "---\nname: 短名\ntitle: t\n---\n" {
		t.Fatalf("%q", got)
	}
	if yamlScalar("a: b") != `"a: b"` || yamlScalar("网关 Pod") != "网关 Pod" {
		t.Fatal(yamlScalar("a: b"))
	}
}

func mustEntries(t *testing.T, s *core.Store) []*core.Entry {
	es, err := s.Entries("", false)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

// 元素里有逗号、方括号时流式列表也要能读回原样
func TestFlowListRoundTrip(t *testing.T) {
	xs := []string{"签名校验", "cd 发完了，接口还报 Permission error [Channel]，怎么回事？", "a, b", "{x}", "RetCode: 170", "plain", "api/history?n=", "#23", "a #23", "? x", "x?", "-1", "true"}
	var got struct{ L []string }
	if err := yaml.Unmarshal([]byte("l: "+FlowList(xs)), &got); err != nil {
		t.Fatalf("%v: %s", err, FlowList(xs))
	}
	if strings.Join(got.L, "|") != strings.Join(xs, "|") {
		t.Fatalf("round trip: %q", got.L)
	}
}
