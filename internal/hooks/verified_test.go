package hooks_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestScopedEvidencePromotesOnlySupportedQueries(t *testing.T) {
	root, gw := setup2(t, "")
	ws, store := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 上传的重试阈值为六
        file: internal/export/upload.go
        fingerprint: "const attempts = 6"`, 1) + "\n## 上传\n- 上传重试阈值默认六次，在 `UploadFile` 检查。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	f := filepath.Join(gw, "internal/export/upload.go")
	tk.WriteFile(t, f, "package jobs\nconst attempts = 6\nfunc UploadFile(){}\n")
	if _, err := index.WriteRoute(store); err != nil {
		t.Fatal(err)
	}
	ask := func(q string) string { return hooks.Preview(ws, q, gw) }
	const q = "What is the default upload retry threshold?"
	if h := ask(q); !strings.Contains(h, "references/export.md") || !strings.Contains(h, "默认六次") || !strings.Contains(h, "upload.go:2") {
		t.Fatal(h)
	}
	for _, bad := range []string{"Which retry?", "What is OtherClient default upload retry threshold?", "How can I resize an image file?"} {
		if h := ask(bad); strings.Contains(h, "references/export.md") {
			t.Fatal(h)
		}
	}
	if h := hooks.Preview(ws, q, t.TempDir()); strings.Contains(h, "默认六次") {
		t.Fatal(h)
	}
	tk.WriteFile(t, f, "package jobs\nconst attempts = 10\n")
	if h := ask(q); strings.Contains(h, "默认六次") || strings.Contains(h, "references/export.md") {
		t.Fatal(h)
	}
}

func TestUniqueDocumentedFunctionRoutesByName(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "internal/export/**", "internal/export/jobs.go", 1) + "\n## Worker\n1. Start with `jobs.Get` or `SendBatch`.\n2. unrelated manual step.\n"
	file := filepath.Join(gw, "internal/export/jobs.go")
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, file, "package jobs\nfunc Get(){}\nfunc SendBatch(){}\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{"Where is jobs.Get defined?": "jobs.go:2", "Does SendBatch return an error?": "jobs.go:3", "Where is Get defined?": "", "Where is money.Get defined?": "", "How does wrong.SendBatch work?": ""} {
		h := hooks.Preview(ws, q, gw)
		if want != "" && strings.Contains(h, "unrelated manual step") {
			t.Fatal(h)
		}
		if want == "" && strings.Contains(h, "references/export.md") || want != "" && (!strings.Contains(h, "references/export.md") || !strings.Contains(h, want)) {
			t.Fatal(q, h)
		}
	}
	tk.WriteFile(t, file, "package jobs\nfunc Get(){}\nfunc NewBatch(){}\n")
	if h := hooks.Preview(ws, "Does SendBatch return an error?", gw); strings.Contains(h, "references/export.md") {
		t.Fatal(h)
	}
}

func TestVerificationReturnsWholeCheckList(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出任务重跑依赖队列
        file: internal/export/jobs.go
        fingerprint: "const JobQueue = 3"`, 1) + "\n## 怎么验证\n- 运行单元测试。\n- 导出任务重跑时核对日志。\n- 检查投递结果。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/jobs.go"), "package jobs\nconst JobQueue = 3\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	if h := hooks.Preview(ws, "怎么验证导出任务重跑的日志", gw); !strings.Contains(h, "单元测试") || !strings.Contains(h, "投递结果") {
		t.Fatal(h)
	}
}

func TestMissDoesNotPromoteExcludedExamplesOrUnknownProtocol(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 上传的重试阈值为六
        file: internal/export/upload.go
        fingerprint: "const attempts = 6"`, 1) + "\n## 上传\n- 上传重试阈值默认六次，失败时报警。\n- 测试反例：‘写个收藏夹管理器’这类无关提问不应命中。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/upload.go"), "package export\nconst attempts = 6\n")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"What is the default FTP upload retry threshold?", "写个收藏夹管理器"} {
		if h := hooks.Preview(ws, q, gw); strings.Contains(h, "references/export.md") {
			t.Fatal(h)
		}
	}
}

func TestSamplePayloadDoesNotBecomeRoutingEvidence(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := exportEntry + "\n## 测试\n- 示例：echo '{\"prompt\":\"重建付款统计图表\"}' | dispatcher\n- ‘查看订单日历’这类无关提问不可误报。\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"请帮我重建付款统计图表", "重建付款统计图表", "订单日历，明天有数据吗？"} {
		if h := hooks.Preview(ws, q, gw); strings.Contains(h, "references/export.md") {
			t.Fatal(h)
		}
	}
}

func TestCalculationIsNotProofOfLaterBranchBehavior(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出任务重跑超额就拒绝
        file: internal/export/jobs.go
        fingerprint: "quota := limit / 2"`, 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	file := filepath.Join(gw, "internal/export/jobs.go")
	tk.WriteFile(t, file, `package jobs
const AccountCap = 750
func Allow(limit,n int) bool {
 if limit<=0 {limit=AccountCap}
 logAction(n)
 quota := limit / 2
 if n > quota {
  if n == 1 {return true}
  return false
 }
 return true
}`)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	q := "导出任务重跑超额怎么办"
	if h := hooks.Preview(ws, q, gw); !strings.Contains(h, "AccountCap = 750") || !strings.Contains(h, "jobs.go:7-10") || !strings.Contains(h, "分支") || strings.Contains(h, "超额就拒绝") {
		t.Fatal(h)
	}
}

func TestLocalBranchShowsOnlyCompleteSafeOutcomes(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出任务重跑一律拒绝
        file: internal/export/jobs.go
        fingerprint: "cap := n / 2"`, 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	p := filepath.Join(gw, "internal/export/jobs.go")
	write := func(outcome string) {
		tk.WriteFile(t, p, "package jobs\nfunc Allow(n, pending int) bool {\n cap := n / 2\n if pending > cap { // never copy this comment\n  if pending == 1 { "+outcome+" }\n  return false\n }\n return true\n}\n")
	}
	write("return true")
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	ask := func() string { return hooks.Preview(ws, "导出任务重跑超出上限时是否拒绝", gw) }
	if h := ask(); !strings.Contains(h, "pending == 1") || !strings.Contains(h, "return true") || !strings.Contains(h, "return false") || strings.Contains(h, "一律拒绝") || strings.Contains(h, "never copy") || strings.Contains(h, "cap := n / 2") {
		t.Fatal(h)
	}
	ws.Settings.Route.HintLimit = 180
	if h := ask(); !strings.Contains(h, "jobs.go:4-7") || strings.Contains(h, "return false") || len([]rune(h)) > 180 {
		t.Fatal(h)
	}
	ws.Settings.Route.HintLimit = 900
	for _, bad := range []string{"return isValid(\"private string\")", "return SecretKey", "return Password != nil"} {
		write(bad)
		if h := ask(); strings.Contains(h, "return false") || strings.Contains(h, "private string") || strings.Contains(h, "SecretKey") || strings.Contains(h, "Password") || !strings.Contains(h, "直接读取") {
			t.Fatal(bad, h)
		}
	}
}

func TestMultiStepBranchKeepsRangeWithoutCopyingStatements(t *testing.T) {
	root, gw := setup2(t, "")
	ws, st := tk.Open(t, root)
	doc := strings.Replace(exportEntry, "    verified: abc", `    verified: abc
    claims:
      - text: 导出任务重跑一律拒绝
        file: internal/export/jobs.go
        fingerprint: "cap := n / 2"`, 1)
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/export.md"), doc)
	tk.WriteFile(t, filepath.Join(gw, "internal/export/jobs.go"), `package jobs
func Submit(n, pending int) {
 cap := n / 2
 if pending > cap {
  if pending == 1 { queueJob(n) }
  return
 }
}`)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	if h := hooks.Preview(ws, "导出任务重跑上限", gw); !strings.Contains(h, "jobs.go:4-7") || strings.Contains(h, "queueJob") || !strings.Contains(h, "直接读取") {
		t.Fatal(h)
	}
}
