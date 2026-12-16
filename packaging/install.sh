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

# 当前 shell 一定会读的配置文件（全新账号可能一个都没有，按 shell 补齐）。
shell_primary_rc() {
    case "$(basename "${SHELL:-sh}")" in
        zsh)  printf '%s' "$HOME/.zshrc" ;;
        bash)
            if [ "$(uname -s)" = "Darwin" ]; then
                printf '%s' "$HOME/.bash_profile"
            else
                printf '%s' "$HOME/.bashrc"
            fi
            ;;
        fish) printf '%s' "$HOME/.config/fish/config.fish" ;;
        *)    printf '%s' "$HOME/.profile" ;;
    esac
}

# 自动安装 LLVM 工具链。只在 `nsoar toolchain verify` 失败（没有可用的
# clang）时调用；已有合适工具链时不会走到这里。
install_llvm() {
    os=$(uname -s)
    if [ "$os" = "Darwin" ]; then
        # macOS：Xcode Command Line Tools 提供 clang；缺少时触发系统安装。
        if ! xcode-select -p >/dev/null 2>&1; then
            echo "  正在安装 Xcode 命令行工具（会弹出系统窗口，请按提示完成）..."
            xcode-select --install >/dev/null 2>&1 || true
            i=0
            while [ "$i" -lt 60 ]; do
                if xcode-select -p >/dev/null 2>&1; then break; fi
                sleep 5
                i=$((i + 1))
            done
        fi
        if clang --version >/dev/null 2>&1; then
            return 0
        fi
        if command -v brew >/dev/null 2>&1; then
            echo "  用 Homebrew 安装 LLVM ..."
            brew install llvm >/dev/null 2>&1 || true
            prefix=$(brew --prefix llvm 2>/dev/null || true)
            if [ -n "$prefix" ] && [ -x "$prefix/bin/clang" ]; then
                export NSOAR_TOOLCHAIN="$prefix"
                primary=$(shell_primary_rc)
                case "$primary" in
                    *config.fish)
                        mkdir -p "$(dirname "$primary")"
                        grep -qF 'NSOAR_TOOLCHAIN' "$primary" 2>/dev/null \
                            || printf '\n# nsoar\nset -gx NSOAR_TOOLCHAIN "%s"\n' "$prefix" >> "$primary"
                        ;;
                    *)
                        grep -qF 'NSOAR_TOOLCHAIN' "$primary" 2>/dev/null \
                            || printf '\n# nsoar\nexport NSOAR_TOOLCHAIN="%s"\n' "$prefix" >> "$primary"
                        ;;
                esac
                return 0
            fi
        fi
        return 1
    fi

    # Linux：用系统包管理器（需要 root 或免密 sudo）。
    SUDO=""
    if [ "$(id -u)" -ne 0 ]; then
        if command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then
            SUDO="sudo"
        else
            return 1
        fi
    fi
    if command -v apt-get >/dev/null 2>&1; then
        echo "  用 apt-get 安装 clang / lld / llvm ..."
        $SUDO apt-get update -qq >/dev/null 2>&1 || true
        $SUDO apt-get install -y -qq clang lld llvm >/dev/null 2>&1 || return 1
    elif command -v dnf >/dev/null 2>&1; then
        echo "  用 dnf 安装 clang / lld / llvm ..."
        $SUDO dnf install -y -q clang lld llvm >/dev/null 2>&1 || return 1
    elif command -v yum >/dev/null 2>&1; then
        echo "  用 yum 安装 clang / lld / llvm ..."
        $SUDO yum install -y -q clang lld llvm >/dev/null 2>&1 || return 1
    elif command -v pacman >/dev/null 2>&1; then
        echo "  用 pacman 安装 clang / lld ..."
        $SUDO pacman -Sy --noconfirm clang lld >/dev/null 2>&1 || return 1
    elif command -v zypper >/dev/null 2>&1; then
        echo "  用 zypper 安装 clang / lld / llvm ..."
        $SUDO zypper --non-interactive --quiet install clang lld llvm >/dev/null 2>&1 || return 1
    elif command -v apk >/dev/null 2>&1; then
        echo "  用 apk 安装 clang / lld / llvm ..."
        $SUDO apk add --no-cache clang lld llvm >/dev/null 2>&1 || return 1
    else
        return 1
    fi
    return 0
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
        primary=$(shell_primary_rc)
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
    if "$BIN_DIR/nsoar" toolchain verify >/dev/null 2>&1; then
        : # 已有可用的 LLVM 工具链：不重复安装。
    else
        echo "未检测到可用的 LLVM 工具链，尝试自动安装 ..."
        install_llvm || true
        if "$BIN_DIR/nsoar" toolchain verify >/dev/null 2>&1; then
            echo "LLVM 工具链已就绪。"
        else
            cat <<'EOF'
提示: 未能自动安装 LLVM 工具链（或需要管理员权限），请手动安装：
        macOS:  xcode-select --install   或 brew install llvm
        Linux:  sudo apt install clang lld llvm   （Debian / Ubuntu）
                sudo dnf install clang lld llvm   （Fedora / RHEL）
      也可以设置 NSOAR_TOOLCHAIN=<LLVM 根目录>，或用
        nsoar toolchain bundle --from <LLVM 根目录>
      把工具链放到安装根目录的 llvm/ 下。
      安装完成后可用 nsoar doctor 复查环境。
EOF
        fi
    fi
fi
echo "Nsoar $VERSION 安装完成: $HOME_DIR"
