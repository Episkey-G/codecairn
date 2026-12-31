package cli

import (
	"fmt"
	"github.com/Episkey-G/codecairn/internal/claim"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/fresh"
	"github.com/Episkey-G/codecairn/internal/schedule"
)

// Sys 是 schedule 命令用的系统接口，测试里替换。
var Sys = schedule.Default

func scheduleCmd(rest []string, root string, env *Env) (int, error) {
	if len(rest) == 0 {
		return 0, core.Errorf("用法：schedule install [--time HH:MM] [--distill] [--digest 'fri 18:00'|off] [--scheduler …] | status | uninstall | run [--distill] [--catch-up] | digest")
	}
	sub, rest := rest[0], rest[1:]
	sys := Sys()
	switch sub {
	case "install":
		a, err := parse(rest, []string{"distill"}, []string{"time", "scheduler", "digest"})
		if err != nil {
			return 0, err
		}
		if root != "" {
			r, err := core.DiscoverRoot(root, env.Cwd)
			if err != nil {
				return 0, err
			}
			root = r
		}
		if root == "" {
			// 认不出归属的仓库：同组织归到认它的库，新组织新建一个库（auto_kb: off 关闭）
			for _, m := range claim.Auto(core.LoadUserConfig()) {
				env.out("claim：" + m)
			}
		}
		targets := schedule.Targets(root)
		if len(targets) == 0 {
			return 0, core.Errorf("还没有登记知识库，定时任务不知道巡检哪个：先运行 `%s root <知识库目录>`，或者用 `%s --root <目录> schedule install` 只巡检这一个", env.Prog, env.Prog)
		}
		cmd := DefaultCommand()
		if !strings.HasPrefix(cmd, "/") {
			return 0, core.Errorf("找不到 codecairn 的绝对路径，定时器启动时会找不到它：先 make install，或把它放进 PATH")
		}
		cfg, err := sys.Install(schedule.Options{Scheduler: a.vals["scheduler"], At: a.vals["time"], Distill: a.bools["distill"], Command: cmd, Root: root, Digest: a.vals["digest"]})
		if err != nil {
			return 0, err
		}
		env.out(fmt.Sprintf("已安装每日巡检：每天 %s（本地时间），用 %s，写在 %s", cfg.At, cfg.Scheduler, core.Display(cfg.File)))
		if tz := os.Getenv("TZ"); tz != "" {
			env.out(fmt.Sprintf("注意：你的 shell 设了 TZ=%s，但 %s 按系统时区理解 %s；两者不同时实际运行时间会错开。", tz, cfg.Scheduler, cfg.At))
		}
		if cfg.Digest != "off" {
			env.out(fmt.Sprintf("周摘要：每周 %s 发一条通知，说这一周自动做了什么、还有什么要你处理（--digest off 关闭）", cfg.Digest))
		}
		env.out("巡检这些知识库：")
		for _, t := range targets {
			env.out(fmt.Sprintf("  %s  %s", t.Name, core.Display(t.Root)))
		}
		if root == "" {
			env.out("（按用户配置里的登记，以后新登记的库也会自动加进来）")
		}
		env.out("每次做：认领没归属的仓库（auto_kb，只在没指定 --root 时）+ check --all（fetch 各仓库，0 token，需要复核时弹通知）+ lint（结构体检）")
		if runtime.GOOS == "darwin" && fresh.TerminalNotifier() == "" {
			env.out("提示：装上 terminal-notifier（brew install terminal-notifier）后，点通知会直接打开 codecairn ui 的对应页面；" +
				"不装也能收到通知，只是点开没有反应（系统会把它显示成“脚本编辑器”发的）。")
		}
		if cfg.Distill {
			env.out(fmt.Sprintf("另外每小时看一次有没有排队的候选和过期条目，有就接着处理；分诊和复核每天合计的花费到 $%g 就停（所有知识库一起算，用户配置的 triage.max_usd_per_day），没有排队的不调模型。", core.MaxUSDPerDay()))
			env.out("每天还做：distill，会调用 claude -p 抽候选事实（模型和每次上限见各库 codecairn.yml 的 distill 配置）。" +
				"订阅账号会占用量额度，API 账号按量计费。")
		} else {
			env.out("不调模型。要每天顺带抽候选事实，加 --distill 重新安装（会花 token）。")
		}
		env.out(fmt.Sprintf("\n现在试跑一次：%s schedule run\n看状态：%s schedule status　卸载：%s schedule uninstall\n定时器的输出写在 %s",
			env.Prog, env.Prog, env.Prog, core.Display(sys.LogPath())))
		return 0, nil

	case "status":
		if _, err := parse(rest, nil, nil); err != nil {
			return 0, err
		}
		cfg, kinds := sys.Load(), sys.Installed()
		switch {
		case len(kinds) == 0 && cfg == nil:
			env.out(fmt.Sprintf("没有安装定时巡检。安装：%s schedule install", env.Prog))
		case len(kinds) == 0:
			env.out(fmt.Sprintf("记录里装过（%s），但定时器文件已经不在了：重新运行 %s schedule install", cfg.Scheduler, env.Prog))
		case cfg == nil:
			env.out(fmt.Sprintf("系统里有 %s 的定时任务，但没有安装记录：重新运行 %s schedule install 覆盖它", strings.Join(kinds, "、"), env.Prog))
		default:
			what := "check --all + lint"
			if cfg.Distill {
				what += " + distill"
			}
			env.out(fmt.Sprintf("定时巡检：每天 %s，%s（%s），做 %s", cfg.At, cfg.Scheduler, core.Display(cfg.File), what))
			if cfg.Hourly {
				env.out("排队的候选和过期条目：每小时处理一次")
			} else if cfg.Distill {
				env.out(fmt.Sprintf("排队的候选和过期条目：每天只处理一次。重新运行 %s schedule install --time %s --distill 改成每小时一次", env.Prog, cfg.At))
			}
			if cfg.Digest != "" && cfg.Digest != "off" {
				env.out(fmt.Sprintf("周摘要：每周 %s", cfg.Digest))
			}
			if len(kinds) > 1 {
				env.out(fmt.Sprintf("注意：系统里同时有 %s 的任务，会重复跑；运行 %s schedule uninstall 后重新安装", strings.Join(kinds, "、"), env.Prog))
			}
			if root == "" {
				root = cfg.Root
			}
		}
		targets := schedule.Targets(root)
		if len(targets) == 0 {
			env.out(fmt.Sprintf("还没有登记知识库：%s root <知识库目录>", env.Prog))
			return 0, nil
		}
		env.out("\n各知识库最近一次定时巡检：")
		for _, t := range targets {
			ws, err := core.NewWorkspace(t.Root, nil)
			if err != nil || !core.IsFile(ws.Path(core.ConfigName)) {
				env.out(fmt.Sprintf("  %s  %s：打不开（路径还对吗？）", t.Name, core.Display(t.Root)))
				continue
			}
			last := schedule.LoadLast(ws)
			if last == nil {
				env.out(fmt.Sprintf("  %s  %s：还没跑过", t.Name, core.Display(t.Root)))
				continue
			}
			env.out(fmt.Sprintf("  %s  %s：%s", t.Name, core.Display(t.Root), last.At))
			for _, s := range []string{last.Check, last.Lint, last.Distill, last.Feedback, last.Triage, last.Reverify, last.Tune, last.Sync} {
				if s != "" {
					env.out("    " + s)
				}
			}
			if last.Error != "" {
				env.out("    出错：" + last.Error)
			}
		}
		return 0, nil

	case "uninstall":
		if _, err := parse(rest, nil, nil); err != nil {
			return 0, err
		}
		done, err := sys.Uninstall()
		if err != nil {
			return 0, err
		}
		if len(done) == 0 {
			env.out("没有安装定时巡检，不用卸载")
			return 0, nil
		}
		env.out(fmt.Sprintf("已卸载定时巡检（%s），安装记录和定时器日志一并删除。各知识库 state 目录里的巡检结果保留。", strings.Join(done, "、")))
		return 0, nil

	case "run":
		a, err := parse(rest, []string{"distill", "catch-up"}, nil)
		if err != nil {
			return 0, err
		}
		if root != "" {
			r, err := core.DiscoverRoot(root, env.Cwd)
			if err != nil {
				return 0, err
			}
			root = r
		}
		if root == "" {
			// 每天先认领没归属的仓库（同组织归到认它的库，新组织新建一个库；auto_kb: off 关闭），新建的库当天就一起巡检
			for _, m := range claim.Auto(core.LoadUserConfig()) {
				env.out("claim：" + m)
			}
		}
		targets := schedule.Targets(root)
		if len(targets) == 0 {
			return 0, core.Errorf("还没有登记知识库：先运行 `%s root <知识库目录>`", env.Prog)
		}
		// --catch-up：定时器到点、开机或登录时都会这样调用；今天已经跑过的库不再跑，还没到点也不跑。
		var cfg *schedule.Config
		if a.bools["catch-up"] {
			if cfg = sys.Load(); cfg == nil {
				env.out("没有安装记录，不知道每天几点跑：跳过")
				return 0, nil
			}
		}
		failed := 0
		var queued []schedule.Target
		for _, t := range targets {
			stamp := time.Now().Format("2006-01-02 15:04")
			if cfg != nil {
				lastAt := ""
				if ws, err := core.NewWorkspace(t.Root, nil); err == nil {
					if l := schedule.LoadLast(ws); l != nil {
						lastAt = l.At
					}
				}
				if ok, why := schedule.Due(cfg.At, cfg.InstalledAt, lastAt, time.Now()); !ok {
					if a.bools["distill"] { // 每小时触发的：不做巡检，只处理排队的
						queued = append(queued, t)
					} else {
						env.out(fmt.Sprintf("%s %s：%s，跳过", stamp, t.Name, why))
					}
					digest(cfg, t, env)
					continue
				}
			}
			env.out(fmt.Sprintf("== %s %s  %s", stamp, t.Name, core.Display(t.Root)))
			last, err := schedule.RunOne(t.Root, a.bools["distill"], env.Prog, env.out)
			if err != nil {
				env.out("  " + err.Error())
				failed++
			} else if !last.OK {
				failed++
			}
			digest(cfg, t, env)
		}
		for _, t := range schedule.ShortestFirst(queued) {
			say := func(s string) { env.out(time.Now().Format("2006-01-02 15:04") + " " + t.Name + "：" + s) }
			if err := schedule.Drain(t.Root, nil, say); err != nil {
				say(err.Error())
				failed++
			}
		}
		if failed > 0 {
			return 1, nil
		}
		return 0, nil
	case "digest":
		if _, err := parse(rest, nil, nil); err != nil {
			return 0, err
		}
		if root != "" {
			r, err := core.DiscoverRoot(root, env.Cwd)
			if err != nil {
				return 0, err
			}
			root = r
		}
		for _, t := range schedule.Targets(root) {
			ws, err := core.NewWorkspace(t.Root, nil)
			if err != nil {
				continue
			}
			env.out(fmt.Sprintf("%s：%s", t.Name, schedule.SendDigest(ws, env.Prog, time.Now())))
		}
		return 0, nil
	}
	return 0, core.Errorf("不认识的 schedule 子命令 %s（install、status、uninstall、run、digest）", sub)
}

// digest 在定时器触发时（--catch-up）看要不要发这个库的周摘要：到了每周的时间点、这一期还没发过。
func digest(cfg *schedule.Config, t schedule.Target, env *Env) {
	if cfg == nil {
		return
	}
	spec := cfg.Digest
	if spec == "" {
		spec = schedule.DefaultDigest // 装了周摘要之前的安装记录：也发
	}
	ws, err := core.NewWorkspace(t.Root, nil)
	if err != nil || !schedule.DigestDue(spec, cfg.InstalledAt, schedule.DigestLast(ws), time.Now()) {
		return
	}
	env.out(fmt.Sprintf("周摘要 %s：%s", t.Name, schedule.SendDigest(ws, env.Prog, time.Now())))
}

func syncCmd(rest []string, root string, env *Env) (int, error) {
	action := "status"
	if len(rest) > 0 {
		action = rest[0]
	}
	if len(rest) > 1 || (action != "on" && action != "off" && action != "status" && action != "now") {
		return 0, core.Errorf("codecairn sync [status|on|off|now]")
	}
	dir, err := core.DiscoverRoot(root, env.Cwd)
	if err != nil {
		return 0, err
	}
	if !core.IsFile(filepath.Join(dir, core.ConfigName)) {
		return 0, core.Errorf("%s: %s not found", core.Display(dir), core.ConfigName)
	}
	msg, err := schedule.Sync(dir, action)
	if err == nil {
		env.out(core.Display(dir) + "  " + msg)
	}
	return 0, err
}
