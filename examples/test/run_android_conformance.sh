#!/usr/bin/env bash
# 在 Android 设备/模拟器上跑全量 conformance。
#
# 由 CI 的 android-emulator-runner 调用（该 action 把 script 的每一行当独立
# shell 执行，所以逻辑必须放在脚本里，不能内联多行）。
#
# 依赖：
#   ANDROID_NDK_HOME  NDK 根（GitHub runner 自带）
#   adb               在 PATH 上（模拟器已 boot）
#
# 环境变量：
#   NSOAR_TEST_JOBS   并发度（设备端串行更快：默认 1）
set -u
cd "$(dirname "$0")/../.."

NDK="${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-${NSOAR_NDK:-}}}"
[ -n "$NDK" ] || { echo "未设置 ANDROID_NDK_HOME" >&2; exit 1; }
# NDK 版本间布局不同：r27 在 toolchains/llvm/prebuilt/<tag>/sysroot，
# r30 更深。不硬编码深度，全树找第一个含 usr/include 的 sysroot。
SYSROOT=""
for cand in $(find "$NDK" -type d -name sysroot 2>/dev/null); do
	if [ -d "$cand/usr/include" ]; then
		SYSROOT="$cand"
		break
	fi
done
[ -n "$SYSROOT" ] || { echo "未找到 NDK sysroot（$NDK）" >&2; exit 1; }
echo "NDK sysroot: $SYSROOT"

NSOAR=./Nsoar/bin/nsoar
[ -x "$NSOAR" ] || { echo "找不到编译器 $NSOAR" >&2; exit 1; }

# 设备端：每个用例的编译在**宿主**上并行（这是主要耗时，NT 核并行可压到
# 几分钟）；只有 adb push/执行发生在设备侧。exec_android.sh 用唯一远端
# 文件名，因此并发安全。TCG 模拟器执行本身慢，并发 4 可把总时长压到
# 可接受范围（实测串行需要 >90 分钟）。
export NSOAR_TEST_EXEC_PREFIX="bash examples/test/exec_android.sh"
export NSOAR_TEST_JOBS="${NSOAR_TEST_JOBS:-4}"
export NSOAR_TEST_TIMEOUT="${NSOAR_TEST_TIMEOUT:-120}"
# 无 TLS 后端的用例被平台能力门禁拒绝是正确行为，记为 skip 而非失败。
export NSOAR_TEST_SKIP_CAPABILITY=1

# 可选：只跑指定目录（CI 分片可控时长时使用）。
DIRS="${1:-examples/test/conformance}"
echo "=== Android ($(adb shell getprop ro.product.cpu.abi 2>/dev/null | tr -d '\r')) conformance: $DIRS ==="
"$NSOAR" test --target android-amd64 --sysroot "$SYSROOT" $DIRS
rc=$?
echo "=== 设备端 conformance 退出码: $rc ==="
exit $rc
