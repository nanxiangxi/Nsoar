#!/usr/bin/env bash
# 在已启动的 Android 模拟器上运行一个 Nsoar 可执行文件（adb push + shell）。
#
#   bash android_run_one.sh <host-path-to-binary>
#
# 工作目录用 /data/local/tmp：Android 上相对路径写入（file smoke）需要可写 cwd。
set -eu
bin="${1:?用法: $0 <binary>}"
name="$(basename "$bin")"
remote="/data/local/tmp/nsoar_smoke_$name"
adb push "$bin" "$remote" >/dev/null 2>&1
adb shell "chmod 755 $remote"
adb shell "cd /data/local/tmp && ./nsoar_smoke_$name"
adb shell "rm -f $remote" >/dev/null 2>&1 || true
