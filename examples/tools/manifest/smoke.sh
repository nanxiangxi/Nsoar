#!/usr/bin/env bash
# manifest 冒烟：递归清单、SHA-256、verify 漂移检测、.git 忽略、JSON。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
SRC="$TMP/tree"
MAN="$TMP/manifest.json"
mkdir -p "$SRC/sub" "$SRC/.git/deep"
printf 'hello\n' > "$SRC/a.txt"
printf 'world\n' > "$SRC/sub/b.txt"
printf 'secret\n' > "$SRC/.git/deep/x"

"$NSOAR" build "$ROOT/examples/tools/manifest" -o "$TMP/manifest" || exit 1
M=("$TMP/manifest" -dir "$SRC")

"${M[@]}" -out "$MAN" >/dev/null || fail "生成清单失败"
[ -s "$MAN" ] || fail "清单为空"
grep -q '"path":"a.txt"' "$MAN" || fail "清单缺少 a.txt"
grep -q '"path":"sub/b.txt"' "$MAN" || fail "清单缺少 sub/b.txt"
if grep -q '.git' "$MAN"; then fail "清单不应包含 .git"; fi
grep -q '"sha256":' "$MAN" || fail "清单缺少 sha256"

"${M[@]}" verify "$MAN" >/dev/null || fail "未修改时应校验通过"

printf 'changed\n' > "$SRC/a.txt"
if "${M[@]}" verify "$MAN" >/dev/null 2>&1; then fail "内容变化应校验失败"; fi
out="$("${M[@]}" verify "$MAN" -json)"
echo "$out" | grep -q '"ok":false' || fail "JSON 校验应 ok:false: $out"
echo "$out" | grep -q '"changed":1' || fail "JSON changed 应为 1: $out"

"${M[@]}" -out "$MAN" >/dev/null || fail "重新生成失败"
printf 'new\n' > "$SRC/sub/c.txt"
out="$("${M[@]}" verify "$MAN" -json)"
echo "$out" | grep -q '"added":1' || fail "JSON added 应为 1: $out"

"${M[@]}" -out "$MAN" >/dev/null || fail "再次生成失败"
rm "$SRC/sub/b.txt"
out="$("${M[@]}" verify "$MAN" -json)"
echo "$out" | grep -q '"missing":1' || fail "JSON missing 应为 1: $out"

echo "manifest smoke OK"
