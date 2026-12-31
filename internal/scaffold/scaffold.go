// Package scaffold 生成新知识库和新条目的骨架：降低写第一条知识的门槛。
//
//	init [目录] [--pack 名字]       知识库骨架：配置、仓库登记、第一个包、回放题模板、.gitignore
//	new <包>/<id> --kind <类别> …   条目模板：frontmatter 填好，verified 取仓库远端主分支的当前提交，正文按类别给小节
package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Episkey-G/codecairn/internal/core"
	"github.com/Episkey-G/codecairn/internal/gitx"
	"github.com/Episkey-G/codecairn/internal/index"
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

const configTmpl = `# codecairn 知识库配置。只写要改的项，其余用默认值。完整说明见 codecairn 仓库的 spec/ENTRY-FORMAT.md。

# 仓库登记（也可以写在 repos.conf 里）：名字 → 本地路径，相对路径按本目录解析。
# repos:
#   my-service: ~/code/my-service
#   "@my-project": ~/code        # @ 开头的是项目根目录：install 在那里生成 .claude/rules 兜底规则

# route:
#   embedding_model: nomic-embed-text # 可选，先在本机 Ollama 下载模型，再运行 codecairn index
#   rerank_model: qwen2.5:1.5b   # 可选本机 Ollama 重排，仅用于有多个候选的提问
#   jev: false                   # 可选托管服务，同时设置 CODECAIRN_JEV_API_KEY 后才会发送问题与候选资料
#   min_score: 4                 # 不调模型的路由阈值；改之前先跑 codecairn eval
#   catalog_on_miss: on          # 提问没按字面命中时，把当前项目相关包的条目目录给 Agent（每会话一次），让它自己挑；off 关闭
#   steer: on                    # 每个会话第一次提问附一段省步骤的引导语；off 关闭
#   steer_file: steer.txt        # 换成自己的引导语（UTF-8，不超过 4096 字节）
# stamp:
#   mode: agent                  # agent：Agent 带复核结论 stamp 后直接生效（记进 stamp-log）；human：Agent 只提议，人 confirm
# fresh:
#   session_fetch_minutes: 30    # 会话开始时后台巡检当前项目的仓库，同一仓库这么多分钟内只 fetch 一次；0 关闭
#   unverifiable_days: 180       # 条目里 unverifiable 的前提超过这么多天没复核就在提示里提醒；0 不提醒
#   dormant_days: 90             # 过期又这么多天没被用到的条目休眠：不提醒、不花 token 复核，一被用到就醒；0 不休眠
# reverify:
#   auto: true                   # 定时任务开了 --distill 时，过期条目自动对照代码复核（还对就刷新，不对就改正，可撤回）
#   max_items: 10                # 每次最多复核几条，常用的先；模型沿用 triage 的配置，花费上限见用户配置的 triage.max_usd_per_day
#   second_model: sonnet         # 第一遍判断不了的换这个模型再看一遍，可一次改多处，一条约 0.5–0.9 美元；写 "" 就直接留给人
# log_file: log.md               # 知识库日志（进 git，只追加）：新建条目、核实结论各记一行；写 - 关闭
# distill:
#   project_markers: []          # 只从 cwd 含这些片段的会话里抽候选事实；空表示全部
# naming:                        # 条目命名：id = <前缀>-<对象>-<主题>；写了前缀，lint 和 new 就按规范检查
#   packs:
#     my-pack:
#       prefix: mp               # 本包的系统代号，跨包唯一
#       subjects: {api: API, db: 数据库}   # 对象词表：id 的第二段 → 界面分组名
`

const reposTmpl = `# 仓库登记：名字 = 本地路径（# 后是注释；相对路径按知识库目录解析）
# 条目 anchors 里的 repo 用左边的名字。换机器时只改这里。
#
# my-service = ~/code/my-service
# @my-project = ~/code
`

const skillTmpl = `---
name: %s
description: %s
---

# %s

## 使用规则

1. 从短目录或 codecairn memory search 查找依据。用 codecairn memory read <id> 看小节目录，追加行号只读对应小节。证据不足时明确说明。
2. 改代码或做排查前先看条目里的不变量和步骤；条目和代码对不上时以代码为准，并在回答里指出来。
3. 要依据条目动手时，先运行 ` + "`codecairn check <id>`" + `：FRESH 直接用；TOUCHED 照常用；CHANGED 先读它列出的 diff；UNKNOWN 照常用但说明哪部分没验证。
4. 复核完条目（对照提交范围里的改动，逐条看说法是否还成立；需要改正文就先改）运行 ` + "`codecairn stamp <id> --note \"看了哪些改动、结论\"`" + `。提示里说某条依据的代码变了、而你正好要用它时，顺手复核这一条（只读列出的 diff），复核完下一个会话就直接受益；不要为了消掉提示而核实。
5. 提示里说条目“代码查不到的前提”很久没复核时，告诉用户回答依赖哪些前提，请用户确认。
6. 会话里查实了本包范围内、条目还没写的事实，用户要求时直接改条目或 ` + "`codecairn new`" + ` 新建；否则每日 ` + "`codecairn distill`" + ` 会抽成候选卡。

%s
%s
`

const evalsTmpl = `# %s 包的路由回放题

` + "`codecairn eval`" + ` 用这张表检查不调模型的路由：正例写“读 <条目 id>”，反例写“不触发”。
用户真实问过、却没路由到的提问，顺手加进来。

| # | 类型 | 问题 | 期望 |
|---|---|---|---|
| 1 | 负例 | 写一个 LRU 缓存 | 不触发 |
`

const gitignoreTmpl = `# 本地状态和草稿：路由表、巡检结果、日志、候选卡、自动记忆，不进 git
.state/
_inbox/
`

// Init 在 dir 生成知识库骨架。dir 里已经有 codecairn.yml 时拒绝。
func Init(dir, pack string) ([]string, error) { return InitDesc(dir, pack, "") }

// InitDesc 同 Init，desc 非空时用它作包的描述。
func InitDesc(dir, pack, desc string) ([]string, error) {
	if pack == "" {
		pack = "main"
	}
	if !nameRe.MatchString(pack) {
		return nil, core.Errorf("包名只能用小写字母、数字和连字符：%s", pack)
	}
	dir = core.RealPath(dir)
	if core.IsFile(filepath.Join(dir, core.ConfigName)) {
		return nil, core.Errorf("%s 里已经有 %s", dir, core.ConfigName)
	}
	if desc == "" {
		desc = fmt.Sprintf("%s 的工程知识：排障 SOP、链路地图、坑和不变量、改动配方。涉及这些系统的排查、改代码、改配置时先用本 skill。（把这句改成用户实际会说的话：系统名、报错原文、常见现象）", pack)
	}
	files := map[string]string{
		core.ConfigName:                          configTmpl,
		"repos.conf":                             reposTmpl,
		".gitignore":                             gitignoreTmpl,
		filepath.Join("packs", pack, "SKILL.md"): fmt.Sprintf(skillTmpl, pack, desc, pack, index.Start, index.End),
		filepath.Join("packs", pack, "evals.md"): fmt.Sprintf(evalsTmpl, pack),
	}
	var made []string
	for _, rel := range []string{core.ConfigName, "repos.conf", ".gitignore",
		filepath.Join("packs", pack, "SKILL.md"), filepath.Join("packs", pack, "evals.md")} {
		p := filepath.Join(dir, rel)
		if _, err := os.Stat(p); err == nil {
			made = append(made, "跳过 "+rel+"（已存在）")
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, []byte(files[rel]), 0o644); err != nil {
			return nil, err
		}
		made = append(made, "新建 "+rel)
	}
	if err := os.MkdirAll(filepath.Join(dir, "packs", pack, "references"), 0o755); err != nil {
		return nil, err
	}
	return made, nil
}

// Kinds 是条目类别 → type。
var Kinds = map[string]string{
	"op": "sop", "troubleshoot": "sop", "change": "sop",
	"pitfall": "ref", "flow": "ref", "service": "ref", "data": "ref", "fact": "ref",
}

var bodies = map[string]string{
	"op":           "## 前提\n\n## 步骤\n\n1. \n\n## 验证\n\n## 回滚\n",
	"troubleshoot": "## 现象\n\n## 按断点排查\n\n1. \n\n## 怎么查证\n",
	"change":       "## 要改的地方（按顺序）\n\n1. **<文件或模块>**：<改什么，函数或字段名>\n\n## 容易漏的\n\n- \n\n## 怎么验证\n\n- \n",
	"pitfall":      "## 不变量\n\n- **<能检查的一句话>**：<为什么，依据在哪个文件、哪个函数>\n\n## 为什么（来历）\n\n## 怎么查证\n\n- \n",
	"flow":         "## 每一跳\n\n1. **<服务>**：<入口函数、写入方>\n\n## 不变量和坑\n\n- \n\n## 常见断点\n",
	"service":      "## 职责\n\n## 入口文件和关键函数\n\n## 配置、部署、日志\n\n## 坑\n\n- \n",
	"data":         "## 字段含义和取值\n\n| 字段 | 含义 | 取值 |\n|---|---|---|\n\n## 坑\n\n- \n",
	"fact":         "## 事实\n\n## 怎么查证\n\n## 什么时候会变\n",
}

// NewOptions 是 new 的参数。
type NewOptions struct {
	Pack, ID, Kind, Title string
	// Name 是短名（列表、搜索里显示）
	Name string
	// Force 时 id 不合本包命名规范也照样建（只提醒）
	Force bool
	Repo  string
	Paths []string
	Today string
	// Extra 原样接在正文模板后面（gaps draft 用它放待核实的说法和用户问过的原话）
	Extra string
	// Body 非空时代替速览和正文模板（分诊自动建条目时用：只写核实过的内容，不留空模板）
	Body string
	// Status 默认 draft；分诊建条目时内容全部核实过就是 verified
	Status string
	// Triggers 是初始触发词
	Triggers []string
	// SourceRepo 记下这条知识是在哪个登记仓库的会话里产生的（还没锚定到具体路径时，核实草稿去这里找依据）
	SourceRepo string
}

// MainHead 是仓库远端主分支的当前提交（没有远端的仓库用 HEAD）；解析不出时返回空。
func MainHead(local string) string {
	if !gitx.IsRepo(local) {
		return ""
	}
	ref := gitx.DefaultBranch(local)
	if ref == "" && !gitx.HasRemote(local) {
		ref = "HEAD"
	}
	if ref == "" {
		return ""
	}
	return gitx.ShortHead(local, ref, 12)
}

// Anchor 是 frontmatter 里 anchors 下面的一项（不带结尾换行）。
func Anchor(repo string, paths []string, verified string) string {
	return fmt.Sprintf("  - repo: %s\n    paths: %s\n    verified: %s", repo, flow(paths), verified)
}

// New 生成一条条目模板，返回文件路径和提示。
func New(ws *core.Workspace, o NewOptions) (string, []string, error) {
	typ, ok := Kinds[o.Kind]
	if !ok {
		return "", nil, core.Errorf("--kind 要是这些之一：op troubleshoot change pitfall flow service data fact")
	}
	if !nameRe.MatchString(o.Pack) || !nameRe.MatchString(o.ID) {
		return "", nil, core.Errorf("包名和条目 id 只能用小写字母、数字和连字符：%s/%s", o.Pack, o.ID)
	}
	if !core.IsFile(filepath.Join(ws.PacksDir(), o.Pack, "SKILL.md")) {
		return "", nil, core.Errorf("没有这个包：%s（先 codecairn init，或在 packs/ 下建好 SKILL.md）", o.Pack)
	}
	store := &core.Store{WS: ws}
	if e, err := store.Find(o.ID); err == nil {
		if e.ID != o.ID {
			return "", nil, core.Errorf("%s 是条目 %s 改名前的旧 id，换一个名字", o.ID, e.ID)
		}
		return "", nil, core.Errorf("条目 id 已存在：%s", o.ID)
	}
	var notes []string
	if probs := ws.NamingProblems(o.Pack, o.ID); len(probs) > 0 {
		// 包在 codecairn.yml 里写了命名约定时按规范拦下（没写时 NamingProblems 只查字符，上面已经拦过）
		if !o.Force {
			return "", nil, core.Errorf("id %s 不合本包的命名规范：%s\n  格式 <前缀>-<对象>-<主题>，见 codecairn.yml 的 naming；确实要用这个名字加 --force", o.ID, strings.Join(probs, "；"))
		}
		for _, p := range probs {
			notes = append(notes, "命名："+p)
		}
	}
	if o.Today == "" {
		o.Today = time.Now().Format("2006-01-02")
	}
	title := o.Title
	if title == "" {
		title = "<一句话说清这条讲什么>"
	}
	var b strings.Builder
	b.WriteString("---\n")
	if o.Name != "" {
		fmt.Fprintf(&b, "name: %s\n", scalar(o.Name))
	} else {
		b.WriteString("name: <短名，10 字左右>\n")
	}
	status := o.Status
	if status == "" {
		status = "draft"
	}
	if o.Title != "" {
		title = scalar(title)
	}
	fmt.Fprintf(&b, "title: %s\ntype: %s\nkind: %s\nstatus: %s\nverified_at: %s\n", title, typ, o.Kind, status, o.Today)
	if len(o.Triggers) > 0 {
		fmt.Fprintf(&b, "triggers: %s\n", flow(o.Triggers))
	} else {
		b.WriteString("triggers: []            # 用户会说的短语、报错原文片段、命令名\n")
	}
	b.WriteString("# asks: [与触发词不同的自然问法？]  # 只写本条能回答的问法，按意图拆分不同主题\n")
	if o.SourceRepo != "" {
		fmt.Fprintf(&b, "source_repo: %s\n", o.SourceRepo)
	}
	if o.Kind == "troubleshoot" {
		b.WriteString("symptoms: []            # 现象原文，按字二元组和错误码匹配\n")
	}
	if o.Repo != "" {
		local, ok := ws.Repos[o.Repo]
		if !ok {
			return "", nil, core.Errorf("仓库登记里没有 %s（在 repos.conf 里加一行）", o.Repo)
		}
		verified := MainHead(local)
		if verified == "" {
			notes = append(notes, "解析不出 "+o.Repo+" 的远端主分支，verified 先空着，核实后再 stamp")
		}
		paths := o.Paths
		if len(paths) == 0 {
			paths = []string{"<路径或 glob>"}
		}
		b.WriteString("anchors:\n" + Anchor(o.Repo, paths, verified) + "\n")
		b.WriteString("    # claims:                # 可选：说法指纹，先用 codecairn fingerprint 检查唯一\n")
		b.WriteString("    #   - text: <说法>\n    #     file: <文件>\n    #     fingerprint: \"<该文件里唯一的一段原文>\"\n")
	} else {
		b.WriteString("anchors: []             # 讲的是哪段代码：codecairn new 时加 --repo 和 --path 会自动填好\n")
		notes = append(notes, "没给 --repo：这条知识没有锚定到代码，不会参与新鲜度检查，也不会在碰到代码时出现")
	}
	if o.Body != "" {
		b.WriteString("---\n\n" + strings.TrimSpace(o.Body) + "\n")
	} else {
		b.WriteString("---\n\n> **速览**：<适用条件、结论和关键例外，尽量在 160 字内写完整>\n\n")
		b.WriteString(bodies[o.Kind])
	}
	if o.Extra != "" {
		b.WriteString("\n" + strings.TrimSpace(o.Extra) + "\n")
	}
	p := filepath.Join(store.EntriesDir(o.Pack), o.ID+".md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		return "", nil, err
	}
	notes = append(notes,
		"填好正文和 triggers；对照代码核实后把 status 改成 verified（或请 Agent 核实后 stamp --note）",
		"然后用 codecairn find \"<用户会怎么问>\" 试一下能不能路由到")
	return p, notes, nil
}

// NewPack 在知识库里新建一个知识包（SKILL.md、evals.md、条目目录），并在 codecairn.yml 的 naming 里给它配一个不重复的前缀。
// 包已经存在时只补前缀。返回新建或补上的文件。
func NewPack(ws *core.Workspace, pack, desc string) ([]string, error) {
	if !nameRe.MatchString(pack) {
		return nil, core.Errorf("包名只能用小写字母、数字和连字符：%s", pack)
	}
	dir := filepath.Join(ws.PacksDir(), pack)
	var made []string
	files := map[string]string{
		"SKILL.md": fmt.Sprintf(skillTmpl, pack, desc, pack, index.Start, index.End),
		"evals.md": fmt.Sprintf(evalsTmpl, pack),
	}
	for _, name := range []string{"SKILL.md", "evals.md"} {
		p := filepath.Join(dir, name)
		if core.IsFile(p) {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return made, err
		}
		if err := os.WriteFile(p, []byte(files[name]), 0o644); err != nil {
			return made, err
		}
		made = append(made, p)
	}
	if err := os.MkdirAll(filepath.Join(dir, ws.Settings.EntriesDir), 0o755); err != nil {
		return made, err
	}
	if !ws.NamingOn(pack) {
		if err := ws.AddPackNaming(pack, ws.NewPrefix(pack)); err != nil {
			return made, err
		}
		made = append(made, filepath.Join(ws.Root, core.ConfigName))
	}
	return made, nil
}

// PackDesc 是自动建包时的描述：说清是哪个项目、目前有哪些知识；之后条目多了由 index 刷新目录，描述可以再改。
func PackDesc(project, firstTitle string) string {
	d := project + " 项目的工程知识"
	if firstTitle != "" {
		d += "：" + firstTitle + " 等"
	}
	return d + "。在 " + project + " 里排查问题、改代码、改配置时先用本 skill。（codecairn 按项目自动建的分类）"
}
