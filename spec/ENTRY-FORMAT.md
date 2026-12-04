# 条目格式

一个条目是 `packs/<包>/references/<id>.md`：YAML frontmatter 加 Markdown 正文。条目是地图，不是代码：写路径、函数名、命令，不大段贴代码；单条 150 行以内。

## frontmatter

```yaml
name: 短名，10 字左右（列表、搜索、分组里显示；没写时显示 title）
title: 一句话说清这条讲什么（会出现在提示、brief、review 里）
type: sop | ref
kind: op | troubleshoot | change | pitfall | flow | service | data | fact
status: draft | verified | stale | superseded | retired
verified_at: 2026-12-02
triggers: [短语, 报错原文片段, 命令名]      # 原样出现在提问里就命中；越具体越好
symptoms:                                  # 排障类写现象，按字二元组覆盖率和数字码匹配
  - 返回 RetCode 170
anchors:                                   # 这条知识讲的是哪段代码
  - repo: 仓库登记里的名字
    paths: [src/auth/**]                   # Agent 读写这些文件时提示；brief/review 按它找条目
    watch: [src/auth/chain.go]             # 这些文件变了要复核；省略时等于 paths
    verified: 1a2b3c4d5e6f                 # 核实时远端主分支的提交（stamp / confirm 自动写）
    claims:                                # 可选：说法锚点，判断过期精确到“哪条说法的依据变了”
      - text: 签名校验在 IAM 之前
        file: src/auth/chain.go            # 自动加入 watch
        fingerprint: "chain.Use(VerifySignature)"   # 该文件里唯一的一段原文；用 codecairn fingerprint 检查
verified_by: agent | human | agent-proposed+human   # stamp / confirm 自动写
unverifiable: [本机验证不到、要提醒用户的前提]
supersedes: [被这条取代的旧条目 id]
aliases: [改名前用过的 id]                  # codecairn mv 自动写；旧 id 照样能 check、stamp、find
scope: global                               # 可选：按提问提示时不限仓库；默认只在锚定仓库的目录里提示
```

**作用域**：按提问提示时，有锚点的条目只在当前目录落在某个锚定仓库的本地路径（`repos.conf` 登记）里时参与匹配；没有锚点或写了 `scope: global` 的条目在本库负责的所有目录里都参与。范围外本来会命中的条目不注入，只在 `route-log.jsonl` 里记成 `out_of_scope`。读写文件触发的提示本来就按仓库匹配，不受影响。

旧写法 `code_paths` / `watch_paths` / `verified_commits`（按仓库分组的映射）同样支持。

## 命名

一个条目有三个名字，各管一件事：

| 字段 | 给谁看 | 写法 |
|---|---|---|
| id（文件名） | 机器、链接、日志 | `<前缀>-<对象>-<主题>`，小写英文和连字符，不超过 32 个字符，定下来尽量不改 |
| name | 人扫列表、搜索 | 10 字左右的名词短语，不带标点：`网关 Pod 结构`、`产品改名` |
| title | hook 提示、brief、review | 一句话说清范围和结论，60 字以内 |

id 的规则：

- **前缀**是包的系统代号，每个包一个，跨包唯一：提示里只出现 id 时也能一眼看出是哪个系统。
- **对象**是条目讲的那个东西（服务、表、业务对象、仓库），从包的词表里选；界面按它分组。
- **主题**用名词，操作类用动作结尾，同一类动作用同一个词：`product-rename`、`backend-add`、`api-offline`。
- 不写类别（flow、pitfall：kind 已经在 frontmatter 里，改类别时 id 会变成错名），不写日期、版本号、人名、工单号。

前缀和词表写在 `codecairn.yml`。写了前缀的包，`lint` 按规范检查，`new` 拦下不合规范的 id（`--force` 放行）；没写的包只检查字符：

```yaml
naming:
  max_len: 32
  packs:
    payments:
      prefix: pay
      subjects: {refund: 退款, ledger: 账本, gateway: 支付网关}
```

改名用 `codecairn mv <旧id> <新id> [--name 短名]`，批量用 `codecairn mv --map 清单 [--dry-run]`（每行 `旧id 新id [短名]`，新旧相同时只改短名）：改文件名，旧 id 写进 `aliases`，包里所有 Markdown（正文、SKILL.md、evals.md、frontmatter 里的 supersedes）对旧 id 的引用改成新 id，重建目录、路由表和兜底规则，知识库是 git 仓库时提交一次，`git revert` 整体撤回。日志里的历史 id 不改写：`check`、`stamp`、`find`、界面和报表都把旧 id 解析到新条目。

## 各类条目的正文

| kind | 用途 | 正文结构 |
|---|---|---|
| op | 照着做的操作 | 速览 → 前提 → 步骤 → 验证 → 回滚 |
| troubleshoot | 按现象排查 | 速览 → 现象 → 按断点排查 → 怎么查证 |
| **change** | 改动配方：做某类常见改动要动哪些地方 | 速览 → 要改的地方（按顺序，每处写文件和函数）→ 容易漏的 → 怎么验证 |
| **pitfall** | 坑和不变量：改这块代码前必须知道的约束 | 速览 → `## 不变量`（每条一行，可直接当检查项）→ 为什么（来历、事故）→ 怎么查证 |
| flow | 跨服务的链路 | 速览 → 每一跳（写入方、入口函数）→ 不变量和坑 → 常见断点 |
| service | 一个服务 | 速览 → 职责 → 入口文件和关键函数 → 配置、部署、日志 |
| data | 表、集合、字段 | 速览 → 字段含义和取值 → 坑 |
| fact | 现状事实 | 速览 → 事实 → 怎么查证 → 什么时候会变 |

约定：

- 开头一行 `> **速览**：…`，一两句话给结论。hook 提示、`brief`、`review` 都会引用它。
- “坑”和“不变量”写在标题含 **不变量 / 坑 / 已知问题** 的小节里，每条一个顶层列表项；以 `**加粗结论**：说明` 开头时，`brief` 和 `review` 只显示加粗部分。
- 不变量写成能检查的句子：“签名校验必须在 IAM 之前”，而不是“注意签名校验”。
- 每个结论都要能查证：给出文件和函数、命令、日志入口或提交。推断要写明是推断。
- 不写凭据、token、生产数据样本，只写去哪里取。

## 新鲜度怎么判

代码有新提交触及 watch 路径时：

- 写了 `claims`：所有指纹都还能在新代码里唯一找到 → **TOUCHED**（大概仍成立，不弹通知）；任何一个找不到或不唯一 → **CHANGED**，并指出是哪条说法。
- 没写 `claims`：看新提交的改动内容（改动行和所在函数）有没有出现正文反引号里提到的标识符（驼峰、带下划线、全大写常量这类够特别的名字）。没出现 → TOUCHED；出现 → CHANGED，并列出碰到的标识符。
- 文件被删或重命名 → CHANGED 或 GONE。

所以正文里把关键函数、字段、配置项用反引号写出来，判断就更准；最重要的几条说法再加 `claims`。

`unverifiable` 里的前提（生产现状、手工操作的步骤）git 判断不了，只能按时间老化：`verified_at` 超过 `fresh.unverifiable_days`（默认 180 天）时，提示、`check` 和每日巡检都会说“代码查不到的前提很久没复核”，Agent 应该请用户确认。人确认后 `codecairn stamp <id>` 刷新日期。

什么时候判断：每日巡检（`codecairn schedule`）全量判断；会话开始时，异步 hook 只对当前项目相关的仓库再判断一次（同一仓库 30 分钟内只 fetch 一次，`fresh.session_fetch_minutes`），这个会话后面的提示用的就是最新状态。

用时修正：提示里说某条 CHANGED 时会给出 `codecairn check <id>` 和 `stamp <id> --note` 的用法。Agent 正好要用这条时顺手复核，只修用到的那条，修完下一个会话直接受益。

## 入包和复核

0. 用 `codecairn new <包>/<id> --kind <类别> --repo <仓库> --path <路径>` 生成模板：frontmatter 和对应类别的小节都给好，`verified` 自动填远端主分支的当前提交，状态是 draft。
1. 对照远端主分支的代码核实每一条（`git show origin/<主分支>:<路径>`，不用本地工作区）。
2. 填好 `anchors`；要加说法锚点时，先用 `codecairn fingerprint 仓库:路径 "原文"` 确认这段原文唯一。
3. Agent 复核完运行 `codecairn stamp <id> --note "看了哪些改动、结论"`：直接生效，`verified_by: agent`，结论和提交范围记进 `stamp-log.jsonl`，要撤回就在知识库的 git 里回退。说法指纹在新提交上找不到或不唯一时拒绝，要先改条目。知识库设 `stamp.mode: human` 时只记提议，由人在终端里 `codecairn confirm`（提议之后条目再改，确认会被拒绝）。人自己核实时可以直接 `codecairn stamp <id>`（要在终端里执行）。
4. `codecairn index` 重建索引，用 `codecairn find` 试一下触发词能不能命中。

新建条目和每次核实都会往知识库根目录的 `log.md` 追加一条（`## [日期] 动作 | 条目 | 谁`，下面是复核结论和提交范围）。它进 git，多人共用知识库时，谁在哪天核实了什么，拉下来就能看到；`state/` 下的 `stamp-log.jsonl` 不进 git，只在本机。`log_file: -` 关闭。
