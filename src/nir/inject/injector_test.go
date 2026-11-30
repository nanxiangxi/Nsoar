package nirinject

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/semantic"
	"testing"
)

// 回归：作用域内联值结构体（含 string 字段）必须拿到 DropInst。
//
// 2026-11-25 实测 `array/50_arena_elem_same_lifetime`：ScopeEnd 的 vars
// 里有 `p`、marker 也是 NeedDrop/DropScopeEnd/OwnOnStack，但注入后没有
// `drop %p`。该用例用最小 NIR 复现这一形状。
func TestInjectStackStructWithStringGetsDrop(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&nir.ValDeclInst{Name: "zs", Typ: "[]Point"})
	b.AddInst(&nir.ValDeclInst{Name: "p", Typ: "Point"})
	b.AddInst(&nir.ScopeEndInst{Label: "scope_exit", Vars: []string{"zs", "p"}})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	pointDT := &core.DropType{Kind: core.DescStruct,
		Fields: []*core.DropType{{Kind: core.DescScalar}, {Kind: core.DescScalar}, {Kind: core.DescString}}}
	arrDT := &core.DropType{Kind: core.DescArray, Elem: pointDT}
	mm := semantic.NewMemoryMarkers()
	mm.Set(1, &semantic.NodeMarker{NodeID: 1, VarName: "p", FuncName: "main",
		NeedDrop: true, DropReason: semantic.DropScopeEnd, DropKind: core.DropStruct,
		DropType: pointDT, Ownership: semantic.OwnOnStack, OwnershipSet: true})
	mm.Set(2, &semantic.NodeMarker{NodeID: 2, VarName: "zs", FuncName: "main",
		NeedDrop: true, DropReason: semantic.DropScopeEnd, DropKind: core.DropArray,
		DropType: arrDT, Ownership: semantic.OwnInRegion, OwnershipSet: true})

	Inject(m, mm, nil, nil)

	dropped := map[string]bool{}
	for _, bb := range m.Functions[0].Blocks {
		for _, inst := range bb.Instrs {
			if d, ok := inst.(*nir.DropInst); ok {
				dropped[d.VarName] = true
			}
		}
	}
	if !dropped["p"] {
		t.Fatalf("内联值结构体 p 未注入 DropInst（dropped=%v）", dropped)
	}
	if !dropped["zs"] {
		t.Fatalf("数组 zs 未注入 DropInst（dropped=%v）", dropped)
	}
}

// 文件私有内部名（pkg._f<hex>_name）的 marker 必须能匹配到 NIR 函数。
func TestInjectFilePrivateQualifiedName(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("core._f93919897_wrap", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.ValDeclInst{Name: "one", Typ: "[]i64", Init: av})
	b.AddInst(&nir.ScopeEndInst{Label: "exit", Vars: []string{"one"}})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	arrDT := &core.DropType{Kind: core.DescArray, Elem: &core.DropType{Kind: core.DescScalar}}
	mm := semantic.NewMemoryMarkers()
	mm.Set(1, &semantic.NodeMarker{NodeID: 1, VarName: "one", FuncName: "wrap",
		NeedDrop: true, DropReason: semantic.DropScopeEnd, DropKind: core.DropArray,
		DropType: arrDT, Ownership: semantic.OwnOnStack, OwnershipSet: true})

	Inject(m, mm, nil, nil)
	found := false
	for _, bb := range m.Functions[0].Blocks {
		for _, inst := range bb.Instrs {
			if d, ok := inst.(*nir.DropInst); ok && d.VarName == "one" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("文件私有函数的 marker 应匹配到 NIR 函数并注入 drop")
	}
}

// 泛型/函数值特化体（Map_i64_i64_dyn）的 marker 按源码名（Map）记录，
// 必须经 Module.MarkerFuncNames 映射后匹配。
func TestInjectSpecializationMarkerMapping(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("Map_i64_i64_dyn", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.ValDeclInst{Name: "out", Typ: "[]i64", Init: av})
	b.AddInst(&nir.ScopeEndInst{Label: "exit", Vars: []string{"out"}})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	m.SetMarkerFuncName("Map_i64_i64_dyn", "Map_i64_i64")

	arrDT := &core.DropType{Kind: core.DescArray, Elem: &core.DropType{Kind: core.DescScalar}}
	mm := semantic.NewMemoryMarkers()
	mm.Set(1, &semantic.NodeMarker{NodeID: 1, VarName: "out", FuncName: "Map_i64_i64",
		NeedDrop: true, DropReason: semantic.DropScopeEnd, DropKind: core.DropArray,
		DropType: arrDT, Ownership: semantic.OwnOnStack, OwnershipSet: true})

	Inject(m, mm, nil, nil)
	found := false
	for _, bb := range m.Functions[0].Blocks {
		for _, inst := range bb.Instrs {
			if d, ok := inst.(*nir.DropInst); ok && d.VarName == "out" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("特化体应通过 MarkerFuncNames 拿到源码名 marker 并注入 drop")
	}
}
