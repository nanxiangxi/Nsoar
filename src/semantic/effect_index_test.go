package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

// ============================================================================
// 形参效果表的下标基准（D365）
//
// 方法调用点把接收者作为第 0 个实参，因此效果表里方法的 flags 也必须
// 为接收者前置一格。此前两侧都用「不含接收者」的下标，导致：
//   - 翻译器查到的是 self 的位置 → `mut` 形参被当作普通形参传值，
//     被调方签名是 T* → ABI 不匹配、段错误；
//   - 语义层同样错位 → 字面量实参没有被拒绝。
// ============================================================================

func analyzeForEffects(t *testing.T, src string) *Analyzer {
	t.Helper()
	tokens := lexer.Tokenize(src, "test.nsr")
	program, _ := parser.Parse(tokens, "test.nsr")
	a := NewAnalyzer("test.nsr")
	a.Analyze(program)
	return a
}

func TestMethodMutParamIndexIncludesReceiver(t *testing.T) {
	a := analyzeForEffects(t, `package test
struct Acc
{
	v i64
}
impl Acc
{
	fn self mut add(mut d i64)
	{
		self.v = self.v + d
	}
}
fn main()
{
	val mut x := Acc { v: 1 }
	val mut s := 2
	x.add(s)
}`)
	// self 占 0（不是 mut 形参），显式形参 d 在 1。
	if a.IsMutParam("Acc.add", 0) {
		t.Fatalf("接收者位置不应被判为 mut 形参")
	}
	if !a.IsMutParam("Acc.add", 1) {
		t.Fatalf("方法 mut 形参应按「含接收者」下标查到（index=1）")
	}
}

func TestFunctionMutParamIndexUnchanged(t *testing.T) {
	a := analyzeForEffects(t, `package test
fn bump(mut p i64)
{
	p = p + 1
}
fn main()
{
	val mut v := 1
	bump(v)
}`)
	// 普通函数没有接收者，下标从 0 开始。
	if !a.IsMutParam("bump", 0) {
		t.Fatalf("普通函数 mut 形参下标应为 0")
	}
}
