#!/usr/bin/env sh
# QPush 安装脚本：只下载最新二进制、校验 SHA256 并放到指定目录。
# 不创建 systemd 服务、不写配置、不涉及端口/域名/反向代理；这些由部署者自行选择。
#
#   curl -fsSL https://raw.githubusercontent.com/laxtiz/QPush/main/install.sh | sh
#   VERSION=v0.2.0 sh install.sh
#   DEST=/usr/local/bin sh install.sh
set -eu

REPO="${REPO:-laxtiz/QPush}"
VERSION="${VERSION:-latest}"

while [ $# -gt 0 ]; do
	case "$1" in
	--dir)
		DEST="$2"
		shift 2
		;;
	--version)
		VERSION="$2"
		shift 2
		;;
	*)
		echo "未知参数: $1" >&2
		exit 2
		;;
	esac
done

if [ -z "${DEST:-}" ]; then
	if [ "$(id -u)" = "0" ]; then
		DEST=/usr/local/bin
	else
		DEST="$HOME/.local/bin"
	fi
fi

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$OS" in
linux | darwin) ;;
*)
	echo "不支持的平台: $OS（Windows 请直接下载 zip）" >&2
	exit 1
	;;
esac
case "$ARCH" in
x86_64 | amd64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*)
	echo "不支持的架构: $ARCH" >&2
	exit 1
	;;
esac

BIN="qpush_${OS}_${ARCH}"
if [ -n "${QPUSH_BASE_URL:-}" ]; then
	BASE="$QPUSH_BASE_URL"
elif [ "$VERSION" = "latest" ]; then
	BASE="https://github.com/${REPO}/releases/latest/download"
else
	BASE="https://github.com/${REPO}/releases/download/${VERSION}"
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT INT TERM

fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --retry 5 --retry-all-errors --retry-delay 2 --connect-timeout 15 "$1" -o "$2"
	elif command -v wget >/dev/null 2>&1; then
		wget -q --tries=5 --timeout=30 "$1" -O "$2"
	else
		echo "需要 curl 或 wget" >&2
		exit 1
	fi
}

echo "下载 $BIN ..."
fetch "${BASE}/${BIN}" "$TMP/qpush"
fetch "${BASE}/checksums.txt" "$TMP/checksums.txt"

EXPECTED=$(awk -v b="$BIN" '$2 == b || $2 == "*"b {print $1}' "$TMP/checksums.txt" | head -n1)
if [ -z "$EXPECTED" ]; then
	echo "checksums.txt 中找不到 $BIN" >&2
	exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
	ACTUAL=$(sha256sum "$TMP/qpush" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
	ACTUAL=$(shasum -a 256 "$TMP/qpush" | awk '{print $1}')
else
	echo "需要 sha256sum 或 shasum 校验下载内容" >&2
	exit 1
fi
if [ "$EXPECTED" != "$ACTUAL" ]; then
	echo "SHA256 校验失败" >&2
	exit 1
fi

mkdir -p "$DEST"
install -m 0755 "$TMP/qpush" "${DEST}/qpush"
echo "已安装: ${DEST}/qpush"
"${DEST}/qpush" version
case ":$PATH:" in
*":$DEST:"*) ;;
*) echo "提示：将 ${DEST} 加入 PATH 后可直接运行 qpush" ;;
esac
