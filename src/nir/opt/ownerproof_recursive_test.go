package niropt

import (
	"Nsoar/nir"
	"testing"
)

func TestOwnerProofMixedNewReturnPaths(t *testing.T) {
	m := nir.NewModule("t")

	mk := nir.NewFunction("mk", "N")
	mk.AddParam("d", "i64")
	b0 := mk.NewBlock("entry")
	b1 := mk.NewBlock("if.then")
	b2 := mk.NewBlock("if.merge")
	dref := &nir.VirtualRegister{ID: 100}
	b0.AddInst(&nir.ValRefInst{Result: dref, Name: "d", Typ: "i64"})
	cond := &nir.VirtualRegister{ID: 101}
	b0.AddInst(&nir.ICmpInst{Result: cond, Cond: "eq", LHS: dref, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
	b0.SetTerminator(&nir.CondBranchInst{Cond: cond, ThenBlock: b1, ElseBlock: b2})

	sn := &nir.VirtualRegister{ID: 102}
	b1.AddInst(&nir.StructNewInst{Result: sn, Name: "N", RegionID: 1})
	b1.SetTerminator(&nir.ReturnInst{Val: sn})

	sn2 := &nir.VirtualRegister{ID: 103}
	b2.AddInst(&nir.StructNewInst{Result: sn2, Name: "N", RegionID: 1})
	b2.AddInst(&nir.ValDeclInst{Name: "x", Typ: "N", Init: sn2, IsMut: true})
	d2 := &nir.VirtualRegister{ID: 104}
	b2.AddInst(&nir.AddInst{Result: d2, LHS: dref, RHS: &nir.ConstInt{Val: -1}, Typ: "i64"})
	rec := &nir.VirtualRegister{ID: 105}
	b2.AddInst(&nir.CallInst{Result: rec, Func: "mk", Args: []nir.Value{d2}, RetType: "N"})
	cl := &nir.VirtualRegister{ID: 106}
	b2.AddInst(&nir.CallInst{Result: cl, Func: "nsoar_clone_desc_h", Args: []nir.Value{rec}, RetType: "i64"})
	xref := &nir.VirtualRegister{ID: 107}
	b2.AddInst(&nir.ValRefInst{Result: xref, Name: "x", Typ: "N"})
	b2.SetTerminator(&nir.ReturnInst{Val: xref})
	m.AddFunction(mk)

	caller := nir.NewFunction("main", "void")
	mb := caller.NewBlock("entry")
	res := &nir.VirtualRegister{ID: 2}
	mb.AddInst(&nir.CallInst{Result: res, Func: "mk", Args: []nir.Value{&nir.ConstInt{Val: 3}}, RetType: "N"})
	mb.AddInst(&nir.ValDeclInst{Name: "n", Typ: "N", Init: res})
	mb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(caller)

	p := AnalyzeOwnerProof(m)
	t.Logf("summaries:\n%s", FormatRegionSummaries(m))
	t.Logf("findings=%v", p.Findings())
	if !p.Proven("main", "n") {
		t.Fatalf("递归函数的新建返回值应判为 Proven")
	}
}
