#!/bin/sh
# xxl 安装脚本（macOS / Linux）：从 GitHub Releases 下载预编译二进制并强制校验官方 SHA256，无需安装 Go。
set -eu

REPO="${XXL_GITHUB_REPO:-FrankZ20/xxl-cli}"
BASE_URL="${BASE_URL:-}"
MIRROR="${XXL_GITHUB_MIRROR:-}"
NO_MIRROR=0
VERSION="${VERSION:-}"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"

usage() {
  cat <<'EOF'
用法: install.sh [--version vX.Y.Z] [--mirror URL] [--no-mirror] [--repo owner/repo] [--base-url URL] [--dir DIR]

环境变量:
  XXL_GITHUB_REPO    GitHub 仓库，默认 FrankZ20/xxl-cli
  XXL_GITHUB_MIRROR  下载加速镜像前缀，如 https://ghfast.top
  INSTALL_DIR        安装目录，默认 ~/.local/bin
  VERSION            指定版本，默认安装最新 Release
  BASE_URL           可选：自定义静态源目录（设置后不走 GitHub Releases）
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="${2:-}"; shift 2 ;;
    --mirror) MIRROR="${2:-}"; shift 2 ;;
    --no-mirror) NO_MIRROR=1; shift ;;
    --repo) REPO="${2:-}"; shift 2 ;;
    --base-url) BASE_URL="${2:-}"; shift 2 ;;
    --dir) INSTALL_DIR="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数: $1" >&2; usage; exit 2 ;;
  esac
done

need() {
  command -v "$1" >/dev/null 2>&1 || { echo "缺少依赖命令: $1" >&2; exit 1; }
}
need curl
need tar
need uname
need mktemp

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$OS" in
  darwin|linux) ;;
  *) echo "不支持的系统: $OS（Windows 请使用 install.ps1）" >&2; exit 1 ;;
esac

ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) echo "不支持的架构: $ARCH" >&2; exit 1 ;;
esac

FILE="xxl_${OS}_${ARCH}.tar.gz"
TMP=$(mktemp -d 2>/dev/null || mktemp -d -t xxl)
trap 'rm -rf "$TMP"' EXIT

calc_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print tolower($1)}'
  else
    shasum -a 256 "$1" | awk '{print tolower($1)}'
  fi
}

download_with_fallback() {
  raw_url="$1"
  dest="$2"

  if [ -n "$MIRROR" ]; then
    m="${MIRROR%/}"
    if curl -fsSL --connect-timeout 8 --max-time 120 "$m/$raw_url" -o "$dest"; then
      return 0
    fi
    echo "提示: 指定镜像下载失败，回退 GitHub 直连..." >&2
    curl -fsSL --connect-timeout 10 --max-time 180 "$raw_url" -o "$dest"
    return $?
  fi

  if curl -fsSL --connect-timeout 8 --max-time 120 "$raw_url" -o "$dest" 2>/dev/null; then
    return 0
  fi

  if [ "$NO_MIRROR" -eq 1 ]; then
    echo "下载 $raw_url 失败" >&2
    return 1
  fi

  for m in "https://ghfast.top" "https://gh-proxy.com"; do
    echo "提示: GitHub 直连超时，尝试加速镜像 $m（将强制校验官方 SHA256）..." >&2
    if curl -fsSL --connect-timeout 8 --max-time 120 "$m/$raw_url" -o "$dest" 2>/dev/null; then
      return 0
    fi
  done

  echo "下载失败: $raw_url（可通过 --mirror 指定可用镜像）" >&2
  return 1
}

# 从 GitHub Release API JSON 中提取 tag_name 与指定 asset 的官方 sha256 digest
extract_tag_from_json() {
  sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$1" | head -n1
}

extract_digest_from_json() {
  target_file="$1"
  json_file="$2"
  # 将 JSON 按对象切分后定位含目标文件名与 sha256 digest 的 asset 块
  tr '\n' ' ' < "$json_file" | sed 's/},{/}\n{/g' | grep "\"name\"[[:space:]]*:[[:space:]]*\"$target_file\"" |
    sed -n 's/.*"digest"[[:space:]]*:[[:space:]]*"sha256:\([0-9a-fA-F]\{64\}\)".*/\1/p' | head -n1 | tr '[:upper:]' '[:lower:]'
}

EXPECTED=""

if [ -n "$BASE_URL" ]; then
  BASE_URL=${BASE_URL%/}
  if [ -z "$VERSION" ]; then
    VERSION=$(curl -fsSL "$BASE_URL/latest.json" |
      sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)
    [ -n "$VERSION" ] || { echo "读取 $BASE_URL/latest.json 失败" >&2; exit 1; }
  fi
  echo "正在下载 $BASE_URL/$VERSION/$FILE ..."
  curl -fsSL "$BASE_URL/$VERSION/$FILE" -o "$TMP/$FILE"
  curl -fsSL "$BASE_URL/$VERSION/checksums.txt" -o "$TMP/checksums.txt"
  EXPECTED=$(awk -v f="$FILE" '$2==f || $2=="*"f {print tolower($1)}' "$TMP/checksums.txt" | head -n1)
else
  if [ -n "$VERSION" ]; then
    case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
    API_URL="https://api.github.com/repos/$REPO/releases/tags/$VERSION"
  else
    API_URL="https://api.github.com/repos/$REPO/releases/latest"
  fi

  curl -fsSL --connect-timeout 10 --max-time 20 \
    -H "Accept: application/vnd.github+json" \
    -H "User-Agent: xxl-cli-installer" \
    "$API_URL" -o "$TMP/release.json" || {
      echo "获取 GitHub Release 元数据失败（$API_URL）" >&2
      exit 1
    }

  if [ -z "$VERSION" ]; then
    VERSION=$(extract_tag_from_json "$TMP/release.json")
    [ -n "$VERSION" ] || { echo "未解析到最新 Release 版本号" >&2; exit 1; }
  fi

  EXPECTED=$(extract_digest_from_json "$FILE" "$TMP/release.json" || true)
  DL_URL="https://github.com/$REPO/releases/download/$VERSION/$FILE"

  echo "正在下载 xxl $VERSION ($OS/$ARCH) ..."
  download_with_fallback "$DL_URL" "$TMP/$FILE"

  if [ -z "$EXPECTED" ]; then
    CS_URL="https://github.com/$REPO/releases/download/$VERSION/checksums.txt"
    download_with_fallback "$CS_URL" "$TMP/checksums.txt"
    EXPECTED=$(awk -v f="$FILE" '$2==f || $2=="*"f {print tolower($1)}' "$TMP/checksums.txt" | head -n1)
  fi
fi

[ -n "$EXPECTED" ] || { echo "未能获取 $FILE 的 SHA256 校验值" >&2; exit 1; }

ACTUAL=$(calc_sha256 "$TMP/$FILE")
if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "SHA256 校验失败：期望 $EXPECTED，实际 $ACTUAL" >&2
  exit 1
fi

tar -xzf "$TMP/$FILE" -C "$TMP"
mkdir -p "$INSTALL_DIR"
cp "$TMP/xxl" "$INSTALL_DIR/xxl"
chmod 755 "$INSTALL_DIR/xxl"

echo "已安装 xxl $VERSION 到 $INSTALL_DIR/xxl"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) echo "提示: $INSTALL_DIR 不在当前 PATH 中，请在 shell 配置中添加："
     echo "  export PATH=\"$INSTALL_DIR:\$PATH\"" ;;
esac
"$INSTALL_DIR/xxl" version || true
