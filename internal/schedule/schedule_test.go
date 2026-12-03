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
		"<string>/home/u/.local/bin/codecairn</string>\n\t\t<string>schedule</string>\n\t\t<string>run</string>\n\t\t<string>--distill</string>",
		"<key>Hour</key>\n\t\t<integer>8</integer>", "<key>Minute</key>\n\t\t<integer>30</integer>",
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
	if strings.Contains(testkit.ReadFile(t, cfg.File), "--distill") {
		t.Fatal("重新安装要覆盖旧参数")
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
	if !strings.Contains(svc, `ExecStart="/home/u/.local/bin/codecairn" "--root" "/data/kb with space" "schedule" "run"`) {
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
	if !strings.Contains(f.cron, "30 8 * * * PATH='/usr/bin:/bin:/opt/homebrew/bin' HOME='"+s.Home+"' XDG_CONFIG_HOME='/cfg dir' '/home/u/.local/bin/codecairn' 'schedule' 'run' >> '") {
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
