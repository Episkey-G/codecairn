// Package doctor 是安装和配置的自检（codecairn doctor）：只读，不调模型、不 fetch，几百毫秒内给出结论。
// 每一项要么没问题，要么告诉人下一步具体怎么做。
package doctor

import (
	"encoding/json"
	"fmt"
	"github.com/Episkey-G/codecairn/internal/i18n"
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
		add(Warn, i18n.T("命令", "command"), i18n.T("PATH 里找不到 codecairn："+core.Display(exe)+" 能用，但 hook 和定时任务里写的是绝对路径，换位置后要重新生成", "codecairn is not on PATH: "+core.Display(exe)+" works, but hooks and the timer use absolute paths; regenerate them if you move it"),
			i18n.T("把 ~/.local/bin 加进 PATH（make install 装在那里）", "add ~/.local/bin to PATH (where make install and the install script put it)"))
	} else if core.RealPath(p) != core.RealPath(exe) && exe != "" {
		add(Warn, i18n.T("命令", "command"), fmt.Sprintf(i18n.T("PATH 里的 codecairn（%s）不是正在运行的这个（%s）：hook 可能在用旧版本", "the codecairn on PATH (%s) is not the one running (%s): hooks may use an old version"), core.Display(p), core.Display(exe)), i18n.T("make install 覆盖，或删掉旧的", "reinstall over it, or remove the old one"))
	} else {
		add(OK, i18n.T("命令", "command"), core.Display(p), "")
	}
	if _, err := exec.LookPath("git"); err != nil {
		add(Fail, "git", i18n.T("找不到 git：新鲜度检查、核实、分诊都依赖它", "git not found: freshness checks, verification and triage all need it"), i18n.T("安装 git", "install git"))
	}

	// 2. 当前目录用哪个知识库
	root, attr, err := core.DiscoverRootFor(o.Root, o.Cwd)
	var ws *core.Workspace
	if err != nil {
		add(Warn, i18n.T("知识库", "knowledge base"), i18n.T("当前目录不属于任何知识库：在这里开的会话不会有提示（这是设计：不猜）", "this directory belongs to no knowledge base: sessions here get no hints (by design: no guessing)"),
			o.Prog+i18n.T(" claim 把这个仓库归到某个库，或在 ~/.config/codecairn/config.yml 里登记知识库", " claim to assign this repo to a knowledge base, or register one in ~/.config/codecairn/config.yml"))
	} else if ws, err = core.NewWorkspace(root, nil); err != nil {
		add(Fail, i18n.T("知识库", "knowledge base"), core.Display(root)+i18n.T(" 打不开：", " cannot be opened: ")+err.Error(), i18n.T("看 codecairn.yml 的格式", "check the format of codecairn.yml"))
		ws = nil
	} else {
		why := map[string]string{"match": i18n.T("目录前缀", "directory prefix"), "repo": i18n.T("登记过的仓库", "registered repository"), "remote": i18n.T("同一组织的仓库", "same organization"), "fallback": "fallback"}[attr.Why]
		if why == "" {
			why = i18n.T("显式指定或在知识库目录里", "given explicitly or inside the knowledge base")
		}
		add(OK, i18n.T("知识库", "knowledge base"), fmt.Sprintf(i18n.T("%s（按%s选中）", "%s (chosen by %s)"), core.Display(root), why), "")
	}
	if ws != nil {
		out = append(out, kbChecks(ws, o)...)
	}

	// 3. Agent 的 hook
	out = append(out, claudeHooks(o)...)
	out = append(out, codexHooks(o)...)

	// 4. 定时任务
	if inst := schedule.Default().Installed(); len(inst) == 0 {
		add(Info, i18n.T("定时巡检", "daily check"), i18n.T("没装：知识过期要等你手动 check 才知道", "not installed: you only learn about stale knowledge when you run check"), o.Prog+" schedule install")
	} else {
		add(OK, i18n.T("定时巡检", "daily check"), strings.Join(inst, i18n.T("、", ", ")), "")
	}
	return out
}

func kbChecks(ws *core.Workspace, o Options) []Check {
	var out []Check
	add := func(level, name, msg, fix string) { out = append(out, Check{level, name, msg, fix}) }
	// 仓库登记
	if len(ws.Repos) == 0 {
		add(Warn, i18n.T("仓库登记", "repo registry"), i18n.T("一个仓库都没登记：条目锚定不了代码，按提问的提示也限定不了范围", "no repositories registered: entries cannot anchor to code and prompt hints cannot be scoped"), i18n.T("在 "+ws.Settings.ReposFile+" 里加 `名字 = 本地路径`", "add `name = local path` to "+ws.Settings.ReposFile))
	}
	bad := len(out)
	for _, name := range sortedKeys(ws.Repos) {
		p := ws.Repos[name]
		switch {
		case !core.IsDir(p):
			add(Fail, i18n.T("仓库 ", "repo ")+name, core.Display(p)+i18n.T(" 不存在：锚定它的条目永远是 UNKNOWN", " does not exist: entries anchored to it stay UNKNOWN"), i18n.T("改 "+ws.Settings.ReposFile+" 里的路径", "fix the path in "+ws.Settings.ReposFile))
		case !gitx.IsRepo(p):
			add(Fail, i18n.T("仓库 ", "repo ")+name, core.Display(p)+i18n.T(" 不是 git 仓库", " is not a git repository"), i18n.T("改 "+ws.Settings.ReposFile+" 里的路径", "fix the path in "+ws.Settings.ReposFile))
		case !gitx.HasRemote(p):
			add(Warn, i18n.T("仓库 ", "repo ")+name, i18n.T("没有远端：只能对照本地提交判断新鲜度，别人推上去的改动看不到", "no remote: freshness is judged against local commits only; changes others push are not seen"), i18n.T("git remote add origin <地址>", "git remote add origin <url>"))
		case strings.TrimSpace(gitx.Run(p, "rev-parse", "--is-shallow-repository").Stdout) == "true":
			add(Warn, i18n.T("仓库 ", "repo ")+name, i18n.T("是浅克隆：核实点那个提交可能不在本地，check 会报 UNKNOWN", "shallow clone: the verified commit may be missing locally, so check reports UNKNOWN"), "git -C "+core.Display(p)+" fetch --unshallow")
		case gitx.DefaultBranch(p) == "":
			add(Warn, i18n.T("仓库 ", "repo ")+name, i18n.T("认不出远端主分支（origin/HEAD）", "cannot tell the remote main branch (origin/HEAD)"), "git -C "+core.Display(p)+" remote set-head origin --auto")
		}
	}
	if len(ws.Repos) > 0 && len(out) == bad {
		add(OK, i18n.T("仓库登记", "repo registry"), fmt.Sprintf(i18n.T("%d 个仓库，都在、有远端、不是浅克隆", "%d repos, all present, with a remote, not shallow"), len(ws.Repos)), "")
	}
	// 路由表
	if index.RouteStale(ws) {
		add(Warn, i18n.T("路由表", "route table"), i18n.T("条目改过但路由表没重建：hook 会自动重建，手动跑一次更快", "entries changed since the route table was built: hooks rebuild it, running it now is faster"), o.Prog+" index")
	} else {
		add(OK, i18n.T("路由表", "route table"), fmt.Sprintf(i18n.T("%d 条条目", "%d entries"), len(index.LoadRoute(ws).Entries)), "")
	}
	// 结构体检
	if fs, err := lint.Run(ws, &core.Store{WS: ws}); err == nil {
		if n := lint.Errors(fs); n > 0 {
			add(Fail, i18n.T("体检", "lint"), fmt.Sprintf(i18n.T("%d 个结构错误", "%d structural errors"), n), o.Prog+" lint")
		} else if len(fs) > 0 {
			add(Info, i18n.T("体检", "lint"), fmt.Sprintf(i18n.T("%d 个提醒", "%d notices"), len(fs)), o.Prog+" lint")
		}
	}
	// hook 有没有在跑、有没有报错
	since := o.Now.AddDate(0, 0, -7)
	lastRoute := lastTime(ws.State("route-log.jsonl"))
	if lastRoute.IsZero() {
		add(Info, i18n.T("hook 记录", "hook activity"), i18n.T("这个知识库还没有任何路由记录：hook 没接上，或者还没在它管的仓库里开过会话", "no routing records yet: hooks are not wired up, or no session has run in its repositories"), "")
	} else {
		add(OK, i18n.T("hook 记录", "hook activity"), i18n.T("最近一次 ", "last ")+lastRoute.Local().Format("2006-01-02 15:04"), "")
	}
	if n, last := countSince(ws.State("hook-errors.jsonl"), since); n > 0 {
		add(Warn, i18n.T("hook 报错", "hook errors"), fmt.Sprintf(i18n.T("最近 7 天 %d 次（最后一次：%s）。hook 不会挡住会话，但这些时候没有提示", "%d in the last 7 days (last: %s). Hooks never block a session, but those times gave no hints"), n, core.Head(last, 120)), i18n.T("看 ", "see ")+core.Display(ws.State("hook-errors.jsonl")))
	}
	// 模型
	if err := distill.Check(ws); err != nil {
		add(Warn, i18n.T("模型", "model"), i18n.T("沉淀用的模型不可用：", "the model for distill is unavailable: ")+err.Error(), o.Prog+i18n.T(" models，或在 ", " models, or set it on the models page of ")+o.Prog+i18n.T(" ui 的模型页设置", " ui"))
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
		return []Check{{Warn, "Claude Code hook", i18n.T("插件开着，"+strings.Join(where, "、")+" 里也配了 hook：每个事件会触发两次", "the plugin is on and "+strings.Join(where, ", ")+" also has the hooks: every event fires twice"), i18n.T("删掉 settings 里的 codecairn hooks，留插件", "remove the codecairn hooks from settings and keep the plugin")}}
	case len(where) > 1:
		return []Check{{Warn, "Claude Code hook", i18n.T(strings.Join(where, "、")+" 都配了：会触发多次", strings.Join(where, ", ")+" all have the hooks: they fire more than once"), i18n.T("只留一处", "keep only one")}}
	case plugin:
		return []Check{{OK, "Claude Code hook", i18n.T("插件 codecairn", "plugin codecairn"), ""}}
	case len(where) == 1:
		return []Check{{OK, "Claude Code hook", where[0], ""}}
	}
	return []Check{{Warn, "Claude Code hook", i18n.T("没找到：Claude Code 会话里不会有提示", "not found: Claude Code sessions get no hints"), i18n.T("/plugin install codecairn@codecairn，或把 codecairn hooks --print 的输出贴进 settings", "/plugin install codecairn@codecairn, or paste the output of codecairn hooks --print into settings")}}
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
		return []Check{{Warn, "Codex hook", i18n.T(strings.Join(wrong, "、")+" 里的 codecairn hook 没带 --agent codex：apply_patch 改文件时不会提示", strings.Join(wrong, ", ")+": the codecairn hooks lack --agent codex, so apply_patch edits get no hints"), i18n.T("用 codecairn hooks --print --agent codex 重新生成", "regenerate with codecairn hooks --print --agent codex")}}
	case len(ok) > 0:
		return []Check{{OK, "Codex hook", i18n.T(strings.Join(ok, "、")+"（新加或改过后要在 Codex 里用 /hooks 信任一次）", strings.Join(ok, ", ")+" (after adding or changing them, trust them once with /hooks in Codex)"), ""}}
	}
	return []Check{{Info, "Codex hook", i18n.T("装了 Codex，但没配 codecairn 的 hook", "Codex is installed but has no codecairn hooks"), i18n.T("codecairn hooks --print --agent codex > ~/.codex/hooks.json（已有就合并），再在 Codex 里 /hooks 信任", "codecairn hooks --print --agent codex > ~/.codex/hooks.json (merge if it exists), then trust it with /hooks in Codex")}}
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
