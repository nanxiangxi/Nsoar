#!/usr/bin/env bash
# 实际生产力验证：构建 examples/webapp（多包 HTTP 服务），启动后请求
# 页面与 JSON API，校验响应。默认可在 Windows/macOS/Linux 运行。
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
if [ ! -x "$NSOAR" ]; then NSOAR="$ROOT/Nsoar/bin/nsoar"; fi
if [ ! -x "$NSOAR" ]; then echo "找不到编译器: $NSOAR" >&2; exit 1; fi

PORT="${WEBAPP_PORT:-18089}"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
EXE="$TMP/webapp.exe"
if ! "$NSOAR" build "$ROOT/examples/webapp" -o "$EXE" >"$TMP/build.log" 2>&1; then
	echo "FAIL(build)" >&2
	cat "$TMP/build.log" >&2
	exit 1
fi

"$EXE" "$PORT" >"$TMP/run.log" 2>&1 &
PID=$!
cleanup() { kill "$PID" >/dev/null 2>&1 || true; }
trap 'cleanup; rm -rf "$TMP"' EXIT

# 等端口就绪（最多 10s）
ok=0
for _ in $(seq 1 100); do
	if curl -s -m 2 "http://127.0.0.1:$PORT/api/health" >"$TMP/health.json" 2>/dev/null; then
		ok=1; break
	fi
	sleep 0.1
done
if [ $ok -ne 1 ]; then
	echo "FAIL(start) 服务未就绪" >&2
	cat "$TMP/run.log" >&2
	exit 1
fi

fail=0
check() { # check <desc> <expected-substr> <url>
	if ! curl -s -m 5 "$3" | grep -q "$2"; then
		echo "FAIL($1): $3 缺少 '$2'" >&2
		fail=$((fail+1))
	else
		echo "ok $1"
	fi
}
check health "\"status\":\"ok\"" "http://127.0.0.1:$PORT/api/health"
check fib "\"fib\":55" "http://127.0.0.1:$PORT/api/fib?n=10"
check echo "hello" "http://127.0.0.1:$PORT/api/echo?msg=hello"
check page "Nsoar Web Server" "http://127.0.0.1:$PORT/"

echo "===== webapp smoke: $((4-fail)) 通过, $fail 失败 ====="
[ $fail -eq 0 ]
