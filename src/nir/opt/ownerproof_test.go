package niropt

import (
	"Nsoar/nir"
	"testing"
)

// buildOwnerModule 构造「被调方 + 调用方」两个函数：
// 被调方 fnName 的返回值由 retBuilder 构造（决定摘要 Return 来源），
// 调用方 main 里 `val s := fnName(arg)`。
func buildOwnerModule(t *testing.T, fnName string, retBuilder func(fn *nir.Function, b *nir.BasicBlock)) *OwnerProof {
	t.Helper()
	m := nir.NewModule("t")

	callee := nir.NewFunction(fnName, "i8*")
	callee.AddParam("arg", "[]i64")
	cb := callee.NewBlock("entry")
	retBuilder(callee, cb)
	m.AddFunction(callee)

	caller := nir.NewFunction("main", "void")
	mb := caller.NewBlock("entry")
	argVR := &nir.VirtualRegister{ID: 1}
	mb.AddInst(&nir.ValRefInst{Result: argVR, Name: "arg", Typ: "[]i64"})
	resVR := &nir.VirtualRegister{ID: 2}
	mb.AddInst(&nir.CallInst{Result: resVR, Func: fnName, Args: []nir.Value{argVR}, RetType: "i8*"})
	mb.AddInst(&nir.ValDeclInst{Name: "s", Typ: "i8*", Init: resVR})
	mb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(caller)

	return AnalyzeOwnerProof(m)
}

func TestOwnerProofFreshReturn(t *testing.T) {
	p := buildOwnerModule(t, "make", func(fn *nir.Function, b *nir.BasicBlock) {
		r := &nir.VirtualRegister{ID: 10}
		b.AddInst(&nir.StructNewInst{Result: r, Name: "S", RegionID: 1})
		b.SetTerminator(&nir.ReturnInst{Val: r})
	})
	if !p.Proven("main", "s") {
		t.Fatalf("新建返回值应判为唯一所有者，得到未知。findings=%v", p.Findings())
	}
	proven, _, _ := p.Summary()
	if proven == 0 {
		t.Fatalf("摘要统计应包含 Proven")
	}
}

func TestOwnerProofParamReturn(t *testing.T) {
	p := buildOwnerModule(t, "id", func(fn *nir.Function, b *nir.BasicBlock) {
		r := &nir.VirtualRegister{ID: 10}
		b.AddInst(&nir.ValRefInst{Result: r, Name: "arg", Typ: "[]i64"})
		b.SetTerminator(&nir.ReturnInst{Val: r})
	})
	if p.Proven("main", "s") {
		t.Fatalf("返回形参的值不得判为唯一所有者（可能是借用视图）")
	}
}

func TestOwnerProofUnknownCallee(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	r := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.CallInst{Result: r, Func: "lib.foreign", RetType: "i8*"})
	b.AddInst(&nir.ValDeclInst{Name: "s", Typ: "i8*", Init: r})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	p := AnalyzeOwnerProof(m)
	if p.Proven("main", "s") {
		t.Fatalf("未知被调方不得判为唯一所有者")
	}
}

func TestOwnerProofFreshCtorCall(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	h := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.CallInst{Result: h, Func: "nsoar_array_clone_new", RetType: "i64"})
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: h})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	p := AnalyzeOwnerProof(m)
	if !p.Proven("main", "xs") {
		t.Fatalf("深克隆运行时调用应判为唯一所有者")
	}
}

func TestOwnerProofLocalLiteral(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	a := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: a, ElemType: "i64", Size: &nir.ConstInt{Val: 3}})
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: a})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	p := AnalyzeOwnerProof(m)
	if !p.Proven("main", "xs") {
		t.Fatalf("本函数数组字面量应判为唯一所有者")
	}
}

func TestOwnerProofParamBinding(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	fn.AddParam("p", "[]i64")
	b := fn.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: v, Name: "p", Typ: "[]i64"})
	b.AddInst(&nir.ValDeclInst{Name: "q", Typ: "[]i64", Init: v})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	p := AnalyzeOwnerProof(m)
	if p.Proven("f", "q") {
		t.Fatalf("绑定形参不得判为唯一所有者")
	}
}

func TestOwnerProofShadowedNameIsUnknown(t *testing.T) {	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b1 := fn.NewBlock("if.then")
	a1 := &nir.VirtualRegister{ID: 1}
	b1.AddInst(&nir.ArrNewInst{Result: a1, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b1.AddInst(&nir.ValDeclInst{Name: "x", Typ: "[]i64", Init: a1})
	b1.SetTerminator(&nir.ReturnInst{})
	b2 := fn.NewBlock("else")
	a2 := &nir.VirtualRegister{ID: 2}
	b2.AddInst(&nir.ValRefInst{Result: a2, Name: "g", Typ: "[]i64"})
	b2.AddInst(&nir.ValDeclInst{Name: "x", Typ: "[]i64", Init: a2})
	b2.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	p := AnalyzeOwnerProof(m)
	if p.Proven("f", "x") {
		t.Fatalf("同名遮蔽且其中一个未证明时，整体必须按 Unknown 处理")
	}
}

// buildRoundTripModule 构造 `id(xs) { r> xs }`（返回形参）+ 调用方。
func buildRoundTripModule(t *testing.T, argIsFresh bool) *OwnerProof {
	t.Helper()
	m := nir.NewModule("t")

	id := nir.NewFunction("id", "[]i64")
	id.AddParam("xs", "[]i64")
	ib := id.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	ib.AddInst(&nir.ValRefInst{Result: v, Name: "xs", Typ: "[]i64"})
	ib.SetTerminator(&nir.ReturnInst{Val: v})
	m.AddFunction(id)

	fn := nir.NewFunction("main", "void")
	if !argIsFresh {
		fn.AddParam("outer", "[]i64")
	}
	b := fn.NewBlock("entry")
	var arg nir.Value
	if argIsFresh {
		a := &nir.VirtualRegister{ID: 1}
		b.AddInst(&nir.ArrNewInst{Result: a, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
		arg = a
	} else {
		pv := &nir.VirtualRegister{ID: 1}
		b.AddInst(&nir.ValRefInst{Result: pv, Name: "outer", Typ: "[]i64"})
		arg = pv
	}
	r := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.CallInst{Result: r, Func: "id", Args: []nir.Value{arg}, RetType: "[]i64"})
	b.AddInst(&nir.ValDeclInst{Name: "b", Typ: "[]i64", Init: r})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	return AnalyzeOwnerProof(m)
}

func TestOwnerProofOwnershipRoundTrip(t *testing.T) {
	p := buildRoundTripModule(t, true)
	if !p.Proven("main", "b") {
		t.Fatalf("实参独占且被调方原样返回时，返回值应判为唯一所有者。findings=%v", p.Findings())
	}
}

func TestOwnerProofRoundTripOfParamUnknown(t *testing.T) {
	p := buildRoundTripModule(t, false)
	if p.Proven("main", "b") {
		t.Fatalf("实参本身不是本函数新建时，往返不得判为唯一所有者")
	}
}

// 被调方返回静态 region 的新分配（RegionID=0 的字面量）同样是新建对象。
func TestOwnerProofNewStaticReturn(t *testing.T) {
	p := buildOwnerModule(t, "makeMap", func(fn *nir.Function, b *nir.BasicBlock) {
		r := &nir.VirtualRegister{ID: 10}
		b.AddInst(&nir.MapNewInst{Result: r, KeyType: "string", ValType: "i64"})
		b.SetTerminator(&nir.ReturnInst{Val: r})
	})
	if !p.Proven("main", "s") {
		t.Fatalf("静态 region 新分配的返回值应判为唯一所有者。findings=%v", p.Findings())
	}
}

// 多返回值（sret）：分量来自新建或「所有权往返」时应判为独占。
func TestOwnerProofMultiReturnComponents(t *testing.T) {
	m := nir.NewModule("t")

	pair := nir.NewFunction("pair", "void")
	pair.AddParam("__retptr", "i8*")
	pair.AddParam("a", "[]i64")
	pb := pair.NewBlock("entry")
	buf := &nir.VirtualRegister{ID: 1}
	pb.AddInst(&nir.ValRefInst{Result: buf, Name: "__retptr", Typ: "i8*"})
	fresh := &nir.VirtualRegister{ID: 2}
	pb.AddInst(&nir.ArrNewInst{Result: fresh, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	pb.AddInst(&nir.TupleSetInst{Buffer: buf, Index: 0, Val: fresh, Typ: "[]i64"})
	aref := &nir.VirtualRegister{ID: 3}
	pb.AddInst(&nir.ValRefInst{Result: aref, Name: "a", Typ: "[]i64"})
	pb.AddInst(&nir.TupleSetInst{Buffer: buf, Index: 1, Val: aref, Typ: "[]i64"})
	pb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(pair)

	main := nir.NewFunction("main", "void")
	mb := main.NewBlock("entry")
	bufv := &nir.VirtualRegister{ID: 1}
	mb.AddInst(&nir.AllocaInst{Result: bufv, Typ: "i8*"})
	arg := &nir.VirtualRegister{ID: 2}
	mb.AddInst(&nir.ArrNewInst{Result: arg, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	mb.AddInst(&nir.CallInst{Func: "pair", Args: []nir.Value{bufv, arg}, RetType: "void"})
	g0 := &nir.VirtualRegister{ID: 3}
	mb.AddInst(&nir.TupleGetInst{Result: g0, Buffer: bufv, Index: 0, Typ: "[]i64"})
	mb.AddInst(&nir.ValDeclInst{Name: "x", Typ: "[]i64", Init: g0})
	g1 := &nir.VirtualRegister{ID: 4}
	mb.AddInst(&nir.TupleGetInst{Result: g1, Buffer: bufv, Index: 1, Typ: "[]i64"})
	mb.AddInst(&nir.ValDeclInst{Name: "y", Typ: "[]i64", Init: g1})
	mb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(main)

	p := AnalyzeOwnerProof(m)
	if !p.Proven("main", "x") {
		t.Fatalf("新建分量应判为独占。findings=%v", p.Findings())
	}
	if !p.Proven("main", "y") {
		t.Fatalf("所有权往返分量应判为独占。findings=%v", p.Findings())
	}
}

// 字符串多返回值：callee 在 tuple.set 前 retain → 返回的是新 ARC 引用，独占。
func TestOwnerProofMultiReturnRetainedString(t *testing.T) {
	m := nir.NewModule("t")

	pair := nir.NewFunction("pair", "void")
	pair.AddParam("__retptr", "i8*")
	pair.AddParam("a", "string")
	pb := pair.NewBlock("entry")
	buf := &nir.VirtualRegister{ID: 1}
	pb.AddInst(&nir.ValRefInst{Result: buf, Name: "__retptr", Typ: "i8*"})
	aref := &nir.VirtualRegister{ID: 2}
	pb.AddInst(&nir.ValRefInst{Result: aref, Name: "a", Typ: "string"})
	pb.AddInst(&nir.CallInst{Func: "nsoar_string_retain", Args: []nir.Value{aref}, RetType: "void"})
	pb.AddInst(&nir.TupleSetInst{Buffer: buf, Index: 0, Val: aref, Typ: "string"})
	pb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(pair)

	main := nir.NewFunction("main", "void")
	mb := main.NewBlock("entry")
	bufv := &nir.VirtualRegister{ID: 1}
	mb.AddInst(&nir.AllocaInst{Result: bufv, Typ: "i8*"})
	lit := &nir.ConstString{Val: "s"}
	mb.AddInst(&nir.CallInst{Func: "pair", Args: []nir.Value{bufv, lit}, RetType: "void"})
	g0 := &nir.VirtualRegister{ID: 2}
	mb.AddInst(&nir.TupleGetInst{Result: g0, Buffer: bufv, Index: 0, Typ: "string"})
	mb.AddInst(&nir.ValDeclInst{Name: "s", Typ: "string", Init: g0})
	mb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(main)

	p := AnalyzeOwnerProof(m)
	if !p.Proven("main", "s") {
		t.Fatalf("callee retain 过的字符串分量应判为独占（新引用）。findings=%v", p.Findings())
	}
}

// try_scope 块值：`val slot []T = 0`（零占位）随后被 write 定值，
// 外层 `val a := slot` 应跟随写入判定独占。
func TestOwnerProofWriteDefinedSlot(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	slot := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValDeclInst{Name: "__try_scope_result", Typ: "[]i64", Init: &nir.ConstInt{Val: 0}})
	_ = slot
	arr := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 3}})
	b.AddInst(&nir.WriteInst{Name: "__try_scope_result", Val: arr})
	ref := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: ref, Name: "__try_scope_result", Typ: "[]i64"})
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: ref})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	p := AnalyzeOwnerProof(m)
	if !p.Proven("main", "a") {
		t.Fatalf("write 定值的 try_scope 产物槽应判为独占。findings=%v", p.Findings())
	}
}
