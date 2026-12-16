package niropt

import (
	"Nsoar/nir"
	"testing"
)

// buildRegionCase 构造一条 push 边：src 变量 → host 容器变量。
func buildRegionCase(t *testing.T, srcRegion, hostRegion int) RegionFinding {
	t.Helper()
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	src := &nir.VirtualRegister{ID: 1}
	host := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: src, Name: "src", Typ: "i8*"})
	b.AddInst(&nir.ValRefInst{Result: host, Name: "host", Typ: "[]i64"})
	b.AddInst(&nir.ArrPushInst{Arr: host, Val: src, ElemType: "i64"})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 8},
		{ID: 2, Parent: 1, Born: 2, Dies: 3},
		{ID: 3, Parent: 1, Born: 4, Dies: 7},
		{ID: 4, Parent: 3, Born: 5, Dies: 6},
	}
	fn.VarRegion = map[string]int{"src": srcRegion, "host": hostRegion}
	m.AddFunction(fn)
	fs := AnalyzeRegionProof(m)
	if len(fs) != 1 {
		t.Fatalf("期望 1 条边，得到 %d", len(fs))
	}
	return fs[0]
}

func TestRegionProofContainment(t *testing.T) {
	cases := []struct {
		name      string
		src, host int
		want      RegionVerdict
	}{
		{"静态源进内层宿主", nir.VarRegionStatic, 4, RegionVerdictProven},
		{"外层源进内层宿主", 3, 4, RegionVerdictProven},
		{"同 region", 3, 3, RegionVerdictProven},
		{"内层源进外层宿主", 2, 1, RegionVerdictRefuted},
		{"兄弟 region", 2, 3, RegionVerdictRefuted},
		{"作用域源进静态宿主", 2, nir.VarRegionStatic, RegionVerdictRefuted},
		{"未知源", nir.VarRegionUnknown, 4, RegionVerdictUnknown},
		{"未知宿主", nir.VarRegionStatic, nir.VarRegionUnknown, RegionVerdictUnknown},
	}
	for _, c := range cases {
		f := buildRegionCase(t, c.src, c.host)
		if f.Verdict != c.want {
			t.Errorf("%s: verdict=%v want %v (src=%d host=%d)", c.name, f.Verdict, c.want, c.src, c.host)
		}
	}
}

func TestRegionProofGlobalStoreRefuted(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	src := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: src, Name: "x", Typ: "[]i64"})
	b.AddInst(&nir.GlobalStoreInst{Name: "g", Typ: "[]i64", Val: src})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{{ID: 1, Parent: 0, Born: 1, Dies: 2}}
	fn.VarRegion = map[string]int{"x": 1}
	m.AddFunction(fn)
	fs := AnalyzeRegionProof(m)
	if len(fs) != 1 || fs[0].Verdict != RegionVerdictRefuted {
		t.Fatalf("作用域对象写全局应为 Refuted，得到 %+v", fs)
	}
}

// 内联标量元素（[]i64）：元素的存储槽在容器本体里，origin 跟容器；
// 句柄元素（[][]i64）则不能回溯，必须 Unknown。
func TestRegionProofInlineElementOrigin(t *testing.T) {
	build := func(elemType string) RegionFinding {
		m := nir.NewModule("t")
		fn := nir.NewFunction("f", "void")
		b := fn.NewBlock("entry")
		arr := &nir.VirtualRegister{ID: 1}
		host := &nir.VirtualRegister{ID: 2}
		b.AddInst(&nir.ValRefInst{Result: arr, Name: "arr", Typ: "[]i64"})
		b.AddInst(&nir.ValRefInst{Result: host, Name: "h", Typ: "[]i64"})
		elem := &nir.VirtualRegister{ID: 3}
		b.AddInst(&nir.ArrGetInst{Result: elem, Arr: arr, Index: &nir.ConstInt{Val: 0}, ElemType: elemType})
		b.AddInst(&nir.ArrPushInst{Arr: host, Val: elem, ElemType: "i64"})
		b.SetTerminator(&nir.ReturnInst{})
		fn.RegionPlan = []nir.RegionInfo{
			{ID: 1, Parent: 0, Born: 1, Dies: 8},
			{ID: 2, Parent: 1, Born: 2, Dies: 3},
		}
		fn.VarRegion = map[string]int{"arr": 1, "h": 2}
		m.AddFunction(fn)
		fs := AnalyzeRegionProof(m)
		if len(fs) != 1 {
			t.Fatalf("期望 1 条边，得到 %d", len(fs))
		}
		return fs[0]
	}
	if f := build("i64"); f.Verdict != RegionVerdictProven || f.Source != 1 {
		t.Fatalf("内联标量元素 origin 应跟随容器(1)且 Proven，得到 %+v", f)
	}
	if f := build("[]i64"); f.Verdict != RegionVerdictUnknown {
		t.Fatalf("句柄元素 origin 应为 Unknown，得到 %+v", f)
	}
}

// 临时分配（字面量直接 push）携带实际 RegionID，origin 不依赖变量表。
func TestRegionProofTempAllocationOrigin(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	obj := &nir.VirtualRegister{ID: 1}
	host := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "P", RegionID: 1})
	b.AddInst(&nir.ValRefInst{Result: host, Name: "h", Typ: "[]P"})
	b.AddInst(&nir.ArrPushInst{Arr: host, Val: obj, ElemType: "P"})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 8},
		{ID: 2, Parent: 1, Born: 2, Dies: 3},
		{ID: 3, Parent: 1, Born: 4, Dies: 7},
	}
	fn.VarRegion = map[string]int{"h": 3}
	m.AddFunction(fn)
	fs := AnalyzeRegionProof(m)
	if len(fs) != 1 {
		t.Fatalf("期望 1 条边，得到 %d", len(fs))
	}
	if fs[0].Source != 1 || fs[0].Verdict != RegionVerdictProven {
		t.Fatalf("临时分配 origin 应为 region 1 且 Proven，得到 %+v", fs[0])
	}
}

// §9.6：返回值来自参数、参数存入参数 → 摘要可判定。
func TestRegionSummaryReturnAndConstraint(t *testing.T) {
	m := nir.NewModule("t")
	id := nir.NewFunction("id", "[]i64")
	id.Params = []nir.Param{{Name: "xs", Type: "[]i64"}}
	ib := id.NewBlock("entry")
	x := &nir.VirtualRegister{ID: 1}
	ib.AddInst(&nir.ValRefInst{Result: x, Name: "xs", Typ: "[]i64"})
	ib.SetTerminator(&nir.ReturnInst{Val: x})
	m.AddFunction(id)

	store := nir.NewFunction("store", "void")
	store.Params = []nir.Param{{Name: "dst", Type: "[]i64"}, {Name: "xs", Type: "[]i64"}}
	sb := store.NewBlock("entry")
	d := &nir.VirtualRegister{ID: 2}
	s := &nir.VirtualRegister{ID: 3}
	sb.AddInst(&nir.ValRefInst{Result: d, Name: "dst", Typ: "[]i64"})
	sb.AddInst(&nir.ValRefInst{Result: s, Name: "xs", Typ: "[]i64"})
	sb.AddInst(&nir.ArrPushInst{Arr: d, Val: s, ElemType: "i64"})
	sb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(store)

	sums := computeRegionSummaries(m)
	if got := sums["id"]; got == nil || got.Return != RegionSrcParam || got.ReturnParam != 0 {
		t.Fatalf("id 摘要应为 Param(0)，得到 %+v", got)
	}
	got := sums["store"]
	if got == nil || len(got.Constraints) != 1 ||
		got.Constraints[0].SourceParam != 1 || got.Constraints[0].SinkParam != 0 {
		t.Fatalf("store 约束应为 Param(1)→Param(0)，得到 %+v", got)
	}
}

// 调用点把实参 origin 代入摘要约束：外层源进内层宿主 → Proven。
func TestRegionProofCallConstraint(t *testing.T) {
	m := nir.NewModule("t")
	store := nir.NewFunction("store", "void")
	store.Params = []nir.Param{{Name: "dst", Type: "[]i64"}, {Name: "xs", Type: "[]i64"}}
	sb := store.NewBlock("entry")
	d := &nir.VirtualRegister{ID: 2}
	s := &nir.VirtualRegister{ID: 3}
	sb.AddInst(&nir.ValRefInst{Result: d, Name: "dst", Typ: "[]i64"})
	sb.AddInst(&nir.ValRefInst{Result: s, Name: "xs", Typ: "[]i64"})
	sb.AddInst(&nir.ArrPushInst{Arr: d, Val: s, ElemType: "i64"})
	sb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(store)

	fn := nir.NewFunction("caller", "void")
	b := fn.NewBlock("entry")
	out := &nir.VirtualRegister{ID: 10}
	a := &nir.VirtualRegister{ID: 11}
	b.AddInst(&nir.ValRefInst{Result: out, Name: "out", Typ: "[]i64"})
	b.AddInst(&nir.ValRefInst{Result: a, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.CallInst{Func: "store", Args: []nir.Value{out, a}, RetType: "void"})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 12},
		{ID: 2, Parent: 1, Born: 2, Dies: 11},
		{ID: 3, Parent: 2, Born: 3, Dies: 4},
		{ID: 4, Parent: 2, Born: 5, Dies: 10},
	}
	fn.VarRegion = map[string]int{"out": 3, "a": 1}
	m.AddFunction(fn)

	fs := AnalyzeRegionProof(m)
	found := false
	for _, f := range fs {
		if f.Func == "caller" && f.Kind == "call.store" {
			found = true
			if f.Source != 1 || f.Host != 3 || f.Verdict != RegionVerdictProven {
				t.Fatalf("call.store 应 src=1 host=3 proven，得到 %+v", f)
			}
		}
	}
	if !found {
		t.Fatalf("未生成 call.store 边：%+v", fs)
	}
}

// 调用结果经摘要回溯到实参 origin：push 到内层宿主应可证。
func TestRegionProofCallReturnOrigin(t *testing.T) {
	m := nir.NewModule("t")
	id := nir.NewFunction("id", "[]i64")
	id.Params = []nir.Param{{Name: "xs", Type: "[]i64"}}
	ib := id.NewBlock("entry")
	x := &nir.VirtualRegister{ID: 1}
	ib.AddInst(&nir.ValRefInst{Result: x, Name: "xs", Typ: "[]i64"})
	ib.SetTerminator(&nir.ReturnInst{Val: x})
	m.AddFunction(id)

	fn := nir.NewFunction("caller", "void")
	b := fn.NewBlock("entry")
	a := &nir.VirtualRegister{ID: 10}
	host := &nir.VirtualRegister{ID: 11}
	callRes := &nir.VirtualRegister{ID: 12}
	bref := &nir.VirtualRegister{ID: 13}
	b.AddInst(&nir.ValRefInst{Result: a, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ValRefInst{Result: host, Name: "out", Typ: "[]i64"})
	b.AddInst(&nir.CallInst{Result: callRes, Func: "id", Args: []nir.Value{a}, RetType: "[]i64"})
	b.AddInst(&nir.ValDeclInst{Name: "b", Typ: "[]i64", Init: callRes})
	b.AddInst(&nir.ValRefInst{Result: bref, Name: "b", Typ: "[]i64"})
	b.AddInst(&nir.ArrPushInst{Arr: host, Val: bref, ElemType: "i64"})
	b.SetTerminator(&nir.ReturnInst{})
	fn.RegionPlan = []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 12},
		{ID: 2, Parent: 1, Born: 2, Dies: 11},
		{ID: 3, Parent: 2, Born: 3, Dies: 4},
		{ID: 4, Parent: 2, Born: 5, Dies: 10},
	}
	fn.VarRegion = map[string]int{"a": 1, "out": 3, "b": nir.VarRegionUnknown}
	m.AddFunction(fn)

	fs := AnalyzeRegionProof(m)
	found := false
	for _, f := range fs {
		if f.Func == "caller" && f.Kind == "push" {
			found = true
			if f.Source != 1 || f.Host != 3 || f.Verdict != RegionVerdictProven {
				t.Fatalf("push 应回溯到实参 origin=1 host=3 proven，得到 %+v", f)
			}
		}
	}
	if !found {
		t.Fatalf("未生成 push 边：%+v", fs)
	}
}

// 固定点：多层调用链的 ReturnSource 与约束应逐轮传播。
func TestRegionSummaryFixedPoint(t *testing.T) {
	m := nir.NewModule("t")
	// id(xs) -> xs
	id := nir.NewFunction("id", "[]i64")
	id.Params = []nir.Param{{Name: "xs", Type: "[]i64"}}
	ib := id.NewBlock("entry")
	x := &nir.VirtualRegister{ID: 1}
	ib.AddInst(&nir.ValRefInst{Result: x, Name: "xs", Typ: "[]i64"})
	ib.SetTerminator(&nir.ReturnInst{Val: x})
	m.AddFunction(id)
	// wrap(xs) -> id(xs)
	wrap := nir.NewFunction("wrap", "[]i64")
	wrap.Params = []nir.Param{{Name: "xs", Type: "[]i64"}}
	wb := wrap.NewBlock("entry")
	wx := &nir.VirtualRegister{ID: 2}
	wr := &nir.VirtualRegister{ID: 3}
	wb.AddInst(&nir.ValRefInst{Result: wx, Name: "xs", Typ: "[]i64"})
	wb.AddInst(&nir.CallInst{Result: wr, Func: "id", Args: []nir.Value{wx}, RetType: "[]i64"})
	wb.SetTerminator(&nir.ReturnInst{Val: wr})
	m.AddFunction(wrap)
	// store(dst, xs) { dst.push(xs) }
	store := nir.NewFunction("store", "void")
	store.Params = []nir.Param{{Name: "dst", Type: "[]i64"}, {Name: "xs", Type: "[]i64"}}
	sb := store.NewBlock("entry")
	d := &nir.VirtualRegister{ID: 4}
	s := &nir.VirtualRegister{ID: 5}
	sb.AddInst(&nir.ValRefInst{Result: d, Name: "dst", Typ: "[]i64"})
	sb.AddInst(&nir.ValRefInst{Result: s, Name: "xs", Typ: "[]i64"})
	sb.AddInst(&nir.ArrPushInst{Arr: d, Val: s, ElemType: "i64"})
	sb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(store)
	// store2(dst, xs) { store(dst, xs) }
	store2 := nir.NewFunction("store2", "void")
	store2.Params = []nir.Param{{Name: "dst", Type: "[]i64"}, {Name: "xs", Type: "[]i64"}}
	s2b := store2.NewBlock("entry")
	d2 := &nir.VirtualRegister{ID: 6}
	s2 := &nir.VirtualRegister{ID: 7}
	s2b.AddInst(&nir.ValRefInst{Result: d2, Name: "dst", Typ: "[]i64"})
	s2b.AddInst(&nir.ValRefInst{Result: s2, Name: "xs", Typ: "[]i64"})
	s2b.AddInst(&nir.CallInst{Func: "store", Args: []nir.Value{d2, s2}, RetType: "void"})
	s2b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(store2)

	sums := computeRegionSummaries(m)
	if got := sums["wrap"]; got == nil || got.Return != RegionSrcParam || got.ReturnParam != 0 {
		t.Fatalf("wrap 经固定点应为 Param(0)，得到 %+v", got)
	}
	got := sums["store2"]
	if got == nil || len(got.Constraints) != 1 ||
		got.Constraints[0].SourceParam != 1 || got.Constraints[0].SinkParam != 0 {
		t.Fatalf("store2 的约束应组合为 Param(1)→Param(0)，得到 %+v", got)
	}
}

// 静态 region 新分配（字面量 Map / 非 arena 的 ArrNew）必须与「常量/全局
// 借用」区分：前者是新对象（所有权归调用方），后者是借用。
func TestRegionSummaryNewStaticVsStatic(t *testing.T) {
	m := nir.NewModule("t")
	// f() { a := arr.new(region=0); r> a } → NewStatic
	fa := nir.NewFunction("f", "[]i64")
	ba := fa.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	ba.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	ba.SetTerminator(&nir.ReturnInst{Val: av})
	m.AddFunction(fa)
	// h() { v := global.load g; r> v } → Static
	fh := nir.NewFunction("h", "[]i64")
	bh := fh.NewBlock("entry")
	gv := &nir.VirtualRegister{ID: 2}
	bh.AddInst(&nir.GlobalLoadInst{Result: gv, Name: "g", Typ: "[]i64"})
	bh.SetTerminator(&nir.ReturnInst{Val: gv})
	m.AddFunction(fh)

	sums := computeRegionSummaries(m)
	if s := sums["f"]; s == nil || s.Return != RegionSrcNewStatic {
		t.Fatalf("f summary = %+v，期望 NewStatic", s)
	}
	if s := sums["h"]; s == nil || s.Return != RegionSrcStatic {
		t.Fatalf("h summary = %+v，期望 Static", s)
	}
}
