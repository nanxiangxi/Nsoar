package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

func analyzeForSummary(t *testing.T, input string) *Analyzer {
	t.Helper()
	tokens := lexer.Tokenize(input, "test.nsr")
	program, _ := parser.Parse(tokens, "test.nsr")
	a := NewAnalyzer("test.nsr")
	program, _, diags := a.Analyze(program)
	if len(diags.Errors()) > 0 {
		t.Fatalf("semantic errors: %v", diags.Errors())
	}
	_ = program
	return a
}

// TestReturnSummaryOrigins P5：Fresh / Param / Static 三类返回来源。
func TestReturnSummaryOrigins(t *testing.T) {
	a := analyzeForSummary(t, `package test

fn fresh(n i64) : []i64
{
    r> [n, n + 1]
}

fn passthru(xs []i64) : []i64
{
    r> xs
}

fn forward(xs []i64) : []i64
{
    r> passthru(xs)
}

fn sliceOf(xs []i64) : []i64
{
    r> xs[0:1]
}

fn scalar(n i64) : i64
{
    if n == 0
    {
        r> 0
    }
    r> scalar(n - 1)
}
`)

	if !a.IsFuncInherited("fresh") {
		t.Fatalf("fresh() 应区域继承（Fresh → transfer）")
	}
	if k, _, ok := a.ReturnOriginOf("fresh"); !ok || k != ReturnFresh {
		t.Fatalf("fresh origin = %v ok=%v, want Fresh", k, ok)
	}

	for _, name := range []string{"passthru", "forward", "sliceOf"} {
		if a.IsFuncInherited(name) {
			t.Fatalf("%s() 返回参数来源，不应 region.transfer", name)
		}
		k, p, ok := a.ReturnOriginOf(name)
		if !ok || k != ReturnParamOrigin || p != 0 {
			t.Fatalf("%s origin = %v/%d ok=%v, want Param(0)", name, k, p, ok)
		}
	}

	// 标量返回永不继承（尾递归依赖这一点：不能插入 transfer 破坏 tail call）。
	if a.IsFuncInherited("scalar") {
		t.Fatalf("scalar() 返回 i64，不应区域继承")
	}
	if k, _, ok := a.ReturnOriginOf("scalar"); !ok || k != ReturnStatic {
		t.Fatalf("scalar origin = %v ok=%v, want Static", k, ok)
	}
}
