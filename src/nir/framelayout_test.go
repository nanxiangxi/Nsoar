package nir

import "testing"

// TestFrameLayoutInlineSlot 验证 P2b-2c：内联值结构体变量在状态机帧里
// 按本体字节分配（InlineSize），而不是按槽宽 8 字节。
func TestFrameLayoutInlineSlot(t *testing.T) {
	fn := NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&ValDeclInst{Name: "a", Typ: "S", InlineSlot: true, InlineSize: 24})
	b.AddInst(&ValDeclInst{Name: "b", Typ: "i64"})
	l := ComputeFrameLayout(fn)

	offA, okA := l.Slots["n:a"]
	offB, okB := l.Slots["n:b"]
	if !okA || !okB {
		t.Fatalf("frame slots missing: %+v", l.Slots)
	}
	if d := offB - offA; d < 24 {
		t.Fatalf("inline slot stride = %d, want >= 24", d)
	}
}

// TestFrameLayoutPointerSlot 非内联值结构体仍占一个机器字槽。
func TestFrameLayoutPointerSlot(t *testing.T) {
	fn := NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&ValDeclInst{Name: "a", Typ: "S"})
	b.AddInst(&ValDeclInst{Name: "b", Typ: "i64"})
	l := ComputeFrameLayout(fn)

	if d := l.Slots["n:b"] - l.Slots["n:a"]; d != 8 {
		t.Fatalf("pointer slot stride = %d, want 8", d)
	}
}
