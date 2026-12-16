#!/usr/bin/env bash
# 语义拒绝门禁（A 项：确保编译器完全安全）。
#
# 检验「非法程序必须被**诊断拒绝**」——即编译器不能放行到生成非法 IR、
# 不能 ICE、不能静默产出错误代码。每个探针都是「语法正确但语义非法」的
# 最小程序，期望结果统一为：退出码 1（编译失败 + 诊断）。
#
# 为什么单独一道门禁：conformance 的 `.expect_error` 用例覆盖的是**规范层面
# 明确写下来的**拒绝；这里覆盖的是「任意非法输入」的鲁棒性——包括用户手误
# （`Box::Wrap(x)`）、类型错配、未定义符号、控制流非法等，确保没有一条
# 路径能绕过语义层直达 codegen。
#
# 用法：bash examples/test/semantic_reject.sh
#   NSOAR=... 指定编译器
set -u
NSOAR="${NSOAR:-./Nsoar/bin/nsoar.exe}"

if [ ! -x "$NSOAR" ]; then
	echo "找不到编译器: $NSOAR" >&2
	exit 2
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

ok=0
fail=0
# try <名称> <期望子串> <源码>
# 期望子串为空时只检查「退出码为 1」。
try() {
	local name="$1" want="$2" src="$3"
	printf '%s\n' "$src" >"$WORK/$name.nsr"
	# 注意：必须先 `local rc` 再单独赋值 out，否则 `local out=$(...)` 会
	# 把 local 的退出码当成命令退出码（bash 经典陷阱），恒为 0。
	local out rc
	out=$("$NSOAR" build "$WORK/$name.nsr" 2>&1)
	rc=$?
	if [ "$rc" -ne 1 ]; then
		echo "FAIL $name: 期望退出码 1（诊断），实际 $rc"
		printf '%s\n' "$out" | grep -E "error:|错误:|LLVM IR|panic:" | head -2 | sed 's/^/    /'
		fail=$((fail + 1))
		return
	fi
	if [ -n "$want" ]; then
		case "$out" in
		*"$want"*) ;;
		*)
			echo "FAIL $name: 诊断中未出现期望文本 '$want'"
			printf '%s\n' "$out" | grep -E "错误:" | head -2 | sed 's/^/    /'
			fail=$((fail + 1))
			return
			;;
		esac
	fi
	ok=$((ok + 1))
}

# ---------- 类型错配 ----------
try t01 "类型不兼容" 'package main
fn main()
{
    val x i64 = "str"
}'
try t02 "类型不兼容" 'package main
fn main()
{
    val x i64 = true
}'
try t03 "类型" 'package main
fn f(a i64) {}
fn main()
{
    f("s")
}'
try t04 "类型" 'package main
struct S
{
    a i64
}
fn main()
{
    val s := S { a: "x" }
}'
try t05 "类型" 'package main
fn main()
{
    val a []i64 = [1, "x"]
}'

# ---------- 未定义符号 ----------
try u01 "未定义的函数" 'package main
fn main()
{
    val x := undefinedFn(1)
}'
try u02 "未定义的标识符" 'package main
fn main()
{
    val x := noSuchVar
}'
try u03 "字段" 'package main
struct S
{
    a i64
}
fn main()
{
    val s := S { a: 1 }
    val y := s.noSuchField
}'

# ---------- 调用形态 ----------
try c01 "参数数量" 'package main
fn f() : i64
{
    r> 1
}
fn main()
{
    val x := f(1)
}'
try c02 "参数数量" 'package main
fn f(a i64, b i64) : i64
{
    r> a + b
}
fn main()
{
    val x := f(1)
}'
try c03 "方法" 'package main
fn f() : i64
{
    r> 1
}
fn main()
{
    f().noSuchMethod()
}'

# ---------- 返回 ----------
try r01 "类型" 'package main
fn f() : i64
{
    r> "str"
}'
try r02 "返回值" 'package main
fn f() : i64
{
    r> 1, 2
}
fn main()
{
    val x := f()
}'
try r03 "void" 'package main
fn f()
{
    r> 1
}
fn main()
{
    f()
}'

# ---------- 控制流 ----------
try k01 "break" 'package main
fn main()
{
    break
}'
try k02 "continue" 'package main
fn main()
{
    continue
}'
try k03 "bool" 'package main
fn main()
{
    val x := 1
    if x
    {
        val z := 1
    }
}'

# ---------- 泛型 ----------
try g03 "类型" 'package main
struct Box<T>
{
    v T
}
fn main()
{
    val b := Box<i64> { v: "str" }
}'

# ---------- 所有权/移动 ----------
# 注意：只读/`mut` 形参都是**借用**（不转移所有权），传两次合法；
# 真正的转移是「赋值给另一个变量后继续使用源」。
try o01 "转移" 'package main
fn main()
{
    val mut a := []i64{}
    a.push(1)
    val b := a
    a.push(2)
    val z := b.len()
}'
try o02 "转移" 'package main
fn main()
{
    val mut a := []i64{}
    a.push(1)
    val b := a
    a.push(2)
}'

# ---------- 数组/Map ----------
try a01 "界内" 'package main
fn main()
{
    val a := [1, 2, 3]
    val i := 10
    val z := a[i]
}'
try a02 "类型" 'package main
fn main()
{
    val mut a := []i64{}
    a.push("str")
}'
try m01 "Map 键" 'package main
fn main()
{
    val mut m map[string]i64 = {}
    m[1] = 2
}'
try m02 "类型" 'package main
fn main()
{
    val mut m map[string]i64 = {}
    m["a"] = "str"
}'

# ---------- match 穷尽 ----------
try x01 "未覆盖" 'package main
enum E { A, B }
fn main()
{
    val e := E.A
    match e
    {
        E.A => {} 
    }
}'
try x02 "枚举" 'package main
enum E { A, B }
fn main()
{
    val e := E.A
    match e
    {
        E.A => {} 
        E.B => {} 
        E.C => {} 
    }
}'

# ---------- 错误标签误用（D433）----------
try e01 "错误标签" 'package main
enum Box { Wrap(n i64) }
fn main()
{
    val b := Box::Wrap(1)
}'

# ---------- S8 泄漏闭合证明（容器字段覆盖）----------
# 容器字段（数组/Map 本体，无 ARC）被整体覆盖时，旧字段令牌失去归宿 →
# S8 泄漏闭合证明拒绝编译。这是语义层之后的兜底证明，防止真实泄漏。
try s8_01 "泄漏闭合证明" 'package main
struct H
{
    xs []i64
}
fn main()
{
    val mut h := H { xs: []i64{} }
    val mut t := i64(0)
    for t < 2
    {
        if t == 1
        {
            h = H { xs: []i64{} }
        }
        t = t + 1
    }
}'

# ---------- 并发 ----------
try p01 "未定义的函数" 'package main
fn main()
{
    val t := spawn noSuchFn()
}'
# Chan 元素类型不符：当前在语义层报的是 S8 泄漏闭合证明（值槽类型不匹配
# 导致归宿证不出），诊断文本不同但仍是**编译期拒绝**——这里只要求退出码 1。
try p02 "" 'package main
fn main()
{
    val mut c := Chan<i64>{}
    c.send("str")
}'

echo ""
if [ "$fail" -eq 0 ]; then
	echo "===== semantic_reject: $ok 个非法程序全部正确拒绝，0 放行 ====="
else
	echo "===== semantic_reject: $fail 个被放行/异常（$ok 正确）====="
	exit 1
fi
