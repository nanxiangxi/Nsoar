#!/usr/bin/env bash
# ssg 冒烟：生成站点并断言 HTML 结构（标题/粗体/列表/行内代码/链接/TopN 索引/JSON）。
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../../.." && pwd)"
NSOAR="${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}"
[ -x "$NSOAR" ] || NSOAR="$ROOT/Nsoar/bin/nsoar"
[ -x "$NSOAR" ] || { echo "找不到编译器: $NSOAR" >&2; exit 1; }

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

"$NSOAR" build "$ROOT/examples/tools/ssg" -o "$TMP/ssg" || exit 1
OUT="$TMP/site"
"$TMP/ssg" -src "$ROOT/examples/tools/ssg/testdata/content" -out "$OUT" -title Demo || exit 1

check() { grep -q "$2" "$OUT/$1" || fail "$1 缺少 $2"; }
check hello.html '<h1>Hello</h1>'
check hello.html '<strong>demo</strong>'
check hello.html '<li>one</li>'
check about.html '<code>ssg</code>'
check nested/post.html '<a href="../index.html">home</a>'
check index.html 'href="about.html"'
check index.html 'href="nested/post.html"'

JSON="$("$TMP/ssg" -src "$ROOT/examples/tools/ssg/testdata/content" -out "$TMP/site2" -title Demo -json)"
echo "$JSON"
echo "$JSON" | grep -q '"pages":3' || fail "JSON pages != 3"
echo "$JSON" | grep -q '"title":"Hello"' || fail "JSON 缺少 Hello"

echo "ssg smoke OK"
