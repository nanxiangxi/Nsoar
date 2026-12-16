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

# 取最新 release 的 tag：先走 GitHub API（可能触发匿名速率限制），
# 失败时读 releases/latest 的 302 Location。
fetch_latest_tag() {
    tag=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null \
        | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
    if [ -z "$tag" ]; then
        tag=$(curl -fsSI "https://github.com/$REPO/releases/latest" 2>/dev/null \
            | tr -d '\r' \
            | sed -n 's|^[Ll]ocation:.*/tag/\([^[:space:]]*\).*|\1|p' | head -n 1)
    fi
    printf '%s' "$tag"
}

# 解压 zip：不同发行版可用的工具不同（unzip 不一定有）。
extract_zip() { # <zipfile> <destdir>
    if command -v unzip >/dev/null 2>&1; then
        unzip -qo "$1" -d "$2"
    elif command -v busybox >/dev/null 2>&1; then
        busybox unzip -qo "$1" -d "$2"
    elif command -v python3 >/dev/null 2>&1; then
        python3 -m zipfile -e "$1" "$2"
    elif command -v bsdtar >/dev/null 2>&1; then
        bsdtar -xf "$1" -C "$2"
    else
        echo "错误: 解压 $1 需要 unzip、busybox、python3 或 bsdtar 之一" >&2
        return 1
    fi
}

if [ -z "$VERSION" ]; then
    TAG=$(fetch_latest_tag)
    if [ -z "$TAG" ]; then
        echo "错误: 无法获取最新版本，请用 NSOAR_VERSION 指定版本" >&2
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

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "下载 $ASSET ..."
curl -fsSL "$URL" -o "$TMP/$ASSET"

echo "解压到 $HOME_DIR ..."
mkdir -p "$HOME_DIR"
extract_zip "$TMP/$ASSET" "$HOME_DIR"
# 兜底：有的解压工具（如 python3 -m zipfile）不恢复权限位。
if [ -f "$HOME_DIR/bin/nsoar" ]; then
    chmod +x "$HOME_DIR/bin/nsoar" 2>/dev/null || true
fi

BIN_DIR="$HOME_DIR/bin"
case ":${PATH}:" in
    *":$BIN_DIR:"*)
        ;;
    *)
        changed=0
        # 已存在的常见配置文件都加上（用户可能切换 shell）。
        for f in "$HOME/.profile" "$HOME/.bash_profile" "$HOME/.bashrc" "$HOME/.zprofile" "$HOME/.zshrc"; do
            if [ -f "$f" ] && ! grep -qF "$BIN_DIR" "$f" 2>/dev/null; then
                printf '\n# nsoar\nexport PATH="%s:$PATH"\n' "$BIN_DIR" >> "$f"
                changed=1
            fi
        done
        # 当前 shell 一定会读的配置文件：全新账号可能一个都没有，按 shell 补齐。
        sh_name=$(basename "${SHELL:-sh}")
        case "$sh_name" in
            zsh)  primary="$HOME/.zshrc" ;;
            bash)
                if [ "$(uname -s)" = "Darwin" ]; then
                    primary="$HOME/.bash_profile"
                else
                    primary="$HOME/.bashrc"
                fi
                ;;
            fish) primary="$HOME/.config/fish/config.fish" ;;
            *)    primary="$HOME/.profile" ;;
        esac
        if [ "$sh_name" = "fish" ]; then
            mkdir -p "$(dirname "$primary")"
            if ! grep -qF "$BIN_DIR" "$primary" 2>/dev/null; then
                printf '\n# nsoar\nfish_add_path "%s"\n' "$BIN_DIR" >> "$primary"
                changed=1
            fi
        else
            if ! grep -qF "$BIN_DIR" "$primary" 2>/dev/null; then
                printf '\n# nsoar\nexport PATH="%s:$PATH"\n' "$BIN_DIR" >> "$primary"
                changed=1
            fi
        fi
        if [ "$changed" = "1" ]; then
            echo "已把 $BIN_DIR 加入 PATH（重新打开终端后生效；当前终端可先 source $primary）"
        else
            echo "$BIN_DIR 已在 PATH 配置中（重新打开终端后生效）"
        fi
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
