#!/usr/bin/env bash
# iOS 模拟器全量运行验证（CI 用）。
#
# 与 Android 的 TCG 模拟器不同，iOS simulator 与宿主同内核、原生速度，
# 可以按正常节奏跑完整 conformance（编译 + 逐用例运行 + .expected 比对）。
#
# 依赖：macOS + Xcode（xcrun/xcodebuild 可用），Apple Silicon（arm64 模拟器）。
#
# 环境变量：
#   NSOAR_IOS_SIM_SDK   模拟器 SDK（默认 xcrun --sdk iphonesimulator）
#   NSOAR_IOS_UDID      指定模拟器；默认取第一个可用 iPhone
#   NSOAR_IOS_TEST_DIRS 测试目录（默认 examples/test/conformance）
#   NSOAR_TEST_JOBS     编译并发度（默认 3）
#   NSOAR_TEST_TIMEOUT  单用例运行超时秒（默认 60；simctl spawn 有启动开销）
set -u
cd "$(dirname "$0")/../.."

SIM_SDK="${NSOAR_IOS_SIM_SDK:-$(xcrun --sdk iphonesimulator --show-sdk-path)}"
[ -n "$SIM_SDK" ] || { echo "找不到 iOS simulator SDK" >&2; exit 1; }
export NSOAR_IOS_SIM_SDK="$SIM_SDK"
echo "iOS simulator SDK: $SIM_SDK"

UDID="${NSOAR_IOS_UDID:-}"
if [ -z "$UDID" ]; then
	UDID=$(xcrun simctl list devices available | awk -F '[()]' '/iPhone/ && /(Shutdown|Booted)/ {print $2; exit}')
fi
[ -n "$UDID" ] || { echo "没有可用的 iPhone simulator" >&2; exit 1; }
echo "simulator UDID: $UDID"
xcrun simctl boot "$UDID" 2>/dev/null || true
xcrun simctl bootstatus "$UDID" -b

cleanup() { xcrun simctl shutdown "$UDID" >/dev/null 2>&1 || true; }
trap cleanup EXIT

NSOAR=./Nsoar/bin/nsoar
[ -x "$NSOAR" ] || { echo "找不到编译器 $NSOAR" >&2; exit 1; }

export NSOAR_IOS_UDID="$UDID"
export NSOAR_TEST_EXEC_PREFIX="bash examples/test/exec_ios.sh"
export NSOAR_TEST_JOBS="${NSOAR_TEST_JOBS:-3}"
export NSOAR_TEST_TIMEOUT="${NSOAR_TEST_TIMEOUT:-60}"
# iOS 沙箱不提供进程模型：os.StartProcess/Exec 等被语义层拒绝是正确行为，
# 记为 capability_skip 而不是失败（只认平台能力诊断，其它编译错误仍失败）。
export NSOAR_TEST_SKIP_CAPABILITY=1

DIRS="${NSOAR_IOS_TEST_DIRS:-examples/test/conformance}"
echo "=== iOS simulator conformance: $DIRS ==="
"$NSOAR" test --target ios-simulator-arm64 "$DIRS"
rc=$?
echo "=== iOS simulator 退出码: $rc ==="
exit $rc
