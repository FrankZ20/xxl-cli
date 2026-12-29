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
  XXL_GITHUB_MIRROR  大体积二进制包下载加速镜像前缀，如 https://ghfast.top
  INSTALL_DIR        安装目录，默认 ~/.local/bin
  VERSION            指定版本，默认安装最新 Release
  BASE_URL           可选：自定义静态源目录（设置后不走 GitHub Releases）
EOF
}

need_arg() {
  if [ "$#" -lt 2 ] || [ -z "$2" ]; then
    echo "参数 $1 缺少值" >&2
    usage >&2
    exit 2
  fi
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version) need_arg "$@"; VERSION="$2"; shift 2 ;;
    --mirror) need_arg "$@"; MIRROR="$2"; shift 2 ;;
    --no-mirror) NO_MIRROR=1; shift ;;
    --repo) need_arg "$@"; REPO="$2"; shift 2 ;;
    --base-url) need_arg "$@"; BASE_URL="$2"; shift 2 ;;
    --dir) need_arg "$@"; INSTALL_DIR="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数: $1" >&2; usage >&2; exit 2 ;;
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

  if curl -fsSL --connect-timeout 8 --max-time 120 "$raw_url" -o "$dest"; then
    return 0
  fi

  if [ "$NO_MIRROR" -eq 1 ]; then
    echo "下载 $raw_url 失败" >&2
    return 1
  fi

  for m in "https://ghfast.top" "https://gh-proxy.com"; do
    echo "提示: GitHub 直连失败，尝试加速镜像 $m（将强制校验官方 SHA256）..." >&2
    if curl -fsSL --connect-timeout 8 --max-time 120 "$m/$raw_url" -o "$dest"; then
      return 0
    fi
  done

  echo "下载失败: $raw_url（可通过 --mirror 指定可用镜像）" >&2
  return 1
}

# 纯 POSIX awk 解析器：逐字符跟踪字符串/转义/花括号深度，兼容多行 pretty-printed 与单行压缩 JSON。
extract_tag_from_json_awk() {
  awk '
  BEGIN { RS = "\0"; FS = "" }
  {
    s = $0
    n = length(s)
    depth = 0
    in_str = 0
    esc = 0
    for (i = 1; i <= n; i++) {
      c = substr(s, i, 1)
      if (in_str) {
        if (esc) { esc = 0 }
        else if (c == "\\") { esc = 1 }
        else if (c == "\"") { in_str = 0 }
        continue
      }
      if (c == "{") { depth++; continue }
      if (c == "}") { depth--; continue }
      if (c == "\"") {
        if (depth == 1 && substr(s, i, 10) == "\"tag_name\"") {
          j = i + 10
          while (j <= n && substr(s, j, 1) ~ /[ \t\r\n]/) j++
          if (substr(s, j, 1) == ":") {
            j++
            while (j <= n && substr(s, j, 1) ~ /[ \t\r\n]/) j++
            if (substr(s, j, 1) == "\"") {
              j++
              val = ""
              while (j <= n) {
                ch = substr(s, j, 1)
                if (ch == "\\") { j += 2; continue }
                if (ch == "\"") break
                val = val ch
                j++
              }
              print val
              exit 0
            }
          }
        }
        in_str = 1
      }
    }
  }' "$1"
}

extract_digest_from_json_awk() {
  target_file="$1"
  json_file="$2"
  awk -v want="$target_file" '
  function read_json_string(s, start_idx,    k, ch, out, len_s) {
    len_s = length(s)
    out = ""
    k = start_idx + 1
    while (k <= len_s) {
      ch = substr(s, k, 1)
      if (ch == "\\") {
        k++
        if (k <= len_s) out = out substr(s, k, 1)
        k++
        continue
      }
      if (ch == "\"") {
        str_end = k
        return out
      }
      out = out ch
      k++
    }
    str_end = len_s
    return out
  }
  BEGIN { RS = "\0"; FS = "" }
  {
    s = $0
    n = length(s)
    # 定位顶层 "assets" 数组的起始 [
    depth = 0; in_str = 0; esc = 0; arr_pos = 0
    for (i = 1; i <= n; i++) {
      c = substr(s, i, 1)
      if (in_str) {
        if (esc) { esc = 0 }
        else if (c == "\\") { esc = 1 }
        else if (c == "\"") { in_str = 0 }
        continue
      }
      if (c == "{") { depth++; continue }
      if (c == "}") { depth--; continue }
      if (c == "\"") {
        if (depth == 1 && substr(s, i, 8) == "\"assets\"") {
          j = i + 8
          while (j <= n && substr(s, j, 1) ~ /[ \t\r\n]/) j++
          if (substr(s, j, 1) == ":") {
            j++
            while (j <= n && substr(s, j, 1) ~ /[ \t\r\n]/) j++
            if (substr(s, j, 1) == "[") { arr_pos = j; break }
          }
        }
        in_str = 1
      }
    }
    if (arr_pos == 0) exit 0

    # 在 assets 数组内遍历每个顶层 asset { ... } 对象，忽略嵌套对象（如 uploader）
    in_str = 0; esc = 0; obj_depth = 0; arr_depth = 0
    cur_name = ""; cur_digest = ""
    for (i = arr_pos; i <= n; i++) {
      c = substr(s, i, 1)
      if (in_str) {
        if (esc) { esc = 0 }
        else if (c == "\\") { esc = 1 }
        else if (c == "\"") { in_str = 0 }
        continue
      }
      if (c == "[" && obj_depth == 0) { arr_depth++; continue }
      if (c == "]" && obj_depth == 0) {
        arr_depth--
        if (arr_depth == 0) break
        continue
      }
      if (c == "{") {
        obj_depth++
        if (obj_depth == 1) { cur_name = ""; cur_digest = "" }
        continue
      }
      if (c == "}") {
        if (obj_depth == 1) {
          if (cur_name == want && cur_digest != "") {
            print tolower(cur_digest)
            exit 0
          }
        }
        obj_depth--
        continue
      }
      if (c == "\"") {
        if (obj_depth == 1) {
          key = read_json_string(s, i)
          j = str_end + 1
          while (j <= n && substr(s, j, 1) ~ /[ \t\r\n]/) j++
          if (substr(s, j, 1) == ":") {
            j++
            while (j <= n && substr(s, j, 1) ~ /[ \t\r\n]/) j++
            if (substr(s, j, 1) == "\"") {
              val = read_json_string(s, j)
              if (key == "name") cur_name = val
              else if (key == "digest" && tolower(val) ~ /^sha256:[0-9a-f]{64}$/) {
                cur_digest = substr(val, 8)
              }
              i = str_end
              continue
            }
          }
          i = str_end
          continue
        }
        in_str = 1
      }
    }
  }' "$json_file"
}

extract_tag_from_json() {
  if command -v jq >/dev/null 2>&1; then
    jq -r '.tag_name // empty' "$1"
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("tag_name",""))' "$1"
  else
    extract_tag_from_json_awk "$1"
  fi
}

extract_digest_from_json() {
  target_file="$1"
  json_file="$2"
  if command -v jq >/dev/null 2>&1; then
    jq -r --arg f "$target_file" '.assets[]? | select(.name == $f) | .digest // empty' "$json_file" |
      sed -n 's/^[sS][hH][aA]256:\([0-9a-fA-F]\{64\}\)$/\1/p' | head -n1 | tr '[:upper:]' '[:lower:]'
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c '
import json, re, sys
d = json.load(open(sys.argv[1]))
want = sys.argv[2]
for a in d.get("assets", []):
    if a.get("name") == want:
        dig = a.get("digest") or ""
        m = re.match(r"^sha256:([0-9a-fA-F]{64})$", dig, re.I)
        if m:
            print(m.group(1).lower())
        break
' "$json_file" "$target_file"
  else
    extract_digest_from_json_awk "$target_file" "$json_file"
  fi
}

EXPECTED=""

if [ -n "$BASE_URL" ]; then
  BASE_URL=${BASE_URL%/}
  if [ -z "$VERSION" ]; then
    VERSION=$(curl -fsSL --connect-timeout 10 --max-time 20 "$BASE_URL/latest.json" |
      sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)
    [ -n "$VERSION" ] || { echo "读取 $BASE_URL/latest.json 失败" >&2; exit 1; }
  fi
  echo "正在下载 $BASE_URL/$VERSION/$FILE ..."
  curl -fsSL --connect-timeout 10 --max-time 180 "$BASE_URL/$VERSION/$FILE" -o "$TMP/$FILE"
  curl -fsSL --connect-timeout 10 --max-time 30 "$BASE_URL/$VERSION/checksums.txt" -o "$TMP/checksums.txt"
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
    # 安全约束：checksums.txt 仅直连 GitHub 官方获取，禁止从第三方公共镜像拉取校验值
    CS_URL="https://github.com/$REPO/releases/download/$VERSION/checksums.txt"
    curl -fsSL --connect-timeout 10 --max-time 30 "$CS_URL" -o "$TMP/checksums.txt" || {
      echo "直连 GitHub 官方获取 checksums.txt 失败（为防篡改不通过第三方镜像获取校验文件）" >&2
      exit 1
    }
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
# 原子替换，防止 Linux 运行中出现 ETXTBSY（Text file busy）或半写损坏
STAGE="$INSTALL_DIR/.xxl.tmp.$$"
cp "$TMP/xxl" "$STAGE"
chmod 755 "$STAGE"
mv -f "$STAGE" "$INSTALL_DIR/xxl"

echo "已安装 xxl $VERSION 到 $INSTALL_DIR/xxl"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) echo "提示: $INSTALL_DIR 不在当前 PATH 中，请在 shell 配置中添加："
     echo "  export PATH=\"$INSTALL_DIR:\$PATH\"" ;;
esac
"$INSTALL_DIR/xxl" version || true
