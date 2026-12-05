#!/usr/bin/env bash
# httpbench 冒烟：启动本地 keep-alive 服务器，跑文本与 JSON 两种输出。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
PORT=$((20000 + RANDOM % 20000))
SPID=""
cleanup() { [ -n "$SPID" ] && kill "$SPID" 2>/dev/null; rm -rf "$TMP"; }
trap cleanup EXIT

"$NSOAR" build "$ROOT/examples/tools/httpbench" -o "$TMP/httpbench" || exit 1
"$NSOAR" build "$ROOT/examples/test/httpbench_server/main.nsr" -o "$TMP/server" || exit 1
"$TMP/server" -port "$PORT" &
SPID=$!
sleep 1

OUT="$("$TMP/httpbench" -url "http://127.0.0.1:$PORT/" -n 200 -c 8)"
echo "$OUT"
echo "$OUT" | grep -q "^ok: 200$" || { echo "FAIL: 文本模式 ok != 200" >&2; exit 1; }
echo "$OUT" | grep -q "^failed: 0$" || { echo "FAIL: 文本模式 failed != 0" >&2; exit 1; }

JSON="$("$TMP/httpbench" -url "http://127.0.0.1:$PORT/" -n 50 -c 5 -json)"
echo "$JSON"
echo "$JSON" | grep -q '"ok":50' || { echo "FAIL: JSON 模式 ok != 50" >&2; exit 1; }
echo "$JSON" | grep -q '"failed":0' || { echo "FAIL: JSON 模式 failed != 0" >&2; exit 1; }

echo "httpbench smoke OK (port $PORT)"
