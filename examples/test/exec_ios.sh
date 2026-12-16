#!/usr/bin/env bash
# NSOAR_TEST_EXEC_PREFIX 适配器：把「执行本机路径的可执行文件」翻译成
# 「在已启动的 iOS simulator 内用 simctl spawn 执行」。
#
#   xcrun simctl boot <UDID>
#   NSOAR_TEST_EXEC_PREFIX="bash examples/test/exec_ios.sh" \
#   NSOAR_IOS_SIM_SDK="$(xcrun --sdk iphonesimulator --show-sdk-path)" \
#   nsoar test --target ios-simulator-arm64 examples/test/conformance
#
# 环境变量：
#   NSOAR_IOS_UDID  目标模拟器 UDID（必须已 boot；未设置则取第一个可用 iPhone）
#   NSOAR_IOS_WORKDIR 模拟器内的可写工作目录（默认 /tmp）
#
# 注意：simctl spawn 直接执行宿主路径的二进制（模拟器与宿主共享文件系统），
# 不需要 push。工作目录用 cd 前缀，保证依赖相对路径写文件的用例可运行。
set -u
exe="${1:?用法: $0 <本机可执行文件路径> [参数...]}"
shift

udid="${NSOAR_IOS_UDID:-}"
if [ -z "$udid" ]; then
	udid=$(xcrun simctl list devices available | awk -F '[()]' '/iPhone/ && /(Shutdown|Booted)/ {print $2; exit}')
fi
[ -n "$udid" ] || { echo "exec_ios: 没有可用的 iPhone simulator" >&2; exit 126; }

workdir="${NSOAR_IOS_WORKDIR:-/tmp}"
# 参数原样传递（用例可能带参数，如基准的 n）。
quoted=""
for a in "$@"; do quoted="$quoted $(printf '%s' "$a" | sed "s/'/'\\\\''/g; s/^/'/; s/$/'/")"; done

cd "$workdir" 2>/dev/null || cd /tmp
# shellcheck disable=SC2086
exec xcrun simctl spawn "$udid" "$exe" $quoted
