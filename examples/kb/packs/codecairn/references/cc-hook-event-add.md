---
name: 新增 hook 事件
title: 加一个新的 hook 事件，或接一个新的 Agent（Codex、Cursor）
type: sop
kind: change
status: verified
verified_at: 2026-12-02
triggers: [加 hook, 新的 hook 事件, 新增 hook, 接入 Codex, 接入 Cursor, Agent 适配, Adapter, HooksConfig, hooks --print, PreToolUse, SessionStart]
anchors:
  - repo: codecairn
    paths: [internal/agent/**, internal/hooks/**, internal/cli/cli.go]
    verified: bfc6e7dd587f
    claims:
      - text: Agent 适配是一个接口
        file: internal/agent/agent.go
        fingerprint: "type Adapter interface {"
      - text: 事件到处理函数的映射在 hooks.handlers
        file: internal/hooks/hooks.go
        fingerprint: "var handlers = map[string]func(*core.Workspace, *agent.Event) string{"
      - text: settings.json 的片段由 HooksConfig 生成
        file: internal/agent/agent.go
        fingerprint: "func HooksConfig(command string) any {"
---

> **速览**：新事件改四处：`agent` 里解析输入、`hooks.handlers` 里加处理函数、`agent.HooksConfig` 里加配置片段、`cli` 的 `hook` 子命令接受新名字；新 Agent 则实现 `agent.Adapter` 并在 `agent.Get` 里注册。

## 要改的地方（按顺序）

1. **解析输入**：`internal/agent/agent.go` 的 `Claude.Parse` 加一个 `kind` 分支，把这个 Agent 的输入统一成 `Event`（`Text` 给文本匹配用，`Files` 给路径匹配用）。新 Agent：写一个实现 `Adapter`（`Parse`、`Emit`）的类型，在 `Get` 里按名字返回。
2. **处理函数**：`internal/hooks/hooks.go` 写 `onXxx(ws, ev) string`，加进 `handlers`。守住 cc-hook-hot-path 里的约束：不跑 git、出错放行、按字符预算。
3. **输出格式**：要往上下文里注入时，`Claude.Emit` 的 `eventNames` 里加上这个事件对应的 `hookEventName`。
4. **配置片段**：`agent.HooksConfig` 加上新事件，`codecairn hooks --print` 才会打出来。
5. **CLI**：`internal/cli/cli.go` 里 `hook` 子命令把新名字传给 `hooks.Run`（目前不校验名字，`handlers` 里没有的会被忽略）。
6. **测试**：`internal/hooks/hooks_test.go` 加用例，用 `hook(t, kind, payload, root)` 驱动。

## 容易漏的

- 只加了处理函数、没加 `HooksConfig`：用户照 `hooks --print` 配置后，新事件永远不会被调用。
- 新事件的 `Emit` 没有对应的 `hookEventName`：Claude Code 会忽略输出。
- 新事件也要接到 Codex：`agent.Codex` 和 `agent.CodexHooksConfig` 是另一份（Codex 没有 InstructionsLoaded；改文件走 `apply_patch`，读文件走命令）。
- `codecairn doctor` 会查 hook 有没有配重复、Codex 的有没有带 `--agent codex`：新加的配置方式也要让它认得。

## 怎么验证

- `go test ./internal/hooks/ ./internal/cli/`。
- 本机：`echo '<事件 JSON>' | codecairn hook <新事件>`，看输出是不是合法 JSON；再 `codecairn hooks --print` 确认片段里有它。
