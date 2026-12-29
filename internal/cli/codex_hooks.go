package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Episkey-G/codecairn/internal/agent"
	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/i18n"
	"github.com/Episkey-G/codecairn/internal/install"
)

func installCodexHooks(env *Env) error {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, ".codex")
	}
	cmd := DefaultCommand()
	if !filepath.IsAbs(cmd) {
		return core.Errorf("%s", i18n.T("请先把 codecairn 安装到 PATH 中", "Install codecairn on PATH first"))
	}
	if !regexp.MustCompile(`^[a-zA-Z0-9_./+-]+$`).MatchString(cmd) {
		cmd = "'" + strings.ReplaceAll(cmd, "'", `'\''`) + "'"
	}
	path := filepath.Join(dir, "hooks.json")
	changed, backup, err := install.CodexHooks(path, agent.CodexHooksConfig(cmd))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if changed {
		env.out(i18n.T("已写入 ", "Updated ") + path)
	} else {
		env.out(i18n.T("已配置，无需修改 ", "Already configured in ") + path)
	}
	if backup != "" {
		env.out(i18n.T("原文件备份 ", "Backup ") + backup)
	}
	env.out(i18n.T("请在 Codex CLI 中打开 /hooks，审核并信任 codecairn 的命令后才会生效。", "Open /hooks in Codex CLI to review and trust the codecairn commands before they can run."))
	return nil
}
