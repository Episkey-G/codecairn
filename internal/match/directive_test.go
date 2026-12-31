package match_test

import (
	"testing"

	"github.com/Episkey-G/codecairn/internal/match"
)

func TestDirective(t *testing.T) {
	for _, q := range []string{"已登录，继续", "提交并开 MR", "先不提交", "可以，不要过度设计。", "有没有提交到目前的mr里？", "ok, go ahead", "commit and push", "构建好了就继续部署"} {
		if !match.Directive(q) {
			t.Errorf("只是在指挥 Agent：%s", q)
		}
	}
	for _, q := range []string{"怎么部署", "测试环境的数据从哪来", "发布会影响现有服务吗", "提交后报错 502", "订单导出怎么重试", "how to deploy", "怎么建？我有权限吗"} {
		if match.Directive(q) {
			t.Errorf("在问具体的事：%s", q)
		}
	}
}
