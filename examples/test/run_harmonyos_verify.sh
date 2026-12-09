#!/usr/bin/env bash
# HarmonyOS 运行验证（CI 用）。
#
# 鸿蒙目标三元组是 aarch64-unknown-linux-ohos：aarch64 + musl + Linux 内核
# ABI。构建产物是 `ELF aarch64, interpreter /lib/ld-musl-aarch64.so.1`。
# 因此**可以在 x86_64 Linux 上用 qemu-aarch64 用户态模拟真跑**，前提是给一个
# aarch64 musl 根文件系统：
#
#   · 不能直接用 SDK 的 <sysroot> 当 -L 根：那里面 `usr/lib/aarch64-linux-ohos/
#     libc.so` 是**链接期用的 stub**（static-pie linked、无动态装载能力），当
#     loader 会段错误（本地实测 rc=139）。
#   · 用 Alpine aarch64 minirootfs（纯 musl、无 glibc 污染）即可正常装载执行。
#
# 验证边界（必须如实记录）：
#   · 这是 **ABI 级运行验证**（同样的目标三元组、同样的 musl libc 接口、同样的
#     Linux 系统调用），不是鸿蒙真机/DevEco 模拟器验证。鸿蒙专有的
#     `libnet_ssl.so`、HDF、ArkUI 等不在本验证范围，也无从验证。
#   · TLS/HTTP 用例在 harmonyos 目标被平台能力门禁编译期拒绝（NDK 只有自有
#     libnet_ssl.so），NSOAR_TEST_SKIP_CAPABILITY 只跳过该类诊断。
#
# 用法：
#   bash examples/test/run_harmonyos_verify.sh                 # 全量构建 + 全量运行
#   NSOAR_OHOS_SDK=/path/to/native bash examples/test/run_harmonyos_verify.sh
#   NSOAR_HARMONYOS_DIRS="array,string" bash ...               # 只跑指定分类
#   NSOAR_HARMONYOS_SKIP_BUILD=1 bash ...                      # 跳过全量构建
#
# 环境变量：
#   NSOAR_OHOS_SDK          OpenHarmony SDK 的 native 目录（默认 $NSOAR_OHOS_SDK_DIR）
#   NSOAR_HARMONYOS_ROOTFS  预先准备好的 aarch64 musl 根（默认自动下载 Alpine）
#   NSOAR_HARMONYOS_DIRS    逗号分隔的分类（空 = 全部）
#   NSOAR_HARMONYOS_SKIP_BUILD=1  跳过全量构建门禁
#   NSOAR_QEMU_AARCH64      qemu 可执行文件（默认 qemu-aarch64-static）
#   NSOAR_TEST_JOBS         编译并发度（默认 4）
#   NSOAR_TEST_TIMEOUT      单用例超时秒（默认 300；qemu 模拟偏慢，200 并发 TCP 尤甚）
set -u
cd "$(dirname "$0")/../.."

SDK="${NSOAR_OHOS_SDK:-${NSOAR_OHOS_SDK_DIR:-}}"
[ -n "$SDK" ] || { echo "未设置 NSOAR_OHOS_SDK（OpenHarmony SDK 的 native 目录）" >&2; exit 1; }
# SDK 布局：<native>/sysroot 直接存在，或 <native>/native/sysroot（华为包双层）。
SR=""
for cand in "$SDK/sysroot" "$SDK/native/sysroot"; do
	[ -d "$cand/usr/include" ] && { SR="$cand"; break; }
done
[ -n "$SR" ] || SR="$(find "$SDK" -maxdepth 3 -type d -name sysroot 2>/dev/null | head -1)"
[ -n "$SR" ] && [ -d "$SR/usr/include" ] || { echo "未找到 OpenHarmony sysroot（$SDK）" >&2; exit 1; }
# CompileFlagsFor 通过 OHOS_NDK_HOME→dirname(sysroot) 找 resource-dir/compiler-rt。
export OHOS_NDK_HOME="$(dirname "$SR")"
echo "OHOS sysroot: $SR"

NSOAR=./Nsoar/bin/nsoar
[ -x "$NSOAR" ] || { echo "找不到编译器 $NSOAR" >&2; exit 1; }

QEMU="${NSOAR_QEMU_AARCH64:-qemu-aarch64-static}"
command -v "$QEMU" >/dev/null 2>&1 || { echo "找不到 $QEMU（apt install qemu-user-static）" >&2; exit 1; }

# aarch64 musl 根：Alpine minirootfs（约 4 MB，纯 musl）。
ROOT="${NSOAR_HARMONYOS_ROOTFS:-/tmp/ohos-musl-root}"
if [ ! -x "$ROOT/lib/ld-musl-aarch64.so.1" ]; then
	url="${NSOAR_ALPINE_URL:-https://dl-cdn.alpinelinux.org/alpine/v3.20/releases/aarch64/alpine-minirootfs-3.20.3-aarch64.tar.gz}"
	echo "下载 aarch64 musl 根: $url"
	rm -rf "$ROOT"; mkdir -p "$ROOT"
	if command -v curl >/dev/null 2>&1; then curl -fsSL "$url"
	else wget -qO- "$url"; fi | tar xz -C "$ROOT"
fi
[ -x "$ROOT/lib/ld-musl-aarch64.so.1" ] || { echo "musl 根不完整: $ROOT" >&2; exit 1; }
echo "musl 根: $ROOT"

fail=0

# ---- 1. 全量构建门禁 ----
if [ "${NSOAR_HARMONYOS_SKIP_BUILD:-0}" != "1" ]; then
	echo "=== [1/2] HarmonyOS 全量构建（1558 用例，不执行）==="
	NSOAR_TEST_BUILD_ONLY=1 NSOAR_TEST_SKIP_CAPABILITY=1 "$NSOAR" test \
		--target harmonyos-arm64 --sysroot "$SR" \
		examples/test/conformance 2>&1 | tail -6
	rc=${PIPESTATUS[0]}
	echo "--- 全量构建退出码: $rc"
	[ $rc -ne 0 ] && fail=1
fi

# ---- 2. 运行（qemu-aarch64 + musl 根）----
if [ "${NSOAR_HARMONYOS_DIRS+x}" = "x" ] && [ -z "$NSOAR_HARMONYOS_DIRS" ]; then
	DIRS=$(ls -d examples/test/conformance/*/ | xargs -n1 basename | tr '\n' ',' | sed 's/,$//')
else
	DIRS="${NSOAR_HARMONYOS_DIRS:-}"
fi

export NSOAR_TEST_EXEC_PREFIX="$QEMU -L $ROOT"
export NSOAR_TEST_JOBS="${NSOAR_TEST_JOBS:-4}"
export NSOAR_TEST_TIMEOUT="${NSOAR_TEST_TIMEOUT:-300}"
export NSOAR_TEST_SKIP_CAPABILITY=1

# esc/90 是纯计时断言（取消延迟必须远小于跑完整个循环）。qemu 用户态模拟
# 把派生线程的调度/取消路径放大到与主循环同一量级，这类断言不具代表性，
# 与 linux-arm64 qemu job 采取同样的跳过策略；桌面原生平台仍全量执行。
export NSOAR_TEST_SKIP="${NSOAR_TEST_SKIP:-esc/90_cancel_in_cpu_loop}"

# run_all <标签|分类名>：跑一个集合，同时把完整输出落盘。
# 只往日志里打「FAIL 明细 + 结果行」：CI 日志空间有限；完整输出留在
# ${NSOAR_HARMONYOS_FULL_LOG:-/tmp/harmonyos-full.log} 供事后排查。
# 之前用 `| tail -N` 会把 FAIL 用例名吞掉，导致失败无法定位（踩过）。
run_all() {
	local label="$1" full rc log="${NSOAR_HARMONYOS_FULL_LOG:-/tmp/harmonyos-full.log}"
	# 不能用 `local full=$(...)`：那会吞掉退出码，rc 永远为 0。
	set +e
	if [ "$label" = "全量" ]; then
		full="$("$NSOAR" test --target harmonyos-arm64 --sysroot "$SR" examples/test/conformance 2>&1)"
	else
		full="$("$NSOAR" test --target harmonyos-arm64 --sysroot "$SR" "examples/test/conformance/$label" 2>&1)"
	fi
	rc=$?
	set -e
	{ echo "##### $label (rc=$rc) #####"; echo "$full"; } >> "$log"
	echo "$full" | grep -E "=== FAIL:|^FAIL |^错误|通过, " || echo "$full" | tail -4
	echo "--- $label 退出码: $rc（完整输出: $log）"
	[ $rc -ne 0 ] && fail=1
	return 0
}

if [ -z "$DIRS" ]; then
	echo "=== [2/2] 运行：全部分类 ==="
	run_all "全量"
else
	echo "=== [2/2] 运行：$DIRS ==="
	for d in $(echo "$DIRS" | tr ',' ' '); do
		dir="examples/test/conformance/$d"
		[ -d "$dir" ] || { echo "skip 不存在的分类 $d"; continue; }
		echo "--- 运行 $d"
		run_all "$d"
	done
fi

echo "=== HarmonyOS 结果: $([ $fail -eq 0 ] && echo 全部通过 || echo 有失败) ==="
exit $fail
