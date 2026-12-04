package core

import (
	"strings"
	"testing"
)

func namingWS() *Workspace {
	s := DefaultSettings()
	s.Naming.Packs = map[string]PackNaming{"gateway": {Prefix: "gw", Subjects: map[string]string{"pod": "实例", "order-service": "订单服务", "api": "API"}}}
	return &Workspace{Settings: s}
}

func TestNamingProblems(t *testing.T) {
	ws := namingWS()
	ok := []string{"gw-pod", "gw-api-publish", "gw-order-service-nil-panic"}
	for _, id := range ok {
		if p := ws.NamingProblems("gateway", id); len(p) != 0 {
			t.Fatalf("%s 应合规：%v", id, p)
		}
	}
	bad := map[string]string{
		"flow-i18n":                         "前缀",
		"gw-i18n":                           "词表",
		"gw-api-flow":                       "类别",
		"gw-api-2026":                       "日期",
		"Gw-Pod":                            "小写",
		"gw-pod-" + strings.Repeat("x", 30): "超过",
	}
	for id, want := range bad {
		if p := strings.Join(ws.NamingProblems("gateway", id), "；"); !strings.Contains(p, want) {
			t.Fatalf("%s 要报 %q：%s", id, want, p)
		}
	}
	// 没开命名规范的包只查字符
	if p := ws.NamingProblems("other", "flow-i18n"); len(p) != 0 {
		t.Fatal(p)
	}
	if p := ws.NamingProblems("other", "a__b"); len(p) == 0 {
		t.Fatal("非法字符总要报")
	}
}

func TestSubject(t *testing.T) {
	ws := namingWS()
	if k, l := ws.Subject("gateway", "gw-order-service-nil-panic"); k != "order-service" || l != "订单服务" {
		t.Fatal(k, l)
	}
	if k, l := ws.Subject("gateway", "gw-pod"); k != "pod" || l != "实例" {
		t.Fatal(k, l)
	}
	if k, _ := ws.Subject("gateway", "gw-zzz-x"); k != "zzz" {
		t.Fatal(k)
	}
	if k, _ := ws.Subject("other", "flow-i18n"); k != "flow" {
		t.Fatal(k)
	}
	if g := ws.NamingGuide("gateway"); !strings.Contains(g, "前缀是 gw") || !strings.Contains(g, "pod（实例）") {
		t.Fatal(g)
	}
}
