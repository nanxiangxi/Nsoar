#!/usr/bin/env bash
# Soundness 门禁：**编译通过 ⇒ 运行安全**（A 项终极目标）。
#
# 要检验的蕴含关系：
#   对每个编译器**接受**的程序（编译成功），在 ASan 下运行时
#   - 不得出现内存错误（use-after-free / 越界 / 双重释放 / 栈溢出）；
#   - 不得信号崩溃（访问违例）；
#   - 允许**定义良好的受控终止**（除零/移位越界/未处理错误/契约违反）——
#     这些是语言语义的一部分，由 `[Nsoar Panic]` / `unhandled error:` 标记。
#
# 检验分三层：
#   1. conformance 全量在 ASan 下跑一遍（普通 + panic 用例都在内）；
#   2. 差分生成程序在 ASan 下跑（覆盖随机组合，最容易触发边界问题）；
#   3. 鲁棒性扫描（非法输入不能让编译器自己崩）。
#
# 任何一层出现内存错误即门禁失败，并打印证据。
#
# 用法：bash examples/test/soundness.sh
#   NSOAR=...     指定编译器
#   SOUND_FUZZ=N  差分种子数（默认 6，每种子 12 例）
set -u
NSOAR="${NSOAR:-./Nsoar/bin/nsoar.exe}"
FUZZ_SEEDS="${SOUND_FUZZ:-6}"

if [ ! -x "$NSOAR" ]; then
	echo "找不到编译器: $NSOAR" >&2
	exit 2
fi

FAIL=0

echo "=== [1/3] conformance 全量（ASan）==="
CONF_OUT=$(mktemp)
"$NSOAR" test --asan examples/test/conformance 2>&1 | tee "$CONF_OUT" | tail -3
if ! grep -qE "^[0-9]+/[0-9]+ 通过, 0 失败" "$CONF_OUT"; then
	echo "!! conformance 在 ASan 下未全过——见上方输出"
	FAIL=1
fi
# 显式再查一遍内存错误标记（万一汇总行正常但中间夹了报告）。
if grep -qE "AddressSanitizer|LeakSanitizer|EXCEPTION_ACCESS_VIOLATION|0xC0000005" "$CONF_OUT"; then
	echo "!! conformance 输出中出现内存错误标记："
	grep -E "AddressSanitizer|LeakSanitizer|EXCEPTION_ACCESS_VIOLATION|0xC0000005" "$CONF_OUT" | head -5
	FAIL=1
fi
rm -f "$CONF_OUT"

echo ""
echo "=== [2/3] 差分生成程序（ASan）==="
if ! FUZZ_ASAN=1 bash examples/test/fuzzdiff.sh "$FUZZ_SEEDS" 12; then
	echo "!! 差分程序在 ASan 下出现失败"
	FAIL=1
fi

echo ""
echo "=== [3/3] 编译器鲁棒性 ==="
if ! bash examples/test/compiler_robustness.sh; then
	echo "!! 编译器自身在某个输入上崩溃或产出非法 IR"
	FAIL=1
fi

echo ""
if [ "$FAIL" -eq 0 ]; then
	echo "===== soundness: 编译通过 ⇒ 运行安全（三层检查全过）====="
else
	echo "===== soundness: 发现违例（见上方 !! 标记）====="
	exit 1
fi
