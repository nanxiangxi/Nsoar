package semantic

import (
	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

// 字段被显式 `.move()` 后，宿主的结构描述必须把该字段屏蔽为惰性，
// 否则宿主收尾会再次释放已转移的字段（双重释放）；屏蔽后其余字段
// 与本体的释放必须保留（不能保守整块跳过 → 泄漏）。
func TestMaskMovedFieldInDropType(t *testing.T) {
	src := `package test

struct Box
{
    items []i64
    other []i64
}

fn main()
{
    val b := Box { items: [1, 2], other: [3, 4] }
    val m := b.items.move()
    val n := m.len()
    val o := b.other.len()
}
`
	tokens := lexer.Tokenize(src, "t.nsr")
	program, _ := parser.Parse(tokens, "t.nsr")
	a := NewAnalyzer("t.nsr")
	a.Analyze(program)

	var bm *NodeMarker
	for _, mm := range a.markers.All() {
		if mm.VarName == "b" && mm.FuncName == "main" {
			bm = mm
		}
	}
	if bm == nil {
		t.Fatalf("没有找到变量 b 的标记")
	}
	t.Logf("b: needDrop=%v own=%d kind=%q dt=%+v", bm.NeedDrop, bm.Ownership, bm.DropKind, bm.DropType)
	if !bm.NeedDrop {
		t.Fatalf("部分 move 的宿主仍应释放其余字段（NeedDrop 必须为 true）")
	}
	if bm.DropType == nil || bm.DropType.Kind != core.DescStruct {
		t.Fatalf("宿主描述应为结构体描述，实际 %+v", bm.DropType)
	}
	if len(bm.DropType.Fields) != 2 {
		t.Fatalf("字段数应为 2，实际 %d", len(bm.DropType.Fields))
	}
	if bm.DropType.Fields[0].Kind != core.DescScalar {
		t.Errorf("已 move 的 items 字段应被屏蔽为惰性标量，实际 %v", bm.DropType.Fields[0].Kind)
	}
	if bm.DropType.Fields[1].Kind == core.DescScalar {
		t.Errorf("未 move 的 other 字段描述不应被屏蔽")
	}
}
