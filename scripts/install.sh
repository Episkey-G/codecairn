#!/bin/sh
# 安装 codecairn 预编译二进制：curl -fsSL https://raw.githubusercontent.com/Episkey-G/codecairn/main/scripts/install.sh | sh
# 环境变量：CODECAIRN_VERSION（默认最新版，例如 0.1.0）、CODECAIRN_BIN_DIR（默认 ~/.local/bin）
set -eu
REPO="Episkey-G/codecairn"
BIN_DIR="${CODECAIRN_BIN_DIR:-$HOME/.local/bin}"

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo "codecairn: unsupported OS $(uname -s); build from source with 'make install'" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "codecairn: unsupported CPU $(uname -m); build from source with 'make install'" >&2; exit 1 ;;
esac

version="${CODECAIRN_VERSION:-}"
if [ -z "$version" ]; then
  # 最新的正式版（不含预发布）；没有正式版时退回最新的预发布
  version=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null |
    sed -n 's/.*"tag_name": *"v\{0,1\}\([^"]*\)".*/\1/p' | head -n 1)
  if [ -z "$version" ]; then
    version=$(curl -fsSL "https://api.github.com/repos/$REPO/releases?per_page=1" |
      sed -n 's/.*"tag_name": *"v\{0,1\}\([^"]*\)".*/\1/p' | head -n 1)
  fi
fi
[ -n "$version" ] || { echo "codecairn: no release found; build from source with 'make install'" >&2; exit 1; }
version="${version#v}"

name="codecairn_${version}_${os}_${arch}"
base="https://github.com/$REPO/releases/download/v$version"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "codecairn: downloading v$version for $os/$arch"
curl -fsSL -o "$tmp/$name.tar.gz" "$base/$name.tar.gz"
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt"
want=$(grep " $name.tar.gz\$" "$tmp/checksums.txt" | cut -d' ' -f1)
if command -v sha256sum >/dev/null 2>&1; then
  got=$(sha256sum "$tmp/$name.tar.gz" | cut -d' ' -f1)
else
  got=$(shasum -a 256 "$tmp/$name.tar.gz" | cut -d' ' -f1)
fi
[ -n "$want" ] && [ "$want" = "$got" ] || { echo "codecairn: checksum mismatch" >&2; exit 1; }

tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
mkdir -p "$BIN_DIR"
install -m 0755 "$tmp/$name/codecairn" "$BIN_DIR/codecairn"
echo "codecairn: installed $BIN_DIR/codecairn"
case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) echo "codecairn: add $BIN_DIR to your PATH" ;;
esac
"$BIN_DIR/codecairn" --version || true
