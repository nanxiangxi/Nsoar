package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

// 泛型枚举形参上的只读方法调用（`b.peek()`）不构成逃逸：
// 方法只借用接收者。漏判会让形参被判为拥有型（Owned），调用方 move 掉
// 实参而翻译层按值复制、被调方也不释放 → S8-A 报 L4/泄漏（combo/31 实测）。
func TestGenericEnumParamMethodCallReadOnly(t *testing.T) {
	src := `package test

enum Box<T>
{
    Empty
    Wrap(v T)
}

impl<T> Box<T>
{
    fn self peek() : i64
    {
        r> 1
    }
}

fn show<T>(b Box<T>)
{
    val x := b.peek()
}
`
	tokens := lexer.Tokenize(src, "t.nsr")
	program, _ := parser.Parse(tokens, "t.nsr")
	a := NewAnalyzer("t.nsr")
	a.Analyze(program)
	if !a.IsReadOnlyParam("show", 0) {
		t.Fatalf("泛型枚举形参仅在方法调用中作为接收者 → 应判只读（当前被判为拥有型）")
	}
}

// 辅助诊断：登记表内容（便于确认方法接收者效果与类型解析）。
func TestGenericMethodEffectRegistry(t *testing.T) {
	src := `package test

enum Box<T>
{
    Empty
    Wrap(v T)
}

impl<T> Box<T>
{
    fn self peek() : i64
    {
        r> 1
    }
}
`
	tokens := lexer.Tokenize(src, "t.nsr")
	program, _ := parser.Parse(tokens, "t.nsr")
	a := NewAnalyzer("t.nsr")
	a.Analyze(program)
	for k, e := range a.methodRecvEffect {
		t.Logf("recvEffect %q = %v", k, e)
	}
	for k := range a.fnAsts {
		t.Logf("fnAsts key %q", k)
	}
	t.Logf("ResolveTypeName(Box) = %v", ResolveTypeName("Box", a.st))
}

// 带析构结构体的参数转交（`outer(r) { inner(r) }`）必须保持「拥有型」效果：
// 外层形参被移交给内层拥有型形参 → 不能判只读（否则调用方会多释放一次本体）。
func TestDropperParamForwardingEffect(t *testing.T) {
	src := `package test

struct Res
{
    name string
}

impl Res
{
    fn self mut drop()
    {
        val x := self.name.len()
    }
}

fn inner(r Res)
{
    r.name = "inner"
}

fn outer(r Res)
{
    inner(r)
}
`
	tokens := lexer.Tokenize(src, "t.nsr")
	program, _ := parser.Parse(tokens, "t.nsr")
	a := NewAnalyzer("t.nsr")
	a.Analyze(program)
	if a.IsReadOnlyParam("inner", 0) {
		t.Errorf("inner 的形参被写字段 → 必须非只读")
	}
	if a.IsReadOnlyParam("outer", 0) {
		t.Errorf("outer 的形参移交给 inner 的拥有型形参 → 必须非只读")
	}
}
