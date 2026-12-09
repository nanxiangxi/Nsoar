#!/usr/bin/env bash
# Android 验证（CI 用）。
#
# GitHub Linux runner 无 KVM → Android emulator 走 TCG 软件模拟。两条约束：
#   ① 测试运行器用进程内互斥量**串行化每个用例的执行**（避免计时断言互相
#      干扰），所以每个用例都要一次「adb push + 执行 + 清理」且严格串行，
#      单台模拟器跑全量需要 90 分钟以上；
#   ② 每个用例的**编译**发生在宿主上，可以并行（NSOAR_TEST_JOBS）。
#
# 因此拆成两件事，可任意组合：
#   · 全量**构建**验证（不需要模拟器，宿主交叉编译全部用例）；
#   · 运行：单台模拟器跑一个子集，CI 用 6 个并行 job 分片覆盖全部用例。
#
# 用法：
#   bash run_android_verify.sh                    # 全量构建 + 默认抽样
#   NSOAR_ANDROID_SKIP_BUILD=1 \
#   NSOAR_ANDROID_DIRS="memory,esc" \
#     bash run_android_verify.sh                  # 只跑指定分类
#
# 环境变量：
#   NSOAR_ANDROID_DIRS      逗号分隔的分类目录名（空 = 全部分类）
#   NSOAR_ANDROID_SKIP_BUILD=1  跳过全量构建（分片运行时用，构建由另一 job 负责）
#   NSOAR_TEST_JOBS         编译并发度（默认 4）
#   NSOAR_TEST_TIMEOUT      单用例运行超时秒（默认 120；TCG 执行慢）
set -u
cd "$(dirname "$0")/../.."

NDK="${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-${NSOAR_NDK:-}}}"
[ -n "$NDK" ] || { echo "未设置 ANDROID_NDK_HOME" >&2; exit 1; }
# NDK 版本间布局不同（r27 toolchains/llvm/prebuilt/<tag>/sysroot，r30 更深）。
# 不硬编码深度，全树找第一个含 usr/include 的 sysroot。
SYSROOT=""
for cand in $(find "$NDK" -type d -name sysroot 2>/dev/null); do
	[ -d "$cand/usr/include" ] && { SYSROOT="$cand"; break; }
done
[ -n "$SYSROOT" ] || { echo "未找到 NDK sysroot（$NDK）" >&2; exit 1; }
echo "NDK sysroot: $SYSROOT"

NSOAR=./Nsoar/bin/nsoar
[ -x "$NSOAR" ] || { echo "找不到编译器 $NSOAR" >&2; exit 1; }

fail=0

# ---- 1. 全量构建验证（不需要模拟器）----
if [ "${NSOAR_ANDROID_SKIP_BUILD:-0}" != "1" ]; then
	echo "=== [1/2] Android 全量构建验证（全部用例，不执行）==="
	# 只用构建模式，此时 NSOAR_TEST_EXEC_PREFIX 不应生效（不执行产物）。
	NSOAR_TEST_BUILD_ONLY=1 NSOAR_TEST_SKIP_CAPABILITY=1 "$NSOAR" test \
		--target android-amd64 --sysroot "$SYSROOT" \
		examples/test/conformance 2>&1 | tail -6
	rc=${PIPESTATUS[0]}
	echo "--- 全量构建退出码: $rc"
	[ $rc -ne 0 ] && fail=1
fi

# ---- 2. 运行（需要已 boot 的模拟器）----
# 默认抽样 5 个覆盖面最广的分类（用例数随套件增长，不在此写死），用于
# 非分片场景；CI 分片（android-full-{1..6}）由 matrix 显式传入分类子集，
# 六片合计即全量。
# 显式设置 NSOAR_ANDROID_DIRS="" 表示「全部分类」。
if [ "${NSOAR_ANDROID_DIRS+x}" = "x" ] && [ -z "$NSOAR_ANDROID_DIRS" ]; then
	DIRS=$(ls -d examples/test/conformance/*/ | xargs -n1 basename | tr '\n' ',' | sed 's/,$//')
else
	DIRS="${NSOAR_ANDROID_DIRS:-array,string,struct,error_handling,generics}"
fi
echo "=== [2/2] 运行：$DIRS ==="
# boot 标记 ≠ 系统服务就绪：紧接着 boot_completed 时 `adb shell true` 也会
# 偶发 Broken pipe，然后误判整片失败（run 137 shard 1 一个用例都没跑）。
# 这里显式等到系统真正能执行命令再开始。
for i in $(seq 1 60); do
	adb shell true >/dev/null 2>&1 && break
	echo "等待 adb shell 就绪（$i）"
	sleep 5
done
echo "ABI: $(adb shell getprop ro.product.cpu.abi 2>/dev/null | tr -d '\r')"

export NSOAR_TEST_EXEC_PREFIX="bash examples/test/exec_android.sh"
export NSOAR_TEST_JOBS="${NSOAR_TEST_JOBS:-4}"
export NSOAR_TEST_TIMEOUT="${NSOAR_TEST_TIMEOUT:-120}"
export NSOAR_TEST_SKIP_CAPABILITY=1

for d in $(echo "$DIRS" | tr ',' ' '); do
	dir="examples/test/conformance/$d"
	[ -d "$dir" ] || { echo "skip 不存在的分类 $d"; continue; }
	echo "--- 运行 $d"
	# 结果行与失败明细必须都保留：只 tail 末尾会把 FAIL 用例名吞掉，
	# 事后无法从 CI 日志判断到底哪个用例失败（踩过）。失败时还要把
	# 「=== FAIL: xxx ===」之后的期望/实际差异打出来，否则只知道名字
	# 不知道差在哪（也踩过）。
	full="$("$NSOAR" test --target android-amd64 --sysroot "$SYSROOT" "$dir" 2>&1)"
	rc=$?
	echo "$full" | grep -E "=== FAIL:|^FAIL |^错误|通过, " || echo "$full" | tail -4
	if [ $rc -ne 0 ]; then
		echo "--- $d 失败明细（=== FAIL: 块）---"
		echo "$full" | awk '/=== FAIL: /{p=1} p{print}'
	fi
	echo "--- $d 退出码: $rc"
	[ $rc -ne 0 ] && fail=1
done

echo "=== Android 结果: $([ $fail -eq 0 ] && echo 全部通过 || echo 有失败) ==="
exit $fail
