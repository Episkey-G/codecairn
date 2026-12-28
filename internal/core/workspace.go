package core

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ConfigName 是知识库根目录的配置文件名，也是从当前目录往上找知识库的标志。
const (
	ConfigName = "codecairn.yml"
	EnvRoot    = "CODECAIRN_ROOT"
)

// Settings 是 codecairn.yml 的内容；没写的项取 DefaultSettings 的值。
type Settings struct {
	PacksDir   string            `yaml:"packs_dir"`
	EntriesDir string            `yaml:"entries_dir"`
	ReposFile  string            `yaml:"repos_file"`
	Repos      map[string]string `yaml:"repos"`
	StateDir   string            `yaml:"state_dir"`
	InboxDir   string            `yaml:"inbox_dir"`
	// 各 Agent 读取 skill 的目录；install 把每个包链接进去
	SkillDirs []string `yaml:"skill_dirs"`
	Rules     struct {
		Prefix string `yaml:"prefix"`
	} `yaml:"rules"`
	// Mode 决定 Agent 复核后谁来盖章：
	//   agent（默认）Agent 带复核结论 stamp 后直接生效，结论和证据记进 stamp-log.jsonl，事后可查可撤；
	//   human       Agent 只能提议，由人在终端里 confirm（RequireTTY 是这道闸）。
	Stamp struct {
		Mode       string `yaml:"mode"`
		RequireTTY bool   `yaml:"require_tty"`
	} `yaml:"stamp"`
	Route struct {
		MinScore  float64 `yaml:"min_score"`
		RelToTop  float64 `yaml:"rel_to_top"`
		TopK      int     `yaml:"top_k"`
		HintLimit int     `yaml:"hint_limit"`
		// 提问原文记不记进本机的 route-log（只在 state 目录，不进 git）：
		// text（默认）记前 200 字，用来找知识缺口（gaps）、补触发词（tune）、抽真实提问做评测（eval harvest）；off 不记
		LogPrompts string `yaml:"log_prompts"`
		// 提问没命中、当前目录在某个包锚定的仓库里时，把这个包的条目目录给 Agent（每个会话每个包一次），
		// 让正在干活的模型自己判断说法不同的提问该读哪条：on（默认）/ off
		CatalogOnMiss string `yaml:"catalog_on_miss"`
		// LagNote 为 on 时，命中条目锚定的仓库本机检出落后远端较多，提示后面加一句说明。默认关：
		// 对照测试里这句话让模型更不敢下结论（命中率 66% → 55%），先只记数字（state/repo-lag.json）。
		LagNote string `yaml:"lag_note"`
		// Steer 为 on（默认）时，每个会话第一次提问附上一段省步骤的引导语；off 关闭。
		// SteerFile 换成自己的文本（相对知识库根目录或绝对路径，UTF-8，不超过 4096 字节）；读不了或超长时用默认文本并记进 hook-errors。
		Steer     string `yaml:"steer"`
		SteerFile string `yaml:"steer_file"`
		// BM25 为 on（默认）时，触发词、现象、标题都没命中，再按关键词相近程度（BM25，含正文）找一次，
		// 分数不低于 BM25Min、且至少对上 BM25MinTerms 个不同的词才提示；off 关闭。
		// 默认门槛 12 来自 30 天真实提问回放：当轮指对条目 11.8% → 22.4%，没打开条目的提问里多提示约 11%
		BM25         string  `yaml:"bm25"`
		BM25Min      float64 `yaml:"bm25_min"`
		BM25MinTerms int     `yaml:"bm25_min_terms"`
		// 为空时只用本地词法检索。向量只走本机 Ollama。Jev 另需用户提供专用环境变量。
		RerankModel    string `yaml:"rerank_model"`
		EmbeddingModel string `yaml:"embedding_model"`
		Jev            bool   `yaml:"jev"`
		// LocateModel 不为空时，触发词没命中就在后台让这个模型（如 haiku）看着条目目录和前几轮对话挑出相关的行（和 recall 同一套），
		// Agent 下一次调用工具时补进原文，代替关键词匹配（bm25）。目录、提问和最近几轮对话会发给这个模型的服务商。默认空：不启用。
		LocateModel string `yaml:"locate_model"`
		// RecallModel 是 codecairn recall（问答服务同步取条目）用的模型：触发词没有唯一命中、或者是追问时，由它看着条目目录（标题、关键词、现象、速览、小节标题）挑。
		// 目录、提问和最近几轮对话会发给这个模型的服务商。默认空：recall 只用触发词和关键词。
		RecallModel string `yaml:"recall_model"`
		// RecallTimeout 是最多等这个模型几秒，超时就用触发词和关键词的结果。
		RecallTimeout int `yaml:"recall_timeout"`
	} `yaml:"route"`
	Distill struct {
		// 只处理 cwd 含这些片段的会话；空表示全部捕获到的会话
		ProjectMarkers []string `yaml:"project_markers"`
		// 抽取时告诉模型“这个知识库收什么”；空则用各包 SKILL.md 的 description 拼出来
		Scope         string `yaml:"scope"`
		Model         string `yaml:"model"`
		BudgetPerCall string `yaml:"budget_per_call"`
		// 每月沉淀花费上限（美元，按本地时间的自然月），0 表示不限
		MonthlyBudgetUSD float64 `yaml:"monthly_budget_usd"`
		// 到上限后：pause（默认，停止沉淀到下个月）或 warn（照常沉淀，只提醒）
		OnBudgetExceeded string `yaml:"on_budget_exceeded"`
		// 对照（候选事实和条目比对）用的模型；空则和 model 相同。抽取可以用便宜模型，对照要判断冲突，可以单独用强一点的
		JudgeModel     string `yaml:"judge_model"`
		SinceDays      int    `yaml:"since_days"`
		Limit          int    `yaml:"limit"`
		MaxSourceChars int    `yaml:"max_source_chars"`
	} `yaml:"distill"`
	Report struct {
		// 判断“会话和知识库相关”的项目路径片段；空则沿用 distill.project_markers
		Projects []string `yaml:"projects"`
		// 判断“提问和知识库相关”的正则；空则用全部条目的 triggers 拼出来
		Relevance string   `yaml:"relevance"`
		SkipDirs  []string `yaml:"skip_dirs"`
	} `yaml:"report"`
	Fresh struct {
		// 会话开始时后台巡检当前项目的仓库；同一仓库这么多分钟内只 fetch 一次。0 关闭会话开始时的巡检
		SessionFetchMinutes int `yaml:"session_fetch_minutes"`
		// 条目里 unverifiable 的前提（代码查不到的生产现状、操作步骤）超过这么多天没复核就提醒。0 不提醒
		UnverifiableDays int `yaml:"unverifiable_days"`
		// 过期（CHANGED、TOUCHED、GONE）又这么多天没被用到的条目算休眠：不弹通知、不花 token 复核，
		// 提示里照样带复核提醒，一被用到就醒。0 不休眠。条目永远不会被自动删除
		DormantDays int `yaml:"dormant_days"`
	} `yaml:"fresh"`
	// Reverify 是对过期条目的后台复核（见 internal/triage/reverify.go）：模型对照代码改动判断条目还对不对，
	// 还对就刷新核实点，不对就按代码改正（逐字引用核对 + 独立复核），每次写入单独提交、可撤回
	Reverify struct {
		// 定时任务开了沉淀时，沉淀后自动复核；false 时只能手动 codecairn reverify
		Auto bool `yaml:"auto"`
		// Mode 是放权档位，写了就以它为准（见 internal/decide）：off 不做；observe 只记“本来会怎么做”，
		// 人在 codecairn decisions 里标同意或不同意；auto 直接写（进 git、可撤回）。没写时按 auto 开关
		Mode string `yaml:"mode"`
		// 每次运行最多复核几条（按最近使用次数排序，常用的先复核）
		MaxItems int `yaml:"max_items"`
		// 第一遍（triage.model）判断不了的，换这个模型再看一遍；空则不看第二遍，直接留给人
		SecondModel string `yaml:"second_model"`
	} `yaml:"reverify"`
	// 第三方模型：名字 → 接入方式。distill.model、bench --models 可以写这里的名字、服务商/模型（deepseek/deepseek-flash，见 llm.Resolve）
	// 或 Claude 的别名（haiku、sonnet，走本机 claude 命令）。密钥从环境变量或系统钥匙串读（api_key_env 是名字），不写进配置
	Models map[string]ModelConfig `yaml:"models"`
	// Triage 是候选卡的自动分诊（见 internal/triage）
	Triage struct {
		// 定时任务开了沉淀时，沉淀后自动分诊；false 时只能手动 codecairn triage
		Auto bool `yaml:"auto"`
		// Mode：off | observe | auto，同 reverify.mode
		Mode  string `yaml:"mode"`
		Model string `yaml:"model"`
		// 单次调用上限（美元）、每次运行最多核实几条、每次运行最多花多少（美元，0 不限）
		BudgetPerCall string  `yaml:"budget_per_call"`
		MaxItems      int     `yaml:"max_items"`
		MaxUSDPerRun  float64 `yaml:"max_usd_per_run"`
		// 低置信、只出现过一次的补充，这么多天没有别的会话再提到就过期归档。0 不过期
		ExpireDays int `yaml:"expire_days"`
		// 代码证明不了的运行时现状（证书到期日、索引保留、压测数字……）：merge 写成“截至某日”并入；
		// human 交给人，RuntimeDays 天没人处理就过期归档
		Runtime     string `yaml:"runtime"`
		RuntimeDays int    `yaml:"runtime_days"`
		// 和条目矛盾、代码又判断不了谁对的：note（默认）在条目末尾“有出入（待复核）”一节记下两种说法，原句不动；
		// human 交给人
		Conflicts string `yaml:"conflicts"`
		// 建议新建、又没有合适的已有条目的：create（默认）由 AI 新建条目（核实过的写正文，没核实的标草稿放“待核实”）；
		// hold 搁置不写
		NewEntries string `yaml:"new_entries"`
	} `yaml:"triage"`
	// Tune 是按真实提问补触发词（见 internal/tune，不调模型）：提问没命中、Agent 随后自己打开了某条条目，
	// 多个会话都这样时，提议给那条补一个触发词，并用 evals.md 回放确认没把别的题改坏
	Tune struct {
		// 定时巡检时怎么处理提议：off、observe（只记进 decisions，等人看）、auto（默认，直接写进条目，进 git、可撤回）
		Mode string `yaml:"mode"`
		// 至少几个会话这样问过才提议（默认 2）
		MinSessions int `yaml:"min_sessions"`
	} `yaml:"tune"`
	// Feedback 是使用反馈（见 internal/feedback）：该用没用、用错条目只看路由日志（0 token，交给 tune 补触发词）；
	// 条目说错、不全要模型读会话，结论写成候选卡交给 triage 核实后写进条目
	Feedback struct {
		// 定时任务开了沉淀时，沉淀后自动看；false 时只能手动 codecairn feedback --review
		Auto bool `yaml:"auto"`
		// 每次最多看几次“会话 × 打开过的条目”（每次一个模型调用）
		MaxItems int `yaml:"max_items"`
	} `yaml:"feedback"`
	// Audit 是漏写审查（见 internal/audit）：每天先 0 token 找出条目没讲清、又在多个仓库里用到的名字，
	// 再对新出现的线索逐个让模型读代码讲清含义，结论写成候选卡交给 triage 核实后写进条目
	Audit struct {
		// 定时任务开了沉淀时，沉淀后自动跑；false 时只能手动 codecairn audit
		Auto bool `yaml:"auto"`
		// 每天最多深审几个条目（每个条目最多追问 3 个名字，一个名字一次模型调用）
		MaxEntries int `yaml:"max_entries"`
	} `yaml:"audit"`
	// Memory 是对 Agent 自带记忆（Claude Code 自动记忆、Codex 记忆）的核对（见 internal/triage/memory.go）
	Memory struct {
		// Mode：off 不核对；observe（默认）核对并记结果，不改笔记；auto 在过时的笔记后面加一段带依据的说明（codecairn memory undo 撤回）
		Mode string `yaml:"mode"`
		// 每次运行最多核对几条（新改的先核）
		MaxItems int `yaml:"max_items"`
	} `yaml:"memory"`
	// Organize 是每天的整理（见 internal/organize）：包首页、大条目的当前结论、重复条目合并、条目间矛盾
	Organize struct {
		// Mode：off 不整理；observe 只判断、记结果，不写文件；auto（默认）写入并单独提交，git revert 撤回
		Mode string `yaml:"mode"`
		// 写首页和当前结论用的模型；空则用 distill.model
		Model string `yaml:"model"`
		// 判断两条是不是重复、有没有矛盾用的模型；空则用 distill.judge_model，再空用 model
		JudgeModel string `yaml:"judge_model"`
		// 每次最多判断几对疑似重复、最多合并几对
		MaxPairs  int `yaml:"max_pairs"`
		MaxMerges int `yaml:"max_merges"`
		// 正文超过这么多字的条目在开头写当前结论；0 不写
		SummaryChars int `yaml:"summary_chars"`
	} `yaml:"organize"`
	// 知识库的变更日志（进 git、只追加）：新建条目、核实结论都记一行，人能直接读、能 grep
	LogFile string `yaml:"log_file"`
	// Naming 是条目命名规范（见 naming.go 和 spec/ENTRY-FORMAT.md 的“命名”一节）
	Naming Naming `yaml:"naming"`
}

// ModelConfig 是一个模型的接入方式。
type ModelConfig struct {
	// API 是接口格式：anthropic（/v1/messages）、openai（/chat/completions）、claude-cli（本机 claude -p）
	API     string `yaml:"api"`
	BaseURL string `yaml:"base_url"`
	Model   string `yaml:"model"`
	// APIKeyEnv 是放密钥的环境变量名
	APIKeyEnv string `yaml:"api_key_env"`
	// APIKey 不支持：知识库进 git，密钥不能写在配置里。写了会报错
	APIKey    string `yaml:"api_key"`
	MaxTokens int    `yaml:"max_tokens"`
	// JSONMode 在 openai 格式下发 response_format: json_object
	JSONMode bool `yaml:"json_mode"`
	// Extra 原样并进请求体，比如 {thinking: {type: disabled}}
	Extra map[string]any `yaml:"extra"`
	// Price 是每百万 token 的美元价格，用来算花费；不填只记 token 数
	Price ModelPrice `yaml:"price"`
}

// Provider 是一个模型服务商：一个接入点（base_url）、一把密钥（api_key_env 指向的环境变量或钥匙串条目），
// 和从它那里挑出来要用的模型。模型用 “服务商/模型” 来指，比如 deepseek/deepseek-flash。
type Provider struct {
	Name    string `yaml:"name,omitempty" json:"name"`
	API     string `yaml:"api,omitempty" json:"api"`
	BaseURL string `yaml:"base_url,omitempty" json:"base_url"`
	// KeyEnv 是这个服务商的密钥名，每个服务商一把，互不共用
	KeyEnv string `yaml:"api_key_env,omitempty" json:"key_env"`
	// Models 是启用的模型 ID（从服务商的模型列表里挑，或手填）
	Models   []string `yaml:"models,omitempty" json:"models"`
	JSONMode bool     `yaml:"json_mode,omitempty" json:"json_mode"`
	// Extra 原样并进请求体
	Extra map[string]any `yaml:"extra,omitempty" json:"-"`
	// Prices 按模型 ID 写价格（美元 / 百万 token），只影响花费统计
	Prices map[string]ModelPrice `yaml:"prices,omitempty" json:"-"`
}

// ModelPrice 是每百万 token 的美元价格。
type ModelPrice struct {
	Input      float64 `yaml:"input" json:"input"`
	Output     float64 `yaml:"output" json:"output"`
	CacheRead  float64 `yaml:"cache_read" json:"cache_read"`
	CacheWrite float64 `yaml:"cache_write" json:"cache_write"`
}

// DefaultSettings 返回默认配置。
func DefaultSettings() Settings {
	var s Settings
	s.PacksDir, s.EntriesDir, s.ReposFile = "packs", "references", "repos.conf"
	s.Repos = map[string]string{}
	s.StateDir, s.InboxDir = ".state", "_inbox"
	s.SkillDirs = []string{"~/.claude/skills", "~/.agents/skills"}
	s.Rules.Prefix = "cairn-"
	s.Stamp.Mode, s.Stamp.RequireTTY = "agent", true
	s.Route.MinScore, s.Route.RelToTop, s.Route.TopK, s.Route.HintLimit = 4.0, 0.5, 3, 900
	s.Route.BM25Min, s.Route.BM25MinTerms = 12.0, 3
	s.Route.RecallTimeout = 15
	s.Distill.Model, s.Distill.BudgetPerCall = "haiku", "0.2"
	s.Distill.SinceDays, s.Distill.Limit, s.Distill.MaxSourceChars = 3, 30, 9000
	s.Report.SkipDirs = []string{"private-var", "private-tmp"}
	s.Fresh.SessionFetchMinutes, s.Fresh.UnverifiableDays, s.Fresh.DormantDays = 30, 180, 90
	s.Reverify.Auto, s.Reverify.MaxItems, s.Reverify.SecondModel = true, 10, "sonnet"
	s.LogFile = "log.md"
	s.Triage.Auto, s.Triage.Model, s.Triage.BudgetPerCall = true, "haiku", "0.3"
	s.Triage.MaxItems, s.Triage.MaxUSDPerRun, s.Triage.ExpireDays = 60, 1.0, 14
	s.Triage.Runtime, s.Triage.RuntimeDays = "merge", 30
	s.Triage.Conflicts, s.Triage.NewEntries = "note", "create"
	s.Feedback.Auto, s.Feedback.MaxItems = true, 10
	s.Audit.Auto, s.Audit.MaxEntries = true, 3
	s.Memory.Mode, s.Memory.MaxItems = "observe", 10
	s.Tune.Mode, s.Tune.MinSessions = "auto", 2
	s.Organize.Mode, s.Organize.MaxPairs, s.Organize.MaxMerges, s.Organize.SummaryChars = "auto", 20, 3, 8000
	s.Naming.MaxLen = 32
	return s
}

// ExpandUser 展开开头的 ~。
func ExpandUser(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// RealPath 等价于 Python 的 os.path.realpath：路径不存在也能用，存在的部分解析软链。
func RealPath(p string) string {
	p = ExpandUser(p)
	if !filepath.IsAbs(p) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	dir, rest := p, ""
	for {
		parent := filepath.Dir(dir)
		if parent == dir {
			return p
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
	}
}

// UserConfigPath 是用户配置文件的位置（里面的 root 指向默认知识库）。
func UserConfigPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = ExpandUser("~/.config")
	}
	return filepath.Join(base, "codecairn", "config.yml")
}

// WorkspaceRef 是用户配置里登记的一个知识库：名字、根目录，以及它负责的项目目录。
type WorkspaceRef struct {
	Name  string
	Root  string
	Match []string // 目录前缀：在这些目录下工作时用这个库（可选，一般不用写，见 Attribute）
	// Remotes 是手写的“主机/组织”（如 github.com/acme）：remote 在这些组织下的仓库归这个库。
	// 可选：已登记仓库的组织会自动认
	Remotes []string
}

// UserConfig 是用户配置（~/.config/codecairn/config.yml）：
//
//	workspaces:
//	  - name: work
//	    root: ~/codecairn
//	  - name: personal
//	    root: ~/notes/kb
//	    match: [~/side-projects/]   # 可选：手写的目录前缀优先
//	    remotes: [github.com/me]    # 可选：这些组织下的仓库归它
//	exclude: [~/Downloads]          # 可选：这些目录永远不用任何库
//	fallback: none        # 哪个库都认不出时：none（不用任何库）或某个库的名字
//
// 一般只需列出库：会话所在仓库登记在哪个库的 repos.conf、或和哪个库的仓库同属一个组织，就用哪个库（见 Attribute）。
// 旧写法只有一行 `root: <目录>`：当成一个名叫 default、没有 match 的库，并作为 fallback，行为和以前一样。
type UserConfig struct {
	Path       string
	Workspaces []WorkspaceRef
	Fallback   string   // 空或 "none" 表示不兜底
	Exclude    []string // 真实路径：这些目录下永远不用任何库
	// AutoKB：认不出归属的仓库由定时任务自动认领（同组织归到认它的库，新组织新建一个库）。auto_kb: off 关闭，改回人工 claim
	AutoKB bool
}

// LoadUserConfig 读用户配置；文件不存在或解析失败时返回空配置。
func LoadUserConfig() UserConfig {
	uc := UserConfig{Path: UserConfigPath(), AutoKB: true}
	data, err := os.ReadFile(uc.Path)
	if err != nil {
		return uc
	}
	m, err := ParseYAMLMap(string(data))
	if err != nil {
		return uc
	}
	seen := map[string]bool{}
	if list, ok := m.Get("workspaces").([]any); ok {
		for i, item := range list {
			wm := AsMap(item)
			root, _ := Str(wm.Get("root"))
			if root == "" {
				continue
			}
			name, _ := Str(wm.Get("name"))
			if name == "" {
				name = fmt.Sprintf("workspace-%d", i+1)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			ref := WorkspaceRef{Name: name, Root: RealPath(ExpandUser(root))}
			for _, d := range AsList(wm.Get("match")) {
				if d = strings.TrimSpace(d); d != "" {
					ref.Match = append(ref.Match, RealPath(ExpandUser(d)))
				}
			}
			ref.Remotes = AsList(wm.Get("remotes"))
			uc.Workspaces = append(uc.Workspaces, ref)
		}
	}
	for _, d := range AsList(m.Get("exclude")) {
		if d = strings.TrimSpace(d); d != "" {
			uc.Exclude = append(uc.Exclude, RealPath(ExpandUser(d)))
		}
	}
	if v, ok := Str(m.Get("auto_kb")); ok {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "off", "false", "no":
			uc.AutoKB = false
		}
	} else if b, ok := m.Get("auto_kb").(bool); ok {
		uc.AutoKB = b
	}
	fb, hasFallback := Str(m.Get("fallback"))
	uc.Fallback = strings.TrimSpace(fb)
	if root, ok := Str(m.Get("root")); ok && root != "" {
		legacy := WorkspaceRef{Name: "default", Root: RealPath(ExpandUser(root))}
		if !seen[legacy.Name] {
			uc.Workspaces = append(uc.Workspaces, legacy)
		}
		if !hasFallback {
			uc.Fallback = legacy.Name
		}
	}
	return uc
}

// LoadWorkspaces 列出用户配置里登记的所有知识库（含旧写法的 root），按真实路径去重。
func LoadWorkspaces() []WorkspaceRef {
	var out []WorkspaceRef
	seen := map[string]bool{}
	for _, w := range LoadUserConfig().Workspaces {
		if !seen[w.Root] {
			seen[w.Root] = true
			out = append(out, w)
		}
	}
	return out
}

// within 判断 p 是否就是 dir 或在 dir 之下（两者都已是真实路径）。
func within(p, dir string) bool {
	dir = strings.TrimRight(dir, string(os.PathSeparator))
	return p == dir || strings.HasPrefix(p, dir+string(os.PathSeparator))
}

// Within 判断 p 是否就是 dir 或在 dir 之下；两者都会先转成真实路径。
func Within(p, dir string) bool {
	if p == "" || dir == "" {
		return false
	}
	return within(RealPath(p), RealPath(dir))
}

// Resolve 按目录选库（顺序见 Attribute），返回选中的库和原因（match / repo / remote / fallback）；
// ok=false 表示不该用任何库。
func (uc UserConfig) Resolve(cwd string) (ref WorkspaceRef, why string, ok bool) {
	a := uc.Attribute(cwd)
	return a.Ref, a.Why, a.OK()
}

// DiscoverRoot 找知识库根目录：显式传入 → 环境变量 → 从 cwd 往上找 codecairn.yml →
// 用户配置里 match 到 cwd 的库（最长前缀）→ 用户配置的 fallback。
// hook 运行时的当前目录是用户的项目，所以 hook 一般靠用户配置按目录选库；
// 目录不属于任何库且没有 fallback 时找不到库，hook 什么都不做。
func DiscoverRoot(explicit, cwd string) (string, error) {
	root, _, err := DiscoverRootFor(explicit, cwd)
	return root, err
}

// DiscoverRootFor 和 DiscoverRoot 一样，另外返回按用户配置选库的过程（显式指定、环境变量、在知识库目录里时 Why 为空）。
func DiscoverRootFor(explicit, cwd string) (string, Attribution, error) {
	if explicit != "" {
		return RealPath(explicit), Attribution{}, nil
	}
	if env := os.Getenv(EnvRoot); env != "" {
		return RealPath(env), Attribution{}, nil
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	d := RealPath(cwd)
	for {
		if fi, err := os.Stat(filepath.Join(d, ConfigName)); err == nil && !fi.IsDir() {
			return d, Attribution{}, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	uc := LoadUserConfig()
	a := uc.Attribute(cwd)
	if a.OK() {
		return a.Ref.Root, a, nil
	}
	return "", a, Errorf("找不到知识库：%s 不属于任何已登记的知识库。把它的仓库登记进某个库（codecairn claim %s --to <库名>）、设置 %s，或在知识库目录里运行", RealPath(cwd), Display(RealPath(cwd)), EnvRoot)
}

// ParseReposFile 读 `名字 = 路径`，# 后是注释；名字以 @ 开头的是项目根目录（install 在那里生成路径规则）。
// order 是项目根目录的登记顺序。
func ParseReposFile(path string) (repos, projects map[string]string, order []string, err error) {
	repos, projects = map[string]string{}, map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return repos, projects, nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.Index(line, "#"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		name, p, ok := strings.Cut(line, "=")
		if line == "" || !ok {
			continue
		}
		name, p = strings.TrimSpace(name), ExpandUser(strings.TrimSpace(p))
		if strings.HasPrefix(name, "@") {
			if _, dup := projects[name[1:]]; !dup {
				order = append(order, name[1:])
			}
			projects[name[1:]] = p
		} else {
			repos[name] = p
		}
	}
	return repos, projects, order, sc.Err()
}

// Workspace 是一个知识库：根目录、配置、仓库登记。
type Workspace struct {
	Root     string
	Settings Settings
	Repos    map[string]string // 仓库名 → 本地路径
	Projects map[string]string // 项目根目录（@ 开头的登记）
	// KBDistill 是知识库 codecairn.yml 里写的沉淀模型（个人设置覆盖之前）
	KBDistill struct{ Model, JudgeModel string }
	// ProjectOrder 是项目根目录的登记顺序：install 按它找“仓库落在哪个项目根下”、按它输出
	ProjectOrder []string
}

// ProjectRoots 按登记顺序返回项目根目录。
func (ws *Workspace) ProjectRoots() []string {
	out := make([]string, 0, len(ws.ProjectOrder))
	for _, name := range ws.ProjectOrder {
		out = append(out, ws.Projects[name])
	}
	return out
}

// NewWorkspace 打开 root 下的知识库；settings 为 nil 时读 codecairn.yml。
func NewWorkspace(root string, settings *Settings) (*Workspace, error) {
	ws := &Workspace{Root: root, Settings: DefaultSettings()}
	if settings != nil {
		ws.Settings = *settings
	} else if data, err := os.ReadFile(filepath.Join(root, ConfigName)); err == nil {
		if err := yaml.Unmarshal(data, &ws.Settings); err != nil {
			return nil, Errorf("%s 写得不对：%v", filepath.Join(root, ConfigName), err)
		}
	}
	// 个人在模型页选的沉淀模型优先于知识库配置；知识库里写的值留在 KBDistill 里给页面显示
	ws.KBDistill.Model, ws.KBDistill.JudgeModel = ws.Settings.Distill.Model, ws.Settings.Distill.JudgeModel
	if p, err := LoadPersonal(); err == nil {
		if p.Distill.Model != "" {
			ws.Settings.Distill.Model = p.Distill.Model
		}
		if p.Distill.JudgeModel != "" {
			ws.Settings.Distill.JudgeModel = p.Distill.JudgeModel
		}
	}
	ws.Repos, ws.Projects = map[string]string{}, map[string]string{}
	if rf := filepath.Join(root, ws.Settings.ReposFile); fileExists(rf) {
		r, p, order, err := ParseReposFile(rf)
		if err != nil {
			return nil, err
		}
		for k, v := range r {
			r[k] = ws.resolve(v)
		}
		for k, v := range p {
			p[k] = ws.resolve(v)
		}
		ws.Repos, ws.Projects, ws.ProjectOrder = r, p, order
	}
	for _, name := range sortedKeys(ws.Settings.Repos) {
		p := ws.Settings.Repos[name]
		if strings.HasPrefix(name, "@") {
			n := strings.TrimPrefix(name, "@")
			if _, dup := ws.Projects[n]; !dup {
				ws.ProjectOrder = append(ws.ProjectOrder, n)
			}
			ws.Projects[n] = ws.resolve(p)
		} else {
			ws.Repos[name] = ws.resolve(p)
		}
	}
	return ws, nil
}

// resolve 展开 ~，相对路径按知识库根目录解析（示例知识库可以写 `codecairn = ../..`）。
func (ws *Workspace) resolve(p string) string {
	p = ExpandUser(p)
	if p != "" && !filepath.IsAbs(p) {
		p = filepath.Clean(filepath.Join(ws.Root, p))
	}
	return p
}

// OpenWorkspace 先找根目录再打开。
func OpenWorkspace(explicit, cwd string) (*Workspace, error) {
	root, err := DiscoverRoot(explicit, cwd)
	if err != nil {
		return nil, err
	}
	return NewWorkspace(root, nil)
}

// Path 拼接知识库内的路径。
func (ws *Workspace) Path(parts ...string) string {
	return filepath.Join(append([]string{ws.Root}, parts...)...)
}

// PacksDir 是知识包目录。
func (ws *Workspace) PacksDir() string { return ws.Path(ws.Settings.PacksDir) }

// StateDir 是本地状态目录（不进 git）。
func (ws *Workspace) StateDir() string { return ws.Path(ws.Settings.StateDir) }

// State 拼接状态目录内的路径。
func (ws *Workspace) State(parts ...string) string {
	return filepath.Join(append([]string{ws.StateDir()}, parts...)...)
}

// InboxDir 是草稿和候选卡目录。
func (ws *Workspace) InboxDir() string { return ws.Path(ws.Settings.InboxDir) }

// SkillDirs 返回展开后的 skill 目录。
func (ws *Workspace) SkillDirs() []string {
	out := make([]string, 0, len(ws.Settings.SkillDirs))
	for _, d := range ws.Settings.SkillDirs {
		out = append(out, ExpandUser(d))
	}
	return out
}

// Display 给人看的路径：家目录下的写成 ~/…
func Display(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// IsFile 判断是不是存在的普通文件。
func IsFile(p string) bool { return fileExists(p) }

// IsDir 判断是不是存在的目录。
func IsDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
