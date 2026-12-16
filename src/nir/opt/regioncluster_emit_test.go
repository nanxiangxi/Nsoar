package niropt

import (
	"Nsoar/nir"
	"testing"
)

// 两个生命周期不重叠的继承返回数组 → 在第一个分量结束后插入一次 rewind。
func TestInsertClusterRewinds(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	mk := func(id int) *nir.CallInst {
		r := &nir.VirtualRegister{ID: id}
		c := &nir.CallInst{Result: r, Func: "mk", RetType: "[]i64"}
		b.AddInst(c)
		return c
	}
	c1 := mk(1)
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: c1.Result})
	aRef := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: aRef, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 3}, Arr: aRef})
	c2 := mk(4)
	b.AddInst(&nir.ValDeclInst{Name: "b", Typ: "[]i64", Init: c2.Result})
	bRef := &nir.VirtualRegister{ID: 5}
	b.AddInst(&nir.ValRefInst{Result: bRef, Name: "b", Typ: "[]i64"})
	b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 6}, Arr: bRef})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"a": 1, "b": 1}
	m.AddFunction(fn)

	if n := InsertClusterRewinds(m); n != 1 {
		t.Fatalf("期望改写 1 个函数，得到 %d", n)
	}
	found := 0
	for _, inst := range b.Instrs {
		if c, ok := inst.(*nir.CallInst); ok && c.Func == "nsoar_arena_rewind" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("期望 1 条 rewind，得到 %d", found)
	}
}

// 块内存在未绑定到候选的 arena 临时 → 整个函数放弃，不得插入 rewind。
func TestInsertClusterRewindsRejectsUnboundArena(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	c1 := &nir.CallInst{Result: &nir.VirtualRegister{ID: 1}, Func: "mk", RetType: "[]i64"}
	b.AddInst(c1)
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: c1.Result})
	c2 := &nir.CallInst{Result: &nir.VirtualRegister{ID: 2}, Func: "mk", RetType: "[]i64"}
	b.AddInst(c2)
	b.AddInst(&nir.ValDeclInst{Name: "b", Typ: "[]i64", Init: c2.Result})
	// 未绑定的 arena 数组：rewind 可能提前释放它。
	b.AddInst(&nir.ArrNewInst{Result: &nir.VirtualRegister{ID: 3}, ElemType: "i64",
		Size: &nir.ConstInt{Val: 1}, RegionID: 1})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"a": 1, "b": 1}
	m.AddFunction(fn)
	if n := InsertClusterRewinds(m); n != 0 {
		t.Fatalf("存在未绑定 arena 临时时不得改写，得到 %d", n)
	}
}
