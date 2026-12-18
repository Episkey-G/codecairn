package hooks_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/hooks"
	"github.com/Episkey-G/codecairn/internal/index"
	tk "github.com/Episkey-G/codecairn/internal/testkit"
)

func TestCheckLearnsNewSettingsAndCorrectsExactLookups(t *testing.T) {
	u := tk.NewUpstream(t)
	old := u.Push("app/limits.yml", "retry_limit: 3\n", "initial settings")
	doc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(exportEntry, "gw", "svc"), "internal/export/**", "app/limits.yml"), "abc", old) + "\n## 限额\n- retry_limit = 3\n"
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local}, map[tk.PackKey]string{{Pack: "demo", ID: "export"}: doc}, noSteer)
	ws, st := tk.Open(t, root)
	tk.Sh(t, u.Local, "git", "checkout", "-q", old)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	ask := func(q string) string { return hooks.Preview(ws, q, u.Local) }
	next := u.Push("app/limits.yml", "retry_limit: 8\nfree_trial_days: 21\nsecret_key: 3456\n", "update plan")
	check := func() {
		if _, _, err := fresh.CheckAll(ws, st, false, false, "test"); err != nil {
			t.Fatal(err)
		}
	}
	check()
	if h := ask("free_trial_days 是多少"); strings.Contains(h, "= 21") {
		t.Fatal("different checkout", h)
	}
	tk.Sh(t, u.Local, "git", "checkout", "-q", next)
	check()
	if h := ask("free_trial_days 是多少"); !strings.Contains(h, "free_trial_days = 21") || !strings.Contains(h, "limits.yml:2") || !strings.Contains(h, next) || strings.Contains(h, "codecairn stamp") || !strings.Contains(h, "静态") {
		t.Fatal(h)
	}
	if h := ask("导出任务重跑 retry_limit 是多少"); !strings.Contains(h, "retry_limit = 8") || strings.Contains(h, "retry_limit = 3") {
		t.Fatal(h)
	}
	if h := ask("secret_key 是多少"); strings.Contains(h, "3456") {
		t.Fatal("secret", h)
	}
	for _, cwd := range []string{t.TempDir(), ""} {
		if h := hooks.Preview(ws, "free_trial_days 是多少", cwd); strings.Contains(h, "= 21") {
			t.Fatal("scope", h)
		}
	}
	tk.WriteFile(t, filepath.Join(u.Local, "app/limits.yml"), "free_trial_days: 1\n")
	if h := ask("free_trial_days 是多少"); strings.Contains(h, "= 21") {
		t.Fatal("changed checkout", h)
	}
	if tk.ReadFile(t, filepath.Join(root, "packs/demo/references/export.md")) != doc {
		t.Fatal("edited the shared document")
	}
}

func TestDailySettingsRespectSessionAndPrivateKeys(t *testing.T) {
	u := tk.NewUpstream(t)
	initial := u.Push("app/options.json", "{}", "initial settings")
	doc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(exportEntry, "gw", "svc"), "internal/export/**", "app/options.json"), "abc", initial)
	doc = strings.Replace(doc, "anchors:", "audit_ignore: [test_enabled]\nanchors:", 1)
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local}, map[tk.PackKey]string{{Pack: "demo", ID: "export"}: doc}, noSteer)
	ws, st := tk.Open(t, root)
	next := u.Push("app/options.json", `{"trial_days":14,"trial_enabled":true,"test_enabled":false,"login_pin":123456}`, "plan")
	tk.Sh(t, u.Local, "git", "checkout", "-q", next)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fresh.CheckAll(ws, st, false, false, "test"); err != nil {
		t.Fatal(err)
	}
	ask := func(k string) string {
		return hook(t, "prompt", map[string]any{"session_id": "trial", "cwd": u.Local, "prompt": k + " 设置值是多少"}, root)
	}
	if !strings.Contains(ask("trial_days"), "trial_days = 14") || !strings.Contains(ask("trial_enabled"), "trial_enabled = true") {
		t.Fatal("different keys from a single line were suppressed")
	}
	if h := ask("trial_enabled"); strings.Contains(h, "trial_enabled = true") {
		t.Fatal("duplicate", h)
	}
	if h := tk.ReadFile(t, ws.State("freshness.json")); strings.Contains(h, "123456") || strings.Contains(h, "test_enabled") {
		t.Fatal("private or ignored declaration")
	}
}

func TestDailyRulesRequireTheWholeVerifiedGoPredicate(t *testing.T) {
	u := tk.NewUpstream(t)
	initial := u.Push("app/rules.go", "package app\nfunc CanRefund(days int, paid bool) bool { return paid && days < 3 }\n", "initial")
	doc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(exportEntry, "gw", "svc"), "internal/export/**", "app/rules.go"), "abc", initial)
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local}, map[tk.PackKey]string{{Pack: "demo", ID: "export"}: doc}, noSteer)
	ws, st := tk.Open(t, root)
	next := u.Push("app/rules.go", `package app
func CanRefund(days int, paid bool) bool { return paid && days <= 7 }
func CanTrial(used int, blocked bool) bool { return !blocked && used == 0 }
func CanOrder(q int) bool { return q < upperLimit }
func CanEdit(secretKey int) bool { return secretKey > 0 }
func CheckRole(flag bool) bool { return lookup(flag) }
func CanJoin(n int) bool { if n==0 { return false }; return n<9 }
`, "change refund rule and add eligibility")
	tk.Sh(t, u.Local, "git", "checkout", "-q", next)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fresh.CheckAll(ws, st, false, false, "test"); err != nil {
		t.Fatal(err)
	}
	ask := func(q string) string { return hooks.Preview(ws, q, u.Local) }
	if h := ask("CanRefund 什么时候允许退款？"); !strings.Contains(h, "paid && days <= 7") || !strings.Contains(h, "rules.go:2") || !strings.Contains(h, next) || strings.Contains(h, "days < 3") {
		t.Fatal(h)
	}
	if h := ask("CanTrial 的条件是什么？"); !strings.Contains(h, "!blocked && used == 0") {
		t.Fatal(h)
	}
	for _, s := range []string{"upperLimit", "secretKey", "lookup(flag)", "n < 9"} {
		if strings.Contains(tk.ReadFile(t, ws.State("freshness.json")), s) {
			t.Fatal(s)
		}
	}
	if h := ask("CanTrialOther 怎么用"); strings.Contains(h, "used == 0") {
		t.Fatal("partial match", h)
	}
	tk.WriteFile(t, filepath.Join(u.Local, "app/rules.go"), "package app\n")
	if h := ask("CanRefund 什么时候允许退款？"); strings.Contains(h, "days <= 7") {
		t.Fatal("stale", h)
	}
}

func TestChangedRuleInNamedClauseAnswersOrdinaryQuestion(t *testing.T) {
	u := tk.NewUpstream(t)
	old := u.Push("app/policy.go", "package app\nfunc EligibleForCredit(n int) bool { return n > 9 }\n", "old rule")
	doc := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(exportEntry, "gw", "svc"), "internal/export/**", "app/policy.go"), "abc", old) + "\n## 补偿\n- 导出任务重跑的补偿资格由 `EligibleForCredit` 判断，原先超过九次才有资格。\n"
	root := tk.MakeKB(t, filepath.Join(t.TempDir(), "kb"), map[string]string{"svc": u.Local}, map[tk.PackKey]string{{Pack: "demo", ID: "export"}: doc}, noSteer)
	ws, st := tk.Open(t, root)
	next := u.Push("app/policy.go", "package app\nfunc EligibleForCredit(n int) bool { return n >= 4 }\n", "reduce threshold")
	tk.Sh(t, u.Local, "git", "checkout", "-q", next)
	if _, err := index.WriteRoute(st); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fresh.CheckAll(ws, st, false, false, "test"); err != nil {
		t.Fatal(err)
	}
	if h := hooks.Preview(ws, "导出任务重跑四次，有补偿资格吗？", u.Local); !strings.Contains(h, "n >= 4") || strings.Contains(h, "超过九次") {
		t.Fatal(h)
	}
	if h := hooks.Preview(ws, "导出任务重跑的 OtherPolicy 补偿资格怎么定？", u.Local); strings.Contains(h, "n >= 4") {
		t.Fatal(h)
	}
}
