#!/usr/bin/env bash
# NIR 自举 vs Go 逐字节比对（self-vs-Go）。
#
# 与 nir_baseline.sh（self-vs-self，验证「重构不改行为」）不同，本脚本度量
# 「自举产出的 NIR 与 Go 参考版是否一致」——这是 NIR 迁移的最终验收目标。
#
# 用法:
#   bash examples/test/nir_vs_go.sh run <输出目录> [起始行] [结束行]
#   bash examples/test/nir_vs_go.sh report <输出目录>
#
# 每个输入在**独立临时目录**里分别跑 Go 与自举的 `build --log nir1`，产出：
#   <输出目录>/<相对路径>.go.nir      Go 版 NIR1（失败则无此文件）
#   <输出目录>/<相对路径>.self.nir    自举 NIR1
#   <输出目录>/<相对路径>.st           状态行：go=<rc/有无> self=<rc/有无>
# `report` 汇总：两边都有 → diff；只有一边有 → 单边缺失；都没有 → 双失败。
#
# 内存安全：单输入用 mguard 包裹（历史上编译器空转会无界涨到 8GB）。
set -u
cd /e/Nsoar || exit 1

GO=${NSOAR_GO:-tmp/nsoar_go.exe}
SELF=${NSOAR_SELF:-tmp/self.exe}
MGUARD=/tmp/mguard/mguard.exe
MEM_MB=800
SECS=30
WD="$PWD/_nvgw"

[ -x "$GO" ]   || { echo "缺 Go 编译器: $GO"; exit 2; }
[ -x "$SELF" ] || { echo "缺自举编译器: $SELF"; exit 2; }

list_inputs() {
  { find examples/test/conformance -name 'main.nsr' 2>/dev/null
    find examples/test -name '*.nsr' ! -path 'examples/test/conformance/*' \
      ! -path 'examples/test/_nir/*' ! -path 'examples/test/_nvg/*' 2>/dev/null
  } | LC_ALL=C sort -u
}

# dump <exe> <dest.nir> → 输出 "rc|有|无"，nir 文件写到 $WD/build-log-main/nir1.nir
dump() {
  local exe="$1" src="$2" dest="$3"
  rm -rf "$WD"; mkdir -p "$WD"
  cp "$src" "$WD/main.nsr"
  ( cd "$WD" && "$MGUARD" "$MEM_MB" "$SECS" "$exe" build --log nir1 main.nsr >/dev/null 2>&1 )
  local rc=$?
  if [ -f "$WD/build-log-main/nir1.nir" ]; then
    cp "$WD/build-log-main/nir1.nir" "$dest"
    echo "${rc}|有"
  else
    rm -f "$dest"
    echo "${rc}|无"
  fi
  rm -rf "$WD"
}

cmd="${1:-run}"
case "$cmd" in
  run)
    out="${2:-examples/test/_nvg}"
    from="${3:-1}"
    to="${4:-0}"
    rm -rf "$out"; mkdir -p "$out"
    n=0
    while IFS= read -r rel; do
      [ -n "$rel" ] || continue
      n=$((n+1))
      [ "$n" -lt "$from" ] && continue
      [ "$to" -gt 0 ] && [ "$n" -gt "$to" ] && break
      dest="$out/$rel"
      mkdir -p "$(dirname "$dest")"
      g=$(dump "$PWD/$GO"  "$PWD/$rel" "$dest.go.nir")
      s=$(dump "$PWD/$SELF" "$PWD/$rel" "$dest.self.nir")
      echo "$g|$s" > "$dest.st"
    done < <(list_inputs)
    rm -rf "$WD"
    echo "run 完成：$n 个输入 → $out"
    "$0" report "$out"
    ;;

  report)
    out="${2:-examples/test/_nvg}"
    both=0; same=0; diffn=0; gonly=0; sonly=0; neither=0
    while IFS= read -r st; do
      base="${st%.st}"
      # 状态行格式：go_rc|go有无|self_rc|self有无
      gh=$(cut -d'|' -f2 "$st"); sh=$(cut -d'|' -f4 "$st")
      if [ "$gh" = "有" ] && [ "$sh" = "有" ]; then
        both=$((both+1))
        if diff -q "$base.go.nir" "$base.self.nir" >/dev/null 2>&1; then
          same=$((same+1))
        else
          diffn=$((diffn+1)); echo "DIFF $base"
        fi
      elif [ "$gh" = "有" ]; then gonly=$((gonly+1)); echo "GO_ONLY(自举无NIR) $base"
      elif [ "$sh" = "有" ]; then sonly=$((sonly+1)); echo "SELF_ONLY(Go无NIR) $base"
      else neither=$((neither+1)); fi
    done < <(find "$out" -name '*.st' | LC_ALL=C sort)
    echo "==== 汇总：两边都有=${both}（一致=$same 差异=${diffn}） 只Go有=$gonly 只自举有=$sonly 双失败=$neither"
    ;;

  *) echo "用法: $0 run <输出目录> [起始行] [结束行]"; exit 2 ;;
esac
