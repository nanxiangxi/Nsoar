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
#   llvm/...              随附 LLVM 工具链（如提供）
#
# 环境变量:
#   NSOAR_LLVM_DIR=<dir>  随附 LLVM 工具链目录（缺省：windows-* 用 <repo>/Nsoar/llvm）
#   NSOAR_SKIP_LLVM=1     不打包 llvm/
#   GO=<go 命令>          默认 go
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION=${1:-0.0.1}
OUT=${2:-$ROOT/dist/release}
GO=${GO:-go}
PLATFORMS="windows-amd64 windows-arm64 macos-amd64 macos-arm64 linux-amd64 linux-arm64"

mkdir -p "$OUT"

zip_dir() { # <srcdir> <zipfile>
    local src=$1 dst=$2
    if command -v zip >/dev/null 2>&1; then
        rm -f "$dst"
        ( cd "$src" && zip -qr "$dst" . )
    elif command -v powershell >/dev/null 2>&1; then
        local wsrc=$src wdst=$dst
        if command -v cygpath >/dev/null 2>&1; then
            wsrc=$(cygpath -w "$src")
            wdst=$(cygpath -w "$dst")
        fi
        rm -f "$dst"
        powershell -NoProfile -ExecutionPolicy Bypass -File "$ROOT/packaging/zipdir.ps1" -Src "$wsrc" -Dst "$wdst"
    else
        echo "错误: 需要 zip 或 powershell 来创建 zip" >&2
        exit 1
    fi
    if [ ! -f "$dst" ]; then
        echo "错误: 创建 zip 失败: $dst" >&2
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

    if [ "${NSOAR_SKIP_LLVM:-0}" != "1" ]; then
        llvm="${NSOAR_LLVM_DIR:-}"
        if [ -z "$llvm" ] && [ "$goos" = "windows" ] && [ -d "$ROOT/Nsoar/llvm" ]; then
            llvm="$ROOT/Nsoar/llvm"
        fi
        if [ -n "$llvm" ] && [ -d "$llvm" ]; then
            cp -R "$llvm" "$stage/llvm"
        else
            echo "  [警告] $plat 未提供随附 LLVM 工具链（设置 NSOAR_LLVM_DIR 后可重打）"
        fi
    fi

    zipname="nsoar-v${VERSION}-${plat}.zip"
    zip_dir "$stage" "$OUT/$zipname"
    rm -rf "$stage"
    echo "  -> $OUT/$zipname"
done

echo "[done] 发布产物在 $OUT"
