#!/usr/bin/env bash
# 自举语义差分对照 + 内存安全门禁（快速版）。
# 用法: bash examples/test/semdiff.sh [目录，默认 examples/test/conformance]
#
# Go 版 = 标准答案；自举版 = 用 Nsoar 重写的语义层，目标是逐步对齐 Go。
# SAME 越多越好；MORE=多报 LESS=少报 是待收敛的差异。
#
# 内存安全门禁（D378）：自举代码是「纯编译器推导内存」的语言，内存缺陷必须
# 编译期消灭。做法：分别用普通构建 + ASan 构建跑同一批文件，要求
#   ① ASan 运行 0 个内存错误；
#   ② 两者逐行输出完全一致（不一致 = 有 UB 依赖，普通下的结果不可信）。
# 任一不满足即报红并列出差异文件。
#
# 崩溃隔离：自举版批量跑若中途崩/行数不足，退回逐文件模式定位崩溃文件。
set -u
ROOT="${1:-examples/test/conformance}"
GO=examples/test/semdiff_go.exe
NSR=examples/test/semdiff_nsr.exe
SRC=src-nsoar/tests/semdiff_arena/main.nsr
TMP=$(mktemp -d)

# 0) 自举 semdiff 从源码重建（跟随 SRC，避免用到过期二进制）
if [ -x "Nsoar/bin/nsoar.exe" ]; then
  Nsoar/bin/nsoar.exe build "$SRC" -o "$NSR" >/dev/null 2>&1 || echo "[warn] 自举 semdiff 构建失败，使用现有二进制"
fi

# 1) Go 版一次跑完
"$GO" "$ROOT" 2>/dev/null | sort > "$TMP/go.txt"

# 2) 自举版（普通构建）一次跑完；异常则逐文件隔离
run_nsr() {
  local exe="$1" out="$2"
  "$exe" "$ROOT" 2>/dev/null | sort > "$out"
  if [ $? -ne 0 ] || [ "$(wc -l < "$out")" -lt "$(wc -l < "$TMP/go.txt")" ]; then
    echo "[warn] $exe 批量运行异常，退回逐文件隔离模式..."
    : > "$out"
    while IFS= read -r f; do
      local n=$("$exe" "$f" 2>/dev/null | cut -f2)
      if [ -z "$n" ]; then echo "  CRASH $f"; else printf '%s\t%s\n' "$f" "$n" >> "$out"; fi
    done < <(find "$ROOT" -name '*.nsr' | sort)
    sort -o "$out" "$out"
  fi
}
run_nsr "$NSR" "$TMP/nsr.txt"

# 3) 与 Go 比对
awk -F'\t' 'NR==FNR{ g[$1]=$2; next }
  ($1 in g){ if ($2==g[$1]) same++; else if ($2>g[$1]) { more++; printf "MORE go=%s nsr=%s %s\n", g[$1], $2, $1 } else { less++; printf "LESS go=%s nsr=%s %s\n", g[$1], $2, $1 } }
  END{ printf "==== SAME=%d MORE=%d LESS=%d\n", same, more, less }' \
  "$TMP/go.txt" "$TMP/nsr.txt"

# 4) 内存安全门禁：ASan 构建 + 运行
if [ -x "Nsoar/bin/nsoar.exe" ]; then
  echo "==== [内存安全门禁] ASan 构建自举 semdiff..."
  ASAN_EXE="$TMP/semdiff_asan.exe"
  if Nsoar/bin/nsoar.exe build --asan "$SRC" -o "$ASAN_EXE" >/dev/null 2>&1 && [ -x "$ASAN_EXE" ]; then
    ASAN_OPTIONS=detect_leaks=0:halt_on_error=0 "$ASAN_EXE" "$ROOT" 2>"$TMP/asan_err.txt" | sort > "$TMP/asan.txt"
    asan_errs=$(grep -c "ERROR: AddressSanitizer" "$TMP/asan_err.txt" || true)
    if [ "$asan_errs" -ne 0 ]; then
      echo "==== [门禁失败] ASan 报告 $asan_errs 个内存错误："
      grep "ERROR: AddressSanitizer" "$TMP/asan_err.txt" | head -5
      grep -m3 -E "in [A-Za-z_0-9]+ " "$TMP/asan_err.txt" | sed 's/^/    /'
      GATE=1
    else
      echo "==== [门禁通过] ASan 0 内存错误"
    fi
    # 普通 vs ASan 逐行一致
    d=$(diff "$TMP/nsr.txt" "$TMP/asan.txt" || true)
    if [ -n "$d" ]; then
      echo "==== [门禁失败] 普通与 ASan 结果不一致（存在 UB 依赖）："
      echo "$d" | head -10
      GATE=1
    else
      echo "==== [门禁通过] 普通与 ASan 结果逐行一致"
    fi
  else
    echo "[warn] ASan 构建失败，跳内存门禁"
  fi
else
  echo "[warn] 未找到 Nsoar/bin/nsoar.exe，跳内存门禁"
fi
rm -rf "$TMP"
