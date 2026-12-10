package nirlower

import (
	"Nsoar/nir"
	"fmt"
	"strconv"
)

// ============================================================================
// S2-E3：运行时去 desc —— 编译期生成「槽级」析构/克隆原语
//
// 运行时控制块（shared / channel / task 结果 / Map / 切片）不再保存 desc
// 字符串；编译器在降级期把这些调用点改写为函数指针，运行时只做布局与调用：
//
//	slotdrop_<hash>(p i8*)          释放 p 槽里的值（0 = 惰性，无操作）
//	slotclone_<hash>(src, dst i8*)  把 src 槽的值克隆进 dst 槽（0 = 位拷贝）
//
// 槽地址由运行时给（通道单元值槽、shared value 槽、Map 节点值槽），
// 生成函数只按类型语义读写该槽，不接触物理布局（MAL §9.8）。
// ============================================================================

// generateValueFuncs 扫描并改写携带 desc 的运行时调用点。
func (l *lowerer) generateValueFuncs() {
	l.slotDrops = map[string]string{}
	l.slotClones = map[string]string{}
	l.valDrops = map[string]string{}

	for _, fn := range l.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		for _, b := range fn.Blocks {
			// 插入 PtrToInt 时下标会变化，用显式下标循环。
			for bi := 0; bi < len(b.Instrs); bi++ {
				// Map 删除是 NIR 伪指令（由 codegen 直接发射）：填 DropFn。
				if d, ok := b.Instrs[bi].(*nir.MapDelInst); ok {
					l.planMapDel(d)
					continue
				}
				c, ok := b.Instrs[bi].(*nir.CallInst)
				if !ok {
					continue
				}
				switch c.Func {
				case "nsoar_shared_new":
					// (value, desc, table) → (value, slotdrop)
					l.rewriteDescArg(b, &bi, c, 1, 2, c.Args[0], "drop", "shared_new")
				case "nsoar_chan_new", "nsoar_chan_new_unbounded", "nsoar_chan_new_spsc",
					"nsoar_chan_new_spsc_auto", "nsoar_chan_new_recvonly":
					// (cap, desc, table) → (cap, slotdrop)
					l.rewriteDescArg(b, &bi, c, 1, 2, c.Args[0], "drop", c.Func)
				case "nsoar_map_set_desc_s", "nsoar_map_set_desc_i":
					// (m, key, v, desc, valSize) → (m, key, v, slotdrop, valSize)
					fnArg := l.slotFnArg(b, &bi, c.Args[3], "", "drop", c.Func)
					c.Args = []nir.Value{c.Args[0], c.Args[1], c.Args[2], fnArg, c.Args[4]}
				case "nsoar_map_values_desc_h", "nsoar_map_values_desc":
					// (mapVal, desc, table, valSize, elemSize)
					//   → (mapVal, slotclone, valSize, elemSize)
					fnArg := l.slotFnArg(b, &bi, c.Args[1], "", "clone", c.Func)
					c.Args = []nir.Value{c.Args[0], fnArg, c.Args[3], c.Args[4]}
				case "nsoar_array_slice_desc_h", "nsoar_array_slice_desc":
					// (src, low, high, elemSize, desc, table)
					//   → (src, low, high, elemSize, slotclone)
					fnArg := l.slotFnArg(b, &bi, c.Args[4], "", "clone", c.Func)
					c.Args = []nir.Value{c.Args[0], c.Args[1], c.Args[2], c.Args[3], fnArg}
				case "nsoar_task_spawn_ex":
					l.rewriteTaskSpawn(b, &bi, c, 6)
				case "nsoar_task_spawn_st":
					l.rewriteTaskSpawn(b, &bi, c, 9)
				case "nsoar_drop_desc":
					// (value i8*, desc, table) → (slotdrop 值形态)
					l.rewriteValueDrop(c, false, false)
				case "nsoar_release_desc":
					// release 语义：只释放堆字段、保留本体（见 rewriteValueDrop）
					l.rewriteValueDrop(c, false, true)
				case "nsoar_drop_desc_h":
					// (handle i64, desc, table) → (句柄形态)
					l.rewriteValueDrop(c, true, false)
				case "nsoar_release_desc_h":
					l.rewriteValueDrop(c, true, true)
				}
			}
		}
		// 取消清理内嵌的 DropInst 不会经过 lowerDrop：在此规划槽级析构。
		// 两处来源：
		//   · CancelDropsInst —— 普通路径上的取消清理指令；
		//   · CallInst.CancelDrops —— 调用点的清理素材（状态机取消块使用）。
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if cd, ok := inst.(*nir.CancelDropsInst); ok {
					l.planCancelDrop(fn, &cd.Drop)
					continue
				}
				if c, ok := inst.(*nir.CallInst); ok {
					for i := range c.CancelDrops {
						l.planCancelDrop(fn, &c.CancelDrops[i])
					}
				}
			}
		}
	}
}

// planCancelDrop 为取消清理规划槽级析构（变量槽地址由 codegen 提供）。
// 内联变量槽（P2b-2c）保持 inline 语义；其余根位置按「槽存指针」处理。
func (l *lowerer) planCancelDrop(fn *nir.Function, d *nir.CancelDrop) {
	if d.DropperFn != "" || d.PooledFree {
		return
	}
	if d.DropType == nil {
		return
	}
	root := l.coreDescNode(d.DropType, d.ArenaElem)
	if !l.inlineByFn[fn][d.Name] {
		root = rootValueNode(root)
	}
	name, ok := l.ensureSlotDrop(root)
	if !ok {
		panic("lower: 取消清理值类型无法在编译期展开")
	}
	if name == "" {
		name = l.slotNoopFunc()
	}
	d.DropFn = name
}

// assertNoDescDispatch 降级后不得再有 desc 解释入口。
//
// 运行时去 desc（S2-E3）的硬不变量：所有释放/克隆语义都必须在编译期
// 展开成函数调用；残留任何一处都意味着某条路径漏迁移（运行期类型分派），
// 必须编译期报错而不是留到运行期。
func (l *lowerer) assertNoDescDispatch() {
	bad := map[string]bool{
		"nsoar_drop_desc": true, "nsoar_drop_desc_h": true,
		"nsoar_release_desc": true, "nsoar_release_desc_h": true,
		"nsoar_clone_desc": true, "nsoar_clone_desc_h": true,
	}
	for _, fn := range l.module.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if c, ok := inst.(*nir.CallInst); ok && bad[c.Func] {
					desc := ""
					argKind := ""
					if len(c.Args) > 1 {
						argKind = fmt.Sprintf("%T", c.Args[1])
						if s, ok := constStrVal(c.Args[1]); ok {
							desc = s
						}
					}
					panic("lower: 函数 " + fn.Name + " 残留 desc 解释调用 " + c.Func +
						"（args=" + strconv.Itoa(len(c.Args)) + " desc=" + desc + " arg1=" + argKind +
						"，S2-E3 要求全部在编译期展开）")
				}
			}
		}
	}
}

// slotNoopFunc 共享的空槽级析构（惰性值：取消清理仍需一个可调用符号）。
func (l *lowerer) slotNoopFunc() string {
	const name = "slotdrop_noop"
	if _, ok := l.slotDrops["\x00noop"]; !ok {
		l.slotDrops["\x00noop"] = name
		fn := nir.NewFunction(name, "void")
		fn.AddParam("p", "i8*")
		fn.NewBlock("entry").SetTerminator(&nir.ReturnInst{})
		l.module.AddFunction(fn)
	}
	return name
}

// rewriteValueDrop 把 nsoar_drop_desc[_h](value, desc, table) 改写为
// 值形态的生成析构（valdrop/valdroph，参数只有 value）。
//
// releaseOnly 区分两种**语义不同**的原语：
//   - nsoar_drop_desc[_h]：连本体一起回收（值独占本体）；
//   - nsoar_release_desc[_h]：只释放堆字段、**保留本体**（本体不归调用方，
//     如 arena 数组的元素槽、栈内联值、只读形参视图）。
//
// 合并两者的后果极严重：本体不归自己所有时仍走 nsoar_free_body，会把
// 「大块分配中间的地址」当成独立对象压回静态 region 的空闲链，后续分配
// 拿到腐坏块 → 段错误。详见 lowerer.structRels 的说明。
func (l *lowerer) rewriteValueDrop(c *nir.CallInst, handle, releaseOnly bool) {
	table := ""
	if len(c.Args) >= 3 {
		table, _ = constStrVal(c.Args[2])
	}
	root, ok := l.descArgNode(c.Args[1], table)
	if !ok {
		panic("lower: " + c.Func + " 的 desc 解析失败")
	}
	root = rootValueNode(root)
	if root.kind == 'i' {
		if handle {
			c.Func = l.ensureValNoop(true)
		} else {
			c.Func = l.ensureValNoop(false)
		}
		c.Args = c.Args[:1]
		return
	}
	name, ok := l.ensureValVariant(root, handle, releaseOnly)
	if !ok {
		panic("lower: " + c.Func + " 的类型无法在编译期展开: " +
			l.firstUnsupported(root) + " desc=" + serialize(root))
	}
	c.Func = name
	c.Args = c.Args[:1]
}

// ensureValNoop 共享的值形态空析构。
func (l *lowerer) ensureValNoop(handle bool) string {
	key := "\x00noop"
	name := "valdrop_noop"
	typ := "i8*"
	if handle {
		key = "\x00nooph"
		name = "valdroph_noop"
		typ = "i64"
	}
	if _, ok := l.valDrops[key]; !ok {
		l.valDrops[key] = name
		fn := nir.NewFunction(name, "void")
		fn.AddParam("v", typ)
		fn.NewBlock("entry").SetTerminator(&nir.ReturnInst{})
		l.module.AddFunction(fn)
	}
	return name
}

// ensureValDrop 生成「值形态」的析构（drop 语义：连本体一起回收）。
func (l *lowerer) ensureValDrop(n descNode, handle bool) (string, bool) {
	return l.ensureValVariant(n, handle, false)
}

// ensureValRel 生成「值形态」的释放（release 语义：只释放堆字段、保留本体）。
func (l *lowerer) ensureValRel(n descNode, handle bool) (string, bool) {
	return l.ensureValVariant(n, handle, true)
}

// ensureValVariant 生成「值形态」的析构/释放：
//
//	valdrop_<hash>(v i8*)   v 是值本体指针（结构体/字符串/闭包）
//	valdroph_<hash>(h i64)  h 是句柄（数组/Map）
//	valrel_<hash> / valrelh_<hash>   release 语义（不回收根本体）
//
// 值先落进本地槽再复用 emitNodeRelease 的槽语义，保持与所有其它路径一致。
//
// releaseOnly 只影响**根**这一层：结构体/枚举/片段的子函数换成
// structrel_/enumrel_/fragrel_（不 free 本体）；字段与容器元素的子函数
// 仍是完整析构（它们的本体是独立分配，必须回收）。
func (l *lowerer) ensureValVariant(n descNode, handle, releaseOnly bool) (string, bool) {
	mode := "v:"
	prefix := "valdrop_"
	if handle {
		mode = "h:"
		prefix = "valdroph_"
	}
	if releaseOnly {
		if handle {
			mode = "rh:"
			prefix = "valrelh_"
		} else {
			mode = "rv:"
			prefix = "valrel_"
		}
	}
	if !nodeNeedsRelease(n) {
		return l.ensureValNoop(handle), true
	}
	if !l.nodeSupported(n) {
		return "", false
	}
	key := mode + serialize(n)
	if name, ok := l.valDrops[key]; ok {
		return name, name != ""
	}
	name := prefix + descHash(key)
	l.valDrops[key] = name
	child, ok := l.ensureValChild(n, releaseOnly)
	if !ok {
		l.abandonReserved(name, nir.Param{Name: "v", Type: "i8*"})
		delete(l.valDrops, key)
		return "", false
	}
	l.emitValDropFunc(name, n, child, handle)
	return name, true
}

// ensureValChild 取根节点的子函数：release 语义下用「不回收本体」的变体。
func (l *lowerer) ensureValChild(n descNode, releaseOnly bool) (string, bool) {
	if !releaseOnly {
		return l.ensureChild(n)
	}
	switch n.kind {
	case 'S':
		return l.ensureStructRel(n)
	case 'T':
		return l.ensureEnumRel(n)
	case 'R':
		return l.ensureFragmentRel(n)
	}
	// 其余（'a'/'A'/'m'/'D'/'f'）：本体就是容器存储本身，句柄/指针由
	// 各自的运行时存储回收原语处理，与 drop 一致。
	return l.ensureChild(n)
}

// emitValDropFunc 生成值形态析构函数。
func (l *lowerer) emitValDropFunc(name string, n descNode, child string, handle bool) {
	fn := nir.NewFunction(name, "void")
	typ := "i8*"
	if handle {
		typ = "i64"
	}
	fn.AddParam("v", typ)
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")

	v := vreg()
	entry.AddInst(&nir.ValRefInst{Result: v, Name: "v", Typ: typ})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: v,
		RHS: &nir.ConstInt{Val: 0}, Typ: typ})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: body, ElseBlock: exit})

	slot := vreg()
	body.AddInst(&nir.AllocaInst{Result: slot, Typ: "i8*"})
	body.AddInst(&nir.StoreInst{Val: v, Ptr: slot})
	emitNodeRelease(body, slot, 0, n, child, vreg)
	body.SetTerminator(&nir.BranchInst{Target: exit})
	exit.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
}

// planMapDel 为 Map 删除伪指令规划槽级析构（覆盖删除前释放旧值的语义）。
func (l *lowerer) planMapDel(d *nir.MapDelInst) {
	if d.DropType == nil {
		return
	}
	// Map 节点值槽是**容器槽**：内联值结构体按本体字节存储，析构
	// 槽级函数必须走 inline 语义（保留 inlineVal）。
	root := l.coreDescNode(d.DropType, false)
	name, ok := l.ensureSlotDrop(root)
	if !ok {
		panic("lower: map.del 值类型无法在编译期展开释放语义")
	}
	d.DropFn = name
}

// rewriteTaskSpawn 把任务结果的 desc 换成 (释放函数, 克隆函数) 两个指针。
//
// 规则与运行时旧 desc 判断一致：空/"i" → 两者皆 0；字符串（ARC 堆对象）
// 不克隆（保留原指针，所有权随任务槽移交）。
func (l *lowerer) rewriteTaskSpawn(b *nir.BasicBlock, bi *int, c *nir.CallInst, origArgs int) {
	if len(c.Args) != origArgs {
		panic("lower: 任务派生 ABI 参数个数不符（期望 " +
			strconv.Itoa(origArgs) + "）")
	}
	root, ok := l.descArgNode(c.Args[3], "")
	var dropArg, cloneArg nir.Value = &nir.ConstInt{Val: 0}, &nir.ConstInt{Val: 0}
	if !ok {
		panic("lower: 任务结果 desc 解析失败")
	}
	root = rootValueNode(root)
	if root.kind != 'i' {
		dropArg = l.slotFnArgNode(b, bi, root, "drop", "task_spawn")
		if root.kind != 's' {
			cloneArg = l.slotFnArgNode(b, bi, root, "clone", "task_spawn")
		}
	}
	args := []nir.Value{c.Args[0], c.Args[1], c.Args[2], dropArg, cloneArg}
	args = append(args, c.Args[4:]...)
	c.Args = args
}

// descArgNode 把描述实参解码为 lower 的 descNode（§8 D3：只接受结构化
// ConstDesc；字符串 desc 已经从 NIR 发射路径移除，出现即为编译器缺陷）。
// nil 描述返回 kind 'i'（惰性，无需规划）。
func (l *lowerer) descArgNode(v nir.Value, table string) (descNode, bool) {
	cd, ok := v.(*nir.ConstDesc)
	if !ok {
		if s, isStr := constStrVal(v); isStr {
			if s == "" || s == "i" {
				return descNode{kind: 'i'}, true
			}
			panic("lower: 残留字符串描述实参: " + s)
		}
		return descNode{}, false
	}
	if cd.Type == nil {
		return descNode{kind: 'i'}, true
	}
	return l.coreDescNode(cd.Type, false), true
}

// slotFnArg 把 desc 实参换成生成函数地址（或常量 0）；无法规划时 panic。
func (l *lowerer) slotFnArg(b *nir.BasicBlock, bi *int, descVal nir.Value, table,
	fnKind, api string) nir.Value {
	root, ok := l.descArgNode(descVal, table)
	if !ok {
		panic("lower: " + api + " 的 desc 解析失败")
	}
	return l.slotFnArgNode(b, bi, root, fnKind, api)
}

// slotFnArgNode 由已解析的节点取函数指针实参。
func (l *lowerer) slotFnArgNode(b *nir.BasicBlock, bi *int, root descNode,
	fnKind, api string) nir.Value {
	var name string
	var ok bool
	if fnKind == "clone" {
		name, ok = l.ensureSlotClone(root)
	} else {
		name, ok = l.ensureSlotDrop(root)
	}
	if !ok {
		panic("lower: " + api + " 的类型无法在编译期展开语义: " + serialize(root))
	}
	if name == "" {
		return &nir.ConstInt{Val: 0}
	}
	vr := &nir.VirtualRegister{ID: l.nextVRID()}
	ins := &nir.PtrToIntInst{Result: vr, Ptr: &nir.FunctionRef{Name: name}, Typ: "i64"}
	b.Instrs = append(b.Instrs, nil)
	copy(b.Instrs[*bi+1:], b.Instrs[*bi:])
	b.Instrs[*bi] = ins
	*bi++ // 跳过插入的指令
	return vr
}

// rewriteDescArg 把 (desc, table) 两个实参替换成单个函数指针实参。
// 用于 Shared/Chan 的**值槽**：槽里存的是指向本体的指针（根位置语义）。
func (l *lowerer) rewriteDescArg(b *nir.BasicBlock, bi *int, c *nir.CallInst,
	descIdx, tableIdx int, head nir.Value, fnKind, api string) {
	table, _ := constStrVal(c.Args[tableIdx])
	root, ok := l.descArgNode(c.Args[descIdx], table)
	if !ok {
		panic("lower: " + api + " 的 desc 解析失败")
	}
	fnArg := l.slotFnArgNode(b, bi, rootValueNode(root), fnKind, api)
	c.Args = []nir.Value{head, fnArg}
}

// ensureSlotDrop 取得（必要时生成）槽级析构函数。name=="" 表示惰性（无操作）。
func (l *lowerer) ensureSlotDrop(n descNode) (string, bool) {
	if !nodeNeedsRelease(n) {
		return "", true
	}
	if !l.nodeSupported(n) {
		return "", false
	}
	key := serialize(n)
	if name, ok := l.slotDrops[key]; ok {
		return name, true
	}
	name := "slotdrop_" + descHash(key)
	l.slotDrops[key] = name
	child, ok := l.ensureChild(n)
	if !ok {
		l.abandonReserved(name, nir.Param{Name: "p", Type: "i8*"})
		delete(l.slotDrops, key)
		return "", false
	}
	l.emitSlotDropFunc(name, n, child)
	return name, true
}

// emitSlotDropFunc 生成 slotdrop(p i8*)：释放 p 槽里的值。
func (l *lowerer) emitSlotDropFunc(name string, n descNode, child string) {
	fn := nir.NewFunction(name, "void")
	fn.AddParam("p", "i8*")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")

	p := vreg()
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "p", Typ: "i8*"})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p,
		RHS: &nir.ConstInt{Val: 0}, Typ: "i8*"})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: body, ElseBlock: exit})
	emitNodeReleaseSlot(body, p, n, child, vreg)
	body.SetTerminator(&nir.BranchInst{Target: exit})
	exit.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
}

// emitNodeReleaseSlot 槽级释放：inlineVal 节点表示槽里就是本体字节（数组
// 元素 / Map 值 / 容器槽），按字段偏移直接释放；其余节点槽里是值本身
// （指针/句柄/ARC 指针），走 emitNodeRelease。
func emitNodeReleaseSlot(block *nir.BasicBlock, p nir.Value, n descNode,
	child string, vreg func() *nir.VirtualRegister) {
	if n.inlineVal {
		emitInlineRelease(block, p, 0, n, vreg)
		return
	}
	emitNodeRelease(block, p, 0, n, child, vreg)
}

// ensureSlotClone 取得（必要时生成）槽级克隆函数。
// name=="" 表示惰性标量：运行时按槽宽位拷贝。
func (l *lowerer) ensureSlotClone(n descNode) (string, bool) {
	switch n.kind {
	case 'i', 'w':
		return "", true
	}
	if !l.cloneSupported(n) {
		return "", false
	}
	key := serialize(n)
	if name, ok := l.slotClones[key]; ok {
		return name, true
	}
	name := "slotclone_" + descHash(key)
	l.slotClones[key] = name
	child, ok := l.ensureCloneChild(n)
	if !ok {
		l.abandonReserved(name, nir.Param{Name: "src", Type: "i8*"},
			nir.Param{Name: "dst", Type: "i8*"})
		delete(l.slotClones, key)
		return "", false
	}
	l.emitSlotCloneFunc(name, n, child)
	return name, true
}

// emitSlotCloneFunc 生成 slotclone(src i8*, dst i8*)。
func (l *lowerer) emitSlotCloneFunc(name string, n descNode, child string) {
	fn := nir.NewFunction(name, "void")
	fn.AddParam("src", "i8*")
	fn.AddParam("dst", "i8*")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	e := fn.NewBlock("entry")
	src := vreg()
	e.AddInst(&nir.ValRefInst{Result: src, Name: "src", Typ: "i8*"})
	dst := vreg()
	e.AddInst(&nir.ValRefInst{Result: dst, Name: "dst", Typ: "i8*"})
	if n.inlineVal {
		// 容器槽：src/dst 指向内联本体字节，按字段语义复制（ARC 感知）。
		cloneInlineInto(e, src, dst, n, vreg)
	} else {
		cloneSlotInto(e, src, dst, n, child, vreg)
	}
	e.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
}
