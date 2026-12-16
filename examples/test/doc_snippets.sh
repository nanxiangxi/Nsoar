#!/usr/bin/env bash
# 文档代码块门禁：把 docs/语言文档 下**自包含**的 ```nsr 代码块抽出来真编译。
#
# 为什么需要这道门禁：语言文档是「规范是权威」的载体（见
# docs/语言文档/README.md 与 MEMORY 里「规范→用例→编译器闭环」），但此前
# 文档里的示例只靠人眼审阅——语法改了一次（比如函数 `{` 必须独占一行、
# `val x: T = v` 不是合法语法），文档就悄悄腐烂，读者照着抄全是编译错误。
# 这里让 CI 直接编译它们，文档腐烂 = CI 红。
#
# 抽取规则（刻意保守，宁可少编译也不误报）：
#   - 只取 ```nsr 围栏块；
#   - 块内必须出现 `package main`，且后处理阶段**只编译带 `fn main` 的块** ——
#     即**完整可执行程序**。片段（只给几行用法，如只写一个 `TestXxx` 或只写
#     一个类型和方法）无法单独编译，不在此门禁范围内；多文件主包的兄弟文件
#     没有 `fn main`，也不单独编译。
#   - 块内注释里出现「编译错误 / 编译失败 / 运行时 panic / 会被拒绝 /
#     应该报错」之一的，视为**反例块**，要求编译**必须失败**。
#   - 同一 md 里紧邻的块（中间只隔一句文件名提示）若有不带 `fn main` 的
#     兄弟文件，说明是「同目录多文件主包」，跳过单独编译（由 conformance
#     的 package 套件覆盖）。
#
# 用法：
#   NSOAR=./Nsoar/bin/nsoar.exe bash examples/test/doc_snippets.sh
#
# 退出码：0 全部符合预期；1 有块与文档不符（打印 文件:行 + 编译器诊断）。

set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

NSOAR=${NSOAR:-$ROOT/Nsoar/bin/nsoar.exe}
if [ ! -x "$NSOAR" ]; then
	NSOAR="$ROOT/Nsoar/bin/nsoar"
fi
if [ ! -x "$NSOAR" ]; then
	echo "找不到编译器: $NSOAR" >&2
	exit 1
fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

LIST="$TMP/list.txt"
: >"$LIST"

# 抽取：每个块一个独立目录（构建产物隔离）。
#
# 先输出 `kind \t file \t startLine \t endLine \t id \t hasMain`。
# 这里只要求块内有 `package main`（即「一个包文件」），**不要求** `fn main`：
# 多文件主包的兄弟文件（如 util.nsr）没有 fn main，但必须参与下面的
# 「相邻成包」判定，否则主文件会被误判成单文件而去单独编译。
# 多文件识别与「片段丢弃」都在后处理阶段做。
awk -v D="$TMP" '
	BEGIN { n = 0 }
	/^```nsr/ && !inb { inb = 1; buf = ""; start = FNR; next }
	/^```/ && inb {
		inb = 0
		if (buf !~ /(^|\n)[[:space:]]*package[[:space:]]+main/) next
		n++
		kind = "POS"
		if (buf ~ /编译错误|编译失败|运行时 panic|会被拒绝|应该报错/) kind = "NEG"
		hasMain = 0
		if (buf ~ /(^|\n)[[:space:]]*fn[[:space:]]+main/) hasMain = 1
		printf "%s\t%s\t%d\t%d\t%d\t%d\n", kind, FILENAME, start, FNR, n, hasMain >> D "/all.txt"
		system("mkdir -p " D "/c" n)
		printf "%s", buf > (D "/c" n "/main.nsr")
		next
	}
	inb { buf = buf $0 "\n" }
' docs/语言文档/*/*.md

# 多文件包识别：同一 md 里紧邻（前一块收尾到后一块开头不超过 12 行，
# 即中间只有一句提示如「util.nsr，同目录」和空行）的块，若**其中有不带
# `fn main` 的兄弟文件块**，说明文档在演示「同目录多文件主包」。
# 这种块必须放在一起编译才有意义，单独编译必然报「未定义的函数」——
# 不是文档写错，门禁不该判它失败。多文件主包本身由 conformance 的
# package 套件覆盖。
#
# 只用「相邻」而不看 fn main 会把文档里连续排列的**独立示例**误判成多文件
# （block_syntax / comments 两篇里各有好几个连续完整程序），那会让门禁白
# 放过一大半块——所以判据必须落在「兄弟文件」这个真实特征上。
#
# 只有**带 fn main** 的块才是「完整可执行程序」；不带 fn main 的块是片段或
# 多文件包的兄弟文件，一律不单独编译。
awk -F'\t' '
	{ f[NR] = $2; s[NR] = $3 + 0; e[NR] = $4 + 0; k[NR] = $1; id[NR] = $5; hm[NR] = $6 + 0 }
	END {
		for (i = 1; i <= NR; i++) {
			if (!hm[i]) continue
			multi = 0
			for (j = 1; j <= NR; j++) {
				if (j == i || f[j] != f[i]) continue
				if (!(s[j] > e[i] && s[j] - e[i] <= 12) &&
				    !(e[j] < s[i] && s[i] - e[j] <= 12)) continue
				# 相邻块里有不带 fn main 的兄弟文件 → 同目录多文件主包。
				if (!hm[j]) multi = 1
			}
			if (multi) { skipped++; continue }
			print k[i] "\t" f[i] "\t" s[i] "\t" id[i]
		}
		printf "MULTIFILE\t%d\n", skipped + 0
	}
' "$TMP/all.txt" >"$TMP/grouped.txt"

multi_skipped=$(grep '^MULTIFILE' "$TMP/grouped.txt" 2>/dev/null | cut -f2)
multi_skipped=${multi_skipped:-0}
grep -v '^MULTIFILE' "$TMP/grouped.txt" >"$LIST"

total=$(grep -c . "$LIST" 2>/dev/null || echo 0)
if [ "$total" = "0" ]; then
	echo "doc_snippets: 没有找到任何自包含文档程序（抽取规则失效？）"
	exit 1
fi

pass=0
fail=0
while IFS=$'\t' read -r kind file line id; do
	dir="$TMP/c$id"
	out=$("$NSOAR" build "$dir/main.nsr" -o "$dir/a.out" 2>&1)
	rc=$?
	if [ "$kind" = "POS" ]; then
		if [ $rc -eq 0 ]; then
			pass=$((pass + 1))
		else
			fail=$((fail + 1))
			echo "FAIL $file:$line 文档正例编译失败"
			echo "$out" | head -6 | sed 's/^/    /'
		fi
	else
		# 反例块：文档声称编译错误，编译器就必须拒绝。
		if [ $rc -ne 0 ]; then
			pass=$((pass + 1))
		else
			fail=$((fail + 1))
			echo "FAIL $file:$line 文档反例竟然编译通过"
		fi
	fi
done <"$LIST"

echo "doc_snippets: $pass/$total 符合文档, $fail 失败 (另有 $multi_skipped 个多文件包块跳过)"
[ "$fail" -eq 0 ]
