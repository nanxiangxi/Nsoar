#!/usr/bin/env bash
# 差分模糊测试门禁（A 项：正确性加固）。
#
# 用 Go 侧**独立实现的语义**作 oracle（src/difftool/fuzzdiff），随机生成
# Nsoar 程序并比对输出。任何不一致 = 编译器在某个位置静默给出错值，
# 正是历史上 D 系列缺陷的模式（窄类型写宽槽、别名泄漏、容器元素覆盖）。
#
# 用法：
#   bash examples/test/fuzzdiff.sh                # 默认 8 个种子 × 15 例 = 120
#   bash examples/test/fuzzdiff.sh 20 30          # 20 个种子 × 30 例 = 600
#
# 环境变量：
#   NSOAR       编译器路径（默认 ./Nsoar/bin/nsoar.exe）
#   FUZZ_ASAN   1 = 用 ASan 构建运行（能抓悬垂/越界，代价是慢 3-5 倍）
#   FUZZ_KEEP   1 = 保留生成目录（失败时默认保留，成功时删除）
set -u
SEEDS="${1:-8}"
COUNT="${2:-15}"
NSOAR="${NSOAR:-./Nsoar/bin/nsoar.exe}"
ASAN_FLAG=""
if [ "${FUZZ_ASAN:-0}" = "1" ]; then
	ASAN_FLAG="--asan"
fi

if [ ! -x "$NSOAR" ]; then
	echo "找不到编译器: $NSOAR" >&2
	exit 2
fi

GEN=$(mktemp -d)
trap 'rm -rf "$GEN"' EXIT

# 构建生成器（跟随源码，避免用到过期二进制）
echo "[fuzzdiff] 构建生成器..."
(cd src && go build -o "$GEN/fuzzdiff.exe" ./difftool/fuzzdiff/) || {
	echo "[fuzzdiff] 生成器构建失败" >&2
	exit 1
}

WORK=$(mktemp -d)
trap 'rm -rf "$GEN" "$WORK"' EXIT

echo "[fuzzdiff] 生成 $SEEDS 个种子 × $COUNT 例..."
for s in $(seq 1 "$SEEDS"); do
	"$GEN/fuzzdiff.exe" -seed "$s" -count "$COUNT" -out "$WORK" >/dev/null || {
		echo "[fuzzdiff] 种子 $s 生成失败" >&2
		exit 1
	}
done

# panic 用例（独立程序 + main.expect_panic）：每个种子生成 COUNT 个，
# 覆盖除零/取模零/移位越界/移位为负/浮点转整数越界/数组 pop 空。
echo "[fuzzdiff] 生成 panic 用例..."
for s in $(seq 1 "$SEEDS"); do
	"$GEN/fuzzdiff.exe" -panic -seed "$s" -count "$COUNT" -out "$WORK" >/dev/null || {
		echo "[fuzzdiff] panic 种子 $s 生成失败" >&2
		exit 1
	}
done

TOTAL=$(ls -1 "$WORK" | wc -l | tr -d ' ')
echo "[fuzzdiff] 共 $TOTAL 例，开始差分比对..."

OUT=$(mktemp)
"$NSOAR" test $ASAN_FLAG "$WORK" 2>&1 | tee "$OUT"
RC=${PIPESTATUS[0]}
SUMMARY=$(grep -E '^[0-9]+/[0-9]+ 通过' "$OUT" | tail -1)

if [ "$RC" -ne 0 ]; then
	echo ""
	echo "===== 差分测试失败 ====="
	echo "编译器输出与 oracle 不一致（静默错值），或用例编译/运行失败。"
	grep -E '^(FAIL|失败)' "$OUT" | head -20
	echo ""
	echo "生成目录保留在: $WORK"
	trap 'rm -rf "$GEN"' EXIT
	rm -f "$OUT"
	exit 1
fi

echo ""
echo "===== fuzzdiff: $SUMMARY ====="
rm -f "$OUT"
