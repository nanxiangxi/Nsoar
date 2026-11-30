package niropt

import (
	"Nsoar/nir"
	"testing"
)

// 根 region 值在块中段即死亡，之后还有无关调用 → 存在安全点。
func TestCompactPoint(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	c := &nir.CallInst{Result: &nir.VirtualRegister{ID: 1}, Func: "mk", RetType: "[]i64"}
	b.AddInst(c)
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: c.Result})
	aRef := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: aRef, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 3}, Arr: aRef})
	b.AddInst(&nir.CallInst{Func: "fmt.Println_string", RetType: "void"})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"a": 1}
	m.AddFunction(fn)

	pts := InsertCompactHints(m)
	if len(pts) != 1 || pts[0].Index != 3 || pts[0].RegionID != 1 {
		t.Fatalf("期望 1 个安全点 after=3，得到 %+v", pts)
	}
	if n := ApplyCompactHints(m); n != 1 {
		t.Fatalf("期望插入 1 条 compact，得到 %d", n)
	}
	found := false
	for _, inst := range b.Instrs {
		if ci, ok := inst.(*nir.CompactInst); ok && ci.RegionID == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("未找到 CompactInst")
	}
}

// 根 region 值一直活到块尾 → 没有安全点。
func TestCompactNoPointAtBlockEnd(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	c := &nir.CallInst{Result: &nir.VirtualRegister{ID: 1}, Func: "mk", RetType: "[]i64"}
	b.AddInst(c)
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: c.Result})
	aRef := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: aRef, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 3}, Arr: aRef})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"a": 1}
	m.AddFunction(fn)
	if pts := InsertCompactHints(m); len(pts) != 0 {
		t.Fatalf("块尾使用不应产生安全点，得到 %+v", pts)
	}
}

// direct_load 区间（HoistArrLoad）内不得插入 compact。
func TestCompactSkipsDirectLoad(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	c := &nir.CallInst{Result: &nir.VirtualRegister{ID: 1}, Func: "mk", RetType: "[]i64"}
	b.AddInst(c)
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: c.Result})
	aRef := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: aRef, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 3}, Arr: aRef,
		Index: &nir.ConstInt{Val: 0}, ElemType: "i64", HoistArrLoad: true})
	b.AddInst(&nir.CallInst{Func: "fmt.Println_string", RetType: "void"})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"a": 1}
	m.AddFunction(fn)
	if pts := InsertCompactHints(m); len(pts) != 0 {
		t.Fatalf("direct_load 区间内不得插入 compact，得到 %+v", pts)
	}
}
