package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// emitCaptureSlotDrop 为闭包对象的第 i 个捕获槽发释放指令（按类型分派）。
// 由两种合成释放函数共用：任务闭包（spawn_drop_N）与普通闭包对象（closure_drop_N）。
func (t *Translator) emitCaptureSlotDrop(entry *nir.BasicBlock, objVR nir.Value, i int, typ string, slotBytes int64) {
	dt := t.nirTypeToDropType(typ)
	// 内联值结构体的捕获是**堆副本**（captureOwnedCopy）：描述必须去掉
	// Inline，否则析构退化成字节级 no-op，堆本体泄漏。
	if _, ok := t.valueStructSize(typ); ok {
		dt = t.heapDropTypeFor(typ)
	}
	isChan := strings.HasPrefix(typ, "chan_") || strings.HasPrefix(typ, "Chan<")
	isShared := strings.HasPrefix(typ, "shared_") || strings.HasPrefix(typ, "Shared<")
	isString := typ == "string"
	if descNoRelease(dt) && !isChan && !isShared && !isString {
		return // 标量/128 位 POD/未知：无需释放（欠释放安全）
	}
	// 槽按真实槽宽读取（D378）：宽槽闭包 16 字节，普通闭包 8 字节。
	slot := t.emitClosureSlotRead(entry, objVR, i+1, typ, slotBytes)
	// 带用户析构的捕获（sync.* 句柄包装，已晋升为堆本体）：
	// 调用户析构释放句柄，再释放本体（析构不 free 本体）
	if dropper := t.userDropperOf(typ); dropper != "" {
		entry.AddInst(&nir.CallInst{Func: dropper, Args: []nir.Value{slot}, RetType: "void",
			ArgOwned: t.ownedArgsFor(dropper, 1)})
		entry.AddInst(&nir.CallInst{Func: "nsoar_free_body", Args: []nir.Value{slot}, RetType: "void"})
		return
	}
	switch {
	case isChan:
		entry.AddInst(&nir.CallInst{Func: "nsoar_chan_drop",
			Args: []nir.Value{slot}, RetType: "void"})
	case isShared:
		// Shared/Chan/容器在闭包槽中已是 i8*，直接传递（inttoptr ptr→ptr 非法）
		entry.AddInst(&nir.CallInst{Func: "nsoar_shared_drop",
			Args: []nir.Value{slot}, RetType: "void"})
	case isString:
		entry.AddInst(&nir.CallInst{Func: "nsoar_string_release",
			Args: []nir.Value{slot}, RetType: "void"})
	case isFnNIRType(typ):
		entry.AddInst(&nir.CallInst{Func: "nsoar_closure_release",
			Args: []nir.Value{slot}, RetType: "void"})
	default:
		// MAL 句柄编码：数组/Map 捕获在闭包槽中为句柄 i64；结构体/字符串
		// 仍 i8*。按 desc 首字符分流 drop 入口。
		dropFn := "nsoar_drop_desc"
		if descIsHandleDesc(dt, t.structHandles) {
			dropFn = "nsoar_drop_desc_h"
		}
		entry.AddInst(&nir.CallInst{Func: dropFn,
			Args:    []nir.Value{slot, &nir.ConstDesc{Type: dt}, &nir.ConstCString{Val: ""}},
			RetType: "void"})
	}
}

// emitClosureObjDrop 合成普通闭包对象的捕获释放函数：
//
//	void closure_drop_N(i8* obj)
//
// 只有**归对象所有**的捕获槽（captured 时为 arena 值、深克隆到堆的那份）
// 需要在此释放；其余捕获是借用（源变量不释放 → 活到进程结束），槽里存的是
// 源指针，绝不能 free。
// captureCopiesByValue 该捕获类型是否要在捕获时物化**独立副本**（归闭包
// 对象所有、由闭包 drop 函数释放）。捕获是函数期借用，但闭包可能逃出源变量
// 的作用域；源变量照常收尾释放 → 必须复制，否则要么悬垂要么泄漏。
//
//   - 标量：按值（无所有权）；
//   - string / fn_ / chan_ / shared_：ARC/引用计数，retain/clone 一份；
//   - 容器/结构体/带载荷枚举/Option/内联值结构体：深克隆一份；
//   - 带用户析构的资源包装（sync.*）：按身份共享，不复制、源不释放（见
//     semantic finalize 的 Captured+dropper 分支）；Task 句柄无 clone/drop，
//     同样按借用。
func (t *Translator) captureCopiesByValue(typ string) bool {
	if typ == "" || typ == "i64" || typ == "i1" || typ == "i8" || typ == "i16" ||
		typ == "i32" || typ == "u8" || typ == "u16" || typ == "u32" || typ == "u64" ||
		typ == "i128" || typ == "u128" || typ == "f32" || typ == "f64" || typ == "ptr" {
		return false
	}
	if typ == "string" || isFnNIRType(typ) {
		return true
	}
	if strings.HasPrefix(typ, "chan_") || strings.HasPrefix(typ, "shared_") {
		return true
	}
	if strings.HasPrefix(typ, "task_") {
		return false
	}
	if t.structDropper != nil && t.structDropper(typ) != "" {
		return false
	}
	if _, ok := t.valueStructSize(typ); ok {
		return true // 内联值结构体：堆副本
	}
	return t.isFieldValueHeapType(typ)
}

// captureOwnedCopy 为闭包捕获物化一份独立所有权。
func (t *Translator) captureOwnedCopy(block *nir.BasicBlock, val nir.Value, typ string) nir.Value {
	switch {
	case typ == "string":
		t.emitRetain(block, val)
		return val
	case isFnNIRType(typ):
		t.emitClosureRetain(block, val)
		return val
	case strings.HasPrefix(typ, "chan_") || strings.HasPrefix(typ, "Chan<"):
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_chan_clone",
			Args: []nir.Value{val}, RetType: "i64"})
		return vr
	case strings.HasPrefix(typ, "shared_") || strings.HasPrefix(typ, "Shared<"):
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_shared_clone",
			Args: []nir.Value{val}, RetType: "i8*"})
		return vr
	case strings.HasPrefix(typ, "Option_"):
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_option_clone",
			Args: []nir.Value{val}, RetType: "i8*"})
		return vr
	}
	dt := t.cloneTypeFor(typ)
	if _, ok := t.valueStructSize(typ); ok {
		dt = t.heapDropTypeFor(typ)
	}
	if descIsLazy(dt) {
		return val
	}
	return t.emitArenaClone(block, val, arenaDesc{Type: dt})
}

func (t *Translator) emitClosureObjDrop(names []string, types []string, owned []bool) string {
	// spawn 任务实参的槽所有权归 **spawn_drop**（任务对象析构时释放）：
	// 闭包对象自身的析构不能再释放同一槽，否则 closure_release 触发两次
	// shared_drop/chan_drop → 引用计数减两次（esc/81 实测堆损坏）。
	ownedForObj := make([]bool, len(owned))
	need := false
	for i, o := range owned {
		if o && (i >= len(names) || !strings.HasPrefix(names[i], "__spawn_arg_")) {
			ownedForObj[i] = true
			need = true
		}
	}
	if !need {
		return "" // 全部借用 / 全部移交任务：无需释放函数
	}
	name := fmt.Sprintf("closure_drop_%d", t.builder.NewVR())
	dfn := nir.NewFunction(name, "void")
	dfn.AddParam("__obj", "i8*")
	t.module.AddFunction(dfn)
	entry := dfn.NewBlock("entry")
	objVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
	entry.AddInst(&nir.ValRefInst{Result: objVR, Name: "__obj", Typ: "i8*"})
	dropSlotBytes := int64(8)
	if capturedVarsHaveWide(types) {
		dropSlotBytes = 16
	}
	for i, typ := range types {
		if i < len(ownedForObj) && ownedForObj[i] {
			t.emitCaptureSlotDrop(entry, objVR, i, typ, dropSlotBytes)
		}
	}
	entry.SetTerminator(&nir.ReturnInst{})
	return name
}

// emitSpawnDropClosure 为 spawn 点合成闭包释放函数：
//
//	void spawn_drop_N(i8* obj)
//
// 任务结束时由运行时调用（正常完成或未启动即取消），按捕获类型释放
// move 进任务的实参，最后释放闭包对象本体。
//
// skip[i] 为 true 表示第 i 个捕获槽的所有权已交给被调函数（该形参不是
// 只读参数：被调方会在自身收尾时析构），这里必须跳过——否则句柄引用
// 计数被减两次，任务内句柄失效（D178）。只读参数是借用，所有权仍归任务
// 闭包，必须在此释放。
func (t *Translator) emitSpawnDropClosure(names []string, types []string, skip []bool) string {
	name := fmt.Sprintf("spawn_drop_%d", t.builder.NewVR()) // 不能以 __ 开头：会被映射为运行时 nsoar_ 符号
	dfn := nir.NewFunction(name, "void")
	dfn.AddParam("__obj", "i8*")
	t.module.AddFunction(dfn)
	entry := dfn.NewBlock("entry")
	spawnDropSlotBytes := int64(8)
	if capturedVarsHaveWide(types) {
		spawnDropSlotBytes = 16
	}

	objID := t.builder.NewVR()
	objVR := &nir.VirtualRegister{ID: objID}
	entry.AddInst(&nir.ValRefInst{Result: objVR, Name: "__obj", Typ: "i8*"})

	for i, typ := range types {
		if i < len(skip) && skip[i] {
			continue // 所有权已交给被调函数：释放由它负责（避免双重释放）
		}
		if isFnNIRType(typ) {
			// spawn 捕获的函数值保持旧行为（不释放）：任务闭包对象本体退出时
			// 统一 release，捕获为借用，避免与对象生命周期耦合造成双重释放。
			continue
		}
		t.emitCaptureSlotDrop(entry, objVR, i, typ, spawnDropSlotBytes)
	}

	// 释放闭包对象本体（ARC 引用计数递减；捕获已在上面逐个处理）
	entry.AddInst(&nir.CallInst{Func: "nsoar_closure_release",
		Args: []nir.Value{objVR}, RetType: "void"})
	entry.SetTerminator(&nir.ReturnInst{})
	return name
}

func (t *Translator) translateClosure(fn *nir.Function, block *nir.BasicBlock, expr *parser.ClosureExpr) nir.Value {
	// 生成唯一的闭包函数名（避免 __ 前缀，防止被映射为 nsoar_）
	closureName := fmt.Sprintf("closure_%d", t.builder.NewVR())
	// 闭包局部变量的语义 marker 通过 AST 节点 ID 关联到本 NIR 函数：
	// 注入器据此把 FuncName 改成 closureName，drop 才能落进闭包函数。
	if t.module.ClosureMarkerNames == nil {
		t.module.ClosureMarkerNames = make(map[core.NodeID]string)
	}
	t.module.ClosureMarkerNames[expr.GetID()] = closureName
	// 保存最近生成的闭包函数名，供 translateVal 使用
	t.lastClosureName = closureName
	// 任务入口闭包：结果槽是 i64，标量结果需要打包（见 translateSpawn）
	if t.pendingPackResult != "" {
		t.closurePackResults[closureName] = t.pendingPackResult
		t.pendingPackResult = ""
	}
	// 128 位结果：闭包体写任务对象结果槽并返回 0（D378）
	if t.pendingWideResult {
		t.closureWideResults[closureName] = true
		t.pendingWideResult = false
	}

	// 确定返回类型（多返回值闭包使用 sret ABI，函数本身返回 void）
	multiRet := len(expr.ReturnTypes) > 1
	retType := "i64"
	if multiRet {
		retType = "void"
	} else if len(expr.ReturnTypes) > 0 {
		retType = expr.ReturnTypes[0].Value
	}

	// 分析闭包捕获的外部变量
	capturedVars := t.analyzeClosureCaptures(expr)

	// 创建闭包函数
	closureFn := nir.NewFunction(closureName, retType)
	// 源码位置（调试信息）
	closurePos := expr.GetPos()
	closureFn.Line = closurePos.Line
	closureFn.File = closurePos.File

	// ABI：闭包函数第一个参数是闭包对象 [fnptr, cap1, cap2, ...]。
	// 捕获值在函数体内从对象加载（不再作为额外形参）——这样任何调用点
	// 只需传「对象 + 显式实参」，捕获数量无需在调用点静态已知（一等值）。
	if multiRet {
		// sret 缓冲指针固定为首个参数（与具名多返回值函数的 ABI 一致）
		types := make([]string, len(expr.ReturnTypes))
		for i, rt := range expr.ReturnTypes {
			types[i] = t.nirTypeOfSource(rt.Value)
		}
		closureFn.MultiRetTypes = types
		closureFn.AddParam("__retptr", "i8*")
	}
	closureFn.AddParam("__closure", "i8*")
	ownedParams := make(map[string]bool, len(expr.Params))
	for _, p := range expr.Params {
		paramType := "i64"
		if p.Type != nil {
			paramType = p.Type.Value
		}
		closureFn.AddParam(p.Name.Value, paramType)
		ownedParams[p.Name.Value] = true
	}
	// 闭包调用点按「非只读参数」传参（容器实参 move 进闭包）：
	// 闭包形参拥有所有权，返回其字段容器时按搬移处理。
	if len(ownedParams) > 0 {
		t.closureOwnedParams[closureName] = ownedParams
	}

	t.module.AddFunction(closureFn)

	// 记录闭包捕获信息（供调用时使用）
	if len(capturedVars) > 0 {
		t.closureCaptures[closureName] = capturedVars
	}

	// 捕获槽类型/宽槽布局必须在**闭包体翻译之前**确定：函数体 prologue 的
	// 捕获读取按 slotWideClosures 决定偏移步长（含 i128 捕获时整闭包 16
	// 字节槽）。放在体翻译之后会让 prologue 按 8 字节步长读 16 字节槽。
	capTypes := make([]string, len(capturedVars))
	capOwned := make([]bool, len(capturedVars))
	for i, capture := range capturedVars {
		ct := "i64"
		if vt, ok := t.varTypes[capture]; ok {
			ct = vt
		}
		capTypes[i] = ct
		if _, isArena := t.arenaDescs[capture]; isArena {
			capOwned[i] = true
		} else if t.captureCopiesByValue(ct) {
			// 捕获是**函数期借用**（05_内存管理 §7），但闭包可能逃出当前帧，
			// 源变量的作用域收尾会释放它。安全做法：捕获时按值复制一份独立
			// 所有权存进闭包对象，由闭包 drop 函数释放；源变量照常收尾。
			// 漏掉这一步 = 源变量永不释放（enum/63/function/57 实测泄漏）。
			capOwned[i] = true
		}
	}
	t.slotWideClosures[closureName] = capturedVarsHaveWide(capTypes)

	// 闭包体作用域隔离：别名映射只在本闭包内有效（与函数级隔离同因）。
	// 捕获变量由 prologue 显式建立别名；外层其余别名不外泄。
	savedAliases := t.varAliases
	t.varAliases = make(map[string]string)
	savedDeclOrder := t.declOrder
	t.declOrder = 0
	savedDeclOrders := t.declOrders
	t.declOrders = make(map[string]int)
	savedCurFn := t.curFnName
	t.curFnName = closureFn.Name
	// 闭包体是独立函数边界：defer 作用域必须与外层隔离（否则闭包内 defer
	// 会被外层函数的 return/块结束错误执行）。
	savedDefers := t.deferStack
	savedDesc := t.deferDescStack
	t.deferStack = nil
	t.deferDescStack = nil

	// 独立函数不能继承外层循环目标或待消费的控制流续块。
	savedForExit, savedSwitchMerge := t.forExitBlock, t.switchMergeBlock
	savedExit, savedCond, savedContinue := t.loopExitStack, t.loopCondStack, t.loopContinueStack
	savedBreakFloor, savedBreakDefer := t.breakFloorStack, t.breakDeferFloorStack
	savedBodyFloor, savedBodyVars := t.loopBodyFloorStack, t.loopBodyVarsStack
	t.forExitBlock, t.switchMergeBlock = nil, nil
	t.loopExitStack, t.loopCondStack, t.loopContinueStack = nil, nil, nil
	t.breakFloorStack, t.breakDeferFloorStack = nil, nil
	t.loopBodyFloorStack, t.loopBodyVarsStack = nil, nil
	defer func() {
		t.forExitBlock, t.switchMergeBlock = savedForExit, savedSwitchMerge
		t.loopExitStack, t.loopCondStack, t.loopContinueStack = savedExit, savedCond, savedContinue
		t.breakFloorStack, t.breakDeferFloorStack = savedBreakFloor, savedBreakDefer
		t.loopBodyFloorStack, t.loopBodyVarsStack = savedBodyFloor, savedBodyVars
	}()

	// 翻译闭包函数体
	if expr.Body != nil {
		entry := closureFn.NewBlock("entry")
		currentBlock := entry

		// 记录参数类型
		for _, p := range expr.Params {
			paramType := "i64"
			if p.Type != nil {
				paramType = t.nirTypeOfSource(p.Type.Value)
			}
			t.varTypes[p.Name.Value] = paramType
		}

		// 捕获值 prologue：从 __closure 对象槽加载到本函数局部变量
		if len(capturedVars) > 0 {
			objID := t.builder.NewVR()
			objVR := &nir.VirtualRegister{ID: objID}
			currentBlock.AddInst(&nir.ValRefInst{Result: objVR, Name: "__closure", Typ: "i8*"})
			readSlotBytes := int64(8)
			if t.slotWideClosures[closureName] {
				readSlotBytes = 16
			}
			for i, capture := range capturedVars {
				capType := "i64"
				if vt, ok := t.varTypes[capture]; ok {
					capType = vt
				}
				capVR := t.emitClosureSlotRead(currentBlock, objVR, i+1, capType, readSlotBytes)
				local := fmt.Sprintf("__cap_%s_%d", capture, t.builder.NewVR())
				currentBlock.AddInst(&nir.ValDeclInst{Name: local, Typ: capType, Init: capVR, IsMut: false})
				t.varTypes[local] = capType
				t.varAliases[capture] = local
			}
		}

		// 闭包隐式根 scope（仅含 spawn 时发射），与函数根 scope 同构
		savedClosureScopeTokens := t.scopeTokens
		t.scopeTokens = nil
		savedClosureErrSlot := t.taskErrSlot
		t.taskErrSlot = nil
		// 闭包体是独立函数边界：外层处理块的 r> 目标不能泄漏进来
		savedHandlerResult, savedHandlerJoin, savedHandlerType := t.errHandlerResult, t.errHandlerJoin, t.errHandlerType
		t.errHandlerResult, t.errHandlerJoin, t.errHandlerType = "", nil, ""
		if blockContainsSpawn(expr.Body) {
			t.scopeTokens = append(t.scopeTokens, t.emitRootScopeBegin(entry))
		}
		// 翻译函数体（独立词法作用域：闭包局部变量不混入外层函数的 drop 列表）
		// 闭包体是**词法嵌套**：外层 match 绑定（捕获变量）与栈本体值结构体
		// 记录对捕获名依然有效，需要继承；闭包新增条目在返回时丢弃，不能
		// 泄漏到外层函数后续赋值。
		savedClosureMatchBindings := t.matchBindings
		t.matchBindings = make(map[string]bool, len(savedClosureMatchBindings))
		for k, v := range savedClosureMatchBindings {
			t.matchBindings[k] = v
		}
		savedClosureStackVars := t.stackVarNames
		t.stackVarNames = make(map[string]bool, len(savedClosureStackVars))
		for k, v := range savedClosureStackVars {
			t.stackVarNames[k] = v
		}
		// 闭包形参 = 调用方值的借用（15_generics §8）：体内任何转移位置
		// 都要复制（借用视图语义），源保持归调用方。
		// 闭包体是独立函数（不继承外层 fn 的 arena 返回语义）：局部数组
		// 不得进外层 arena，恢复后按标记/堆常规分配。
		savedClosureInherited := t.curFnInherited
		t.curFnInherited = false
		// 闭包体内的 return 不能释放外层循环的快照资源。
		savedClosureLoopDrops := t.loopReturnDrops
		t.loopReturnDrops = nil
		// 闭包体是独立函数：外层函数的拥有型形参槽出口释放不能在这里发射。
		savedClosureOwnedSlots := t.fnOwnedParamSlots
		savedClosureExitSlots := t.fnExitSlotReleases
		savedClosureTrySlots := t.fnTrySlots
		savedClosureTryMoved := t.fnTryMoved
		t.fnOwnedParamSlots = make(map[string]bool)
		t.fnExitSlotReleases = nil
		t.fnTrySlots = nil
		t.fnTryMoved = make(map[string]bool)
		savedClosureLoopNest := t.loopNest
		t.loopNest = 0
		savedClosureBorrowParams := t.closureBorrowParams
		t.closureBorrowParams = make(map[string]bool, len(savedClosureBorrowParams)+len(expr.Params))
		for k, v := range savedClosureBorrowParams {
			t.closureBorrowParams[k] = v
		}
		for _, p := range expr.Params {
			t.closureBorrowParams[p.Name.Value] = true
		}
		t.pushLexScope()
		// 闭包边界：闭包不发 fn push（体内 return 零 pop，泄漏安全）；
		// 注册下界 = 闭包体层，return 绝不触碰外层函数的 mark
		t.fnFloorStack = append(t.fnFloorStack, len(t.declScopes)-1)
		t.fnInheritedStack = append(t.fnInheritedStack, true)
		// 闭包没有自己的 fn mark：返回路径不得 transfer 外层函数的标记。
		t.fnMarkStack = append(t.fnMarkStack, "")
		for _, bodyStmt := range expr.Body.Stmts {
			t.translateStmt(closureFn, currentBlock, bodyStmt)
			if t.switchMergeBlock != nil {
				currentBlock = t.switchMergeBlock
				t.switchMergeBlock = nil
			}
			// for 的续块由 translateStmt 留在 forExitBlock；后续语句必须
			// 写入该块，而非已被循环入口跳转终结的原插入块。
			if t.forExitBlock != nil {
				currentBlock = t.forExitBlock
				t.forExitBlock = nil
			}
			if currentBlock.Terminator != nil {
				break // r> 之后是死代码
			}
		}
		t.fnFloorStack = t.fnFloorStack[:len(t.fnFloorStack)-1]
		t.fnInheritedStack = t.fnInheritedStack[:len(t.fnInheritedStack)-1]
		t.fnMarkStack = t.fnMarkStack[:len(t.fnMarkStack)-1]
		t.popLexScope(closureFn, currentBlock)
		t.matchBindings = savedClosureMatchBindings
		t.stackVarNames = savedClosureStackVars
		t.closureBorrowParams = savedClosureBorrowParams
		t.curFnInherited = savedClosureInherited
		t.loopReturnDrops = savedClosureLoopDrops
		t.loopNest = savedClosureLoopNest
		t.fnOwnedParamSlots = savedClosureOwnedSlots
		t.fnExitSlotReleases = savedClosureExitSlots
		t.fnTrySlots = savedClosureTrySlots
		t.fnTryMoved = savedClosureTryMoved

		// 如果没有终结指令，添加默认返回（先收尾隐式根 scope）
		if currentBlock.Terminator == nil {
			t.emitScopeEndTo(currentBlock)
			if multiRet {
				currentBlock.SetTerminator(&nir.ReturnInst{})
			} else {
				currentBlock.SetTerminator(&nir.ReturnInst{Val: &nir.ConstInt{Val: 0}})
			}
		}
		t.scopeTokens = savedClosureScopeTokens
		t.taskErrSlot = savedClosureErrSlot
		t.errHandlerResult, t.errHandlerJoin, t.errHandlerType = savedHandlerResult, savedHandlerJoin, savedHandlerType
	}

	// 恢复外层别名映射与 defer 作用域（闭包体内新增的整体丢弃）
	// §5.3：闭包体的词法声明序号回填。
	t.applyDeclOrders(closureFn)
	t.varAliases = savedAliases
	t.declOrder = savedDeclOrder
	t.declOrders = savedDeclOrders
	t.curFnName = savedCurFn
	t.deferStack = savedDefers
	t.deferDescStack = savedDesc

	// 构造闭包对象 [fnptr, capture1, ...]（堆对象，i64 槽）。
	// 捕获槽归对象还是借用：
	//   - 源值是 arena 值（区域继承函数的返回，本体在帧中）→ 捕获时深克隆
	//     一份堆副本，归对象所有，需在 drop 函数里释放；
	//   - 其余是借用（语义层禁 move/重新赋值/突变，源活到进程结束）→ 不释放。
	// capTypes/capOwned 已在体翻译前确定（见上）。
	dropName := t.emitClosureObjDrop(capturedVars, capTypes, capOwned)
	var dropPtr nir.Value = &nir.ConstInt{Val: 0}
	if dropName != "" {
		dropVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.PtrToIntInst{Result: dropVR, Ptr: &nir.FunctionRef{Name: dropName}, Typ: "i64"})
		dropPtr = dropVR
	}
	// 闭包槽宽（D378）：含 128 位捕获时整闭包统一按 16 字节槽，否则 8 字节
	// （普通闭包行为/性能完全不变——slotSize=8 走既有小闭包池）。
	slotBytes := int64(8)
	if t.slotWideClosures[closureName] {
		slotBytes = 16
	}
	objVRID := t.builder.NewVR()
	objVR := &nir.VirtualRegister{ID: objVRID}
	block.AddInst(&nir.CallInst{
		Result:  objVR,
		Func:    "nsoar_closure_new",
		Args:    []nir.Value{&nir.ConstInt{Val: int64(1 + len(capturedVars))}, dropPtr, &nir.ConstInt{Val: slotBytes}},
		RetType: "i8*",
	})
	fnRefVRID := t.builder.NewVR()
	fnRefVR := &nir.VirtualRegister{ID: fnRefVRID}
	block.AddInst(&nir.PtrToIntInst{Result: fnRefVR, Ptr: &nir.FunctionRef{Name: closureName}, Typ: "i64"})
	t.emitClosureSlotWrite(block, objVR, 0, fnRefVR, "i64", slotBytes)
	for i, capture := range capturedVars {
		capType := capTypes[i]
		capName := capture
		if alias, ok := t.varAliases[capture]; ok {
			capName = alias
		}
		capVRID := t.builder.NewVR()
		var capVR nir.Value = &nir.VirtualRegister{ID: capVRID}
		block.AddInst(&nir.ValRefInst{Result: capVR.(*nir.VirtualRegister), Name: capName, Typ: capType})
		// arena 值 / 拥有型捕获：物化独立副本（堆克隆 / ARC retain），
		// 归闭包对象所有，由 emitCaptureSlotDrop 释放。
		if capOwned[i] {
			if strings.HasPrefix(capture, "__spawn_arg_") {
				// spawn 任务实参：spawn 点已把所有权移交任务（`.move()`/
				// 边界克隆），隐藏实参是唯一持有者 → **直接转移进闭包槽**，
				// 由任务 drop 释放。再复制一份会让源副本无人释放
				// （esc/19 源数组、esc/60 边界克隆实测泄漏）。
			} else if _, isArena := t.arenaDescs[capture]; isArena {
				capVR = t.emitArenaClone(block, capVR, t.arenaDescs[capture])
			} else {
				capVR = t.captureOwnedCopy(block, capVR, capType)
			}
		}
		t.emitClosureSlotWrite(block, objVR, i+1, capVR, capType, slotBytes)
	}
	// 外层闭包最后写入（嵌套闭包在内层完成，不影响本次结果）
	t.lastClosureName = closureName
	return objVR
}

// dottedFunctionName 提取纯标识符点链（pkg.Func / pkg.Sub.Func）。
func dottedFunctionName(e parser.Expr) (string, bool) {
	infix, ok := e.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	var parts []string
	cur := parser.Expr(infix)
	for {
		in, ok := cur.(*parser.InfixExpr)
		if !ok || in.Operator != "." {
			break
		}
		right, ok := in.Right.(*parser.Identifier)
		if !ok {
			return "", false
		}
		parts = append([]string{right.Value}, parts...)
		cur = in.Left
	}
	left, ok := cur.(*parser.Identifier)
	if !ok {
		return "", false
	}
	parts = append([]string{left.Value}, parts...)
	if len(parts) < 2 {
		return "", false
	}
	return strings.Join(parts, "."), true
}

// namedFunctionValue 把源码中的具名函数标识符解析为 NIR 函数。
// 裸名按当前包解析；包限定名（pkg.Func）由调用方传入完整名。
func (t *Translator) namedFunctionValue(name string) (string, *nir.Function) {
	if name == "" {
		return "", nil
	}
	// 局部变量/参数遮蔽同名函数时按变量处理
	if _, isLocal := t.varTypes[name]; isLocal {
		return "", nil
	}
	if fn := t.module.GetFunction(name); fn != nil {
		return name, fn
	}
	if cand := t.resolveQualifiedFunc(name); cand != "" && cand != name {
		if fn := t.module.GetFunction(cand); fn != nil {
			return cand, fn
		}
	}
	return "", nil
}

// isNamedFunctionValue 判断标识符是否应翻译为函数值（而非变量读取）。
func (t *Translator) isNamedFunctionValue(name string) bool {
	actual, fn := t.namedFunctionValue(name)
	return actual != "" && fn != nil && fn.Name != "main"
}

// isPackageFunctionValue 判断点链是否为「包限定函数」pkg.Func。
// 静态方法 P.split 与实例方法 obj.method 不是一等值形式（有/无接收者
// 的 ABI 不同），不能走函数值翻译。
func (t *Translator) isPackageFunctionValue(name string) bool {
	idx := strings.Index(name, ".")
	if idx <= 0 {
		return false
	}
	return t.loadedPkgNames[name[:idx]]
}

// isStaticMethodValueName 判断 Type.method 的左侧是否为类型名（静态方法值）。
// 左侧是局部变量时是绑定接收者的实例方法值，不在此列。
func (t *Translator) isStaticMethodValueName(name string) bool {
	idx := strings.LastIndex(name, ".")
	if idx <= 0 {
		return false
	}
	prefix := name[:idx]
	owner := prefix
	if j := strings.LastIndex(prefix, "."); j >= 0 {
		owner = prefix[j+1:]
	}
	if _, isLocal := t.varTypes[owner]; isLocal {
		return false
	}
	if _, isType := t.typeNames[owner]; isType {
		return true
	}
	_, isStruct := t.structFields[owner]
	return isStruct
}

// ensureDynCallable 保证高阶函数（形参含 fn 类型）有可调用的函数体。
// 直接调用点是按实参形态现场特化（静态内联或 _dyn）；作为一等值被调用时
// 函数值参数一定是运行时对象，因此需要 _dyn 版本（参数走间接调用 ABI）。
func (t *Translator) ensureDynCallable(actual string, def *nir.Function) (string, *nir.Function) {
	if def == nil {
		return actual, def
	}
	hasFnParam := false
	for _, p := range def.Params {
		if strings.HasPrefix(p.Type, "fn_") {
			hasFnParam = true
			break
		}
	}
	if !hasFnParam {
		return actual, def
	}
	dynName := actual + "_dyn"
	if fn := t.module.GetFunction(dynName); fn != nil {
		return dynName, fn
	}
	// _dyn 特化体复制自 actual 的函数体：语义 marker 也按 actual 记录。
	t.module.SetMarkerFuncName(dynName, actual)
	// 形参效果表按**源码名**登记：_dyn 名称必须映射回源码名，否则
	// isReadOnlyParam 落空 → 只读数组形参被误判为拥有型（S8-A 报 L4），
	// 且调用点/被调方对同一形参的所有权契约分叉。
	if _, ok := t.fnSourceNames[dynName]; !ok {
		srcEffect := actual
		if s := t.fnSourceNames[actual]; s != "" {
			srcEffect = s
		}
		t.fnSourceNames[dynName] = srcEffect
	}
	orig := t.delayedFuncDefs[actual]
	if orig == nil {
		// 名称已限定但延迟表按短名登记：按后缀查一次。
		for name, stmt := range t.delayedFuncDefs {
			if strings.HasSuffix(actual, "."+name) || name == actual {
				orig = stmt
				break
			}
		}
	}
	if orig == nil {
		return actual, def
	}
	specialized := *orig
	specialized.Name = &parser.Identifier{Value: dynName}
	objParams := make(map[string]bool)
	for _, p := range specialized.Params {
		if p.Type != nil && strings.HasPrefix(p.Type.Value, "fn_") {
			objParams[p.Name.Value] = true
			// 不得残留其他调用点建立的静态内联映射
			delete(t.funcPtrMapping, p.Name.Value)
		}
	}
	t.objectFnParams[dynName] = objParams
	t.registerFunction(&specialized)
	t.translateFunction(&specialized)
	fn := t.module.GetFunction(dynName)
	if fn == nil {
		return actual, def
	}
	return dynName, fn
}

// emitNamedFunctionValue 生成具名函数的一等值：
// 单槽闭包对象 [thunk 指针]，thunk 拥有闭包 ABI 并直接调用原函数。
func (t *Translator) emitNamedFunctionValue(fn *nir.Function, block *nir.BasicBlock, srcName string) nir.Value {
	actual, def := t.namedFunctionValue(srcName)
	if actual == "" || def == nil {
		return nil
	}
	actual, def = t.ensureDynCallable(actual, def)
	thunkName := t.ensureFunctionValueThunk(actual, def)

	objID := t.builder.NewVR()
	obj := &nir.VirtualRegister{ID: objID}
	block.AddInst(&nir.CallInst{
		Result:  obj,
		Func:    "nsoar_closure_new",
		Args:    []nir.Value{&nir.ConstInt{Val: 1}, &nir.ConstInt{Val: 0}, &nir.ConstInt{Val: 8}},
		RetType: "i8*",
	})
	fnRefID := t.builder.NewVR()
	fnRef := &nir.VirtualRegister{ID: fnRefID}
	block.AddInst(&nir.PtrToIntInst{Result: fnRef, Ptr: &nir.FunctionRef{Name: thunkName}, Typ: "i64"})
	block.AddInst(&nir.ArrSetInst{Arr: obj, Index: &nir.ConstInt{Val: 0}, Val: fnRef, RawArr: true, BoundsProven: true})
	return obj
}

// methodValueTarget 识别方法作为一等值的目标：
//   - obj.method：绑定接收者（bound=true），thunk 从闭包对象槽 1 取接收者；
//   - Type.method：静态方法（bound=false），与普通具名函数同 ABI。
//
// 字段优先：结构体同名字段存在时不按方法处理（字段值走普通翻译）。
func (t *Translator) methodValueTarget(e parser.Expr) (actual string, def *nir.Function, bound bool, ok bool) {
	infix, isInfix := e.(*parser.InfixExpr)
	if !isInfix || infix.Operator != "." {
		return "", nil, false, false
	}
	right, isIdent := infix.Right.(*parser.Identifier)
	if !isIdent {
		return "", nil, false, false
	}

	// 静态方法 Type.method：左侧类型名（不是局部变量）且该点链解析到函数。
	if leftID, isLeftIdent := infix.Left.(*parser.Identifier); isLeftIdent {
		if _, isLocal := t.varTypes[leftID.Value]; !isLocal {
			if _, isType := t.typeNames[leftID.Value]; isType {
				name := leftID.Value + "." + right.Value
				if a, d := t.namedFunctionValue(name); d != nil {
					return a, d, false, true
				}
			}
		}
	}

	// 绑定接收者 obj.method。
	recvType := strings.TrimPrefix(t.inferTypeFromExprWithContext(infix.Left), "shared_")
	if recvType == "" {
		return "", nil, false, false
	}
	if fields, isStruct := t.structFields[recvType]; isStruct {
		if _, isField := fields[right.Value]; isField {
			return "", nil, false, false // 字段优先
		}
	}
	actualName := t.resolveQualifiedFunc(recvType + "." + right.Value)
	def = t.module.GetFunction(actualName)
	if def == nil || len(def.Params) == 0 {
		return "", nil, false, false
	}
	// 多返回方法的 Params = [__retptr, self, user...]，self 在下标 1。
	selfIdx := 0
	if def.Params[0].Name == "__retptr" {
		selfIdx = 1
	}
	if len(def.Params) <= selfIdx || def.Params[selfIdx].Name != "self" {
		return "", nil, false, false
	}
	return actualName, def, true, true
}

// emitBoundMethodValue 生成绑定接收者的方法值对象 [thunk, receiver]。
func (t *Translator) emitBoundMethodValue(fn *nir.Function, block *nir.BasicBlock, e parser.Expr) (nir.Value, bool) {
	actual, def, bound, ok := t.methodValueTarget(e)
	if !ok || !bound {
		return nil, false
	}
	actual, def = t.ensureDynCallable(actual, def)
	infix := e.(*parser.InfixExpr)
	receiver := t.translateExpr(fn, block, infix.Left)
	block = t.consumeMergeBlock(block)
	// 字符串接收者：对象持有独立引用（与容器字段的 ARC 规则一致）。
	// 多返回方法的 self 在下标 1（下标 0 是 __retptr）。
	selfIdx := 0
	if len(def.Params) > 0 && def.Params[0].Name == "__retptr" {
		selfIdx = 1
	}
	if selfIdx < len(def.Params) && def.Params[selfIdx].Type == "string" {
		t.emitRetain(block, receiver)
	}

	objID := t.builder.NewVR()
	obj := &nir.VirtualRegister{ID: objID}
	block.AddInst(&nir.CallInst{
		Result:  obj,
		Func:    "nsoar_closure_new",
		Args:    []nir.Value{&nir.ConstInt{Val: 2}, &nir.ConstInt{Val: 0}, &nir.ConstInt{Val: 8}},
		RetType: "i8*",
	})
	thunkName := t.ensureBoundMethodThunk(actual, def)
	fnRefID := t.builder.NewVR()
	fnRef := &nir.VirtualRegister{ID: fnRefID}
	block.AddInst(&nir.PtrToIntInst{Result: fnRef, Ptr: &nir.FunctionRef{Name: thunkName}, Typ: "i64"})
	block.AddInst(&nir.ArrSetInst{Arr: obj, Index: &nir.ConstInt{Val: 0}, Val: fnRef, RawArr: true, BoundsProven: true})
	block.AddInst(&nir.ArrSetInst{Arr: obj, Index: &nir.ConstInt{Val: 1}, Val: receiver, RawArr: true, BoundsProven: true})
	return obj, true
}

// ensureBoundMethodThunk 生成绑定方法值的闭包 ABI 转发函数：
//
//	单返回: <ret> mval_N_<Type_method>(i8* __closure, <去掉 self 的参数...>)
//	多返回: void   mval_N_<Type_method>(i8* __retptr, i8* __closure, <去掉 self 的参数...>)
//
// 多返回时 def.Params = [__retptr, self, user...]，需要把 __retptr 前置到
// __closure 之前，并从 ElemType 里跳过这两个内部参数拿到真正的接收者类型。
func (t *Translator) ensureBoundMethodThunk(actual string, def *nir.Function) string {
	key := "bound:" + actual
	if name, ok := t.fnValueThunks[key]; ok {
		return name
	}
	sanitized := strings.NewReplacer(".", "_", "<", "_", ">", "", ",", "_").Replace(actual)
	thunkName := fmt.Sprintf("mval_%d_%s", len(t.fnValueThunks)+1, sanitized)
	t.fnValueThunks[key] = thunkName

	thunk := nir.NewFunction(thunkName, def.ReturnType)
	thunk.MultiRetTypes = def.MultiRetTypes
	multi := len(def.MultiRetTypes) > 0
	if multi {
		thunk.AddParam("__retptr", "i8*")
	}
	thunk.AddParam("__closure", "i8*")
	selfIdx := 0 // def.Params 中接收者的下标
	userParams := def.Params[1:]
	if multi {
		selfIdx = 1
		userParams = def.Params[2:]
	}
	for _, p := range userParams {
		thunk.AddParam(p.Name, p.Type)
	}
	entry := thunk.NewBlock("entry")
	closureRef := &nir.VirtualRegister{ID: t.builder.NewVR()}
	entry.AddInst(&nir.ValRefInst{Result: closureRef, Name: "__closure", Typ: "i8*"})
	recvType := "i8*"
	if selfIdx < len(def.Params) {
		recvType = def.Params[selfIdx].Type
	}
	recv := &nir.VirtualRegister{ID: t.builder.NewVR()}
	entry.AddInst(&nir.ArrGetInst{Result: recv, Arr: closureRef,
		Index: &nir.ConstInt{Val: 1}, ElemType: recvType, RawArr: true, BoundsProven: true})
	args := []nir.Value{}
	if multi {
		retRef := &nir.VirtualRegister{ID: t.builder.NewVR()}
		entry.AddInst(&nir.ValRefInst{Result: retRef, Name: "__retptr", Typ: "i8*"})
		args = append(args, retRef)
	}
	args = append(args, recv)
	for _, p := range userParams {
		ref := &nir.VirtualRegister{ID: t.builder.NewVR()}
		entry.AddInst(&nir.ValRefInst{Result: ref, Name: p.Name, Typ: p.Type})
		args = append(args, ref)
	}
	var retVal nir.Value
	if def.ReturnType == "void" {
		entry.AddInst(&nir.CallInst{Func: actual, Args: args, RetType: "void"})
	} else {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		entry.AddInst(&nir.CallInst{Result: vr, Func: actual, Args: args,
			RetType:     def.ReturnType,
			StringFresh: def.ReturnType == "string"})
		retVal = vr
	}
	entry.SetTerminator(&nir.ReturnInst{Val: retVal})
	t.module.AddFunction(thunk)
	return thunkName
}

// ensureFunctionValueThunk 为具名函数生成（或复用）闭包 ABI 转发函数：
//
//	单返回: <ret> fnval_N_<name>(i8* __closure, <原参数...>)
//	多返回: void   fnval_N_<name>(i8* __retptr, i8* __closure, <原参数...>)
//
// 多返回时原函数的 def.Params[0] 是 __retptr（sret 缓冲）。调用点
// `emitClosureCallSret` 传的参数顺序是 [retPtr, obj, args...]，因此
// thunk 必须把 __retptr 放在 __closure 之前并原样转发给被调函数。
func (t *Translator) ensureFunctionValueThunk(actual string, def *nir.Function) string {
	if name, ok := t.fnValueThunks[actual]; ok {
		return name
	}
	sanitized := strings.NewReplacer(".", "_", "<", "_", ">", "", ",", "_").Replace(actual)
	thunkName := fmt.Sprintf("fnval_%d_%s", len(t.fnValueThunks)+1, sanitized)
	t.fnValueThunks[actual] = thunkName

	thunk := nir.NewFunction(thunkName, def.ReturnType)
	thunk.MultiRetTypes = def.MultiRetTypes
	// 原函数形参（多返回时第 0 个是 __retptr，单独前置）
	userParams := def.Params
	multi := len(def.MultiRetTypes) > 0
	if multi {
		thunk.AddParam("__retptr", "i8*")
		userParams = def.Params[1:]
	}
	thunk.AddParam("__closure", "i8*")
	for _, p := range userParams {
		thunk.AddParam(p.Name, p.Type)
	}
	entry := thunk.NewBlock("entry")
	args := make([]nir.Value, 0, len(def.Params)+1)
	if multi {
		retRef := &nir.VirtualRegister{ID: t.builder.NewVR()}
		entry.AddInst(&nir.ValRefInst{Result: retRef, Name: "__retptr", Typ: "i8*"})
		args = append(args, retRef)
	}
	for _, p := range userParams {
		ref := &nir.VirtualRegister{ID: t.builder.NewVR()}
		entry.AddInst(&nir.ValRefInst{Result: ref, Name: p.Name, Typ: p.Type})
		args = append(args, ref)
	}
	var retVal nir.Value
	if def.ReturnType == "void" {
		entry.AddInst(&nir.CallInst{Func: actual, Args: args, RetType: "void"})
	} else {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		entry.AddInst(&nir.CallInst{Result: vr, Func: actual, Args: args,
			RetType:     def.ReturnType,
			StringFresh: def.ReturnType == "string"})
		retVal = vr
	}
	entry.SetTerminator(&nir.ReturnInst{Val: retVal})
	t.module.AddFunction(thunk)
	return thunkName
}

// captureList 按首次出现顺序收集捕获变量。
// 必须是确定性的：闭包槽位顺序 = 本列表顺序，而 spawn 释放函数按实参顺序
// 取槽位。用 map 迭代会随机换序，导致释放函数把标量当通道释放（崩溃）。
type captureList struct {
	seen  map[string]bool
	names []string
}

func newCaptureList() *captureList {
	return &captureList{seen: make(map[string]bool)}
}

func (c *captureList) add(name string) {
	if c.seen[name] {
		return
	}
	c.seen[name] = true
	c.names = append(c.names, name)
}

// analyzeClosureCaptures 分析闭包捕获的外部变量（首次出现顺序）
func (t *Translator) analyzeClosureCaptures(expr *parser.ClosureExpr) []string {
	captured := newCaptureList()

	// 收集闭包参数名（这些不是捕获的变量）
	paramNames := make(map[string]bool)
	for _, p := range expr.Params {
		paramNames[p.Name.Value] = true
	}

	// 分析闭包体中的标识符
	if expr.Body != nil {
		t.findCapturedVars(expr.Body, paramNames, captured)
	}

	return captured.names
}

func cloneCaptureBindings(names map[string]bool) map[string]bool {
	result := make(map[string]bool, len(names))
	for name, bound := range names {
		result[name] = bound
	}
	return result
}

// findCapturedVars 在块中查找捕获的变量
func (t *Translator) findCapturedVars(block *parser.BlockStmt, paramNames map[string]bool, captured *captureList) {
	if block == nil {
		return
	}

	paramNames = cloneCaptureBindings(paramNames)
	for _, stmt := range block.Stmts {
		t.findCapturedVarsInStmt(stmt, paramNames, captured)
	}
}

// findCapturedVarsInStmt 在语句中查找捕获的变量
func (t *Translator) findCapturedVarsInStmt(stmt parser.Stmt, paramNames map[string]bool, captured *captureList) {
	switch s := stmt.(type) {
	case *parser.ValStmt:
		for _, v := range s.Values {
			if v != nil {
				t.findCapturedVarsInExpr(v, paramNames, captured)
			}
		}
		// 初始化式先查外层，再引入声明；内层块的绑定不泄漏到兄弟块。
		for _, name := range s.Names {
			paramNames[name.Value] = true
		}
	case *parser.ReturnStmt:
		for _, v := range s.Values {
			if v != nil {
				t.findCapturedVarsInExpr(v, paramNames, captured)
			}
		}
	case *parser.ExprStmt:
		t.findCapturedVarsInExpr(s.Expr, paramNames, captured)
	case *parser.IfStmt:
		if s.Condition != nil {
			t.findCapturedVarsInExpr(s.Condition, paramNames, captured)
		}
		if s.Consequence != nil {
			t.findCapturedVars(s.Consequence, paramNames, captured)
		}
		if s.Alternative != nil {
			t.findCapturedVarsInStmt(s.Alternative, paramNames, captured)
		}
	case *parser.ForStmt:
		// 迭代源在循环绑定之外求值；Init 的局部名仅在本循环内有效。
		t.findCapturedVarsInExpr(s.IterExpr, paramNames, captured)
		loopNames := cloneCaptureBindings(paramNames)
		if s.Init != nil {
			t.findCapturedVarsInStmt(s.Init, loopNames, captured)
		}
		t.findCapturedVarsInExpr(s.Condition, loopNames, captured)
		if s.Update != nil {
			t.findCapturedVarsInStmt(s.Update, loopNames, captured)
		}
		if s.IndexVar != nil {
			loopNames[s.IndexVar.Value] = true
		}
		if s.IterVar != nil {
			loopNames[s.IterVar.Value] = true
		}
		t.findCapturedVars(s.Body, loopNames, captured)
	case *parser.BlockStmt:
		t.findCapturedVars(s, paramNames, captured)
	case *parser.UnsafeStmt:
		// unsafe 是词法块：块内引用的外部变量同样是捕获
		// （漏掉会生成「未定义值 %x」的非法 IR）。
		t.findCapturedVars(s.Body, paramNames, captured)
	case *parser.MatchStmt:
		// match 的 subject 与各分支体都可能引用外部变量（D333）。
		// 漏掉时闭包体内的 match 会生成 `%e` 未定义值（实测带载荷枚举
		// 在闭包里 match 直接链接失败）。
		if s.Subject != nil {
			t.findCapturedVarsInExpr(s.Subject, paramNames, captured)
		}
		for _, c := range s.Cases {
			if c.Body != nil {
				t.findCapturedVars(c.Body, paramNames, captured)
			}
		}
		if s.Wildcard != nil {
			t.findCapturedVars(s.Wildcard, paramNames, captured)
		}
	case *parser.SwitchStmt:
		if s.Subject != nil {
			t.findCapturedVarsInExpr(s.Subject, paramNames, captured)
		}
		for _, c := range s.Cases {
			for _, v := range c.Values {
				t.findCapturedVarsInExpr(v, paramNames, captured)
			}
			if c.Body != nil {
				t.findCapturedVars(c.Body, paramNames, captured)
			}
		}
		if s.Default != nil {
			t.findCapturedVars(s.Default, paramNames, captured)
		}
	case *parser.SelectStmt:
		for _, arm := range s.Arms {
			if arm.Chan != nil {
				t.findCapturedVarsInExpr(arm.Chan, paramNames, captured)
			}
			if arm.SendValue != nil {
				t.findCapturedVarsInExpr(arm.SendValue, paramNames, captured)
			}
			if arm.Body != nil {
				t.findCapturedVars(arm.Body, paramNames, captured)
			}
		}
		if s.Default != nil {
			t.findCapturedVars(s.Default, paramNames, captured)
		}
	case *parser.DeferStmt:
		if s.Expr != nil {
			t.findCapturedVarsInExpr(s.Expr, paramNames, captured)
		}
	}
}

// findCapturedVarsInExpr 在表达式中查找捕获的变量
func (t *Translator) findCapturedVarsInExpr(expr parser.Expr, paramNames map[string]bool, captured *captureList) {
	switch e := expr.(type) {
	case *parser.Identifier:
		// 如果不是参数，且是外部变量，则是捕获的变量
		if !paramNames[e.Value] {
			if _, isVar := t.varTypes[e.Value]; isVar {
				captured.add(e.Value)
			}
		}
	case *parser.InfixExpr:
		t.findCapturedVarsInExpr(e.Left, paramNames, captured)
		t.findCapturedVarsInExpr(e.Right, paramNames, captured)
	case *parser.PrefixExpr:
		t.findCapturedVarsInExpr(e.Right, paramNames, captured)
	case *parser.CallExpr:
		t.findCapturedVarsInExpr(e.Func, paramNames, captured)
		for _, arg := range e.Args {
			t.findCapturedVarsInExpr(arg, paramNames, captured)
		}
	case *parser.IndexExpr:
		t.findCapturedVarsInExpr(e.Left, paramNames, captured)
		t.findCapturedVarsInExpr(e.Index, paramNames, captured)
	case *parser.SliceExpr:
		t.findCapturedVarsInExpr(e.Left, paramNames, captured)
		t.findCapturedVarsInExpr(e.Low, paramNames, captured)
		t.findCapturedVarsInExpr(e.High, paramNames, captured)
	case *parser.ArrayLit:
		for _, el := range e.Elems {
			t.findCapturedVarsInExpr(el, paramNames, captured)
		}
	case *parser.MapLit:
		for _, k := range e.Keys {
			t.findCapturedVarsInExpr(k, paramNames, captured)
		}
		for _, v := range e.Vals {
			t.findCapturedVarsInExpr(v, paramNames, captured)
		}
	case *parser.StructLit:
		for _, v := range e.Fields {
			t.findCapturedVarsInExpr(v, paramNames, captured)
		}
	case *parser.YieldExpr:
		t.findCapturedVarsInExpr(e.Value, paramNames, captured)
	case *parser.AssignExpr:
		t.findCapturedVarsInExpr(e.Left, paramNames, captured)
		t.findCapturedVarsInExpr(e.Right, paramNames, captured)
	case *parser.IfStmt:
		// if 表达式（值位置）
		if e.Condition != nil {
			t.findCapturedVarsInExpr(e.Condition, paramNames, captured)
		}
		if e.Consequence != nil {
			t.findCapturedVars(e.Consequence, paramNames, captured)
		}
		if e.Alternative != nil {
			t.findCapturedVarsInStmt(e.Alternative, paramNames, captured)
		}
	case *parser.MatchStmt:
		t.findCapturedVarsInStmt(e, paramNames, captured)
	case *parser.SwitchStmt:
		t.findCapturedVarsInStmt(e, paramNames, captured)
	case *parser.SuspendExpr:
		t.findCapturedVarsInExpr(e.Value, paramNames, captured)
	case *parser.SpawnExpr:
		t.findCapturedVarsInExpr(e.Call, paramNames, captured)
	case *parser.ScopeExpr:
		if e.Body != nil {
			t.findCapturedVars(e.Body, paramNames, captured)
		}
	case *parser.BlockExpr:
		if e.Block != nil {
			t.findCapturedVars(e.Block, paramNames, captured)
		}
	case *parser.ErrorHandlerExpr:
		t.findCapturedVarsInExpr(e.Expr, paramNames, captured)
		if e.Handler != nil {
			t.findCapturedVarsInExpr(e.Handler, paramNames, captured)
		}
	}
}

// translateErrorHandler 翻译 !> 错误处理表达式
// !> 本质是 !> {} 的语法糖，编译器自动补全为 { r> error }
func (t *Translator) translateErrorHandler(fn *nir.Function, block *nir.BasicBlock, expr *parser.ErrorHandlerExpr) nir.Value {
	// 多返回值 + !E：sret 写值、返回 i16 错误索引，走专用路径。
	// 包体 AST 由翻译器另行解析，语义层的 MultiError/MultiReturns 标注不可见，
	// 因此以 NIR 函数元数据为准（具名函数/方法）；wait() 的 AST 标注仍可用。
	if call, ok := unwrapCallWrappers(expr.Expr).(*parser.CallExpr); ok {
		multi := len(call.MultiReturns) > 0 && call.MultiError
		if def := t.multiReturnCallee(call); def != nil &&
			len(def.MultiRetTypes) > 0 && def.ErrorType != "" {
			multi = true
			if len(call.MultiReturns) == 0 {
				call.MultiReturns = def.MultiRetTypes
			}
		}
		if multi {
			return t.translateMultiErrorHandler(fn, block, expr, call)
		}
	}
	// 翻译可能失败的表达式（返回元组 {value, error_tag}）
	callVal := t.translateExpr(fn, block, expr.Expr)

	// !> 的结果类型 = 被调用函数的成功类型（纯失败函数为 void）
	successType := tupleValueTypeName(t.inferTypeFromExprWithContext(expr.Expr))
	if successType == "" {
		successType = "i64"
	}
	// 元组 value 槽的**存储类型**：默认 i64（非 128 位值都打包成 8 字节），
	// 128 位成功类型用 i128（占两字，D378）。
	rawSlotType := "i64"
	if nir.IsWideSlot(successType) {
		rawSlotType = "i128"
	}
	// 结果变量的**值类型** = 成功类型（指针/浮点/结构体各是各的）。
	resultTyp := successType
	if resultTyp == "void" {
		resultTyp = "i64" // 纯失败函数没有成功值，结果变量仅占位
	}

	// tuple 结构体规范名（用于查真实字段偏移：value 若是 i128 占两字，
	// error 字段偏移是 16 而非 8）。
	tupleTypeName := t.inferTypeFromExprWithContext(expr.Expr)
	errOffset := t.structFieldOffset(tupleTypeName, "error")
	// 提取错误标签（字段索引 1）
	errTagVRID := t.builder.NewVR()
	errTagVR := &nir.VirtualRegister{ID: errTagVRID}
	block.AddInst(&nir.StructGetInst{
		Result:      errTagVR,
		Obj:         callVal,
		ObjType:     "__tuple_internal",
		Field:       "error",
		FieldType:   "i16",
		FieldIndex:  1,
		FieldOffset: errOffset,
	})

	// 比较错误标签 > 0
	cmpVRID := t.builder.NewVR()
	cmpVR := &nir.VirtualRegister{ID: cmpVRID}
	block.AddInst(&nir.ICmpInst{
		Result: cmpVR,
		Cond:   "sgt",
		LHS:    errTagVR,
		RHS:    &nir.ConstInt{Val: 0},
		Typ:    "i16",
	})

	// 提取成功值（字段索引 0；槽类型 = 成功类型，i128 时读 i128）
	valVRID := t.builder.NewVR()
	rawValVR := &nir.VirtualRegister{ID: valVRID}
	block.AddInst(&nir.StructGetInst{
		Result:      rawValVR,
		Obj:         callVal,
		ObjType:     "__tuple_internal",
		Field:       "value",
		FieldType:   rawSlotType,
		FieldIndex:  0,
		FieldOffset: t.structFieldOffset(tupleTypeName, "value"),
	})
	// 错误元组本体：value/error 已按值取出（value 槽是打包标量，不含所有权），
	// 本体本身由被调方 struct.new 分配、调用方负责回收。漏掉时每次调用
	// 泄漏一份 16B 元组（循环里 1M 次 !E 调用峰值 43MB）。
	// free_body 只回收静态 region 的独立本体；区域继承的元组随帧回滚。
	block.AddInst(&nir.CallInst{
		Func:    "nsoar_free_body",
		Args:    []nir.Value{callVal},
		RetType: "void",
	})

	// 创建继续块、错误处理块与汇合块。
	// 结果槽在分支前声明：成功块与 handler 块分别写入，汇合块统一读取
	// （此前成功值写在 continue 块顶部，handler 跳回时会把结果覆盖成成功值）。
	resultVarName := fmt.Sprintf("__err_result_%d", t.builder.NewVR())
	// 结果槽零初始化（ValDecl 无 Init = memzero）：成功块与 handler 块都会
	// 在汇合前**先写**结果槽，初始化不需要任何对象。此前对容器/定长数组/
	// 结构体用 zeroNIRValue 预分配空对象，随后被覆盖且无人释放 → 每次
	// `expr !> {...}` 泄漏一份空容器（fixed_array/17、error_handling/16）。
	var resultInit nir.Value
	block.AddInst(&nir.ValDeclInst{
		Name:  resultVarName,
		Typ:   resultTyp,
		Init:  resultInit,
		IsMut: true,
	})
	continueBlock := fn.NewBlock("error.continue")
	errorBlock := fn.NewBlock("error.handle")
	joinBlock := fn.NewBlock("error.join")
	// 处理块内注入的 `error` 是可读字符串的**拥有引用**（运行时新建）。
	// 处理块所有出口先到清理块释放它，再进汇合块；成功路径直达汇合块。
	var handlerCleanup *nir.BasicBlock
	var handlerLocals []string
	handlerErrVar := ""

	// 条件分支：如果有错误，跳转到错误处理块；否则跳转到继续块
	block.SetTerminator(&nir.CondBranchInst{
		Cond:      cmpVR,
		ThenBlock: errorBlock,
		ElseBlock: continueBlock,
	})
	// 成功路径：写入调用结果后汇合
	successVal := nir.Value(rawValVR)
	if successType != "void" {
		successVal = t.unpackErrorTupleValue(continueBlock, rawValVR, successType)
	}
	continueBlock.AddInst(&nir.WriteInst{Name: resultVarName, Val: successVal})
	continueBlock.SetTerminator(&nir.BranchInst{Target: joinBlock})

	// 统一处理：!> 和 !> { ... } 使用相同的代码路径
	// !> 编译器自动补全为 !> { r> error }
	if expr.Handler != nil {
		// 用户提供了处理逻辑: !> { ... }
		// 将错误索引转换为可读字符串
		t.usesErrorString = true
		errStrVRID := t.builder.NewVR()
		errStrVR := &nir.VirtualRegister{ID: errStrVRID}
		errorBlock.AddInst(&nir.CallInst{
			Result:  errStrVR,
			Func:    "error_to_string",
			Args:    []nir.Value{errTagVR},
			RetType: "string",
			// 运行时新建错误文本（拥有引用归调用方）。
			StringFresh: true,
		})

		// 注入 error 变量（可读字符串）- 使用唯一名称避免冲突
		errorVarName := fmt.Sprintf("__error_%d", t.builder.NewVR())
		errorBlock.AddInst(&nir.ValDeclInst{
			Name:  errorVarName,
			Typ:   "string",
			Init:  errStrVR,
			IsMut: false,
		})
		// 清理块：释放注入的 error 字符串。处理块内任意出口（含嵌套分支
		// 的 r>）都先到这里；`error.move()` 路径所有权已转移，直达汇合块。
		handlerErrVar = errorVarName
		handlerCleanup = fn.NewBlock("error.cleanup")
		t.emitReleaseVar(handlerCleanup, errorVarName)
		handlerCleanup.SetTerminator(&nir.BranchInst{Target: joinBlock})
		// 保存旧的 varTypes 映射，翻译完后恢复
		oldErrorVar, hadErrorVar := t.varTypes["error"]
		oldErrorType, hadErrorType := t.varActualTypes["error"]
		// 将 "error" 映射到实际的变量名和类型
		t.varTypes["error"] = errorVarName
		t.varActualTypes["error"] = "string"

		// 处理块的 r>（含 if/for 等嵌套分支）统一写入结果槽并跳到汇合块，
		// 由 translateReturn 的 errHandler 分支处理。这样 handler 内的 r>
		// 不会被误翻成外层函数的 return。
		savedHandlerResult := t.errHandlerResult
		savedHandlerJoin := t.errHandlerJoin
		savedHandlerType := t.errHandlerType
		savedHandlerRealJoin := t.errHandlerRealJoin
		t.errHandlerResult = resultVarName
		t.errHandlerJoin = handlerCleanup
		t.errHandlerRealJoin = joinBlock
		t.errHandlerType = resultTyp
		// 处理块内的泛型枚举构造（`r> Box.Wrap(-1)`）靠 resultTyp 推断实例类型
		// （D381）：否则 `Box.Wrap` 被当普通函数调用，生成 `call void @Box_Wrap`。
		savedHEnumHint := t.enumInstanceHint
		if strings.HasPrefix(resultTyp, "__tuple_") {
			// 不会：resultTyp 已是成功值类型
		}
		if strings.Contains(resultTyp, "<") {
			hb := resultTyp
			if i := strings.Index(hb, "<"); i >= 0 {
				hb = hb[:i]
			}
			if _, ok := t.genericEnums[hb]; ok {
				t.enumInstanceHint = resultTyp
			}
		}
		declCap := t.beginDeclCapture()
		if be, ok := expr.Handler.(*parser.BlockExpr); ok && be.Block != nil {
			for _, st := range be.Block.Stmts {
				if errorBlock.Terminator != nil {
					break
				}
				t.translateStmt(fn, errorBlock, st)
				if t.switchMergeBlock != nil {
					errorBlock = t.switchMergeBlock
					t.switchMergeBlock = nil
				}
				if t.forExitBlock != nil {
					errorBlock = t.forExitBlock
					t.forExitBlock = nil
				}
			}
		} else {
			handlerVal := t.translateExpr(fn, errorBlock, expr.Handler)
			if successType != "void" {
				srcType := t.inferTypeFromExprWithContext(expr.Handler)
				handlerVal = t.coerceNumeric(errorBlock, handlerVal, srcType, resultTyp)
				// 结果槽持有独立引用：借用视图（尤其 `error` 本身）必须 retain。
				// `error.move()` 也按副本处理（多 retain 一次，由清理块释放），
				// 这样处理块出口统一经过清理块，局部变量不会漏释放。
				if resultTyp == "string" &&
					(!t.isStringFreshExpr(expr.Handler) || handlerMovesError(expr.Handler)) {
					t.emitRetain(errorBlock, handlerVal)
				}
				errorBlock.AddInst(&nir.WriteInst{Name: resultVarName, Val: handlerVal})
			}
		}
		handlerLocals = t.endDeclCapture(declCap)
		t.errHandlerResult = savedHandlerResult
		t.errHandlerJoin = savedHandlerJoin
		t.errHandlerRealJoin = savedHandlerRealJoin
		t.errHandlerType = savedHandlerType
		t.enumInstanceHint = savedHEnumHint

		// 恢复 varTypes
		if hadErrorVar {
			t.varTypes["error"] = oldErrorVar
		} else {
			delete(t.varTypes, "error")
		}
		if hadErrorType {
			t.varActualTypes["error"] = oldErrorType
		} else {
			delete(t.varActualTypes, "error")
		}
	} else {
		// 编译器自动补全: !> = !> { r> error }
		// 当前函数有 !XXX，按 ABI 把错误传播给调用者；
		// main（错误边界）没有 !XXX：打印 `unhandled error: 组名.标签` 后退出 1。
		t.emitErrorReturn(fn, errorBlock, errTagVR)
	}

	// 处理块汇合（传播形态已在 errorBlock 内 return，无需汇合）
	if handlerCleanup != nil {
		if len(handlerLocals) > 0 {
			// 处理块局部变量在处理块出口释放（不登记到外层函数/循环体）。
			handlerCleanup.AddInst(t.newScopeEnd("error_handler_exit", handlerLocals, 0))
		}
		if errorBlock.Terminator == nil {
			errorBlock.SetTerminator(&nir.BranchInst{Target: handlerCleanup})
		} else if b, ok := errorBlock.Terminator.(*nir.BranchInst); !ok ||
			(b.Target != handlerCleanup && b.Target != joinBlock) {
			// 处理块以函数级返回结束（如错误标签 r>）：error 引用与局部变量
			// 没有经过清理块，仍需在本块收尾（指令位于终结符之前执行）。
			if len(handlerLocals) > 0 {
				errorBlock.AddInst(t.newScopeEnd("error_handler_exit", handlerLocals, 0))
			}
			t.emitReleaseVar(errorBlock, handlerErrVar)
		}
	} else if errorBlock.Terminator == nil {
		errorBlock.SetTerminator(&nir.BranchInst{Target: joinBlock})
	}

	// 汇合块读取结果
	resultVRID := t.builder.NewVR()
	resultVR := &nir.VirtualRegister{ID: resultVRID}
	joinBlock.AddInst(&nir.ValRefInst{Result: resultVR, Name: resultVarName, Typ: resultTyp})

	// 后续指令在汇合块中执行
	t.switchMergeBlock = joinBlock
	return resultVR
}

// translateMultiErrorHandler 翻译多返回值函数调用的 !>：
// 调用方提供 sret 缓冲，被调方返回 i16 错误索引（0 = 成功）。
// 成功时缓冲中已是各返回值；失败时按处理形态写回退值或向上传播。
func (t *Translator) translateMultiErrorHandler(fn *nir.Function, block *nir.BasicBlock,
	expr *parser.ErrorHandlerExpr, call *parser.CallExpr) nir.Value {
	n := len(call.MultiReturns)
	buf := t.pendingRetPtr
	if buf == nil {
		tmp := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.StackAllocInst{Result: tmp, Size: int64(8 * n)})
		buf = tmp
	}

	savedPtr := t.pendingRetPtr
	savedCall := t.pendingMultiCall
	t.pendingRetPtr = buf
	t.pendingMultiCall = call
	errVal := t.translateExpr(fn, block, expr.Expr)
	t.pendingRetPtr = savedPtr
	t.pendingMultiCall = savedCall
	if errVal == nil {
		errVal = &nir.ConstInt{Val: 0}
	}

	errTag := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ICmpInst{
		Result: errTag,
		Cond:   "ne",
		LHS:    errVal,
		RHS:    &nir.ConstInt{Val: 0},
		Typ:    "i16",
	})

	continueBlock := fn.NewBlock("error.multi.continue")
	errorBlock := fn.NewBlock("error.multi.handle")
	joinBlock := fn.NewBlock("error.multi.join")
	var handlerCleanup *nir.BasicBlock
	var handlerLocals []string
	handlerErrVar := ""
	block.SetTerminator(&nir.CondBranchInst{
		Cond:      errTag,
		ThenBlock: errorBlock,
		ElseBlock: continueBlock,
	})
	// 成功路径：各返回值已由被调方写入 buf。
	continueBlock.SetTerminator(&nir.BranchInst{Target: joinBlock})

	if expr.Handler != nil {
		types := make([]string, len(call.MultiReturns))
		for i, src := range call.MultiReturns {
			types[i] = t.nirTypeOfSource(src)
		}
		// 处理块中的 `error` 可读字符串（与单返回值处理形态一致）。
		t.usesErrorString = true
		errStrVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
		errorBlock.AddInst(&nir.CallInst{
			Result:  errStrVR,
			Func:    "error_to_string",
			Args:    []nir.Value{errVal},
			RetType: "string",
			// 运行时新建错误文本（拥有引用归调用方）。
			StringFresh: true,
		})
		errorVarName := fmt.Sprintf("__error_%d", t.builder.NewVR())
		errorBlock.AddInst(&nir.ValDeclInst{Name: errorVarName, Typ: "string", Init: errStrVR, IsMut: false})
		handlerErrVar = errorVarName
		handlerCleanup = fn.NewBlock("error.multi.cleanup")
		t.emitReleaseVar(handlerCleanup, errorVarName)
		handlerCleanup.SetTerminator(&nir.BranchInst{Target: joinBlock})
		oldErrorVar, hadErrorVar := t.varTypes["error"]
		oldErrorType, hadErrorType := t.varActualTypes["error"]
		t.varTypes["error"] = errorVarName
		t.varActualTypes["error"] = "string"
		defer func() {
			if hadErrorVar {
				t.varTypes["error"] = oldErrorVar
			} else {
				delete(t.varTypes, "error")
			}
			if hadErrorType {
				t.varActualTypes["error"] = oldErrorType
			} else {
				delete(t.varActualTypes, "error")
			}
		}()
		savedBuf := t.errHandlerMultiBuf
		savedTypes := t.errHandlerMultiTypes
		savedJoin := t.errHandlerJoin
		savedRealJoin := t.errHandlerRealJoin
		savedResult := t.errHandlerResult
		t.errHandlerMultiBuf = buf
		t.errHandlerMultiTypes = types
		t.errHandlerJoin = handlerCleanup
		t.errHandlerRealJoin = joinBlock
		// 多返回值处理块不使用单值结果槽。
		t.errHandlerResult = ""
		declCap := t.beginDeclCapture()
		if be, ok := expr.Handler.(*parser.BlockExpr); ok && be.Block != nil {
			for _, st := range be.Block.Stmts {
				if errorBlock.Terminator != nil {
					break
				}
				t.translateStmt(fn, errorBlock, st)
				if t.switchMergeBlock != nil {
					errorBlock = t.switchMergeBlock
					t.switchMergeBlock = nil
				}
				if t.forExitBlock != nil {
					errorBlock = t.forExitBlock
					t.forExitBlock = nil
				}
			}
		} else if expr.Handler != nil {
			t.translateExpr(fn, errorBlock, expr.Handler)
		}
		handlerLocals = t.endDeclCapture(declCap)
		t.errHandlerMultiBuf = savedBuf
		t.errHandlerMultiTypes = savedTypes
		t.errHandlerJoin = savedJoin
		t.errHandlerRealJoin = savedRealJoin
		t.errHandlerResult = savedResult
	} else {
		// 传播形态：错误索引交给当前函数（或 main 的未处理错误路径）。
		t.emitErrorReturn(fn, errorBlock, errVal)
	}

	if handlerCleanup != nil {
		if len(handlerLocals) > 0 {
			handlerCleanup.AddInst(t.newScopeEnd("error_handler_exit", handlerLocals, 0))
		}
		if errorBlock.Terminator == nil {
			errorBlock.SetTerminator(&nir.BranchInst{Target: handlerCleanup})
		} else if b, ok := errorBlock.Terminator.(*nir.BranchInst); !ok ||
			(b.Target != handlerCleanup && b.Target != joinBlock) {
			// 处理块以函数级返回结束：error 引用与局部变量仍需释放。
			if len(handlerLocals) > 0 {
				errorBlock.AddInst(t.newScopeEnd("error_handler_exit", handlerLocals, 0))
			}
			t.emitReleaseVar(errorBlock, handlerErrVar)
		}
	} else if errorBlock.Terminator == nil {
		errorBlock.SetTerminator(&nir.BranchInst{Target: joinBlock})
	}
	if continueBlock.Terminator == nil {
		continueBlock.SetTerminator(&nir.BranchInst{Target: joinBlock})
	}
	t.switchMergeBlock = joinBlock
	return &nir.ConstInt{Val: 0}
}

// unwrapCallWrappers 剥掉 `!`（挂起标记）与 `!>`（错误处理）包装，取出调用。
// `f()! !>` 会解析成 ErrorHandler(Suspend(call))（D295），两者可以嵌套。
func unwrapCallWrappers(e parser.Expr) parser.Expr {
	for {
		if se, ok := e.(*parser.SuspendExpr); ok {
			e = se.Value
			continue
		}
		if eh, ok := e.(*parser.ErrorHandlerExpr); ok {
			e = eh.Expr
			continue
		}
		break
	}
	return e
}

// capturedVarsHaveWide 判断捕获类型里是否含 128 位（跨字槽）类型（D378）。
func capturedVarsHaveWide(capTypes []string) bool {
	for _, ct := range capTypes {
		if nir.IsWideSlot(ct) {
			return true
		}
	}
	return false
}

// emitClosureSlotRead 从闭包对象第 idx 个槽读取值（D378 宽槽闭包）。
//
// 宽槽闭包把每个捕获槽统一按 16 字节（i128 位模式）存放：8 字节值
// 零扩展后存入低 8 字节、高 8 字节为 0；读取时 load i128 再截断回
// 声明类型。这样所有槽同宽、索引即偏移倍数，无需按类型分派步长。
func (t *Translator) emitClosureSlotRead(block *nir.BasicBlock, obj nir.Value, idx int, typ string, slotBytes int64) nir.Value {
	if slotBytes == 8 {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ArrGetInst{Result: vr, Arr: obj,
			Index: &nir.ConstInt{Val: int64(idx)}, ElemType: typ, RawArr: true, BoundsProven: true})
		return vr
	}
	addr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ElemAddrInst{Result: addr, Base: obj,
		Offset: int64(idx) * slotBytes})
	wide := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.LoadInst{Result: wide, Typ: "i128", Ptr: addr})
	if nir.IsWideSlot(typ) {
		return wide
	}
	// 8 字节值：截断低 64 位，再按声明类型还原（指针/窄整数/浮点位模式）
	lo := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.TruncInst{Result: lo, Val: wide, To: "i64"})
	return t.coerceFromI64(block, lo, typ)
}

// emitClosureSlotWrite 把值写入闭包对象第 idx 个槽（D378 宽槽闭包，统一 16 字节槽）。
func (t *Translator) emitClosureSlotWrite(block *nir.BasicBlock, obj nir.Value, idx int, val nir.Value, typ string, slotBytes int64) {
	if slotBytes == 8 {
		block.AddInst(&nir.ArrSetInst{Arr: obj, Index: &nir.ConstInt{Val: int64(idx)},
			Val: val, ElemType: typ, RawArr: true, BoundsProven: true})
		return
	}
	addr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ElemAddrInst{Result: addr, Base: obj,
		Offset: int64(idx) * slotBytes})
	wide := val
	if !nir.IsWideSlot(typ) {
		// 8 字节值零扩展进 i128 低半
		wide = t.coerceToI128(block, val, typ)
	}
	block.AddInst(&nir.StoreInst{Val: wide, Ptr: addr, Typ: "i128"})
}

// coerceFromI64 把 i64 位模式还原成声明类型（指针 inttoptr / 窄整数 trunc / 浮点 bitcast）。
func (t *Translator) coerceFromI64(block *nir.BasicBlock, val nir.Value, typ string) nir.Value {
	switch {
	case nirTypeIsPointer(typ):
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.IntToPtrInst{Result: vr, IntVal: val, Typ: typ})
		return vr
	case typ == "f64":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: val, From: "i64", To: "f64"})
		return vr
	case typ == "f32":
		i32 := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: i32, Val: val, To: "i32"})
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: i32, From: "i32", To: "f32"})
		return vr
	case typ == "i1" || typ == "bool":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: vr, Val: val, To: "i1"})
		return vr
	case typ == "i8" || typ == "i16" || typ == "i32" ||
		typ == "u8" || typ == "u16" || typ == "u32":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: vr, Val: val, To: typ})
		return vr
	}
	return val
}

// coerceToI128 把 8 字节值零/符号扩展进 i128 低半（写入宽槽闭包用）。
func (t *Translator) coerceToI128(block *nir.BasicBlock, val nir.Value, typ string) nir.Value {
	toI64 := val
	switch {
	case nirTypeIsPointer(typ):
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.PtrToIntInst{Result: vr, Ptr: val, Typ: "i64"})
		toI64 = vr
	case typ == "f64":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: val, From: "f64", To: "i64"})
		toI64 = vr
	case typ == "f32":
		i32 := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: i32, Val: val, From: "f32", To: "i32"})
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ZExtInst{Result: vr, Val: i32, To: "i64"})
		toI64 = vr
	case typ == "i1" || typ == "bool":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ZExtInst{Result: vr, Val: val, To: "i64"})
		toI64 = vr
	}
	wide := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ZExtInst{Result: wide, Val: toI64, To: "i128"})
	return wide
}
