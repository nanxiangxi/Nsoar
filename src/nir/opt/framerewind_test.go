package niropt

import (
	"Nsoar/nir"
	"testing"
)

// §8/S6-4：帧级 region 收割（原 inject/liveness）在 NIR pass 中的行为。
func TestInsertFrameRewinds(t *testing.T) {
	m := nir.NewModule("t")
	makeFn := nir.NewFunction("make", "Node")
	makeFn.Inherited = true
	makeFn.NewBlock("entry").SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	m.AddFunction(makeFn)

	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	v1 := &nir.VirtualRegister{ID: 1}
	v2 := &nir.VirtualRegister{ID: 2}
	r1 := v1
	r2 := v2
	vrA := &nir.VirtualRegister{ID: 5}
	vrB := &nir.VirtualRegister{ID: 6}
	rSum := &nir.VirtualRegister{ID: 7}
	rPrint := &nir.VirtualRegister{ID: 8}
	b.AddInst(&nir.ScopeBeginInst{Label: "fn", RegionID: 1})
	b.AddInst(&nir.CallInst{Result: r1, Func: "make", Args: []nir.Value{&nir.ConstInt{Val: 1}}, RetType: "Node"})
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "Node", Init: r1, RegionBody: true})
	b.AddInst(&nir.CallInst{Result: r2, Func: "make", Args: []nir.Value{&nir.ConstInt{Val: 2}}, RetType: "Node"})
	b.AddInst(&nir.ValDeclInst{Name: "b", Typ: "Node", Init: r2, RegionBody: true})
	b.AddInst(&nir.ValRefInst{Result: vrA, Name: "a", Typ: "Node"})
	b.AddInst(&nir.ValRefInst{Result: vrB, Name: "b", Typ: "Node"})
	b.AddInst(&nir.CallInst{Result: rSum, Func: "total", Args: []nir.Value{vrA, vrB}, RetType: "i64"})
	b.AddInst(&nir.CallInst{Result: rPrint, Func: "print", Args: []nir.Value{rSum}, RetType: "void"})
	b.AddInst(&nir.ScopeEndInst{Label: "fn_exit"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	if n := InsertFrameRewinds(m); n != 1 {
		t.Fatalf("inserted %d functions, want 1", n)
	}
	seen := false
	for _, inst := range b.Instrs {
		if c, ok := inst.(*nir.CallInst); ok && c.Func == "nsoar_arena_rewind" {
			seen = true
		}
	}
	if !seen {
		t.Fatal("arena_rewind not inserted")
	}
	// 收割点必须在候选最后使用之后、fn scope_end 之前。
	rewindIdx, endIdx := -1, -1
	for i, inst := range b.Instrs {
		if c, ok := inst.(*nir.CallInst); ok && c.Func == "nsoar_arena_rewind" {
			rewindIdx = i
		}
		if _, ok := inst.(*nir.ScopeEndInst); ok {
			endIdx = i
		}
	}
	if rewindIdx < 0 || endIdx < 0 || rewindIdx > endIdx {
		t.Fatalf("rewind idx=%d scope_end idx=%d", rewindIdx, endIdx)
	}
}

// RegionBodySticky（本函数字面量 region / 已 move / 被捕获）阻止收割。
func TestInsertFrameRewindsSticky(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	vr := &nir.VirtualRegister{ID: 2}
	out := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ScopeBeginInst{Label: "fn", RegionID: 1})
	b.AddInst(&nir.CallInst{Result: v, Func: "make", Args: []nir.Value{&nir.ConstInt{Val: 1}}, RetType: "Node"})
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "Node", Init: v, RegionBody: true, RegionBodySticky: true})
	b.AddInst(&nir.ValRefInst{Result: vr, Name: "a", Typ: "Node"})
	b.AddInst(&nir.CallInst{Result: out, Func: "print", Args: []nir.Value{vr}, RetType: "void"})
	b.AddInst(&nir.ScopeEndInst{Label: "fn_exit"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	if n := InsertFrameRewinds(m); n != 0 {
		t.Fatalf("sticky decl must not harvest, got %d", n)
	}
}
