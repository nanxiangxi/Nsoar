#!/bin/sh
# Nsoar 安装脚本（macOS / Linux）
#
# 用法:
#   curl -fsSL https://github.com/nanxiangxi/Nsoar/releases/latest/download/install.sh | sh
#
# 环境变量:
#   NSOAR_VERSION   指定版本（默认取最新 release）
#   NSOAR_HOME      安装目录（默认 $HOME/.nsoar）
set -eu

REPO="nanxiangxi/Nsoar"
VERSION="${NSOAR_VERSION:-}"

if [ -z "$VERSION" ]; then
    TAG=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
        | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
    if [ -z "$TAG" ]; then
        echo "错误: 无法从 GitHub API 获取最新版本，请用 NSOAR_VERSION 指定版本" >&2
        exit 1
    fi
    VERSION=${TAG#v}
fi

OS=$(uname -s)
ARCH=$(uname -m)
case "$OS" in
    Linux)  OS=linux ;;
    Darwin) OS=macos ;;
    *)
        echo "错误: 不支持的平台 '$OS'" >&2
        exit 1
        ;;
esac
case "$ARCH" in
    x86_64|amd64)  ARCH=amd64 ;;
    arm64|aarch64) ARCH=arm64 ;;
    *)
        echo "错误: 不支持的架构 '$ARCH'" >&2
        exit 1
        ;;
esac

ASSET="nsoar-v${VERSION}-${OS}-${ARCH}.zip"
URL="https://github.com/$REPO/releases/download/v${VERSION}/${ASSET}"
HOME_DIR="${NSOAR_HOME:-$HOME/.nsoar}"

if ! command -v curl >/dev/null 2>&1; then
    echo "错误: 需要 curl" >&2
    exit 1
fi
if ! command -v unzip >/dev/null 2>&1; then
    echo "错误: 需要 unzip" >&2
    exit 1
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "下载 $ASSET ..."
curl -fsSL "$URL" -o "$TMP/$ASSET"

echo "解压到 $HOME_DIR ..."
mkdir -p "$HOME_DIR"
unzip -qo "$TMP/$ASSET" -d "$HOME_DIR"

BIN_DIR="$HOME_DIR/bin"
case ":${PATH}:" in
    *":$BIN_DIR:"*)
        ;;
    *)
        for f in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.zshrc"; do
            if [ -f "$f" ] && ! grep -qF "$BIN_DIR" "$f" 2>/dev/null; then
                printf '\n# nsoar\nexport PATH="%s:$PATH"\n' "$BIN_DIR" >> "$f"
            fi
        done
        echo "已把 $BIN_DIR 加入 PATH（重新打开终端或 source 配置文件后生效）"
        ;;
esac

if [ -x "$BIN_DIR/nsoar" ]; then
    "$BIN_DIR/nsoar" version || true
    if ! "$BIN_DIR/nsoar" toolchain verify >/dev/null 2>&1; then
        cat <<'EOF'
提示: 未找到可用的 LLVM 工具链（clang / lld / llvm-ar）。
      编译用户程序前请先安装 LLVM：
        macOS:  xcode-select --install   或 brew install llvm
        Linux:  sudo apt install clang lld llvm   （Debian / Ubuntu）
                sudo dnf install clang lld llvm   （Fedora / RHEL）
      Windows: 安装 LLVM 发行版与 VS 生成工具，或使用 llvm-mingw 并设置 NSOAR_TOOLCHAIN。
      也可以设置 NSOAR_TOOLCHAIN=<LLVM 根目录>，或用
        nsoar toolchain bundle --from <LLVM 根目录>
      把工具链放到安装根目录的 llvm/ 下。
      安装完成后可用 nsoar doctor 复查环境。
EOF
    fi
fi
echo "Nsoar $VERSION 安装完成: $HOME_DIR"
