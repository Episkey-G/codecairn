package triage_test

import (
	"os"
	"testing"
)

// 每天的花费按用户配置里登记的所有知识库合计：测试不读真实的用户配置。
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "codecairn-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
