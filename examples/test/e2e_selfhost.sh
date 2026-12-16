#!/usr/bin/env bash
# 自举编译器端到端符合性检查。
#
# 与 semdiff.sh 的区别：
#   semdiff.sh  比对「自举语义层 vs Go 语义层」的**诊断条数**（过渡度量尺）；
#   本脚本      直接跑**自举编译器本体**，检查它对每个用例的接受/拒绝
#               判定是否与 .expect_error 一致——这是「编译器真的能用」的尺子。
#
# 用法: bash examples/test/e2e_selfhost.sh [编译器路径]
# 默认编译器: /tmp/self_e1.exe（先 `nsoar build src-nsoar/main.nsr -o /tmp/self_e1.exe` 构建）
set -u
ROOT=examples/test/conformance
EXE="${1:-/tmp/self_e1.exe}"

if [ ! -x "$EXE" ]; then
  echo "[错误] 找不到自举编译器: $EXE"
  echo "       先构建: ./Nsoar/bin/nsoar.exe build src-nsoar/main.nsr -o $EXE"
  exit 2
fi

TMP=$(mktemp -d)
: > "$TMP/diff.txt"
tot=0; ok=0
while IFS= read -r f; do
  dir=$(dirname "$f")
  exp="pass"; [ -f "$dir/main.expect_error" ] && exp="reject"
  # 与 Go test runner 同规则：存在 main.deny_unsafe 就用 --deny-unsafe 构建
  # （否则「该构建通过 ⇔ 整份程序不含 unsafe」这条语义根本没被测到）。
  if [ -f "$dir/main.deny_unsafe" ]; then
    "$EXE" build --deny-unsafe "$f" >/dev/null 2>&1
  else
    "$EXE" build "$f" >/dev/null 2>&1
  fi
  rc=$?
  got="pass"; [ $rc -ne 0 ] && got="reject"
  tot=$((tot + 1))
  if [ "$exp" = "$got" ]; then
    ok=$((ok + 1))
  else
    printf '%s|%s|%s\n' "$exp" "$got" "$f" >> "$TMP/diff.txt"
  fi
done < <(find "$ROOT" -name "main.nsr" | sort)

bad=$((tot - ok))
echo "==== 自举编译器端到端: $ok/$tot 一致, $bad 不一致"
if [ "$bad" -gt 0 ]; then
  echo "---- 分类（期望->实际）:"
  awk -F'|' '{print $1"->"$2}' "$TMP/diff.txt" | sort | uniq -c | sed 's/^/    /'
  echo "---- 误拒（pass->reject，编译器把合法程序判成错误，必须清零）:"
  awk -F'|' '$1=="pass" {print "    "$3}' "$TMP/diff.txt"
  echo "---- 漏检（reject->pass，坏程序被放行，对应 semantic 的 LESS）:"
  awk -F'|' '$1=="reject" {print "    "$3}' "$TMP/diff.txt" | head -30
fi
rm -rf "$TMP"
