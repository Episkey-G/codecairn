// Package brand 放 codecairn 的标志文件，供 UI、README 之外的地方（比如桌面通知）使用。
// 源文件是 logo.svg；icon.png 由它导出（256px），改标志时两个一起换。
package brand

import (
	_ "embed"
	"os"
	"path/filepath"
)

//go:embed logo.svg
var LogoSVG []byte

//go:embed icon.png
var IconPNG []byte

// IconPath 把 icon.png 写到用户缓存目录（已存在且内容一致就不重写），返回路径。
// 给需要磁盘文件的外部程序用，比如 terminal-notifier。
func IconPath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "codecairn", "icon.png")
	if b, err := os.ReadFile(p); err == nil && len(b) == len(IconPNG) {
		return p, nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, IconPNG, 0o644); err != nil {
		return "", err
	}
	return p, nil
}
