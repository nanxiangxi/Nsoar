#!/usr/bin/env bash
# kvstore 冒烟：set/get/del/list/stats/compact、二进制安全键值、坏行恢复。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
DB="$TMP/data.log"
KV=("$TMP/kvstore" -file "$DB")

"$NSOAR" build "$ROOT/examples/tools/kvstore" -o "$TMP/kvstore" || exit 1

"${KV[@]}" set alpha one || fail "set alpha 失败"
"${KV[@]}" set beta two || fail "set beta 失败"
[ "$("${KV[@]}" get alpha)" = "one" ] || fail "get alpha != one"

# 键/值含空格、Unicode、引号、反斜杠。
"${KV[@]}" set "key with space" "值 \"quoted\" \\ slash" || fail "特殊键 set 失败"
[ "$("${KV[@]}" get "key with space")" = '值 "quoted" \ slash' ] || fail "特殊键 get 不符"

# 覆盖 + 删除。
"${KV[@]}" set alpha ONE || fail "覆盖失败"
[ "$("${KV[@]}" get alpha)" = "ONE" ] || fail "覆盖后 get 不符"
"${KV[@]}" del beta || fail "del beta 失败"
if "${KV[@]}" get beta >/dev/null 2>&1; then fail "删除后 get 应失败"; fi

# 损坏行应被忽略（模拟崩溃留下的半行）。
printf 'garbage line\nS !!!notbase64!!! x\n' >> "$DB"
[ "$("${KV[@]}" get alpha)" = "ONE" ] || fail "坏行后恢复失败"

# list 排序。
out="$("${KV[@]}" list)"
first=$(echo "$out" | head -1)
[ "$first" = "alpha=ONE" ] || fail "list 首行应为 alpha=ONE，得到: $first"
echo "$out" | grep -q '^key with space=' || fail "list 缺少特殊键"

# JSON 统计。
stats="$("${KV[@]}" stats -json)"
echo "$stats" | grep -q '"keys":2' || fail "stats keys 应为 2: $stats"
echo "$stats" | grep -q '"logBytes":' || fail "stats 缺少 logBytes"

# 压缩后仍能读到存活键，且日志显著变短。
before=$(wc -c < "$DB")
"${KV[@]}" compact >/dev/null || fail "compact 失败"
after=$(wc -c < "$DB")
[ "$after" -lt "$before" ] || fail "compact 后日志未变短 ($before -> $after)"
[ "$("${KV[@]}" get alpha)" = "ONE" ] || fail "compact 后 alpha 丢失"
[ "$("${KV[@]}" get "key with space")" = '值 "quoted" \ slash' ] || fail "compact 后特殊键丢失"
if "${KV[@]}" get beta >/dev/null 2>&1; then fail "compact 复活了已删除键"; fi

echo "kvstore smoke OK"
