package niropt

import (
	"Nsoar/nir"
	"fmt"
	"testing"
)

// §9.6：返回来源摘要（参数/静态/新建/未知）与固定点传播。
func TestRegionSummaryReturnSources(t *testing.T) {
	m := nir.NewModule("t")

	// f(p) { r> p } → Param(0)
	fp := nir.NewFunction("f", "[]i64")
	fp.AddParam("p", "[]i64")
	b := fp.NewBlock("entry")
	pv := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: pv, Name: "p", Typ: "[]i64"})
	b.SetTerminator(&nir.ReturnInst{Val: pv})
	m.AddFunction(fp)

	// g() { fresh := arr.new(region>0); r> fresh } → Fresh
	fg := nir.NewFunction("g", "[]i64")
	bg := fg.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 2}
	bg.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 1}, RegionID: 1})
	bg.SetTerminator(&nir.ReturnInst{Val: av})
	m.AddFunction(fg)

	// h() { v := global.load g; r> v } → Static
	fh := nir.NewFunction("h", "[]i64")
	bh := fh.NewBlock("entry")
	gv := &nir.VirtualRegister{ID: 3}
	bh.AddInst(&nir.GlobalLoadInst{Result: gv, Name: "g", Typ: "[]i64"})
	bh.SetTerminator(&nir.ReturnInst{Val: gv})
	m.AddFunction(fh)

	sums := computeRegionSummaries(m)
	if s := sums["f"]; s == nil || s.Return != RegionSrcParam || s.ReturnParam != 0 {
		t.Fatalf("f summary = %+v", s)
	}
	if s := sums["g"]; s == nil || s.Return != RegionSrcFresh {
		t.Fatalf("g summary = %+v", s)
	}
	if s := sums["h"]; s == nil || s.Return != RegionSrcStatic {
		t.Fatalf("h summary = %+v", s)
	}
}

// 长调用链（12 层）也必须收敛到 Fresh，而不是停在固定 8 轮后的 Unknown。
func TestRegionSummaryLongChain(t *testing.T) {
	m := nir.NewModule("t")
	const depth = 12
	// f0 返回新建对象；fN 返回 f(N-1) 的结果。
	for i := 0; i <= depth; i++ {
		fn := nir.NewFunction(fmt.Sprintf("f%d", i), "[]i64")
		b := fn.NewBlock("entry")
		vr := &nir.VirtualRegister{ID: i + 1}
		if i == 0 {
			b.AddInst(&nir.ArrNewInst{Result: vr, ElemType: "i64",
				Size: &nir.ConstInt{Val: 1}, RegionID: 1})
		} else {
			b.AddInst(&nir.CallInst{Result: vr, Func: fmt.Sprintf("f%d", i-1), RetType: "[]i64"})
		}
		b.SetTerminator(&nir.ReturnInst{Val: vr})
		m.AddFunction(fn)
	}
	sums := computeRegionSummaries(m)
	for i := 0; i <= depth; i++ {
		name := fmt.Sprintf("f%d", i)
		if s := sums[name]; s == nil || s.Return != RegionSrcFresh {
			t.Fatalf("%s: summary = %+v, want Fresh", name, s)
		}
	}
}

// 递归/自引用调用不得被误证为 Fresh（固定点保持 Unknown）。
func TestRegionSummaryRecursiveUnknown(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "[]i64")
	b := fn.NewBlock("entry")
	vr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.CallInst{Result: vr, Func: "f", RetType: "[]i64"})
	b.SetTerminator(&nir.ReturnInst{Val: vr})
	m.AddFunction(fn)
	sums := computeRegionSummaries(m)
	if s := sums["f"]; s == nil || s.Return != RegionSrcUnknown {
		t.Fatalf("recursive summary = %+v, want Unknown", s)
	}
}
