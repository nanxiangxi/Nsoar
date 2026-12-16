package nirlower

import (
	"Nsoar/nir"
	"strconv"
)

// ============================================================================
// S2-E2：克隆的编译期展开（MAL §5.3 / §9.7）
//
// 与 descfunc.go 同一套 desc 解析/规划器，把 `nsoar_clone_desc[_h]` 调用点
// 改写为生成函数，语义逐条对齐运行时 nClone：
//
//	structclone_<hash>(src i8*) -> i8*   分配本体 → 逐字段克隆
//	enumclone_<hash>(src i8*)   -> i8*   分配本体 → 整块拷贝 → 按 tag 克隆载荷
//	arrclone_<hash>(h i64)      -> i64   新数组（句柄）→ 逐元素克隆
//	mapclone_<hash>(h i64)      -> i64   运行时 mapCloneH + 值克隆回调
//	userclone_<hash>(src i8*)   -> i8*   用户 clone + 本体拷到独立堆块
//	fragclone_<hash>(src i8*)   -> i8*   递归类型表片段（先占名后生成）
//
// 惰性标量按位拷贝；字符串/闭包 ARC retain（副本共享）；容器递归克隆。
// 物理布局仍只在运行时（MAL §9.8）：结构体/数组分配走 nsoar_struct_new /
// nsoar_array_clone_new，Map 走 nsoar_map_clone_h + nsoar_map_set_ptr_raw。
// ============================================================================

// generateCloneFuncs 在降级前扫描所有 clone 调用点并改写。
func (l *lowerer) generateCloneFuncs() {
	l.arrayClones = map[string]string{}
	l.structClones = map[string]string{}
	l.enumClones = map[string]string{}
	l.mapClones = map[string]string{}
	l.mapCloneCbs = map[string]string{}
	l.userClones = map[string]string{}
	l.fragClones = map[string]string{}

	for _, fn := range l.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				c, ok := inst.(*nir.CallInst)
				if !ok || (c.Func != "nsoar_clone_desc" && c.Func != "nsoar_clone_desc_h") {
					continue
				}
				root, ok := l.cloneDescArgs(c)
				if !ok {
					continue
				}
				if root.kind == 'i' {
					// 空/仅标量 desc 的克隆在运行时是恒等（nClone 直接返回入参）；
					// 改写为恒等函数，保持符号闭合且语义不变。
					c.Func = l.cloneNoopFunc(c.Func == "nsoar_clone_desc_h")
					c.Args = c.Args[:1]
					continue
				}
				if root.kind == 's' && c.Func == "nsoar_clone_desc" {
					// 字符串克隆 = ARC retain（本体共享）。历史上没有调用点会
					// 生成 string 的 clone_desc；P5 摘要收紧后可能出现，必须在
					// 编译期展开而不是留到运行时解释器。
					c.Func = l.cloneStringFunc()
					c.Args = c.Args[:1]
					continue
				}
				if root.kind == 'f' && c.Func == "nsoar_clone_desc" {
					c.Func = l.cloneClosureFunc()
					c.Args = c.Args[:1]
					continue
				}
				if !l.cloneSupported(root) {
					continue
				}
				name, handle, ok := l.planClone(root)
				if !ok || name == "" {
					continue
				}
				// 形态必须与调用点一致：_h 返回 i64 句柄，指针版返回 i8*。
				if handle != (c.Func == "nsoar_clone_desc_h") {
					continue
				}
				c.Func = name
				c.Args = c.Args[:1]
			}
		}
	}
}

// cloneDescArgs 取出 clone 调用点的结构化描述根（§8 D3）。
// 返回 kind=='i' 表示空/纯标量描述（调用点改写为恒等克隆）。
func (l *lowerer) cloneDescArgs(c *nir.CallInst) (descNode, bool) {
	if len(c.Args) < 2 {
		return descNode{}, false
	}
	cd, ok := c.Args[1].(*nir.ConstDesc)
	if !ok {
		panic("lower: clone 调用残留非结构化描述实参（" + c.Func + "）")
	}
	if cd.Type == nil {
		return descNode{kind: 'i'}, true
	}
	return l.coreDescNode(cd.Type, false), true
}

func constStrVal(v nir.Value) (string, bool) {
	switch s := v.(type) {
	case *nir.ConstCString:
		return s.Val, true
	case *nir.ConstString:
		return s.Val, true
	}
	return "", false
}

// cloneSupported 可静态展开为克隆函数的形态。
//
// 与析构不同：'D' 即使没有用户 clone 也可展开——按内层描述克隆（与运行时
// `nClone` 的回退一致）；'s'/'f' 是 retain 语义。
func (l *lowerer) cloneSupported(n descNode) bool {
	return l.cloneSupportedIn(n, map[string]bool{})
}

func (l *lowerer) cloneSupportedIn(n descNode, seen map[string]bool) bool {
	switch n.kind {
	case 'i', 'w', 's', 'f':
		return true
	case 'S':
		if n.pooled {
			return true
		}
		for _, f := range n.fields {
			if !l.cloneSupportedIn(f, seen) {
				return false
			}
		}
		return true
	case 'a', 'A':
		return len(n.fields) == 1 && l.cloneSupportedIn(n.fields[0], seen)
	case 'T':
		for _, vs := range n.variants {
			for _, f := range vs {
				if !l.cloneSupportedIn(f, seen) {
					return false
				}
			}
		}
		return true
	case 'D':
		if len(n.fields) != 1 {
			return false
		}
		return n.cloner != "" || l.cloneSupportedIn(n.fields[0], seen)
	case 'm':
		return len(n.fields) == 1 && l.cloneSupportedIn(n.fields[0], seen)
	case 'R':
		key := n.table + "\x00" + strconv.Itoa(n.frag)
		if seen[key] {
			return true
		}
		frag := descFragment(n.table, n.frag)
		if frag == "" {
			return false
		}
		seen[key] = true
		sub := &descCursor{s: frag, table: n.table,
			seen: map[int]bool{n.frag: true}, tbl: l.descTables()}
		root, ok := sub.parse()
		return ok && l.cloneSupportedIn(root, seen)
	}
	return false
}

// planClone 规划根节点的克隆：返回 (函数名, 是否句柄 ABI, 成功)。
func (l *lowerer) planClone(n descNode) (string, bool, bool) {
	switch n.kind {
	case 'S':
		name, ok := l.ensureStructClone(n)
		return name, n.handle, ok
	case 'T':
		name, ok := l.ensureEnumClone(n)
		return name, n.handle, ok
	case 'a', 'A':
		name, ok := l.ensureArrayClone(n)
		return name, true, ok
	case 'm':
		name, ok := l.ensureMapClone(n)
		return name, true, ok
	case 'D':
		name, ok := l.ensureUserClone(n)
		return name, n.handle, ok
	case 'R':
		name, ok := l.ensureFragmentClone(n)
		return name, n.handle, ok
	}
	return "", false, false
}

// ensureCloneChild 取得字段/元素/值节点的子克隆函数。
// 返回 ("", true) 表示惰性标量/字符串/闭包（emit 阶段按类型直接处理）。
func (l *lowerer) ensureCloneChild(n descNode) (string, bool) {
	switch n.kind {
	case 'S':
		return l.ensureStructClone(n)
	case 'T':
		return l.ensureEnumClone(n)
	case 'a', 'A':
		return l.ensureArrayClone(n)
	case 'm':
		return l.ensureMapClone(n)
	case 'D':
		return l.ensureUserClone(n)
	case 'R':
		return l.ensureFragmentClone(n)
	}
	return "", true
}

// ---------------------------------------------------------------------------
// 发射辅助
// ---------------------------------------------------------------------------

// cloneFieldInto 把 srcBase+off 处的字段克隆进 dstBase+off。
func cloneFieldInto(block *nir.BasicBlock, srcBase, dstBase nir.Value, off int64,
	f descNode, child string, vreg func() *nir.VirtualRegister) {
	sa := vreg()
	block.AddInst(&nir.ElemAddrInst{Result: sa, Base: srcBase, Offset: off})
	da := vreg()
	block.AddInst(&nir.ElemAddrInst{Result: da, Base: dstBase, Offset: off})
	if f.inlineVal {
		cloneInlineInto(block, sa, da, f, vreg)
		return
	}
	cloneSlotInto(block, sa, da, f, child, vreg)
}

// cloneInlineInto 内联值结构体的字段级复制：标量按位、string/fn_ retain、
// 嵌套内联结构体递归。源/目标是本体地址（不是指针槽）。
func cloneInlineInto(block *nir.BasicBlock, srcPtr, dstPtr nir.Value,
	f descNode, vreg func() *nir.VirtualRegister) {
	var off int64
	for _, fld := range f.fields {
		sa := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: sa, Base: srcPtr, Offset: off})
		da := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: da, Base: dstPtr, Offset: off})
		if fld.inlineVal {
			cloneInlineInto(block, sa, da, fld, vreg)
		} else {
			cloneSlotInto(block, sa, da, fld, "", vreg)
		}
		off += fieldWidth(fld)
	}
}

// cloneSlotInto 克隆一个槽：srcPtr/dstPtr 分别指向源/目标槽（无偏移）。
//
//	惰性标量 → 按位拷贝（nsoar_mem_copy）
//	s/f      → retain 后存指针（副本共享 ARC 对象）
//	a/A/m    → 子克隆返回句柄（i64），存回槽
//	S/T/D/R  → 子克隆返回本体指针（i8*），存回槽
func cloneSlotInto(block *nir.BasicBlock, srcPtr, dstPtr nir.Value,
	f descNode, child string, vreg func() *nir.VirtualRegister) {
	if f.inlineVal {
		// 容器槽里的内联值结构体：src/dst 指向本体字节。
		cloneInlineInto(block, srcPtr, dstPtr, f, vreg)
		return
	}
	switch f.kind {
	case 'i', 'w':
		block.AddInst(&nir.CallInst{Func: "nsoar_mem_copy",
			Args:    []nir.Value{dstPtr, srcPtr, &nir.ConstInt{Val: f.width()}},
			RetType: "void"})
	case 's':
		v := vreg()
		block.AddInst(&nir.LoadInst{Result: v, Typ: "i8*", Ptr: srcPtr})
		block.AddInst(&nir.CallInst{Func: "nsoar_string_retain",
			Args: []nir.Value{v}, RetType: "void"})
		block.AddInst(&nir.StoreInst{Val: v, Ptr: dstPtr, Typ: "i8*"})
	case 'f':
		v := vreg()
		block.AddInst(&nir.LoadInst{Result: v, Typ: "i8*", Ptr: srcPtr})
		block.AddInst(&nir.CallInst{Func: "nsoar_closure_retain",
			Args: []nir.Value{v}, RetType: "void"})
		block.AddInst(&nir.StoreInst{Val: v, Ptr: dstPtr, Typ: "i8*"})
	case 'a', 'A', 'm':
		if child == "" {
			return
		}
		h := vreg()
		block.AddInst(&nir.LoadInst{Result: h, Typ: "i64", Ptr: srcPtr})
		cv := vreg()
		block.AddInst(&nir.CallInst{Result: cv, Func: child,
			Args: []nir.Value{h}, RetType: "i64"})
		block.AddInst(&nir.StoreInst{Val: cv, Ptr: dstPtr, Typ: "i64"})
	case 'S', 'T', 'D', 'R':
		if child == "" {
			return
		}
		typ := "i8*"
		if f.handle {
			typ = "i64"
		}
		v := vreg()
		block.AddInst(&nir.LoadInst{Result: v, Typ: typ, Ptr: srcPtr})
		cv := vreg()
		block.AddInst(&nir.CallInst{Result: cv, Func: child,
			Args: []nir.Value{v}, RetType: typ})
		block.AddInst(&nir.StoreInst{Val: cv, Ptr: dstPtr, Typ: typ})
	}
}

// abandonReservedClone 克隆规划失败的收尾（同 abandonReserved）。
func (l *lowerer) abandonReservedClone(name, retTyp string) {
	if name == "" {
		return
	}
	fn := nir.NewFunction(name, retTyp)
	fn.AddParam("p", "i8*")
	e := fn.NewBlock("entry")
	e.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	l.module.AddFunction(fn)
}

// ---------------------------------------------------------------------------
// 结构体
// ---------------------------------------------------------------------------

func (l *lowerer) ensureStructClone(n descNode) (string, bool) {
	if n.kind != 'S' || !l.cloneSupported(n) {
		return "", false
	}
	key := serialize(n)
	if name, ok := l.structClones[key]; ok {
		return name, name != ""
	}
	name := "structclone_" + descHash(key)
	l.structClones[key] = name
	children := make([]string, len(n.fields))
	if n.pooled {
		// Option<T>：value 槽可能持有容器/字符串/结构体，克隆必须深拷贝
		// 值（浅 memcpy 会让两个 Option 共享同一堆对象 → 双重释放）。
		for i, f := range n.fields {
			cn, ok := l.ensureCloneChild(f)
			if !ok {
				l.abandonReservedClone(name, "i8*")
				delete(l.structClones, key)
				return "", false
			}
			children[i] = cn
		}
		l.emitStructCloneFunc(name, n, children)
		return name, true
	}
	for i, f := range n.fields {
		if f.inlineVal {
			continue // 内联字段按字节复制，不生成子克隆
		}
		cn, ok := l.ensureCloneChild(f)
		if !ok {
			l.abandonReservedClone(name, "i8*")
			delete(l.structClones, key)
			return "", false
		}
		children[i] = cn
	}
	l.emitStructCloneFunc(name, n, children)
	return name, true
}

// emitStructCloneFunc 生成 structclone(src i8*) -> i8*。
func (l *lowerer) emitStructCloneFunc(name string, n descNode, children []string) {
	retTyp := "i8*"
	srcTyp := "i8*"
	if n.handle {
		retTyp = "i64"
		srcTyp = "i64"
	}
	fn := nir.NewFunction(name, retTyp)
	fn.AddParam("src", srcTyp)
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	copyb := fn.NewBlock("copy")
	exit := fn.NewBlock("exit")

	p := vreg()
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "src", Typ: srcTyp})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p,
		RHS: &nir.ConstInt{Val: 0}, Typ: srcTyp})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: body, ElseBlock: exit})

	src := nir.Value(p)
	if n.handle {
		ptr := vreg()
		body.AddInst(&nir.CallInst{Result: ptr, Func: "nsoar_handle_to_ptr",
			Args: []nir.Value{p}, RetType: "i8*"})
		src = ptr
	}

	if n.pooled {
		// Option<T> 池对象：分配新块 + 逐字段深克隆（value 在偏移 8）。
		fresh := vreg()
		body.AddInst(&nir.CallInst{Result: fresh, Func: "nsoar_option_alloc",
			Args: nil, RetType: "i8*"})
		var off int64
		for i, f := range n.fields {
			if f.inlineVal && children[i] != "" {
				// Option 槽里存的是内联值结构体本体指针。
				addr := vreg()
				body.AddInst(&nir.ElemAddrInst{Result: addr, Base: src, Offset: off})
				sv := vreg()
				body.AddInst(&nir.LoadInst{Result: sv, Typ: "i8*", Ptr: addr})
				cv := vreg()
				body.AddInst(&nir.CallInst{Result: cv, Func: children[i],
					Args: []nir.Value{sv}, RetType: "i8*"})
				dst := vreg()
				body.AddInst(&nir.ElemAddrInst{Result: dst, Base: fresh, Offset: off})
				body.AddInst(&nir.StoreInst{Val: cv, Ptr: dst})
			} else {
				cloneFieldInto(body, src, fresh, off, f, children[i], vreg)
			}
			off += fieldWidth(f)
		}
		body.SetTerminator(&nir.ReturnInst{Val: fresh})
		exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
		// copy 块在池化路径不可达，但必须类型正确（i8* 函数不能 ret void）。
		copyb.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
		l.module.AddFunction(fn)
		return
	}

	var size int64
	for _, f := range n.fields {
		size += fieldWidth(f)
	}
	fresh := vreg()
	if n.handle {
		body.AddInst(&nir.CallInst{Result: fresh, Func: "nsoar_struct_new",
			Args: []nir.Value{&nir.ConstInt{Val: size}}, RetType: "i8*"})
	} else {
		body.AddInst(&nir.CallInst{Result: fresh, Func: "nsoar_struct_new",
			Args: []nir.Value{&nir.ConstInt{Val: size}}, RetType: "i8*"})
	}
	ok := vreg()
	body.AddInst(&nir.ICmpInst{Result: ok, Cond: "ne", LHS: fresh,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i8*"})
	body.SetTerminator(&nir.CondBranchInst{Cond: ok, ThenBlock: copyb, ElseBlock: exit})

	var off int64
	for i, f := range n.fields {
		cloneFieldInto(copyb, src, fresh, off, f, children[i], vreg)
		off += fieldWidth(f)
	}
	if n.handle {
		h := vreg()
		copyb.AddInst(&nir.CallInst{Result: h, Func: "nsoar_ptr_to_handle",
			Args: []nir.Value{fresh}, RetType: "i64"})
		copyb.SetTerminator(&nir.ReturnInst{Val: h})
	} else {
		copyb.SetTerminator(&nir.ReturnInst{Val: fresh})
	}

	exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	l.module.AddFunction(fn)
}

// ---------------------------------------------------------------------------
// 带载荷枚举
// ---------------------------------------------------------------------------

func (l *lowerer) ensureEnumClone(n descNode) (string, bool) {
	if n.kind != 'T' || !l.cloneSupported(n) {
		return "", false
	}
	key := serialize(n)
	if name, ok := l.enumClones[key]; ok {
		return name, name != ""
	}
	name := "enumclone_" + descHash(key)
	l.enumClones[key] = name
	children := make([][]string, len(n.variants))
	for vi, vs := range n.variants {
		children[vi] = make([]string, len(vs))
		for k, f := range vs {
			cn, ok := l.ensureCloneChild(f)
			if !ok {
				l.abandonReservedClone(name, "i8*")
				delete(l.enumClones, key)
				return "", false
			}
			children[vi][k] = cn
		}
	}
	l.emitEnumCloneFunc(name, n, children)
	return name, true
}

// emitEnumCloneFunc 生成 enumclone(src i8*|i64) -> i8*|i64（对齐 nClone 的 'T' 分支）。
func (l *lowerer) emitEnumCloneFunc(name string, n descNode, children [][]string) {
	retTyp := "i8*"
	srcTyp := "i8*"
	if n.handle {
		retTyp = "i64"
		srcTyp = "i64"
	}
	fn := nir.NewFunction(name, retTyp)
	fn.AddParam("src", srcTyp)
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	alloc := fn.NewBlock("alloc")
	exit := fn.NewBlock("exit")

	p := vreg()
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "src", Typ: srcTyp})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p,
		RHS: &nir.ConstInt{Val: 0}, Typ: srcTyp})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: body, ElseBlock: exit})

	src := nir.Value(p)
	if n.handle {
		ptr := vreg()
		body.AddInst(&nir.CallInst{Result: ptr, Func: "nsoar_handle_to_ptr",
			Args: []nir.Value{p}, RetType: "i8*"})
		src = ptr
	}

	bodySize := int64(n.bodySlots) * 8
	fresh := vreg()
	if n.handle {
		body.AddInst(&nir.CallInst{Result: fresh, Func: "nsoar_struct_new",
			Args: []nir.Value{&nir.ConstInt{Val: bodySize}}, RetType: "i8*"})
	} else {
		body.AddInst(&nir.CallInst{Result: fresh, Func: "nsoar_struct_new",
			Args: []nir.Value{&nir.ConstInt{Val: bodySize}}, RetType: "i8*"})
	}
	ok := vreg()
	body.AddInst(&nir.ICmpInst{Result: ok, Cond: "ne", LHS: fresh,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i8*"})
	body.SetTerminator(&nir.CondBranchInst{Cond: ok, ThenBlock: alloc, ElseBlock: exit})

	// 整块拷贝（与本体内联布局一致），再按 tag 克隆当前变体的非标量字段。
	alloc.AddInst(&nir.CallInst{Func: "nsoar_mem_copy",
		Args: []nir.Value{fresh, src, &nir.ConstInt{Val: bodySize}}, RetType: "void"})
	tag := vreg()
	alloc.AddInst(&nir.LoadInst{Result: tag, Typ: "i64", Ptr: src})

	varBlocks := make([]*nir.BasicBlock, len(n.variants))
	for i := range n.variants {
		varBlocks[i] = fn.NewBlock("var")
	}
	checker := alloc
	for vi := range n.variants {
		next := exit
		var nextCheck *nir.BasicBlock
		if vi+1 < len(n.variants) {
			nextCheck = fn.NewBlock("chk")
			next = nextCheck
		}
		c := vreg()
		checker.AddInst(&nir.ICmpInst{Result: c, Cond: "eq", LHS: tag,
			RHS: &nir.ConstInt{Val: int64(vi)}, Typ: "i64"})
		checker.SetTerminator(&nir.CondBranchInst{Cond: c, ThenBlock: varBlocks[vi], ElseBlock: next})
		if nextCheck != nil {
			checker = nextCheck
		}
	}
	finish := func(b *nir.BasicBlock) {
		if n.handle {
			h := vreg()
			b.AddInst(&nir.CallInst{Result: h, Func: "nsoar_ptr_to_handle",
				Args: []nir.Value{fresh}, RetType: "i64"})
			b.SetTerminator(&nir.ReturnInst{Val: h})
			return
		}
		b.SetTerminator(&nir.ReturnInst{Val: fresh})
	}
	for vi, vs := range n.variants {
		var off int64 = 8
		for k, f := range vs {
			if f.kind != 'i' && f.kind != 'w' {
				cloneFieldInto(varBlocks[vi], src, fresh, off, f, children[vi][k], vreg)
			}
			off += f.width()
		}
		finish(varBlocks[vi])
	}

	exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	l.module.AddFunction(fn)
}

// ---------------------------------------------------------------------------
// 数组
// ---------------------------------------------------------------------------

func (l *lowerer) ensureArrayClone(n descNode) (string, bool) {
	if (n.kind != 'a' && n.kind != 'A') || len(n.fields) != 1 {
		return "", false
	}
	elem := n.fields[0]
	if !l.cloneSupported(elem) {
		return "", false
	}
	key := serialize(n)
	if name, ok := l.arrayClones[key]; ok {
		return name, name != ""
	}
	name := "arrclone_" + descHash(key)
	l.arrayClones[key] = name
	child := ""
	if !elem.inlineVal {
		// 内联值结构体元素由 cloneSlotInto 字段级递归，无需指针 ABI 子函数。
		var ok bool
		child, ok = l.ensureCloneChild(elem)
		if !ok {
			l.abandonReservedClone(name, "i64")
			delete(l.arrayClones, key)
			return "", false
		}
	}
	l.emitArrayCloneFunc(name, elem, child)
	return name, true
}

// emitArrayCloneFunc 生成 arrclone(h i64) -> i64（对齐 nClone 的 'a' 分支）。
func (l *lowerer) emitArrayCloneFunc(name string, elem descNode, child string) {
	fn := nir.NewFunction(name, "i64")
	fn.AddParam("h", "i64")

	entry := fn.NewBlock("entry")
	setup := fn.NewBlock("setup")
	cond := fn.NewBlock("cond")
	body := fn.NewBlock("body")
	next := fn.NewBlock("next")
	exit := fn.NewBlock("exit")
	nullExit := fn.NewBlock("nullexit")

	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	h := vreg()
	entry.AddInst(&nir.ValRefInst{Result: h, Name: "h", Typ: "i64"})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: h,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: setup, ElseBlock: nullExit})

	d := vreg()
	setup.AddInst(&nir.CallInst{Result: d, Func: "nsoar_array_data_h",
		Args: []nir.Value{h}, RetType: "i8*"})
	cnt := vreg()
	setup.AddInst(&nir.CallInst{Result: cnt, Func: "nsoar_array_len",
		Args: []nir.Value{d}, RetType: "i64"})
	fresh := vreg()
	setup.AddInst(&nir.CallInst{Result: fresh, Func: "nsoar_array_clone_new",
		Args: []nir.Value{&nir.ConstInt{Val: elem.width()}, cnt}, RetType: "i64"})
	ok := vreg()
	setup.AddInst(&nir.ICmpInst{Result: ok, Cond: "ne", LHS: fresh,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
	setup.SetTerminator(&nir.CondBranchInst{Cond: ok, ThenBlock: cond, ElseBlock: nullExit})

	slot := vreg()
	cond.AddInst(&nir.AllocaInst{Result: slot, Typ: "i64"})
	cond.AddInst(&nir.StoreInst{Val: &nir.ConstInt{Val: 0}, Ptr: slot})
	// 目标数组元素区只需解析一次（循环内不变）。
	fd := vreg()
	cond.AddInst(&nir.CallInst{Result: fd, Func: "nsoar_array_data_h",
		Args: []nir.Value{fresh}, RetType: "i8*"})
	// 注意：cond 块也承担初始化，随后跳到 loadCond 判断。
	loadCond := fn.NewBlock("loadcond")
	cond.SetTerminator(&nir.BranchInst{Target: loadCond})

	i := vreg()
	loadCond.AddInst(&nir.LoadInst{Result: i, Typ: "i64", Ptr: slot})
	c := vreg()
	loadCond.AddInst(&nir.ICmpInst{Result: c, Cond: "slt", LHS: i, RHS: cnt, Typ: "i64"})
	loadCond.SetTerminator(&nir.CondBranchInst{Cond: c, ThenBlock: body, ElseBlock: exit})

	sp := vreg()
	body.AddInst(&nir.CallInst{Result: sp, Func: "nsoar_array_get",
		Args:    []nir.Value{d, i, &nir.ConstInt{Val: elem.width()}},
		RetType: "i8*", BoundsProven: true, NullProven: true})
	dp := vreg()
	body.AddInst(&nir.CallInst{Result: dp, Func: "nsoar_array_get",
		Args:    []nir.Value{fd, i, &nir.ConstInt{Val: elem.width()}},
		RetType: "i8*", BoundsProven: true, NullProven: true})
	cloneSlotInto(body, sp, dp, elem, child, vreg)
	body.SetTerminator(&nir.BranchInst{Target: next})

	i2 := vreg()
	next.AddInst(&nir.AddInst{Result: i2, LHS: i, RHS: &nir.ConstInt{Val: 1}, Typ: "i64"})
	next.AddInst(&nir.StoreInst{Val: i2, Ptr: slot})
	next.SetTerminator(&nir.BranchInst{Target: loadCond})

	exit.SetTerminator(&nir.ReturnInst{Val: fresh})
	nullExit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	l.module.AddFunction(fn)
}

// ---------------------------------------------------------------------------
// Map
// ---------------------------------------------------------------------------

func (l *lowerer) ensureMapClone(n descNode) (string, bool) {
	if n.kind != 'm' || len(n.fields) != 1 || !l.cloneSupported(n) {
		return "", false
	}
	val := n.fields[0]
	key := string(n.keyKind) + "|" + serialize(val)
	if name, ok := l.mapClones[key]; ok {
		return name, name != ""
	}
	name := "mapclone_" + descHash(key)
	l.mapClones[key] = name
	cb, ok := l.ensureMapCloneCallback(n.keyKind, val)
	if !ok {
		l.abandonReservedClone(name, "i64")
		delete(l.mapClones, key)
		return "", false
	}
	l.emitMapCloneFunc(name, n.keyKind, val, cb)
	return name, true
}

// emitMapCloneFunc 生成 mapclone(h i64) -> i64：运行时建新 Map，回调逐条克隆值。
func (l *lowerer) emitMapCloneFunc(name string, keyKind byte, val descNode, cb string) {
	fn := nir.NewFunction(name, "i64")
	fn.AddParam("h", "i64")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	e := fn.NewBlock("entry")
	h := vreg()
	e.AddInst(&nir.ValRefInst{Result: h, Name: "h", Typ: "i64"})
	cbv := vreg()
	e.AddInst(&nir.PtrToIntInst{Result: cbv, Ptr: &nir.FunctionRef{Name: cb}, Typ: "i64"})
	r := vreg()
	e.AddInst(&nir.CallInst{Result: r, Func: "nsoar_map_clone_h",
		Args: []nir.Value{h, cbv, &nir.ConstInt{Val: int64(keyKind)},
			&nir.ConstInt{Val: val.width()}},
		RetType: "i64"})
	e.SetTerminator(&nir.ReturnInst{Val: r})
	l.module.AddFunction(fn)
}

// ensureMapCloneCallback 生成遍历回调（dstH i64, k i8*, v i8*）：
// 把源值克隆后插进新 Map。
func (l *lowerer) ensureMapCloneCallback(keyKind byte, val descNode) (string, bool) {
	key := string(keyKind) + "|" + serialize(val)
	if name, ok := l.mapCloneCbs[key]; ok {
		return name, name != ""
	}
	name := "mapcbs_" + descHash(key)
	l.mapCloneCbs[key] = name
	child := ""
	if !val.inlineVal {
		// 内联值结构体由回调内直接字段级克隆，无需指针 ABI 子函数。
		var ok bool
		child, ok = l.ensureCloneChild(val)
		if !ok {
			l.abandonReservedClone(name, "void")
			delete(l.mapCloneCbs, key)
			return "", false
		}
	}
	l.emitMapCloneCallback(name, keyKind, val, child)
	return name, true
}

func (l *lowerer) emitMapCloneCallback(name string, keyKind byte, val descNode, child string) {
	fn := nir.NewFunction(name, "void")
	fn.AddParam("dstH", "i64")
	fn.AddParam("k", "i8*")
	fn.AddParam("v", "i8*")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	e := fn.NewBlock("entry")

	dst := vreg()
	e.AddInst(&nir.ValRefInst{Result: dst, Name: "dstH", Typ: "i64"})
	k := vreg()
	e.AddInst(&nir.ValRefInst{Result: k, Name: "k", Typ: "i8*"})
	v := vreg()
	e.AddInst(&nir.ValRefInst{Result: v, Name: "v", Typ: "i8*"})

	// 键槽里存的是键**值**：字符串键是 i8* 指针，其余键是机器字（i64）。
	keyVal := vreg()
	if keyKind == 's' {
		kp := vreg()
		e.AddInst(&nir.LoadInst{Result: kp, Typ: "i8*", Ptr: k})
		e.AddInst(&nir.PtrToIntInst{Result: keyVal, Ptr: kp, Typ: "i64"})
	} else {
		e.AddInst(&nir.LoadInst{Result: keyVal, Typ: "i64", Ptr: k})
	}

	valPtr := v
	if val.inlineVal {
		// 内联值槽：先按字段语义克隆到临时本体（string/fn retain、嵌套
		// 递归），再整块复制进新 Map 节点（mapSetPtrRaw 按 valSize 拷贝）。
		tmp := vreg()
		e.AddInst(&nir.StackAllocInst{Result: tmp, Size: val.width()})
		cloneInlineInto(e, v, tmp, val, vreg)
		valPtr = tmp
	} else {
		switch val.kind {
		case 'i', 'w':
			// 惰性标量：值槽原样拷贝（mapSetPtrRaw 按 valSize 复制）。
		case 's':
			p := vreg()
			e.AddInst(&nir.LoadInst{Result: p, Typ: "i8*", Ptr: v})
			e.AddInst(&nir.CallInst{Func: "nsoar_string_retain", Args: []nir.Value{p}, RetType: "void"})
			// 直接传源槽：值槽里就是要存的指针。
		case 'f':
			p := vreg()
			e.AddInst(&nir.LoadInst{Result: p, Typ: "i8*", Ptr: v})
			e.AddInst(&nir.CallInst{Func: "nsoar_closure_retain", Args: []nir.Value{p}, RetType: "void"})
		case 'a', 'A', 'm':
			h := vreg()
			e.AddInst(&nir.LoadInst{Result: h, Typ: "i64", Ptr: v})
			cv := vreg()
			e.AddInst(&nir.CallInst{Result: cv, Func: child, Args: []nir.Value{h}, RetType: "i64"})
			tmp := vreg()
			e.AddInst(&nir.AllocaInst{Result: tmp, Typ: "i64"})
			e.AddInst(&nir.StoreInst{Val: cv, Ptr: tmp})
			valPtr = tmp
		case 'S', 'T', 'D', 'R':
			p := vreg()
			e.AddInst(&nir.LoadInst{Result: p, Typ: "i8*", Ptr: v})
			cv := vreg()
			e.AddInst(&nir.CallInst{Result: cv, Func: child, Args: []nir.Value{p}, RetType: "i8*"})
			tmp := vreg()
			e.AddInst(&nir.AllocaInst{Result: tmp, Typ: "i8*"})
			e.AddInst(&nir.StoreInst{Val: cv, Ptr: tmp})
			valPtr = tmp
		}
	}
	e.AddInst(&nir.CallInst{Func: "nsoar_map_set_ptr_raw",
		Args: []nir.Value{dst, keyVal, valPtr,
			&nir.ConstInt{Val: val.width()}, &nir.ConstInt{Val: int64(keyKind)}},
		RetType: "void"})
	e.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
}

// ---------------------------------------------------------------------------
// 用户 clone
// ---------------------------------------------------------------------------

func (l *lowerer) ensureUserClone(n descNode) (string, bool) {
	if n.kind != 'D' || len(n.fields) != 1 {
		return "", false
	}
	inner := n.fields[0]
	if n.cloner == "" && !l.cloneSupported(inner) {
		return "", false
	}
	key := "D:" + n.cloner + ":" + serialize(inner)
	if name, ok := l.userClones[key]; ok {
		return name, name != ""
	}
	name := "userclone_" + descHash(key)
	l.userClones[key] = name
	if n.cloner == "" {
		// 无用户 clone：按内层描述克隆（与运行时 nClone 的 'D' 回退一致）。
		child, ok := l.ensureCloneChild(inner)
		if !ok {
			l.abandonReservedClone(name, "i8*")
			delete(l.userClones, key)
			return "", false
		}
		if n.handle {
			l.emitUserCloneFallbackHandle(name, child)
			return name, true
		}
		l.emitUserCloneFallback(name, child)
		return name, true
	}
	if n.handle {
		l.emitUserCloneFuncHandle(name, n.cloner)
		return name, true
	}
	size := l.descNodeSize(inner, map[string]bool{})
	l.emitUserCloneFunc(name, n.cloner, size)
	return name, true
}

// emitUserCloneFallbackHandle 无用户 clone 的句柄版：转发到内层句柄克隆。
func (l *lowerer) emitUserCloneFallbackHandle(name, child string) {
	fn := nir.NewFunction(name, "i64")
	fn.AddParam("src", "i64")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	e := fn.NewBlock("entry")
	p := vreg()
	e.AddInst(&nir.ValRefInst{Result: p, Name: "src", Typ: "i64"})
	if child == "" {
		e.SetTerminator(&nir.ReturnInst{Val: p})
		l.module.AddFunction(fn)
		return
	}
	cv := vreg()
	e.AddInst(&nir.CallInst{Result: cv, Func: child, Args: []nir.Value{p}, RetType: "i64"})
	e.SetTerminator(&nir.ReturnInst{Val: cv})
	l.module.AddFunction(fn)
}

// emitUserCloneFuncHandle 用户 clone 的句柄版：用户函数本身返回独立句柄，
// 不再做「复制到独立块」——MAL 下没有堆，clone 的返回值就是新对象。
func (l *lowerer) emitUserCloneFuncHandle(name, cloner string) {
	fn := nir.NewFunction(name, "i64")
	fn.AddParam("src", "i64")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	entry := fn.NewBlock("entry")
	callb := fn.NewBlock("call")
	exit := fn.NewBlock("exit")
	p := vreg()
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "src", Typ: "i64"})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: callb, ElseBlock: exit})
	v := vreg()
	callb.AddInst(&nir.CallInst{Result: v, Func: cloner, Args: []nir.Value{p}, RetType: "i64"})
	callb.SetTerminator(&nir.ReturnInst{Val: v})
	exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	l.module.AddFunction(fn)
}

// emitUserCloneFallback 无用户 clone 时转发到内层克隆函数。
func (l *lowerer) emitUserCloneFallback(name, child string) {
	fn := nir.NewFunction(name, "i8*")
	fn.AddParam("src", "i8*")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	e := fn.NewBlock("entry")
	p := vreg()
	e.AddInst(&nir.ValRefInst{Result: p, Name: "src", Typ: "i8*"})
	if child == "" {
		e.SetTerminator(&nir.ReturnInst{Val: p})
	} else {
		cv := vreg()
		e.AddInst(&nir.CallInst{Result: cv, Func: child, Args: []nir.Value{p}, RetType: "i8*"})
		e.SetTerminator(&nir.ReturnInst{Val: cv})
	}
	l.module.AddFunction(fn)
}

// emitUserCloneFunc 生成用户 clone 包装：
//
//	v = <userClone>(src)
//	if v != null && size > 0 { heap = zeroed(size); copy(heap, v, size); return heap }
//	return v
//
// 与运行时 nClone 的 'D' 分支逐条一致：用户 clone 的返回值可能落在 arena
// 帧里，交给容器前必须复制到独立块（否则容器析构会 free arena 指针）。
func (l *lowerer) emitUserCloneFunc(name, cloner string, size int64) {
	fn := nir.NewFunction(name, "i8*")
	fn.AddParam("src", "i8*")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	entry := fn.NewBlock("entry")
	callb := fn.NewBlock("call")
	alloc := fn.NewBlock("alloc")
	copyb := fn.NewBlock("copy")
	retv := fn.NewBlock("retv")
	exit := fn.NewBlock("exit")

	p := vreg()
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "src", Typ: "i8*"})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i8*"})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: callb, ElseBlock: exit})

	v := vreg()
	callb.AddInst(&nir.CallInst{Result: v, Func: cloner, Args: []nir.Value{p}, RetType: "i8*"})
	vnn := vreg()
	callb.AddInst(&nir.ICmpInst{Result: vnn, Cond: "ne", LHS: v,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i8*"})
	if size > 0 {
		callb.SetTerminator(&nir.CondBranchInst{Cond: vnn, ThenBlock: alloc, ElseBlock: retv})
	} else {
		callb.SetTerminator(&nir.BranchInst{Target: retv})
	}

	if size > 0 {
		heap := vreg()
		alloc.AddInst(&nir.CallInst{Result: heap, Func: "nsoar_struct_new",
			Args: []nir.Value{&nir.ConstInt{Val: size}}, RetType: "i8*"})
		hok := vreg()
		alloc.AddInst(&nir.ICmpInst{Result: hok, Cond: "ne", LHS: heap,
			RHS: &nir.ConstInt{Val: 0}, Typ: "i8*"})
		alloc.SetTerminator(&nir.CondBranchInst{Cond: hok, ThenBlock: copyb, ElseBlock: retv})

		copyb.AddInst(&nir.CallInst{Func: "nsoar_mem_copy",
			Args: []nir.Value{heap, v, &nir.ConstInt{Val: size}}, RetType: "void"})
		copyb.SetTerminator(&nir.ReturnInst{Val: heap})
	}

	retv.SetTerminator(&nir.ReturnInst{Val: v})
	exit.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
	l.module.AddFunction(fn)
}

// descNodeSize 结构体本体的静态字节数（对齐运行时 cloneBodySize：
// 'S' 累加槽宽、'@N' 查表递归；其余返回 0 = 不做本体复制）。
func (l *lowerer) descNodeSize(n descNode, seen map[string]bool) int64 {
	switch n.kind {
	case 'S':
		var total int64
		for _, f := range n.fields {
			total += fieldWidth(f)
		}
		return total
	case 'R':
		key := n.table + "\x00" + strconv.Itoa(n.frag)
		if seen[key] {
			return 0
		}
		frag := descFragment(n.table, n.frag)
		if frag == "" {
			return 0
		}
		seen[key] = true
		sub := &descCursor{s: frag, table: n.table,
			seen: map[int]bool{n.frag: true}, tbl: l.descTables()}
		root, ok := sub.parse()
		if !ok {
			return 0
		}
		return l.descNodeSize(root, seen)
	}
	return 0
}

// ---------------------------------------------------------------------------
// 递归类型表片段
// ---------------------------------------------------------------------------

func (l *lowerer) ensureFragmentClone(n descNode) (string, bool) {
	key := n.table + "\x00" + strconv.Itoa(n.frag)
	if name, ok := l.fragClones[key]; ok {
		return name, name != ""
	}
	frag := descFragment(n.table, n.frag)
	if frag == "" {
		l.fragClones[key] = ""
		return "", false
	}
	c := &descCursor{s: frag, table: n.table,
		seen: map[int]bool{n.frag: true}, tbl: l.descTables()}
	root, ok := c.parse()
	if !ok || !l.cloneSupported(root) {
		l.fragClones[key] = ""
		return "", false
	}
	name := "fragclone_" + descHash(key)
	l.fragClones[key] = name
	switch root.kind {
	case 'S':
		children := make([]string, len(root.fields))
		for i, f := range root.fields {
			cn, ok2 := l.ensureCloneChild(f)
			if !ok2 {
				l.emitFragmentCloneFallback(name, n)
				return "", false
			}
			children[i] = cn
		}
		l.emitStructCloneFunc(name, root, children)
		return name, true
	case 'T':
		children := make([][]string, len(root.variants))
		for vi, vs := range root.variants {
			children[vi] = make([]string, len(vs))
			for k, f := range vs {
				cn, ok2 := l.ensureCloneChild(f)
				if !ok2 {
					l.emitFragmentCloneFallback(name, n)
					return "", false
				}
				children[vi][k] = cn
			}
		}
		l.emitEnumCloneFunc(name, root, children)
		return name, true
	}
	l.fragClones[key] = ""
	return "", false
}

// emitFragmentCloneFallback 片段不可展开时回退运行时解释器（符号闭合）。
func (l *lowerer) emitFragmentCloneFallback(name string, n descNode) {
	fn := nir.NewFunction(name, "i8*")
	fn.AddParam("src", "i8*")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	e := fn.NewBlock("entry")
	p := vreg()
	e.AddInst(&nir.ValRefInst{Result: p, Name: "src", Typ: "i8*"})
	cv := vreg()
	e.AddInst(&nir.CallInst{Result: cv, Func: "nsoar_clone_desc",
		Args: []nir.Value{p,
			&nir.ConstCString{Val: "@" + strconv.Itoa(n.frag) + "-"},
			&nir.ConstCString{Val: n.table}},
		RetType: "i8*"})
	e.SetTerminator(&nir.ReturnInst{Val: cv})
	l.module.AddFunction(fn)
}

// cloneNoopFunc 恒等克隆（空/惰性 desc 的运行时语义：返回入参本身）。
func (l *lowerer) cloneNoopFunc(handle bool) string {
	name := "clone_noop_i8"
	typ := "i8*"
	if handle {
		name = "clone_noop_i64"
		typ = "i64"
	}
	key := "\x00" + name
	if _, ok := l.structClones[key]; !ok {
		l.structClones[key] = name
		fn := nir.NewFunction(name, typ)
		fn.AddParam("v", typ)
		e := fn.NewBlock("entry")
		v := &nir.VirtualRegister{ID: l.nextVRID()}
		e.AddInst(&nir.ValRefInst{Result: v, Name: "v", Typ: typ})
		e.SetTerminator(&nir.ReturnInst{Val: v})
		l.module.AddFunction(fn)
	}
	return name
}

// cloneStringFunc 字符串的「克隆」= ARC retain（本体共享，引用计数 +1）。
func (l *lowerer) cloneStringFunc() string {
	const name = "clone_string"
	if _, ok := l.structClones["\x00"+name]; !ok {
		l.structClones["\x00"+name] = name
		fn := nir.NewFunction(name, "i8*")
		fn.AddParam("v", "i8*")
		e := fn.NewBlock("entry")
		v := &nir.VirtualRegister{ID: l.nextVRID()}
		e.AddInst(&nir.ValRefInst{Result: v, Name: "v", Typ: "i8*"})
		e.AddInst(&nir.CallInst{Func: "nsoar_string_retain",
			Args: []nir.Value{v}, RetType: "void"})
		e.SetTerminator(&nir.ReturnInst{Val: v})
		l.module.AddFunction(fn)
	}
	return name
}

// cloneClosureFunc 函数值的「克隆」= 闭包对象 ARC retain。
func (l *lowerer) cloneClosureFunc() string {
	const name = "clone_closure"
	if _, ok := l.structClones["\x00"+name]; !ok {
		l.structClones["\x00"+name] = name
		fn := nir.NewFunction(name, "i8*")
		fn.AddParam("v", "i8*")
		e := fn.NewBlock("entry")
		v := &nir.VirtualRegister{ID: l.nextVRID()}
		e.AddInst(&nir.ValRefInst{Result: v, Name: "v", Typ: "i8*"})
		e.AddInst(&nir.CallInst{Func: "nsoar_closure_retain",
			Args: []nir.Value{v}, RetType: "void"})
		e.SetTerminator(&nir.ReturnInst{Val: v})
		l.module.AddFunction(fn)
	}
	return name
}
