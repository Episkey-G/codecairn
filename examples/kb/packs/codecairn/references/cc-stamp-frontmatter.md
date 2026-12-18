---
name: stamp 只改指定行
title: stamp 只改 frontmatter 里的指定行，从不重新序列化 YAML
type: ref
kind: pitfall
status: verified
verified_at: 2026-12-02
triggers: [stamp, 说法指纹, 指纹不唯一, 刷新核实提交, 注释弄丢, frontmatter 的注释, frontmatter 被改, verified_commits, verified_at, verified_by, 注释丢了, frontmatter 被改乱, stampLegacy, setKey, confirm]
anchors:
  - repo: codecairn
    paths: [internal/fresh/stamp.go, internal/proposal/**]
    verified: 660c3f2e7b02
    claims:
      - text: 旧写法只在 verified_commits 区块里替换
        file: internal/fresh/stamp.go
        fingerprint: "func stampLegacy(front, name, head string) (string, bool) {"
      - text: verified_at、verified_by 按行替换或追加
        file: internal/fresh/stamp.go
        fingerprint: "func setKey(front, key, value string) string {"
---

> **速览**：未修改行的注释、顺序和引号保留。`setKey` 覆盖整行时会丢掉该行尾注。`fresh.Stamp` 只按行替换 `verified` 提交号和 `verified_at`/`verified_by`，从不把 YAML 解析后再写回去。

## 不变量

- **不重新序列化 YAML**：解析只用来读；`stampLegacy` 和 `stampAnchor` 保留提交号后的注释。`setKey` 会替换 `verified_at` 和 `verified_by` 的整行，说明请写在独立行。
- **旧写法只改 `verified_commits:` 区块里的行**：`code_paths` 写在前面时，同名仓库的那一行不能被误改（`TestStampLegacyOnlyTouchesVerifiedCommitsBlock`）。
- **说法指纹在新提交上对不上就拒绝 stamp**：`fresh.PlanStamp` 在要刷到的提交上数指纹，不唯一就报错，要求先改条目。
- **confirm 用的是提议时记下的提交和条目哈希**：`proposal.Confirm` 不重新解析远端主分支；条目在提议之后被改过就拒绝，要重新提议。
- **直接 stamp 和 confirm 要求终端**：`proposal.RequireHuman`；配置 `stamp.require_tty: false` 才能关。

## 怎么查证

- `go test ./internal/fresh/ ./internal/proposal/`。
