#!/usr/bin/env bash
# Android 运行验证（CI 用）：在 TCG 模拟器上无法在时间预算内跑完 1558
# 个用例（实测串行 >90 分钟、jobs=4 仍 >50 分钟）。方案：
#
#   1. 全量**构建**验证（NSOAR_TEST_BUILD_ONLY=1）——覆盖全部用例；
#   2. 运行**抽样**：挑选有代表性的分类目录逐批在设备上真实执行。
#
# 每层都要求 0 失败；任何一层失败即整体失败。
#
# 环境变量：
#   NSOAR_ANDROID_DIRS  逗号分隔的分类目录名（默认见下方 SAMPLE_DIRS）
#   NSOAR_TEST_JOBS     并发度（默认 4）
set -u
cd "$(dirname "$0")/../.."

NDK="${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-${NSOAR_NDK:-}}}"
[ -n "$NDK" ] || { echo "未设置 ANDROID_NDK_HOME" >&2; exit 1; }
SYSROOT=""
for cand in $(find "$NDK" -type d -name sysroot 2>/dev/null); do
	[ -d "$cand/usr/include" ] && { SYSROOT="$cand"; break; }
done
[ -n "$SYSROOT" ] || { echo "未找到 NDK sysroot（$NDK）" >&2; exit 1; }
echo "NDK sysroot: $SYSROOT"
echo "ABI: $(adb shell getprop ro.product.cpu.abi 2>/dev/null | tr -d '\r')"

NSOAR=./Nsoar/bin/nsoar
[ -x "$NSOAR" ] || { echo "找不到编译器 $NSOAR" >&2; exit 1; }

export NSOAR_TEST_EXEC_PREFIX="bash examples/test/exec_android.sh"
export NSOAR_TEST_JOBS="${NSOAR_TEST_JOBS:-4}"
export NSOAR_TEST_TIMEOUT="${NSOAR_TEST_TIMEOUT:-120}"
export NSOAR_TEST_SKIP_CAPABILITY=1

fail=0

# ---- 1. 全量构建验证 ----
echo "=== [1/2] Android 全量构建验证（1558 用例，不执行）==="
NSOAR_TEST_BUILD_ONLY=1 "$NSOAR" test --target android-amd64 --sysroot "$SYSROOT" \
	examples/test/conformance 2>&1 | tail -6
rc=${PIPESTATUS[0]}
echo "--- 全量构建退出码: $rc"
[ $rc -ne 0 ] && fail=1

# ---- 2. 运行抽样 ----
# 每个分类目录完整跑。分类数约 36，这里挑 5 个覆盖面最广、用例密度适中
# 的分类——共约 265 个用例，TCG 模拟器上约 10 分钟可完成
# （全量 1558 个约需 90+ 分钟，超出 job 预算）。
SAMPLE_DIRS="${NSOAR_ANDROID_DIRS:-array,string,struct,error_handling,generics}"
echo "=== [2/2] 运行抽样：$SAMPLE_DIRS ==="
for d in $(echo "$SAMPLE_DIRS" | tr ',' ' '); do
	dir="examples/test/conformance/$d"
	[ -d "$dir" ] || { echo "skip 不存在的分类 $d"; continue; }
	echo "--- 运行 $d"
	"$NSOAR" test --target android-amd64 --sysroot "$SYSROOT" "$dir" 2>&1 | tail -4
	rc=${PIPESTATUS[0]}
	echo "--- $d 退出码: $rc"
	[ $rc -ne 0 ] && fail=1
done

echo "=== Android 结果: $([ $fail -eq 0 ] && echo 全部通过 || echo 有失败) ==="
exit $fail
