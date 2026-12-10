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
	if r.Tools != 3 || r.KBReads != 1 || r.Code != 2 || r.Secs != 12.5 || r.Tokens != 1050 || r.Cost != 0.012 || r.Answer != "答案" || r.Err != "" {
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
