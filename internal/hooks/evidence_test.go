package hooks_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestEvidenceUsesUniqueSourceLocationOnlyWhileCurrent(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	f := filepath.Join(gw, "internal/export/retry.go")
	const source = "package job\nfunc Check() {\n checkBatchID(order)\n}\n"
	doc := strings.Replace(exportEntry, "    verified: abc", "    verified: abc\n    claims:\n      - text: 导出任务重跑前检查批次号\n        file: internal/export/retry.go\n        fingerprint: checkBatchID(order)", 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	ask := func(q string) string { return hooks.Preview(ws, q, gw) }
	rebuild := func() {
		if _, err := index.WriteRoute(store); err != nil {
			t.Fatal(err)
		}
	}
	tk.WriteFile(t, f, source)
	rebuild()
	const ref = "internal/export/retry.go:3"
	q := "导出任务重跑前检查批次号"
	h := ask(q)
	if !strings.Contains(h, ref) || strings.Contains(h, "checkBatchID(order)") {
		t.Fatal(h)
	}
	if strings.Contains(tk.ReadFile(t, ws.State("route.json")), "checkBatchID(order)") {
		t.Fatal("raw fingerprint was persisted")
	}
	if check := ask("请检查当前源码是否仍然" + q); !strings.Contains(check, "用户要求核实") {
		t.Fatal(check)
	}
	tk.WriteFile(t, f, strings.Replace(source, "order", "other", 1))
	if h = ask(q); strings.Contains(h, ref) || !strings.Contains(h, "需核对") {
		t.Fatal(h)
	}
	tk.WriteFile(t, f, source+source)
	rebuild()
	if strings.Contains(ask(q), ref) {
		t.Fatal("duplicate fingerprint")
	}
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "external.go")
	tk.WriteFile(t, outside, source)
	if err := os.Symlink(outside, f); err != nil {
		t.Fatal(err)
	}
	rebuild()
	if strings.Contains(ask(q), ref) {
		t.Fatal("source outside repository")
	}
}

func TestEvidenceDoesNotLoseLaterSteps(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	path := filepath.Join(root, "packs/demo/references/export.md")
	doc := exportEntry + "\n## 导出任务重跑\n1. 导出任务重跑前看批次号。\n2. 运行 Retry。\n3. 检查 Done 事件。\n"
	tk.WriteFile(t, path, doc)
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑的具体步骤", gw)
	if !strings.Contains(h, "检查 Done") || !strings.Contains(h, "运行 Retry") {
		t.Fatal(h)
	}
}

func TestEvidenceLocatesDocumentedIdentifierWithoutClaim(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "internal/export/**", "internal/export/retry.go", 1) + "\n## 检查\n导出重试时定位 `CheckBatchID`。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	f := filepath.Join(gw, "internal/export/retry.go")
	const source = "package task\nfunc CheckBatchID(){}\n"
	tk.WriteFile(t, f, source)
	rebuild := func() {
		if _, err := index.WriteRoute(store); err != nil {
			t.Fatal(err)
		}
	}
	rebuild()
	ask := func() string { return hooks.Preview(ws, "导出任务重跑，CheckBatchID 在哪里", gw) }
	h := ask()
	if !strings.Contains(h, "retry.go:2") || !strings.Contains(h, "仅定位") || strings.Contains(h, "指纹定位") {
		t.Fatal(h)
	}
	tk.WriteFile(t, f, source+source)
	if strings.Contains(ask(), "retry.go:2") {
		t.Fatal("changed file")
	}
	rebuild()
	if strings.Contains(ask(), "retry.go:2") {
		t.Fatal("ambiguous identifier")
	}
}

func TestEvidenceDoesNotPresentPartialListAsComplete(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	doc := exportEntry + "\n## 导出任务重跑\n1. 导出任务重跑前看批次号。\n2. 运行 Retry。\n3. " + strings.Repeat("x", 220) + "\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑的具体步骤", gw)
	if strings.Contains(h, "步骤：1.") {
		t.Fatal("incomplete procedure", h)
	}
}

func TestSQLiteHitCarriesItsWholeProcedure(t *testing.T) {
	root, gw := setup2(t, "  bm25_min: 9999\n")
	ws, store := tk.Open(t, root)
	doc := exportEntry + "\n## 导出前提\n1. 检查 coldstartup retryqueue pendingflag。\n2. 暂停写入。\n3. 验证完成后再恢复。\n\n## 日志\n不应加载相邻小节。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "coldstartup retryqueue pendingflag", gw)
	if !strings.Contains(h, "暂停写入") || !strings.Contains(h, "验证完成后") || strings.Contains(h, "不应加载") {
		t.Fatal(h)
	}
}

func TestEvidenceRequiresVerificationAndUnchangedScope(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", "    verified: abc\n    claims:\n      - text: 导出任务重跑前检查批次号\n        file: internal/export/worker.go\n        fingerprint: batchMarker", 1)
	p := filepath.Join(root, "packs/demo/references/export.md")
	tk.WriteFile(t, filepath.Join(gw, "internal/export/worker.go"), "// batchMarker\n")
	q := "导出任务重跑前检查批次号"
	for _, status := range []string{"draft", "verified"} {
		tk.WriteFile(t, p, strings.Replace(doc, "status: verified", "status: "+status, 1))
		if _, err := index.WriteRoute(st); err != nil {
			t.Fatal(err)
		}
		if other := hooks.Preview(ws, q, t.TempDir()); strings.Contains(other, "worker.go") {
			t.Fatal(other)
		}
		hint := hooks.Preview(ws, q, gw)
		if (status == "verified") != strings.Contains(hint, "worker.go:1") {
			t.Fatal(status, hint)
		}
	}
	tk.WriteFile(t, ws.State("freshness.json"), `{"entries":{"export":{"status":"GONE"}}}`)
	if hint := hooks.Preview(ws, q, gw); strings.Contains(hint, "worker.go:1") || !strings.Contains(hint, "GONE") {
		t.Fatal(hint)
	}
}

func TestDisputedNoteOnlySuppliesNavigation(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "internal/export/**", "internal/export/retry.go", 1) + "\n> **速览**：一律重跑。\n## 任务\n导出重跑建议直接执行 `CheckBatchID`。\n## 有出入（待复核）\n该任务从不重跑。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/retry.go"), "package task\nfunc CheckBatchID(){}\n")
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑 CheckBatchID", gw)
	if !strings.Contains(h, "retry.go:2") || !strings.Contains(h, "待复核") || strings.Contains(h, "一律重跑") || strings.Contains(h, "建议直接") || strings.Contains(h, "从不重跑") {
		t.Fatal(h)
	}
}

func TestLocateChangedDefinitionWithoutReusingClaim(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出采用旧队列
        file: internal/export/job.go
        fingerprint: "func QueueBatch(id int) {"`, 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	file := filepath.Join(gw, "internal/export/job.go")
	tk.WriteFile(t, file, "package job\nfunc QueueBatch(id string) {\n dispatchWork(id)\n}\nfunc Call(){QueueBatch(\"x\")}\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑，QueueBatch 目前在哪里", gw)
	if !strings.Contains(h, "job.go:2") || !strings.Contains(h, "仅定位") || !strings.Contains(h, "需核对") || strings.Contains(h, "旧队列") {
		t.Fatal(h)
	}
}

func TestDefinitionEvidenceUsesRangesAndCalls(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "internal/export/**", "internal/export/job.go, internal/export/jobs.py, internal/export/ops.ts, internal/export/cli.rs", 1) + "\n## 执行\n导出任务重跑的入口是 `SubmitBatch`、`invoke_job`、`initBatch`、`send_batch`。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	for f, body := range map[string]string{"job.go": "package job\nfunc SubmitBatch() {\n pushTask(\"arbitrary-text\")\n secretKey()\n}\nfunc start(){ SubmitBatch() }\n", "jobs.py": "def invoke_job():\n  pass\ninvoke_job()\n", "ops.ts": "export async function initBatch() {}\ninitBatch()\n", "cli.rs": "pub fn send_batch() {}\nfn main(){send_batch()}\n"} {
		tk.WriteFile(t, filepath.Join(gw, "internal/export", f), body)
	}
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	for key, loc := range map[string]string{"SubmitBatch": "job.go:2-5", "invoke_job": "jobs.py:1", "initBatch": "ops.ts:1", "send_batch": "cli.rs:1"} {
		h := hooks.Preview(ws, "导出任务重跑 "+key+" 调用了什么函数？", gw)
		if !strings.Contains(h, loc) || strings.Contains(h, "arbitrary-text") || strings.Contains(h, "secretKey") || key == "SubmitBatch" && !strings.Contains(h, "pushTask") {
			t.Fatal(h)
		}
	}
}

func TestEvidenceFollowsQuestionWithinSession(t *testing.T) {
	root, gw := setup2(t, "")
	_, st := tk.Open(t, root)
	doc := exportEntry + "\n## 导出任务重跑\n1. 归档文件。\n2. 重试阈值默认 8，配置在 `retry.count`。\n3. 例外：冷启动的重试阈值为 2。\n4. 验证归档结果。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	ask := func(q string) string {
		return hook(t, "prompt", map[string]any{"session_id": "budget", "cwd": gw, "prompt": "导出任务重跑" + q}, root)
	}
	if h := ask("的重试阈值默认多少？"); !strings.Contains(h, "retry.count") || !strings.Contains(h, "冷启动") || strings.Contains(h, "归档文件") {
		t.Fatal(h)
	}
	if h := ask("的重试阈值默认多少？"); h != "" {
		t.Fatal(h)
	}
	if h := ask("的完整步骤"); !strings.Contains(h, "归档文件") || !strings.Contains(h, "验证归档结果") {
		t.Fatal(h)
	}
}

func TestCatalogCanSupplyMatchedProofButNotStaleKnowledge(t *testing.T) {
	root, gw := setup2(t, "  bm25_min: 9999\n")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 上传重试阈值为十八
        file: internal/export/upload.go
        fingerprint: "limit = 18"`, 1) + "\n## 上传设置\n- 重试阈值默认十八，失败后延迟一秒。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	file := filepath.Join(gw, "internal/export/upload.go")
	tk.WriteFile(t, file, "package export\nconst limit = 18\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	ask := func() string { return hooks.Preview(ws, "What is the default retry threshold?", gw) }
	if h := ask(); !strings.Contains(h, "上传重试阈值为十八") || !strings.Contains(h, "upload.go:2") || !strings.Contains(h, "知识包目录") {
		t.Fatal(h)
	}
	tk.WriteFile(t, file, "package export\nconst limit = 32\n")
	if h := ask(); strings.Contains(h, "十八") {
		t.Fatal(h)
	}
}

func TestSingleQuestionSkipsUnrelatedEvidence(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出任务批次上限为十六
        file: internal/export/job.go
        fingerprint: "const BatchSize = 16"
      - text: 导出任务归档后要通知
        file: internal/export/job.go
        fingerprint: "func NotifyAdmin()"`, 1) + "\n> **速览**：导出任务最终归档。\n\n## 参数\n- 导出任务重跑的批次上限是十六。\n- 每天报警。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/job.go"), "package job\nconst BatchSize = 16\nfunc NotifyAdmin(){}\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑的批次上限是多少", gw)
	if !strings.Contains(h, "job.go:2") || strings.Contains(h, "归档") || strings.Contains(h, "job.go:3") {
		t.Fatal(h)
	}
}

func TestCatalogDoesNotExplainAnUnrelatedSymbol(t *testing.T) {
	root, gw := setup2(t, "  bm25_min: 9999\n")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出批次控制只对后台适用
        file: internal/export/job.go
        fingerprint: "const BatchSize = 16"`, 1) + "\n## 参数\n- 后台重试阈值默认十六。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/job.go"), "package job\nconst BatchSize = 16\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	if h := hooks.Preview(ws, "OtherPipeline default retry threshold?", gw); !strings.Contains(h, "知识包目录") || strings.Contains(h, "指纹定位") {
		t.Fatal(h)
	}
}

func TestCompleteStepsTakePriorityOverLongerGuidance(t *testing.T) {
	root, gw := setup2(t, "  hint_limit: 250\n")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出任务的处理入口
        file: internal/export/run.go
        fingerprint: "func RunJobs()"`, 1) + "\n## 导出任务重跑\n1. 导出任务重跑之前复核目标目录。\n2. 重跑前备份任务记录，检查批次号。\n3. 确认原队列已清空再重新投递。\n4. 核对最终输出。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/run.go"), "package app\nfunc RunJobs(){}\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	h := hooks.Preview(ws, "导出任务重跑之前的完整步骤", gw)
	if !strings.Contains(h, "核对最终输出") || len([]rune(h)) > 250 {
		t.Fatalf("%d %s", len([]rune(h)), h)
	}
}
