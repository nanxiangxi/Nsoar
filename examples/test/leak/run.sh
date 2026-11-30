#!/usr/bin/env bash
# S8 泄漏回归套件：每个程序做 1M 次左右的循环，必须在**小内存上限**下
# 正常结束且产出非空。
#
# 为什么不用 ASan：运行时的静态 region / 作用域 arena 是自查分配器，ASan
# 跟踪不到（本套件发现的泄漏全部对 ASan 不可见）。这里用内存上限做兜底：
# 任何「每次迭代泄漏一份对象」都会把 RSS 推到上限而失败。
#
# 用法：
#   NSOAR=./Nsoar/bin/nsoar.exe \
#   NSOAR_MGUARD=/path/to/mguard \
#   ./examples/test/leak/run.sh
#
# 环境变量：
#   NSOAR          编译器（默认 ./Nsoar/bin/nsoar.exe）
#   NSOAR_MGUARD   内存守卫程序（默认 mguard；参数：<MB> <秒> <exe>）
#   NSOAR_LEAK_MB  每个程序的内存上限 MB（默认 8）

set -u
cd "$(dirname "$0")/../../.."

NSOAR=${NSOAR:-./Nsoar/bin/nsoar.exe}
GUARD=${NSOAR_MGUARD:-mguard}
MB=${NSOAR_LEAK_MB:-8}
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

fail=0
pass=0
for src in examples/test/leak/*.nsr; do
	name=$(basename "$src" .nsr)
	if ! NSOAR_LEAK_PROOF=report NSOAR_OWNERSHIP_VERIFY=report \
		"$GUARD" 4096 120 "$NSOAR" build --output "$TMP/$name.exe" "$src" >/dev/null 2>&1; then
		echo "FAIL(build) $name"
		fail=$((fail + 1))
		continue
	fi
	# 导入 json/http 的程序有 ~10MB 包级固定开销（字典/表），8MB 上限
	# 会误报；这类程序用更大的上限，仍能检出「每次迭代泄漏」的增长。
	probe_mb=$MB
	if grep -q '"json"\|"http"' "$src"; then
		probe_mb=24
	fi
	out=$("$GUARD" "$probe_mb" 120 "$TMP/$name.exe" 2>&1)
	rc=$?
	if [ $rc -ne 0 ]; then
		echo "FAIL(oom/crash) $name (rc=$rc)"
		fail=$((fail + 1))
		continue
	fi
	if [ -z "$out" ]; then
		# 内存上限触发时部分后端会静默丢输出；空输出同样按失败处理。
		echo "FAIL(no-output) $name"
		fail=$((fail + 1))
		continue
	fi
	echo "ok $name"
	pass=$((pass + 1))
done

echo "===== leak suite: $pass 通过, $fail 失败（内存上限 ${MB}MB）====="
[ $fail -eq 0 ]
