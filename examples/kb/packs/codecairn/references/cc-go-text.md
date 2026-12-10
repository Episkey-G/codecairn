---
name: Go 文本处理的坑
title: Go 里处理中文、正则和 YAML 的坑：没有前瞻后顾、按字符计数、保序解析
type: ref
kind: pitfall
status: verified
verified_at: 2026-12-02
triggers: [Go 正则, 不支持后顾, lookbehind, 前瞻, 词边界, 中文截断, 按中文截断, 按字符计, rune, 字节, YAML 顺序, 保序, frontmatter 解析, 冒号被当成映射]
anchors:
  - repo: codecairn
    paths: [internal/core/**, internal/match/**]
    verified: 660c3f2e7b02
    claims:
      - text: 词边界判断是手工实现的
        file: internal/core/sections.go
        fingerprint: "func ContainsWord(text, word string) bool {"
      - text: 截断按字符
        file: internal/core/sections.go
        fingerprint: "func Truncate(s string, limit int) string {"
      - text: frontmatter 用保序的方式解析
        file: internal/core/yamlval.go
        fingerprint: "func fromNode(n *yaml.Node) any {"
---

> **速览**：Go 的 `regexp`（RE2）不支持 `(?<!…)`、`(?=…)`，词边界、数字码、疑似密钥都要手工判断；字符串是字节，截断和预算要按字符（rune）；frontmatter 要保序解析，旧写法锚点的顺序取决于书写顺序。

## 不变量

- **正则里不能写前瞻和后顾**：词边界用 `core.ContainsWord`（标识符）、`match` 里的 `asciiWordHit`（英文触发词）；数字码用 `Numbers` 先取整段数字再看前后字符；疑似密钥用 `distill.Redact` 里对整段字母数字串的判断。
- **截断、预算、拆分一律按字符**：用 `core.Truncate`、`core.Head`、`utf8.RuneCountInString`；中文触发词拆成两半用 `[]rune`。按字节切会切坏汉字，也会让 900 字符的注入预算缩水到三分之一。
- **frontmatter 保序解析**：`core.ParseYAMLMap` 经 `yaml.Node` 转成保序的 `*core.Map`，不要直接解到 Go 的 map（顺序会乱，旧写法锚点的顺序会变）。
- **没加引号、含“: ”的文字会被 YAML 当成映射**：`core.PyStr` 把这种映射还原成 `键: 值` 的原文（如 `RetCode 240 Permission error [Channel: <域名>]`）；写条目时最好给这类文字加引号。
- **中文匹配按字二元组**：`match.Bigrams` 中文取相邻两字、英文数字取整词；中文字符范围是 U+4E00–U+9FFF。

## 怎么查证

- `go test ./internal/core/ ./internal/match/`：`TestUnquotedColonInListIsRecovered`、`TestSectionsPointsSummaryIdentifiers`、`TestTriggerWordBoundary`。
