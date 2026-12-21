package niropt

import (
	"Nsoar/core"
	"Nsoar/nir"
	"testing"
)

func buildPersistCase(t *testing.T, srcRegion, hostRegion int) (*nir.Module, *nir.Function, *nir.StructSetInst, *nir.CallInst) {
	t.Helper()
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	src := &nir.VirtualRegister{ID: 1}
	clone := &nir.VirtualRegister{ID: 2}
	obj := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.CallInst{Result: src, Func: "make", RetType: "Node"})
	call := &nir.CallInst{
		Result: clone, Func: "nsoar_clone_desc",
		Args:             []nir.Value{src, &nir.ConstDesc{Type: &core.DropType{Kind: core.DescString, FragID: -1}}, &nir.ConstCString{Val: ""}},
		RetType:          "i8*",
		AutoPromote:      true,
		PromoteKind:      nir.PromoteStore,
		PromoteSrcRegion: srcRegion,
	}
	b.AddInst(call)
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "P", RegionID: hostRegion})
	set := &nir.StructSetInst{Obj: obj, Field: "p", Val: clone, FieldType: "Node"}
	b.AddInst(set)
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 8},
		{ID: 2, Parent: 1, Born: 2, Dies: 3},
	}
	m.AddFunction(fn)
	return m, fn, set, call
}

// 源 region 包含宿主 region → 直接存原值，删除自动晋升克隆。
func TestElideContainedPromotion(t *testing.T) {
	m, fn, set, _ := buildPersistCase(t, 1, 2)
	if n := ElideContainedPromotions(m); n != 1 {
		t.Fatalf("elided %d, want 1", n)
	}
	if vr, ok := set.Val.(*nir.VirtualRegister); !ok || vr.ID != 1 {
		t.Fatalf("store val = %v, want %%v1", set.Val)
	}
	for _, inst := range fn.Blocks[0].Instrs {
		if c, ok := inst.(*nir.CallInst); ok && c.Func == "nsoar_clone_desc" {
			t.Fatal("auto-promotion clone not removed")
		}
	}
}

// 源 region 不包含宿主 → 保留克隆（严格模式会报错）。
func TestKeepRefutedPromotion(t *testing.T) {
	m, _, set, call := buildPersistCase(t, 2, 1)
	if n := ElideContainedPromotions(m); n != 0 {
		t.Fatalf("elided %d, want 0", n)
	}
	if set.Val != nir.Value(call.Result) {
		t.Fatal("refuted promotion must keep clone result")
	}
}

// 多消费者 / 宿主 region 未知 → 保守保留。
func TestKeepPromotionWhenNotDirectStore(t *testing.T) {
	m, fn, _, call := buildPersistCase(t, 1, 2)
	b := fn.Blocks[0]
	// 克隆结果再被一个调用消费 → 不能删除。
	b.Instrs = append(b.Instrs, &nir.CallInst{Func: "use", Args: []nir.Value{call.Result}, RetType: "void"})
	if n := ElideContainedPromotions(m); n != 0 {
		t.Fatalf("elided %d, want 0 (multi-use)", n)
	}

	m2, _, _, _ := buildPersistCase(t, 1, 0) // 宿主静态 region：源不包含
	if n := ElideContainedPromotions(m2); n != 0 {
		t.Fatalf("elided %d, want 0 (static host)", n)
	}
}

// 源是「既有槽位的借用读取」（字段/元素/变量）→ 即使区间包含成立也**保留克隆**：
// 包含证明只保证 region 活得久，不保证对象不会被单独释放（字段覆写 drop 旧值）。
// 省略后句柄悬垂（实测 soar 的 `Ctx{boxes: app.boxes}` + `app.boxes = …` →
// match 走了 `_` 分支、test 102 少一行输出）。
func TestKeepPromotionWhenSrcIsSlotBorrow(t *testing.T) {
	newCase := func(defInst func(fn *nir.Function) nir.Value) (*nir.Module, *nir.StructSetInst, *nir.CallInst) {
		m := nir.NewModule("t")
		fn := nir.NewFunction("f", "void")
		b := fn.NewBlock("entry")
		clone := &nir.VirtualRegister{ID: 2}
		obj := &nir.VirtualRegister{ID: 3}
		arg := defInst(fn)
		call := &nir.CallInst{
			Result: clone, Func: "nsoar_clone_desc",
			Args:             []nir.Value{arg, &nir.ConstDesc{Type: &core.DropType{Kind: core.DescString, FragID: -1}}, &nir.ConstCString{Val: ""}},
			RetType:          "i8*",
			AutoPromote:      true,
			PromoteKind:      nir.PromoteStore,
			PromoteSrcRegion: 1,
		}
		b.AddInst(call)
		b.AddInst(&nir.StructNewInst{Result: obj, Name: "P", RegionID: 2})
		set := &nir.StructSetInst{Obj: obj, Field: "p", Val: clone, FieldType: "Node"}
		b.AddInst(set)
		b.SetTerminator(&nir.ReturnInst{})
		fn.RegionPlan = []nir.RegionInfo{
			{ID: 1, Parent: 0, Born: 1, Dies: 8},
			{ID: 2, Parent: 1, Born: 2, Dies: 3},
		}
		m.AddFunction(fn)
		return m, set, call
	}

	// a) 字段读：%v1 = struct.get %h, xs
	mField, setField, callField := newCase(func(fn *nir.Function) nir.Value {
		b := fn.Blocks[0]
		h := &nir.VirtualRegister{ID: 10}
		b.Instrs = append(b.Instrs, &nir.StructNewInst{Result: h, Name: "H", RegionID: 1})
		b.Instrs = append(b.Instrs, &nir.StructGetInst{Result: &nir.VirtualRegister{ID: 1}, Obj: h, Field: "xs", FieldType: "[]i64"})
		return &nir.VirtualRegister{ID: 1}
	})
	if n := ElideContainedPromotions(mField); n != 0 {
		t.Fatalf("field-read src: elided %d, want 0", n)
	}
	if setField.Val != nir.Value(callField.Result) {
		t.Fatal("field-read src must keep clone result")
	}

	// b) 变量读：%v1 = val_ref %x
	mVar, setVar, callVar := newCase(func(fn *nir.Function) nir.Value {
		b := fn.Blocks[0]
		b.Instrs = append(b.Instrs, &nir.ValRefInst{Result: &nir.VirtualRegister{ID: 1}, Name: "x", Typ: "Node"})
		return &nir.VirtualRegister{ID: 1}
	})
	if n := ElideContainedPromotions(mVar); n != 0 {
		t.Fatalf("val_ref src: elided %d, want 0", n)
	}
	if setVar.Val != nir.Value(callVar.Result) {
		t.Fatal("val_ref src must keep clone result")
	}
}
