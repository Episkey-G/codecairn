package ab

import (
	"strings"
	"testing"
)

func TestParseStream(t *testing.T) {
	out := strings.Join([]string{
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/kb/packs/gw/references/gw-logs.md"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Grep","input":{"pattern":"x"}},{"type":"tool_use","name":"Read","input":{"file_path":"/r/a.go"}}]}}`,
		`{"type":"result","duration_ms":12500,"total_cost_usd":0.012,"usage":{"input_tokens":100,"cache_creation_input_tokens":900,"cache_read_input_tokens":5000,"output_tokens":50},"result":"答案"}`,
	}, "\n")
	r := ParseStream([]byte(out))
	if r.Tools != 3 || r.KBReads != 1 || r.Code != 2 || r.Secs != 12.5 || r.Tokens != 1050 || r.TotalTokens != 6050 || r.CacheRead != 5000 || r.Cost != 0.012 || r.Answer != "答案" || r.Err != "" {
		t.Fatalf("%+v", r)
	}
	if r := ParseStream([]byte(`{"type":"system"}`)); r.Err == "" {
		t.Fatal("no result should be an error")
	}
}

func TestSummarizePaired(t *testing.T) {
	var qs []Question
	var runs []Run
	for i := 0; i < 6; i++ {
		id := string(rune('a' + i))
		qs = append(qs, Question{ID: id, Q: id, Cwd: "/", Points: []string{"p"}})
		for rep := 1; rep <= 2; rep++ {
			// 有知识库：工具少一半，要点都中；无知识库：工具多，要点一半
			runs = append(runs, Run{Q: id, Arm: "kb", Rep: rep, Tools: 5 + i, Score: 1, Hits: []bool{true}, Cost: 0.01},
				Run{Q: id, Arm: "nokb", Rep: rep, Tools: 10 + 2*i, Score: float64(rep - 1), Hits: []bool{rep == 2}, Cost: 0.02})
		}
	}
	runs = append(runs, Run{Q: "a", Arm: "kb", Rep: 3, Err: "超时"})
	r := Summarize(qs, runs)
	if r.Arms["kb"].N != 12 || r.Arms["nokb"].N != 12 || r.Arms["kb"].Full != 12 {
		t.Fatalf("arms: %+v", r.Arms)
	}
	got := map[string]Diff{}
	for _, d := range r.Diffs {
		got[d.Metric] = d
	}
	if got["tools"].Sig != "better" || got["tools"].Delta >= 0 || got["score"].Sig != "better" || got["cost"].Sig != "better" {
		t.Fatalf("diffs: %+v", r.Diffs)
	}
	if len(r.PerQ) != 6 || r.PerQ[0].KB.N != 2 {
		t.Fatalf("perq: %+v", r.PerQ[0])
	}
	if !strings.Contains(strings.Join(r.Text(), "\n"), "更好") {
		t.Fatal(r.Text())
	}
}

// 引导语对照的无知识库组不给知识库读权限；有提示才加 --append-system-prompt。
func TestArgsKBDir(t *testing.T) {
	has := func(a []string, s string) bool {
		for _, x := range a {
			if x == s {
				return true
			}
		}
		return false
	}
	if a := args("haiku", "", "/kb"); has(a, "--append-system-prompt") || has(a, "--add-dir") {
		t.Fatalf("no hint: %v", a)
	}
	if a := args("haiku", DefaultSteer, ""); !has(a, "--append-system-prompt") || has(a, "--add-dir") {
		t.Fatalf("steer only: %v", a)
	}
	if a := args("haiku", "提示", "/kb"); !has(a, "--append-system-prompt") || !has(a, "/kb") {
		t.Fatalf("kb: %v", a)
	}
}

func TestSteerText(t *testing.T) {
	r := &Result{Steer: DefaultSteer, Arms: map[string]ArmStat{}}
	if out := strings.Join(r.Text(), "\n"); !strings.Contains(out, "引导语对照（两组都不带知识库）") || !strings.Contains(out, "加引导语") {
		t.Fatal(out)
	}
}

func TestCountSearchAndRepeatReads(t *testing.T) {
	stream := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/src/a.go","limit":10}},{"type":"tool_use","name":"Read","input":{"file_path":"/src/a.go","offset":100}},{"type":"tool_use","name":"Read","input":{"limit":10,"file_path":"/src/a.go"}},{"type":"tool_use","name":"Glob","input":{"pattern":"*.go"}},{"type":"tool_use","name":"Grep","input":{"pattern":"Launch"}},{"type":"tool_use","name":"Read","input":{"file_path":"/kb/packs/demo/references/demo.md"}}]}}
{"type":"result","result":"done"}`
	r := ParseStream([]byte(stream))
	if r.Searches != 2 || r.RepeatReads != 1 || r.KBReads != 1 || r.Code != 5 {
		t.Fatalf("%+v", r)
	}
}

func TestSummarizeCodeSearchCost(t *testing.T) {
	report := Summarize([]Question{{ID: "a"}}, []Run{
		{Q: "a", Arm: "nokb", Searches: 4, RepeatReads: 1}, {Q: "a", Arm: "kb", Searches: 1},
	})
	got := map[string]float64{}
	for _, d := range report.Diffs {
		got[d.Metric] = d.Delta
	}
	if got["searches"] != -3 || got["repeat_reads"] != -1 {
		t.Fatal(got)
	}
}
