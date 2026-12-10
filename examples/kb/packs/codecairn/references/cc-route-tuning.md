---
name: 路由打分调参
title: 调不调模型的路由打分：改权重、阈值或触发词前后都跑 eval
type: sop
kind: change
status: verified
verified_at: 2026-12-02
triggers: [路由打分, 最低分阈值, 调路由, 调阈值, 权重, min_score, 触发词, 路由漏了, 匹配不到, 误命中, codecairn eval, 路由回放, ScoreEntry]
anchors:
  - repo: codecairn
    paths: [internal/match/**, internal/evals/**]
    verified: 660c3f2e7b02
    claims:
      - text: 触发词权重按有效长度（中文一个字算 2）计算
        file: internal/match/match.go
        fingerprint: "w := 1.5 + math.Min(float64(effLen(tn)), 12)/4.0"
      - text: 拆开的触发词两半最多隔 16 个字符
        file: internal/match/match.go
        fingerprint: "const SplitWindow = 16"
---

> **速览**：先分清是“条目缺触发词”还是“打分规则有问题”。缺触发词就改条目的 `triggers`（不碰代码）；改打分规则（`match.ScoreEntry`、阈值）之前和之后都跑 `codecairn eval`，确认没有把别的题改坏，反例仍然不命中。

## 要改的地方（按顺序）

1. **复现**：`codecairn find "<那句提问>"` 看分数和依据；`codecairn gaps` 里“路由漏了”一节、`codecairn report` 里“没提示却被打开”列出的条目，就是路由漏掉的。
2. **先补触发词**：先看 `codecairn tune` 有没有提议（它从真实提问里挑短语，回放 evals.md 不回退才提议）；没有就在条目 frontmatter 的 `triggers` 里自己加用户真实会说的短语，`codecairn index` 后再 `find`。大多数漏路由到这一步就解决了。
3. **再动打分**：`internal/match/match.go` 的 `ScoreEntry`（触发词权重、片段八折、拆分七折、短提问覆盖奖励、现象、标题）；阈值在配置的 `route.min_score`（默认 4）。
4. **加回归题**：把那句提问加进包的 `evals.md`（`| # | 类型 | 问题 | 期望 |` 表），正例写“读 <条目 id>”，反例写“不触发”。
5. **回放**：改前改后各跑一次 `codecairn eval`（每个知识库都跑），通过数不能下降，反例不能被命中。

## 容易漏的

- 只看正例不看反例：放宽打分后，“写一个 LRU 缓存”“今天天气怎么样”这类无关提问开始命中。
- 中文长度按字节算：`effLen` 中文一个字算 2，换成 `len` 会让中文触发词权重翻三倍（UTF-8 一个汉字 3 字节）。中文按字二元组、词边界手工判断这些写法见 [Go 文本处理的坑](cc-go-text.md)。
- 拿留出题调参：`holdout.md` 是 `eval harvest` 留出的真实提问，只用来看效果，别照着它补触发词，否则它的通过率就不再说明问题。

## 怎么验证

- `go test ./internal/match/ ./internal/evals/`。
- `codecairn --root examples/kb eval`，以及你自己的知识库 `codecairn eval`。
