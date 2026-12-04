package fresh

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Episkey-G/codecairn/internal/brand"
	"github.com/Episkey-G/codecairn/internal/core"
)

// Notify 发桌面通知；ws 非空时，点通知打开这个知识库的 codecairn ui 并跳到 view
// （inbox、entries、lint、obs）。测试里可替换。
//
// macOS 上优先用 terminal-notifier（带 codecairn 标志）：点通知会在“终端”里运行 codecairn ui（有终端，页面上可以直接处理），
// 浏览器打开对应页面。没装时退回 osascript：能看不能点（通知显示为“脚本编辑器”，点开只会打开它）。
// 其他平台打印到 stderr，不报错。
var Notify = func(title, message string, ws *core.Workspace, view string) {
	if runtime.GOOS == "darwin" {
		if tn := TerminalNotifier(); tn != "" {
			args := []string{"-title", title, "-message", message, "-group", "codecairn-" + view}
			if icon, err := brand.IconPath(); err == nil {
				args = append(args, "-contentImage", icon)
			}
			if ws != nil {
				if cmd, err := openUICommand(ws, view); err == nil {
					args = append(args, "-execute", "/usr/bin/open "+shellQuote(cmd))
				}
			}
			if exec.Command(tn, args...).Run() == nil {
				return
			}
		}
		q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
		if exec.Command("osascript", "-e", "display notification "+q(message)+" with title "+q(title)).Run() == nil {
			return
		}
	}
	fmt.Fprintf(os.Stderr, "[%s] %s\n", title, message)
}

// TerminalNotifier 找 terminal-notifier。定时任务的 PATH 很短，所以也看 Homebrew 的两个默认位置。
func TerminalNotifier() string {
	if p, err := exec.LookPath("terminal-notifier"); err == nil {
		return p
	}
	for _, p := range []string{"/opt/homebrew/bin/terminal-notifier", "/usr/local/bin/terminal-notifier"} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// openUICommand 在知识库的状态目录里写一个 .command 脚本：用 open 打开它时，“终端”会运行
// codecairn ui 并打开浏览器。用脚本而不是让通知直接跑 ui，是为了让 ui 有终端（页面才能写），
// 也不需要给通知程序“控制终端”的自动化权限。
func openUICommand(ws *core.Workspace, view string) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if v, err := filepath.EvalSymlinks(self); err == nil {
		self = v
	}
	dir := ws.StateDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := "open-ui.command"
	if view != "" {
		name = "open-ui-" + view + ".command"
	}
	script := fmt.Sprintf("#!/bin/sh\n# codecairn 通知点开时运行：打开知识库界面。可以删，下次发通知会重新生成。\nexec %s --root %s ui --view %s\n",
		shellQuote(self), shellQuote(ws.Root), shellQuote(view))
	p := filepath.Join(dir, name)
	return p, os.WriteFile(p, []byte(script), 0o755)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
