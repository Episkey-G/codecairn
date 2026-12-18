package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestFactReportAndSearch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	u, root := setup(t, "")
	file := filepath.Join(root, "packs/demo/references/e.md")
	doc := `---
title: Worker configuration
type: ref
kind: fact
status: verified
anchors:
  - repo: svc
    paths: [app/config.json]
    verified: abc
---
## Options
- RetryLimit = 7
- UploadSize = 32
- SecretToken = 11111
## 有出入（待复核）
- RetryLimit = 3
`
	tk.WriteFile(t, file, doc)
	src := filepath.Join(u.Local, "app/config.json")
	tk.WriteFile(t, src, "{\n\"RetryLimit\":3,\n\"UploadSize\":32,\n\"SecretToken\":11111\n}")
	call := func(args ...string) result {
		return run(u.Local, false, append([]string{"--root", root, "memory"}, args...)...)
	}
	x := call("facts", "e", "--json")
	if x.code != 0 || !json.Valid([]byte(x.out)) || !strings.Contains(x.out, "RESOLVED") || !strings.Contains(x.out, "SUPPORTED") || !strings.Contains(x.out, "line_hash") || strings.Contains(x.out, "SecretToken") {
		t.Fatal(x)
	}
	if x = call("search", "RetryLimit"); x.code != 0 || strings.Contains(x.out, "RetryLimit = 7") || !strings.Contains(x.out, "RetryLimit = 3") {
		t.Fatal(x)
	}
	if x = run(t.TempDir(), false, "--root", root, "memory", "facts", "e"); x.code == 0 {
		t.Fatal("cross-project", x)
	}
	tk.WriteFile(t, src, "{\"RetryLimit\":9,\"UploadSize\":32}")
	if x = call("facts", "e"); !strings.Contains(x.out, "CHANGED") {
		t.Fatal(x)
	}
	if tk.ReadFile(t, file) != doc {
		t.Fatal("modified shared source")
	}
}

func TestFactReportDistinguishesSymbolsFromFacts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	u, root := setup(t, "")
	doc := "---\ntitle: Queue\ntype: ref\nkind: fact\nstatus: verified\nanchors:\n  - repo: svc\n    paths: [app/job.py]\n    verified: abc\n---\n## Usage\nCall `run_job` with an id.\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/e.md"), doc)
	path := filepath.Join(u.Local, "app/job.py")
	tk.WriteFile(t, path, "def run_job(job_id):\n    pass\n")
	report := func() string { return run(u.Local, false, "--root", root, "memory", "facts", "e", "--json").out }
	if x := report(); !strings.Contains(x, "LOCATED") || strings.Contains(x, "SUPPORTED") || !strings.Contains(x, "line_hash") {
		t.Fatal(x)
	}
	tk.WriteFile(t, path, "def run_job(job_id,mode):\n    pass\n")
	if x := report(); !strings.Contains(x, "CHANGED") {
		t.Fatal(x)
	}
}

func TestIndexRepairsRenamedProof(t *testing.T) {
	u, root := setup(t, "")
	tk.Sh(t, u.Local, "git", "checkout", "-q", u.Head())
	p := filepath.Join(root, "packs/demo/references/e.md")
	doc := strings.Replace(tk.ReadFile(t, p), "title:", "status: verified\ntitle:", 1)
	tk.WriteFile(t, p, doc)
	indexFacts := func() string {
		if x := run(u.Local, false, "--root", root, "index"); x.code != 0 {
			t.Fatal(x)
		}
		return run(u.Local, false, "--root", root, "memory", "facts", "e").out
	}
	tk.Sh(t, u.Local, "git", "mv", "app/handler.go", "app/verify.go")
	tk.Sh(t, u.Local, "git", "-c", "user.email=test@example.org", "-c", "user.name=test", "commit", "-qm", "move")
	if s := indexFacts(); !strings.Contains(s, "SUPPORTED") || !strings.Contains(s, "app/verify.go:3") || !strings.Contains(s, "app/handler.go") {
		t.Fatal(s)
	}
	tk.WriteFile(t, filepath.Join(u.Local, "app/handler.go"), handler)
	if s := run(u.Local, false, "--root", root, "memory", "facts", "e").out; !strings.Contains(s, "CHANGED") {
		t.Fatal("restored original path must invalidate the move", s)
	}
	if err := os.Remove(filepath.Join(u.Local, "app/handler.go")); err != nil {
		t.Fatal(err)
	}
	tk.WriteFile(t, filepath.Join(u.Local, "app/verify.go"), strings.Replace(handler, "error {", "error { // revised", 1))
	if s := indexFacts(); !strings.Contains(s, "CHANGED") {
		t.Fatal(s)
	}
	if tk.ReadFile(t, p) != doc {
		t.Fatal("edited knowledge")
	}
}

func TestYAMLEvidenceIsLiteralAndUnique(t *testing.T) {
	u, root := setup(t, "")
	doc := "---\ntitle: Worker\nstatus: verified\nanchors:\n  - repo: svc\n    paths: [app/job.yml]\n    verified: abc\n---\n## Limits\n- retry_limit = 9\n## 有出入（待复核）\n- retry_limit = 4\n"
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/e.md"), doc)
	read := func(body string) string {
		tk.WriteFile(t, filepath.Join(u.Local, "app/job.yml"), body)
		if x := run(u.Local, false, "--root", root, "index"); x.code != 0 {
			t.Fatal(x)
		}
		return run(u.Local, false, "--root", root, "memory", "facts", "e").out
	}
	if h := read("worker: 1\nretry_limit: 4\n"); !strings.Contains(h, "RESOLVED") || !strings.Contains(h, "job.yml:2") {
		t.Fatal(h)
	}
	for _, s := range []string{"retry_limit: '4'", "retry_limit: 4\nretry_limit: 9", "retry_limit: 4\n---\nretry_limit: 9", "retry_limit: &x 4", "other:\n  retry_limit: 4", "retry_limit: 4\n<<: {retry_limit: 9}"} {
		if h := read(s); strings.Contains(h, "RESOLVED") {
			t.Fatal(s, h)
		}
	}
}

func TestIndexSuggestsAndReviewsAgainstCommittedCode(t *testing.T) {
	u, root := setup(t, "")
	tk.Sh(t, u.Local, "git", "checkout", "-q", u.Head())
	p := filepath.Join(root, "packs/demo/references/e.md")
	doc := "---\ntitle: Worker\nstatus: verified\nanchors:\n  - repo: svc\n    paths: [app/worker.go]\n    verified: " + u.Head() + "\n---\n## Limits\n- RetryCount = 3\n"
	tk.WriteFile(t, p, doc)
	file := filepath.Join(u.Local, "app/worker.go")
	tk.WriteFile(t, file, "package app\nconst RetryCount = 7\n")
	call := func(args ...string) result { return run(u.Local, false, append([]string{"--root", root}, args...)...) }
	if x := call("index"); x.code != 0 {
		t.Fatal(x)
	}
	show := func() string {
		x := call("memory", "repairs", "e", "--json")
		if x.code != 0 || !json.Valid([]byte(x.out)) {
			t.Fatal(x)
		}
		return x.out
	}
	if h := show(); !strings.Contains(h, "RetryCount = 7") || !strings.Contains(h, "REVIEW") || strings.Contains(h, "CONFIRMED") {
		t.Fatal(h)
	}
	tk.Sh(t, u.Local, "git", "add", "app/worker.go")
	tk.Sh(t, u.Local, "git", "-c", "user.email=test@example.org", "-c", "user.name=test", "commit", "-qm", "new limit")
	if x := call("index"); x.code != 0 || !strings.Contains(x.out, "repairs") {
		t.Fatal(x)
	}
	if h := show(); !strings.Contains(h, "CONFIRMED") || !strings.Contains(h, "RetryCount = 3") || !strings.Contains(h, "RetryCount = 7") || !strings.Contains(h, "app/worker.go") {
		t.Fatal(h)
	}
	tk.WriteFile(t, file, "package app\nconst RetryCount = 9\n")
	if h := show(); strings.Contains(h, "CONFIRMED") || strings.Contains(h, "RetryCount = 7") {
		t.Fatal(h)
	}
	if tk.ReadFile(t, p) != doc {
		t.Fatal("edited Markdown")
	}
	if x := run(t.TempDir(), false, "--root", root, "memory", "repairs", "e"); x.code == 0 {
		t.Fatal("other project", x)
	}
}

func TestReviewLocatesTheBrokenReferenceWithoutEndorsingProse(t *testing.T) {
	u, root := setup(t, "")
	tk.Sh(t, u.Local, "git", "checkout", "-q", u.Head())
	p := filepath.Join(root, "packs/demo/references/e.md")
	doc := "---\ntitle: Handler\nstatus: verified\nanchors:\n  - repo: svc\n    paths: [app/handler.go]\n    verified: " + u.Head() + "\n---\n## 补充（自动核实）\n- 旧行为仍然适用（依据：`svc:app/other.go`、`svc:app/handler.go`）\n"
	tk.WriteFile(t, p, doc)
	tk.WriteFile(t, filepath.Join(u.Local, "app/other.go"), "package app\nfunc Other() {}\n")
	tk.WriteFile(t, filepath.Join(root, ".state/triage-log.jsonl"), `{"id":"r","target":"e","action":"merge","new":"旧行为仍然适用","quotes":[{"repo":"svc","path":"app/other.go","text":"func Other() {}"},{"repo":"svc","path":"app/handler.go","text":"func VerifySignature(id int) error {"}]}`+"\n")
	call := func() string { return run(u.Local, false, "--root", root, "memory", "repairs", "e", "--json").out }
	if x := run(u.Local, false, "--root", root, "index"); x.code != 0 {
		t.Fatal(x)
	}
	h := call()
	if !strings.Contains(h, "LOCATION_ONLY") || !strings.Contains(h, "app/handler.go") || !strings.Contains(h, "line_hash") || !strings.Contains(h, "VerifySignature") || strings.Contains(h, "CONFIRMED") {
		t.Fatal(h)
	}
	tk.WriteFile(t, filepath.Join(u.Local, "app/handler.go"), handler+"\nfunc VerifySignature(id int) {}\n")
	if h := call(); strings.Contains(h, "LOCATION_ONLY") || strings.Contains(h, "CONFIRMED") {
		t.Fatal(h)
	}
	if tk.ReadFile(t, p) != doc {
		t.Fatal("edited Markdown")
	}
}

func TestRepairOfExplicitClaimRejectsUnrelatedEvidence(t *testing.T) {
	u, root := setup(t, "")
	tk.Sh(t, u.Local, "git", "checkout", "-q", u.Head())
	doc := "---\ntitle: Dispatch\nstatus: verified\nanchors:\n  - repo: svc\n    paths: [app/job.yml]\n    verified: " + u.Head() + `
    claims:
      - text: RetryLimit = 3
        file: app/job.yml
        fingerprint: "RetryLimit: 3"
      - text: QueueSize = 4
        file: app/job.yml
        fingerprint: "Unrelated: 4"
---
Manual reference.
`
	tk.WriteFile(t, filepath.Join(root, "packs/demo/references/e.md"), doc)
	tk.WriteFile(t, filepath.Join(u.Local, "app/job.yml"), "RetryLimit: 6\nQueueSize: 11\n")
	tk.Sh(t, u.Local, "git", "add", "app/job.yml")
	tk.Sh(t, u.Local, "git", "-c", "user.email=test@example.org", "-c", "user.name=test", "commit", "-qm", "YAML settings")
	if x := run(u.Local, false, "--root", root, "index"); x.code != 0 {
		t.Fatal(x)
	}
	h := run(u.Local, false, "--root", root, "memory", "repairs", "--json").out
	if strings.Count(h, "CONFIRMED") != 1 || !strings.Contains(h, "RetryLimit = 6") || strings.Contains(h, "QueueSize = 11") {
		t.Fatal(h)
	}
}

func TestRecheckChangedCallByTwoStableIdentifiers(t *testing.T) {
	u, root := setup(t, "")
	tk.Sh(t, u.Local, "git", "checkout", "-q", u.Head())
	p := filepath.Join(root, "packs/demo/references/e.md")
	doc := strings.Replace(tk.ReadFile(t, p), "title:", "status: verified\ntitle:", 1)
	doc = strings.Replace(doc, "func VerifySignature(req Request) error", "client.PushBatch(batchIndex, 9)", 1)
	tk.WriteFile(t, p, doc)
	file := filepath.Join(u.Local, "app/handler.go")
	src := "package app\nfunc send(){\n client.PushBatch(batchIndex, 6)\n}\n"
	tk.WriteFile(t, file, src)
	tk.Sh(t, u.Local, "git", "-c", "user.email=test@example.org", "-c", "user.name=test", "commit", "-qam", "adjust batch")
	call := func() string { return run(u.Local, false, "--root", root, "memory", "repairs", "e", "--json").out }
	if h := call(); !strings.Contains(h, "LOCATION_ONLY") || !strings.Contains(h, "line_hash") || strings.Contains(h, "client.PushBatch(") {
		t.Fatal(h)
	}
	tk.WriteFile(t, file, src+"func again(){client.PushBatch(batchIndex, 6)}\n")
	if h := call(); strings.Contains(h, "line_hash") || strings.Contains(h, "LOCATION_ONLY") {
		t.Fatal(h)
	}
}

func TestDailySettingsVisibleInFactsAndExpireOnLocalEdit(t *testing.T) {
	u, root := setup(t, "")
	p := filepath.Join(root, "packs/demo/references/e.md")
	doc := strings.Replace(tk.ReadFile(t, p), "title:", "status: verified\ntitle:", 1)
	tk.WriteFile(t, p, doc)
	next := u.Push("app/handler.go", handler+"\nconst TrialDays = 14\nconst ApiToken = 8888\n", "new policy")
	tk.Sh(t, u.Local, "git", "checkout", "-q", next)
	call := func(args ...string) string {
		x := run(u.Local, false, append([]string{"--root", root}, args...)...)
		if x.code != 0 {
			t.Fatal(x)
		}
		return x.out
	}
	call("index")
	call("check", "--all", "--no-fetch")
	h := call("memory", "facts", "e")
	if !strings.Contains(h, "DISCOVERED") || !strings.Contains(h, "TrialDays = 14") || !strings.Contains(h, next) || strings.Contains(h, "8888") {
		t.Fatal(h)
	}
	tk.WriteFile(t, filepath.Join(u.Local, "app/handler.go"), handler)
	if h := call("memory", "facts", "e"); strings.Contains(h, "TrialDays = 14") {
		t.Fatal(h)
	}
}
