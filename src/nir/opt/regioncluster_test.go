package niropt

import (
	"Nsoar/nir"
	"testing"
)

// 直线作用域：a、b 生命周期重叠，c 在后 → 2 个分量（1 个可拆簇）。
func TestRegionClusterComponents(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	sink := &nir.VirtualRegister{ID: 900}
	b.AddInst(&nir.ValRefInst{Result: sink, Name: "sink", Typ: "[]i64"})
	decl := func(name string, id int) *nir.VirtualRegister {
		arr := &nir.VirtualRegister{ID: id}
		b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 0}})
		b.AddInst(&nir.ValDeclInst{Name: name, Typ: "[]i64", Init: arr})
		return arr
	}
	use := func(name string, v *nir.VirtualRegister) {
		r := &nir.VirtualRegister{ID: 100 + v.ID}
		b.AddInst(&nir.ValRefInst{Result: r, Name: name, Typ: "[]i64"})
		b.AddInst(&nir.ArrPushInst{Arr: sink, Val: r, ElemType: "i64"})
	}
	a := decl("a", 1)
	bb := decl("b", 2)
	use("a", a)
	use("b", bb)
	c := decl("c", 3)
	use("c", c)
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"a": 1, "b": 1, "c": 1}
	m.AddFunction(fn)
	reps := AnalyzeRegionClusters(m)
	if len(reps) != 1 {
		t.Fatalf("期望 1 个作用域报告，得到 %d", len(reps))
	}
	r := reps[0]
	if r.Components != 2 || r.Splits != 1 || r.Fallback != "" {
		t.Fatalf("期望 components=2 splits=1 无回退，得到 %+v", r)
	}
}

// 含循环回边的函数：保守回退，不报可拆簇。
func TestRegionClusterLoopFallback(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	arr := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 0}})
	entry.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: arr})
	entry.SetTerminator(&nir.BranchInst{Target: body})
	// body ← entry，且 body 跳回自身（回边）
	body.SetTerminator(&nir.CondBranchInst{
		Cond:      &nir.ConstBool{Val: false},
		ThenBlock: body,
		ElseBlock: exit,
	})
	exit.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"a": 1}
	m.AddFunction(fn)
	reps := AnalyzeRegionClusters(m)
	if len(reps) != 1 {
		t.Fatalf("期望 1 个作用域报告，得到 %d", len(reps))
	}
	if reps[0].Fallback != "cfg" {
		t.Fatalf("含循环应回退 cfg，得到 %+v", reps[0])
	}
	if _, splits := SummarizeRegionClusters(reps); splits != 0 {
		t.Fatalf("回退时不得统计可拆簇，得到 %d", splits)
	}
}
