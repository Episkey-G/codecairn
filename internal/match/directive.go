package match

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// appPrompts 是编程助手的客户端自己发的提示的开头（Codex 的“猜下一句”和内置代码审查），不是用户在问。
var appPrompts = []string{"This is an app-generated request", "Review the current code changes (staged, unstaged, and untracked files)",
	"Review the code changes against the base branch"}

// FromApp 表示这段提示是客户端自己发的。
func FromApp(text string) bool {
	for _, p := range appPrompts {
		if strings.HasPrefix(text, p) {
			return true
		}
	}
	return false
}

// directiveWords 是指挥 Agent、汇报进度时用的词。只收和业务无关的词：一句话去掉它们就不剩什么，才算没在问知识。
var directiveWords = strings.Fields(`
继续 接着 开始 准备 实现 执行 处理 规划 计划 任务 下一步 再试 重试 试 一次 一下 检查 验证 看看 修复 修改 设计 过度 推荐 按 建 查 做 改 弄
提交 推送 合并 构建 编译 打包 发布 部署 上线 发版 版本 分支 功能 测试环境 验证机 代码 mr pr tag commit push merge 开 提 打
登录 登陆 连上 内网 申请 完成 搞定 好了 好 行 可以 没问题 没有问题 对 嗯 是的 确认 同意 谢谢 辛苦
已经 已 都 全 全部 先 再 就 不要 不用 不 别 没 有没有 有 也 还 吧 了 的 呢 吗 啊 呀 到 在 里 把 和 并且 并 跟 给 你 我 我们 这个 这 那 那个 现在 目前 当前 今天 今晚 明天 刚才
怎么样 进度 怎么一直 一直 卡住 卡 着 上 请 帮我 帮 然后 如果 的话
continue go ahead ok okay yes no please start proceed retry again try it the and then now done looks good thanks commit it all`)

var directiveRe = func() *regexp.Regexp {
	ws := append([]string{}, directiveWords...)
	sort.SliceStable(ws, func(i, j int) bool { return len(ws[i]) > len(ws[j]) }) // 长词在前
	for i, w := range ws {
		if w[0] < 0x80 {
			w = `\b` + w + `\b`
		}
		ws[i] = w
	}
	return regexp.MustCompile(strings.Join(ws, "|"))
}()

// Directive 表示这句话只是在指挥 Agent 或汇报进度（“已登录，继续”“提交并开 MR”），没有提到任何具体的东西。
func Directive(text string) bool {
	for _, r := range directiveRe.ReplaceAllString(strings.ToLower(text), " ") {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
