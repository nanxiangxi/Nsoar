package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

// 枚举变体构造 `Node.Empty` / `Node.Ident("x")` 是**新建拥有型值**，不是借用
// 视图：类型名（`Node`）没有宿主可借用。漏判会让 `val e := Node.Empty`
// 被登记成 BorrowView = true → 永不释放本体（S7 实测循环泄漏）。
func TestEnumVariantLiteralIsOwnedNotView(t *testing.T) {
	src := `package test

enum Node
{
    Ident(
        name string
    )
    Empty
}

fn f() : i64
{
    val e := Node.Empty
    r> mem.sizeOf(e)
}
`
	tokens := lexer.Tokenize(src, "t.nsr")
	program, _ := parser.Parse(tokens, "t.nsr")
	a := NewAnalyzer("t.nsr")
	a.Analyze(program)

	found := false
	for _, m := range a.markers.All() {
		if m.VarName != "e" || m.FuncName != "f" {
			continue
		}
		found = true
		t.Logf("e: view=%v moved=%v drop=%v own=%d kind=%q alloc=%v",
			m.BorrowView, m.IsMoved, m.NeedDrop, m.Ownership, m.DropKind, m.NeedAlloc)
		if m.BorrowView {
			t.Errorf("枚举变体字面量被误判为借用视图（View=1）")
		}
		if !m.IsMoved && !m.NeedDrop {
			t.Errorf("枚举变体字面量必须登记释放（NeedDrop）或已 move")
		}
	}
	if !found {
		t.Fatalf("没有找到变量 e 的标记")
	}
}
