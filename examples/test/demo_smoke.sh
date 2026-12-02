#!/usr/bin/env bash
# 演示项目构建冒烟：webapp + 4 个 demo 必须全部编译通过（S5/S8 默认严格）。
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
if [ ! -x "$NSOAR" ]; then NSOAR="$ROOT/Nsoar/bin/nsoar"; fi
if [ ! -x "$NSOAR" ]; then echo "找不到编译器: $NSOAR" >&2; exit 1; fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
fail=0
for p in webapp demo/echoserver demo/httpd demo/notes demo/todo; do
	if "$NSOAR" build "$ROOT/examples/$p" -o "$TMP/$(basename $p).exe" >"$TMP/$(basename $p).log" 2>&1; then
		echo "ok $p"
	else
		echo "FAIL(build) $p" >&2
		cat "$TMP/$(basename $p).log" >&2
		fail=$((fail+1))
	fi
done
echo "===== demo smoke: $((5-fail)) 通过, $fail 失败 ====="
[ $fail -eq 0 ]
