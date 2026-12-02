// codecairn：给 AI 编码 Agent 用的、锚定在代码上并经过核实的工程知识。
package main

import (
	"os"

	"github.com/Episkey-G/codecairn/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
