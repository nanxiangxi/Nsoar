#!/usr/bin/env bash
# 构建 Lean 发射器 → 生成 x86-64 汇编 → clang 静态链接 → 运行 demo。
# 仅 Linux x86-64；发射器与 bump allocator 目前是 M0.6a 的 TCB 原型。
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck disable=SC1091
source "$HERE/env.sh"
cd "$HERE/.."
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

lake build nsoarDemo
./.lake/build/bin/nsoarDemo > "$TMP/demo.s"
echo "--- generated assembly (head) ---"
head -n 20 "$TMP/demo.s"
clang -nostdlib -static -o "$TMP/demo" "$TMP/demo.s"
"$TMP/demo"
echo "demo exit code: $?"
