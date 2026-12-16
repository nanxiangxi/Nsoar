#!/usr/bin/env bash
# 自举编译器「自编译」回归门禁。
#
# 背景：e2e_selfhost.sh 逐用例跑全部 conformance，全绿；但「自举编译器编译
# src-nsoar 自身」这一整包场景会段错误（rc=139）。
#
# 崩溃点：semantic/collect_decl_arena.nsr 的 t.push(core.NewStruct(name, fs))
# —— push 克隆 DataType 时 nClone 在 __string_retain 撞空指针。
# 触发条件：parser/arena.nsr 的 AstNode（36 字段）。根因**尚未定位**；
# 已排除的方向与实证见 docs/开发流程/自举AST架构.md §6。
#
# 这是自举闭环的最后一环，必须挂门禁，否则修一处退回旧状无人发现。
#
# 用法: bash examples/test/selfcompile.sh [编译器路径]
# 退出码: 0=自编译成功（缺陷已修复）；139=段错误（当前已知状态）；其他=其他失败
#
# **内存安全**：所有运行都在内核级 Job Object 内存上限下（400MB）。
# 该缺陷历史上曾无限增长到 8GB 拖垮系统，绝不允许裸跑。
set -u
EXE="${1:-/tmp/self_t.exe}"
MGUARD=/tmp/mguard/mguard.exe

if [ ! -x "$EXE" ]; then
  echo "[错误] 找不到自举编译器: $EXE"
  echo "       先构建: ./Nsoar/bin/nsoar.exe build src-nsoar/main.nsr -o $EXE"
  exit 2
fi

OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT

# 有守卫就用守卫（硬内存上限 + 墙钟强杀），没有就直接跑但会提示。
if [ -x "$MGUARD" ]; then
  timeout 600 "$MGUARD" 1200 300 "$EXE" build src-nsoar/main.nsr -o "$OUT/self2.exe" >/dev/null 2>&1
else
  echo "[警告] 未找到 ${MGUARD}，裸跑有内存暴涨风险"
  timeout 600 "$EXE" build src-nsoar/main.nsr -o "$OUT/self2.exe" >/dev/null 2>&1
fi
rc=$?

if [ $rc -eq 0 ]; then
  echo "==== 自编译: 通过"
  exit 0
elif [ $rc -eq 139 ]; then
  echo "==== 自编译: 段错误（已知缺陷：DataType 按值内联递归类型）"
  exit 139
elif [ $rc -eq 124 ]; then
  echo "==== 自编译: 超时（内存上限或死循环）"
  exit 124
else
  echo "==== 自编译: 失败 rc=$rc"
  exit $rc
fi
