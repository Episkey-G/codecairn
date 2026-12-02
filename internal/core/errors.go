// Package core 是 codecairn 的核心：知识库工作区、配置、条目模型和正文解析。
package core

import "fmt"

// Error 是用户能看懂、能自己修的错误（找不到条目、配置写错等）。CLI 打印消息并以退出码 2 结束。
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// Errorf 构造一个 *Error。
func Errorf(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }
