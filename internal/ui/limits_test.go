package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Episkey-G/codecairn/internal/core"
)

func TestTriageLimit(t *testing.T) {
	root := kb(t)
	p := core.UserConfigPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte("lang: zh # 语言\n"), 0o644)
	before, _ := os.ReadFile(p)
	var o struct {
		Triage struct {
			USD   float64 `json:"max_usd_per_day"`
			Items int     `json:"max_items"`
		} `json:"triage"`
	}
	if w := post((&Server{Current: root}).Handler(), "/api/act/triage-limit", "", "", `{"max_usd_per_day":3}`); w.Code == 200 {
		t.Fatal("只读页面不该能改")
	}
	h := (&Server{Current: root, Token: "k"}).Handler()
	if w := post(h, "/api/act/triage-limit", "k", "", `{"max_usd_per_day":-1}`); w.Code == 200 {
		t.Fatal("负数应被拒")
	}
	if w := post(h, "/api/act/triage-limit", "k", "", `{"max_usd_per_day":3}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	after, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatalf("原来的内容和注释应原样保留：\n%s", after)
	}
	get(t, h, "/api/obs", &o)
	if o.Triage.USD != 3 || o.Triage.Items != 0 {
		t.Fatalf("%+v", o)
	}
	// 只带条数时不动花费
	if w := post(h, "/api/act/triage-limit", "k", "", `{"max_items":5}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	get(t, h, "/api/obs", &o)
	if o.Triage.USD != 3 || o.Triage.Items != 5 {
		t.Fatalf("%+v", o)
	}
}
