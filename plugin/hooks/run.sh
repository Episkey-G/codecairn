#!/bin/sh
# codecairn 插件的 hook 入口：找到 codecairn 二进制，把事件交给 `codecairn hook <事件>`。
# 找不到二进制或出错时一律以 0 退出：hook 不能挡住会话。
# session 事件只在需要修复时说话（没装二进制、没设默认知识库），平时不占上下文。
kind="$1"

find_bin() {
  for c in "$CODECAIRN_BIN" "$(command -v codecairn 2>/dev/null)" "$HOME/.local/bin/codecairn" "$HOME/go/bin/codecairn"; do
    if [ -n "$c" ] && [ -x "$c" ]; then
      echo "$c"
      return 0
    fi
  done
  return 1
}

BIN=$(find_bin)

if [ "$kind" = "session" ]; then
  # 会话压缩后同步清掉已提示记录（不是压缩时 hook compact 什么也不做、不输出）
  if [ -n "$BIN" ]; then
    "$BIN" hook compact >/dev/null 2>&1
  else
    cat >/dev/null
  fi
  msg=""
  if [ -z "$BIN" ]; then
    msg="codecairn 插件已启用，但找不到 codecairn 命令，知识库提示不会生效。请告诉用户：git clone https://github.com/Episkey-G/codecairn 后在仓库里运行 make install（或设置 CODECAIRN_BIN 指向二进制）。"
  elif ! "$BIN" root >/dev/null 2>&1; then
    msg="codecairn 已安装，但还没有默认知识库，知识库提示不会生效。请告诉用户：新建运行 codecairn init <目录>，已有知识库运行 codecairn root <目录>。"
  fi
  if [ -n "$msg" ]; then
    printf '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$msg"
  fi
  exit 0
fi

if [ -z "$BIN" ]; then
  exit 0
fi
# session-check：会话开始时的后台增量巡检（异步 hook，会 git fetch，不注入内容）
[ "$kind" = "session-check" ] && kind="session"
"$BIN" hook "$kind" || true
exit 0
