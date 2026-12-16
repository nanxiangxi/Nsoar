#!/usr/bin/env bash
# zpack 冒烟：递归打包、list/cat/extract、二进制字节一致、坏 zip 退出码。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

"$NSOAR" build "$ROOT/examples/tools/zpack" -o "$TMP/zpack" || exit 1
SRC="$TMP/tree"
mkdir -p "$SRC/sub"
printf 'hello\n' > "$SRC/a.txt"
printf 'world\nnested\n' > "$SRC/sub/b.txt"
printf 'A\0B\0C' > "$SRC/bin.dat"

Z="$TMP/a.zip"
"$TMP/zpack" pack -dir "$SRC" -out "$Z" || fail "pack 失败"
[ -s "$Z" ] || fail "zip 为空"

LIST="$("$TMP/zpack" list "$Z")" || fail "list 失败"
echo "$LIST" | grep -q ' a.txt$' || fail "list 缺少 a.txt: $LIST"
echo "$LIST" | grep -q ' sub/b.txt$' || fail "list 缺少 sub/b.txt"
echo "$LIST" | grep -q ' bin.dat$' || fail "list 缺少 bin.dat"

[ "$("$TMP/zpack" cat "$Z" a.txt)" = "hello" ] || fail "cat a.txt 不符"

"$TMP/zpack" list "$Z" -json | grep -q '"name":"sub/b.txt"' || fail "list -json 缺少条目"

OUT="$TMP/out"
"$TMP/zpack" extract "$Z" -out "$OUT" || fail "extract 失败"
cmp -s "$SRC/a.txt" "$OUT/a.txt" || fail "a.txt 内容不一致"
cmp -s "$SRC/sub/b.txt" "$OUT/sub/b.txt" || fail "sub/b.txt 内容不一致"
cmp -s "$SRC/bin.dat" "$OUT/bin.dat" || fail "bin.dat 二进制内容不一致"

printf 'not a zip' > "$TMP/bad.zip"
if "$TMP/zpack" list "$TMP/bad.zip" >/dev/null 2>&1; then
    fail "坏 zip 应当失败"
fi

echo "zpack smoke OK"
