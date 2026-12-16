#!/usr/bin/env bash
# 编译器鲁棒性扫描（A 项：确保编译器完全安全）。
#
# 「安全」在这里是可机械验证的三条：
#   1. 编译器自身不崩：任何输入都不能让它 panic / 段错误 / ICE（退出码 6、
#      信号退出、Go 堆栈）。
#   2. 编译器不产出非法 IR：不能出现「生成的 LLVM IR 无效」——那说明前端
#      放行了它自己没能力正确翻译的输入。
#   3. 失败必须给出**用户可理解的诊断**：退出码只能是 0（成功）或 1
#      （诊断），不能是 2（用法错误）/6（ICE）/其它。
#
# 扫描对象：仓库里所有 `.nsr` 文件（conformance / examples / std / 工具），
# 以及可选的「截断变异」——把每个文件按比例截断，模拟未完成的输入。
#
# 用法：
#   bash examples/test/compiler_robustness.sh              # 全部 .nsr，只编译
#   bash examples/test/compiler_robustness.sh --truncate   # 额外做截断变异
#   bash examples/test/compiler_robustness.sh --limit 200  # 只扫前 200 个
#
# 环境变量：
#   NSOAR       编译器路径（默认 ./Nsoar/bin/nsoar.exe）
#   ROBUST_JOBS 并行度（默认 4；过高会与计时用例争抢）
set -u
NSOAR="${NSOAR:-./Nsoar/bin/nsoar.exe}"
JOBS="${ROBUST_JOBS:-4}"
TRUNCATE=0
LIMIT=0
while [ $# -gt 0 ]; do
	case "$1" in
	--truncate) TRUNCATE=1 ;;
	--limit) LIMIT="$2"; shift ;;
	*) echo "未知参数: $1" >&2; exit 2 ;;
	esac
	shift
done

if [ ! -x "$NSOAR" ]; then
	echo "找不到编译器: $NSOAR" >&2
	exit 2
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

# 收集目标：所有 .nsr。默认只扫 conformance + examples（覆盖面足够且能在
# CI 预算内跑完）；--all 扫描整个仓库（含 src-nsoar 的历史测试，很慢）。
LIST="$WORK/files.txt"
SCAN_ROOTS="./examples/test/conformance ./examples"
if [ "${ROBUST_ALL:-0}" = "1" ]; then
	SCAN_ROOTS="."
fi
find $SCAN_ROOTS -name '*.nsr' \
	-not -path './.git/*' \
	-not -path './Nsoar/pkg/deps/*' \
	-not -path '*/build-log-*' \
	-not -path './tmp_*' \
	-not -path './examples/test/zz*' \
	| sort -u >"$LIST"
if [ "$LIMIT" -gt 0 ]; then
	head -n "$LIMIT" "$LIST" >"$WORK/lim.txt" && mv "$WORK/lim.txt" "$LIST"
fi
TOTAL=$(wc -l <"$LIST" | tr -d ' ')
echo "[robustness] 扫描 $TOTAL 个 .nsr（并行度 $JOBS）"

# 单文件检查：编译并判定退出码与输出。
check_one() {
	local f="$1"
	local out rc
	# 输出到临时文件：既避免管道 SIGPIPE，也能同时看文本与退出码。
	out=$("$NSOAR" build "$f" 2>&1)
	rc=$?
	local bad=""
	if [ "$rc" -eq 6 ]; then
		bad="ICE(退出码6)"
	elif [ "$rc" -ge 128 ]; then
		bad="信号崩溃(退出码$rc)"
	elif [ "$rc" -ne 0 ] && [ "$rc" -ne 1 ]; then
		bad="异常退出码($rc)"
	fi
	# 即使退出码正常，出现这些文本也说明编译器自身出了问题。
	case "$out" in
	*"编译器内部错误"*) bad="ICE文本" ;;
	*"生成的 LLVM IR 无效"*) bad="非法IR" ;;
	*"panic:"*) bad="panic文本" ;;
	esac
	if [ -n "$bad" ]; then
		printf 'FAIL\t%s\t%s\n' "$bad" "$f"
		printf '%s\n' "$out" | grep -E "编译器内部错误|生成的 LLVM IR|panic:|error:" | head -3 | sed 's/^/    /'
	fi
}
export -f check_one
export NSOAR

: >"$WORK/fails.txt"
# 用 xargs 并行；每行一个文件。check_one 的 stdout 汇总到 fails.txt。
xargs -a "$LIST" -d '\n' -P "$JOBS" -I{} bash -c 'check_one "$@"' _ {} >>"$WORK/fails.txt" 2>&1

# 截断变异：把每个文件截到 50% / 75% / 90%，未完成输入不能让编译器崩。
if [ "$TRUNCATE" = "1" ]; then
	echo "[robustness] 截断变异..."
	MUT="$WORK/mut"
	mkdir -p "$MUT"
	# 只取一部分做变异（全量太慢），优先 conformance 的小文件。
	head -n 120 "$LIST" | while read -r f; do
		base=$(basename "$f" .nsr)
		size=$(wc -c <"$f" | tr -d ' ')
		[ "$size" -lt 20 ] && continue
		for pct in 50 75 90; do
			n=$((size * pct / 100))
			dst="$MUT/${base}_t${pct}.nsr"
			head -c "$n" "$f" >"$dst"
			check_one "$dst" >>"$WORK/fails.txt" 2>&1
		done
	done
fi

FAILS=$(grep -h '^FAIL' "$WORK/fails.txt" 2>/dev/null | wc -l | tr -d ' ')
echo ""
if [ "$FAILS" -eq 0 ]; then
	echo "===== robustness: $TOTAL 个文件，0 个编译器自身缺陷 ====="
else
	echo "===== robustness: 发现 $FAILS 个编译器自身缺陷 ====="
	grep -A3 '^FAIL' "$WORK/fails.txt" | head -60
	exit 1
fi
