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

// 声明后被 `write` 定值的结果槽（try_scope / `!>` 结果槽）：ValDecl 初值是
// 标量占位，真值来自 write。只看 ValDecl.Init 会判成 Static → 调用方唯一
// 所有者证明失败 → S7 误报「区域继承值的字段有独立堆内容，但注入器跳过了
// 释放」（conformance memory/34）。
func TestRegionSummaryWriteDefinedSlot(t *testing.T) {
	m := nir.NewModule("t")

	// make(): slot := 0(占位); r2 := arr.new(region=1); write slot, r2;
	//         a := slot; r> a      → Fresh
	mk := nir.NewFunction("make", "[]i64")
	b := mk.NewBlock("entry")
	b.AddInst(&nir.ValDeclInst{Name: "slot", Typ: "[]i64", Init: &nir.ConstInt{Val: 0}})
	r2 := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ArrNewInst{Result: r2, ElemType: "i64", Size: &nir.ConstInt{Val: 2}, RegionID: 1})
	b.AddInst(&nir.WriteInst{Name: "slot", Val: r2})
	r3 := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: r3, Name: "slot", Typ: "[]i64"})
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: r3})
	r4 := &nir.VirtualRegister{ID: 4}
	b.AddInst(&nir.ValRefInst{Result: r4, Name: "a", Typ: "[]i64"})
	b.SetTerminator(&nir.ReturnInst{Val: r4})
	m.AddFunction(mk)

	// make2(): 同样的槽，但写入值来自全局（Static）→ 必须仍是 Static，不能
	// 因为「有 write」就盲判为新建。
	mk2 := nir.NewFunction("make2", "[]i64")
	b2 := mk2.NewBlock("entry")
	b2.AddInst(&nir.ValDeclInst{Name: "slot", Typ: "[]i64", Init: &nir.ConstInt{Val: 0}})
	g2 := &nir.VirtualRegister{ID: 12}
	b2.AddInst(&nir.GlobalLoadInst{Result: g2, Name: "g", Typ: "[]i64"})
	b2.AddInst(&nir.WriteInst{Name: "slot", Val: g2})
	r13 := &nir.VirtualRegister{ID: 13}
	b2.AddInst(&nir.ValRefInst{Result: r13, Name: "slot", Typ: "[]i64"})
	b2.SetTerminator(&nir.ReturnInst{Val: r13})
	m.AddFunction(mk2)

	sums := computeRegionSummaries(m)
	if s := sums["make"]; s == nil || s.Return != RegionSrcFresh {
		t.Fatalf("make summary = %+v, want Fresh（write 定值的槽）", s)
	}
	if s := sums["make2"]; s == nil || s.Return != RegionSrcStatic {
		t.Fatalf("make2 summary = %+v, want Static（写入值来自全局）", s)
	}
}
