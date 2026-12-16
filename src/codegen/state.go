package codegen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"fmt"
	"sort"
)

// ============================================================================
// 无栈状态机代码生成（backend=states）
//
// 每个状态机函数生成两份代码：
//   i32 name__resume(i8* frame, i32 status)   状态机本体
//   <原签名> name(参数...)                     普通 ABI 包装（非任务上下文使用，
//                                             挂起操作在该上下文阻塞执行）
//
// 状态机内所有值经帧槽往返（v1 保守策略，不做活跃分析）：
//   - 每条指令的结果统一 zext/bitcast/ptrtoint 成 i64 存入槽；
//   - 每次读取操作数从槽 load 后再转换回声明类型。
// 因此恢复后不需要重放任何求值链，跨挂起点的临时值天然可用。
// ============================================================================

// stateSlotKey 帧槽键（与 nir.ComputeFrameLayout 一致）
func vrSlotKey(id int) string { return fmt.Sprintf("v:%d", id) }

func (cg *Codegen) frameGEP(off int64) string {
	name := fmt.Sprintf("%%fsp.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %%__frame, i64 %d\n", name, off))
	return name
}

// toI64 把 LLVM 值规范化为 i64（存入帧槽）
func (cg *Codegen) toI64LLVM(val, lt string) string {
	if lt == "" {
		lt = "i64"
	}
	switch lt {
	case "i64", "":
		return val
	case "void":
		return "0"
	case "i1":
		t := fmt.Sprintf("%%nrm.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = zext i1 %s to i64\n", t, val))
		return t
	case "i8", "i16", "i32":
		t := fmt.Sprintf("%%nrm.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = zext %s %s to i64\n", t, lt, val))
		return t
	case "float":
		t := fmt.Sprintf("%%nrm.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast float %s to i32\n", t, val))
		t2 := fmt.Sprintf("%%nrm.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = zext i32 %s to i64\n", t2, t))
		return t2
	case "double":
		t := fmt.Sprintf("%%nrm.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast double %s to i64\n", t, val))
		return t
	default: // i8*/ptr/结构体指针
		t := fmt.Sprintf("%%nrm.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = ptrtoint %s %s to i64\n", t, lt, val))
		return t
	}
}

// fromI64 把帧槽中的 i64 还原为 typ
func (cg *Codegen) fromI64LLVM(val, lt string) string {
	if lt == "" {
		lt = "i64"
	}
	switch lt {
	case "i64", "":
		return val
	case "i1":
		t := fmt.Sprintf("%%inv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = trunc i64 %s to i1\n", t, val))
		return t
	case "i8", "i16", "i32":
		t := fmt.Sprintf("%%inv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = trunc i64 %s to %s\n", t, val, lt))
		return t
	case "float":
		t := fmt.Sprintf("%%inv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = trunc i64 %s to i32\n", t, val))
		t2 := fmt.Sprintf("%%inv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast i32 %s to float\n", t2, t))
		return t2
	case "double":
		t := fmt.Sprintf("%%inv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = bitcast i64 %s to double\n", t, val))
		return t
	default:
		if lt == "i64" {
			return val // P2b：区域所有者结构体/枚举本身就是 i64 句柄
		}
		t := fmt.Sprintf("%%inv.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = inttoptr i64 %s to %s\n", t, val, lt))
		return t
	}
}

// toI64 / fromI64 接受 NIR 类型名（float/string/自定义结构体…）
func (cg *Codegen) toI64(val, nirTyp string) string {
	if nirTyp == "" {
		nirTyp = "i64"
	}
	return cg.toI64LLVM(val, nir.MapTypeToLLVM(nirTyp))
}

func (cg *Codegen) fromI64(val, nirTyp string) string {
	if nirTyp == "" {
		nirTyp = "i64"
	}
	return cg.fromI64LLVM(val, nir.MapTypeToLLVM(nirTyp))
}

// loadVR 在状态机模式下从帧槽读取虚拟寄存器
func (cg *Codegen) loadVRState(vr *nir.VirtualRegister) (string, bool) {
	off, ok := cg.frameSlots[vrSlotKey(vr.ID)]
	if !ok {
		return "", false
	}
	typ := cg.vrTypes[vr.ID]
	p := cg.frameGEP(off)
	raw := fmt.Sprintf("%%ld.%d", cg.tmpCount)
	cg.tmpCount++
	// 128 位值占两字槽：按 i128 一次 load（槽已按 16 字节分配）。
	// 其余按 i64 读。用 nir.MapTypeToLLVM(typ) 判断而不是槽大小，因为
	// 窄整数（i8…i32）在 NIR 里也按 i64 存槽。
	if nir.MapTypeToLLVM(typ) == "i128" {
		cg.output.WriteString(fmt.Sprintf("  %s = load i128, ptr %s\n", raw, p))
		return raw, true
	}
	cg.output.WriteString(fmt.Sprintf("  %s = load i64, ptr %s\n", raw, p))
	return cg.fromI64LLVM(raw, typ), true
}

// storeVR 把指令定义的 VR 写入帧槽
func (cg *Codegen) storeVRState(vr *nir.VirtualRegister, val string) {
	off, ok := cg.frameSlots[vrSlotKey(vr.ID)]
	if !ok || val == "" {
		return
	}
	typ := cg.vrTypes[vr.ID]
	p := cg.frameGEP(off)
	// 128 位值按 i128 整字写入（槽 16 字节）；其余经 i64 规范化后写入。
	if nir.MapTypeToLLVM(typ) == "i128" {
		cg.output.WriteString(fmt.Sprintf("  store i128 %s, ptr %s\n", val, p))
		return
	}
	bits := cg.toI64LLVM(val, typ)
	cg.output.WriteString(fmt.Sprintf("  store i64 %s, ptr %s\n", bits, p))
}

// storeStateDefs 通用后置：把指令的每个定义存入帧槽。
// StateCallInst 自己写入（结果需要从被调帧读回），这里跳过。
func (cg *Codegen) storeStateDefs(inst nir.Instruction) {
	if _, ok := inst.(*nir.StateCallInst); ok {
		return
	}
	for _, d := range inst.Defs() {
		vr, ok := d.(*nir.VirtualRegister)
		if !ok || !cg.spill[vr.ID] {
			continue
		}
		name, ok := cg.vrMap[vr.ID]
		if !ok {
			continue
		}
		cg.storeVRState(vr, name)
	}
}

// emitStateMachine 输出状态机 resume 函数 + 普通 ABI 包装
func (cg *Codegen) emitStateMachine(fn *nir.Function) {
	layout := nir.ComputeFrameLayout(fn)
	if fn.FrameSize > layout.Size {
		layout.Size = fn.FrameSize
	}
	cg.stateful = true
	cg.frameSlots = layout.Slots
	cg.spill = fn.FrameSpill
	cg.vars = make(map[string]string)
	cg.params = make(map[string]string)
	cg.scratchAllocas = nil
	cg.inlineSlots = make(map[string]int64)
	cg.inlineSlotTypes = make(map[string]string)

	llName := cg.mapFuncName(fn.Name)
	resumeName := llName + "__resume"

	// 名称 → 声明类型（参数 + ValDecl）
	nameTypes := make(map[string]string)
	for _, p := range fn.Params {
		nameTypes[p.Name] = p.Type
	}
	var allocPtrs []struct {
		vr  *nir.VirtualRegister
		off int64
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch it := inst.(type) {
			case *nir.ValDeclInst:
				if it.InlineSlot && it.InlineSize > 0 {
					cg.inlineSlots[it.Name] = it.InlineSize
					cg.inlineSlotTypes[it.Name] = it.Typ
				}
				if _, ok := nameTypes[it.Name]; !ok {
					nameTypes[it.Name] = it.Typ
				}
			case *nir.AllocaInst:
				if off, ok := layout.Slots[vrSlotKey(it.Result.ID)]; ok {
					allocPtrs = append(allocPtrs, struct {
						vr  *nir.VirtualRegister
						off int64
					}{it.Result, off})
				}
			case *nir.StackAllocInst:
				if off, ok := layout.Slots[vrSlotKey(it.Result.ID)]; ok {
					allocPtrs = append(allocPtrs, struct {
						vr  *nir.VirtualRegister
						off int64
					}{it.Result, off})
				}
			}
		}
	}

	// %__frame 加 noalias：帧里的槽（参数、局部变量）与堆上的数组/对象
	// 不可能重叠，但 LLVM 只看得到「一个 i8*」，无法排除别名 → 每次读帧槽
	// 都被迫当成可能被前面的堆写改过，于是循环不变量（如 hist、recs）每轮
	// 重读、也无法提升到循环外。加 noalias 后这些提升才成立。
	cg.output.WriteString(fmt.Sprintf("\ndefine i32 @%s(i8* noalias %%__frame, i32 %%__status) {\n", resumeName))
	bodyStart := cg.output.Len()

	for bi, block := range fn.Blocks {
		cg.output.WriteString(fmt.Sprintf("\nbb.%d:\n", block.ID))
		terminated := false
		if bi == 0 {
			// 帧槽地址 + 参数/局部变量指针
			// 按槽偏移排序，输出确定性
			for _, key := range layout.SortedKeys() {
				if len(key) < 2 || key[:2] != "n:" {
					continue
				}
				name := key[2:]
				if _, ok := nameTypes[name]; !ok {
					continue
				}
				off := layout.Slots[key]
				cg.output.WriteString(fmt.Sprintf("  %%%s = getelementptr i8, i8* %%__frame, i64 %d\n", name, off))
				if _, inline := cg.inlineSlots[name]; inline {
					cg.vars[name] = "i8*"
				} else {
					cg.vars[name] = nir.MapTypeToLLVM(nameTypes[name])
				}
			}
			// 核心 Alloca / StackAlloc：指针写入各自的槽
			for _, ap := range allocPtrs {
				// 指针指向独立的**数据区**，不能指向自己的指针槽
				dataOff, ok := layout.AllocData[ap.vr.ID]
				if !ok {
					dataOff = ap.off
				}
				g := cg.frameGEP(dataOff)
				cg.vrTypes[ap.vr.ID] = "i8*"
				// 指针槽写入（storeVRState 按 VR 槽偏移落盘）
				cg.storeVRState(ap.vr, g)
			}
			// 临时槽占位：函数生成结束后插入 push/下标赋值所需 alloca
			cg.output.WriteString(scratchHoleMarker)
		}
		for _, inst := range block.Instrs {
			cg.emitInstructionDebug(inst)
			switch inst.(type) {
			case *nir.StateDispatchInst, *nir.SuspendInst, *nir.StateReturnInst:
				terminated = true
			default:
				cg.storeStateDefs(inst)
			}
		}
		if block.Terminator != nil {
			cg.emitInstructionDebug(block.Terminator)
			terminated = true
		}
		if !terminated {
			// 挂起块以 SuspendInst 结束（上面已置 terminated）；
			// 其余空终结一律视为正常返回 0
			cg.output.WriteString("  ret i32 0\n")
		}
	}
	// 临时槽 alloca 提升到入口块（避免长循环/循环体内 push 涨栈）
	cg.flushScratchHole(bodyStart)
	cg.output.WriteString("}\n")

	// 包装函数（普通 ABI）
	cg.stateful = false
	cg.emitStateWrapper(fn, llName, resumeName, layout.Size)
	cg.frameSlots = nil
	cg.spill = nil
}

// emitStateWrapper 生成非任务上下文的普通 ABI 包装：
// 栈上分配帧 → 填参数 → 调用 resume（该上下文不会真的挂起）。
func (cg *Codegen) emitStateWrapper(fn *nir.Function, llName, resumeName string, size int64) {
	if !cg.isAlreadyDeclared("nsoar_memzero") {
		cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_memzero(i8*, i64)")
		cg.markAsDeclared("nsoar_memzero")
	}
	if !cg.isAlreadyDeclared("nsoar_panic") {
		cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_panic(i8*)")
		cg.markAsDeclared("nsoar_panic")
	}
	cg.ensureResumeDecl(resumeName)

	retLL := nir.MapTypeToLLVM(fn.ReturnType)
	if retLL == "" {
		retLL = "void"
	}
	params := ""
	for i, p := range fn.Params {
		if i > 0 {
			params += ", "
		}
		params += fmt.Sprintf("%s %%%s", nir.MapTypeToLLVM(p.Type), p.Name)
	}
	cg.currentFunc = llName
	cg.output.WriteString(fmt.Sprintf("\ndefine %s @%s(%s) {\n", retLL, llName, params))
	cg.output.WriteString("bb0:\n")
	cg.output.WriteString(fmt.Sprintf("  %%__wf = alloca i8, i64 %d\n", size))
	cg.output.WriteString(fmt.Sprintf("  call void @nsoar_memzero(i8* %%__wf, i64 %d)\n", size))
	paramTypes := make([]string, len(fn.Params))
	for i := range fn.Params {
		paramTypes[i] = fn.Params[i].Type
	}
	for i, p := range fn.Params {
		cg.output.WriteString(fmt.Sprintf("  %%__wp%d = getelementptr i8, i8* %%__wf, i64 %d\n", i, nir.ParamOffsetOf(paramTypes, i)))
		// 128 位参数按 i128 整字写入（槽 16 字节，D378）；其余经 i64 规范化
		if nir.MapTypeToLLVM(p.Type) == "i128" {
			cg.output.WriteString(fmt.Sprintf("  store i128 %%%s, ptr %%__wp%d\n", p.Name, i))
			continue
		}
		bits := cg.toI64("%"+p.Name, p.Type)
		cg.output.WriteString(fmt.Sprintf("  store i64 %s, ptr %%__wp%d\n", bits, i))
	}
	cg.output.WriteString(fmt.Sprintf("  %%__wr = call i32 @%s(i8* %%__wf, i32 0)\n", resumeName))
	cg.output.WriteString("  %__wc = icmp eq i32 %__wr, 1\n")
	cg.output.WriteString("  br i1 %__wc, label %__wpanic, label %__wdone\n")
	cg.output.WriteString("__wpanic:\n")
	msgID := cg.addString("非任务上下文中发生挂起（states 后端内部错误）")
	msgLen := len("非任务上下文中发生挂起（states 后端内部错误）")
	cg.output.WriteString(fmt.Sprintf("  %%__wm = getelementptr [%d x i8], [%d x i8]* @.str.%d, i32 0, i32 0\n",
		msgLen+1, msgLen+1, msgID))
	cg.output.WriteString("  call void @nsoar_panic(i8* %__wm)\n")
	if retLL == "void" {
		cg.output.WriteString("  ret void\n")
	} else {
		cg.output.WriteString(fmt.Sprintf("  ret %s zeroinitializer\n", retLL))
	}
	cg.output.WriteString("__wdone:\n")
	if retLL == "void" {
		cg.output.WriteString("  ret void\n")
	} else {
		cg.output.WriteString(fmt.Sprintf("  %%__wvp = getelementptr i8, i8* %%__wf, i64 %d\n", nir.FrameResultOffset))
		if retLL == "i128" {
			// 128 位结果：结果区 16 字节，按 i128 读回（D378）
			cg.output.WriteString("  %__wv = load i128, ptr %__wvp\n")
			cg.output.WriteString(fmt.Sprintf("  ret %s %s\n", retLL, "%__wv"))
			cg.output.WriteString("}\n")
			return
		}
		cg.output.WriteString("  %__wv = load i64, ptr %__wvp\n")
		v := cg.fromI64("%__wv", fn.ReturnType)
		cg.output.WriteString(fmt.Sprintf("  ret %s %s\n", retLL, v))
	}
	cg.output.WriteString("}\n")
}

// ---------------------------------------------------------------------------
// 新指令的发射（状态机专用）
// ---------------------------------------------------------------------------

func (cg *Codegen) emitStateDispatch(inst *nir.StateDispatchInst) {
	pcp := cg.frameGEP(0)
	cg.output.WriteString(fmt.Sprintf("  %%__pc = load i64, ptr %s\n", pcp))
	// status==2（CANCELLED）：走该 pc 的编译期清理链
	cg.output.WriteString("  %__iscancel = icmp eq i32 %__status, 2\n")
	cg.output.WriteString("  br i1 %__iscancel, label %__cdsp, label %__ndsp\n")
	cg.output.WriteString("__cdsp:\n")
	if len(inst.CancelTargets) > 0 {
		pcs := make([]int64, 0, len(inst.CancelTargets))
		for pc := range inst.CancelTargets {
			pcs = append(pcs, pc)
		}
		sort.Slice(pcs, func(i, j int) bool { return pcs[i] < pcs[j] })
		for i, pc := range pcs {
			c := fmt.Sprintf("%%__cc.%d", cg.tmpCount)
			cg.tmpCount++
			cg.output.WriteString(fmt.Sprintf("  %s = icmp eq i64 %%__pc, %d\n", c, pc))
			cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%bb.%d, label %%__cnext.%d\n",
				c, inst.CancelTargets[pc].ID, i+1))
			cg.output.WriteString(fmt.Sprintf("__cnext.%d:\n", i+1))
		}
	}
	cg.output.WriteString("  ret i32 2\n")
	cg.output.WriteString("__ndsp:\n")
	// pc == 0 → Start
	cur := fmt.Sprintf("%%__d.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = icmp eq i64 %%__pc, 0\n", cur))
	cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%bb.%d, label %%__dnext.%d\n", cur, inst.Start.ID, 0))
	for i, r := range inst.Resumes {
		cg.output.WriteString(fmt.Sprintf("__dnext.%d:\n", i))
		c := fmt.Sprintf("%%__d.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = icmp eq i64 %%__pc, %d\n", c, r.ID))
		cg.output.WriteString(fmt.Sprintf("  br i1 %s, label %%bb.%d, label %%__dnext.%d\n", c, r.ID, i+1))
	}
	cg.output.WriteString(fmt.Sprintf("__dnext.%d:\n", len(inst.Resumes)))
	cg.output.WriteString("  ret i32 2\n")
}

// cstringGEP 生成只读 C 字符串常量的指针（清理链的 desc/table 用）
func (cg *Codegen) cstringGEP(val string) string {
	id := cg.addString(val)
	tmp := fmt.Sprintf("%%cstr.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = getelementptr [%d x i8], [%d x i8]* @.str.%d, i32 0, i32 0\n",
		tmp, len(val)+1, len(val)+1, id))
	return tmp
}

// ensureRuntimeDecl 输出运行时函数声明（幂等）
func (cg *Codegen) ensureRuntimeDecl(llRet, name, params string) {
	if cg.isAlreadyDeclared(name) || cg.definedFns[name] {
		return
	}
	cg.pendingDecls = append(cg.pendingDecls,
		fmt.Sprintf("declare %s @%s(%s)", llRet, name, params))
	cg.markAsDeclared(name)
}

// emitCancelDefer 取消清理：重放一次 defer 调用（D255）。
//
// 实参在 defer 语句处已求值并存进隐藏变量，这里只需 load 出来再调用。
// 顺序与正常退出一致：defer 先于变量 drop（由 state pass 决定发射次序）。
//
// 返回值一律丢弃——取消路径不关心被调方返回什么。
func (cg *Codegen) emitCancelDefer(inst *nir.CancelDeferInst) {
	d := inst.Defer
	fnName := cg.mapFuncName(d.Func)

	// 先 load 全部实参（避免调用中途覆盖槽位）
	args := make([]string, len(d.Args))
	argTypes := make([]string, len(d.ArgTypes))
	for i, name := range d.Args {
		typ := d.ArgTypes[i]
		if typ == "" {
			typ = "i64"
		}
		ll := nir.MapTypeToLLVM(typ)
		v := fmt.Sprintf("%%cq.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = load %s, ptr %%%s\n", v, ll, name))
		args[i] = v
		argTypes[i] = ll
	}

	params := ""
	callArgs := ""
	for i := range args {
		if i > 0 {
			params += ", "
			callArgs += ", "
		}
		params += argTypes[i]
		callArgs += fmt.Sprintf("%s %s", argTypes[i], args[i])
	}

	llRet := nir.MapTypeToLLVM(d.RetType)
	if llRet == "" {
		llRet = "void"
	}
	if llRet != "void" {
		// 丢弃返回值：仍要发一个临时结果，LLVM 不接受「有返回类型但无结果」的 call
		res := fmt.Sprintf("%%cqres.%d", cg.tmpCount)
		cg.tmpCount++
		cg.ensureRuntimeDecl(llRet, fnName, params)
		cg.output.WriteString(fmt.Sprintf("  %s = call %s @%s(%s)\n", res, llRet, fnName, callArgs))
	} else {
		cg.ensureRuntimeDecl("void", fnName, params)
		cg.output.WriteString(fmt.Sprintf("  call void @%s(%s)\n", fnName, callArgs))
	}
}

// emitCancelDrop 取消清理：加载变量当前值并按 DropInst 语义释放
func (cg *Codegen) emitCancelDrop(inst *nir.CancelDropsInst) {
	d := inst.Drop
	name := "%" + d.Name
	if d.DropperFn != "" {
		v := fmt.Sprintf("%%cd.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = load i8*, ptr %s\n", v, name))
		fnName := cg.mapFuncName(d.DropperFn)
		cg.ensureRuntimeDecl("void", fnName, "i8*")
		cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %s)\n", fnName, v))
		return
	}
	if d.PooledFree {
		v := fmt.Sprintf("%%cd.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = load i8*, ptr %s\n", v, name))
		cg.ensureRuntimeDecl("void", "nsoar_option_free", "i8*")
		cg.output.WriteString(fmt.Sprintf("  call void @nsoar_option_free(i8* %s)\n", v))
		return
	}
	if inst.Drop.DropFn != "" {
		// S2-E3：释放语义在编译期生成，直接以变量槽地址调用（运行时零分派）。
		fnName := cg.mapFuncName(inst.Drop.DropFn)
		cg.ensureRuntimeDecl("void", fnName, "i8*")
		cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %%%s)\n", fnName, d.Name))
		return
	}
	if d.DropType != nil && d.DropperFn == "" && !d.PooledFree {
		// 有结构化描述却没有编译期析构函数 = 降级阶段漏规划（编译期缺陷）。
		panic("codegen: 取消清理缺少编译期析构函数（S2-E3 要求 desc 必须被展开）")
	}
	switch d.Kind {
	case core.DropChan:
		v := fmt.Sprintf("%%cd.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, ptr %s\n", v, name))
		cg.ensureRuntimeDecl("void", "nsoar_chan_drop", "i64")
		cg.output.WriteString(fmt.Sprintf("  call void @nsoar_chan_drop(i64 %s)\n", v))
	case core.DropMap:
		// Map 的释放走上面的编译期析构（slotdrop）；走到这里说明语义层/
		// 降级阶段没给出可展开的描述——编译期缺陷，直接报错而不是让
		// 运行期「猜」着释放（猜错就是双重释放/泄漏）。
		panic("codegen: Map 取消清理缺少编译期析构（desc 为空）")
	default:
		v := fmt.Sprintf("%%cd.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = load i8*, ptr %s\n", v, name))
		fn := "nsoar_drop"
		switch d.Kind {
		case core.DropArray:
			fn = "nsoar_drop_array"
		case core.DropStruct:
			fn = "nsoar_drop_struct"
		case core.DropString:
			fn = "nsoar_string_release"
		case core.DropShared:
			fn = "nsoar_shared_drop"
		}
		cg.ensureRuntimeDecl("void", fn, "i8*")
		cg.output.WriteString(fmt.Sprintf("  call void @%s(i8* %s)\n", fn, v))
	}
}

func (cg *Codegen) emitCancelStateCall(inst *nir.CancelStateCallInst) {
	resumeName := cg.mapFuncName(inst.Func) + "__resume"
	cg.ensureResumeDecl(resumeName)
	frame := cg.resolve(inst.Frame)
	cg.output.WriteString(fmt.Sprintf("  call i32 @%s(i8* %s, i32 2)\n", resumeName, frame))
}

func (cg *Codegen) emitCancelReturn(inst *nir.CancelReturnInst) {
	cg.output.WriteString("  ret i32 2\n")
}

func (cg *Codegen) emitSuspend(inst *nir.SuspendInst) {
	pcp := cg.frameGEP(0)
	cg.output.WriteString(fmt.Sprintf("  store i64 %d, ptr %s\n", inst.State, pcp))
	cg.output.WriteString("  ret i32 1\n")
}

func (cg *Codegen) emitStateReturn(inst *nir.StateReturnInst) {
	rp := cg.frameGEP(nir.FrameResultOffset)
	if inst.Val != nil {
		v := cg.resolve(inst.Val)
		typ := cg.resolveType(inst.Val)
		// 128 位结果按 i128 整字写入（结果区 16 字节，D378）
		if nir.MapTypeToLLVM(typ) == "i128" {
			cg.output.WriteString(fmt.Sprintf("  store i128 %s, ptr %s\n", v, rp))
		} else {
			bits := cg.toI64LLVM(v, typ)
			cg.output.WriteString(fmt.Sprintf("  store i64 %s, ptr %s\n", bits, rp))
		}
	} else {
		cg.output.WriteString(fmt.Sprintf("  store i64 0, ptr %s\n", rp))
	}
	cg.output.WriteString("  ret i32 0\n")
}

func (cg *Codegen) emitFrameAlloc(inst *nir.FrameAllocInst) {
	if !cg.isAlreadyDeclared("nsoar_frame_alloc") {
		cg.pendingDecls = append(cg.pendingDecls, "declare i8* @nsoar_frame_alloc(i64)")
		cg.markAsDeclared("nsoar_frame_alloc")
	}
	res := cg.vrName(inst.Result)
	cg.output.WriteString(fmt.Sprintf("  %s = call i8* @nsoar_frame_alloc(i64 %d)\n", res, inst.Size))
	cg.vrTypes[inst.Result.ID] = "i8*"
}

func (cg *Codegen) emitFrameFree(inst *nir.FrameFreeInst) {
	if !cg.isAlreadyDeclared("nsoar_frame_free") {
		cg.pendingDecls = append(cg.pendingDecls, "declare void @nsoar_frame_free(i8*)")
		cg.markAsDeclared("nsoar_frame_free")
	}
	cg.output.WriteString(fmt.Sprintf("  call void @nsoar_frame_free(i8* %s)\n", cg.resolve(inst.Frame)))
}

// ensureResumeDecl 只在 __resume 未由本模块定义时输出前向声明
func (cg *Codegen) ensureResumeDecl(resumeName string) {
	if cg.definedFns[resumeName] {
		return
	}
	declKey := "@" + resumeName + ":resume"
	if !cg.declaredFns[declKey] {
		cg.pendingDecls = append(cg.pendingDecls, fmt.Sprintf("declare i32 @%s(i8*, i32)", resumeName))
		cg.declaredFns[declKey] = true
	}
}

func (cg *Codegen) emitStateCall(inst *nir.StateCallInst) {
	resumeName := cg.mapFuncName(inst.Func) + "__resume"
	cg.ensureResumeDecl(resumeName)
	frame := cg.resolve(inst.Frame)
	// 参数槽偏移按**被调函数的参数类型**算（128 位占两字，D378）。
	// 与被调方 ComputeFrameLayout 用同一规则，否则宽参数会错位。
	var calleeParamTypes []string
	if callee := cg.mod.GetFunction(inst.Func); callee != nil {
		calleeParamTypes = make([]string, len(callee.Params))
		for i := range callee.Params {
			calleeParamTypes[i] = callee.Params[i].Type
		}
	}
	for i, arg := range inst.Args {
		typ := cg.resolveType(arg)
		val := cg.resolve(arg)
		off := nir.ParamOffsetOf(calleeParamTypes, i)
		p := fmt.Sprintf("%%cap.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n", p, frame, off))
		// 128 位参数按 i128 整字写入（槽已按 16 字节分配）；其余经 i64 规范化。
		if nir.MapTypeToLLVM(typ) == "i128" {
			cg.output.WriteString(fmt.Sprintf("  store i128 %s, ptr %s\n", val, p))
			continue
		}
		bits := cg.toI64LLVM(val, typ)
		cg.output.WriteString(fmt.Sprintf("  store i64 %s, ptr %s\n", bits, p))
	}
	st := cg.vrName(inst.Status)
	cg.output.WriteString(fmt.Sprintf("  %s = call i32 @%s(i8* %s, i32 0)\n", st, resumeName, frame))
	st64 := fmt.Sprintf("%%stz.%d", cg.tmpCount)
	cg.tmpCount++
	cg.output.WriteString(fmt.Sprintf("  %s = zext i32 %s to i64\n", st64, st))
	cg.vrTypes[inst.Status.ID] = "i64"
	if cg.spill[inst.Status.ID] {
		cg.storeVRState(inst.Status, st64)
	} else {
		// 未落槽：后续 ICmp 必须读到 zext 后的 i64，而不是原始 i32
		cg.vrMap[inst.Status.ID] = st64
	}
	if inst.Result != nil {
		// 返回值在结果区 +8；先读回再释放（Free 在续块开头）
		rp := fmt.Sprintf("%%cap.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = getelementptr i8, i8* %s, i64 %d\n",
			rp, frame, nir.FrameResultOffset))
		cg.vrTypes[inst.Result.ID] = nir.MapTypeToLLVM(inst.RetType)
		if nir.MapTypeToLLVM(inst.RetType) == "i128" {
			// 128 位结果：结果区 16 字节，直接按 i128 读回（D378）
			rv := fmt.Sprintf("%%cap.%d", cg.tmpCount)
			cg.tmpCount++
			cg.output.WriteString(fmt.Sprintf("  %s = load i128, ptr %s\n", rv, rp))
			if off, ok := cg.frameSlots[vrSlotKey(inst.Result.ID)]; ok {
				sp := cg.frameGEP(off)
				cg.output.WriteString(fmt.Sprintf("  store i128 %s, ptr %s\n", rv, sp))
			}
			return
		}
		rv := fmt.Sprintf("%%cap.%d", cg.tmpCount)
		cg.tmpCount++
		cg.output.WriteString(fmt.Sprintf("  %s = load i64, ptr %s\n", rv, rp))
		// 被调方结果槽本来就是 i64（编译器已把指针结果 ptrtoint 存入），
		// 直接落槽；读取侧按 vrTypes 还原。
		if off, ok := cg.frameSlots[vrSlotKey(inst.Result.ID)]; ok {
			sp := cg.frameGEP(off)
			cg.output.WriteString(fmt.Sprintf("  store i64 %s, ptr %s\n", rv, sp))
		}
	}
}
