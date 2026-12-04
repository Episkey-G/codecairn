// Package secrets 存模型的 API 密钥：在页面上填一次，以后 distill、bench 都能用，不用改 shell 配置。
//
// 存在哪：
//   - macOS：登录钥匙串（`security`，服务名 codecairn，账户名是环境变量名，如 DEEPSEEK_API_KEY）；
//   - Linux：有 `secret-tool`（GNOME Keyring / KWallet 的 Secret Service）就存那里；
//   - 都没有（或 CODECAIRN_SECRETS=file）：~/.config/codecairn/credentials，权限 0600，在知识库之外，不进 git。
//
// 读的时候环境变量优先：设了 DEEPSEEK_API_KEY 就用它，页面上存的只是兜底。
package secrets

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/Episkey-G/codecairn/internal/core"
)

const service = "codecairn"

var nameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)

// 密钥只允许常见字符：挡住换行、引号这类会被拼进命令或文件格式的东西
var valueRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=:\-]{8,512}$`)

// Source 说明一个密钥从哪来。
type Source string

const (
	FromEnv      Source = "env"
	FromKeychain Source = "keychain"
	FromFile     Source = "file"
	Missing      Source = ""
)

// Backend 是存储后端的名字：keychain、secret-service 或 file。
func Backend() string {
	if os.Getenv("CODECAIRN_SECRETS") == "file" {
		return "file"
	}
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("security"); err == nil {
			return "keychain"
		}
	}
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("secret-tool"); err == nil {
			return "secret-service"
		}
	}
	return "file"
}

// BackendLabel 是给人看的后端说明。
func BackendLabel() string {
	switch Backend() {
	case "keychain":
		return "macOS 钥匙串"
	case "secret-service":
		return "系统密钥环（Secret Service）"
	}
	return core.Display(FilePath()) + "（权限 0600）"
}

// FilePath 是兜底的密钥文件。
func FilePath() string {
	return filepath.Join(filepath.Dir(core.UserConfigPath()), "credentials")
}

// ValidName 检查环境变量名。
func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return core.Errorf("密钥名要是大写的环境变量名（如 DEEPSEEK_API_KEY），不是 %q", name)
	}
	return nil
}

// Lookup 取密钥：环境变量优先，再查存储。
func Lookup(name string) (string, Source) {
	if v := os.Getenv(name); v != "" {
		return v, FromEnv
	}
	if ValidName(name) != nil {
		return "", Missing
	}
	if v := stored(name); v != "" {
		if Backend() == "file" {
			return v, FromFile
		}
		return v, FromKeychain
	}
	return "", Missing
}

func stored(name string) string {
	switch Backend() {
	case "keychain":
		out, err := exec.Command("security", "find-generic-password", "-s", service, "-a", name, "-w").Output()
		if err == nil {
			return strings.TrimSpace(string(out))
		}
	case "secret-service":
		out, err := exec.Command("secret-tool", "lookup", "service", service, "account", name).Output()
		if err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	return readFile()[name] // 系统存储里没有时也看一眼文件（比如之前在没有密钥环的环境里存过）
}

// Set 存一个密钥。
func Set(name, value string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	value = strings.TrimSpace(value)
	if !valueRe.MatchString(value) {
		return core.Errorf("密钥格式不对：8–512 个字符，只能有字母、数字和 ._~+/=:-")
	}
	switch Backend() {
	case "keychain":
		// 用 security -i 从标准输入读命令：密钥不出现在进程参数里（ps 看不到）
		cmd := exec.Command("security", "-i")
		cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s %s -a %s -l %s-%s -w %s\n", service, name, service, name, value))
		if out, err := cmd.CombinedOutput(); err != nil || bytes.Contains(out, []byte("error")) {
			return core.Errorf("写钥匙串失败：%s %v", strings.TrimSpace(string(out)), err)
		}
		return nil
	case "secret-service":
		cmd := exec.Command("secret-tool", "store", "--label=codecairn "+name, "service", service, "account", name)
		cmd.Stdin = strings.NewReader(value)
		if out, err := cmd.CombinedOutput(); err != nil {
			return core.Errorf("写系统密钥环失败：%s %v", strings.TrimSpace(string(out)), err)
		}
		return nil
	}
	m := readFile()
	m[name] = value
	return writeFile(m)
}

// Delete 删掉一个存过的密钥（环境变量管不到）。
func Delete(name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	switch Backend() {
	case "keychain":
		_ = exec.Command("security", "delete-generic-password", "-s", service, "-a", name).Run()
	case "secret-service":
		_ = exec.Command("secret-tool", "clear", "service", service, "account", name).Run()
	}
	m := readFile()
	if _, ok := m[name]; ok {
		delete(m, name)
		return writeFile(m)
	}
	return nil
}

// Hint 是给页面显示的密钥尾巴（•••• 后 4 位），不回传完整密钥。
func Hint(v string) string {
	if len(v) <= 8 {
		return "••••"
	}
	return "••••" + v[len(v)-4:]
}

func readFile() map[string]string {
	m := map[string]string{}
	f, err := os.Open(FilePath())
	if err != nil {
		return m
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && nameRe.MatchString(k) {
			m[k] = v
		}
	}
	return m
}

func writeFile(m map[string]string) error {
	p := FilePath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# codecairn 的模型密钥（codecairn ui 的模型页写的）。只有你能读；不要放进知识库或 git。\n")
	for _, k := range keys {
		b.WriteString(k + "=" + m[k] + "\n")
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
