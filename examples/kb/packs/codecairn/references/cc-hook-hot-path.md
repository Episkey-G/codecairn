---
name: hook 热路径约束
title: hook 热路径的约束：永远放行、不跑 git、按字符预算注入
type: ref
kind: pitfall
status: verified
verified_at: 2026-12-02
triggers: [hook, render, 注入的提示, 提示文本上限, hook 报错, 挡住提问, 热路径, hook 耗时, hook-errors, additionalContext, 注入预算, 去重, SeenFilter, fail-open]
symptoms:
  - hook 出错时用户的提问被拦下
  - hook 每次调用变慢
anchors:
  - repo: codecairn
    paths: [internal/hooks/**, internal/render/**, internal/ledger/**]
    verified: 660c3f2e7b02
    claims:
      - text: hook 出错和 panic 都被吞掉，只记进账本
        file: internal/hooks/hooks.go
        fingerprint: "if r := recover(); r != nil && ws != nil {"
      - text: 注入文本按字符预算整条剔除
        file: internal/render/render.go
        fingerprint: "budget := limit - runes(head) - runes(foot) - 2"
      - text: 同一会话同一条目只提示一次
        file: internal/ledger/ledger.go
        fingerprint: "func SeenFilter(ws *core.Workspace, sessionID string, keys []string) []string {"
---

> **速览**：hook 每次提问、每次工具调用都会跑，必须快、必须放行。`hooks.Run` 吞掉所有错误和 panic，只记进 `state/hook-errors.jsonl`，退出码永远是 0；默认使用本地路由、小节索引与新鲜度记录。

## 不变量

- **hook 不能挡住会话**：`hooks.Run` 解析失败直接返回，处理中的错误和 panic 都记进 `hook-errors.jsonl`；`cli` 的 `hook` 子命令永远返回 0。Claude Code 里 hook 退出码为 2 会拦下提问，所以任何新代码路径都不能让 hook 非零退出。
- **默认走本机检索**。提问可选本机 Ollama 和托管 Jev，服务不可用时保留本地结果。新鲜度由 `check --all` 预先计算。
- **注入文本按字符计预算，整条剔除**：`render.Hint` 用字符（不是字节）计算，默认 900；预算外的条目不展示，也不标记已见。
- **同一会话同一条目或小节版本只提示一次，读和改分开去重**：`ledger.SeenFilter`；修改文件时用 `<id>@edit` 作为去重键，所以先读后改时还会再提示一次（带 brief/review 的用法）。
- **注入写事实，不写命令式**：措辞以“条目 X 讲的是…”为主，避免被当成提示注入。

## 怎么查证

- `go test ./internal/hooks/`：`TestHookFailsOpen`、`TestPromptHintOncePerSession`、`TestToolHookReadEditAndWorktree`。
- 计时：`echo '{"prompt":"写一个 LRU 缓存"}' | time codecairn hook prompt`，应在十几毫秒内。
