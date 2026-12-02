# codecairn 包的路由回放题

`codecairn --root examples/kb eval` 会逐题检查不调模型的路由。

| # | 类型 | 问题 | 期望 |
|---|---|---|---|
| 1 | 正例 | 想加一个新的 hook 事件要改哪些地方 | 读 add-hook-event |
| 2 | 正例 | 路由打分怎么调，改了权重怎么验证 | 读 tune-routing |
| 3 | 正例 | hook 报错会不会挡住用户的提问 | 读 hook-hot-path |
| 4 | 正例 | Go 正则不支持后顾怎么写词边界 | 读 go-text-handling |
| 5 | 正例 | stamp 会不会把 frontmatter 的注释弄丢 | 读 stamp-preserves-frontmatter |
| 6 | 正例 | 怎么接入 Codex | 读 add-hook-event |
| 7 | 负例 | 写一个 Go 的 LRU 缓存 | 不触发 |
| 8 | 负例 | 今天天气怎么样 | 不触发 |
