package niropt

import (
	"Nsoar/nir"
	"testing"
)

// S8-A 阶段 1 的令牌闭合证明单测：不依赖语义标记，只看 NIR 里的真实指令。

func newLeakTestModule(fn *nir.Function) *nir.Module {
	m := nir.NewModule("main")
	m.StructHandles = true
	m.AddFunction(fn)
	return m
}

func TestLeakClosureFlagsUnsunkTemp(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	vr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: vr, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	lenVR := &nir.VirtualRegister{ID: 2}
	// 只读使用（长度）不消费令牌。
	b.AddInst(&nir.ArrLenInst{Result: lenVR, Arr: vr})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	if len(vs) != 1 || vs[0].Kind != "L1" {
		t.Fatalf("应报告 1 条 L1，实际 %v", vs)
	}
}

func TestLeakClosureAcceptsDrop(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	vr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: vr, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: vr})
	b.AddInst(&nir.DropInst{Val: &nir.VarRef{Name: "xs"}, VarName: "xs", Kind: "array"})
	b.SetTerminator(&nir.ReturnInst{})

	if vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil); len(vs) != 0 {
		t.Fatalf("已 drop 的数组不应报泄漏，实际 %v", vs)
	}
}

func TestLeakClosureOwnedParamMustBeConsumed(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	fn.AddParam("xs", "[]i64")
	fn.Params[0].Owned = true
	b := fn.NewBlock("entry")
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	if len(vs) != 1 || vs[0].Kind != "L4" {
		t.Fatalf("拥有型形参未消费应报 L4，实际 %v", vs)
	}
}

func TestLeakClosureOwnedParamDropAccepted(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	fn.AddParam("xs", "[]i64")
	fn.Params[0].Owned = true
	b := fn.NewBlock("entry")
	pv := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: pv, Name: "xs", Typ: "[]i64"})
	b.AddInst(&nir.ValDeclInst{Name: "__mut_param_xs", Typ: "[]i64", Init: pv})
	b.AddInst(&nir.DropInst{Val: &nir.VarRef{Name: "__mut_param_xs"}, VarName: "__mut_param_xs", Kind: "array"})
	b.SetTerminator(&nir.ReturnInst{})

	if vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil); len(vs) != 0 {
		t.Fatalf("拥有型形参已释放不应报错，实际 %v", vs)
	}
}

func TestLeakClosureReturnMustCarryToken(t *testing.T) {
	fn := nir.NewFunction("f", "[]i64")
	b := fn.NewBlock("entry")
	b.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	if len(vs) != 1 || vs[0].Kind != "L5" {
		t.Fatalf("拥有型返回类型返回非令牌应报 L5，实际 %v", vs)
	}
}

func TestLeakClosureOwnedArgTransferAccepted(t *testing.T) {
	callee := nir.NewFunction("g", "void")
	callee.AddParam("ys", "[]i64")
	callee.Params[0].Owned = true
	callee.NewBlock("entry").SetTerminator(&nir.ReturnInst{})

	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	vr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: vr, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
	b.AddInst(&nir.CallInst{Func: "g", Args: []nir.Value{vr}, RetType: "void", ArgOwned: []bool{true}})
	b.SetTerminator(&nir.ReturnInst{})

	m := newLeakTestModule(fn)
	m.AddFunction(callee)
	vs := VerifyLeakClosure(m, nil, nil, nil)
	// 被调方 g 的拥有型形参自身未消费 → 应有 1 条 L4（属于 g），
	// 但 f 里的数组令牌已转移，不应再报 L1。
	for _, v := range vs {
		if v.Func == "f" && v.Kind == "L1" {
			t.Fatalf("已作为拥有型实参转移的令牌不应报 L1：%v", v)
		}
	}
}

// 表达式结果槽：臂值写入隐藏槽、绑定变量从槽读、作用域结束 drop 绑定变量。
// 令牌沿 Write → 槽 → ValRef → 绑定变量 → DropInst 传递，必须判为闭合
// （enum/46 match 表达式值结构体实测误报）。
func TestLeakClosureExprResultSlot(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	arm := fn.NewBlock("arm")
	merge := fn.NewBlock("merge")
	entry.AddInst(&nir.ValDeclInst{Name: "__match_result_1", Typ: "P", IsMut: true})
	entry.SetTerminator(&nir.BranchInst{Target: arm})
	sv := &nir.VirtualRegister{ID: 2}
	arm.AddInst(&nir.StructNewInst{Result: sv, Name: "P"})
	arm.AddInst(&nir.WriteInst{Name: "__match_result_1", Val: sv})
	arm.SetTerminator(&nir.BranchInst{Target: merge})
	rv := &nir.VirtualRegister{ID: 3}
	merge.AddInst(&nir.ValRefInst{Result: rv, Name: "__match_result_1", Typ: "P"})
	merge.AddInst(&nir.ValDeclInst{Name: "p", Typ: "P", Init: rv})
	merge.AddInst(&nir.DropInst{Val: &nir.VarRef{Name: "p"}, VarName: "p", Kind: "struct"})
	merge.SetTerminator(&nir.ReturnInst{})

	if vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil); len(vs) != 0 {
		t.Fatalf("结果槽→绑定→drop 应闭合，实际 %v", vs)
	}
}

// ---- 阶段 2：前向 must-liveness ----

// 条件释放：只在一个分支 drop，另一分支直接返回 → 存在泄漏路径（L1）。
func TestLeakFlowConditionalDropStillLeaks(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	dropB := fn.NewBlock("drop")
	exitB := fn.NewBlock("exit")
	x := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ArrNewInst{Result: x, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	entry.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: x})
	entry.SetTerminator(&nir.CondBranchInst{Cond: &nir.ConstInt{Val: 1}, ThenBlock: dropB, ElseBlock: exitB})
	dropB.AddInst(&nir.DropInst{VarName: "xs", Kind: "array"})
	dropB.SetTerminator(&nir.ReturnInst{})
	exitB.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	if len(vs) != 1 || vs[0].Kind != "L1" {
		t.Fatalf("只在一个分支释放应报 L1（泄漏路径），实际 %v", vs)
	}
}

// 消费后再使用（悬垂）：drop 之后仍读取变量。
func TestLeakFlowUseAfterConsume(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	x := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: x, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: x})
	b.AddInst(&nir.DropInst{VarName: "xs", Kind: "array"})
	v := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: v, Name: "xs", Typ: "[]i64"})
	l := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ArrLenInst{Result: l, Arr: v})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, x := range vs {
		if x.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("消费后再使用应报 L2，实际 %v", vs)
	}
}

// 重绑丢失：覆盖仍存活的令牌（未先 drop/转移）→ L1。
func TestLeakFlowRebindLosesLiveToken(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	t1 := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: t1, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: t1, IsMut: true})
	t2 := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ArrNewInst{Result: t2, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.WriteInst{Name: "xs", Val: t2})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	if len(vs) == 0 {
		t.Fatalf("重绑覆盖存活令牌应报 L1，实际 %v", vs)
	}
}

// 字段搬出并返回：宿主字段的令牌随返回值交出，应闭合。
func TestLeakFlowFieldMoveReturnAccepted(t *testing.T) {
	fn := nir.NewFunction("f", "[]i64")
	b := fn.NewBlock("entry")
	obj := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "Box"})
	b.AddInst(&nir.ValDeclInst{Name: "b", Typ: "Box", Init: obj})
	arr := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	o1 := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: o1, Name: "b", Typ: "Box"})
	b.AddInst(&nir.StructSetInst{Obj: o1, Field: "items", Val: arr, FieldType: "[]i64"})
	o2 := &nir.VirtualRegister{ID: 4}
	b.AddInst(&nir.ValRefInst{Result: o2, Name: "b", Typ: "Box"})
	g := &nir.VirtualRegister{ID: 5}
	b.AddInst(&nir.StructGetInst{Result: g, Obj: o2, Field: "items", FieldType: "[]i64"})
	o3 := &nir.VirtualRegister{ID: 6}
	b.AddInst(&nir.ValRefInst{Result: o3, Name: "b", Typ: "Box"})
	b.AddInst(&nir.StructSetInst{Obj: o3, Field: "items", Val: &nir.ConstInt{Val: 0}, FieldType: "[]i64"})
	// 翻译器在搬出后立即析构宿主（字段已置零，只释放本体/其余字段）。
	b.AddInst(&nir.DropInst{VarName: "b", Kind: "struct"})
	b.SetTerminator(&nir.ReturnInst{Val: g})

	m := newLeakTestModule(fn)
	vs := VerifyLeakClosure(m, nil, nil, nil)
	for _, v := range vs {
		if v.Kind == "L1" || v.Kind == "L5" {
			t.Fatalf("字段搬出返回应闭合，实际 %v", vs)
		}
	}
}

// 字段搬出后不消费返回值 → 提取值泄漏（L1）。
func TestLeakFlowFieldMoveLeakDetected(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	obj := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "Box"})
	b.AddInst(&nir.ValDeclInst{Name: "b", Typ: "Box", Init: obj})
	arr := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	o1 := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: o1, Name: "b", Typ: "Box"})
	b.AddInst(&nir.StructSetInst{Obj: o1, Field: "items", Val: arr, FieldType: "[]i64"})
	o2 := &nir.VirtualRegister{ID: 4}
	b.AddInst(&nir.ValRefInst{Result: o2, Name: "b", Typ: "Box"})
	g := &nir.VirtualRegister{ID: 5}
	b.AddInst(&nir.StructGetInst{Result: g, Obj: o2, Field: "items", FieldType: "[]i64"})
	o3 := &nir.VirtualRegister{ID: 6}
	b.AddInst(&nir.ValRefInst{Result: o3, Name: "b", Typ: "Box"})
	b.AddInst(&nir.StructSetInst{Obj: o3, Field: "items", Val: &nir.ConstInt{Val: 0}, FieldType: "[]i64"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "L1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("搬出的字段未消费应报 L1，实际 %v", vs)
	}
}

// mut 形参整体赋值 = 交还调用方：不是泄漏，也不是悬垂。
func TestLeakFlowMutParamOutAccepted(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	fn.AddMutParam("xs", "[]i64")
	b := fn.NewBlock("entry")
	fresh := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: fresh, ElemType: "i64", Size: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.ValDeclInst{Name: "fresh", Typ: "[]i64", Init: fresh})
	v := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: v, Name: "fresh", Typ: "[]i64"})
	b.AddInst(&nir.WriteInst{Name: "xs", Val: v})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	if len(vs) != 0 {
		t.Fatalf("mut 形参写回应闭合，实际 %v", vs)
	}
}

// ---- 字符串 L2（2026-11-27）----
//
// 字符串令牌默认不做 L2（别名经字段/容器流转时静态归因不可靠）；只有
// **未逃逸**的字符串（未 retain、未存入宿主、未返回、未作为拥有型实参）
// 才判「释放后再用/再次释放」。

func stringTokFn() (*nir.Function, *nir.BasicBlock, *nir.VirtualRegister) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	s := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StrNewInst{Result: s, Lit: "x"})
	b.AddInst(&nir.ValDeclInst{Name: "s", Typ: "string", Init: s})
	return fn, b, s
}

func stringRelease(b *nir.BasicBlock) {
	b.AddInst(&nir.CallInst{Func: "nsoar_string_release",
		Args: []nir.Value{&nir.VarRef{Name: "s"}}, RetType: "void"})
}

func TestLeakFlowStringUseAfterRelease(t *testing.T) {
	fn, b, _ := stringTokFn()
	stringRelease(b)
	v := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: v, Name: "s", Typ: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_byte_at",
		Args: []nir.Value{v}, RetType: "i64"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, x := range vs {
		if x.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未逃逸字符串释放后再用应报 L2，实际 %v", vs)
	}
}

func TestLeakFlowStringTempUseAfterRelease(t *testing.T) {
	// 临时字符串自身的引用 release 后再用 → L2（编译器内部的 release
	// 与使用点顺序错乱就是真实悬垂；不再用「逃逸」豁免掩盖）。
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	s := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StrNewInst{Result: s, Lit: "x"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_release",
		Args: []nir.Value{s}, RetType: "void"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_byte_at",
		Args: []nir.Value{s}, RetType: "i64"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, x := range vs {
		if x.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("临时字符串释放后再用应报 L2，实际 %v", vs)
	}
}

func TestLeakFlowStringDoubleRelease(t *testing.T) {
	fn, b, _ := stringTokFn()
	stringRelease(b)
	stringRelease(b)
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, x := range vs {
		if x.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未逃逸字符串重复释放应报 L2，实际 %v", vs)
	}
}

// 字符串字段以 retain 副本存入宿主后，源绑定仍持有自己的引用；作用域
// drop 平衡它，不应报 L1/L2（2026-11-27 别名令牌回归）。
func TestLeakStringFieldCopyKeepsBinding(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	s := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StrNewInst{Result: s, Lit: "x"})
	b.AddInst(&nir.ValDeclInst{Name: "qs", Typ: "string", Init: s})
	obj := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "Int"})
	b.AddInst(&nir.ValDeclInst{Name: "obj", Typ: "Int", Init: obj})
	r := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: r, Name: "qs", Typ: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_retain", Args: []nir.Value{r}, RetType: "void"})
	b.AddInst(&nir.StructSetInst{Obj: obj, Field: "digits", Val: r, FieldType: "string"})
	b.AddInst(&nir.DropInst{VarName: "qs", Kind: "string"})
	b.AddInst(&nir.DropInst{VarName: "obj", Kind: "struct"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	for _, v := range vs {
		if v.Func == "f" && (v.Kind == "L1" || v.Kind == "L2") {
			t.Fatalf("字段副本存宿主不应报泄漏/双重释放：%v", v)
		}
	}
}

// 调用返回的新字符串绑定 → retain 副本存字段 → 作用域 drop：应闭合。
func TestLeakStringCallBindingFieldCopy(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	call := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.CallInst{Result: call, Func: "mk", RetType: "string"})
	b.AddInst(&nir.ValDeclInst{Name: "qs", Typ: "string", Init: call})
	obj := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "Int"})
	b.AddInst(&nir.ValDeclInst{Name: "obj", Typ: "Int", Init: obj})
	r := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: r, Name: "qs", Typ: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_retain", Args: []nir.Value{r}, RetType: "void"})
	b.AddInst(&nir.StructSetInst{Obj: obj, Field: "digits", Val: r, FieldType: "string"})
	b.AddInst(&nir.DropInst{VarName: "qs", Kind: "string"})
	b.AddInst(&nir.DropInst{VarName: "obj", Kind: "struct"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	for _, v := range vs {
		if v.Kind == "L1" || v.Kind == "L2" {
			t.Fatalf("调用结果副本存字段不应报泄漏/双重释放：%v", v)
		}
	}
}

// 字段借用绑定（翻译器 retain 副本）获得独立别名令牌：作用域 drop 后
// 再使用 → L2（2026-11-27 字符串别名模型）。
func TestLeakFlowStringAliasBindingUseAfterDrop(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	obj := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "Box"})
	b.AddInst(&nir.ValDeclInst{Name: "obj", Typ: "Box", Init: obj})
	g := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StructGetInst{Result: g, Obj: obj, Field: "name", FieldType: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_retain", Args: []nir.Value{g}, RetType: "void"})
	b.AddInst(&nir.ValDeclInst{Name: "alias", Typ: "string", Init: g})
	b.AddInst(&nir.DropInst{VarName: "alias", Kind: "string"})
	u := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: u, Name: "alias", Typ: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_byte_at", Args: []nir.Value{u}, RetType: "i64"})
	b.AddInst(&nir.DropInst{VarName: "obj", Kind: "struct"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("字段别名绑定释放后再用应报 L2，实际 %v", vs)
	}
}

// 别名绑定未释放 → 出口 L1（绑定持有自己的引用）。
func TestLeakFlowStringAliasBindingLeak(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	obj := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StructNewInst{Result: obj, Name: "Box"})
	b.AddInst(&nir.ValDeclInst{Name: "obj", Typ: "Box", Init: obj})
	g := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StructGetInst{Result: g, Obj: obj, Field: "name", FieldType: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_retain", Args: []nir.Value{g}, RetType: "void"})
	b.AddInst(&nir.ValDeclInst{Name: "alias", Typ: "string", Init: g})
	b.AddInst(&nir.DropInst{VarName: "obj", Kind: "struct"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "L1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("别名绑定未释放应报 L1，实际 %v", vs)
	}
}

// 循环体内定义 → 释放 → 使用：L2 不再因 loopAlloc 豁免而漏报。
func TestLeakFlowLoopTokenUseAfterRelease(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	entry.SetTerminator(&nir.BranchInst{Target: body})
	s := &nir.VirtualRegister{ID: 1}
	body.AddInst(&nir.StrNewInst{Result: s, Lit: "x"})
	body.AddInst(&nir.ValDeclInst{Name: "y", Typ: "string", Init: s})
	body.AddInst(&nir.CallInst{Func: "nsoar_string_release",
		Args: []nir.Value{&nir.VarRef{Name: "y"}}, RetType: "void"})
	u := &nir.VirtualRegister{ID: 2}
	body.AddInst(&nir.ValRefInst{Result: u, Name: "y", Typ: "string"})
	body.AddInst(&nir.CallInst{Func: "nsoar_string_byte_at",
		Args: []nir.Value{u}, RetType: "i64"})
	body.SetTerminator(&nir.CondBranchInst{Cond: &nir.ConstInt{Val: 0}, ThenBlock: body, ElseBlock: exit})
	exit.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("循环令牌释放后再用应报 L2，实际 %v", vs)
	}
}

// 循环自更新 `x = f(x)`：同一定义点的上一轮值被释放、当前轮值写入同一
// 变量 —— 不是消费后再用（retain/release 平衡）。
func TestLeakFlowLoopSelfUpdateNoL2(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	entry.SetTerminator(&nir.BranchInst{Target: body})
	v := &nir.VirtualRegister{ID: 1}
	body.AddInst(&nir.StrNewInst{Result: v, Lit: "x"})
	body.AddInst(&nir.ValDeclInst{Name: "x", Typ: "string", Init: v, IsMut: true})
	r := &nir.VirtualRegister{ID: 2}
	body.AddInst(&nir.ValRefInst{Result: r, Name: "x", Typ: "string"})
	body.AddInst(&nir.CallInst{Func: "nsoar_string_release",
		Args: []nir.Value{r}, RetType: "void"})
	body.AddInst(&nir.WriteInst{Name: "x", Val: v})
	body.SetTerminator(&nir.CondBranchInst{Cond: &nir.ConstInt{Val: 0}, ThenBlock: body, ElseBlock: exit})
	exit.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	for _, x := range vs {
		if x.Kind == "L2" {
			t.Fatalf("循环自更新不应报 L2：%v", x)
		}
	}
}

// 循环内一条分支 release、另一条分支 use：汇合状态 live|dead，令牌级
// 判定会保守跳过；路径敏感的 release→use 可达性检查必须报 L2。
func TestLeakFlowLoopBranchReleaseThenUse(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	rel := fn.NewBlock("rel")
	join := fn.NewBlock("join")
	exit := fn.NewBlock("exit")
	entry.SetTerminator(&nir.BranchInst{Target: body})
	v := &nir.VirtualRegister{ID: 1}
	body.AddInst(&nir.StrNewInst{Result: v, Lit: "x"})
	body.AddInst(&nir.ValDeclInst{Name: "x", Typ: "string", Init: v, IsMut: true})
	body.SetTerminator(&nir.CondBranchInst{Cond: &nir.ConstInt{Val: 1}, ThenBlock: rel, ElseBlock: join})
	rel.AddInst(&nir.CallInst{Func: "nsoar_string_release",
		Args: []nir.Value{&nir.VarRef{Name: "x"}}, RetType: "void"})
	rel.SetTerminator(&nir.BranchInst{Target: join})
	u := &nir.VirtualRegister{ID: 2}
	join.AddInst(&nir.ValRefInst{Result: u, Name: "x", Typ: "string"})
	join.AddInst(&nir.CallInst{Func: "nsoar_string_byte_at", Args: []nir.Value{u}, RetType: "i64"})
	join.SetTerminator(&nir.CondBranchInst{Cond: &nir.ConstInt{Val: 0}, ThenBlock: body, ElseBlock: exit})
	exit.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, x := range vs {
		if x.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("循环分支 release 后的 use 应报 L2，实际 %v", vs)
	}
}

// 宿主字段释放（drop_desc(StructGet host.f)）后、重绑前读取同一字段 → L2。
func TestLeakFlowFieldReleaseThenRead(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	host := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StructNewInst{Result: host, Name: "Box"})
	b.AddInst(&nir.ValDeclInst{Name: "host", Typ: "Box", Init: host})
	g1 := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StructGetInst{Result: g1, Obj: host, Field: "name", FieldType: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_drop_desc",
		Args:    []nir.Value{g1, &nir.ConstCString{Val: "s"}, &nir.ConstCString{Val: ""}},
		RetType: "void"})
	g2 := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.StructGetInst{Result: g2, Obj: host, Field: "name", FieldType: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_byte_at",
		Args: []nir.Value{g2}, RetType: "i64"})
	b.AddInst(&nir.StructSetInst{Obj: host, Field: "name", Val: &nir.ConstInt{Val: 0}, FieldType: "string"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "L2" && v.Var == "name" {
			found = true
		}
	}
	if !found {
		t.Fatalf("字段释放后重绑前读取应报 L2，实际 %v", vs)
	}
}

// 正常的字段覆盖（drop → StructSet，无中间读取）不应误报。
func TestLeakFlowFieldOverwriteAccepted(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	host := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StructNewInst{Result: host, Name: "Box"})
	b.AddInst(&nir.ValDeclInst{Name: "host", Typ: "Box", Init: host})
	g1 := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StructGetInst{Result: g1, Obj: host, Field: "name", FieldType: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_drop_desc",
		Args:    []nir.Value{g1, &nir.ConstCString{Val: "s"}, &nir.ConstCString{Val: ""}},
		RetType: "void"})
	b.AddInst(&nir.StructSetInst{Obj: host, Field: "name", Val: &nir.ConstInt{Val: 0}, FieldType: "string"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	for _, v := range vs {
		if v.Kind == "L2" && v.Var == "name" {
			t.Fatalf("字段覆盖不应报 L2：%v", v)
		}
	}
}

// 裸别名（ptrtoint/inttoptr）消费后再用：令牌/路径检查都必须归因到绑定。
func TestLeakFlowStringRawAliasReleaseThenUse(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	s := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.StrNewInst{Result: s, Lit: "x"})
	b.AddInst(&nir.ValDeclInst{Name: "s", Typ: "string", Init: s})
	r := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: r, Name: "s", Typ: "string"})
	p := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.PtrToIntInst{Result: p, Ptr: r})
	q := &nir.VirtualRegister{ID: 4}
	b.AddInst(&nir.IntToPtrInst{Result: q, IntVal: p})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_release", Args: []nir.Value{q}, RetType: "void"})
	u := &nir.VirtualRegister{ID: 5}
	b.AddInst(&nir.ValRefInst{Result: u, Name: "s", Typ: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_byte_at", Args: []nir.Value{u}, RetType: "i64"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "L2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("裸别名释放后再用应报 L2，实际 %v", vs)
	}
}

// SABI：字符串返回路径必须交出拥有引用（统一 ABI 的机器检查）。
func TestSABIRejectsBorrowedReturn(t *testing.T) {
	fn := nir.NewFunction("f", "string")
	fn.AddParam("s", "string")
	b := fn.NewBlock("entry")
	r := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: r, Name: "s", Typ: "string"})
	b.SetTerminator(&nir.ReturnInst{Val: r})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, v := range vs {
		if v.Kind == "SABI" {
			found = true
		}
	}
	if !found {
		t.Fatalf("返回形参别名（未 retain）应报 SABI，实际 %v", vs)
	}
}

func TestSABIAcceptsRetainedAndFresh(t *testing.T) {
	// retain 副本后返回
	fn := nir.NewFunction("f", "string")
	fn.AddParam("s", "string")
	b := fn.NewBlock("entry")
	r := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: r, Name: "s", Typ: "string"})
	b.AddInst(&nir.CallInst{Func: "nsoar_string_retain", Args: []nir.Value{r}, RetType: "void"})
	b.SetTerminator(&nir.ReturnInst{Val: r})
	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	for _, v := range vs {
		if v.Kind == "SABI" {
			t.Fatalf("retain 副本返回不应报 SABI：%v", v)
		}
	}

	// 新构造直接返回
	fn2 := nir.NewFunction("g", "string")
	b2 := fn2.NewBlock("entry")
	s := &nir.VirtualRegister{ID: 2}
	b2.AddInst(&nir.StrNewInst{Result: s, Lit: "x"})
	b2.SetTerminator(&nir.ReturnInst{Val: s})
	vs2 := VerifyLeakClosure(newLeakTestModule(fn2), nil, nil, nil)
	for _, v := range vs2 {
		if v.Kind == "SABI" {
			t.Fatalf("新构造返回不应报 SABI：%v", v)
		}
	}
}

func TestSABIRejectsBorrowBuiltinCall(t *testing.T) {
	// 返回 StringFresh=false 的调用结果（如 map.get 视图）且未 retain。
	fn := nir.NewFunction("f", "string")
	b := fn.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.CallInst{Result: v, Func: "map.get", RetType: "string"})
	b.SetTerminator(&nir.ReturnInst{Val: v})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	found := false
	for _, x := range vs {
		if x.Kind == "SABI" {
			found = true
		}
	}
	if !found {
		t.Fatalf("未 retain 的借用调用返回应报 SABI，实际 %v", vs)
	}
}

// 字符串令牌存入数组（arr.set）即转移给宿主持有，不应在函数出口报 L1。
func TestLeakFlowStringConcatIntoArrayTransfers(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	arr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "string"})
	s := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.StrConcatInst{Result: s, LHS: &nir.ConstString{Val: "a"}, RHS: &nir.ConstString{Val: "b"}})
	b.AddInst(&nir.ArrSetInst{Arr: arr, Index: &nir.ConstInt{Val: 0}, Val: s, ElemType: "string"})
	b.AddInst(&nir.DropInst{Val: arr, Kind: "array"})
	b.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	for _, v := range vs {
		if v.Kind == "L1" {
			t.Fatalf("存入数组的字符串已转移，不应报 L1：%v", vs)
		}
	}
}

// 循环体内构造字符串并存入数组：每轮转移，出口不应报 L1。
func TestLeakFlowStringConcatIntoArrayInLoop(t *testing.T) {
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	entry.SetTerminator(&nir.BranchInst{Target: body})
	cond := &nir.VirtualRegister{ID: 9}
	body.AddInst(&nir.ICmpInst{Result: cond, Cond: "slt", LHS: &nir.ConstInt{Val: 0}, RHS: &nir.ConstInt{Val: 1}, Typ: "i64"})
	body.SetTerminator(&nir.CondBranchInst{Cond: cond, ThenBlock: body, ElseBlock: exit})
	arr := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "string"})
	s := &nir.VirtualRegister{ID: 2}
	body.AddInst(&nir.StrConcatInst{Result: s, LHS: &nir.ConstString{Val: "a"}, RHS: &nir.ConstString{Val: "b"}})
	body.AddInst(&nir.ArrSetInst{Arr: arr, Index: &nir.ConstInt{Val: 0}, Val: s, ElemType: "string"})
	exit.AddInst(&nir.DropInst{Val: arr, Kind: "array"})
	exit.SetTerminator(&nir.ReturnInst{})

	vs := VerifyLeakClosure(newLeakTestModule(fn), nil, nil, nil)
	for _, v := range vs {
		if v.Kind == "L1" {
			t.Fatalf("循环内存入数组的字符串已转移，不应报 L1：%v", vs)
		}
	}
}

// L6：ArgOwned 与被调方 Param.Owned 交叉核对。
// 翻译器「漏抄」ArgOwned（nil / 长度不符）或抄错（借用 ↔ 拥有型分叉）
// 都要报 L6——`callSinks` 里 `len(ArgOwned) == len(Args)` 的守卫会让整个
// 实参所有权循环被跳过（fail-open：令牌既没转移也没消费）。
func TestLeakClosureArgOwnedContract(t *testing.T) {
	mk := func(argOwned []bool) (*nir.Module, *nir.Function) {
		callee := nir.NewFunction("g", "void")
		callee.AddParam("ys", "[]i64")
		callee.Params[0].Owned = true
		b0 := callee.NewBlock("entry")
		// 被调方自己消费拥有型形参（否则会有 L4 干扰）
		pv := &nir.VirtualRegister{ID: 1}
		b0.AddInst(&nir.ValRefInst{Result: pv, Name: "ys", Typ: "[]i64"})
		b0.AddInst(&nir.DropInst{Val: &nir.VarRef{Name: "ys"}, VarName: "ys", Kind: "array"})
		b0.SetTerminator(&nir.ReturnInst{})

		fn := nir.NewFunction("f", "void")
		b := fn.NewBlock("entry")
		vr := &nir.VirtualRegister{ID: 2}
		b.AddInst(&nir.ArrNewInst{Result: vr, ElemType: "i64", Size: &nir.ConstInt{Val: 2}})
		b.AddInst(&nir.CallInst{Func: "g", Args: []nir.Value{vr}, RetType: "void", ArgOwned: argOwned})
		b.SetTerminator(&nir.ReturnInst{})

		m := newLeakTestModule(fn)
		m.AddFunction(callee)
		return m, fn
	}

	// 契约一致（ArgOwned=[true] 且被调方 Owned=true）→ 无 L6
	if vs := VerifyLeakClosure(func() *nir.Module { m, _ := mk([]bool{true}); return m }(), nil, nil, nil); len(vs) != 0 {
		t.Fatalf("契约一致不应报错：%v", vs)
	}
	// 漏抄（nil）→ L6
	m, _ := mk(nil)
	found := false
	for _, v := range VerifyLeakClosure(m, nil, nil, nil) {
		if v.Kind == "L6" {
			found = true
		}
	}
	if !found {
		t.Fatal("ArgOwned 缺失应报 L6（fail-open：实参所有权循环被整段跳过）")
	}
	// 抄错（false，但被调方 Owned=true）→ L6
	m2, _ := mk([]bool{false})
	found = false
	for _, v := range VerifyLeakClosure(m2, nil, nil, nil) {
		if v.Kind == "L6" {
			found = true
		}
	}
	if !found {
		t.Fatal("ArgOwned 与 Param.Owned 分叉应报 L6")
	}
}
