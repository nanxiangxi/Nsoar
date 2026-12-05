#!/usr/bin/env bash
# svm 冒烟：解释循环/跳转/阶乘/栈操作，并断言错误路径退出码。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
# 去掉 Windows 控制台输出的行尾 CR，保证跨平台比较。
strip_cr() { printf '%s' "$1" | tr -d '\r'; }

"$NSOAR" build "$ROOT/examples/tools/svm" -o "$TMP/svm" || exit 1
DATA="$ROOT/examples/tools/svm/testdata"

out="$(strip_cr "$("$TMP/svm" "$DATA/sum.svm")")" || fail "sum.svm 退出码非 0"
[ "$out" = "55" ] || fail "sum.svm 期望 55，得到: $out"

out="$(strip_cr "$("$TMP/svm" "$DATA/fact.svm")")" || fail "fact.svm 退出码非 0"
[ "$out" = "3628800" ] || fail "fact.svm 期望 3628800，得到: $out"

out="$(strip_cr "$("$TMP/svm" "$DATA/stack.svm")")" || fail "stack.svm 退出码非 0"
expected=$'2\n9\n-6\n-7\n1'
[ "$out" = "$expected" ] || fail "stack.svm 输出不符: $out"

if "$TMP/svm" "$DATA/bad_label.svm" >/dev/null 2>&1; then
    fail "bad_label.svm 应当失败"
fi
if "$TMP/svm" "$DATA/div_zero.svm" >/dev/null 2>&1; then
    fail "div_zero.svm 应当失败"
fi

# 栈下溢
printf 'add\n' > "$TMP/underflow.svm"
if "$TMP/svm" "$TMP/underflow.svm" >/dev/null 2>&1; then
    fail "栈下溢应当失败"
fi
# 槽越界
printf 'load 9\nhalt\n' > "$TMP/slot.svm"
if "$TMP/svm" "$TMP/slot.svm" >/dev/null 2>&1; then
    fail "槽越界应当失败"
fi

echo "svm smoke OK"
