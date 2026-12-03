# codecairn 架构设计

> 草案，2026-12-02。依据：私有原型（自用两个月、约 430 个会话）的实现和数据，以及对 13 个同类项目源码和文档的调研（见 [PRIOR-ART.md](PRIOR-ART.md)）。
> 先用中文写，发布前译成英文。

## 1. 定位

**codecairn 是给 AI 编码 Agent 用的、锚定在代码上并经过核实的工程知识层。**

每条知识都写明它讲的是哪个仓库的哪段代码、在哪个提交上核实过。Agent 碰到这段代码时，知识会自己出现；代码变了，它会告诉你具体该复核哪一条说法。知识是 git 里的 Markdown，没有服务、数据库和嵌入模型，热路径上也不调模型。

### 1.1 和记忆类工具的区别

claude-mem、PowerContext、Claude 自带的自动记忆，以及 Copilot Memory，做的是**记忆**：从对话里提取“发生过什么、决定过什么”，再按相似度召回。codecairn 做的是**工程知识**：排障 SOP、链路地图、模块的坑和不变量、改动配方。这些是读代码读不出来、又必须和代码保持一致的东西。

| 问题 | 记忆类工具 | codecairn |
|---|---|---|
| 一条知识讲的是什么 | 一段从对话里提取的文本 | 一组锚点：仓库、路径、符号、行文本指纹 |
| 怎么知道它过期了 | 靠时间衰减，或者模型拿新对话去对账；PowerContext 的记忆和代码版本没有任何关联（它只有代码图的快照带版本） | 对每个仓库记录一个显式的“已核实提交”；git 判断锚点在那之后有没有变化，并指出是哪条说法、哪个指纹失效 |
| 什么时候出现 | 每轮提问做语义召回，或者会话开始时注入 | 提问时按现象匹配；Agent 读、改、grep 到锚定的文件时注入文件上下文 |
| 谁能写进去 | 模型自动接受；PowerContext 的审核在默认权限下，Agent 可以批准自己的提案 | Agent 只能“提议”；进知识包要经过人确认或 PR 审查 |
| 需要什么基础设施 | 常驻进程或服务端、数据库，常常还要嵌入模型和生成模型的凭据 | git 和一个二进制，没有别的 |
| 跨仓库 | 一般按项目或 Scope 隔离 | 一条知识可以同时锚定多个仓库，适合微服务那种一条链路跨好几个仓库的系统 |

两者可以同时使用：记忆工具记录过程，codecairn 保存核实过的结论。

### 1.2 真正的差异点（对照调研结果，已删掉别人做得一样好的）

1. **显式核实记录，跨仓库**：每条知识对每个仓库记一个 `verified` 提交。调研的 13 个项目里，没有一个记录“对照哪个提交核实过”。maat 用文档自己最后一次提交（只支持单仓库），repowise 用记录时间，cognee 用会话发生时的提交，Copilot 让模型重新读一遍引用。
2. **按说法粒度判断过期**：锚点可以挂在具体某条说法上，并带上行文本指纹。代码变了，能区分“碰到了但说法大概还成立”（TOUCHED）和“说法所依据的代码没了”（CHANGED）。这样可以避免“路径一有提交就报警，结果没人看”的问题。
3. **Agent 不能绕过的入库闸**：新知识和重新核实都由 Agent 提议，再由人用单独的命令或 PR 确认。
4. **面向工程场景的知识类型和路由**：SOP、排障、坑和不变量、改动配方、链路地图；用错误码、报错原文、中英混写的现象来路由。
5. **能证明有用**：每次注入都记一条回执，并统计后续是否真的用上；提供离线、不调模型的路由回放，以及带消融对照的基准。

### 1.3 不再当作卖点、只当作基本功能的

- 按路径加载：Claude Code、Kiro、Continue、Cursor 风格的规则都原生支持。我们改成**以 hook 注入文件上下文为主**（读、改、grep、glob 都能触发，也能移植到 Codex），生成的 `.claude/rules` 只作兜底。
- 注入预算：按优先级整条剔除，设硬上限（claude-mem、cognee 都这么做）。
- 自动捕获：不和 claude-mem、cognee 比捕获量，只做“捕获 → 候选卡 → 人确认”。

## 2. 数据模型

知识以 git 为准。条目是 `packs/<包>/references/<id>.md`：YAML frontmatter 加 Markdown 正文。

```yaml
id: svc-auth-signature            # 稳定，不复用
type: ref                         # sop | ref
kind: pitfall                     # op | troubleshoot | change | pitfall | flow | service | data | fact
title: 签名校验在鉴权之前，改顺序会放过未签名请求
status: verified                  # draft | verified | stale | superseded | retired
triggers: [签名校验, signature]    # 原样短语
symptoms: ["返回 170 签名错误"]     # 现象描述，按字二元组覆盖率和数字匹配
anchors:                          # 讲的是哪段代码
  - repo: auth-service
    paths: [internal/auth/**]     # Agent 碰到这些文件时出现
    watch: [internal/auth/**]     # 这些路径变了要复核；省略时等于 paths
    verified: 1a2b3c4d5e6f        # 上次核实时 origin/main 的提交
    claims:                       # 可选：说法粒度的锚点
      - text: 签名校验在 IAM 之前
        file: internal/auth/chain.go
        fingerprint: "chain.Use(VerifySignature)"   # 该文件里唯一的一行原文
verified_at: 2026-12-02
verified_by: agent               # agent | human | agent-proposed+human
supersedes: []
sources: []                       # 可选：{type: commit|transcript|incident, ref, quote}
```

- **兼容旧写法**：`code_paths`、`watch_paths`、`verified_commits` 三个按仓库分组的映射读进来后会被统一成 `anchors`。现有知识库不用迁移。
- **锚点和核实分开**：锚点说“讲的是什么”，`verified` 说“对照哪个版本核实过”。这借鉴自 Graphiti 的“有效时间和记录时间分开”，只是把时间换成了提交。
- **指纹**：取该文件中唯一的一行原文，用原文重新定位，不记行号。这借鉴自 claude-mem 的行锚点，以及 Swimm“宁可让你重选，也不乱猜”的做法。
- **SKILL.md 是生成的**：Agent Skills 规范对 frontmatter 很严格，条目自己的元数据放在条目文件里；SKILL.md 的目录和现象索引由 `index` 生成。

## 3. 新鲜度

| 状态 | 含义 |
|---|---|
| FRESH | 核实以来，watch 路径没有新提交 |
| TOUCHED | 有新提交，但所有指纹还能在文件里唯一找到：说法大概仍成立，有空时复核 |
| CHANGED | 指纹找不到或出现不止一处，或者没写指纹而 watch 路径有新提交：需要复核 |
| GONE | 锚定的文件被删了（会先跟踪重命名） |
| UNKNOWN | 本机没有该仓库、没记 verified、本地找不到那个提交，或者是浅克隆 |

- 只用 git 子进程，带超时、不交互。同一次运行里，一个仓库只 fetch 一次。
- 浅克隆一律报 UNKNOWN，不报 FRESH（maat 和 Swimm 同样处理）。
- 核实永远对照远端主分支，并写明对照的是哪个引用；本地有未推送的改动时单独说明。
- **核实由 Agent 盖章，留证据**：`stamp <id> --note` 要求写复核结论，说法指纹在新提交上仍唯一才放行，结论、提交范围、条目哈希记进 `stamp-log.jsonl`；知识库本身在 git 里，错了可以回退。团队项目里人往往看不懂别人的代码，逐条人工确认只会变成照着 Agent 的结论按 y，所以人工确认是可选项（`stamp.mode: human`：`--note` 只记提议，`confirm` 由人在终端执行）。
- 巡检结果另存成 JSON（`state/freshness.json`），hook 注入提示时直接读，不在热路径上跑 git。

## 4. 运行时：知识怎么到 Agent 手里

| 时机 | 机制 | 内容 |
|---|---|---|
| 提问时 | UserPromptSubmit hook | 按现象和触发词匹配，最多 3 条，每条一行；附上新鲜度，例如“核实于 1a2b3c4，之后 2 个提交触及相关路径” |
| 读、改、grep 到相关文件时 | PostToolUse hook（Read、Edit、Write、Grep、Glob、Bash） | 命中该路径的条目，附锚点状态；同一会话同一条目只出现一次 |
| 没有 hook 的环境 | 生成 `.claude/rules/*.md`（真实文件，不用软链），以及 Agent Skill | 同上，按路径加载 |
| 主动查 | `codecairn find` / `show`，以后加 MCP | 分步展开：先给命中列表，再给摘要，最后给全文 |
| 开发前 | `codecairn brief <路径>` | 这块代码相关的改动配方、坑和不变量，以及它们的新鲜度 |
| 审查时 | `codecairn review [--base]` | diff 涉及的文件 → 相关条目的不变量清单；条目自己的 watch 路径也在这次 diff 里时提示“条目可能要更新” |
| CI | `codecairn check --ci` | PR 改到了已核实条目的 watch 路径时，失败或评论 |

注入文本的规则：
- 写事实，不写命令式（“条目 X 讲的是…，核实于…”），避免被当成提示注入。
- 单次注入有硬上限，默认 900 字符；超出时整条剔除，不截断。
- 不在会话开始时注入带日期或提交号的长文本，因为恢复会话时会原样重放、变得过时。
- hook 出错一律放行，但把失败原因记进账本。

## 5. 模块划分

用 Go 写，发布成一个静态二进制：hook 每次调用约 10ms（同样的逻辑用 Python 写是 50–100ms），安装只需下载一个文件，不需要任何运行时。外部依赖只有一个 YAML 解析库。热路径（hook）只读预编译的 JSON，不跑 git、不调模型。

```
cmd/codecairn/      入口
internal/
  core/             条目模型（Entry、Anchor、Claim，两种锚点写法的统一，保序解析 frontmatter）、
                    工作区和配置、正文解析（速览、坑和不变量、标识符、指纹）
  gitx/             git 端口：fetch、默认分支、触及路径的提交、改动内容、某版本的文件、浅克隆、重命名
  fresh/            新鲜度判断（FRESH / TOUCHED / CHANGED / GONE / UNKNOWN）、stamp、freshness.json
  index/            生成 SKILL.md 目录、编译路由表 JSON
  match/            匹配器：触发词、现象二元组、数字码、路径；纯函数，可解释的打分
  render/           注入文本：事实式措辞、新鲜度说明、按字符预算整条剔除
  ledger/           会话去重、路由日志、各种只追加的日志
  agent/            Agent 适配：把各家 hook 的输入统一成 Event，输出成各家的格式（目前 Claude Code）
  hooks/            hook 处理：事件 → 要注入的文本；出错放行，记进 hook-errors.jsonl
  install/          链接 skill 目录、生成兜底的路径规则
  brief/            brief（动手前）和 review（提交前）
  proposal/         核实：Agent 盖章（默认）或提议 + 人 confirm
  inbox/ distill/   候选卡收件箱；便宜模型抽取候选（从不改知识包）
  report/ evals/    使用统计；离线路由回放
  cli/              参数解析和输出
  testkit/          测试辅助：带远端的临时 git 仓库、临时知识库
```

借鉴来源：端口和实现分开、判断逻辑不做 IO（PowerContext 的 `protocols.py`、“Sans-I/O” 触发器）；适配器统一事件（basic-memory 的 HarnessAdapter、claude-mem 的 cli/adapters）；预算剔除（claude-mem 的 ContextBudget、cognee 的 injection budget）；账本和效果统计（repowise 的 hook stats、PowerContext 的 recurrence：连续 3 次复发触发复审，至少 5 次判定才算效果）。

扩展点：Agent 适配（`agent.Adapter` 接口）、抽取器（`distill.Asker`）。不做插件运行时。

## 6. 存储和配置

- 知识：git 管理的知识包（团队共享、PR 审查）。
- 本地状态：知识库下不进 git 的 `.state/`，里面放路由表、新鲜度、账本、捕获日志、候选卡。不放进插件目录（插件更新会换目录，卸载会删数据）。
- 配置：知识库根目录的 `codecairn.yml`，分层为“用户 → 知识库 → 环境变量”。仓库登记支持 `repos.conf`（`名字 = 路径`，`@名字` 表示项目根目录）。
- 默认不联网、不上报任何数据。

## 7. 证明有用

- 离线触发测试：正例、反例、近似反例，不调模型，进 CI。
- 回放：拿历史上的第一句提问重跑，对比工具调用次数和 token。
- 账本：每次注入的回执，以及 Agent 之后有没有读条目、问题有没有复发。
- 公开基准：照 PowerContext 的做法，并补上它的漏洞：
  - 有“只加一段引导语”的对照组；
  - 报告实际触发了几次注入；
  - 报告成本，不只是 token；
  - 各组同时跑、随机分配；
  - 把生成和维护知识的成本算进去。
- 可以导出成 `claude plugin eval` 的用例，做有和没有 codecairn 的消融对比。

## 8. 分阶段实现

| 阶段 | 内容 |
|---|---|
| 1（已完成） | 和私有原型行为一致，按上面的模块划分重写；新鲜度加 GONE 和浅克隆判断；巡检结果存 JSON，提示里带新鲜度；hook 统一入口，加文件上下文（Read、Edit、Write、Glob）；注入回执记账；`~/kb` 改用它 |
| 2（进行中） | 已完成：说法粒度的锚点和指纹、没写指纹时按正文标识符判断（TOUCHED）；Agent 带结论核实（可选人工 confirm）；`review`、`brief`。待做：`check --ci`；`supersedes`、`retired` |
| 3 | 已完成：示例知识包（`examples/kb`，codecairn 自己的知识）；提示效果统计（提示→打开、提示了没打开、没提示自己打开）。待做：插件安装；Codex、Cursor、AGENTS.md 的生成器；`find/show` 分步展开，以及 MCP；冷启动（从现有文档起草知识包）；公开基准 |

## 9. 有意不做

向量库、托管服务、常驻进程、默认上报；不经人确认就修改正式条目；拦截工具调用来“省 token”（claude-mem 实测，拦截读文件反而让成本上升了 20%）。
