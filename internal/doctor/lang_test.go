package doctor_test

import (
	"os"
	"testing"
)

// 现有断言按中文写：测试默认用中文输出，英文另有专门的测试。
func TestMain(m *testing.M) {
	os.Setenv("CODECAIRN_LANG", "zh")
	os.Exit(m.Run())
}
