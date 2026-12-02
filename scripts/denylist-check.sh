#!/bin/sh
# 检查已跟踪（和将要提交）的文件里有没有禁用词：公司系统名、内部域名、个人路径等。
# 禁用词清单不入库：本地放在 .denylist（已在 .gitignore），CI 里从 secret 写到 $CODECAIRN_DENYLIST。
# 每行一个正则（grep -E，不区分大小写），# 开头是注释。
set -eu
cd "$(git rev-parse --show-toplevel)"
LIST="${CODECAIRN_DENYLIST:-.denylist}"
if [ ! -s "$LIST" ]; then
  echo "denylist-check: 没有禁用词清单（$LIST），跳过" >&2
  exit 0
fi
PAT=$(grep -v '^[[:space:]]*#' "$LIST" | grep -v '^[[:space:]]*$' | paste -sd '|' -)
[ -n "$PAT" ] || exit 0
# 已跟踪的文件 + 暂存区里新加的文件；排除清单本身
FILES=$( (git ls-files; git diff --cached --name-only --diff-filter=A) | sort -u | grep -v "^$(basename "$LIST")\$" || true)
[ -n "$FILES" ] || exit 0
if echo "$FILES" | xargs grep -n -i -E "$PAT" 2>/dev/null; then
  echo "denylist-check: 发现禁用词（见上），不能提交或发布" >&2
  exit 1
fi
echo "denylist-check: OK"
