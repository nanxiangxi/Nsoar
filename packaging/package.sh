#!/usr/bin/env bash
# 构建 Nsoar 发布产物（每个平台一个 zip）
#
# 用法:
#   bash packaging/package.sh [<version>] [<outdir>]
#     version  默认 0.0.1（与 src/module/version.go 的 CompilerVersion 一致）
#     outdir   默认 <repo>/dist/release
#
# 产物命名: nsoar-v<version>-<platform>.zip
# 包内布局:
#   bin/nsoar(.exe)       编译器
#   pkg/std/...           标准库源码
#   lib/runtime/...       运行时 C 源码（构建时随用户程序编译）
#   llvm/...              可选：随附 LLVM 工具链（仅当设置 NSOAR_LLVM_DIR）
#
# 说明: 默认不打包 llvm/ —— 发布压缩包只含编译器、标准库与运行时；
#       构建用户程序所需的 LLVM 工具链由用户自备（或另用 NSOAR_LLVM_DIR 打进 zip）。
#
# 环境变量:
#   NSOAR_LLVM_DIR=<dir>  可选：把该目录作为 llvm/ 打进 zip（须是目标平台可用的 LLVM 工具链）
#   NSOAR_SKIP_LLVM=1     强制不打包 llvm/（即使设置了 NSOAR_LLVM_DIR）
#   GO=<go 命令>          默认 go
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION=${1:-0.0.1}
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
    mkdir -p "$stage/bin" "$stage/pkg" "$stage/lib/runtime"

    echo "[build] $plat ..."
    ( cd "$ROOT/src" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" "$GO" build -trimpath -ldflags "-s -w" -o "$stage/bin/nsoar$ext" . )

    cp -R "$ROOT/Nsoar/pkg/std" "$stage/pkg/std"
    cp "$ROOT/src/runtime/runtime.c" "$stage/lib/runtime/"
    cp "$ROOT"/src/runtime/rt_*.inc "$stage/lib/runtime/" 2>/dev/null || true
    cp -R "$ROOT/src/runtime/plat" "$stage/lib/runtime/plat"

    if [ "${NSOAR_SKIP_LLVM:-0}" != "1" ] && [ -n "${NSOAR_LLVM_DIR:-}" ] && [ -d "${NSOAR_LLVM_DIR}" ]; then
        cp -R "$NSOAR_LLVM_DIR" "$stage/llvm"
    fi

    zipname="nsoar-v${VERSION}-${plat}.zip"
    zip_dir "$stage" "$OUT/$zipname"
    rm -rf "$stage"
    echo "  -> $OUT/$zipname"
done

echo "[done] 发布产物在 $OUT"
