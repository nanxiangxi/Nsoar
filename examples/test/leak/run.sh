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
# POSIX 安装里编译器没有 .exe 后缀（CI 直接 `go build -o ../Nsoar/bin/nsoar`）。
if [ ! -x "$NSOAR" ] && [ -x "${NSOAR%.exe}" ]; then
	NSOAR="${NSOAR%.exe}"
fi
GUARD=${NSOAR_MGUARD:-mguard}
MB=${NSOAR_LEAK_MB:-8}
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

# guard_run <MB> <seconds> <command...>
# 有 mguard 时沿用硬内存上限；macOS 没有 mguard 时用 /usr/bin/time -l
# 读 maximum resident set size 做等价的峰值内存断言（CI macOS runner）。
guard_run() {
	local mb=$1 sec=$2
	shift 2
	if command -v "$GUARD" >/dev/null 2>&1 || [ -x "$GUARD" ]; then
		"$GUARD" "$mb" "$sec" "$@"
		return $?
	fi
	# Android 设备（由 exec_android.sh 转发执行）：没有 mguard、也常常没有
	# /usr/bin/time。用设备内 /proc/<pid>/status 的 VmHWM（峰值常驻集）做
	# 断言——这是内核维护的真实峰值，语义与 mguard 的硬上限一致。
	if [ -n "${NSOAR_ANDROID_DEVICE:-}" ]; then
		local exe="${1:?}"
		local remote name pid hwm
		name=$(basename "$exe")
		remote="/data/local/tmp/leak_$name"
		"${NSOAR_ADB:-adb}" push "$exe" "$remote" >/dev/null 2>&1 || return 126
		"${NSOAR_ADB:-adb}" shell "chmod 755 $remote" >/dev/null 2>&1
		# 后台起进程 → 轮询 VmHWM 到进程退出 → 回传 stdout 与峰值。
		# timeout 用设备自带 busybox/toybox 的 timeout；没有就直接跑。
		local out
		out=$("${NSOAR_ADB:-adb}" shell "
			cd /data/local/tmp
			( ./leak_$name & echo \$! > /tmp/leakpid.$name ) > /tmp/leakout.$name 2>&1
			pid=\$(cat /tmp/leakpid.$name)
			peak=0
			while kill -0 \$pid 2>/dev/null; do
				v=\$(sed -n 's/^VmHWM:[[:space:]]*\([0-9]*\) kB/\1/p' /proc/\$pid/status 2>/dev/null)
				[ -n \"\$v\" ] && [ \"\$v\" -gt \"\$peak\" ] && peak=\$v
				sleep 0.05
			done
			cat /tmp/leakout.$name
			echo \"__VKHWM__=\$peak\"
			rm -f /tmp/leakout.$name /tmp/leakpid.$name
		" 2>/dev/null)
		local rc=$?
		hwm=$(printf '%s\n' "$out" | sed -n 's/^__VKHWM__=\([0-9]*\)$/\1/p' | tail -1)
		printf '%s\n' "$out" | grep -v '^__VKHWM__='
		"${NSOAR_ADB:-adb}" shell "rm -f $remote" >/dev/null 2>&1 || true
		if [ -n "$hwm" ] && [ "$hwm" -gt "$((mb * 1024))" ]; then
			echo "mguard(android): 峰值 ${hwm}KB 超过上限 ${mb}MB" >&2
			return 99
		fi
		return $rc
	fi
	if [ "$(uname -s)" = "Darwin" ]; then
		local tf="$TMP/time.$$.txt"
		/usr/bin/time -l -o "$tf" "$@"
		local rc=$?
		local rss
		rss=$(awk '/maximum resident set size/{print $1}' "$tf" 2>/dev/null)
		# macOS 的 time -l 报的是**字节**（Linux time -v 是 KB）。
		if [ -n "$rss" ] && [ "$rss" -gt "$((mb * 1024 * 1024))" ]; then
			echo "mguard: 峰值 $((rss / 1024))KB 超过上限 ${mb}MB" >&2
			return 99
		fi
		return $rc
	fi
	# Linux/其他 POSIX 没有 mguard 时用 GNU time -v 的峰值 RSS（KB）。
	if /usr/bin/time -v true >/dev/null 2>&1; then
		local tf="$TMP/time.$$.txt"
		local rc
		if command -v timeout >/dev/null 2>&1; then
			timeout "$sec" /usr/bin/time -v -o "$tf" "$@"
		else
			/usr/bin/time -v -o "$tf" "$@"
		fi
		rc=$?
		local rss
		rss=$(awk '/Maximum resident set size/{print $NF}' "$tf" 2>/dev/null)
		if [ -n "$rss" ] && [ "$rss" -gt "$((mb * 1024))" ]; then
			echo "mguard: 峰值 ${rss}KB 超过上限 ${mb}MB" >&2
			return 99
		fi
		return $rc
	fi
	echo "找不到内存守卫 ${GUARD}（需要 mguard 或 GNU time）" >&2
	return 127
}

fail=0
pass=0
for src in examples/test/leak/*.nsr; do
	name=$(basename "$src" .nsr)
	if ! NSOAR_LEAK_PROOF=report NSOAR_OWNERSHIP_VERIFY=report \
		guard_run 4096 120 "$NSOAR" build --output "$TMP/$name.exe" "$src" >/dev/null 2>&1; then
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
	out=$(guard_run "$probe_mb" 120 "$TMP/$name.exe" 2>&1)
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
