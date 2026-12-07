// Package doctor 是安装和配置的自检（codecairn doctor）：只读，不调模型、不 fetch，几百毫秒内给出结论。
// 每一项要么没问题，要么告诉人下一步具体怎么做。借鉴 PowerContext 的 doctor 命令。
package doctor

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/distill"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
	"github.com/Episkey-G/codecairn/internal/lint"
	"github.com/Episkey-G/codecairn/internal/schedule"
)

// 结果的级别。
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
	Info = "info"
)

// Check 是一项检查的结果。
type Check struct {
	Level, Name, Msg, Fix string
}

// Options 是自检的输入：Root 是 --root，Cwd 是当前目录，Home 是用户主目录（测试时换掉）。
type Options struct {
	Root, Cwd, Home, Prog string
	Now                   time.Time
}

// Run 跑全部检查。
func Run(o Options) []Check {
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Cwd == "" {
		o.Cwd, _ = os.Getwd()
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.Prog == "" {
		o.Prog = "codecairn"
	}
	var out []Check
	add := func(level, name, msg, fix string) { out = append(out, Check{level, name, msg, fix}) }

	// 1. 二进制和 git
	exe, _ := os.Executable()
	if p, err := exec.LookPath("codecairn"); err != nil {
		add(Warn, "命令", "PATH 里找不到 codecairn："+core.Display(exe)+" 能用，但 hook 和定时任务里写的是绝对路径，换位置后要重新生成",
			"把 ~/.local/bin 加进 PATH（make install 装在那里）")
	} else if core.RealPath(p) != core.RealPath(exe) && exe != "" {
		add(Warn, "命令", fmt.Sprintf("PATH 里的 codecairn（%s）不是正在运行的这个（%s）：hook 可能在用旧版本", core.Display(p), core.Display(exe)), "make install 覆盖，或删掉旧的")
	} else {
		add(OK, "命令", core.Display(p), "")
	}
	if _, err := exec.LookPath("git"); err != nil {
		add(Fail, "git", "找不到 git：新鲜度检查、核实、分诊都依赖它", "安装 git")
	}

	// 2. 当前目录用哪个知识库
	root, attr, err := core.DiscoverRootFor(o.Root, o.Cwd)
	var ws *core.Workspace
	if err != nil {
		add(Warn, "知识库", "当前目录不属于任何知识库：在这里开的会话不会有提示（这是设计：不猜）",
			o.Prog+" claim 把这个仓库归到某个库，或在 ~/.config/codecairn/config.yml 里登记知识库")
	} else if ws, err = core.NewWorkspace(root, nil); err != nil {
		add(Fail, "知识库", core.Display(root)+" 打不开："+err.Error(), "看 codecairn.yml 的格式")
		ws = nil
	} else {
		why := map[string]string{"match": "目录前缀", "repo": "登记过的仓库", "remote": "同一组织的仓库", "fallback": "fallback"}[attr.Why]
		if why == "" {
			why = "显式指定或在知识库目录里"
		}
		add(OK, "知识库", fmt.Sprintf("%s（按%s选中）", core.Display(root), why), "")
	}
	if ws != nil {
		out = append(out, kbChecks(ws, o)...)
	}

	// 3. Agent 的 hook
	out = append(out, claudeHooks(o)...)
	out = append(out, codexHooks(o)...)

	// 4. 定时任务
	if inst := schedule.Default().Installed(); len(inst) == 0 {
		add(Info, "定时巡检", "没装：知识过期要等你手动 check 才知道", o.Prog+" schedule install")
	} else {
		add(OK, "定时巡检", strings.Join(inst, "、"), "")
	}
	return out
}

func kbChecks(ws *core.Workspace, o Options) []Check {
	var out []Check
	add := func(level, name, msg, fix string) { out = append(out, Check{level, name, msg, fix}) }
	// 仓库登记
	if len(ws.Repos) == 0 {
		add(Warn, "仓库登记", "一个仓库都没登记：条目锚定不了代码，按提问的提示也限定不了范围", "在 "+ws.Settings.ReposFile+" 里加 `名字 = 本地路径`")
	}
	bad := len(out)
	for _, name := range sortedKeys(ws.Repos) {
		p := ws.Repos[name]
		switch {
		case !core.IsDir(p):
			add(Fail, "仓库 "+name, core.Display(p)+" 不存在：锚定它的条目永远是 UNKNOWN", "改 "+ws.Settings.ReposFile+" 里的路径")
		case !gitx.IsRepo(p):
			add(Fail, "仓库 "+name, core.Display(p)+" 不是 git 仓库", "改 "+ws.Settings.ReposFile+" 里的路径")
		case !gitx.HasRemote(p):
			add(Warn, "仓库 "+name, "没有远端：只能对照本地提交判断新鲜度，别人推上去的改动看不到", "git remote add origin <地址>")
		case strings.TrimSpace(gitx.Run(p, "rev-parse", "--is-shallow-repository").Stdout) == "true":
			add(Warn, "仓库 "+name, "是浅克隆：核实点那个提交可能不在本地，check 会报 UNKNOWN", "git -C "+core.Display(p)+" fetch --unshallow")
		case gitx.DefaultBranch(p) == "":
			add(Warn, "仓库 "+name, "认不出远端主分支（origin/HEAD）", "git -C "+core.Display(p)+" remote set-head origin --auto")
		}
	}
	if len(ws.Repos) > 0 && len(out) == bad {
		add(OK, "仓库登记", fmt.Sprintf("%d 个仓库，都在、有远端、不是浅克隆", len(ws.Repos)), "")
	}
	// 路由表
	if index.RouteStale(ws) {
		add(Warn, "路由表", "条目改过但路由表没重建：hook 会自动重建，手动跑一次更快", o.Prog+" index")
	} else {
		add(OK, "路由表", fmt.Sprintf("%d 条条目", len(index.LoadRoute(ws).Entries)), "")
	}
	// 结构体检
	if fs, err := lint.Run(ws, &core.Store{WS: ws}); err == nil {
		if n := lint.Errors(fs); n > 0 {
			add(Fail, "体检", fmt.Sprintf("%d 个结构错误", n), o.Prog+" lint")
		} else if len(fs) > 0 {
			add(Info, "体检", fmt.Sprintf("%d 个提醒", len(fs)), o.Prog+" lint")
		}
	}
	// hook 有没有在跑、有没有报错
	since := o.Now.AddDate(0, 0, -7)
	lastRoute := lastTime(ws.State("route-log.jsonl"))
	if lastRoute.IsZero() {
		add(Info, "hook 记录", "这个知识库还没有任何路由记录：hook 没接上，或者还没在它管的仓库里开过会话", "")
	} else {
		add(OK, "hook 记录", "最近一次 "+lastRoute.Local().Format("2006-01-02 15:04"), "")
	}
	if n, last := countSince(ws.State("hook-errors.jsonl"), since); n > 0 {
		add(Warn, "hook 报错", fmt.Sprintf("最近 7 天 %d 次（最后一次：%s）。hook 不会挡住会话，但这些时候没有提示", n, core.Head(last, 120)), "看 "+core.Display(ws.State("hook-errors.jsonl")))
	}
	// 模型
	if err := distill.Check(ws); err != nil {
		add(Warn, "模型", "沉淀用的模型不可用："+err.Error(), o.Prog+" models，或在 "+o.Prog+" ui 的模型页设置")
	}
	return out
}

// claudeHooks 查 Claude Code 的 hook：插件、用户级和项目级 settings 里各有没有 codecairn。两处都有会触发两次。
func claudeHooks(o Options) []Check {
	dir := filepath.Join(o.Home, ".claude")
	if !core.IsDir(dir) {
		return nil
	}
	var where []string
	files := []string{filepath.Join(dir, "settings.json"), filepath.Join(dir, "settings.local.json")}
	if top := core.RepoTop(o.Cwd); top != "" {
		files = append(files, filepath.Join(top, ".claude", "settings.json"), filepath.Join(top, ".claude", "settings.local.json"))
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "hook prompt") && strings.Contains(string(b), "codecairn") {
			where = append(where, core.Display(f))
		}
	}
	plugin := false
	if b, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		var s struct {
			Enabled map[string]bool `json:"enabledPlugins"`
		}
		if json.Unmarshal(b, &s) == nil {
			for k, on := range s.Enabled {
				if on && strings.HasPrefix(k, "codecairn@") {
					plugin = true
				}
			}
		}
	}
	switch {
	case plugin && len(where) > 0:
		return []Check{{Warn, "Claude Code hook", "插件开着，" + strings.Join(where, "、") + " 里也配了 hook：每个事件会触发两次", "删掉 settings 里的 codecairn hooks，留插件"}}
	case len(where) > 1:
		return []Check{{Warn, "Claude Code hook", strings.Join(where, "、") + " 都配了：会触发多次", "只留一处"}}
	case plugin:
		return []Check{{OK, "Claude Code hook", "插件 codecairn", ""}}
	case len(where) == 1:
		return []Check{{OK, "Claude Code hook", where[0], ""}}
	}
	return []Check{{Warn, "Claude Code hook", "没找到：Claude Code 会话里不会有提示", "/plugin install codecairn@codecairn，或把 codecairn hooks --print 的输出贴进 settings"}}
}

// codexHooks 查 Codex 的 hook（$CODEX_HOME 或 ~/.codex 的 hooks.json、config.toml）。
func codexHooks(o Options) []Check {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(o.Home, ".codex")
	}
	if !core.IsDir(dir) {
		return nil
	}
	files := []string{filepath.Join(dir, "hooks.json"), filepath.Join(dir, "config.toml")}
	if top := core.RepoTop(o.Cwd); top != "" {
		files = append(files, filepath.Join(top, ".codex", "hooks.json"), filepath.Join(top, ".codex", "config.toml"))
	}
	var ok, wrong []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(b), "codecairn") || !strings.Contains(string(b), "hook prompt") {
			continue
		}
		if strings.Contains(string(b), "--agent codex") {
			ok = append(ok, core.Display(f))
		} else {
			wrong = append(wrong, core.Display(f))
		}
	}
	switch {
	case len(wrong) > 0:
		return []Check{{Warn, "Codex hook", strings.Join(wrong, "、") + " 里的 codecairn hook 没带 --agent codex：apply_patch 改文件时不会提示", "用 codecairn hooks --print --agent codex 重新生成"}}
	case len(ok) > 0:
		return []Check{{OK, "Codex hook", strings.Join(ok, "、") + "（新加或改过后要在 Codex 里用 /hooks 信任一次）", ""}}
	}
	return []Check{{Info, "Codex hook", "装了 Codex，但没配 codecairn 的 hook", "codecairn hooks --print --agent codex > ~/.codex/hooks.json（已有就合并），再在 Codex 里 /hooks 信任"}}
}

func lastTime(path string) time.Time {
	var last time.Time
	eachJSON(path, func(m map[string]any) {
		if s, _ := m["time"].(string); s != "" {
			if t, err := time.Parse("2006-01-02T15:04:05Z", s); err == nil && t.After(last) {
				last = t
			}
		}
	})
	return last
}

func countSince(path string, since time.Time) (int, string) {
	n, last := 0, ""
	eachJSON(path, func(m map[string]any) {
		s, _ := m["time"].(string)
		if t, err := time.Parse("2006-01-02T15:04:05Z", s); err == nil && !t.Before(since) {
			n++
			last, _ = m["error"].(string)
		}
	})
	return n, last
}

func eachJSON(path string, fn func(map[string]any)) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, l := range strings.Split(string(b), "\n") {
		var m map[string]any
		if l != "" && json.Unmarshal([]byte(l), &m) == nil {
			fn(m)
		}
	}
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
