#!/usr/bin/env bash
# 交叉编译 xxl 全平台安装包，并可选直接发布到 GitHub Releases。
#
#   VERSION=v0.1.0 NOTES="首个版本" ./release.sh              # 只构建到 dist/
#   VERSION=v0.1.0 NOTES="首个版本" ./release.sh --publish     # 构建并发布到 GitHub Releases（需 gh CLI）
set -euo pipefail

cd "$(dirname "$0")"

VERSION="${VERSION:-v0.0.1-dev}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo none)"
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
NOTES="${NOTES:-Release $VERSION}"
OUT="${OUT:-$(pwd)/dist}"
PLATFORMS="${PLATFORMS:-darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64}"
GO="${GO:-go}"
REPO="${XXL_GITHUB_REPO:-FrankZ20/xxl-cli}"

if [ -z "$OUT" ] || [ "$OUT" = "/" ]; then
  echo "非法的输出目录 OUT=$OUT" >&2
  exit 1
fi
command -v "$GO" >/dev/null 2>&1 || { echo "缺少 Go 编译器: $GO" >&2; exit 1; }
command -v zip >/dev/null 2>&1 || { echo "缺少 zip 命令（打包 Windows 归档需要）" >&2; exit 1; }

rm -rf "$OUT"
mkdir -p "$OUT/$VERSION"

for p in $PLATFORMS; do
  os="${p%/*}"
  arch="${p#*/}"
  bin="xxl"
  [ "$os" = "windows" ] && bin="xxl.exe"
  work="$(mktemp -d)"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" "$GO" build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION -X main.commit=$COMMIT -X main.buildDate=$DATE" \
    -o "$work/$bin" .
  if [ "$os" = "windows" ]; then
    (cd "$work" && zip -q "$OUT/$VERSION/xxl_${os}_${arch}.zip" "$bin")
  else
    tar -czf "$OUT/$VERSION/xxl_${os}_${arch}.tar.gz" -C "$work" "$bin"
  fi
  rm -rf "$work"
  echo "built $os/$arch"
done

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$OUT/$VERSION" && sha256sum xxl_* > checksums.txt)
else
  (cd "$OUT/$VERSION" && shasum -a 256 xxl_* > checksums.txt)
fi

cp install.sh install.ps1 "$OUT/"
if command -v python3 >/dev/null 2>&1; then
  python3 -c 'import json,sys; print(json.dumps({"version":sys.argv[1],"notes":sys.argv[2]}, ensure_ascii=False))' "$VERSION" "$NOTES" > "$OUT/latest.json"
elif command -v jq >/dev/null 2>&1; then
  jq -n --arg v "$VERSION" --arg n "$NOTES" '{version:$v,notes:$n}' > "$OUT/latest.json"
else
  esc_notes=$(printf '%s' "$NOTES" | tr '\r\n' '  ' | sed 's/\\/\\\\/g; s/"/\\"/g')
  printf '{"version":"%s","notes":"%s"}\n' "$VERSION" "$esc_notes" > "$OUT/latest.json"
fi
echo "构建完成: $OUT/$VERSION"

if [ "${1:-}" = "--publish" ]; then
  case "$VERSION" in
    *dev*) echo "拒绝发布 dev 版本: $VERSION" >&2; exit 1 ;;
  esac
  command -v gh >/dev/null 2>&1 || { echo "发布需要安装 GitHub CLI (gh)" >&2; exit 1; }

  echo "正在发布 $VERSION 到 GitHub Releases ($REPO) ..."
  extra_flags=()
  case "$VERSION" in
    *-*) extra_flags+=(--prerelease) ;;
  esac
  if gh release view "$VERSION" --repo "$REPO" >/dev/null 2>&1; then
    gh release upload "$VERSION" "$OUT/$VERSION/"* --clobber --repo "$REPO"
  else
    gh release create "$VERSION" "$OUT/$VERSION/"* \
      --repo "$REPO" \
      --title "$VERSION" \
      --notes "$NOTES" \
      ${extra_flags[@]+"${extra_flags[@]}"}
  fi
  echo "已发布: https://github.com/$REPO/releases/tag/$VERSION"
fi
