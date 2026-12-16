#!/usr/bin/env bash
# logstat 冒烟：文件输入、stdin 输入与 JSON 输出。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

"$NSOAR" build "$ROOT/examples/tools/logstat" -o "$TMP/logstat" || exit 1
F="$ROOT/examples/tools/logstat/testdata/sample.jsonl"

OUT="$("$TMP/logstat" -file "$F")"
echo "$OUT"
echo "$OUT" | grep -q "^lines: 11$" || fail "lines != 11"
echo "$OUT" | grep -q "^parsed: 10$" || fail "parsed != 10"
echo "$OUT" | grep -q "^errors: 1$" || fail "errors != 1"
echo "$OUT" | grep -q "^levels: error=2,info=6,warn=2$" || fail "levels 统计错误"
echo "$OUT" | grep -q "^status: 200=6,404=2,500=2$" || fail "status 统计错误"
echo "$OUT" | grep -q "^latency_ms: n=10 min=5 avg=43.7 p50=9 p95=120 p99=120 max=200$" || fail "延迟统计错误"
echo "$OUT" | grep -q "^span_ms: first=1000 last=1090 span=90$" || fail "时间跨度错误"
echo "$OUT" | grep -q "^  /a: 4$" || fail "TopN 错误"

JSON="$("$TMP/logstat" -file "$F" -json)"
echo "$JSON"
for pat in '"lines":11' '"parsed":10' '"errors":1' '"span":90' '"count":4' '"p95":120'; do
    echo "$JSON" | grep -q "$pat" || fail "JSON 缺少 $pat"
done

STDIN="$("$TMP/logstat" < "$F")"
echo "$STDIN" | grep -q "^lines: 11$" || fail "stdin lines != 11"
echo "$STDIN" | grep -q "^errors: 1$" || fail "stdin errors != 1"

echo "logstat smoke OK"
