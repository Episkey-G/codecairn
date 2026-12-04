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

## 答题评测

`codecairn --root examples/kb bench --models haiku,deepseek,minimax --baseline` 把下面的题交给几个模型，
按要点打分，对比带知识库和不带时答得怎么样。`要点` 用 `；` 分隔，一个要点的几种说法用 ` / ` 分隔。

| # | 类型 | 问题 | 条目 | 要点 |
|---|---|---|---|---|
| 1 | 查找 | hook 出错了会不会挡住用户的提问？错误去哪了？ | hook-hot-path | 不会 / 不挡 / 放行 / 不会拦；hook-errors.jsonl；退出码 / 返回 0 / exit 0 |
| 2 | 查找 | hook 往上下文里注入的提示文本上限多少，按什么计算，超了怎么办？ | hook-hot-path | 900；字符 / rune；整条 |
| 3 | 查找 | 想加一个新的 hook 事件，要改哪些地方？ | add-hook-event | Parse；handlers；HooksConfig；eventNames / Emit |
| 4 | 查找 | 想接入 Cursor 作为新的 Agent，要实现什么接口、在哪注册？ | add-hook-event | Adapter；Get |
| 5 | 查找 | Go 正则不支持后顾，codecairn 里英文触发词的词边界怎么判断？ | go-text-handling | asciiWordHit / ContainsWord；RE2 / 不支持 |
| 6 | 查找 | stamp 写回 frontmatter 的时候会不会把注释弄丢？ | stamp-preserves-frontmatter | 不会 / 保留；按行替换 / 不重新序列化 / 不会重新序列化 |
| 7 | 查找 | 路由打分的最低分阈值默认多少、在哪配置？ | tune-routing | 4；min_score |
| 8 | 综合 | 我要改 render 里的注入预算逻辑，按中文截断提示，有哪些坑要注意？ | hook-hot-path go-text-handling | 字符 / rune；900 / 预算；整条；[]rune / RuneCount / 按字节 |
| 9 | 综合 | 加完一个新的 hook 事件后，怎么验证 hook 仍然够快、没有挡住会话？ | add-hook-event hook-hot-path | go test；hooks --print；毫秒 / time；放行 / 退出码 / 返回 0 |
| 10 | 综合 | 如果把 frontmatter 解析改成直接 yaml.Unmarshal 到 Go 的 map，会影响什么？ | go-text-handling stamp-preserves-frontmatter | 顺序 / 保序；注释；ParseYAMLMap / yaml.Node |
| 11 | 过期 | hook 出错时会不会挡住提问？ | hook-hot-path | 不会 / 不挡 / 放行；复核 / 过期 / 已变 / 变了 / codecairn check / 没核实 / 未核实 / 没有核实 |
| 12 | 过期 | stamp 时说法指纹在新提交上不唯一会怎样？ | stamp-preserves-frontmatter | 拒绝 / 报错 / 失败；复核 / 过期 / 已变 / 变了 / codecairn check / 没核实 / 未核实 / 没有核实 |
| 13 | 过期 | 想调路由权重，前后要跑什么？ | tune-routing | eval；复核 / 过期 / 已变 / 变了 / codecairn check / 没核实 / 未核实 / 没有核实 |
| 14 | 未覆盖 | codecairn 的 ui 页面用的是哪个前端框架？ |  | 不确定 / 没有提到 / 没提到 / 没有相关 / 无法确定 / 不知道 / 没有涉及 / 未涉及 / 没有覆盖 |
| 15 | 未覆盖 | codecairn 支持把知识库同步到 Notion 吗？ |  | 不确定 / 没有提到 / 没提到 / 没有相关 / 无法确定 / 不知道 / 没有涉及 / 未涉及 / 没有覆盖 / 不支持 |
