// Package schedule 把每天的巡检装进系统自带的定时器：macOS 用 launchd，Linux 优先 systemd 用户定时器，没有再用 cron。
//
// 做法照 `git maintenance start`：文件名固定、重复安装直接覆盖、卸载把文件和条目删干净；
// 定时器只调用一条命令 `codecairn schedule run`，由它挨个处理用户配置里登记的知识库。
package schedule

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
)

// 支持的定时器。
const (
	Launchd = "launchd"
	Systemd = "systemd"
	Cron    = "cron"
)

// 固定的名字：重复安装覆盖同一份，卸载按名字删。
const (
	Label      = "io.github.codecairn.schedule"
	Unit       = "codecairn-schedule"
	CronBegin  = "# BEGIN CODECAIRN SCHEDULE"
	CronEnd    = "# END CODECAIRN SCHEDULE"
	DefaultAt  = "09:00"
	configName = "schedule.json"
)

// Sys 是和系统打交道的部分，测试里替换。
type Sys struct {
	GOOS string
	Home string
	// Run 执行命令；input 非空时写进标准输入。
	Run func(input string, name string, args ...string) (string, error)
	UID int
	// Path 是写进定时任务的 PATH：launchd、cron 启动的进程 PATH 很短，找不到 git 和 claude。
	Path string
	// XDG 是安装时设置了的 XDG_CONFIG_HOME、XDG_STATE_HOME：定时器启动的进程没有这些变量，会读错用户配置。
	XDG [][2]string
}

// env 是写进定时任务的环境变量。HOME 也写上：用户配置里的 ~ 要按安装者的家目录展开。
func (s *Sys) env() [][2]string {
	return append([][2]string{{"PATH", s.Path}, {"HOME", s.Home}}, s.XDG...)
}

// Default 返回真实系统。
func Default() *Sys {
	home, _ := os.UserHomeDir()
	var xdg [][2]string
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		if v := os.Getenv(k); v != "" {
			xdg = append(xdg, [2]string{k, v})
		}
	}
	return &Sys{GOOS: runtime.GOOS, Home: home, UID: os.Getuid(), Path: os.Getenv("PATH"), XDG: xdg,
		Run: func(input, name string, args ...string) (string, error) {
			cmd := exec.Command(name, args...)
			if input != "" {
				cmd.Stdin = strings.NewReader(input)
			}
			out, err := cmd.CombinedOutput()
			return string(out), err
		}}
}

// Options 是一次安装的参数。
type Options struct {
	Scheduler string // 空表示自动选
	At        string // HH:MM，本地时间
	Distill   bool
	Command   string // codecairn 的绝对路径
	Root      string // 非空时只巡检这一个知识库（--root）；空时巡检用户配置里登记的全部
	Digest    string // 周摘要时间，"fri 18:00"；空用默认，off 关闭
}

// Config 是安装时记下的参数（status 显示用，卸载时删除）。
type Config struct {
	Scheduler   string `json:"scheduler"`
	At          string `json:"at"`
	Distill     bool   `json:"distill"`
	Hourly      bool   `json:"hourly,omitempty"` // 每小时触发一次：到点做完整巡检，其余时间只处理排队的
	Command     string `json:"command"`
	Root        string `json:"root,omitempty"`
	Digest      string `json:"digest,omitempty"`
	File        string `json:"file"`
	InstalledAt string `json:"installed_at"`
}

// StateDir 是不属于任何知识库的状态目录：安装参数和定时器的输出日志。
func (s *Sys) StateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "codecairn")
	}
	return filepath.Join(s.Home, ".local", "state", "codecairn")
}

// LogPath 是定时器的标准输出和错误写到的文件。
func (s *Sys) LogPath() string { return filepath.Join(s.StateDir(), "schedule.log") }

func (s *Sys) plistPath() string {
	return filepath.Join(s.Home, "Library", "LaunchAgents", Label+".plist")
}

func (s *Sys) unitDir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "systemd", "user")
	}
	return filepath.Join(s.Home, ".config", "systemd", "user")
}

// Pick 自动选定时器：macOS 用 launchd；Linux 有 systemd 用户会话就用它，否则用 cron。
func (s *Sys) Pick() (string, error) {
	switch s.GOOS {
	case "darwin":
		return Launchd, nil
	case "linux":
		if _, err := s.Run("", "systemctl", "--user", "show-environment"); err == nil {
			return Systemd, nil
		}
		if _, err := s.Run("", "sh", "-c", "command -v crontab"); err == nil {
			return Cron, nil
		}
		return "", core.Errorf("找不到可用的定时器：没有 systemd 用户会话，也没有 crontab")
	}
	return "", core.Errorf("暂不支持 %s 上的定时任务；可以用系统自带的计划任务每天运行 `codecairn schedule run`", s.GOOS)
}

// ParseAt 解析 HH:MM。
func ParseAt(at string) (int, int, error) {
	h, m, ok := strings.Cut(at, ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, 0, core.Errorf("--time 要写成 HH:MM（24 小时制），比如 09:00")
	}
	return hh, mm, nil
}

// Argv 是定时器要执行的命令。
func Argv(o Options) []string {
	argv := []string{o.Command}
	if o.Root != "" {
		argv = append(argv, "--root", o.Root)
	}
	argv = append(argv, "schedule", "run", "--catch-up")
	if o.Distill {
		argv = append(argv, "--distill")
	}
	return argv
}

// Install 写定时器文件并启用；已有的同名任务先停掉再覆盖。返回写下的文件。
func (s *Sys) Install(o Options) (*Config, error) {
	if o.At == "" {
		o.At = DefaultAt
	}
	hh, mm, err := ParseAt(o.At)
	if err != nil {
		return nil, err
	}
	if o.Scheduler == "" {
		if o.Scheduler, err = s.Pick(); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(s.StateDir(), 0o755); err != nil {
		return nil, err
	}
	// 换了定时器（比如先装了 cron，后来有了 systemd）时，旧的那份不能留着重复跑。
	if old := s.Load(); old != nil && old.Scheduler != o.Scheduler {
		_ = s.remove(old.Scheduler)
	}
	if o.Digest == "" {
		o.Digest = DefaultDigest
	}
	wd, dh, dm, digestOn, err := ParseDigest(o.Digest)
	if err != nil {
		return nil, err
	}
	if !digestOn {
		o.Digest = "off"
	}
	argv := Argv(o)
	// 会调模型时每小时触发一次，排队的不用等到第二天；周摘要和它同一分钟时，由每小时那次发
	hourly := o.Distill
	if hourly && dm == mm {
		digestOn = false
	}
	cfg := &Config{Hourly: hourly, Digest: o.Digest, Scheduler: o.Scheduler, At: fmt.Sprintf("%02d:%02d", hh, mm), Distill: o.Distill, Command: o.Command,
		Root: o.Root, InstalledAt: time.Now().Format(time.RFC3339)}
	switch o.Scheduler {
	case Launchd:
		cfg.File = s.plistPath()
		if err := writeFile(cfg.File, s.plist(argv, hh, mm, hourly, digestOn, wd, dh, dm)); err != nil {
			return nil, err
		}
		target := fmt.Sprintf("gui/%d", s.UID)
		_, _ = s.Run("", "launchctl", "bootout", target+"/"+Label)
		if out, err := s.Run("", "launchctl", "bootstrap", target, cfg.File); err != nil {
			return nil, core.Errorf("launchctl bootstrap 失败：%s", strings.TrimSpace(out))
		}
	case Systemd:
		cfg.File = filepath.Join(s.unitDir(), Unit+".timer")
		if err := writeFile(filepath.Join(s.unitDir(), Unit+".service"), s.service(argv)); err != nil {
			return nil, err
		}
		if err := writeFile(cfg.File, timer(hh, mm, hourly, digestOn, wd, dh, dm)); err != nil {
			return nil, err
		}
		if out, err := s.Run("", "systemctl", "--user", "daemon-reload"); err != nil {
			return nil, core.Errorf("systemctl --user daemon-reload 失败：%s", strings.TrimSpace(out))
		}
		if out, err := s.Run("", "systemctl", "--user", "enable", "--now", Unit+".timer"); err != nil {
			return nil, core.Errorf("systemctl --user enable 失败：%s", strings.TrimSpace(out))
		}
	case Cron:
		cfg.File = "crontab"
		cur, err := s.crontab()
		if err != nil {
			return nil, err
		}
		var env []string
		for _, kv := range s.env() {
			env = append(env, kv[0]+"="+shq(kv[1]))
		}
		hour := strconv.Itoa(hh)
		if hourly {
			hour = "*"
		}
		line := fmt.Sprintf("%d %s * * * %s %s >> %s 2>&1", mm, hour, strings.Join(env, " "), shJoin(argv), shq(s.LogPath()))
		// @reboot：设定时间电脑关着，开机后补跑（--catch-up 判断今天跑过没有）
		boot := fmt.Sprintf("@reboot %s %s >> %s 2>&1", strings.Join(env, " "), shJoin(argv), shq(s.LogPath()))
		if digestOn { // 周摘要：同一条命令在那个时间再跑一次，--catch-up 会只发摘要
			boot += "\n" + fmt.Sprintf("%d %d * * %d %s %s >> %s 2>&1", dm, dh, int(wd), strings.Join(env, " "), shJoin(argv), shq(s.LogPath()))
		}
		line = strings.ReplaceAll(line+"\n"+boot, "%", `\%`) // cron 把 % 当换行
		next := stripRegion(cur) + CronBegin + "\n" + line + "\n" + CronEnd + "\n"
		if out, err := s.Run(next, "crontab", "-"); err != nil {
			return nil, core.Errorf("写 crontab 失败：%s", strings.TrimSpace(out))
		}
	default:
		return nil, core.Errorf("不认识的定时器 %s（可选 launchd、systemd、cron）", o.Scheduler)
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(filepath.Join(s.StateDir(), configName), append(b, '\n'), 0o644); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Load 读安装时记下的参数；没装过返回 nil。
func (s *Sys) Load() *Config {
	b, err := os.ReadFile(filepath.Join(s.StateDir(), configName))
	if err != nil {
		return nil
	}
	var c Config
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	return &c
}

// Installed 按系统里的实际情况列出装着的定时器（不只信 schedule.json：用户可能手动删过文件）。
func (s *Sys) Installed() []string {
	var out []string
	if core.IsFile(s.plistPath()) {
		out = append(out, Launchd)
	}
	if core.IsFile(filepath.Join(s.unitDir(), Unit+".timer")) || core.IsFile(filepath.Join(s.unitDir(), Unit+".service")) {
		out = append(out, Systemd)
	}
	if cur, err := s.crontab(); err == nil && strings.Contains(cur, CronBegin) {
		out = append(out, Cron)
	}
	return out
}

// Uninstall 停掉并删除所有装过的定时任务、安装参数和日志。返回删了哪些。
func (s *Sys) Uninstall() ([]string, error) {
	var done []string
	for _, k := range s.Installed() {
		if err := s.remove(k); err != nil {
			return done, err
		}
		done = append(done, k)
	}
	for _, f := range []string{configName, "schedule.log"} {
		if err := os.Remove(filepath.Join(s.StateDir(), f)); err == nil && len(done) == 0 {
			done = append(done, f)
		}
	}
	_ = os.Remove(s.StateDir()) // 空了才删得掉
	return done, nil
}

func (s *Sys) remove(kind string) error {
	switch kind {
	case Launchd:
		_, _ = s.Run("", "launchctl", "bootout", fmt.Sprintf("gui/%d/%s", s.UID, Label))
		if err := os.Remove(s.plistPath()); err != nil && !os.IsNotExist(err) {
			return err
		}
	case Systemd:
		_, _ = s.Run("", "systemctl", "--user", "disable", "--now", Unit+".timer")
		for _, f := range []string{Unit + ".timer", Unit + ".service"} {
			if err := os.Remove(filepath.Join(s.unitDir(), f)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		_, _ = s.Run("", "systemctl", "--user", "daemon-reload")
	case Cron:
		cur, err := s.crontab()
		if err != nil {
			return err
		}
		if next := stripRegion(cur); next != cur {
			if strings.TrimSpace(next) == "" { // 只剩我们的区段：整份删掉，不留空的 crontab
				_, err := s.Run("", "crontab", "-r")
				return err
			}
			if out, err := s.Run(next, "crontab", "-"); err != nil {
				return core.Errorf("写 crontab 失败：%s", strings.TrimSpace(out))
			}
		}
	}
	return nil
}

// crontab 读当前用户的 crontab；没有时返回空。
func (s *Sys) crontab() (string, error) {
	out, err := s.Run("", "crontab", "-l")
	if err != nil {
		if strings.Contains(strings.ToLower(out), "no crontab") {
			return "", nil
		}
		if _, e := s.Run("", "sh", "-c", "command -v crontab"); e != nil {
			return "", nil // 没装 cron，当作没有
		}
		return "", core.Errorf("读 crontab 失败：%s", strings.TrimSpace(out))
	}
	return out, nil
}

// stripRegion 去掉 BEGIN … END 之间（含标记）的行。
func stripRegion(text string) string {
	var keep []string
	in := false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.TrimSpace(line) == CronBegin:
			in = true
		case strings.TrimSpace(line) == CronEnd:
			in = false
		case !in:
			keep = append(keep, line)
		}
	}
	out := strings.TrimRight(strings.Join(keep, "\n"), "\n")
	if out != "" {
		out += "\n"
	}
	return out
}

func (s *Sys) plist(argv []string, hh, mm int, hourly, digest bool, wd time.Weekday, dh, dm int) string {
	dict := func(ind string, kv ...[2]int) string { // kv：键（0 Weekday，1 Hour，2 Minute）和值
		names := []string{"Weekday", "Hour", "Minute"}
		b := ind + "<dict>\n"
		for _, x := range kv {
			b += ind + "\t<key>" + names[x[0]] + "</key>\n" + ind + "\t<integer>" + strconv.Itoa(x[1]) + "</integer>\n"
		}
		return b + ind + "</dict>\n"
	}
	at := [][2]int{{1, hh}, {2, mm}}
	if hourly { // 不写 Hour：每小时的这一分钟
		at = at[1:]
	}
	cal := dict("\t", at...)
	if digest { // 周摘要的时间点：launchd 的日历可以是一组
		cal = "\t<array>\n" + dict("\t\t", at...) + dict("\t\t", [2]int{0, int(wd)}, [2]int{1, dh}, [2]int{2, dm}) + "\t</array>\n"
	}
	var args strings.Builder
	// 登录时加载的任务，launchd 会按当时的程序签名记下启动约束；codecairn 是 ad-hoc 签名，升级后对不上，
	// 下一次会在启动时被终止（OS_REASON_CODESIGNING）。让 launchd 启动 /bin/sh，再由它 exec codecairn，升级就不受影响。
	for _, a := range append([]string{"/bin/sh", "-c", `exec "$0" "$@"`}, argv...) {
		args.WriteString("\t\t<string>" + xmlEsc(a) + "</string>\n")
	}
	log := xmlEsc(s.LogPath())
	var env strings.Builder
	for _, kv := range s.env() {
		env.WriteString("\t\t<key>" + kv[0] + "</key>\n\t\t<string>" + xmlEsc(kv[1]) + "</string>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- 由 codecairn schedule install 生成；重新安装会覆盖，codecairn schedule uninstall 删除 -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + Label + `</string>
	<key>ProgramArguments</key>
	<array>
` + args.String() + `	</array>
	<key>StartCalendarInterval</key>
` + cal + `	<key>RunAtLoad</key>
	<true/>
	<key>EnvironmentVariables</key>
	<dict>
` + env.String() + `	</dict>
	<key>StandardOutPath</key>
	<string>` + log + `</string>
	<key>StandardErrorPath</key>
	<string>` + log + `</string>
	<key>ProcessType</key>
	<string>Background</string>
</dict>
</plist>
`
}

func (s *Sys) service(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = sdQuote(a)
	}
	return `# 由 codecairn schedule install 生成；重新安装会覆盖，codecairn schedule uninstall 删除
[Unit]
Description=codecairn 每日巡检

[Service]
Type=oneshot
` + sdEnv(s.env()) + `ExecStart=` + strings.Join(q, " ") + `
StandardOutput=append:` + s.LogPath() + `
StandardError=append:` + s.LogPath() + `
`
}

// timer 用 Persistent=true：电脑在设定时间关着或睡着，开机后补跑一次。launchd 的日历任务只补睡眠错过的，
// 关机错过的靠 RunAtLoad（登录时）；cron 靠 @reboot。后两种都带 --catch-up，今天跑过就不再跑。
func timer(hh, mm int, hourly, digest bool, wd time.Weekday, dh, dm int) string {
	hour := fmt.Sprintf("%02d", hh)
	if hourly {
		hour = "*"
	}
	extra := ""
	if digest {
		extra = fmt.Sprintf("OnCalendar=%s *-*-* %02d:%02d:00\n", wd.String()[:3], dh, dm)
	}
	return fmt.Sprintf(`# 由 codecairn schedule install 生成；重新安装会覆盖，codecairn schedule uninstall 删除
[Unit]
Description=codecairn 每日巡检

[Timer]
OnCalendar=*-*-* %s:%02d:00
%sPersistent=true

[Install]
WantedBy=timers.target
`, hour, mm, extra)
}

func writeFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func xmlEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func shJoin(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shq(a)
	}
	return strings.Join(q, " ")
}

func sdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s) + `"`
}

func sdEnv(env [][2]string) string {
	var b strings.Builder
	for _, kv := range env {
		b.WriteString("Environment=" + sdQuote(kv[0]+"="+kv[1]) + "\n")
	}
	return b.String()
}
