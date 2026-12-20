package niropt

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/semantic"
	"testing"
)

// buildOwnedCase 构造一个含单变量 x 的函数，并按需插入 DropInst。
func buildOwnedCase(t *testing.T, withDrop bool, mutate func(*semantic.NodeMarker)) []OwnershipViolation {
	t.Helper()
	arrDT := &core.DropType{Kind: core.DescArray, Elem: &core.DropType{Kind: core.DescScalar}}
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&nir.ValDeclInst{Name: "x", Typ: "[]i64"})
	if withDrop {
		b.AddInst(&nir.DropInst{VarName: "x", Val: &nir.VarRef{Name: "x"},
			Kind: core.DropArray, DropType: arrDT})
	}
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	mm := semantic.NewMemoryMarkers()
	id := core.NodeID(1)
	mk := &semantic.NodeMarker{
		NodeID:     id,
		VarName:    "x",
		FuncName:   "f",
		NeedDrop:   true,
		DropReason: semantic.DropScopeEnd,
		DropKind:   core.DropArray,
		DropType:   arrDT,
	}
	if mutate != nil {
		mutate(mk)
	}
	mm.Set(id, mk)
	return VerifyOwnedAccounting(m, mm, nil)
}

func TestOwnedAccountingMissingDrop(t *testing.T) {
	vs := buildOwnedCase(t, false, nil)
	if len(vs) != 1 {
		t.Fatalf("应有 1 条未释放报告，得到 %d: %v", len(vs), vs)
	}
	if vs[0].Var != "x" {
		t.Fatalf("报告变量应为 x，得到 %q", vs[0].Var)
	}
}

func TestOwnedAccountingWithDrop(t *testing.T) {
	if vs := buildOwnedCase(t, true, nil); len(vs) != 0 {
		t.Fatalf("已有 DropInst，不应报告：%v", vs)
	}
}

func TestOwnedAccountingMovedSkip(t *testing.T) {
	vs := buildOwnedCase(t, false, func(m *semantic.NodeMarker) { m.IsMoved = true })
	if len(vs) != 0 {
		t.Fatalf("已 move 的变量由新持有者释放，不应报告：%v", vs)
	}
}

func TestOwnedAccountingCapturedSkip(t *testing.T) {
	// 资源包装（sync.*）捕获按身份共享、NeedDrop=false：不释放。
	vs := buildOwnedCase(t, false, func(m *semantic.NodeMarker) {
		m.Captured = true
		m.NeedDrop = false
	})
	if len(vs) != 0 {
		t.Fatalf("不释放的资源包装捕获不应报告：%v", vs)
	}
}

// 普通拥有型值被闭包捕获：捕获时按值复制，源变量仍必须作用域收尾释放
// （S7 漏报会让每个被捕获对象永久泄漏）。
func TestOwnedAccountingCapturedMustDrop(t *testing.T) {
	vs := buildOwnedCase(t, false, func(m *semantic.NodeMarker) { m.Captured = true })
	if len(vs) != 1 {
		t.Fatalf("捕获的拥有型值未释放应报告，得到 %d: %v", len(vs), vs)
	}
}

func TestOwnedAccountingScalarSkip(t *testing.T) {
	scalar := &core.DropType{Kind: core.DescScalar}
	vs := buildOwnedCase(t, false, func(m *semantic.NodeMarker) { m.DropType = scalar })
	if len(vs) != 0 {
		t.Fatalf("纯标量无独立堆内容，不应报告：%v", vs)
	}
}

func TestOwnedAccountingOtherUnitSkip(t *testing.T) {
	vs := buildOwnedCase(t, false, func(m *semantic.NodeMarker) { m.FuncName = "other.fn" })
	if len(vs) != 0 {
		t.Fatalf("标记属于其它编译单元，不应报告：%v", vs)
	}
}

func TestOwnedAccountingStringDrop(t *testing.T) {
	strDT := &core.DropType{Kind: core.DescString}
	vs := buildOwnedCase(t, false, func(m *semantic.NodeMarker) {
		m.DropType = strDT
		m.DropKind = core.DropString
	})
	if len(vs) != 1 {
		t.Fatalf("字符串是独立堆内容（ARC），未释放必须报告，得到 %d", len(vs))
	}
}

func TestOwnedAccountingRegionBodyArrayStillReported(t *testing.T) {
	// 区域继承值（RegionBody=true）里的数组本体在静态 region，不随帧回滚：
	// 跳过释放 = 泄漏，必须报告。
	arrDT := &core.DropType{Kind: core.DescArray, Elem: &core.DropType{Kind: core.DescScalar}}
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&nir.ValDeclInst{Name: "s", Typ: "S", RegionBody: true})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	mm := semantic.NewMemoryMarkers()
	id := core.NodeID(9)
	mm.Set(id, &semantic.NodeMarker{
		NodeID:     id,
		VarName:    "s",
		FuncName:   "f",
		NeedDrop:   true,
		DropReason: semantic.DropScopeEnd,
		DropKind:   core.DropStruct,
		DropType:   arrDT,
	})
	if vs := VerifyOwnedAccounting(m, mm, nil); len(vs) != 1 {
		t.Fatalf("区域继承值的容器字段未释放应报告，得到 %d", len(vs))
	}
}

// 标记完整性：新建拥有型对象的 val 绑定没有任何归属标记 → 必须报告。
func TestOwnedAccountingUnmarkedAllocation(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: av})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	mm := semantic.NewMemoryMarkers()
	vs := VerifyOwnedAccounting(m, mm, nil)
	found := false
	for _, v := range vs {
		if v.Var == "xs" && v.Kind == "fresh" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未标记的新建分配应报告，得到 %v", vs)
	}
}

// 已标记（NeedAlloc）的新建分配不应触发标记完整性规则。
func TestOwnedAccountingMarkedAllocation(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: av})
	b.AddInst(&nir.ScopeEndInst{Label: "exit", Vars: []string{"xs"}})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	arrDT := &core.DropType{Kind: core.DescArray, Elem: &core.DropType{Kind: core.DescScalar}}
	b.AddInst(&nir.DropInst{VarName: "xs", Val: &nir.VarRef{Name: "xs"},
		Kind: core.DropArray, DropType: arrDT})
	mm := semantic.NewMemoryMarkers()
	mm.Set(1, &semantic.NodeMarker{NodeID: 1, VarName: "xs", FuncName: "f",
		NeedAlloc: true, NeedDrop: true, DropReason: semantic.DropScopeEnd,
		DropKind: core.DropArray, DropType: arrDT, Ownership: semantic.OwnOnStack, OwnershipSet: true})
	if vs := VerifyOwnedAccounting(m, mm, nil); len(vs) != 0 {
		t.Fatalf("已标记且已释放的分配不应报告：%v", vs)
	}
}

// 标记名可能是短名（"Error"），NIR 函数名带包前缀（core.Diagnostics.Error）。
func TestOwnedAccountingShortMarkerFuncName(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("core.Diagnostics.Error", "void")
	b := fn.NewBlock("entry")
	sv := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StructNewInst{Result: sv, Name: "DiagItem", RegionID: 1})
	b.AddInst(&nir.ValDeclInst{Name: "it", Typ: "DiagItem", Init: sv})
	b.AddInst(&nir.ScopeEndInst{Label: "exit", Vars: []string{"it"}})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	dt := &core.DropType{Kind: core.DescStruct}
	mm := semantic.NewMemoryMarkers()
	mm.Set(1, &semantic.NodeMarker{NodeID: 1, VarName: "it", FuncName: "Error",
		NeedAlloc: true, NeedDrop: true, DropReason: semantic.DropScopeEnd,
		DropKind: core.DropStruct, DropType: dt, Ownership: semantic.OwnOnHeap, OwnershipSet: true})
	b.AddInst(&nir.DropInst{VarName: "it", Val: &nir.VarRef{Name: "it"}, Kind: core.DropStruct, DropType: dt})
	vs := VerifyOwnedAccounting(m, mm, nil)
	if len(vs) != 0 {
		t.Fatalf("短名标记应能解析到带包前缀的 NIR 函数：%v", vs)
	}
}

// 特化体（Map_i64_i64_dyn）的分配标记按来源特化名（Map_i64_i64）记录，键映射后不算漏标。
func TestOwnedAccountingSpecializationMapping(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("Map_i64_i64_dyn", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.ValDeclInst{Name: "out", Typ: "[]i64", Init: av})
	b.AddInst(&nir.ValRefInst{Result: &nir.VirtualRegister{ID: 2}, Name: "out", Typ: "[]i64"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	m.SetMarkerFuncName("Map_i64_i64_dyn", "Map_i64_i64")

	mm := semantic.NewMemoryMarkers()
	mm.Set(1, &semantic.NodeMarker{NodeID: 1, VarName: "out", FuncName: "Map_i64_i64",
		NeedAlloc: true, IsMoved: true, Ownership: semantic.OwnOnHeap, OwnershipSet: true})
	if vs := VerifyOwnedAccounting(m, mm, nil); len(vs) != 0 {
		t.Fatalf("特化体的分配标记经键映射后不应报漏标：%v", vs)
	}
}

// R4：未绑定的新建拥有型对象只被只读使用 → 临时值泄漏。
func TestOwnedAccountingTempReadOnlyLeak(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 2}, Arr: av})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	mm := semantic.NewMemoryMarkers()
	vs := VerifyOwnedAccounting(m, mm, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "temp" {
			found = true
		}
	}
	if !found {
		t.Fatalf("只读使用的临时数组应报告泄漏：%v", vs)
	}
}

// R4：临时对象作为调用实参/返回值即视为被转移（保守，不误报）。
func TestOwnedAccountingTempTransferred(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	b.AddInst(&nir.CallInst{Func: "use", Args: []nir.Value{av}, RetType: "void"})
	bv := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ArrNewInst{Result: bv, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	b.SetTerminator(&nir.ReturnInst{Val: bv})
	m.AddFunction(fn)
	mm := semantic.NewMemoryMarkers()
	for _, v := range VerifyOwnedAccounting(m, mm, nil) {
		if v.Kind == "temp" {
			t.Fatalf("被转移的临时对象不应报告：%v", v)
		}
	}
}

// R4：临时对象只作为克隆源不算转移（克隆不消费源）。
func TestOwnedAccountingTempCloneSource(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	cv := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.CallInst{Result: cv, Func: "nsoar_array_clone_new",
		Args: []nir.Value{av, &nir.ConstInt{Val: 2}}, RetType: "i64"})
	b.AddInst(&nir.CallInst{Func: "use", Args: []nir.Value{cv}, RetType: "void"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	mm := semantic.NewMemoryMarkers()
	found := false
	for _, v := range VerifyOwnedAccounting(m, mm, nil) {
		if v.Kind == "temp" && v.Var == "v1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("只作为克隆源的临时数组应报告泄漏")
	}
}

// R4：作用域 arena 分配由 region 回滚回收，不算临时泄漏。
func TestOwnedAccountingTempArenaExempt(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	av := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: av, ElemType: "i64", Size: &nir.ConstInt{Val: 2}, RegionID: 1})
	b.AddInst(&nir.ArrLenInst{Result: &nir.VirtualRegister{ID: 2}, Arr: av})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	mm := semantic.NewMemoryMarkers()
	for _, v := range VerifyOwnedAccounting(m, mm, nil) {
		if v.Kind == "temp" {
			t.Fatalf("arena 分配的临时数组不应报告：%v", v)
		}
	}
}

// R5（fail-closed）：释放义务按**类型事实**推导，不采信语义层的 NeedDrop。
//
// 场景（2026-12-21 的真实泄漏）：区域继承函数返回含 `[]i64` 字段的结构体。
// 语义层曾把 `NeedDrop` 判成 false（`dropTypeNeedsRelease` 只看「堆内容」，
// 对纯标量元素数组返回 false）→ R1 的 `if !marker.NeedDrop { continue }`
// 直接跳过整条变量 → 泄漏被静默放行（回退该修复后探针仍 rc=0）。
//
// R5 独立于 NeedDrop：类型的 DropType 说「含独立堆内容/容器本体」、变量
// 又没被 move/捕获/借用、也没出现在任何释放点 → 报错。
func TestOwnedAccountingTypeBasedCoverageIgnoresNeedDrop(t *testing.T) {
	// 结构体含一个标量元素数组字段（本体是静态 region 的独立分配）。
	arrDT := &core.DropType{Kind: core.DescArray, Elem: &core.DropType{Kind: core.DescScalar}}
	treeDT := &core.DropType{Kind: core.DescStruct, Fields: []*core.DropType{arrDT}}

	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&nir.ValDeclInst{Name: "t", Typ: "Tree"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	mm := semantic.NewMemoryMarkers()
	id := core.NodeID(7)
	mm.Set(id, &semantic.NodeMarker{
		NodeID:   id,
		VarName:  "t",
		FuncName: "f",
		// 关键：语义层判错成「不需要释放」。
		NeedDrop:   false,
		DropKind:   core.DropStruct,
		DropType:   treeDT,
		Ownership:  semantic.OwnInCalleeRegion,
		OwnershipSet: true,
	})
	vs := VerifyOwnedAccounting(m, mm, nil)
	found := false
	for _, v := range vs {
		if v.Var == "t" {
			found = true
		}
	}
	if !found {
		t.Fatalf("类型含容器本体但无任何释放点（NeedDrop=false 是语义层判错）→ R5 必须报错；得到 %v", vs)
	}
}

// R5 不误报：类型不含独立堆内容（纯标量结构体）时无需释放点。
func TestOwnedAccountingTypeBasedCoverageScalarStructExempt(t *testing.T) {
	scalarDT := &core.DropType{Kind: core.DescScalar}
	pointDT := &core.DropType{Kind: core.DescStruct, Fields: []*core.DropType{scalarDT}}

	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&nir.ValDeclInst{Name: "p", Typ: "Point"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	mm := semantic.NewMemoryMarkers()
	id := core.NodeID(8)
	mm.Set(id, &semantic.NodeMarker{
		NodeID: id, VarName: "p", FuncName: "f",
		DropType: pointDT, Ownership: semantic.OwnOnStack, OwnershipSet: true,
	})
	for _, v := range VerifyOwnedAccounting(m, mm, nil) {
		if v.Var == "p" {
			t.Fatalf("纯标量结构体不应报 R5：%v", v)
		}
	}
}

// R5 不误报：已 move 的变量（所有权在接收方）不要求释放点。
func TestOwnedAccountingTypeBasedCoverageMovedExempt(t *testing.T) {
	arrDT := &core.DropType{Kind: core.DescArray, Elem: &core.DropType{Kind: core.DescScalar}}
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	mm := semantic.NewMemoryMarkers()
	id := core.NodeID(9)
	mm.Set(id, &semantic.NodeMarker{
		NodeID: id, VarName: "xs", FuncName: "f",
		DropType: arrDT, IsMoved: true, DropReason: semantic.DropMove,
	})
	for _, v := range VerifyOwnedAccounting(m, mm, nil) {
		if v.Var == "xs" {
			t.Fatalf("已 move 的变量不应报 R5：%v", v)
		}
	}
}
