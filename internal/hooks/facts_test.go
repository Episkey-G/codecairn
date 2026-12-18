package hooks_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestIndependentFactsInOneFile(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	code := filepath.Join(gw, "internal/export/limits.go")
	tk.WriteFile(t, code, "package task\nconst BatchSize = 16\nconst RetryLimit = 3\n")
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: "导出批次固定为十六"
        file: internal/export/limits.go
        fingerprint: "BatchSize = 16"
      - text: "重试三次"
        file: internal/export/limits.go
        fingerprint: "RetryLimit = 3"`, 1) + "\n> **速览**：重试三次。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	tk.WriteFile(t, code, "package task\n// moved\nconst BatchSize = 16\nconst RetryLimit = 5\n")
	hint := hooks.Preview(ws, "导出任务重跑的导出批次和重试次数", gw)
	if !strings.Contains(hint, "导出批次固定为十六") || !strings.Contains(hint, "limits.go:3") || strings.Contains(hint, "重试三次") || !strings.Contains(hint, "需核对") {
		t.Fatal(hint)
	}
	tk.WriteFile(t, code, "const BatchSize = 16\nconst BatchSize = 16\n")
	if h := hooks.Preview(ws, "导出任务重跑的导出批次", gw); strings.Contains(h, "导出批次固定为十六") {
		t.Fatal("ambiguous source", h)
	}
	if err := os.Remove(code); err != nil {
		t.Fatal(err)
	}
	if h := hooks.Preview(ws, "导出任务重跑的导出批次", gw); strings.Contains(h, "导出批次固定为十六") {
		t.Fatal("missing source", h)
	}
}

func TestDisputeUsesDeclarationAndSeparatesUnaffectedFact(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	file := filepath.Join(gw, "internal/export/limits.go")
	const src = "package job\nconst RetryLimit = 3\nconst BatchSize = 16\n"
	doc := strings.Replace(exportEntry, "internal/export/**", "internal/export/limits.go", 1) + "\n## 参数\n- `RetryLimit` = 7\n- `BatchSize` = 16\n## 有出入（待复核）\n- `RetryLimit` = 3\n"
	path := filepath.Join(root, "packs/demo/references/export.md")
	tk.WriteFile(t, path, doc)
	build := func(code string) {
		tk.WriteFile(t, file, code)
		if _, err := index.WriteRoute(st); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(key string) string { return hooks.Preview(ws, "导出任务重跑的 "+key+" 是多少", gw) }
	build(src)
	if out := ask("BatchSize"); !strings.Contains(out, "BatchSize = 16") || strings.Contains(out, "RetryLimit = 7") {
		t.Fatal("independent", out)
	}
	if out := ask("RetryLimit"); !strings.Contains(out, "RetryLimit = 3") || strings.Contains(out, "RetryLimit = 7") || !strings.Contains(out, "limits.go:2") {
		t.Fatal("resolve", out)
	}
	for _, invalid := range []string{"package job\nconst RetryLimit = 3*4\n", src + "const RetryLimit = 7\n", "package job\n// const RetryLimit = 3\n", "package job\nconst RetryLimit = 42\n"} {
		build(invalid)
		if out := ask("RetryLimit"); strings.Contains(out, "RetryLimit = 3") || strings.Contains(out, "RetryLimit = 7") || !strings.Contains(out, "待复核") {
			t.Fatal("insufficient", out)
		}
	}
	if tk.ReadFile(t, path) != doc {
		t.Fatal("rewrote Markdown")
	}
}

func TestSameSessionNoticesFactChange(t *testing.T) {
	root, gw := setup2(t, "")
	_, st := tk.Open(t, root)
	f := filepath.Join(gw, "internal/export/limits.go")
	tk.WriteFile(t, f, "package job\nconst BatchSize = 16\nconst RetryLimit = 3\n")
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出批次上限十六
        file: internal/export/limits.go
        fingerprint: "BatchSize = 16"
      - text: 客户端允许重试三次
        file: internal/export/limits.go
        fingerprint: "RetryLimit = 3"`, 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	ask := func() string {
		return hook(t, "prompt", map[string]any{"session_id": "progress", "cwd": gw, "prompt": "导出任务重跑的导出批次和重试"}, root)
	}
	if !strings.Contains(ask(), "重试三次") {
		t.Fatal("missing initial limit")
	}
	if ask() != "" {
		t.Fatal("repeated unchanged evidence")
	}
	tk.WriteFile(t, f, "package job\nconst BatchSize = 16\nconst RetryLimit = 5\n")
	h := ask()
	if !strings.Contains(h, "需核对") || !strings.Contains(h, "上限十六") || strings.Contains(h, "重试三次") {
		t.Fatal(h)
	}
	if ask() != "" {
		t.Fatal("repeated change notice")
	}
}

func TestRecoverReviewedEvidenceAndUndo(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	const claim = "归档重跑前需要复用任务游标。"
	file := filepath.Join(gw, "internal/export/job.go")
	tk.WriteFile(t, file, "package job\nfunc ResumeJob() {}\n")
	doc := exportEntry + "\n## 补充（自动核实）\n- " + claim + "（依据：`gw:internal/export/job.go`）\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, ws.Path("log.md"), "\n## [2026-12-01] triage-merge | export | agent\n\n并入："+claim+"\n\n依据：`gw:internal/export/job.go`\n\n来源候选：x.md\n")
	row := `{"id":"m1","action":"merge","target":"export","card":"x.md","claim":"original question","quotes":[{"repo":"gw","path":"internal/export/job.go","text":"func ResumeJob() {}"}]}`
	tk.WriteFile(t, ws.State("triage-log.jsonl"), row+"\n")
	rebuild := func() string {
		if _, err := index.WriteRoute(store); err != nil {
			t.Fatal(err)
		}
		return hooks.Preview(ws, "导出任务重跑时是否复用任务游标", gw)
	}
	if h := rebuild(); !strings.Contains(h, "job.go:2") || strings.Contains(h, "func ResumeJob()") {
		t.Fatal(h)
	}
	tk.WriteFile(t, ws.State("triage-log.jsonl"), row+"\n"+`{"id":"m1","action":"undo","target":"export"}`+"\n")
	if h := rebuild(); strings.Contains(h, "job.go:2") {
		t.Fatal("undone", h)
	}
}

func TestDisputeOnlyBlocksItsOwnKey(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/limits.txt"), "UploadLimit = 16\nRetryLimit = 3\n")
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: "UploadLimit = 16"
        file: internal/export/limits.txt
        fingerprint: "UploadLimit = 16"
      - text: "RetryLimit = 3"
        file: internal/export/limits.txt
        fingerprint: "RetryLimit = 3"`, 1) + "\n## 有出入（待复核）\n- RetryLimit = 7\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑 UploadLimit 和 RetryLimit", gw)
	if !strings.Contains(h, "UploadLimit = 16") || strings.Contains(h, "RetryLimit = 3") || strings.Contains(h, "RetryLimit = 7") {
		t.Fatal(h)
	}
}

func TestReindexIsNotIndependentReview(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	path := filepath.Join(root, "packs/demo/references/export.md")
	code := filepath.Join(gw, "internal/export/limits.go")
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: "后台最多三次"
        file: internal/export/limits.go
        fingerprint: "const RetryLimit ="`, 1)
	tk.WriteFile(t, path, doc)
	rebuild := func() string {
		if _, err := index.WriteRoute(st); err != nil {
			t.Fatal(err)
		}
		return hooks.Preview(ws, "导出任务重跑后台最多几次", gw)
	}
	tk.WriteFile(t, code, "package export\nconst RetryLimit = 3\n")
	if !strings.Contains(rebuild(), "后台最多三次") {
		t.Fatal("missing original fact")
	}
	tk.WriteFile(t, code, "package export\nconst RetryLimit = 4\n")
	for i := 0; i < 2; i++ {
		if h := rebuild(); strings.Contains(h, "后台最多三次") {
			t.Fatal("reindex blessed a changed line", h)
		}
	}
	tk.WriteFile(t, path, strings.Replace(strings.Replace(doc, "abc", "def", 1), "后台最多三次", "后台最多四次", 1))
	if !strings.Contains(rebuild(), "后台最多四次") {
		t.Fatal("reviewed fact did not replace old one")
	}
}

func TestReviewedFactRequiresAllItsEvidence(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	files := []string{"internal/export/job.go", "internal/export/reset.go"}
	statements := []string{"func ResumeJob() {}", "func ResetJob() {}"}
	quotes := []map[string]string{}
	for i, file := range files {
		tk.WriteFile(t, filepath.Join(gw, file), "package export\n"+statements[i]+"\n")
		quotes = append(quotes, map[string]string{"repo": "gw", "path": file, "text": statements[i]})
	}
	claim := "每批结束都重置任务游标"
	doc := exportEntry + "\n## 补充（自动核实）\n- " + claim + "（依据：`gw:" + files[0] + "`、`gw:" + files[1] + "`）\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	b, err := json.Marshal(map[string]any{"id": "x", "target": "export", "action": "merge", "new": claim, "quotes": quotes})
	if err != nil {
		t.Fatal(err)
	}
	tk.WriteFile(t, ws.State("triage-log.jsonl"), string(b)+"\n")
	build := func() {
		if _, err := index.WriteRoute(st); err != nil {
			t.Fatal(err)
		}
	}
	ask := func() string { return hooks.Preview(ws, "导出任务重跑是否重置任务游标", gw) }
	build()
	tk.WriteFile(t, filepath.Join(gw, files[1]), "// unrelated change\npackage export\n"+statements[1]+"\n")
	if h := ask(); !strings.Contains(h, "指纹定位") {
		t.Fatal("unrelated edit suppressed fact", h)
	}
	tk.WriteFile(t, filepath.Join(gw, files[1]), "package export\n// "+statements[1]+"\n")
	if h := ask(); strings.Contains(h, claim) {
		t.Fatal("commented-out dependency", h)
	}
	build()
	if h := ask(); strings.Contains(h, claim) {
		t.Fatal("reindex accepted disabled dependency", h)
	}
	tk.WriteFile(t, filepath.Join(gw, files[1]), "package export\n")
	if h := ask(); strings.Contains(h, claim) {
		t.Fatal("missing second quote", h)
	}
	build()
	if h := ask(); strings.Contains(h, claim) {
		t.Fatal("reindex revived stale quote", h)
	}
}

func TestNaturalLanguageConflictUsesOnlyExplicitTarget(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/limits.txt"), "uploadRule active\nretryRule active\n")
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: "上传完成后归档"
        file: internal/export/limits.txt
        fingerprint: "uploadRule active"
      - text: "失败后退避重试"
        file: internal/export/limits.txt
        fingerprint: "retryRule active"`, 1) + "\n## 规则\n- 上传完成后归档\n- 失败后退避重试\n\n## 有出入（待复核）\n- 失败后立即重试（2026-01-01，来自 a.md；没能判断的原因：证据不足）\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	ask := func() string {
		if _, err := index.WriteRoute(st); err != nil {
			t.Fatal(err)
		}
		return hooks.Preview(ws, "导出任务重跑，上传完成后归档吗", gw)
	}
	if h := ask(); strings.Contains(h, "上传完成后归档") {
		t.Fatal("unscoped dispute not held", h)
	}
	tk.WriteFile(t, ws.State("triage-log.jsonl"), `{"id":"d1","action":"dispute","target":"export","claim":"失败后立即重试","old":"失败后退避重试","card":"a.md"}`+"\n")
	if h := ask(); !strings.Contains(h, "上传完成后归档") || strings.Contains(h, "退避重试") || strings.Contains(h, "立即重试") {
		t.Fatal(h)
	}
}

func TestConflictingSimpleValuesAreHeldWithoutSource(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := exportEntry + "\n> **速览**：批次最多十六。\n## 批量参数\n- BatchSize = 16\n- BatchSize = 32\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑 BatchSize", gw)
	if strings.Contains(h, "批次最多十六") || strings.Contains(h, "BatchSize =") || !strings.Contains(h, "待复核") {
		t.Fatal(h)
	}
}

func TestReindexRepairsFormattedReviewWithoutAcceptingChangedTokens(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	file := filepath.Join(gw, "internal/export/job.go")
	claim := "导出任务重跑采用第二个队列"
	doc := exportEntry + "\n## 补充（自动核实）\n- " + claim + "（依据：`gw:internal/export/job.go`）\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	row := `{"id":"b","target":"export","action":"merge","new":"导出任务重跑采用第二个队列","quotes":[{"repo":"gw","path":"internal/export/job.go","text":"const jobQueue=2"}]}`
	tk.WriteFile(t, ws.State("triage-log.jsonl"), row+"\n")
	ask := func(code string) string {
		tk.WriteFile(t, file, "package job\n"+code+"\n")
		if _, err := index.WriteRoute(st); err != nil {
			t.Fatal(err)
		}
		return hooks.Preview(ws, "导出任务重跑采用什么队列", gw)
	}
	if h := ask("const jobQueue=2"); !strings.Contains(h, claim) {
		t.Fatal(h)
	}
	if h := ask("\nconst jobQueue = 2"); !strings.Contains(h, "job.go:3") || !strings.Contains(h, claim) {
		t.Fatal(h)
	}
	for _, bad := range []string{"const jobQueue = 3", "const jobQueue = 2 + 1", "// const jobQueue = 2", "const jobQueue = 2\nconst jobQueue  =  2", "const s = `\nconst jobQueue = 2\n`", "const s = `\nconst jobQueue=2\n`", "const jobQueue=2\nconst jobQueue = 2"} {
		if h := ask(bad); strings.Contains(h, claim) {
			t.Fatal(bad, h)
		}
	}
}
