#!/usr/bin/env bash
# cfg 冒烟：section/注释/引号转义/整数/布尔、排序 list、JSON、错误诊断。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }
strip_cr() { printf '%s' "$1" | tr -d '\r'; }

"$NSOAR" build "$ROOT/examples/tools/cfg" -o "$TMP/cfg" || exit 1
CFG="$TMP/t.cfg"
cat > "$CFG" <<'EOF'
# top comment
name = "demo"
debug = true
port = 8080
quoted = "line1\nline2 \"q\" \\ end"

[db]
host = localhost
port = 5432
enabled = false
EOF

LIST="$("$TMP/cfg" list "$CFG")" || fail "list 失败"
echo "$LIST" | grep -q '^db.host=localhost$' || fail "list 缺少 db.host: $LIST"
echo "$LIST" | grep -q '^debug=true$' || fail "list 缺少 debug=true"
echo "$LIST" | grep -q '^port=8080$' || fail "list 缺少 port=8080"

[ "$("$TMP/cfg" get "$CFG" db.port)" = "5432" ] || fail "get db.port 不符"
[ "$("$TMP/cfg" get "$CFG" db.enabled)" = "false" ] || fail "get db.enabled 不符"
if "$TMP/cfg" get "$CFG" missing >/dev/null 2>&1; then fail "缺失键应退出 1"; fi

EXPECTED=$'line1\nline2 "q" \\ end'
[ "$(strip_cr "$("$TMP/cfg" get "$CFG" quoted)")" = "$EXPECTED" ] || fail "引号转义不符"

KEYS="$("$TMP/cfg" keys "$CFG")"
[ "$(strip_cr "$(echo "$KEYS" | head -1)")" = "db.enabled" ] || fail "keys 未排序: $KEYS"
echo "$KEYS" | grep -q '^quoted$' || fail "keys 缺少 quoted"

JSON="$("$TMP/cfg" list "$CFG" -json)"
echo "$JSON" | grep -q '"debug":true' || fail "JSON 缺少 debug"
echo "$JSON" | grep -q '"db.port":5432' || fail "JSON 缺少数字 db.port"

printf 'bad line\n' > "$TMP/bad.cfg"
if "$TMP/cfg" list "$TMP/bad.cfg" >/dev/null 2>&1; then fail "坏配置应失败"; fi
"$TMP/cfg" list "$TMP/bad.cfg" 2>&1 | grep -q "缺少 '='" || fail "缺少诊断信息"

echo "cfg smoke OK"
