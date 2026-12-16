package niropt

import (
	"Nsoar/nir"
	"testing"
)

// buildLinearCase 构造「内层循环变量 t、索引形如 coef*t + base」的最小
// NIR 场景，直接验证 proveLinear 的算术部分。
//
// 只测算术，不测控制流收集——后者依赖完整函数骨架，在集成测试里覆盖。
func buildLinearCase(t *testing.T, idx nir.Value, constLens map[string]int64, limits map[string]int64) bool {
	t.Helper()
	o := &optimizer{
		valRefNames: map[int]string{},
		arrLenSrc:   map[int]string{},
		vrDefs:      map[int]nir.Instruction{},
	}
	// 把 limits 变成 loopFact（上界为常量）
	var facts []loopFact
	for name, lim := range limits {
		facts = append(facts, loopFact{varName: name, limit: lim, hasLimit: true})
	}
	arr := &nir.VirtualRegister{ID: 9000}
	o.valRefNames[arr.ID] = "buf"
	return o.provenSafe(arr, idx, facts, constLens)
}

func TestProveLinearConstantOffset(t *testing.T) {
	// idx = t*4 + 3，t < 16，buf 长度 64
	// 最大值 = 4*15 + 3 = 63 < 64 → 安全
	tVR := &nir.VirtualRegister{ID: 1}
	mul := &nir.MulInst{Result: &nir.VirtualRegister{ID: 2}, LHS: tVR, RHS: &nir.ConstInt{Val: 4}}
	add := &nir.AddInst{Result: &nir.VirtualRegister{ID: 3}, LHS: mul.Result, RHS: &nir.ConstInt{Val: 3}}

	o := &optimizer{
		valRefNames: map[int]string{1: "t"},
		arrLenSrc:   map[int]string{},
		vrDefs:      map[int]nir.Instruction{2: mul, 3: add},
	}
	facts := []loopFact{{varName: "t", limit: 16, hasLimit: true}}
	arr := &nir.VirtualRegister{ID: 9000}
	o.valRefNames[arr.ID] = "buf"

	if !o.provenSafe(arr, add.Result, facts, map[string]int64{"buf": 64}) {
		t.Fatal("t*4+3 (t<16) 在长度 64 的数组内应被证明安全")
	}
	// 长度不足 → 必须失败
	if o.provenSafe(arr, add.Result, facts, map[string]int64{"buf": 63}) {
		t.Fatal("t*4+3 (t<16) 最大值 63，长度 63 时越界，不得证明")
	}
}

func TestProveLinearTwoVars(t *testing.T) {
	// idx = blk*64 + t*4 + 3，blk < 4，t < 16
	// 最大值 = 64*3 + 4*15 + 3 = 255 → 长度 256 安全
	blk := &nir.VirtualRegister{ID: 1}
	tv := &nir.VirtualRegister{ID: 2}
	m1 := &nir.MulInst{Result: &nir.VirtualRegister{ID: 3}, LHS: blk, RHS: &nir.ConstInt{Val: 64}}
	m2 := &nir.MulInst{Result: &nir.VirtualRegister{ID: 4}, LHS: tv, RHS: &nir.ConstInt{Val: 4}}
	a1 := &nir.AddInst{Result: &nir.VirtualRegister{ID: 5}, LHS: m1.Result, RHS: m2.Result}
	a2 := &nir.AddInst{Result: &nir.VirtualRegister{ID: 6}, LHS: a1.Result, RHS: &nir.ConstInt{Val: 3}}

	o := &optimizer{
		valRefNames: map[int]string{1: "blk", 2: "t"},
		arrLenSrc:   map[int]string{},
		vrDefs:      map[int]nir.Instruction{3: m1, 4: m2, 5: a1, 6: a2},
	}
	facts := []loopFact{
		{varName: "blk", limit: 4, hasLimit: true},
		{varName: "t", limit: 16, hasLimit: true},
	}
	arr := &nir.VirtualRegister{ID: 9000}
	o.valRefNames[arr.ID] = "buf"

	if !o.provenSafe(arr, a2.Result, facts, map[string]int64{"buf": 256}) {
		t.Fatal("blk*64+t*4+3 最大值 255，长度 256 时应被证明安全")
	}
	if o.provenSafe(arr, a2.Result, facts, map[string]int64{"buf": 255}) {
		t.Fatal("长度 255 时最大值 255 越界，不得证明")
	}
}

func TestProveLinearRejectsUnknownBound(t *testing.T) {
	// 循环上界不是常量（hasLimit=false）→ 不可判定，必须放弃
	tv := &nir.VirtualRegister{ID: 1}
	mul := &nir.MulInst{Result: &nir.VirtualRegister{ID: 2}, LHS: tv, RHS: &nir.ConstInt{Val: 4}}
	o := &optimizer{
		valRefNames: map[int]string{1: "t"},
		arrLenSrc:   map[int]string{},
		vrDefs:      map[int]nir.Instruction{2: mul},
	}
	facts := []loopFact{{varName: "t"}}
	arr := &nir.VirtualRegister{ID: 9000}
	o.valRefNames[arr.ID] = "buf"
	if o.provenSafe(arr, mul.Result, facts, map[string]int64{"buf": 1024}) {
		t.Fatal("循环上界未知时不得证明")
	}
}

func TestProveLinearRejectsNegativeCoef(t *testing.T) {
	// 负系数不处理（保守）
	tv := &nir.VirtualRegister{ID: 1}
	mul := &nir.MulInst{Result: &nir.VirtualRegister{ID: 2}, LHS: tv, RHS: &nir.ConstInt{Val: -2}}
	o := &optimizer{
		valRefNames: map[int]string{1: "t"},
		arrLenSrc:   map[int]string{},
		vrDefs:      map[int]nir.Instruction{2: mul},
	}
	facts := []loopFact{{varName: "t", limit: 16, hasLimit: true}}
	arr := &nir.VirtualRegister{ID: 9000}
	o.valRefNames[arr.ID] = "buf"
	if o.provenSafe(arr, mul.Result, facts, map[string]int64{"buf": 1024}) {
		t.Fatal("负系数下标不得证明")
	}
}

// 字面量形态：arr.new(size=5) + 常量下标写 + val_decl。
// `numbers[0]` 必须被证明（常量下标 + 已知常量长度）。
func TestLiteralArrayConstIndex(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	arr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 5}})
	for i := 0; i < 5; i++ {
		b.AddInst(&nir.ArrSetInst{Arr: arr, Index: &nir.ConstInt{Val: int64(i)}, Val: &nir.ConstInt{Val: int64(i)}, ElemType: "i64"})
	}
	b.AddInst(&nir.ValDeclInst{Name: "numbers", Typ: "[]i64", Init: arr})
	ref := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: ref, Name: "numbers", Typ: "[]i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 3}, Arr: ref, Index: &nir.ConstInt{Val: 0}, ElemType: "i64"}
	b.AddInst(get)
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal("numbers[0]（字面量长度 5）应被证明安全")
	}
}

// 走完整优化器（真实 pass 顺序）：字面量数组的常量下标访问必须被证明。
func TestLiteralArrayThroughOptimizer(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("main", "i64")
	b := fn.NewBlock("entry")
	arr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 5}})
	for i := 0; i < 5; i++ {
		b.AddInst(&nir.ArrSetInst{Arr: arr, Index: &nir.ConstInt{Val: int64(i)}, Val: &nir.ConstInt{Val: int64(i)}, ElemType: "i64"})
	}
	b.AddInst(&nir.ValDeclInst{Name: "numbers", Typ: "[]i64", Init: arr})
	ref := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: ref, Name: "numbers", Typ: "[]i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 3}, Arr: ref, Index: &nir.ConstInt{Val: 0}, ElemType: "i64"}
	b.AddInst(get)
	b.SetTerminator(&nir.ReturnInst{Val: get.Result})
	m.AddFunction(fn)
	Optimize(m)
	for _, fn := range m.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.ArrGetInst:
					t.Logf("arr.get proven=%v idx=%v", x.BoundsProven, x.Index)
				case *nir.ArrNewInst:
					t.Logf("arr.new result=%v size=%v", x.Result, x.Size)
				case *nir.ValDeclInst:
					t.Logf("val_decl %s init=%v", x.Name, x.Init)
				default:
					t.Logf("%s", inst.String())
				}
			}
		}
	}
	if !findArrGetProven(m) {
		t.Fatal("完整优化器后 numbers[0] 仍未证明")
	}
}

func findArrGetProven(m *nir.Module) bool {
	for _, fn := range m.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if g, ok := inst.(*nir.ArrGetInst); ok && g.BoundsProven {
					return true
				}
			}
		}
	}
	return false
}

// 守卫事实：if k >= 0 { if k < xs.len() { xs[k] } } 必须证明。
func TestGuardFactsProveAccess(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	entry := fn.NewBlock("entry")
	gThen := fn.NewBlock("gthen")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")

	// xs 与 k 的声明（stableVars 需要 ValDecl）
	xsv := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: xsv})
	entry.AddInst(&nir.ValDeclInst{Name: "k", Typ: "i64", Init: &nir.ConstInt{Val: 3}})

	kRef := &nir.VirtualRegister{ID: 3}
	entry.AddInst(&nir.ValRefInst{Result: kRef, Name: "k", Typ: "i64"})
	ge := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 4}, Cond: "sge", LHS: kRef, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
	entry.AddInst(ge)
	entry.SetTerminator(&nir.CondBranchInst{Cond: ge.Result, ThenBlock: gThen, ElseBlock: exit})

	kRef2 := &nir.VirtualRegister{ID: 5}
	gThen.AddInst(&nir.ValRefInst{Result: kRef2, Name: "k", Typ: "i64"})
	xsRef := &nir.VirtualRegister{ID: 6}
	gThen.AddInst(&nir.ValRefInst{Result: xsRef, Name: "xs", Typ: "[]i64"})
	ln := &nir.VirtualRegister{ID: 7}
	gThen.AddInst(&nir.ArrLenInst{Result: ln, Arr: xsRef})
	lt := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 8}, Cond: "slt", LHS: kRef2, RHS: ln, Typ: "i64"}
	gThen.AddInst(lt)
	gThen.SetTerminator(&nir.CondBranchInst{Cond: lt.Result, ThenBlock: body, ElseBlock: exit})

	kRef3 := &nir.VirtualRegister{ID: 9}
	body.AddInst(&nir.ValRefInst{Result: kRef3, Name: "k", Typ: "i64"})
	xsRef2 := &nir.VirtualRegister{ID: 10}
	body.AddInst(&nir.ValRefInst{Result: xsRef2, Name: "xs", Typ: "[]i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 11}, Arr: xsRef2, Index: kRef3, ElemType: "i64"}
	body.AddInst(get)
	body.SetTerminator(&nir.ReturnInst{Val: get.Result})
	exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	m.AddFunction(fn)

	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal("守卫 k>=0 && k<len(xs) 应证明 xs[k] 安全")
	}
}

// 只有 k < len 而没有 k >= 0：不得证明（负数下标仍越界）。
func TestGuardFactsRequireLowerBound(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	xsv := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: xsv})
	entry.AddInst(&nir.ValDeclInst{Name: "k", Typ: "i64", Init: &nir.ConstInt{Val: 3}})
	kRef := &nir.VirtualRegister{ID: 3}
	entry.AddInst(&nir.ValRefInst{Result: kRef, Name: "k", Typ: "i64"})
	xsRef := &nir.VirtualRegister{ID: 4}
	entry.AddInst(&nir.ValRefInst{Result: xsRef, Name: "xs", Typ: "[]i64"})
	ln := &nir.VirtualRegister{ID: 5}
	entry.AddInst(&nir.ArrLenInst{Result: ln, Arr: xsRef})
	lt := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 6}, Cond: "slt", LHS: kRef, RHS: ln, Typ: "i64"}
	entry.AddInst(lt)
	entry.SetTerminator(&nir.CondBranchInst{Cond: lt.Result, ThenBlock: body, ElseBlock: exit})
	kRef2 := &nir.VirtualRegister{ID: 7}
	body.AddInst(&nir.ValRefInst{Result: kRef2, Name: "k", Typ: "i64"})
	xsRef2 := &nir.VirtualRegister{ID: 8}
	body.AddInst(&nir.ValRefInst{Result: xsRef2, Name: "xs", Typ: "[]i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 9}, Arr: xsRef2, Index: kRef2, ElemType: "i64"}
	body.AddInst(get)
	body.SetTerminator(&nir.ReturnInst{Val: get.Result})
	exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	m.AddFunction(fn)
	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if get.BoundsProven {
		t.Fatal("缺少 k>=0 事实时不得证明（负数下标越界）")
	}
}

// 字段容器循环：for i < self.parts.len() { self.parts[i] } —— 条件与体内
// 各读一次字段（VR 不同），必须靠表达式键（self.parts）匹配上界事实。
func TestFieldLoopBoundsKey(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	fn.Params = []nir.Param{{Name: "self", Type: "i8*"}}
	entry := fn.NewBlock("entry")
	cond := fn.NewBlock("cond")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")

	entry.AddInst(&nir.ValDeclInst{Name: "i", Typ: "i64", Init: &nir.ConstInt{Val: 0}})
	entry.SetTerminator(&nir.BranchInst{Target: cond})

	self1 := &nir.VirtualRegister{ID: 1}
	cond.AddInst(&nir.ValRefInst{Result: self1, Name: "self", Typ: "i8*"})
	sg1 := &nir.VirtualRegister{ID: 2}
	cond.AddInst(&nir.StructGetInst{Result: sg1, Obj: self1, Field: "parts", FieldType: "[]i64"})
	ln := &nir.VirtualRegister{ID: 3}
	cond.AddInst(&nir.ArrLenInst{Result: ln, Arr: sg1})
	i1 := &nir.VirtualRegister{ID: 4}
	cond.AddInst(&nir.ValRefInst{Result: i1, Name: "i", Typ: "i64"})
	cmp := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 5}, Cond: "slt", LHS: i1, RHS: ln, Typ: "i64"}
	cond.AddInst(cmp)
	cond.SetTerminator(&nir.CondBranchInst{Cond: cmp.Result, ThenBlock: body, ElseBlock: exit})

	self2 := &nir.VirtualRegister{ID: 6}
	body.AddInst(&nir.ValRefInst{Result: self2, Name: "self", Typ: "i8*"})
	sg2 := &nir.VirtualRegister{ID: 7}
	body.AddInst(&nir.StructGetInst{Result: sg2, Obj: self2, Field: "parts", FieldType: "[]i64"})
	i2 := &nir.VirtualRegister{ID: 8}
	body.AddInst(&nir.ValRefInst{Result: i2, Name: "i", Typ: "i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 9}, Arr: sg2, Index: i2, ElemType: "i64"}
	body.AddInst(get)
	next := &nir.VirtualRegister{ID: 10}
	body.AddInst(&nir.AddInst{Result: next, LHS: i2, RHS: &nir.ConstInt{Val: 1}, Typ: "i64"})
	body.AddInst(&nir.WriteInst{Name: "i", Val: next})
	body.SetTerminator(&nir.BranchInst{Target: cond})
	exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	m.AddFunction(fn)

	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}, valRefNames: map[int]string{}, arrLenSrc: map[int]string{}, arrLenKey: map[int]string{}, vrDefs: map[int]nir.Instruction{}, nameDef: map[string]int{}, slotNames: map[int]string{}, divFacts: map[string]divFact{}}
	o.proveBoundsInFunction(fn)
	t.Logf("facts=%+v lenkey=%v", o.collectLoopFacts(fn), o.arrLenKey)
	if !get.BoundsProven {
		t.Fatal("for i < self.parts.len() 循环内的 self.parts[i] 应被证明")
	}
}

// 常量下标 + 长度守卫：if xs.len() > 0 { xs[0] } 证明；xs[1] 不得证明。
func TestLenGuardConstIndex(t *testing.T) {
	build := func(index int64) *nir.ArrGetInst {
		m := nir.NewModule("t")
		fn := nir.NewFunction("f", "i64")
		fn.Params = []nir.Param{{Name: "xs", Type: "i8*"}}
		entry := fn.NewBlock("entry")
		body := fn.NewBlock("body")
		exit := fn.NewBlock("exit")
		xs := &nir.VirtualRegister{ID: 1}
		entry.AddInst(&nir.ValRefInst{Result: xs, Name: "xs", Typ: "[]i64"})
		ln := &nir.VirtualRegister{ID: 2}
		entry.AddInst(&nir.ArrLenInst{Result: ln, Arr: xs})
		gt := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 3}, Cond: "sgt", LHS: ln, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
		entry.AddInst(gt)
		entry.SetTerminator(&nir.CondBranchInst{Cond: gt.Result, ThenBlock: body, ElseBlock: exit})
		xs2 := &nir.VirtualRegister{ID: 4}
		body.AddInst(&nir.ValRefInst{Result: xs2, Name: "xs", Typ: "[]i64"})
		get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 5}, Arr: xs2,
			Index: &nir.ConstInt{Val: index}, ElemType: "i64"}
		body.AddInst(get)
		body.SetTerminator(&nir.ReturnInst{Val: get.Result})
		exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
		m.AddFunction(fn)
		o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
		o.proveBoundsInFunction(fn)
		return get
	}
	if !build(0).BoundsProven {
		t.Fatal("len(xs) > 0 时 xs[0] 应被证明")
	}
	if build(1).BoundsProven {
		t.Fatal("len(xs) > 0 不能证明 xs[1]")
	}
}

// 直行 push 长度：val mut a := []{}; a.push(x); a[0] 必须可证。
func TestSequentialPushLen(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	b := fn.NewBlock("entry")
	arr := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ArrNewInst{Result: arr, ElemType: "i64", Size: &nir.ConstInt{Val: 0}})
	b.AddInst(&nir.ValDeclInst{Name: "a", Typ: "[]i64", Init: arr, IsMut: true})
	av := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: av, Name: "a", Typ: "[]i64"})
	b.AddInst(&nir.ArrPushInst{Arr: av, Val: &nir.ConstInt{Val: 7}, ElemType: "i64"})
	av2 := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ValRefInst{Result: av2, Name: "a", Typ: "[]i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 4}, Arr: av2,
		Index: &nir.ConstInt{Val: 0}, ElemType: "i64"}
	b.AddInst(get)
	b.SetTerminator(&nir.ReturnInst{Val: get.Result})
	m.AddFunction(fn)
	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal("push 后 a[0] 应被证明")
	}
}

// assume 契约：同块内从语句之后生效；之前不得使用。
func TestAssumeFacts(t *testing.T) {
	build := func(accessBefore bool) *nir.ArrGetInst {
		m := nir.NewModule("t")
		fn := nir.NewFunction("f", "i64")
		fn.Params = []nir.Param{{Name: "xs", Type: "i8*"}, {Name: "i", Type: "i64"}}
		b := fn.NewBlock("entry")
		xs := &nir.VirtualRegister{ID: 1}
		b.AddInst(&nir.ValRefInst{Result: xs, Name: "xs", Typ: "[]i64"})
		iv := &nir.VirtualRegister{ID: 2}
		b.AddInst(&nir.ValRefInst{Result: iv, Name: "i", Typ: "i64"})
		ln := &nir.VirtualRegister{ID: 3}
		b.AddInst(&nir.ArrLenInst{Result: ln, Arr: xs})
		lo := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 4}, Cond: "sge", LHS: iv, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
		hi := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 5}, Cond: "slt", LHS: iv, RHS: ln, Typ: "i64"}
		b.AddInst(lo)
		b.AddInst(hi)
		xs2 := &nir.VirtualRegister{ID: 6}
		b.AddInst(&nir.ValRefInst{Result: xs2, Name: "xs", Typ: "[]i64"})
		i2 := &nir.VirtualRegister{ID: 7}
		b.AddInst(&nir.ValRefInst{Result: i2, Name: "i", Typ: "i64"})
		get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 8}, Arr: xs2, Index: i2, ElemType: "i64"}
		if accessBefore {
			b.AddInst(get)
			b.AddInst(&nir.AssumeInst{Cond: lo.Result})
			b.AddInst(&nir.AssumeInst{Cond: hi.Result})
			b.SetTerminator(&nir.ReturnInst{Val: get.Result})
		} else {
			b.AddInst(&nir.AssumeInst{Cond: lo.Result})
			b.AddInst(&nir.AssumeInst{Cond: hi.Result})
			b.AddInst(get)
			b.SetTerminator(&nir.ReturnInst{Val: get.Result})
		}
		m.AddFunction(fn)
		o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
		o.proveBoundsInFunction(fn)
		return get
	}
	if !build(false).BoundsProven {
		t.Fatal("assume 之后的访问应被证明")
	}
	if build(true).BoundsProven {
		t.Fatal("assume 之前的访问不得使用契约")
	}
}

// assume 对**会被写回**的变量：同块内写回前有效，写回后失效。
func TestAssumeBlockLocalForWrittenVar(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	fn.Params = []nir.Param{{Name: "xs", Type: "i8*"}, {Name: "i", Type: "i64"}}
	b := fn.NewBlock("entry")
	xs := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: xs, Name: "xs", Typ: "[]i64"})
	iv := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.ValRefInst{Result: iv, Name: "i", Typ: "i64"})
	ln := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ArrLenInst{Result: ln, Arr: xs})
	lo := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 4}, Cond: "sge", LHS: iv, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
	hi := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 5}, Cond: "slt", LHS: iv, RHS: ln, Typ: "i64"}
	b.AddInst(lo)
	b.AddInst(hi)
	b.AddInst(&nir.AssumeInst{Cond: lo.Result})
	b.AddInst(&nir.AssumeInst{Cond: hi.Result})
	iv2 := &nir.VirtualRegister{ID: 6}
	b.AddInst(&nir.ValRefInst{Result: iv2, Name: "i", Typ: "i64"})
	xs2 := &nir.VirtualRegister{ID: 7}
	b.AddInst(&nir.ValRefInst{Result: xs2, Name: "xs", Typ: "[]i64"})
	before := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 8}, Arr: xs2, Index: iv2, ElemType: "i64"}
	b.AddInst(before)
	// i = i + 1（写回后契约失效）
	nv := &nir.VirtualRegister{ID: 9}
	b.AddInst(&nir.AddInst{Result: nv, LHS: iv2, RHS: &nir.ConstInt{Val: 1}, Typ: "i64"})
	b.AddInst(&nir.WriteInst{Name: "i", Val: nv})
	iv3 := &nir.VirtualRegister{ID: 10}
	b.AddInst(&nir.ValRefInst{Result: iv3, Name: "i", Typ: "i64"})
	xs3 := &nir.VirtualRegister{ID: 11}
	b.AddInst(&nir.ValRefInst{Result: xs3, Name: "xs", Typ: "[]i64"})
	after := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 12}, Arr: xs3, Index: iv3, ElemType: "i64"}
	b.AddInst(after)
	b.SetTerminator(&nir.ReturnInst{Val: after.Result})
	m.AddFunction(fn)
	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !before.BoundsProven {
		t.Fatal("写回前的访问应被 assume 证明")
	}
	if after.BoundsProven {
		t.Fatal("写回后的访问不得沿用旧契约")
	}
}

// 长度事实的失效：assume(len(xs) > 0) 之后 pop（长度缩短）→ 契约不再成立。
func TestLenFactInvalidatedByPop(t *testing.T) {
	build := func(withPop bool) *nir.ArrGetInst {
		m := nir.NewModule("t")
		fn := nir.NewFunction("f", "i64")
		fn.Params = []nir.Param{{Name: "xs", Type: "i8*"}}
		b := fn.NewBlock("entry")
		xs := &nir.VirtualRegister{ID: 1}
		b.AddInst(&nir.ValRefInst{Result: xs, Name: "xs", Typ: "[]i64"})
		ln := &nir.VirtualRegister{ID: 2}
		b.AddInst(&nir.ArrLenInst{Result: ln, Arr: xs})
		gt := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 3}, Cond: "sgt", LHS: ln, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
		b.AddInst(gt)
		b.AddInst(&nir.AssumeInst{Cond: gt.Result})
		if withPop {
			b.AddInst(&nir.ArrPopInst{Result: &nir.VirtualRegister{ID: 4}, Arr: xs, ElemType: "i64"})
		}
		xs2 := &nir.VirtualRegister{ID: 5}
		b.AddInst(&nir.ValRefInst{Result: xs2, Name: "xs", Typ: "[]i64"})
		get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 6}, Arr: xs2,
			Index: &nir.ConstInt{Val: 0}, ElemType: "i64"}
		b.AddInst(get)
		b.SetTerminator(&nir.ReturnInst{Val: get.Result})
		m.AddFunction(fn)
		o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
		o.proveBoundsInFunction(fn)
		return get
	}
	if !build(false).BoundsProven {
		t.Fatal("assume(len(xs) > 0) 之后 xs[0] 应被证明")
	}
	if build(true).BoundsProven {
		t.Fatal("pop 之后长度可能为 0，不得沿用旧长度契约")
	}
}

// Map 值数组的长度身份：内容相同的 `m["k"].len()` 与 `m["k"][0]`
// 即使来自两次 map.get，也归并成同一个长度身份。
func TestMapValueLenFact(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	fn.Params = []nir.Param{{Name: "m", Type: "i8*"}}
	b := fn.NewBlock("entry")
	mv := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: mv, Name: "m", Typ: "map[string][]i64"})
	key := &nir.ConstString{Val: "nums"}
	g1 := &nir.MapGetInst{Result: &nir.VirtualRegister{ID: 2}, Map: mv, Key: key,
		KeyType: "string", ValType: "[]i64"}
	b.AddInst(g1)
	ln := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ArrLenInst{Result: ln, Arr: g1.Result})
	gt := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 4}, Cond: "sgt", LHS: ln, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
	b.AddInst(gt)
	b.AddInst(&nir.AssumeInst{Cond: gt.Result})
	g2 := &nir.MapGetInst{Result: &nir.VirtualRegister{ID: 5}, Map: mv, Key: key,
		KeyType: "string", ValType: "[]i64"}
	b.AddInst(g2)
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 6}, Arr: g2.Result,
		Index: &nir.ConstInt{Val: 0}, ElemType: "i64"}
	b.AddInst(get)
	b.SetTerminator(&nir.ReturnInst{Val: get.Result})
	m.AddFunction(fn)
	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal(`assume(m["nums"].len() > 0) 之后 m["nums"][0] 应被证明`)
	}
}

// 全局常量数组经克隆读取：每次读取都是新的克隆 VR，但长度身份是全局符号。
func TestGlobalCloneLenFact(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	b := fn.NewBlock("entry")
	g1 := &nir.GlobalLoadInst{Result: &nir.VirtualRegister{ID: 1}, Name: "Items", Typ: "[]i64"}
	b.AddInst(g1)
	c1 := &nir.CallInst{Result: &nir.VirtualRegister{ID: 2}, Func: "nsoar_clone_desc_h",
		Args: []nir.Value{g1.Result}, RetType: "i64"}
	b.AddInst(c1)
	ln := &nir.VirtualRegister{ID: 3}
	b.AddInst(&nir.ArrLenInst{Result: ln, Arr: c1.Result})
	gt := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 4}, Cond: "sgt", LHS: ln, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
	b.AddInst(gt)
	b.AddInst(&nir.AssumeInst{Cond: gt.Result})
	g2 := &nir.GlobalLoadInst{Result: &nir.VirtualRegister{ID: 5}, Name: "Items", Typ: "[]i64"}
	b.AddInst(g2)
	c2 := &nir.CallInst{Result: &nir.VirtualRegister{ID: 6}, Func: "nsoar_clone_desc_h",
		Args: []nir.Value{g2.Result}, RetType: "i64"}
	b.AddInst(c2)
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 7}, Arr: c2.Result,
		Index: &nir.ConstInt{Val: 0}, ElemType: "i64"}
	b.AddInst(get)
	b.SetTerminator(&nir.ReturnInst{Val: get.Result})
	m.AddFunction(fn)
	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal("assume(Items.len() > 0) 之后克隆的 Items[0] 应被证明")
	}
}

// 早退守卫：`if i >= xs.len() { return }` 之后访问 xs[i]，
// 条件为假给出 `i < len(xs)`。
func TestNegatedGuardFactsEarlyReturn(t *testing.T) {
	lenVR := &nir.VirtualRegister{ID: 10}
	iVR := &nir.VirtualRegister{ID: 11}
	cmp := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 12}, Cond: "sge", LHS: iVR, RHS: lenVR}
	o := &optimizer{
		valRefNames:    map[int]string{11: "i", 10: "xs__ln"},
		arrLenKeyLen:   map[int]string{},
		arrLenSrc:      map[int]string{},
		stableVars:     map[string]bool{"i": true},
	}
	negs := o.negatedGuardFacts(cmp)
	if len(negs) != 1 || negs[0].varName != "i" || negs[0].upperKey != "xs" {
		t.Fatalf("negated facts = %+v", negs)
	}
	// 长度早退：`if xs.len() < 3 { return }` ⇒ len(xs) >= 3。
	lenVR2 := &nir.VirtualRegister{ID: 20}
	cmp2 := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 21}, Cond: "slt", LHS: lenVR2, RHS: &nir.ConstInt{Val: 3}}
	o.valRefNames[20] = "ys__ln"
	negs2 := o.negatedGuardFacts(cmp2)
	if len(negs2) != 1 || negs2[0].lenKey != "ys" || negs2[0].lenMin != 3 {
		t.Fatalf("len negated facts = %+v", negs2)
	}
}

// 早退守卫：`if k >= xs.len() { return -1 }` 之后的 xs[k] 必须证明。
func TestEarlyReturnGuardProvesAccess(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")

	xsv := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: xsv})
	entry.AddInst(&nir.ValDeclInst{Name: "k", Typ: "i64", Init: &nir.ConstInt{Val: 3}})

	kRef := &nir.VirtualRegister{ID: 3}
	entry.AddInst(&nir.ValRefInst{Result: kRef, Name: "k", Typ: "i64"})
	xsRef := &nir.VirtualRegister{ID: 4}
	entry.AddInst(&nir.ValRefInst{Result: xsRef, Name: "xs", Typ: "[]i64"})
	ln := &nir.VirtualRegister{ID: 5}
	entry.AddInst(&nir.ArrLenInst{Result: ln, Arr: xsRef})
	ge := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 6}, Cond: "sge", LHS: kRef, RHS: ln, Typ: "i64"}
	entry.AddInst(ge)
	early := fn.NewBlock("early")
	entry.SetTerminator(&nir.CondBranchInst{Cond: ge.Result, ThenBlock: early, ElseBlock: body})
	early.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: -1}})

	kRef2 := &nir.VirtualRegister{ID: 7}
	body.AddInst(&nir.ValRefInst{Result: kRef2, Name: "k", Typ: "i64"})
	xsRef2 := &nir.VirtualRegister{ID: 8}
	body.AddInst(&nir.ValRefInst{Result: xsRef2, Name: "xs", Typ: "[]i64"})
	// 下界单独给（assume k >= 0），只验证早退守卫提供上界。
	geZero := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 9}, Cond: "sge", LHS: kRef2, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}
	body.AddInst(geZero)
	body.AddInst(&nir.AssumeInst{Cond: geZero.Result})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 10}, Arr: xsRef2, Index: kRef2, ElemType: "i64"}
	body.AddInst(get)
	body.SetTerminator(&nir.ReturnInst{Val: get.Result})
	m.AddFunction(fn)

	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal("早退守卫 k >= len(xs) 应证明 xs[k] 的 k < len(xs)")
	}
}


// 等值守卫：if xs.len() == 3 { xs[2] } 必须证明。
func TestGuardFactsEqLen(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	xs := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: xs})
	xsRef := &nir.VirtualRegister{ID: 2}
	entry.AddInst(&nir.ValRefInst{Result: xsRef, Name: "xs", Typ: "[]i64"})
	ln := &nir.VirtualRegister{ID: 3}
	entry.AddInst(&nir.ArrLenInst{Result: ln, Arr: xsRef})
	cmp := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 4}, Cond: "eq", LHS: ln, RHS: &nir.ConstInt{Val: 3}, Typ: "i64"}
	entry.AddInst(cmp)
	entry.SetTerminator(&nir.CondBranchInst{Cond: cmp.Result, ThenBlock: body, ElseBlock: fn.NewBlock("exit")})
	xsRef2 := &nir.VirtualRegister{ID: 5}
	body.AddInst(&nir.ValRefInst{Result: xsRef2, Name: "xs", Typ: "[]i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 6}, Arr: xsRef2, Index: &nir.ConstInt{Val: 2}, ElemType: "i64"}
	body.AddInst(get)
	body.SetTerminator(&nir.ReturnInst{Val: get.Result})
	m.AddFunction(fn)
	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal("len(xs) == 3 应证明 xs[2] 在界内")
	}
}

// 等值早退：if xs.len() != 3 { return } 之后 xs[2] 必须证明。
func TestEarlyReturnNeGuard(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "i64")
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	early := fn.NewBlock("early")
	xs := &nir.VirtualRegister{ID: 1}
	entry.AddInst(&nir.ValDeclInst{Name: "xs", Typ: "[]i64", Init: xs})
	xsRef := &nir.VirtualRegister{ID: 2}
	entry.AddInst(&nir.ValRefInst{Result: xsRef, Name: "xs", Typ: "[]i64"})
	ln := &nir.VirtualRegister{ID: 3}
	entry.AddInst(&nir.ArrLenInst{Result: ln, Arr: xsRef})
	cmp := &nir.ICmpInst{Result: &nir.VirtualRegister{ID: 4}, Cond: "ne", LHS: ln, RHS: &nir.ConstInt{Val: 3}, Typ: "i64"}
	entry.AddInst(cmp)
	entry.SetTerminator(&nir.CondBranchInst{Cond: cmp.Result, ThenBlock: early, ElseBlock: body})
	early.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: -1}})
	xsRef2 := &nir.VirtualRegister{ID: 5}
	body.AddInst(&nir.ValRefInst{Result: xsRef2, Name: "xs", Typ: "[]i64"})
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 6}, Arr: xsRef2, Index: &nir.ConstInt{Val: 2}, ElemType: "i64"}
	body.AddInst(get)
	body.SetTerminator(&nir.ReturnInst{Val: get.Result})
	m.AddFunction(fn)
	o := &optimizer{module: m, bulkFillByFunc: map[string]map[string]fillFact{}}
	o.proveBoundsInFunction(fn)
	if !get.BoundsProven {
		t.Fatal("len(xs) != 3 早退后应证明 xs[2] 在界内")
	}
}
