package testkit

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (int, string)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	status, body := f(r)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
}

// HTTP 拦截对固定服务地址的请求，避免测试依赖密钥、模型下载或真实网络。不能与 t.Parallel 混用。
func HTTP(t testing.TB, fn func(*http.Request) (int, string)) {
	old := http.DefaultTransport
	http.DefaultTransport = transport(fn)
	t.Cleanup(func() { http.DefaultTransport = old })
}
