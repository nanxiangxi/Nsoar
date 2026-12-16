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
