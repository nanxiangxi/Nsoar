package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

func TestLinearConsumptionAssignment(t *testing.T) {
	src := `package test

struct T
{
    xs []i64
}

fn f()
{
    val mut tl := T { xs: [] }
    val mut next := T { xs: [] }
    tl = next
}
`
	tokens := lexer.Tokenize(src, "t.nsr")
	program, _ := parser.Parse(tokens, "t.nsr")
	a := NewAnalyzer("t.nsr")
	a.Analyze(program)
	for _, m := range a.markers.All() {
		if m.VarName == "tl" || m.VarName == "next" {
			t.Logf("var=%s func=%s linear=%v kind=%q moved=%v drop=%v own=%d borrow=%v captured=%v local=%v dropTypeNil=%v",
				m.VarName, m.FuncName, m.Linear, m.DropKind, m.IsMoved, m.NeedDrop, m.Ownership, m.BorrowView, m.Captured, m.LocalAlloc, m.DropType == nil)
		}
	}
	if vs := a.LinearViolations(); len(vs) != 0 {
		t.Fatalf("unexpected linear violations: %v", vs)
	}
}
