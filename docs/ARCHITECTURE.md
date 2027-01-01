# codecairn 架构设计

> 2026-12-02 初稿，2026-12-10 按当前实现更新。依据：私有原型（自用两个月、约 430 个会话）的实现和数据，以及对同类工具的调研。

## 1. 定位

**codecairn 是给 AI 编码 Agent 用的、锚定在代码上并经过核实的工程知识层。**

每条知识都写明它讲的是哪个仓库的哪段代码、在哪个提交上核实过。Agent 碰到这段代码时，知识会自己出现；代码变了，它会告诉你具体该复核哪一条说法。知识是 git 里的 Markdown，默认检索只依赖本机索引。SQLite FTS5 随二进制分发。可选增强的接入和数据范围见 [README](../README.md#optional-retrieval)。

### 1.1 和记忆类工具的区别

记忆类工具做的是**记忆**：从对话里提取“发生过什么、决定过什么”，再按相似度召回。codecairn 做的是**工程知识**：排障 SOP、链路地图、模块的坑和不变量、改动配方。这些是读代码读不出来、又必须和代码保持一致的东西。

| 问题 | 记忆类工具 | codecairn |
|---|---|---|
| 一条知识讲的是什么 | 一段从对话里提取的文本 | 一组锚点：仓库、路径、符号、行文本指纹 |
| 怎么知道它过期了 | 靠时间衰减，或者模型拿新对话去对账；记忆和代码版本没有关联 | 对每个仓库记录一个显式的“已核实提交”；git 判断锚点在那之后有没有变化，并指出是哪条说法、哪个指纹失效 |
| 什么时候出现 | 每轮提问做语义召回，或者会话开始时注入 | 提问时按现象匹配；Agent 读、改、grep 到锚定的文件时注入文件上下文 |
| 谁能写进去 | 模型自动接受，或者 Agent 可以批准自己的提案 | AI 可以写，但每条结论都要引用远端主分支上的代码原文，codecairn 逐字核对后才写；改掉已有说法还要第二次独立检查同意；每次写入单独提交、记进 `log.md`，一条命令撤回 |
| 需要什么基础设施 | 常驻进程或服务端、数据库，常常还要嵌入模型和生成模型的凭据 | git 和一个二进制，没有别的 |
| 跨仓库 | 一般按项目或 Scope 隔离 | 一条知识可以同时锚定多个仓库，适合微服务那种一条链路跨好几个仓库的系统 |

两者可以同时使用：记忆工具记录过程，codecairn 保存核实过的结论。

### 1.2 真正的差异点（对照调研结果，已删掉别人做得一样好的）

1. **显式核实记录，跨仓库**：每条知识对每个仓库记一个 `verified` 提交。常见做法是用文档最后一次提交、记录时间或会话发生时的提交，或者让模型重新读一遍引用，都没有记录“对照哪个提交核实过”。
2. **按说法粒度判断过期**：锚点可以挂在具体某条说法上，并带上行文本指纹。代码变了，能区分“碰到了但说法大概还成立”（TOUCHED）和“说法所依据的代码没了”（CHANGED）。这样可以避免“路径一有提交就报警，结果没人看”的问题。
3. **有证据才能入库**：新知识、补充、改正和重新核实默认都由 AI 自己完成，不等人确认；但每一步都要拿代码原文作证，由 codecairn（不是模型）逐字核对，证据不够就搁置而不是写入。每次写入都可撤回，每种自动动作都能单独调成 `off`、`observe`（只记录“本来会怎么做”）或 `auto`。想要人把关的团队可以改回人确认（`stamp.mode: human`、`triage.conflicts: human`）。
4. **面向工程场景的知识类型和路由**：SOP、排障、坑和不变量、改动配方、链路地图；用错误码、报错原文、中英混写的现象来路由。
5. **能证明有用**：每次注入都记一条回执，并统计后续是否真的用上；提供离线、不调模型的路由回放，以及带消融对照的基准。

### 1.3 不再当作卖点、只当作基本功能的

- 按路径加载：主流 Agent 的规则文件都原生支持。我们改成**以 hook 注入文件上下文为主**（读、改、grep、glob 都能触发，也能移植到 Codex），生成的 `.claude/rules` 只作兜底。
- 注入预算：按优先级整条剔除，设硬上限。
- 自动捕获：不比捕获量，只做“捕获 → 候选卡 → AI 对照代码核实 → 写入（可撤回）”，见第 5 节。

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
- **锚点和核实分开**：锚点说“讲的是什么”，`verified` 说“对照哪个版本核实过”，类似“有效时间和记录时间分开”，只是把时间换成了提交。
- **指纹**：取该文件中唯一的一行原文，用原文重新定位，不记行号；拿不准时宁可让人重选，也不乱猜。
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
- 浅克隆一律报 UNKNOWN，不报 FRESH。
- 核实永远对照远端主分支，并写明对照的是哪个引用；本地有未推送的改动时单独说明。
- **核实由 Agent 盖章，留证据**：`stamp <id> --note` 要求写复核结论，说法指纹在新提交上仍唯一才放行，结论、提交范围、条目哈希记进 `stamp-log.jsonl`；知识库本身在 git 里，错了可以回退。团队项目里人往往看不懂别人的代码，逐条人工确认只会变成照着 Agent 的结论按 y，所以人工确认是可选项（`stamp.mode: human`：`--note` 只记提议，`confirm` 由人在终端执行）。
- 巡检结果另存成 JSON（`state/freshness.json`），hook 注入提示时直接读，不在热路径上跑 git。

## 4. 运行时：知识怎么到 Agent 手里

| 时机 | 机制 | 内容 |
|---|---|---|
| 会话开始时 | SessionStart hook（异步，不拖慢会话） | 只复查当前项目仓库锚定的条目，每个仓库 30 分钟内最多 fetch 一次 |
| 会话压缩后 | SessionStart hook，matcher `compact`（同步，只删一个文件） | 清掉这个会话的已提示记录：压缩摘要不保留条目正文，同一条目能再提示一次 |
| 提问时 | UserPromptSubmit hook | 过滤完整的系统提醒，先按触发词和现象召回。BM25 定位小节。触发词未命中时合并 BM25、小节事实 FTS5 和可选向量的排名。证据足够时停止扩搜。多候选可选本机 Ollama 或 Jev 重排。展示后再去重，未命中时最多给三个标题。 |
| 提问后（可选） | 后台进程 + PostToolUse hook | 设了 `route.locate_model` 且触发词没命中时，后台让便宜模型读带行号的全部条目和前几轮对话（每轮只取提问和 Agent 最后的答复），返回条目和行号；Agent 下一次调用工具时补进原文，代替关键词匹配。提问本身不等模型。Agent 没再调工具就答完时，由同步的 Stop hook（`hook answer`，只有 Claude Code）在它停下前补上，只补本会话没给过的条目 |
| 问答服务作答前 | `codecairn recall`（标准输入输出 JSON） | 调用方传问题和最近几轮对话，同步拿到条目、行号、原文和新鲜度。触发词唯一命中、全文关键词也明显指向同一条时直接返回；拿不准或是追问时由 `route.recall_model` 看着条目目录挑，出错或超时退回触发词和关键词。知识库只负责找，答案、会话和实时数据归调用方 |
| 读、改、grep 到相关文件时 | PostToolUse hook（Read、Edit、Write、MultiEdit、Grep、Glob、Bash） | 命中该路径的条目，附锚点状态；同一会话同一条目只出现一次 |
| 会话结束时 | Stop hook | 记下会话位置，供 `distill` 抽取候选 |
| 没有 hook 的环境 | 生成 `.claude/rules/*.md`（真实文件，不用软链），以及 Agent Skill | 同上，按路径加载 |
| 主动查 | `memory search` 和 `memory read` | 先看事实、文件及行号，再按行号展开对应小节。历史提问用 `memory history`，本机交接用 `memory handoff` 与 `memory resume`。 |
| 开发前 | `codecairn brief <路径>` | 这块代码相关的改动配方、坑和不变量，以及它们的新鲜度 |
| 审查时 | `codecairn review [--base]` | diff 涉及的文件 → 相关条目的不变量清单；条目自己的 watch 路径也在这次 diff 里时提示“条目可能要更新” |
| CI（计划中） | `codecairn check --ci` | PR 改到了已核实条目的 watch 路径时，失败或评论 |

以上 hook 在 Claude Code 和 Codex 里行为一致：Claude Code 用插件或 `codecairn hooks --print`，Codex 用 `codecairn hooks install codex`，再在 Codex CLI 里用 `/hooks` 审核信任（Codex 里 `apply_patch` 和命令也会触发文件上下文）。`codecairn doctor` 检查两边是否接好。

注入文本的规则：
- 写事实，不写命令式（“条目 X 讲的是…，核实于…”），避免被当成提示注入。
- 单次注入有硬上限，默认 900 字符；超出时整条剔除，不截断。
- 不在会话开始时注入带日期或提交号的长文本，因为恢复会话时会原样重放、变得过时。
- hook 出错一律放行，但把失败原因记进账本。

## 5. 模块划分

用 Go 写，发布成一个静态二进制：hook 每次调用约 10ms（同样的逻辑用 Python 写是 50–100ms），安装只需下载一个文件，不需要任何运行时。YAML 由 yaml.v3 解析，SQLite 通过 modernc.org/sqlite 编译进二进制，无需 CGO。默认的提问与文件钩子读取本地索引。提问可选启用本机 Ollama 和托管 Jev。

```
cmd/codecairn/      入口
internal/
  core/             条目模型（Entry、Anchor、Claim，保序解析 frontmatter）、工作区和配置、
                    按仓库归属选知识库、按项目自动建知识包
  gitx/             git 端口：fetch、默认分支、触及路径的提交、改动内容、某版本的文件、浅克隆、重命名
  fresh/            新鲜度判断（FRESH / TOUCHED / CHANGED / GONE / UNKNOWN）、freshness.json、桌面通知
  index/            生成 SKILL.md 目录、编译路由表 JSON
  match/            匹配器：触发词、现象二元组、数字码、路径；纯函数，可解释的打分
  render/           注入文本：事实式措辞、新鲜度说明、按字符预算整条剔除
  ledger/           会话去重、路由日志、各种只追加的日志
  agent/            Agent 适配：把 Claude Code 和 Codex 的 hook 输入统一成 Event，再输出成各家的格式
  hooks/            hook 处理：事件 → 要注入的文本；出错放行，记进 hook-errors.jsonl
  install/          链接 skill 目录、生成兜底的路径规则
  scaffold/ rename/ 新知识库和新条目的骨架；条目改 id（旧 id 进 aliases）
  brief/            brief（动手前）和 review（提交前）
  proposal/         核实：Agent 带结论盖章（默认）或提议 + 人 confirm
  claim/            认不出归属的仓库：同组织归到认它的库，新组织新建一个库
  distill/ inbox/   从会话抽候选事实（便宜模型）；候选卡
  triage/           分诊：去重、对照代码核实后补充、改正、新建条目，或搁置、归档；reverify 复核过期条目；memory 核对 Agent 自带的记忆
  agentmem/         读 Claude Code 自动记忆、Codex 记忆，对应到知识库登记的仓库
  decide/           自动动作的档位（off / observe / auto）和决策账本
  feedback/ gaps/   用得不好的情况（该用没用、用错、条目说错）；知识缺口
  tune/ expand/     按真实提问补触发词（0 token）；可选的离线扩写问法
  lint/ doctor/     知识库结构体检；安装和配置自检
  evals/ bench/     离线路由回放和留出题；多模型答题评测
  report/ effect/   使用统计；“知识库帮了多少”的前后对比
  llm/ secrets/     模型调用（Claude 订阅、OpenAI 兼容服务商）；API 密钥本地保存
  schedule/         每日巡检和周摘要（launchd / systemd / cron）
  ui/ status/       本机网页 `codecairn ui`；一屏状态
  cli/              参数解析和输出
  testkit/          测试辅助：带远端的临时 git 仓库、临时知识库
```

设计原则：端口和实现分开、判断逻辑不做 IO；适配器统一事件；注入按预算剔除；账本和效果统计（连续 3 次复发触发复审，至少 5 次判定才算效果）。

扩展点：Agent 适配（`agent.Adapter` 接口）、抽取器（`distill.Asker`）、模型服务商（`codecairn.yml` 的 `models`）。不做插件运行时。

### 5.1 自动维护流水线

人不在场时知识也要能长、能改、能发现过期。每日巡检（`codecairn schedule`）依次做：

1. **认领**：会话发生在哪个知识库都不认的仓库里时只记下来；巡检时同组织的归到认它的库，新组织（比如个人 GitHub）在旁边新建一个知识库（`auto_kb`，默认开）。新项目第一次有条目时自动建一个知识包。
2. **巡检**：`check --all`（每个仓库 fetch 一次，0 token）和 `lint`。
3. **沉淀**（`--distill` 时）：`distill` 用便宜模型从新会话抽候选事实；`triage` 逐条分诊：重复和过期的合并或丢弃，代码支持的补进条目，代码证明错了的说法在第二次独立检查同意后改掉，代码说不清的矛盾记在条目末尾“有出入”里，新主题建新条目或草稿。操作类和运行时的事实只在来源会话里真的跑过并成功时才写。
4. **复核**：`reverify` 按使用频率复核代码变了的条目，能确认的重新盖章，能改正的只改那一句；引用对不上时重取一次；第一遍定不下来的换更强的模型（`reverify.second_model`）再看一遍，可以一次改多处，还拿不准的留给人。
   同一步还核对 Agent 自带的记忆（`memory check`）：Claude Code 自动记忆和 Codex 记忆里讲代码、对应到本库仓库的笔记，对照远端主分支判断还对、已过时还是核对不了。判过时要引用逐字核对、引用的文件本地没有未合并改动、独立复核确认矛盾。`memory.mode: observe`（默认）只记结果，`auto` 在过时笔记后面加一段带日期和依据的说明（原文不动，`memory undo` 删掉）。不另造记忆，只给已有的记忆加一层核实。
5. **整理**（`organize`，借鉴 Knowledge Wiki 的 organizer）：给条目多的包写按业务领域分组的首页 `packs/<包>/OVERVIEW.md`（网页分类页顶部的“从哪看起”）；正文超过 8000 字的条目在速览后写一节“当前结论”（只留正文里原样出现的具体值，人写了就不动）；`lint` 里锚定同一处代码的条目对让模型判断，重复或一篇包含另一篇的自动合并（旧 id 进 aliases、引用跟着改，被并的那篇锚定了更多代码时不合并），说法矛盾的列进体检和周摘要。每样先比对输入摘要（`.state/organize.json`），没变不调模型。`organize.mode: auto`（默认）/ `observe` / `off`。
6. **调优**：`tune` 按真实提问补触发词（回放不回退才写）；`feedback` 记录用得不好的情况并变成候选卡；`gaps` 找反复被问却没有条目的主题，模型连同提问之后的会话看一遍：不是在问知识的不再列出，会话里有答案的写成候选卡交给分诊（`state/gap-reviews.jsonl`）。
7. **远程同步**默认关闭。在知识库目录运行 `codecairn sync on`，将当前分支、上游和推送地址摘要保存在本地 Git 配置 `codecairn.syncTarget`。巡检成功且体检无错误时，向该上游推送分支上所有待推送提交。同步不暂存文件、不自动合并、不强推。使用 `codecairn sync status` 查看目标，`codecairn sync now` 立即推送，`codecairn sync off` 关闭。

开了 `--distill` 时定时器每小时触发一次：到设定时间做上面的完整巡检，其余时间只处理排队的候选和过期条目（`schedule.Drain`），和巡检用同一把锁，没有排队的不调模型。分诊和复核每天合计的花费上限是用户配置里的 `triage.max_usd_per_day`（默认 $2，本机所有知识库一起算）；条目有未提交改动、模型调用失败时不记成处理过，留在队列里。

每次修改知识条目都会在知识库里生成单独的提交加一行 `log.md`，`triage undo` / `reverify undo` / `tune undo` 撤回。每种自动动作都有档位：`observe` 时只把“本来会怎么做”和规则版本记进 `.state/decisions.jsonl`，人在 `codecairn decisions` 或 UI 里标同意率，够了再改成 `auto`。每周一条摘要通知说做了什么。

### 5.2 本机网页

`codecairn ui` 是嵌在二进制里的本机网页（只监听 127.0.0.1，没有数据库）：布局：左边是带名字的页面导航和文件树（按分类和主题，或按代码目录；收起后只剩图标），中间标签页，右边是当前条目的链接、大纲和来源。首页上面四张数字卡片（条目数、和代码一致的比例、要你处理的、24 小时提示次数），下面按分类列先看哪些条目；另有关系图谱、条目表、修改记录、体检（按处理到哪一步分组，默认列需要人处理的）、使用情况和效果、模型和服务商配置、每次分诊的花费上限（写回 `codecairn.yml`，注释不动）。前端没有构建步骤和第三方库：`web/app.js` 是页面，`md.js` 渲染正文，`graph.js` 画图谱。条目之间的链接在浏览器里从正文算出来：正文提到另一条的 id 或旧名就算一条。由没有终端的 Agent 启动时只读。

## 6. 存储和配置

- 知识：git 管理的知识包（团队共享；AI 的每次写入都是单独提交，可以审、可以撤回）。
- 本地状态：知识库下不进 git 的 `.state/`，里面放路由表、新鲜度、账本、捕获日志、候选卡。不放进插件目录（插件更新会换目录，卸载会删数据）。
- 配置：知识库根目录的 `codecairn.yml`，分层为“用户 → 知识库 → 环境变量”。仓库登记支持 `repos.conf`（`名字 = 路径`，`@名字` 表示项目根目录）。
- 多个知识库：用户配置 `~/.config/codecairn/config.yml` 的 `workspaces` 登记；会话按所在 git 仓库的归属（登记过的仓库、远端的组织）选库，工作和个人的知识不会混。
- 默认不上报任何数据。巡检只对登记的仓库做 git fetch；联网模型功能包括沉淀、复核、答题评测，以及显式启用的 Jev、模型定位（`route.locate_model`）和服务端召回（`route.recall_model`）。提问日志留在本机 `.state/`，`route.log_prompts: off` 关闭原文记录，不能用来禁用远程判断。

## 7. 证明有用

- 离线触发测试：正例、反例、近似反例，不调模型，进 CI。
- 回放：拿历史上的第一句提问重跑，对比工具调用次数和 token。
- 账本：每次注入的回执，以及 Agent 之后有没有读条目、问题有没有复发。
- 留出题：`eval harvest` 从真实提问里固定抽五分之一，`tune` 从不拿它们调。
- 效果对比：`codecairn effect` 读本机会话记录，把装之后的同类提问和装之前比（动手前读代码的步数、耗时、token、被纠正的比例），扣掉无关提问的同期变化，给出区间。
- 答题评测：`codecairn bench` 让几个模型在有和没有知识库时答同一批题，按要点打分，比效果和花费。
- 公开基准，要求：
  - 有“只加一段引导语”的对照组；
  - 报告实际触发了几次注入；
  - 报告成本，不只是 token；
  - 各组同时跑、随机分配；
  - 把生成和维护知识的成本算进去。
- 可以导出成 `claude plugin eval` 的用例，做有和没有 codecairn 的消融对比。

## 8. 分阶段实现

| 阶段 | 内容 |
|---|---|
| 1（已完成） | 和私有原型行为一致，按上面的模块划分重写；新鲜度加 GONE 和浅克隆判断；巡检结果存 JSON，提示里带新鲜度；hook 统一入口，加文件上下文；注入回执记账 |
| 2（已完成） | 说法粒度的锚点和指纹、没写指纹时按正文标识符判断（TOUCHED）；Agent 带结论核实（可选人工 confirm）；`review`、`brief`；会话开始时复查；按时间老化代码查不到的前提 |
| 3（已完成） | 示例知识包（`examples/kb`）；提示效果统计；Claude Code 插件；Codex hook；每日巡检和周摘要；`codecairn ui`；按仓库归属选库、自动建库和知识包；自动维护流水线（第 5.1 节）和档位；`doctor`、`gaps`、`tune`、`effect`、`bench`、第三方模型 |
| 4（待做） | `check --ci`；`supersedes`、`retired` 的完整流程；Cursor、AGENTS.md 的生成器；`find/show` 分步展开和 MCP；冷启动（从现有文档起草知识包）；公开基准；命令行和网页的英文界面 |

## 9. 有意不做

向量库、托管服务、常驻进程、默认上报；没有代码原文作证据就修改条目，或让模型凭自己判断整条重写；拦截工具调用来“省 token”（拦截读文件反而会让成本上升）。
