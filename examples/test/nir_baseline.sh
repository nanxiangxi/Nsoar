#!/usr/bin/env bash
# NIR 文本回归基线 —— 重构前后逐字节比对自举编译器的 NIR1 输出。
#
# 用途：证明「纯代码搬移、无行为变化」。重构前 dump 一次作基线，
# 每步重构后再 dump，两者必须 **逐字节相同**（diff 为空）。
#
# NIR1 = `TranslateArena` 之后、`Lower` 之前的模块文本，由自举 CLI 的
# `--log nir1` 输出到 `<源目录>/build-log-<源名>/nir1.nir`，
# 格式与 Go 版 writeNIRLog（src/cmd/build/build.go:1505）逐字符一致
# （渲染函数 nir.RenderNIRLog，src-nsoar/nir/module.nsr）。
#
# 用法:
#   bash examples/test/nir_baseline.sh dump <输出目录>
#   bash examples/test/nir_baseline.sh diff <基线目录> <对比目录>
#
# 输入集（两层，自举源码不入基线 —— 自编译段错误是已知既有状态 rc=139，
# 见 docs/开发流程/自举AST架构.md §6 与 examples/test/selfcompile.sh）:
#   1. examples/test/conformance/**/main.nsr   （1347 个符合性用例）
#   2. examples/test/**/*.nsr                  （其余测试源码）
#
# 每个输入单独跑，记录 rc 与是否产出 nir1.nir：
#   - 语义拒绝 / 段错误的用例不产出 nir1 → 记 `.rc` 文件
#   - 前后两次只要「有无 nir1 + rc」一致即可（崩溃/拒绝是确定性的）
#
# 内存安全：单个输入用 mguard 包裹（历史上编译器空转会无界涨到 8GB）。
set -u
cd /e/Nsoar || exit 1

EXE="${NSOAR_SELF:-tmp/self.exe}"
MGUARD=/tmp/mguard/mguard.exe
# 单输入上限：内存 800MB、墙钟 30s。超限即杀，记录 rc=124。
MEM_MB=800
SECS=30

if [ ! -x "$EXE" ]; then
  echo "[错误] 找不到自举编译器: $EXE"
  echo "       先构建: ./Nsoar/bin/nsoar.exe build src-nsoar/main.nsr -o $EXE"
  exit 2
fi

# list_inputs 输出全部输入的相对路径（LC_ALL=C 排序保证确定性）。
list_inputs() {
  {
    find examples/test/conformance -name 'main.nsr' 2>/dev/null
    find examples/test -name '*.nsr' \
      ! -path 'examples/test/conformance/*' \
      ! -path 'examples/test/_nir/*' 2>/dev/null
  } | LC_ALL=C sort -u
}

# dump_one <相对路径> <输出根> —— 单个输入的 NIR 落盘。
dump_one() {
  local rel="$1" outroot="$2"
  local dir base logdir dest
  dir=$(dirname "$rel")
  base=$(basename "$rel" .nsr)
  logdir="$dir/build-log-$base"
  dest="$outroot/$rel.nir"

  rm -rf "$logdir"

  if [ -x "$MGUARD" ]; then
    "$MGUARD" "$MEM_MB" "$SECS" "$EXE" build --log nir1 "$rel" >/dev/null 2>&1
  else
    timeout "$SECS" "$EXE" build --log nir1 "$rel" >/dev/null 2>&1
  fi
  local rc=$?

  mkdir -p "$(dirname "$dest")"
  if [ -f "$logdir/nir1.nir" ]; then
    cp "$logdir/nir1.nir" "$dest"
  else
    # 无 NIR（语义拒绝 / 段错误 / 崩溃）：记成 .rc 而非 .nir，
    # 这样统计能区分，且前后「有无 NIR + rc」必须一致。
    echo "rc=$rc" > "${dest%.nir}.rc"
  fi
  rm -rf "$logdir"
}

cmd="${1:-}"
case "$cmd" in
  dump)
    outroot="${2:-}"
    if [ -z "$outroot" ]; then
      echo "用法: $0 dump <输出目录>"
      exit 2
    fi
    rm -rf "$outroot"
    mkdir -p "$outroot"
    n=0
    while IFS= read -r rel; do
      [ -n "$rel" ] || continue
      dump_one "$rel" "$outroot"
      n=$((n + 1))
      if [ $((n % 200)) -eq 0 ]; then
        echo "  已处理 $n 个输入..."
      fi
    done < <(list_inputs)
    echo "dump 完成: $n 个输入 → $outroot"
    # 统计：多少有 NIR、多少被拒/崩溃
    local_nir=$(find "$outroot" -name '*.nir' | wc -l)
    local_rc=$(grep -rl '^rc=' "$outroot" 2>/dev/null | wc -l)
    echo "  产出 NIR: $local_nir    无 NIR(拒绝/崩溃): $local_rc"
    ;;

  diff)
    a="${2:-examples/test/_nir/baseline}"
    b="${3:-examples/test/_nir/after}"
    if [ ! -d "$a" ] || [ ! -d "$b" ]; then
      echo "用法: $0 diff <基线目录> <对比目录>"
      echo "      （两目录都须先用 dump 产出）"
      exit 2
    fi
    if diff -ru "$a" "$b" > /tmp/nir_baseline_diff.txt 2>&1; then
      echo "NIR 回归: 逐字节一致 ✅ ($a vs $b)"
      rm -f /tmp/nir_baseline_diff.txt
      exit 0
    else
      echo "NIR 回归: 存在差异 ❌ → /tmp/nir_baseline_diff.txt"
      echo "---- 差异摘要（前 40 行）----"
      head -40 /tmp/nir_baseline_diff.txt
      echo "---- 差异文件数: $(grep -c '^diff ' /tmp/nir_baseline_diff.txt) ----"
      exit 1
    fi
    ;;

  *)
    echo "用法:"
    echo "  $0 dump <输出目录>     # 用当前编译器采样 NIR"
    echo "  $0 diff <基线> <对比>   # 逐字节比对，不同则退出码 1"
    exit 2
    ;;
esac
