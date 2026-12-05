#!/usr/bin/env bash
# 为随附 LLVM 工具链补 aarch64-w64-mingw32 系统根（Windows ARM64 交叉构建用）。
#
#   bash toolchain/windows-arm64/fetch-sysroot.sh [目标目录]
#
# 默认写到 <仓库>/Nsoar/llvm/aarch64-w64-mingw32。工具链目录是本地安装内容
# （.gitignore），所以此脚本只负责从 MSYS2 clangarm64 镜像取必要包：
# mingw-w64 头、CRT/导入库、libssp、libunwind。
#
# 需要：curl、tar（支持 --zstd）、zstd（Debian/Ubuntu: apt install zstd）。
set -euo pipefail

HERE=$(cd "$(dirname "$0")/../.." && pwd)
DST=${1:-"$HERE/Nsoar/llvm/aarch64-w64-mingw32"}
MIRROR=${NSOAR_MSYS2_MIRROR:-https://mirrors.tuna.tsinghua.edu.cn/msys2/mingw/clangarm64}

command -v zstd >/dev/null 2>&1 || { echo "需要 zstd（apt install zstd）" >&2; exit 1; }
command -v curl >/dev/null 2>&1 || { echo "需要 curl" >&2; exit 1; }

PKGS=(
  "mingw-w64-clang-aarch64-crt-git-13.0.0.r91.gfc0b67305-1-any.pkg.tar.zst"
  "mingw-w64-clang-aarch64-headers-git-13.0.0.r91.gfc0b67305-1-any.pkg.tar.zst"
  "mingw-w64-clang-aarch64-libssp-7.3.0-3-any.pkg.tar.zst"
  "mingw-w64-clang-aarch64-libunwind-23.1.6-2-any.pkg.tar.zst"
)

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$TMP/root"
for p in "${PKGS[@]}"; do
    echo "获取 $p"
    curl -fsSL --retry 2 -m 600 -o "$TMP/$p" "$MIRROR/$p"
    tar --zstd -xf "$TMP/$p" -C "$TMP/root"
done

SRC="$TMP/root/clangarm64"
[ -d "$SRC/include" ] || { echo "包布局异常：缺少 include" >&2; exit 1; }
rm -rf "$DST"
mkdir -p "$DST"
cp -r "$SRC/include" "$DST/"
cp -r "$SRC/lib" "$DST/"
echo "已安装: ${DST}（$(ls "$DST/lib" | wc -l) 个库）"
echo "交叉构建示例: nsoar build --target windows-gnu-arm64 hello.nsr -o hello.exe"
