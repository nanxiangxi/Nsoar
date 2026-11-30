package nirgen

import (
	"Nsoar/parser"
	"reflect"
	"testing"
)

func TestLoopCaptureLexicalBindings(t *testing.T) {
	id := func(s string) *parser.Identifier { return &parser.Identifier{Value: s} }
	use := func(s string) parser.Stmt { return &parser.ExprStmt{Expr: id(s)} }
	tr := &Translator{varTypes: map[string]string{"xs": "i8*", "start": "i64", "limit": "i64", "step": "i64", "i": "i64", "x": "i64"}}
	loop := &parser.ForStmt{
		Init:      &parser.ValStmt{Names: []*parser.Identifier{id("i")}, Values: []parser.Expr{id("start")}},
		Condition: &parser.InfixExpr{Left: id("i"), Right: id("limit")},
		Update:    &parser.ExprStmt{Expr: &parser.AssignExpr{Left: id("i"), Right: id("step")}},
		Body:      &parser.BlockStmt{Stmts: []parser.Stmt{use("i")}},
	}
	expr := &parser.ClosureExpr{Body: &parser.BlockStmt{Stmts: []parser.Stmt{
		loop,
		&parser.ForStmt{IterVar: id("x"), IterExpr: id("xs"), Body: &parser.BlockStmt{Stmts: []parser.Stmt{use("x")}}},
		use("i"), use("x"),
	}}}
	got := tr.analyzeClosureCaptures(expr)
	want := []string{"start", "limit", "step", "xs", "i", "x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("captures = %v; want %v", got, want)
	}
}

func TestCaptureBlockBindingDoesNotLeak(t *testing.T) {
	id := func(s string) *parser.Identifier { return &parser.Identifier{Value: s} }
	tr := &Translator{varTypes: map[string]string{"x": "i64"}}
	expr := &parser.ClosureExpr{Body: &parser.BlockStmt{Stmts: []parser.Stmt{
		&parser.BlockStmt{Stmts: []parser.Stmt{&parser.ValStmt{Names: []*parser.Identifier{id("x")}}, &parser.ExprStmt{Expr: id("x")}}},
		&parser.ExprStmt{Expr: id("x")},
	}}}
	if got := tr.analyzeClosureCaptures(expr); !reflect.DeepEqual(got, []string{"x"}) {
		t.Fatalf("captures = %v", got)
	}
}
