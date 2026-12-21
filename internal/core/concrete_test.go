package core

import (
	"reflect"
	"testing"
)

func TestConcrete(t *testing.T) {
	got := Concrete("测试环境 https://pm-test.example.com/mcp?x=1，日志里客户端 IP 是 10.10.10.10:8080，字段 `intranet_client_ip`")
	want := []string{"https://pm-test.example.com/mcp?x=1", "10.10.10.10:8080", "intranet_client_ip"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	// URL 里的 IP 不单独算
	if got := Concrete("访问 http://10.0.0.1:9000/a"); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

func TestKeepConcrete(t *testing.T) {
	claim := "派蒙测试环境地址是 https://pm-test.example.com/mcp"
	if got := KeepConcrete("派蒙有测试环境，可以接入 MCP。", claim, ""); got != "派蒙有测试环境，可以接入 MCP（原文：`https://pm-test.example.com/mcp`）" {
		t.Fatalf("got %q", got)
	}
	if got := KeepConcrete("地址是 https://pm-test.example.com/mcp", claim, ""); got != "地址是 https://pm-test.example.com/mcp" {
		t.Fatalf("kept value should not be repeated: %q", got)
	}
	// 密钥不补回去
	if got := KeepConcrete("调用要带 token", "token 是 `AbCdEfGhIjKlMnOpQrStUvWx1234`", ""); got != "调用要带 token" {
		t.Fatalf("secret leaked: %q", got)
	}
}

func TestKeepConcreteEvidenceAddressesOnly(t *testing.T) {
	ev := "logs.go: `ip := r.Header.Get(\"X-Real-IP\")` 默认 10.10.10.10，见 `parseIP`"
	got := KeepConcrete("用户网来源地址取请求头。", "用户网来源地址取请求头", ev)
	if got != "用户网来源地址取请求头（原文：`10.10.10.10`）" {
		t.Fatalf("got %q", got)
	}
	// 反引号里的值原样保留，不去掉结尾的冒号
	if got := Concrete("错误码 `2002:` 表示超时"); len(got) != 1 || got[0] != "2002:" {
		t.Fatalf("got %q", got)
	}
}

func TestWithHistory(t *testing.T) {
	got := WithHistory("日志里的客户端 IP 是 `10.10.10.10`", "客户端 IP 看 `intranet_client_ip` 字段", "2026-12-14")
	if got != "客户端 IP 看 `intranet_client_ip` 字段（2026-12-14 前为 `10.10.10.10`）" {
		t.Fatalf("got %q", got)
	}
	if got := WithHistory("超时 `30s`", "超时 `30s`，可配置", "2026-12-14"); got != "超时 `30s`，可配置" {
		t.Fatalf("got %q", got)
	}
}
