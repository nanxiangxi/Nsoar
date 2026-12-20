#!/usr/bin/env bash
# 构建 Nsoar 发布产物（每个平台一个 zip）
#
# 用法:
#   bash packaging/package.sh [<version>] [<outdir>]
#     version  默认取 src/module/version.go 的 BaseVersion（如 0.1.0）
#     outdir   默认 <repo>/dist/release
#
# 发布构建会注入 -X Nsoar/module.BuildChannel=release：编译器报告正式版版本号
# （0.1.0），区别于本地 go build 得到的开发版（0.1.0-dev.YYYYMMDD+g<commit>）。
#
# 产物命名: nsoar-v<version>-<platform>.zip
# 包内布局:
#   bin/nsoar(.exe)       编译器
#   pkg/std/...           标准库源码
#   lib/runtime/<triple>/ 预编译运行时（Rust 风格 sysroot；runtime.o / plat.a /
#                         nsr-runtime.o / manifest.txt），由 `nsoar runtime bundle` 生成，
#                         通过 NSOAR_RUNTIME_BUNDLES 提供
#   llvm/...              可选：随附 LLVM 工具链（仅当设置 NSOAR_LLVM_DIR）
#
# 说明: 默认不打包 llvm/ —— 发布压缩包含编译器、标准库与预编译运行时；
#       运行时源码（C 侧与 Nsoar 侧）也内嵌在编译器里，作为没有匹配预编译包时
#       （交叉编译/调试/ASan/clang 主版本不符）的按需编译回退。
#
# 环境变量:
#   NSOAR_RUNTIME_BUNDLES=<dir>  可选：目录下每个 <triple>/ 是 `nsoar runtime bundle
#                                 --out <dir>/<triple>` 的产物，按 triple 拷进平台 zip
#   NSOAR_LLVM_DIR=<dir>  可选：把该目录作为 llvm/ 打进 zip（须是目标平台可用的 LLVM 工具链）
#   NSOAR_SKIP_LLVM=1     强制不打包 llvm/（即使设置了 NSOAR_LLVM_DIR）
#   GO=<go 命令>          默认 go
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BASE_VERSION=$(sed -n 's/^const BaseVersion = "\([^"]*\)".*/\1/p' "$ROOT/src/module/version.go" | head -n 1)
if [ -z "$BASE_VERSION" ]; then
    echo "错误: 无法从 src/module/version.go 读取 BaseVersion" >&2
    exit 1
fi
VERSION=${1:-$BASE_VERSION}
if [ "$VERSION" != "$BASE_VERSION" ]; then
    echo "错误: 参数版本 $VERSION 与 src/module/version.go 的 BaseVersion $BASE_VERSION 不一致（请先改 BaseVersion）" >&2
    exit 1
fi
OUT=${2:-$ROOT/dist/release}
GO=${GO:-go}
PLATFORMS="windows-amd64 windows-arm64 macos-amd64 macos-arm64 linux-amd64 linux-arm64"

mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)

# 用 Go 写的小工具打包：三个平台产出一致，并保留 Unix 权限位（bin/ 可执行）。
ZIPPER="$OUT/.zipdir"
case "$(uname -s 2>/dev/null)" in
    MINGW*|MSYS*|CYGWIN*) ZIPPER="$ZIPPER.exe" ;;
esac
( cd "$ROOT/packaging" && "$GO" build -o "$ZIPPER" zipdir.go )
trap 'rm -f "$ZIPPER"' EXIT

zip_dir() { # <srcdir> <zipfile>
    rm -f "$2"
    "$ZIPPER" -src "$1" -dst "$2"
    if [ ! -f "$2" ]; then
        echo "错误: 创建 zip 失败: $2" >&2
        exit 1
    fi
}

# triple → 平台 zip 名（用于把预编译运行时放进对应平台包）。
platform_of_triple() {
    case "$1" in
        x86_64-w64-windows-gnu|x86_64-pc-windows-msvc)     echo windows-amd64 ;;
        aarch64-w64-windows-gnu|aarch64-pc-windows-msvc)   echo windows-arm64 ;;
        x86_64-unknown-linux-gnu|x86_64-unknown-linux-musl) echo linux-amd64 ;;
        aarch64-unknown-linux-gnu|aarch64-unknown-linux-musl) echo linux-arm64 ;;
        x86_64-apple-darwin)   echo macos-amd64 ;;
        aarch64-apple-darwin)  echo macos-arm64 ;;
        *) echo "" ;;
    esac
}

for plat in $PLATFORMS; do
    goos=${plat%%-*}
    goarch=${plat##*-}
    case "$goos" in
        windows) ;;
        macos)   goos=darwin ;;
        linux)   ;;
        *) echo "未知平台: $plat" >&2; exit 1 ;;
    esac
    ext=""
    if [ "$goos" = "windows" ]; then
        ext=".exe"
    fi

    stage="$OUT/stage-$plat"
    rm -rf "$stage"
    mkdir -p "$stage/bin" "$stage/pkg"

    echo "[build] $plat ..."
    ( cd "$ROOT/src" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" "$GO" build -trimpath \
        -ldflags "-s -w -X Nsoar/module.BuildChannel=release" -o "$stage/bin/nsoar$ext" . )

    # 只打包标准库**源码**（.nsr 与 nsoar.mod）。直接 cp -R 会把本地 `nsoar std`
    # 留下的 build-log-*/（.gitignore 忽略、体积大）一起塞进发布包。
    while IFS= read -r -d '' f; do
        case "$f" in
            *.nsr|*nsoar.mod) ;;
            *) continue ;;
        esac
        mkdir -p "$stage/$(dirname "$f")"
        cp "$ROOT/Nsoar/$f" "$stage/$f"
    done < <( cd "$ROOT/Nsoar" && find pkg/std -type f -print0 )

    # 预编译运行时（Rust 风格 sysroot）：NSOAR_RUNTIME_BUNDLES 下每个 <triple>/ 由
    # `nsoar runtime bundle --out <dir>/<triple>` 生成；按 triple 放进对应平台包。
    if [ -n "${NSOAR_RUNTIME_BUNDLES:-}" ] && [ -d "${NSOAR_RUNTIME_BUNDLES}" ]; then
        for tdir in "$NSOAR_RUNTIME_BUNDLES"/*/; do
            [ -f "$tdir/manifest.txt" ] || continue
            triple=$(sed -n 's/^triple=//p' "$tdir/manifest.txt" | head -n 1)
            if [ "$(platform_of_triple "$triple")" = "$plat" ]; then
                mkdir -p "$stage/lib/runtime/$triple"
                cp "$tdir"* "$stage/lib/runtime/$triple/"
                echo "  [runtime] $triple"
            fi
        done
    fi

    if [ "${NSOAR_SKIP_LLVM:-0}" != "1" ] && [ -n "${NSOAR_LLVM_DIR:-}" ] && [ -d "${NSOAR_LLVM_DIR}" ]; then
        cp -R "$NSOAR_LLVM_DIR" "$stage/llvm"
    fi

    zipname="nsoar-v${VERSION}-${plat}.zip"
    zip_dir "$stage" "$OUT/$zipname"
    rm -rf "$stage"
    echo "  -> $OUT/$zipname"
done

echo "[done] 发布产物在 $OUT"
