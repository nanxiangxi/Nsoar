package niropt

import (
	"Nsoar/nir"
	"testing"
)

type viewCase struct {
	desc        string
	source      int
	declScope   int
	owned       bool
	escape      bool
	mutateHost  bool
	wantVerdict RegionVerdict
	wantReason  string
}

func buildViewCase(c viewCase) ViewCloneFinding {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	arrRef := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: arrRef, Name: "arr", Typ: "[]i64"})
	view := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ArrGetInst{Result: view, Arr: arrRef, Index: &nir.ConstInt{Val: 0}, ElemType: "i64"})
	clone := &nir.VirtualRegister{ID: 4}
	b.AddInst(&nir.CallInst{Result: clone, Func: "nsoar_clone_desc_h",
		Args: []nir.Value{view, &nir.ConstCString{Val: c.desc}}, RetType: "i64"})
	b.AddInst(&nir.ValDeclInst{Name: "x", Typ: "[]i64", Init: clone})
	if c.mutateHost {
		b.AddInst(&nir.ArrPushInst{Arr: arrRef, Val: &nir.ConstInt{Val: 1}, ElemType: "i64"})
	}
	xRef := &nir.VirtualRegister{ID: 5}
	b.AddInst(&nir.ValRefInst{Result: xRef, Name: "x", Typ: "[]i64"})
	if c.escape {
		sink := &nir.VirtualRegister{ID: 6}
		b.AddInst(&nir.ValRefInst{Result: sink, Name: "sink", Typ: "[]i64"})
		b.AddInst(&nir.ArrPushInst{Arr: sink, Val: xRef, ElemType: "i64"})
	} else {
		b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 7}, Arr: xRef})
	}
	vars := []string{}
	if c.owned {
		vars = append(vars, "x")
	}
	b.AddInst(&nir.ScopeEndInst{Label: "exit", Vars: vars})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 8},
		{ID: 2, Parent: 1, Born: 2, Dies: 3},
	}
	fn.VarRegion = map[string]int{"arr": c.source, "x": c.source}
	fn.VarScope = map[string]int{"arr": 1, "x": c.declScope}
	m.AddFunction(fn)
	fs := AnalyzeViewClones(m)
	if len(fs) != 1 {
		return ViewCloneFinding{Verdict: -1, Reason: "no-finding"}
	}
	return fs[0]
}

func TestViewCloneAnalysis(t *testing.T) {
	cases := []viewCase{
		{desc: "S1i-", source: 1, declScope: 2, wantVerdict: RegionVerdictProven, wantReason: "readonly-view"},
		{desc: "S1i-", source: 1, declScope: 2, owned: true, wantVerdict: RegionVerdictProven, wantReason: "readonly-view+drop"},
		{desc: "S1i-", source: 2, declScope: 1, wantVerdict: RegionVerdictRefuted, wantReason: "containment"},
		{desc: "S1a-", source: 1, declScope: 2, wantVerdict: RegionVerdictRefuted, wantReason: "deep-copy-needed"},
		{desc: "S1i-", source: 1, declScope: 2, escape: true, wantVerdict: RegionVerdictRefuted, wantReason: "escape"},
		{desc: "S1i-", source: 1, declScope: 2, mutateHost: true, wantVerdict: RegionVerdictRefuted, wantReason: "host-mutated"},
	}
	for i, c := range cases {
		got := buildViewCase(c)
		if got.Verdict != c.wantVerdict || got.Reason != c.wantReason {
			t.Errorf("case %d: got %v/%s want %v/%s", i, got.Verdict, got.Reason, c.wantVerdict, c.wantReason)
		}
	}
}

// ElideProvenViewClones 必须：ValDecl 改为直接绑定视图、删除克隆调用、
// 把变量从 ScopeEnd.Vars 移除（视图不拥有对象）。
func TestElideViewClone(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	arrRef := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: arrRef, Name: "arr", Typ: "[]i64"})
	view := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ArrGetInst{Result: view, Arr: arrRef, Index: &nir.ConstInt{Val: 0}, ElemType: "i64"})
	clone := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.CallInst{Result: clone, Func: "nsoar_clone_desc_h",
		Args: []nir.Value{view, &nir.ConstCString{Val: "S1i-"}, &nir.ConstCString{Val: ""}}, RetType: "i64"})
	decl := &nir.ValDeclInst{Name: "x", Typ: "[]i64", Init: clone}
	b.AddInst(decl)
	xRef := &nir.VirtualRegister{ID: 4}
	b.AddInst(&nir.ValRefInst{Result: xRef, Name: "x", Typ: "[]i64"})
	b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 5}, Arr: xRef})
	b.AddInst(&nir.ScopeEndInst{Label: "exit", Vars: []string{"x"}})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 8},
		{ID: 2, Parent: 1, Born: 2, Dies: 3},
	}
	fn.VarRegion = map[string]int{"arr": 1, "x": 1}
	fn.VarScope = map[string]int{"arr": 1, "x": 2}
	m.AddFunction(fn)

	n, views := ElideProvenViewClones(m)
	if n != 1 {
		t.Fatalf("期望改写 1 个视图，得到 %d", n)
	}
	if len(views) != 1 || views[0].Func != "f" || views[0].Var != "x" {
		t.Fatalf("重写明细应记录 (f, x)，得到 %v", views)
	}
	if decl.Init != view {
		t.Fatalf("ValDecl 应直接绑定视图，得到 %v", decl.Init)
	}
	for _, inst := range b.Instrs {
		if c, ok := inst.(*nir.CallInst); ok && c.Result == clone {
			t.Fatal("克隆调用应被删除")
		}
		if se, ok := inst.(*nir.ScopeEndInst); ok {
			for _, v := range se.Vars {
				if v == "x" {
					t.Fatal("视图变量不应出现在 ScopeEnd.Vars（不能释放宿主存储）")
				}
			}
		}
	}
}
