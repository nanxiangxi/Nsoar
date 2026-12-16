#!/usr/bin/env bash
# 构建 Nsoar 官网/文档站。
#
# 生成器用 Nsoar 自己写（website/gen/，吃自己的狗粮）：
#   website/content/<lang>/**  →  dist/<lang>/**
#   dist/index.html            →  跳转到 site.conf 的 default_lang
#
# 网站的**全部内容**都在 website/content/ 下（首页、下载页、指南、文档都在这里，
# 站点文档是面向用户的独立重写版）。
#
# 为什么先复制到临时 ASCII 目录再生成：
#   Windows 下进程参数是 ANSI(GBK) 编码，Nsoar 的 os.Arg 拿到中文路径会乱码；
#   内容目录名含中文（如 01_基础 等）时先镜像到 ASCII 临时目录。
#
# 用法：
#   bash website/build.sh
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/.." && pwd)
CONTENT="$HERE/content"
DIST="$HERE/dist"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"

if [ ! -x "$NSOAR" ]; then
    echo "错误：找不到编译器 $NSOAR（先 cd src && go build -o ../Nsoar/bin/nsoar.exe .）" >&2
    exit 1
fi
if [ ! -d "$CONTENT" ]; then
    echo "错误：找不到内容目录 $CONTENT" >&2
    exit 1
fi

STAGE=$(mktemp -d)
trap 'rm -rf "$STAGE"' EXIT
cp -r "$CONTENT/." "$STAGE/"

echo "[build] 用 Nsoar 生成器构建网站：$CONTENT → $DIST"
cd "$HERE/gen"
OUTSTAGE="$STAGE/_out"
"$NSOAR" run . -- "$STAGE" "$OUTSTAGE"

mkdir -p "$DIST"
rm -rf "${DIST:?}"/*
cp -r "$OUTSTAGE/." "$DIST/"
echo "[build] 完成：$DIST/index.html（$(find "$DIST" -name '*.html' | wc -l) 个页面）"
