package niropt

import (
	"Nsoar/nir"
	"testing"
)

// P6：已证明非 nil 的数组，push 后的句柄回写可删除（运行时返回同一句柄）。
func TestEliminateStablePushWriteback(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	arrNew := &nir.VirtualRegister{ID: 1}
	ref := &nir.VirtualRegister{ID: 2}
	pushRes := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ArrNewInst{Result: arrNew, ElemType: "i64", Size: &nir.ConstInt{Val: 0}})
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: arrNew})
	b.AddInst(&nir.ValRefInst{Result: ref, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ArrPushInst{Result: pushRes, Arr: ref, Val: &nir.ConstInt{Val: 1}, ElemType: "i64"})
	b.AddInst(&nir.WriteInst{Name: "a", Val: pushRes})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	o := &optimizer{module: m}
	if n := o.eliminateStablePushWritebacks(); n != 1 {
		t.Fatalf("removed %d, want 1", n)
	}
	for _, inst := range b.Instrs {
		if _, ok := inst.(*nir.WriteInst); ok {
			t.Fatal("stable push writeback not removed")
		}
	}
}

// 未证明非 nil（初始化来自调用结果）→ 保留回写。
func TestKeepPushWritebackUnknown(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	callRes := &nir.VirtualRegister{ID: 1}
	ref := &nir.VirtualRegister{ID: 2}
	pushRes := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.CallInst{Result: callRes, Func: "mk", RetType: "[]i64"})
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: callRes})
	b.AddInst(&nir.ValRefInst{Result: ref, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ArrPushInst{Result: pushRes, Arr: ref, Val: &nir.ConstInt{Val: 1}, ElemType: "i64"})
	b.AddInst(&nir.WriteInst{Name: "a", Val: pushRes})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	o := &optimizer{module: m}
	if n := o.eliminateStablePushWritebacks(); n != 0 {
		t.Fatalf("removed %d, want 0", n)
	}
}
