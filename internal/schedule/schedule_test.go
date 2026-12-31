package schedule

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/testkit"
)

// fake 模拟系统命令：记录调用，crontab 存在内存里。
type fake struct {
	calls    []string
	cron     string
	hasCron  bool
	systemd  bool
	failBoot bool
}

func (f *fake) sys(t *testing.T, goos string) *Sys {
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	return &Sys{GOOS: goos, Home: home, UID: 501, Path: "/usr/bin:/bin:/opt/homebrew/bin", XDG: [][2]string{{"XDG_CONFIG_HOME", "/cfg dir"}},
		Run: func(input, name string, args ...string) (string, error) {
			call := name + " " + strings.Join(args, " ")
			f.calls = append(f.calls, call)
			switch {
			case call == "systemctl --user show-environment":
				if f.systemd {
					return "", nil
				}
				return "Failed to connect to bus", errors.New("exit 1")
			case call == "sh -c command -v crontab":
				if f.hasCron {
					return "/usr/bin/crontab", nil
				}
				return "", errors.New("exit 1")
			case call == "crontab -l":
				if f.cron == "" {
					return "no crontab for user", errors.New("exit 1")
				}
				return f.cron, nil
			case call == "crontab -":
				f.cron = input
				return "", nil
			case call == "crontab -r":
				f.cron = ""
				return "", nil
			case strings.HasPrefix(call, "launchctl bootstrap") && f.failBoot:
				return "Bootstrap failed: 5: Input/output error", errors.New("exit 5")
			}
			return "", nil
		}}
}

func opts(scheduler string) Options {
	return Options{Scheduler: scheduler, At: "08:30", Command: "/home/u/.local/bin/codecairn"}
}

func TestPick(t *testing.T) {
	f := &fake{}
	if k, _ := f.sys(t, "darwin").Pick(); k != Launchd {
		t.Fatal(k)
	}
	f.systemd = true
	if k, _ := f.sys(t, "linux").Pick(); k != Systemd {
		t.Fatal(k)
	}
	f.systemd, f.hasCron = false, true
	if k, _ := f.sys(t, "linux").Pick(); k != Cron {
		t.Fatal(k)
	}
	f.hasCron = false
	if _, err := f.sys(t, "linux").Pick(); err == nil {
		t.Fatal("没有定时器时要报错")
	}
	if _, err := f.sys(t, "windows").Pick(); err == nil {
		t.Fatal("windows 暂不支持")
	}
}

func TestParseAt(t *testing.T) {
	for _, bad := range []string{"9", "24:00", "09:60", "ab:cd", ""} {
		if _, _, err := ParseAt(bad); err == nil {
			t.Errorf("%q 应该报错", bad)
		}
	}
	if h, m, err := ParseAt("7:05"); err != nil || h != 7 || m != 5 {
		t.Fatal(h, m, err)
	}
}

func TestLaunchdInstallUninstall(t *testing.T) {
	f := &fake{}
	s := f.sys(t, "darwin")
	o := opts(Launchd)
	o.Distill = true
	cfg, err := s.Install(o)
	if err != nil {
		t.Fatal(err)
	}
	plist := testkit.ReadFile(t, cfg.File)
	for _, want := range []string{
		"<string>" + Label + "</string>",
		"<array>\n\t\t<string>/bin/sh</string>\n\t\t<string>-c</string>\n\t\t<string>exec &quot;$0&quot; &quot;$@&quot;</string>\n\t\t<string>/home/u/.local/bin/codecairn</string>\n\t\t<string>schedule</string>\n\t\t<string>run</string>\n\t\t<string>--catch-up</string>\n\t\t<string>--distill</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<array>\n\t\t<dict>\n\t\t\t<key>Minute</key>\n\t\t\t<integer>30</integer>\n\t\t</dict>",             // 开了 --distill：每小时
		"<key>Weekday</key>\n\t\t\t<integer>5</integer>\n\t\t\t<key>Hour</key>\n\t\t\t<integer>18</integer>", // 周摘要
		"<key>PATH</key>\n\t\t<string>/usr/bin:/bin:/opt/homebrew/bin</string>",
		"<key>XDG_CONFIG_HOME</key>\n\t\t<string>/cfg dir</string>", s.LogPath(),
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist 缺少 %q：\n%s", want, plist)
		}
	}
	if cfg.File != filepath.Join(s.Home, "Library/LaunchAgents", Label+".plist") {
		t.Fatal(cfg.File)
	}
	joined := strings.Join(f.calls, "\n")
	if !strings.Contains(joined, "launchctl bootout gui/501/"+Label) || !strings.Contains(joined, "launchctl bootstrap gui/501 "+cfg.File) {
		t.Fatal(joined)
	}
	if got := s.Load(); got == nil || got.At != "08:30" || !got.Distill {
		t.Fatalf("%+v", got)
	}
	if k := s.Installed(); len(k) != 1 || k[0] != Launchd {
		t.Fatal(k)
	}

	// 重复安装覆盖，不叠加
	o.Distill = false
	if _, err := s.Install(o); err != nil {
		t.Fatal(err)
	}
	if p := testkit.ReadFile(t, cfg.File); strings.Contains(p, "--distill") || !strings.Contains(p, "<key>Hour</key>\n\t\t\t<integer>8</integer>") {
		t.Fatal("重新安装要覆盖旧参数，不调模型时每天一次")
	}

	done, err := s.Uninstall()
	if err != nil || len(done) != 1 {
		t.Fatal(done, err)
	}
	if core.IsFile(cfg.File) || core.IsDir(s.StateDir()) || s.Load() != nil {
		t.Fatal("卸载后不该留下 plist、安装记录或状态目录")
	}
}

func TestLaunchdBootstrapFailure(t *testing.T) {
	f := &fake{failBoot: true}
	_, err := f.sys(t, "darwin").Install(opts(Launchd))
	if err == nil || !strings.Contains(err.Error(), "Input/output error") {
		t.Fatal(err)
	}
}

func TestSystemdInstallUninstall(t *testing.T) {
	f := &fake{systemd: true}
	s := f.sys(t, "linux")
	o := opts("")
	o.Root = "/data/kb with space"
	cfg, err := s.Install(o)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Scheduler != Systemd {
		t.Fatal(cfg.Scheduler)
	}
	svc := testkit.ReadFile(t, filepath.Join(s.Home, ".config/systemd/user", Unit+".service"))
	if !strings.Contains(svc, `Environment="XDG_CONFIG_HOME=/cfg dir"`) {
		t.Fatal(svc)
	}
	if !strings.Contains(svc, `ExecStart="/home/u/.local/bin/codecairn" "--root" "/data/kb with space" "schedule" "run" "--catch-up"`) {
		t.Fatal(svc)
	}
	tm := testkit.ReadFile(t, cfg.File)
	if !strings.Contains(tm, "OnCalendar=*-*-* 08:30:00") || !strings.Contains(tm, "Persistent=true") {
		t.Fatal(tm)
	}
	if !strings.Contains(strings.Join(f.calls, "\n"), "systemctl --user enable --now "+Unit+".timer") {
		t.Fatal(f.calls)
	}
	if _, err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if len(s.Installed()) != 0 || !strings.Contains(strings.Join(f.calls, "\n"), "systemctl --user disable --now") {
		t.Fatal("卸载要停掉并删除 unit")
	}
}

func TestCronKeepsOtherLines(t *testing.T) {
	f := &fake{hasCron: true, cron: "MAILTO=me\n0 * * * * /usr/bin/backup\n"}
	s := f.sys(t, "linux")
	if _, err := s.Install(opts(Cron)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(opts(Cron)); err != nil { // 装两次只留一份
		t.Fatal(err)
	}
	if strings.Count(f.cron, CronBegin) != 1 || !strings.HasPrefix(f.cron, "MAILTO=me\n0 * * * * /usr/bin/backup\n") {
		t.Fatalf("%q", f.cron)
	}
	if !strings.Contains(f.cron, "30 8 * * * PATH='/usr/bin:/bin:/opt/homebrew/bin' HOME='"+s.Home+"' XDG_CONFIG_HOME='/cfg dir' '/home/u/.local/bin/codecairn' 'schedule' 'run' '--catch-up' >> '") {
		t.Fatalf("%q", f.cron)
	}
	if _, err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if f.cron != "MAILTO=me\n0 * * * * /usr/bin/backup\n" {
		t.Fatalf("卸载只删自己的区段：%q", f.cron)
	}
}

func TestCronEscapesPercent(t *testing.T) {
	f := &fake{hasCron: true}
	s := f.sys(t, "linux")
	s.Path = "/opt/100%/bin"
	if _, err := s.Install(opts(Cron)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.cron, `/opt/100\%/bin`) {
		t.Fatalf("%q", f.cron)
	}
	if _, err := s.Uninstall(); err != nil || f.cron != "" || !strings.Contains(strings.Join(f.calls, "\n"), "crontab -r") {
		t.Fatalf("只有我们的区段时整份删掉：%q %v", f.cron, err)
	}
}

func TestSwitchingSchedulerRemovesOld(t *testing.T) {
	f := &fake{hasCron: true}
	s := f.sys(t, "linux")
	if _, err := s.Install(opts(Cron)); err != nil {
		t.Fatal(err)
	}
	f.systemd = true
	if _, err := s.Install(opts(Systemd)); err != nil {
		t.Fatal(err)
	}
	if k := s.Installed(); len(k) != 1 || k[0] != Systemd {
		t.Fatalf("换定时器后旧的要删掉：%v", k)
	}
}

func TestLock(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	release, held := lock(p)
	if held {
		t.Fatal("第一次应该拿到锁")
	}
	if _, held2 := lock(p); !held2 {
		t.Fatal("锁还在时第二次应该拿不到")
	}
	release()
	if core.IsFile(p) {
		t.Fatal("释放后要删掉锁文件")
	}
	_ = os.WriteFile(p, []byte("old"), 0o644)
	past := time.Now().Add(-2 * LockTTL)
	if err := os.Chtimes(p, past, past); err != nil {
		t.Fatal(err)
	}
	if _, held3 := lock(p); held3 {
		t.Fatal("超过 TTL 的锁要接管")
	}
}

func TestCronRebootCatchUp(t *testing.T) {
	f := &fake{hasCron: true}
	if _, err := f.sys(t, "linux").Install(opts(Cron)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.cron, "\n@reboot PATH=") || strings.Count(f.cron, "'--catch-up'") != 3 || !strings.Contains(f.cron, "\n0 18 * * 5 PATH=") {
		t.Fatalf("关机错过时开机补跑：%q", f.cron)
	}
}

func TestDue(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 4, h, m, 0, 0, loc) }
	rfc := func(t time.Time) string { return t.Format(time.RFC3339) }
	installed := rfc(at(10, 0).AddDate(0, 0, -3))
	yesterday := rfc(at(10, 0).AddDate(0, 0, -1))
	cases := []struct {
		name       string
		inst, last string
		now        time.Time
		want       bool
	}{
		{"到点、今天没跑", installed, yesterday, at(10, 0), true},
		{"定时器早几秒触发", installed, yesterday, at(9, 59), true},
		{"关机错过，下午登录补跑", installed, yesterday, at(15, 30), true},
		{"从没跑过", installed, "", at(11, 0), true},
		{"还没到点", installed, yesterday, at(8, 0), false},
		{"今天已经跑过", installed, rfc(at(10, 1)), at(15, 0), false},
		{"今天到点后才安装", rfc(at(12, 0)), "", at(12, 0), false},
	}
	for _, c := range cases {
		if got, why := Due("10:00", c.inst, c.last, c.now); got != c.want {
			t.Errorf("%s：got %v（%s）", c.name, got, why)
		}
	}
}

func TestDigestDue(t *testing.T) {
	loc := time.Local
	fri := time.Date(2026, 12, 4, 18, 0, 0, 0, loc) // 周五
	inst := fri.AddDate(0, 0, -3).Format(time.RFC3339)
	cases := []struct {
		now  time.Time
		last string
		want bool
	}{
		{fri.Add(-time.Hour), "", false},                        // 本周还没到点，上周的点在安装之前
		{fri.Add(time.Minute), "", true},                        // 到点了
		{fri.Add(time.Minute), fri.Format(time.RFC3339), false}, // 已发
		{fri.AddDate(0, 0, 3), "", true},                        // 周五关机，周一开机补发
		{fri.AddDate(0, 0, 3), fri.Add(time.Minute).Format(time.RFC3339), false},
	}
	for i, c := range cases {
		if got := DigestDue(DefaultDigest, inst, c.last, c.now); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
	if DigestDue("off", inst, "", fri.Add(time.Minute)) {
		t.Error("off")
	}
	if _, _, _, _, err := ParseDigest("friday 6pm"); err == nil {
		t.Error("bad spec should fail")
	}
}

// 会调模型时每小时触发一次；周摘要落在同一分钟时不单独排，免得同时起两个进程。
func TestHourlyWithDistill(t *testing.T) {
	o := opts(Cron)
	o.Distill = true
	f := &fake{hasCron: true}
	cfg, err := f.sys(t, "linux").Install(o)
	if err != nil || !cfg.Hourly || !strings.Contains(f.cron, "\n30 * * * * PATH=") || !strings.Contains(f.cron, "\n0 18 * * 5 PATH=") {
		t.Fatalf("%v %q", err, f.cron)
	}
	o.At = "09:00"
	if cfg, err = f.sys(t, "linux").Install(o); err != nil || !strings.Contains(f.cron, "\n0 * * * * PATH=") || strings.Contains(f.cron, "* * 5 ") || cfg.Digest != DefaultDigest {
		t.Fatalf("%v %q %+v", err, f.cron, cfg)
	}
	o.Scheduler = Systemd
	f.systemd = true
	if cfg, err = f.sys(t, "linux").Install(o); err != nil || !strings.Contains(testkit.ReadFile(t, cfg.File), "OnCalendar=*-*-* *:00:00\n") {
		t.Fatal(err, testkit.ReadFile(t, cfg.File))
	}
}
