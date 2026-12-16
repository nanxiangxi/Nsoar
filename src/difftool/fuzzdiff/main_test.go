package main

import (
	"math/rand"
	"strings"
	"testing"
)

// TestNarrowWrap 校验 oracle 的窄整数回绕与 fmt.ToString 的十进制表示一致。
// 这些值都是「边界 + 越界一位」，正是静默错值最常出现的位置。
func TestNarrowWrap(t *testing.T) {
	cases := []struct {
		n    narrow
		in   int64
		want int64
	}{
		{narrow{"i8", 8, true}, 127, 127},
		{narrow{"i8", 8, true}, 128, -128},
		{narrow{"i8", 8, true}, -129, 127},
		{narrow{"i8", 8, true}, 255, -1},
		{narrow{"u8", 8, false}, -1, 255},
		{narrow{"u8", 8, false}, 256, 0},
		{narrow{"u8", 8, false}, 255, 255},
		{narrow{"i16", 16, true}, 32768, -32768},
		{narrow{"i16", 16, true}, -32769, 32767},
		{narrow{"u16", 16, false}, -1, 65535},
		{narrow{"u16", 16, false}, 65536, 0},
		{narrow{"i32", 32, true}, 2147483648, -2147483648},
		{narrow{"i32", 32, true}, -2147483649, 2147483647},
		{narrow{"u32", 32, false}, -1, 4294967295},
		{narrow{"u32", 32, false}, 4294967296, 0},
	}
	for _, c := range cases {
		if got := c.n.wrap(c.in); got != c.want {
			t.Errorf("%s.wrap(%d) = %d, want %d", c.n.name, c.in, got, c.want)
		}
	}
}

// TestGenerateShape 校验生成的程序具备预期骨架：package/impt、main、
// 以及每个形态至少出现一次。防止重构时悄悄丢覆盖率。
func TestGenerateShape(t *testing.T) {
	r := rand.New(rand.NewSource(42))
	src, exp, _ := build(r)

	for _, want := range []string{
		"package main",
		`impt "fmt"`,
		"fn main()",
		"map[string]",         // Map 窄值 / 字面量
		".push(",              // 数组窄元素 + Map 值数组 push
		"assume(",             // 边界证明契约
		"for ",                // for-in 作用域
		"fmt.Println",         // 输出
		"u64(",                // u64 边界打印（历史：>2^63 打印成负数）
		"i128(",               // 128 位边界与算术（历史：按 i64 回绕）
		"u128(",               // 无符号 128 位
		"for ",                // 循环内 push 新建值（区域归属）
		"map[string]i64 = {}", // 块内新建 Map 写回外层（悬垂）
		"enum ",               // 带载荷枚举声明
		".Num(",               // 枚举变体构造（`.` 语法）
		"match ",              // 枚举载荷解构
		`impt "strlib"`,       // 字符串操作（ARC）
		"strlib.SubStr(",      // 字符串切片
		"spawn ",              // 并发任务派生
		"chan.new(",           // 通道创建
		".wait()!",            // 任务等待
		".recv()!",            // 通道接收（挂起）
		"fzProdBase(",         // 多生产者并发发送 / 自动关闭不变量
		"select {",            // select 多路复用
		"fzMakeStr(",          // 字符串跨任务返回
		"fzSendStr(",          // 字符串经通道传递
		"defer fzNote(",       // defer 执行顺序
		"impl ",               // interface 实现
		"<T: fmt.Display>",    // interface 泛型约束
		"fzAdder(",            // 闭包捕获
		"fzMapArr<i64>",       // 泛型高阶组合
		`embed("data.txt")`,   // 编译期文件嵌入
		"fzBuildArr(",         // 数组跨任务
		"fzBuildMap(",         // Map 跨任务
		"f64(i64(",            // 整数转浮点
	} {
		if !strings.Contains(src, want) {
			t.Errorf("生成程序缺少 %q", want)
		}
	}
	// 顶层 struct 声明必须出现在 package/impt 之后、fn main 之前。
	if i, j := strings.Index(src, "struct "), strings.Index(src, "fn main()"); i >= 0 && i > j {
		t.Errorf("struct 声明出现在 fn main 之后（i=%d, j=%d）", i, j)
	}
	// expected 不能为空。注意**不能**用「Println 次数 == expected 行数」校验：
	// 枚举 match 的两个分支各有一个 Println，但每次只执行一个，行数必然少于
	// expected 不能为空。**不能**用「Println 次数」做上界校验：defer 函数
	// 在循环里执行多次、match 分支各有一个 Println 但只执行一个——源码里
	// Println 语句数与运行时输出行数没有固定关系。只保证非空。
	if exp == "" {
		t.Fatal("expected 为空")
	}
}

// TestDeterministic 同一种子必须产出完全相同的程序与期望值（可复现）。
func TestDeterministic(t *testing.T) {
	a1, e1, _ := build(rand.New(rand.NewSource(7)))
	a2, e2, _ := build(rand.New(rand.NewSource(7)))
	if a1 != a2 || e1 != e2 {
		t.Fatal("同一种子产出不一致，差分结果不可复现")
	}
	b, _, _ := build(rand.New(rand.NewSource(8)))
	if a1 == b {
		t.Fatal("不同种子产出了相同程序，随机性失效")
	}
}

// TestBuildPanic 校验 panic 用例生成：每种形态产出可编译的程序 + 非空期望消息。
func TestBuildPanic(t *testing.T) {
	r := rand.New(rand.NewSource(99))
	seen := make(map[string]bool)
	for i := 0; i < 60; i++ {
		src, want := buildPanic(r)
		if src == "" || want == "" {
			t.Fatalf("panic 用例为空: src=%q want=%q", src, want)
		}
		if !strings.Contains(src, "package main") || !strings.Contains(src, "fn main()") {
			t.Errorf("panic 程序骨架缺失:\n%s", src)
		}
		seen[want] = true
	}
	// 60 次抽样应覆盖多种 panic 形态（6 种里至少 4 种）
	if len(seen) < 4 {
		t.Errorf("panic 形态覆盖不足: %v", seen)
	}
}
