#!/usr/bin/env bash
# AST dump 差分：Go 版 parser 与自举 parser 对同一批源码产出完全相同的规范化 AST 文本。
#
# 用法: bash examples/test/astdiff.sh [目录，默认 examples/test/conformance]
# 依赖: src/difftool/astdump/main.go（Go 侧 dumper）
#       src-nsoar/tests/astdiff/main.nsr（自举侧 dumper）
# 退出码: 0=两侧 AST 完全一致；1=有差异（列出文件）；2=构建失败
set -u
ROOT="${1:-examples/test/conformance}"
REPO=$(pwd)
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "==== 构建两侧 dumper"
(cd src && go build -o "$TMP/go_dump" ./difftool/astdump) || exit 2
NSOAR_PERSIST=0 NSOAR_BOUNDS_STRICT=0 \
  ./Nsoar/bin/nsoar.exe build -o "$TMP/nsr_dump" src-nsoar/tests/astdiff/main.nsr 2>/dev/null || exit 2

echo "==== 批量 dump"
: > "$TMP/go.txt"
: > "$TMP/nsr.txt"
find "$ROOT" -name '*.nsr' | sort | while read -r f; do
  echo "===== $f" >> "$TMP/go.txt"
  "$TMP/go_dump" "$f" >> "$TMP/go.txt" 2>&1
  echo "===== $f" >> "$TMP/nsr.txt"
  "$TMP/nsr_dump" "$f" >> "$TMP/nsr.txt" 2>&1
done
# 统一换行（只去行尾 CR，保留字符串字面量内部的 \r）
mkdir -p "$TMP/go" "$TMP/nsr"
sed 's/\r$//' "$TMP/nsr.txt" > "$TMP/nsr.norm"
awk -v d="$TMP/go" '/^===== / { f=$2; gsub(/\\/,"/",f); gsub(/\//,"_",f); cur=d"/"f".txt"; next } { if(cur!="") print > cur }' "$TMP/go.txt"
awk -v d="$TMP/nsr" '/^===== / { f=$2; gsub(/\\/,"/",f); gsub(/\//,"_",f); cur=d"/"f".txt"; next } { if(cur!="") print > cur }' "$TMP/nsr.norm"

echo "==== 逐用例 diff"
SAME=0
DIFF=0
: > "$TMP/diffs.txt"
for f in "$TMP"/go/*.txt; do
  b=$(basename "$f")
  if diff -q "$f" "$TMP/nsr/$b" >/dev/null 2>&1; then
    SAME=$((SAME+1))
  else
    DIFF=$((DIFF+1))
    echo "$b" >> "$TMP/diffs.txt"
  fi
done
echo "AST 一致: $SAME, 差异: $DIFF"
if [ "$DIFF" -gt 0 ]; then
  echo "==== 差异用例"
  cat "$TMP/diffs.txt"
  exit 1
fi
exit 0
