#!/usr/bin/env bash
# NSOAR_TEST_EXEC_PREFIX 适配器：把「执行本机路径的可执行文件」翻译成
# 「adb push 到 Android 设备后执行」。
#
#   NSOAR_TEST_EXEC_PREFIX="bash examples/test/exec_android.sh" \
#   nsoar test --target android-arm64 --sysroot "$NDK/sysroot" examples/test/conformance
#
# 约定：测试运行器会把可执行文件的**本机绝对路径**作为第一个参数传入，
# 我们的职责是把它送到设备上运行并把 stdout/stderr/退出码原样带回来。
#
# 并发安全：conformance 用例的产物通常都叫 `main`，若用 basename 当远端名，
# 并行执行时多个用例会互相覆盖/删除。远端文件名按「父目录名 + basename +
# 本进程 pid」派生，保证唯一。
#
# 环境变量：
#   NSOAR_ADB         adb 可执行文件（默认 adb）
#   NSOAR_ANDROID_DIR 设备上的工作目录（默认 /data/local/tmp）
set -u
exe="${1:?用法: $0 <本机可执行文件路径> [参数...]}"
shift
ADB=${NSOAR_ADB:-adb}
DIR=${NSOAR_ANDROID_DIR:-/data/local/tmp}
parent=$(basename "$(dirname "$exe")")
base=$(basename "$exe")
remote="$DIR/nsoar_ut_${parent}_${base}_$$"

# stderr 必须滤掉 adb 自己的进度输出，否则会混进程序的 stdout 判定。
"$ADB" push "$exe" "$remote" >/dev/null 2>&1 || {
	echo "exec_android: adb push 失败" >&2
	exit 126
}
"$ADB" shell "chmod 755 $remote" >/dev/null 2>&1
# 用例依赖相对路径写文件（如 file smoke），必须在可写目录里执行。
# 参数只保留可打印部分，避免引号注入。
args=""
for a in "$@"; do
	args="$args $(printf '%s' "$a" | sed "s/'/'\\\\''/g; s/^/'/; s/$/'/")"
done
"$ADB" shell "cd $DIR && ./$(basename "$remote") $args"
rc=$?
"$ADB" shell "rm -f $remote" >/dev/null 2>&1 || true
exit $rc
