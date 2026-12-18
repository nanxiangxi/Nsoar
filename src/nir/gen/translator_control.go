package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// translateCond 翻译条件表达式，支持 &&/|| 短路求值（右操作数按需执行）
// 返回 (条件计算完成所在块, i1 条件值)；调用方必须以返回块设置终结指令
// （直接 translateExpr 的 &&/|| 是立即求值：`j >= 0 && arr[j] > x` 在 j<0 时
// 仍会求值右操作数触发越界）。仅处理条件位置的 &&/|| 链；其他形态走普通翻译。
//
// 出口处清空 switchMergeBlock：条件值所在合流块**已经通过返回值显式交给
// 调用方**，标记若残留会让 `if`/`for` 体第一条语句把插入点拉回条件合流块
// （实测 `if !(a && b) { x = x + 1 }` 会把语句体发射到 cond.end 之前，
// 生成 "Instruction does not dominate all uses!" 的非法 IR）。
func (t *Translator) translateCond(fn *nir.Function, block *nir.BasicBlock, cond parser.Expr) (*nir.BasicBlock, nir.Value) {
	// 入口清空残留标记：调用方（if/for/unsafe/块）可能刚刚因为**上一条**语句
	// 设置了 switchMergeBlock 而尚未消费（如 `unsafe { if c { ... } ; for ... }`
	// 中 if 留下的 if.merge）。若不先清，translateCondInner 的非短路路径会把
	// 这个**外部的**合流块当成自己的合流块返回，条件指令与终结分支就被发到
	// 错误块（实测生成 `icmp` 引用后定义值 + 循环块里出现 ret 的非法 IR，D215）。
	saved := t.switchMergeBlock
	t.switchMergeBlock = nil
	end, val := t.translateCondInner(fn, block, cond)
	// 只清掉本次条件翻译产生的标记；外部残留交由调用方自己消费。
	_ = saved
	t.switchMergeBlock = nil
	return end, val
}

func (t *Translator) translateCondInner(fn *nir.Function, block *nir.BasicBlock, cond parser.Expr) (*nir.BasicBlock, nir.Value) {
	c, ok := cond.(*parser.InfixExpr)
	if !ok || (c.Operator != "&&" && c.Operator != "||") {
		v := t.translateExpr(fn, block, cond)
		// 子表达式（如 `(a && b) == true` 里的短路链）可能把后续代码
		// 引到合流块；条件终结指令必须发在合流块上。
		return t.consumeMergeBlock(block), v
	}

	// 结果槽（NIR 无 phi；codegen 将 Alloca 提升到入口块）
	resID := t.builder.NewVR()
	res := &nir.VirtualRegister{ID: resID}
	block.AddInst(&nir.AllocaInst{Result: res, Typ: "i1"})

	// 左操作数（自身可为 &&/|| 链 → 递归）
	leftEnd, lval := t.translateCond(fn, block, c.Left)

	rhsBlock := fn.NewBlock("cond.rhs")
	skipBlock := fn.NewBlock("cond.skip")
	endBlock := fn.NewBlock("cond.end")

	switch c.Operator {
	case "&&":
		// 左假 → 短路为 false；左真 → 求右
		leftEnd.SetTerminator(&nir.CondBranchInst{Cond: lval, ThenBlock: rhsBlock, ElseBlock: skipBlock})
		skipBlock.AddInst(&nir.StoreInst{Val: &nir.ConstBool{Val: false}, Ptr: res})
		skipBlock.SetTerminator(&nir.BranchInst{Target: endBlock})
	case "||":
		// 左真 → 短路为 true；左假 → 求右
		leftEnd.SetTerminator(&nir.CondBranchInst{Cond: lval, ThenBlock: skipBlock, ElseBlock: rhsBlock})
		skipBlock.AddInst(&nir.StoreInst{Val: &nir.ConstBool{Val: true}, Ptr: res})
		skipBlock.SetTerminator(&nir.BranchInst{Target: endBlock})
	}

	rhsEnd, rval := t.translateCond(fn, rhsBlock, c.Right)
	rhsEnd.AddInst(&nir.StoreInst{Val: rval, Ptr: res})
	rhsEnd.SetTerminator(&nir.BranchInst{Target: endBlock})

	loadID := t.builder.NewVR()
	load := &nir.VirtualRegister{ID: loadID}
	endBlock.AddInst(&nir.LoadInst{Result: load, Typ: "i1", Ptr: res})
	return endBlock, load
}

// consumeMergeBlock 若子表达式翻译产生了合流块（短路 &&/||、if/switch 表达式），
// 把后续指令接到合流块。返回当前应继续发射指令的块。
//
// 这里**不**清空 switchMergeBlock：值本身定义在合流块中，调用方（可能隔着
// 多层嵌套调用）必须也知道「当前块已前移」。清空会让外层把后续指令写回
// 已终结的旧块（曾导致 `fmt.Println(false && ...)` 生成前向引用非法 IR）。
// 真正的生命周期终点由语句级循环消费后清空。
func (t *Translator) consumeMergeBlock(block *nir.BasicBlock) *nir.BasicBlock {
	if t.switchMergeBlock == nil {
		return block
	}
	return t.switchMergeBlock
}

// translateIf 翻译 if 语句
func (t *Translator) translateIf(fn *nir.Function, block *nir.BasicBlock, stmt *parser.IfStmt) {
	condEnd, cond := t.translateCond(fn, block, stmt.Condition)

	thenBlock := fn.NewBlock("if.then")
	// thenEntry 永远指向**分支入口块**。thenBlock 在体内遇到内层 for/switch 时
	// 会被改写为它们的出口块（用于后续指令落点），但 arena push 必须插在
	// 入口块首——否则分配发生在 push 之前，pop 回滚不到，循环体内每轮泄漏
	// （实测 scopemem：n=50000 峰值 104MB 且线性增长）。
	thenEntry := thenBlock
	elseBlock := fn.NewBlock("if.else")
	mergeBlock := fn.NewBlock("if.merge")

	// 条件分支（condEnd 可能因短路求值而不同于 block）
	condEnd.SetTerminator(&nir.CondBranchInst{
		Cond:      cond,
		ThenBlock: thenBlock,
		ElseBlock: elseBlock,
	})

	// then 分支（独立词法作用域）
	t.pushLexScope()
	for _, s := range stmt.Consequence.Stmts {
		t.translateStmt(fn, thenBlock, s)
		if t.switchMergeBlock != nil {
			thenBlock = t.switchMergeBlock
			t.switchMergeBlock = nil
		}
		if t.forExitBlock != nil {
			thenBlock = t.forExitBlock
			t.forExitBlock = nil
		}
		if thenBlock.Terminator != nil {
			break
		}
	}
	// if 层 push 决策定型（SADA：arena 分量判定，回填提前退出点）——pop 之前
	thenPushed := t.topScopeArenaNeeded()
	thenRegion := t.topScopeRegionID()
	t.closeScopePush(thenPushed)
	thenNames := t.popLexScope(fn, thenBlock)
	t.emitScopeBeginHead(thenEntry, "if", thenPushed, thenRegion)
	if thenBlock.Terminator == nil {
		if len(thenNames) > 0 || thenPushed {
			// 正常路径：与 push 同条件恒 1:1（Pops=0 时只展开 drop，不回滚）
			thenPops := 0
			if thenPushed {
				thenPops = 1
			}
			se := t.newScopeEnd("if_exit", thenNames, thenPops)
			// 值位置 if（translateIfExpr 压了 ifResultStack）：分支里 `y>` 产出的
			// 容器字面量落在**本分支自己的 arena 段**里，直接 region.release 会
			// 把结果槽指向的数组体回收 → 外层拿到悬垂句柄（实测 pick(true) 得 0）。
			// 与 try_scope 的块值同一规则（S4）：退出只做 drops，随后
			// region.transfer 把尾段移交给外层作用域统一回收。
			if t.ifExprArena() {
				se.NoRelease = true
			}
			thenBlock.AddInst(se)
			if t.ifExprArena() {
				t.emitRegionTransferAfter(se, thenBlock)
			}
		}
		thenBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
	}

	// else 分支
	if stmt.Alternative != nil {
		if blk, isBlock := stmt.Alternative.(*parser.BlockStmt); isBlock {
			// else 块：独立词法作用域。同 then 分支：elseEntry 固定指向分支
			// 入口块，push 必须插在那里（elseBlock 会被内层 for/switch 改写）。
			elseEntry := elseBlock
			t.pushLexScope()
			for _, s := range blk.Stmts {
				t.translateStmt(fn, elseBlock, s)
				if t.switchMergeBlock != nil {
					elseBlock = t.switchMergeBlock
					t.switchMergeBlock = nil
				}
				if t.forExitBlock != nil {
					elseBlock = t.forExitBlock
					t.forExitBlock = nil
				}
				if elseBlock.Terminator != nil {
					break
				}
			}
			elsePushed := t.topScopeArenaNeeded()
			elseRegion := t.topScopeRegionID()
			t.closeScopePush(elsePushed)
			elseNames := t.popLexScope(fn, elseBlock)
			t.emitScopeBeginHead(elseEntry, "else", elsePushed, elseRegion)
			if elseBlock.Terminator == nil && (len(elseNames) > 0 || elsePushed) {
				elsePops := 0
				if elsePushed {
					elsePops = 1
				}
				se := t.newScopeEnd("if_exit", elseNames, elsePops)
				if t.ifExprArena() {
					se.NoRelease = true
				}
				elseBlock.AddInst(se)
				if t.ifExprArena() {
					t.emitRegionTransferAfter(se, elseBlock)
				}
			}
		} else {
			// else-if：内部 translateIf 自带作用域处理
			t.translateStmt(fn, elseBlock, stmt.Alternative)
			if t.switchMergeBlock != nil {
				// else-if 的合流接到内层 merge（其终结会跳到外层 merge）
				if elseBlock.Terminator != nil {
					elseBlock = t.switchMergeBlock
				}
				t.switchMergeBlock = nil
			}
		}
	}
	if elseBlock.Terminator == nil {
		elseBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
	}

	// 标记 mergeBlock 为后续代码的插入点
	t.switchMergeBlock = mergeBlock
}

// translateIfExpr 翻译 if 表达式：
// 声明隐藏结果槽 → 翻译 if 分支（分支内 y> 写入槽）→ 在合流块读取槽并返回。
// 调用方（translateVal）负责把后续指令接到 t.switchMergeBlock。
func (t *Translator) translateIfExpr(fn *nir.Function, block *nir.BasicBlock, stmt *parser.IfStmt) nir.Value {
	typ := t.inferIfExprValueType(stmt)
	name := fmt.Sprintf("__if_result_%d", t.builder.NewVR())

	var init nir.Value
	switch {
	case isFloatNirType(typ):
		init = &nir.ConstFloat{Val: 0}
	case typ == "i1":
		init = &nir.ConstBool{Val: false}
	case nirTypeIsPointer(typ):
		init = nil // string / 结构体 / 容器：nil 零值
	default:
		init = &nir.ConstInt{Val: 0}
	}
	block.AddInst(&nir.ValDeclInst{Name: name, Typ: typ, Init: init, IsMut: true})

	t.ifResultStack = append(t.ifResultStack, ifResultCtx{Name: name, Typ: typ})
	t.translateIf(fn, block, stmt)
	t.ifResultStack = t.ifResultStack[:len(t.ifResultStack)-1]

	// 读取点必须在合流块（各分支都已结束）
	merge := t.switchMergeBlock
	if merge == nil {
		merge = block
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	merge.AddInst(&nir.ValRefInst{Result: vr, Name: name, Typ: typ})
	return vr
}

// ifExprArena 当前是否在**值位置 if**（ifResultStack 非空）且结果类型是
// arena 容器（数组 / Map）——此时分支退出不能 region.release（会把 `y>`
// 产出的容器体一起回收），要用 region.transfer 把尾段移交外层。
func (t *Translator) ifExprArena() bool {
	if len(t.ifResultStack) == 0 {
		return false
	}
	typ := t.ifResultStack[len(t.ifResultStack)-1].Typ
	return isArrayNIRType(typ) || strings.HasPrefix(typ, "map") ||
		strings.HasPrefix(typ, "[]") || strings.HasPrefix(typ, "map[")
}

// emitRegionTransferAfter 在已发射的 ScopeEndInst 之后补 region.transfer：
// 把本层的 arena 尾段（含刚 yield 出去的容器字面量）移交给外层作用域。
// 与 try_scope 的块值移交同一规则（S4）；mark 槽取 se.MarkSlots 里解析出的
// 标记变量（newScopeEnd 已按 lastPoppedMarkSlot 填好）。
func (t *Translator) emitRegionTransferAfter(se *nir.ScopeEndInst, block *nir.BasicBlock) {
	slot := ""
	if len(se.MarkSlots) > 0 {
		slot = se.MarkSlots[len(se.MarkSlots)-1]
	}
	if slot == "" {
		if t.lastPoppedMarkSlot == "" {
			return
		}
		slot = t.lastPoppedMarkSlot
	}
	m := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ValRefInst{Result: m, Name: slot, Typ: "i64"})
	block.AddInst(&nir.CallInst{Func: "nsoar_region_transfer",
		Args: []nir.Value{m}, RetType: "void"})
	t.stampLastCall(block)
}

// inferIfExprValueType 推断 if 表达式的结果类型：优先用语义层回填的统一类型
//（分支内声明的局部变量在翻译阶段已不可见，按 AST 重新推断只能得到空）。
// 缺失时退回扫描第一个分支的 y>（与 match 的 inferMatchExprValueType 同一口径）。
func (t *Translator) inferIfExprValueType(stmt *parser.IfStmt) string {
	if stmt.ValueType != nil {
		return t.nirTypeOfCore(stmt.ValueType)
	}
	if typ := t.yieldTypeInBlock(stmt.Consequence); typ != "" {
		return typ
	}
	switch alt := stmt.Alternative.(type) {
	case *parser.IfStmt:
		return t.inferIfExprValueType(alt)
	case *parser.BlockStmt:
		if typ := t.yieldTypeInBlock(alt); typ != "" {
			return typ
		}
	}
	return "i64"
}

// inferScopeValueType try_scope 的块值类型：`y>` 优先，其次最后一条
// 表达式语句（并发规范 §2.6）。没有块值时返回 ""。
func (t *Translator) inferScopeValueType(body *parser.BlockStmt) string {
	if typ := t.yieldTypeInBlock(body); typ != "" {
		return typ
	}
	if body != nil && len(body.Stmts) > 0 {
		if es, ok := body.Stmts[len(body.Stmts)-1].(*parser.ExprStmt); ok {
			if _, isYield := es.Expr.(*parser.YieldExpr); !isYield {
				if typ := t.inferTypeFromExprWithContext(es.Expr); typ != "" && typ != "void" {
					return typ
				}
			}
		}
	}
	return ""
}

// yieldTypeInBlock 查找块中第一个顶层 y> 的值类型
func (t *Translator) yieldTypeInBlock(block *parser.BlockStmt) string {
	if block == nil {
		return ""
	}
	for _, s := range block.Stmts {
		es, ok := s.(*parser.ExprStmt)
		if !ok {
			continue
		}
		if y, ok := es.Expr.(*parser.YieldExpr); ok {
			return t.inferTypeFromExprWithContext(y.Value)
		}
	}
	return ""
}

// translateSwitchExpr 翻译 switch 表达式：
// 声明隐藏结果槽 → 翻译 switch（case/default 中的 y> 写入槽）→ 合流块读取。
// 调用方（translateVal/translateReturn）负责消费 t.switchMergeBlock。
func (t *Translator) translateSwitchExpr(fn *nir.Function, block *nir.BasicBlock, stmt *parser.SwitchStmt) nir.Value {
	typ := t.inferSwitchExprValueType(stmt)
	name := fmt.Sprintf("__switch_result_%d", t.builder.NewVR())

	var init nir.Value
	switch {
	case isFloatNirType(typ):
		init = &nir.ConstFloat{Val: 0}
	case typ == "i1":
		init = &nir.ConstBool{Val: false}
	case nirTypeIsPointer(typ):
		init = nil
	default:
		init = &nir.ConstInt{Val: 0}
	}
	block.AddInst(&nir.ValDeclInst{Name: name, Typ: typ, Init: init, IsMut: true})

	t.ifResultStack = append(t.ifResultStack, ifResultCtx{Name: name, Typ: typ})
	t.translateSwitch(fn, block, stmt)
	t.ifResultStack = t.ifResultStack[:len(t.ifResultStack)-1]

	merge := t.switchMergeBlock
	if merge == nil {
		merge = block
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	merge.AddInst(&nir.ValRefInst{Result: vr, Name: name, Typ: typ})
	return vr
}

// inferSwitchExprValueType switch 表达式类型：第一个 case/default 中 y> 的值类型
func (t *Translator) inferSwitchExprValueType(stmt *parser.SwitchStmt) string {
	for _, c := range stmt.Cases {
		if typ := t.yieldTypeInBlock(c.Body); typ != "" {
			return typ
		}
	}
	if typ := t.yieldTypeInBlock(stmt.Default); typ != "" {
		return typ
	}
	return "i64"
}

// translateFor 翻译 for 循环
func (t *Translator) translateFor(fn *nir.Function, block *nir.BasicBlock, stmt *parser.ForStmt) {
	// for-in 形式：for item in items { ... }
	if stmt.IterVar != nil && stmt.IterExpr != nil {
		t.translateForIn(fn, block, stmt)
		return
	}

	// 标准三段式 for
	t.loopNest++
	defer func() { t.loopNest-- }()
	// Init
	if stmt.Init != nil {
		t.translateStmt(fn, block, stmt.Init)
	}

	condBlock := fn.NewBlock("for.cond")
	bodyBlock := fn.NewBlock("for.body")
	updateBlock := fn.NewBlock("for.update")
	exitBlock := fn.NewBlock("for.exit")

	// 压入循环上下文栈
	t.loopExitStack = append(t.loopExitStack, exitBlock)
	t.breakFloorStack = append(t.breakFloorStack, -1)           // 循环体作用域建立后回填
	t.breakDeferFloorStack = append(t.breakDeferFloorStack, -1) // 同上：defer 作用域下界
	t.loopCondStack = append(t.loopCondStack, condBlock)
	// continue 必须执行 update（直接跳 cond 会跳过 update → 死循环）
	t.loopContinueStack = append(t.loopContinueStack, updateBlock)

	block.SetTerminator(&nir.BranchInst{Target: condBlock})

	// 热循环回边公平性：任务可达函数中的**纯 CPU** 循环每轮经过运行时
	// safepoint（协作取消 + 抢占让出）。含 `!` 挂起点的循环本来就会让出，
	// 不再插入；主线热点函数也不插入，保持零开销。
	if t.emitSafepoint && t.loopNest == 1 && !blockContainsSuspend(stmt.Body) {
		condBlock.AddInst(&nir.CallInst{Func: "nsoar_safepoint", RetType: "void"})
		t.stampLastCall(condBlock)
	}

	// Condition
	if stmt.Condition != nil {
		condEnd, cond := t.translateCond(fn, condBlock, stmt.Condition)
		condEnd.SetTerminator(&nir.CondBranchInst{
			Cond:      cond,
			ThenBlock: bodyBlock,
			ElseBlock: exitBlock,
		})
	} else {
		condBlock.SetTerminator(&nir.BranchInst{Target: bodyBlock})
	}

	// Body（跟踪当前块，处理 if/switch 等控制流；独立词法作用域）
	t.pushLexScope()
	t.loopBodyVarsStack = append(t.loopBodyVarsStack, nil) // break/continue 读取
	// break/continue 注册下界 = 本循环体层在 declScopes 中的索引
	t.loopBodyFloorStack = append(t.loopBodyFloorStack, len(t.declScopes)-1)
	t.breakFloorStack[len(t.breakFloorStack)-1] = len(t.declScopes) - 1
	t.breakDeferFloorStack[len(t.breakDeferFloorStack)-1] = len(t.deferStack) - 1 // 循环体层（含）
	currentBodyBlock := bodyBlock
	for _, s := range stmt.Body.Stmts {
		t.translateStmt(fn, currentBodyBlock, s)
		// 如果 switch/if 设置了 merge block，后续语句使用它
		if t.switchMergeBlock != nil {
			currentBodyBlock = t.switchMergeBlock
			t.switchMergeBlock = nil
		}
		// 嵌套 for 的后续语句接到其退出块（否则孤儿/前置错位）
		if t.forExitBlock != nil {
			currentBodyBlock = t.forExitBlock
			t.forExitBlock = nil
		}
		// r>/break 之后是死代码
		if currentBodyBlock.Terminator != nil {
			break
		}
	}
	// 循环体层 push 决策定型（SADA + 回填体内 break/continue 的 Pops）——pop 之前
	loopPushed := t.topScopeArenaNeeded()
	loopRegion := t.topScopeRegionID()
	t.closeScopePush(loopPushed)
	bodyNames := t.popLexScope(fn, currentBodyBlock)
	t.emitScopeBeginHead(bodyBlock, "loop", loopPushed, loopRegion)
	t.loopBodyVarsStack = t.loopBodyVarsStack[:len(t.loopBodyVarsStack)-1]    // 弹出
	t.loopBodyFloorStack = t.loopBodyFloorStack[:len(t.loopBodyFloorStack)-1] // 弹出

	// 循环体作用域结束：每轮迭代释放体内声明的堆变量。
	// 正常路径：嵌套 if/case 的 mark 已各自闭合，只剩循环体自身的 mark → 恒 1。
	// 注意：update 是 for 头的一部分，位于循环体作用域之外——体内变量在
	// update 执行前释放（与 C 系语言的作用域一致）。
	if len(bodyNames) > 0 || loopPushed {
		if currentBodyBlock.Terminator == nil {
			loopPops := 0
			if loopPushed {
				loopPops = 1
			}
			currentBodyBlock.AddInst(t.newScopeEnd("loop_exit", bodyNames, loopPops))
		}
	}

	// 正常路径进入 update 块；continue 也跳到这里（所以 continue 必执行 update）
	if currentBodyBlock.Terminator == nil {
		currentBodyBlock.SetTerminator(&nir.BranchInst{Target: updateBlock})
	}

	// Update（独立块：正常路径与 continue 共用）
	if stmt.Update != nil {
		t.translateStmt(fn, updateBlock, stmt.Update)
		if t.switchMergeBlock != nil {
			updateBlock = t.switchMergeBlock
			t.switchMergeBlock = nil
		}
		if t.forExitBlock != nil {
			updateBlock = t.forExitBlock
			t.forExitBlock = nil
		}
	}
	if updateBlock.Terminator == nil {
		updateBlock.SetTerminator(&nir.BranchInst{Target: condBlock})
	}

	// 弹出循环上下文栈
	t.loopExitStack = t.loopExitStack[:len(t.loopExitStack)-1]
	if len(t.breakFloorStack) > 0 {
		t.breakFloorStack = t.breakFloorStack[:len(t.breakFloorStack)-1]
	}
	if len(t.breakDeferFloorStack) > 0 {
		t.breakDeferFloorStack = t.breakDeferFloorStack[:len(t.breakDeferFloorStack)-1]
	}
	t.loopCondStack = t.loopCondStack[:len(t.loopCondStack)-1]
	t.loopContinueStack = t.loopContinueStack[:len(t.loopContinueStack)-1]

	// 标记 exitBlock 为后续代码的插入点
	t.forExitBlock = exitBlock
}

// translateForIn 翻译 for-in 循环
// for item in items { body }
// 等价于：
// val __arr = items
// val __len = arr.len(__arr)
// val mut __idx = 0
//
//	for __idx < __len {
//	    val item = arr.get(__arr, __idx)
//	    body
//	    __idx = __idx + 1
//	}
func (t *Translator) translateForIn(fn *nir.Function, block *nir.BasicBlock, stmt *parser.ForStmt) {
	// 循环独占资源释放帧：正常退出/break 走 exitBlock；return 由
	// setFnReturn 逐层补发（见 loopReturnDrops）。
	frameDepth := len(t.loopReturnDrops)
	t.loopReturnDrops = append(t.loopReturnDrops, nil)
	defer func() { t.loopReturnDrops = t.loopReturnDrops[:frameDepth] }()
	t.loopNest++
	defer func() { t.loopNest-- }()
	// 创建索引变量（使用唯一名避免冲突）
	idxVarName := fmt.Sprintf("__idx_%d", t.builder.NewVR())
	block.AddInst(&nir.ValDeclInst{
		Name:  idxVarName,
		Typ:   "i64",
		Init:  &nir.ConstInt{Val: 0},
		IsMut: true,
	})

	// 创建循环块
	condBlock := fn.NewBlock("for.cond")
	bodyBlock := fn.NewBlock("for.body")
	incBlock := fn.NewBlock("for.inc")
	exitBlock := fn.NewBlock("for.exit")

	// 压入循环上下文栈
	t.loopExitStack = append(t.loopExitStack, exitBlock)
	t.breakFloorStack = append(t.breakFloorStack, -1)           // 循环体作用域建立后回填
	t.breakDeferFloorStack = append(t.breakDeferFloorStack, -1) // 同上：defer 作用域下界
	t.loopCondStack = append(t.loopCondStack, condBlock)
	// continue 必须执行索引递增（直接跳 cond 会死循环）
	t.loopContinueStack = append(t.loopContinueStack, incBlock)

	// 迭代源与长度只在进入循环前求值一次（此前放在 condBlock：
	// Map 每轮重新取 keys → 迭代中 del 会改变长度/跳过元素，且快照数组每轮泄漏）
	iterVal := t.translateExpr(fn, block, stmt.IterExpr)

	// 判断是数组还是 Map，获取长度和迭代集合。
	// 用表达式类型推断而非只看标识符：for k in makeMap() / obj.mapField 也正确。
	iterType := t.inferTypeFromExprWithContext(stmt.IterExpr)
	// 注意必须按“类型开头”判定：`[]map[...]`/`[N]map[...]` 是**数组**，
	// 旧代码用 strings.Contains(iterType,"map") 会把它们误判成 Map 迭代，
	// 生成 MapKeys/MapLen 对数组句柄操作 → 运行时“arena 分配失败”。
	isMap := isMapTypeName(iterType)
	// 字符串遍历（D312）：长度走 StrLenInst，元素走 strlib.ByteAt（返回字节值）。
	isStr := !isMap && iterType == "string"

	// 线性核心：遍历期间宿主体会被破坏性改写 → 对迭代集合做快照
	// （值语义：循环看到迭代开始时的内容；宿主后续修改不影响本轮视图）。
	iterSnapshot := false
	if !isMap && !isStr {
		if m := t.markers.Get(stmt.GetID()); m != nil && m.IterSnapshot {
			iterVal = t.cloneCrossBoundary(block, iterType, iterVal)
			iterSnapshot = true
		}
	}
	// 迭代源是否由循环独占（临时新建值）：字面量 / 调用结果 / 全局读取的克隆。
	// 退出块释放（见下方）。字符串是 ARC 字面量，不在此列。
	iterOwned := false
	if iterType != "string" {
		if isFreshContainerLitExpr(stmt.IterExpr) || t.isFreshStructExpr(stmt.IterExpr) {
			iterOwned = true
		} else if t.exprHasGlobalRoot(stmt.IterExpr) && !isReadOnlyScalarType(iterType) {
			iterOwned = true
		}
	}

	lenVRID := t.builder.NewVR()
	lenVR := &nir.VirtualRegister{ID: lenVRID}

	// Map 需要先获取 keys 快照（拥有每个键的一份引用）
	var iterCollection nir.Value
	var mapValsSnap nir.Value
	if isMap {
		mapKeyT, mapValT := splitMapNIRType(iterType)
		keysVRID := t.builder.NewVR()
		keysVR := &nir.VirtualRegister{ID: keysVRID}
		block.AddInst(&nir.MapKeysInst{Result: keysVR, Map: iterVal, ValType: mapValT, KeyType: mapKeyT})
		block.AddInst(&nir.ArrLenInst{Result: lenVR, Arr: keysVR})
		iterCollection = keysVR
		// 遍历期间宿主体会被破坏性改写（m.del/m.set）：键快照还不够，
		// 值也必须快照——否则本轮 MapGet 可能读到刚被删除/替换的值（悬垂）。
		if m := t.markers.Get(stmt.GetID()); m != nil && m.IterSnapshot && stmt.IndexVar != nil {
			valsVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
			// 深克隆每个值：宿主删除/覆盖键后，原值会被释放，
			// 快照必须拥有独立副本。
			valSz := nir.SlotBytes(mapValT)
			elemSz := nir.ElemBytes(mapValT)
			if sz, ok := t.valueStructSize(mapValT); ok {
				valSz, elemSz = sz, sz
			}
			block.AddInst(&nir.CallInst{
				Result:  valsVR,
				Func:    "nsoar_map_values_desc_h",
				Args:    []nir.Value{iterVal, t.descArg(mapValT), &nir.ConstCString{Val: ""}, &nir.ConstInt{Val: valSz}, &nir.ConstInt{Val: elemSz}},
				RetType: "i64",
			})
			mapValsSnap = valsVR
		}
	} else if isStr {
		// 字符串没有数组头：长度用 nsoar_string_len，元素用 nsoar_string_byte_at
		block.AddInst(&nir.StrLenInst{Result: lenVR, Str: iterVal})
		iterCollection = iterVal
	} else {
		block.AddInst(&nir.ArrLenInst{Result: lenVR, Arr: iterVal})
		iterCollection = iterVal
	}

	// 循环独占资源的退出释放：必须在翻译循环体**之前**登记——循环体内的
	// `r>` 提前返回由 setFnReturn 读取当前帧补发，登记晚了就漏（实测
	// http.hasHeaderCI 的 map.keys 快照）。
	// Map 迭代的 keys 快照数组拥有每个键的一份引用：
	// 正常结束与 break 都经过 exitBlock → 在此释放。
	if isMap {
		// keys 快照元素描述按**键类型**：string 键需 release、整数键是值、
		// 128 位键占两字（§8 D2 结构化描述，不再拼 "as"/"ai"/"aw" 串）。
		keyType, valType := splitMapNIRType(iterType)
		var elemDT *core.DropType
		switch {
		case keyType == "":
			elemDT = &core.DropType{Kind: core.DescString, FragID: -1}
		case nir.IsWideSlot(keyType):
			elemDT = &core.DropType{Kind: core.DescWide, FragID: -1}
		default:
			elemDT = t.nirDropTypeIn(keyType, true, nil)
		}
		t.addLoopExitDrop(exitBlock, func(b *nir.BasicBlock) {
			b.AddInst(&nir.CallInst{
				// MAL 句柄编码：keys 快照是数组句柄 i64 → drop 走 _h 版。
				Func: "nsoar_drop_desc_h",
				Args: []nir.Value{iterCollection,
					&nir.ConstDesc{Type: &core.DropType{Kind: core.DescArray, FragID: -1, Elem: elemDT}},
					&nir.ConstCString{Val: ""}},
				RetType: "void",
			})
		})
		// 值快照（遍历期间被破坏性改写时物化）：同样归循环独占，退出释放。
		// 漏掉会让每次 `for k, v in m { m.del(k) }` 泄漏一整份数组与克隆值
		// （map/61 实测，S7-1 抓到）。
		if mapValsSnap != nil {
			t.addLoopExitDrop(exitBlock, func(b *nir.BasicBlock) {
				b.AddInst(&nir.CallInst{
					Func: "nsoar_drop_desc_h",
					Args: []nir.Value{mapValsSnap,
						&nir.ConstDesc{Type: &core.DropType{Kind: core.DescArray, FragID: -1,
							Elem: t.nirDropTypeIn(valType, true, nil)}},
						&nir.ConstCString{Val: ""}},
					RetType: "void",
				})
			})
		}
	}
	if iterSnapshot {
		// for-in 数组快照（线性核心的宿主改写隔离）：循环退出时释放。
		t.addLoopExitDrop(exitBlock, func(b *nir.BasicBlock) {
			b.AddInst(&nir.CallInst{
				Func:    "nsoar_drop_desc_h",
				Args:    []nir.Value{iterVal, &nir.ConstDesc{Type: t.nirTypeToDropType(iterType)}, &nir.ConstCString{Val: ""}},
				RetType: "void",
			})
		})
	}
	// 迭代源是**新建/临时拥有型值**（字面量、调用结果、显式 clone、全局读取的
	// 克隆）时，循环是它的唯一消费者：退出块释放。否则每个
	// `for x in [1,2]` / `for x in makeList()` 都泄漏一份数组（S7-R4 实测）。
	// 标识符/字段/下标是宿主视图，所有权在宿主，不能在这里释放。
	// 快照克隆已由上一条释放，避免重复释放。
	if iterOwned && !iterSnapshot {
		t.addLoopExitDrop(exitBlock, func(b *nir.BasicBlock) {
			b.AddInst(&nir.CallInst{
				Func:    "nsoar_drop_desc_h",
				Args:    []nir.Value{iterVal, &nir.ConstDesc{Type: t.nirTypeToDropType(iterType)}, &nir.ConstCString{Val: ""}},
				RetType: "void",
			})
		})
	}

	// 跳转到条件块（条件块每轮只做 idx < len 判断与元素读取）
	block.SetTerminator(&nir.BranchInst{Target: condBlock})

	// 热循环回边公平性（同标准 for：仅任务可达函数中的纯 CPU 循环）
	if t.emitSafepoint && t.loopNest == 1 && !blockContainsSuspend(stmt.Body) {
		condBlock.AddInst(&nir.CallInst{Func: "nsoar_safepoint", RetType: "void"})
		t.stampLastCall(condBlock)
	}

	idxRefVRID := t.builder.NewVR()
	idxRefVR := &nir.VirtualRegister{ID: idxRefVRID}
	condBlock.AddInst(&nir.ValRefInst{Result: idxRefVR, Name: idxVarName, Typ: "i64"})

	cmpVRID := t.builder.NewVR()
	cmpVR := &nir.VirtualRegister{ID: cmpVRID}
	condBlock.AddInst(&nir.ICmpInst{Result: cmpVR, Cond: "slt", LHS: idxRefVR, RHS: lenVR, Typ: "i64"})

	condBlock.SetTerminator(&nir.CondBranchInst{
		Cond:      cmpVR,
		ThenBlock: bodyBlock,
		ElseBlock: exitBlock,
	})

	// 声明循环变量：
	//   数组：单变量 = 元素；双变量 = (下标 i64, 元素)
	//   Map ：单变量 = 键  ；双变量 = (键, 值)（for.md §5）
	//
	// 迭代变量用内部槽名，但 varAliases 仍以源名登记。**必须记录并恢复
	// 外层同名绑定**：否则循环结束后 `varAliases["k"]` 仍指向迭代槽，
	// 之后 `val k := ...` 的读取会解析到该槽（实测打印外层循环最后一键；
	// 语义层已为内层声明改名，但翻译器这里用源名查别名，绕过了改名）。
	type iterSaved struct {
		id       string
		alias    string
		hadAlias bool
		typ      string
		hadTyp   bool
	}
	var iterSaves []iterSaved
	bindIterVar := func(id *parser.Identifier, val nir.Value, typ string) {
		name := fmt.Sprintf("__%s_%d", id.Value, t.builder.NewVR())
		bodyBlock.AddInst(&nir.ValDeclInst{Name: name, Typ: typ, Init: val, IsMut: false})
		oldAlias, hadAlias := t.varAliases[id.Value]
		oldType, hadType := t.varTypes[id.Value]
		iterSaves = append(iterSaves, iterSaved{id.Value, oldAlias, hadAlias, oldType, hadType})
		t.varAliases[id.Value] = name
		t.varTypes[id.Value] = typ
	}

	if isMap {
		// keys 快照中的当前键（键类型由 Map 键类型决定，D350 泛型键）
		mapKeyT, mapValT0 := splitMapNIRType(iterType)
		keyElemType := mapKeyT
		if keyElemType == "" {
			keyElemType = "i64"
		}
		keyVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
		bodyBlock.AddInst(&nir.ArrGetInst{Result: keyVR, Arr: iterCollection, Index: idxRefVR, ElemType: keyElemType})

		if stmt.IndexVar != nil {
			// 双变量：第一个是键
			bindIterVar(stmt.IndexVar, keyVR, keyElemType)
			// 第二个是值：按 key 从 Map 取值
			valType := mapValT0
			if valType == "" {
				valType = "i64"
			}
			valVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
			if mapValsSnap != nil {
				// 快照数组与键快照按下标一一对应（同一遍历顺序），
				// 循环条件已保证 idx < len(keys) == len(values)。
				bodyBlock.AddInst(&nir.ArrGetInst{Result: valVR, Arr: mapValsSnap, Index: idxRefVR, ElemType: valType, BoundsProven: true})
			} else {
				// 值类型交给 MapGetInst：降级阶段按静态类型转换（整数 ptrtoint、
				// 浮点 bitcast、其余原样）。这里不能再转一次——那会生成
				// `ptrtoint i64 ... to i64` 非法 IR。
				bodyBlock.AddInst(&nir.MapGetInst{Result: valVR, Map: iterVal, Key: keyVR, KeyType: mapKeyT, ValType: valType})
			}
			bindIterVar(stmt.IterVar, valVR, valType)
		} else {
			// 单变量：键
			bindIterVar(stmt.IterVar, keyVR, keyElemType)
		}
	} else if isStr {
		// 字符串：单变量 = 字节值；双变量 = (下标, 字节值)
		byteVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
		bodyBlock.AddInst(&nir.CallInst{Result: byteVR, Func: "nsoar_string_byte_at",
			Args: []nir.Value{iterCollection, idxRefVR}, RetType: "i64"})
		if stmt.IndexVar != nil {
			bindIterVar(stmt.IndexVar, idxRefVR, "i64")
		}
		bindIterVar(stmt.IterVar, byteVR, "i64")
	} else {
		elemType := "i64"
		if elem := arrayElemNIRType(iterType); elem != "" {
			elemType = elem
		} else if strings.Contains(iterType, "string") {
			elemType = "string"
		}
		elemVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
		bodyBlock.AddInst(&nir.ArrGetInst{Result: elemVR, Arr: iterCollection, Index: idxRefVR, ElemType: elemType})
		bindIterVar(stmt.IterVar, elemVR, elemType)
		if stmt.IndexVar != nil {
			bindIterVar(stmt.IndexVar, idxRefVR, "i64")
		}
	}

	// 翻译循环体（跟踪当前块，处理 if/switch 等控制流；独立词法作用域）
	t.pushLexScope()
	t.loopBodyVarsStack = append(t.loopBodyVarsStack, nil) // break/continue 读取
	t.loopBodyFloorStack = append(t.loopBodyFloorStack, len(t.declScopes)-1)
	t.breakFloorStack[len(t.breakFloorStack)-1] = len(t.declScopes) - 1
	t.breakDeferFloorStack[len(t.breakDeferFloorStack)-1] = len(t.deferStack) - 1 // 循环体层（含）
	currentBodyBlock := bodyBlock
	for _, s := range stmt.Body.Stmts {
		t.translateStmt(fn, currentBodyBlock, s)
		// 如果 switch/if 设置了 merge block，后续语句使用它
		if t.switchMergeBlock != nil {
			currentBodyBlock = t.switchMergeBlock
			t.switchMergeBlock = nil
		}
		// 嵌套 for 的后续语句接到其退出块（否则孤儿/前置错位）
		if t.forExitBlock != nil {
			currentBodyBlock = t.forExitBlock
			t.forExitBlock = nil
		}
		// r>/break 之后是死代码
		if currentBodyBlock.Terminator != nil {
			break
		}
	}
	forinPushed := t.topScopeArenaNeeded()
	forinRegion := t.topScopeRegionID()
	t.closeScopePush(forinPushed)
	bodyNames := t.popLexScope(fn, currentBodyBlock)
	t.emitScopeBeginHead(bodyBlock, "forin", forinPushed, forinRegion)
	t.loopBodyVarsStack = t.loopBodyVarsStack[:len(t.loopBodyVarsStack)-1]    // 弹出
	t.loopBodyFloorStack = t.loopBodyFloorStack[:len(t.loopBodyFloorStack)-1] // 弹出
	// 迭代变量的源名绑定只在本循环体内有效，恢复外层同名变量。
	for i := len(iterSaves) - 1; i >= 0; i-- {
		s := iterSaves[i]
		if s.hadAlias {
			t.varAliases[s.id] = s.alias
		} else {
			delete(t.varAliases, s.id)
		}
		if s.hadTyp {
			t.varTypes[s.id] = s.typ
		} else {
			delete(t.varTypes, s.id)
		}
	}

	// 循环体作用域结束：每轮迭代释放体内声明的堆变量（正常路径恒 1 pop）
	if len(bodyNames) > 0 || forinPushed {
		if currentBodyBlock.Terminator == nil {
			forinPops := 0
			if forinPushed {
				forinPops = 1
			}
			currentBodyBlock.AddInst(t.newScopeEnd("loop_exit", bodyNames, forinPops))
		}
	}

	// 正常路径进入自增块；continue 也跳到这里（所以 continue 必执行递增）
	if currentBodyBlock.Terminator == nil {
		currentBodyBlock.SetTerminator(&nir.BranchInst{Target: incBlock})
	}

	// 更新索引：idx = idx + 1（独立块：正常路径与 continue 共用）
	idxRefVRID2 := t.builder.NewVR()
	idxRefVR2 := &nir.VirtualRegister{ID: idxRefVRID2}
	incBlock.AddInst(&nir.ValRefInst{Result: idxRefVR2, Name: idxVarName, Typ: "i64"})

	newIdxVRID := t.builder.NewVR()
	newIdxVR := &nir.VirtualRegister{ID: newIdxVRID}
	incBlock.AddInst(&nir.AddInst{Result: newIdxVR, LHS: idxRefVR2, RHS: &nir.ConstInt{Val: 1}, Typ: "i64"})
	incBlock.AddInst(&nir.WriteInst{Name: idxVarName, Val: newIdxVR})

	// 跳回条件块
	if incBlock.Terminator == nil {
		incBlock.SetTerminator(&nir.BranchInst{Target: condBlock})
	}

	// 弹出循环上下文栈
	t.loopExitStack = t.loopExitStack[:len(t.loopExitStack)-1]
	if len(t.breakFloorStack) > 0 {
		t.breakFloorStack = t.breakFloorStack[:len(t.breakFloorStack)-1]
	}
	if len(t.breakDeferFloorStack) > 0 {
		t.breakDeferFloorStack = t.breakDeferFloorStack[:len(t.breakDeferFloorStack)-1]
	}
	t.loopCondStack = t.loopCondStack[:len(t.loopCondStack)-1]
	// 与三段式 for 一致：continue 目标随循环退出一起弹出。漏弹会让
	// 内层 for-in 之后的 continue（仍在外层循环体内）错误跳回**内层**
	// 的递增块（实测 NIR 生成 `continue → 内层 for.inc`，MAL §9.5
	// 尾段 mark 栈在汇合点不一致而拒绝编译）。
	if len(t.loopContinueStack) > 0 {
		t.loopContinueStack = t.loopContinueStack[:len(t.loopContinueStack)-1]
	}

	// 标记 exitBlock 为后续代码的插入点
	t.forExitBlock = exitBlock
}

// addLoopExitDrop 发射「循环退出释放」并登记到当前循环帧：正常退出/break
// 走 exitBlock；循环体内 return 提前退出由 setFnReturn 逐层补发。
func (t *Translator) addLoopExitDrop(exitBlock *nir.BasicBlock, emit func(*nir.BasicBlock)) {
	if exitBlock != nil {
		emit(exitBlock)
	}
	if n := len(t.loopReturnDrops); n > 0 {
		t.loopReturnDrops[n-1] = append(t.loopReturnDrops[n-1], emit)
	}
}

// translateBreak 翻译 break 语句
func (t *Translator) translateBreak(fn *nir.Function, block *nir.BasicBlock) {
	if len(t.loopExitStack) == 0 {
		return // break 在循环/switch 外，忽略
	}
	// break 目标是最近的可跳出结构（循环或 switch 共用栈）。
	// 释放从该结构体内层到下界之间声明的所有变量；
	// Pops 延迟回填：注册到 [结构体层..栈顶] 各层，每层 push 定型时 +1。
	top := len(t.loopExitStack) - 1
	floor := 0
	if top < len(t.breakFloorStack) && t.breakFloorStack[top] >= 0 {
		floor = t.breakFloorStack[top]
	}
	// 离开这些块：先执行其 defer（最内层先），再 drop 变量。
	if top < len(t.breakDeferFloorStack) && t.breakDeferFloorStack[top] >= 0 {
		t.emitDefersDownTo(fn, block, t.breakDeferFloorStack[top])
	}
	bodyVars := t.unionDeclNamesFrom(floor)
	se := &nir.ScopeEndInst{Label: "loop_break", Vars: bodyVars}
	block.AddInst(se)
	t.registerEarlyExit(se, floor)
	block.SetTerminator(&nir.BranchInst{Target: t.loopExitStack[top]})
}

// translateContinue 翻译 continue 语句
func (t *Translator) translateContinue(fn *nir.Function, block *nir.BasicBlock) {
	if len(t.loopCondStack) == 0 {
		return // continue 在循环外，忽略
	}
	// 同 break：Pops 延迟回填
	var bodyVars []string
	if len(t.loopBodyVarsStack) > 0 {
		bodyVars = t.loopBodyVarsStack[len(t.loopBodyVarsStack)-1]
	}
	se := &nir.ScopeEndInst{Label: "loop_cont", Vars: bodyVars}
	// continue 离开循环体（含本轮内层块）：先执行 defer，再 drop。
	if len(t.loopBodyFloorStack) > 0 {
		t.emitDefersDownTo(fn, block, t.loopBodyFloorStack[len(t.loopBodyFloorStack)-1])
	}
	block.AddInst(se)
	if len(t.loopBodyFloorStack) > 0 {
		t.registerEarlyExit(se, t.loopBodyFloorStack[len(t.loopBodyFloorStack)-1])
	}
	// continue 目标：三段式 → update 块，for-in → 索引递增块。
	// 直接跳条件块会跳过 update/递增（曾导致三段式 continue 死循环）。
	target := t.loopCondStack[len(t.loopCondStack)-1]
	if len(t.loopContinueStack) > 0 {
		target = t.loopContinueStack[len(t.loopContinueStack)-1]
	}
	block.SetTerminator(&nir.BranchInst{Target: target})
}

// translateDefer 翻译 defer 语句
// defer expr — 离开当前词法块时自动执行 expr（LIFO 顺序，块作用域）
func (t *Translator) translateDefer(fn *nir.Function, block *nir.BasicBlock, stmt *parser.DeferStmt) {
	if len(t.deferStack) == 0 {
		return // 在函数外，忽略
	}
	top := len(t.deferStack) - 1
	// 非调用表达式：保持旧行为（退出时求值；语言层面少见）
	call, ok := stmt.Expr.(*parser.CallExpr)
	if !ok {
		t.deferStack[top] = append(t.deferStack[top], stmt.Expr)
		t.deferDescStack[top] = append(t.deferDescStack[top], nil)
		return
	}

	// 实参/方法接收者在 defer 语句处求值并存入隐藏变量（与 Go 语义一致）：
	// 函数退出时局部变量可能已被 ScopeEnd drop，晚求值会读到悬垂值。
	synth := *call
	args := make([]parser.Expr, len(call.Args))
	for i, arg := range call.Args {
		v := t.translateExpr(fn, block, arg)
		typ := t.inferTypeFromExprWithContext(arg)
		// 字符串别名：retain —— defer 到退出时源变量可能已释放
		if typ == "string" && !t.isStringFreshExpr(arg) {
			t.emitRetain(block, v)
		}
		hidden := fmt.Sprintf("__defer_arg_%d", t.builder.NewVR())
		block.AddInst(&nir.ValDeclInst{Name: hidden, Typ: typ, Init: v, IsMut: false})
		t.varTypes[hidden] = typ
		// 字符串实参在 defer 处被 retain/转移（拥有一个引用）；defer 调用
		// 发射之后由 releaseDeferHiddenArgs 释放。不能靠作用域 drop：隐藏
		// 变量没有语义 marker，注入器不会为它生成释放（实测每个 defer 字符串
		// 实参泄漏一份）。
		args[i] = &parser.Identifier{Value: hidden}
	}
	synth.Args = args

	// 方法接收者（obj.method()）提前求值；包限定调用/类型静态方法不求值
	if infix, ok := call.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if leftID, isID := infix.Left.(*parser.Identifier); !isID || t.varTypes[leftID.Value] != "" {
			recv := t.translateExpr(fn, block, infix.Left)
			recvType := t.inferTypeFromExprWithContext(infix.Left)
			if recvType == "string" && !t.isStringFreshExpr(infix.Left) {
				t.emitRetain(block, recv)
			}
			hidden := fmt.Sprintf("__defer_recv_%d", t.builder.NewVR())
			block.AddInst(&nir.ValDeclInst{Name: hidden, Typ: recvType, Init: recv, IsMut: false})
			t.varTypes[hidden] = recvType
			synth.Func = &parser.InfixExpr{
				Left:     &parser.Identifier{Value: hidden},
				Operator: ".",
				Right:    infix.Right,
			}
		}
	}

	t.deferStack[top] = append(t.deferStack[top], &synth)
	t.deferDescStack[top] = append(t.deferDescStack[top], t.deferDescriptorOf(&synth))
}

// emitBlockDefers 发射**当前块**的 defer 调用（LIFO），用于块正常结束。
func (t *Translator) emitBlockDefers(fn *nir.Function, block *nir.BasicBlock) {
	if block == nil || block.Terminator != nil {
		return
	}
	t.emitDefersDownTo(fn, block, len(t.deferStack)-1)
}

// emitAllDefers 发射所有打开的 defer 作用域（最内层先执行），
// 用于 return / 错误退出等「离开整个函数」的路径。
func (t *Translator) emitAllDefers(fn *nir.Function, block *nir.BasicBlock) {
	t.emitDefersDownTo(fn, block, 0)
}

// emitDefersDownTo 从栈顶向下到 lowest（含）逐层执行 LIFO。
// 语义：离开这些块时，最内层块最后声明的 defer 最先执行。
func (t *Translator) emitDefersDownTo(fn *nir.Function, block *nir.BasicBlock, lowest int) {
	if block == nil || block.Terminator != nil {
		return
	}
	if lowest < 0 {
		lowest = 0
	}
	for i := len(t.deferStack) - 1; i >= lowest; i-- {
		defs := t.deferStack[i]
		for j := len(defs) - 1; j >= 0; j-- {
			t.translateExpr(fn, block, defs[j])
			t.releaseDeferHiddenArgs(block, defs[j])
		}
	}
}

// releaseDeferHiddenArgs defer 调用的隐藏字符串实参/接收者在 defer 调用
// 发射之后释放（它们在 defer 语句处取得一份独立引用；隐藏变量没有语义
// marker，注入器不会生成 drop）。
func (t *Translator) releaseDeferHiddenArgs(block *nir.BasicBlock, expr parser.Expr) {
	call, ok := expr.(*parser.CallExpr)
	if !ok || block == nil {
		return
	}
	releaseName := func(name, typ string) {
		if typ != "string" || !strings.HasPrefix(name, "__defer_arg_") &&
			!strings.HasPrefix(name, "__defer_recv_") {
			return
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ValRefInst{Result: vr, Name: name, Typ: typ})
		t.emitRelease(block, vr)
	}
	for _, a := range call.Args {
		if id, ok := a.(*parser.Identifier); ok {
			releaseName(id.Value, t.varTypes[id.Value])
		}
	}
	if inf, ok := call.Func.(*parser.InfixExpr); ok && inf.Operator == "." {
		if id, ok := inf.Left.(*parser.Identifier); ok {
			releaseName(id.Value, t.varTypes[id.Value])
		}
	}
}

// translateSwitch 翻译 switch 语句
func (t *Translator) translateSwitch(fn *nir.Function, block *nir.BasicBlock, stmt *parser.SwitchStmt) {
	// 创建合并块（所有分支汇合点）
	mergeBlock := fn.NewBlock("switch.merge")

	// 翻译 switch 表达式
	var subjectVal nir.Value
	subjectType := ""
	if stmt.Subject != nil {
		subjectVal = t.translateExpr(fn, block, stmt.Subject)
		subjectType = t.inferTypeFromExprWithContext(stmt.Subject)
	}

	// break 目标：switch 本身可被 break（最近的可跳出结构）
	t.loopExitStack = append(t.loopExitStack, mergeBlock)
	t.breakFloorStack = append(t.breakFloorStack, len(t.declScopes)-1)
	// switch 的 case 作用域在其后 push：break 只执行这些（不含 switch 外层）
	t.breakDeferFloorStack = append(t.breakDeferFloorStack, len(t.deferStack))

	// 为每个 case 创建基本块
	caseBlocks := make([]*nir.BasicBlock, len(stmt.Cases))
	for i := range stmt.Cases {
		caseBlocks[i] = fn.NewBlock(fmt.Sprintf("switch.case.%d", i))
	}

	// 创建 default 块（如果有）
	var defaultBlock *nir.BasicBlock
	if stmt.Default != nil {
		defaultBlock = fn.NewBlock("switch.default")
	} else {
		defaultBlock = mergeBlock
	}

	// 在入口块中生成条件分支链：逐个 case 比较（支持 case a, b: 多值），
	// 匹配则跳转到对应 case 块。字符串/浮点 subject 使用对应比较指令。
	currentBlock := block
	for i, caseClause := range stmt.Cases {
		var matched nir.Value
		for _, valExpr := range caseClause.Values {
			caseVal := t.translateExpr(fn, currentBlock, valExpr)
			var eq nir.Value
			if stmt.Subject == nil {
				// 条件匹配：case 表达式本身就是布尔条件（不再做值比较）
				eq = caseVal
			} else {
				// case 常量按 subject 类型转换后再比较（int8/i32/float 等）
				if subjectType != "" {
					caseType := t.inferTypeFromExprWithContext(valExpr)
					caseVal = t.coerceNumeric(currentBlock, caseVal, caseType, subjectType)
				}
				eq = t.emitSwitchEq(currentBlock, subjectVal, caseVal, subjectType)
			}
			if matched == nil {
				matched = eq
			} else {
				orID := t.builder.NewVR()
				orVR := &nir.VirtualRegister{ID: orID}
				currentBlock.AddInst(&nir.OrInst{Result: orVR, LHS: matched, RHS: eq})
				matched = orVR
			}
		}
		if matched == nil {
			matched = &nir.ConstBool{Val: false}
		}

		// 确定下一个比较块（如果还有更多 case）或 default 块
		var nextBlock *nir.BasicBlock
		if i+1 < len(stmt.Cases) {
			nextBlock = fn.NewBlock(fmt.Sprintf("switch.cmp.%d", i+1))
		} else {
			nextBlock = defaultBlock
		}

		// 生成条件分支：匹配 → case 块，不匹配 → 下一个比较块或 default
		currentBlock.SetTerminator(&nir.CondBranchInst{
			Cond:      matched,
			ThenBlock: caseBlocks[i],
			ElseBlock: nextBlock,
		})

		currentBlock = nextBlock
	}

	// 没有 case 时条件链为空：直接进入 default（或合并块）
	if len(stmt.Cases) == 0 && currentBlock.Terminator == nil {
		currentBlock.SetTerminator(&nir.BranchInst{Target: defaultBlock})
	}

	// 翻译每个 case 分支体（独立词法作用域）
	for i, caseClause := range stmt.Cases {
		caseBlock := caseBlocks[i]
		t.pushLexScope()
		for _, s := range caseClause.Body.Stmts {
			t.translateStmt(fn, caseBlock, s)
			// 嵌套 switch/for 的后续语句接到其汇合/退出块
			if t.switchMergeBlock != nil {
				caseBlock = t.switchMergeBlock
				t.switchMergeBlock = nil
			}
			if t.forExitBlock != nil {
				caseBlock = t.forExitBlock
				t.forExitBlock = nil
			}
			// break/continue/return 之后同分支的语句不可达（否则会落在
			// 已终结的块里继续执行——break 形同虚设）
			if caseBlock.Terminator != nil {
				break
			}
		}
		casePushed := t.topScopeArenaNeeded()
		caseRegion := t.topScopeRegionID()
		t.closeScopePush(casePushed)
		caseNames := t.popLexScope(fn, caseBlock)
		t.emitScopeBeginHead(caseBlock, "case", casePushed, caseRegion)
		// case 分支默认跳转到合并块（除非已有终结指令）
		if caseBlock.Terminator == nil {
			if len(caseNames) > 0 || casePushed {
				casePops := 0
				if casePushed {
					casePops = 1
				}
				caseBlock.AddInst(t.newScopeEnd("switch_exit", caseNames, casePops))
			}
			caseBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
	}

	// 翻译 default 分支（独立词法作用域）
	if stmt.Default != nil && defaultBlock != mergeBlock {
		t.pushLexScope()
		for _, s := range stmt.Default.Stmts {
			t.translateStmt(fn, defaultBlock, s)
			if t.switchMergeBlock != nil {
				defaultBlock = t.switchMergeBlock
				t.switchMergeBlock = nil
			}
			if t.forExitBlock != nil {
				defaultBlock = t.forExitBlock
				t.forExitBlock = nil
			}
			if defaultBlock.Terminator != nil {
				break
			}
		}
		defaultPushed := t.topScopeArenaNeeded()
		defaultRegion := t.topScopeRegionID()
		t.closeScopePush(defaultPushed)
		defaultNames := t.popLexScope(fn, defaultBlock)
		t.emitScopeBeginHead(defaultBlock, "default", defaultPushed, defaultRegion)
		if defaultBlock.Terminator == nil {
			if len(defaultNames) > 0 || defaultPushed {
				defaultPops := 0
				if defaultPushed {
					defaultPops = 1
				}
				defaultBlock.AddInst(t.newScopeEnd("switch_exit", defaultNames, defaultPops))
			}
			defaultBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
	}

	// 设置入口块的终结指令（如果没有的话），跳转到第一个比较块
	if block.Terminator == nil {
		if len(stmt.Cases) > 0 {
			block.SetTerminator(&nir.BranchInst{Target: caseBlocks[0]})
		} else {
			block.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
	}

	// 弹出 switch 的 break 目标
	t.loopExitStack = t.loopExitStack[:len(t.loopExitStack)-1]
	if len(t.breakFloorStack) > 0 {
		t.breakFloorStack = t.breakFloorStack[:len(t.breakFloorStack)-1]
	}
	if len(t.breakDeferFloorStack) > 0 {
		t.breakDeferFloorStack = t.breakDeferFloorStack[:len(t.breakDeferFloorStack)-1]
	}

	// 将 mergeBlock 设置为后续代码的插入点
	// 这样 switch 之后的代码会在所有 case 执行完毕后才执行
	t.switchMergeBlock = mergeBlock
}

// deferDescriptorOf 把（实参已求值并存进隐藏变量的）defer 调用转成
// CancelDefer 描述，供取消路径重放（D255）。
//
// 只处理能确定目标的形态：包限定调用 pkg.Fn(...)、本包标识符调用 Fn(...)、
// 方法调用 obj.M(...)（此时 synth.Func 已被改写成隐藏接收者形式）。
// 无法确定的（局部变量里的函数值等）返回 nil —— 取消路径不执行它，
// 维持「安全泄漏」的既有语义。
func (t *Translator) deferDescriptorOf(synth *parser.CallExpr) *nir.CancelDefer {
	name, ok := t.deferCalleeName(synth.Func)
	if !ok {
		return nil
	}
	cd := &nir.CancelDefer{Func: name, RetType: "void"}
	for _, a := range synth.Args {
		id, isID := a.(*parser.Identifier)
		if !isID {
			return nil // 实参没有被提前求值成槽位，放弃
		}
		cd.Args = append(cd.Args, id.Value)
		cd.ArgTypes = append(cd.ArgTypes, t.varTypes[id.Value])
	}
	return cd
}

// deferCalleeName 把 defer 的调用目标解析成 NIR 层可用的函数名。
func (t *Translator) deferCalleeName(f parser.Expr) (string, bool) {
	switch fnE := f.(type) {
	case *parser.Identifier:
		if t.varTypes[fnE.Value] != "" {
			return "", false // 局部变量（函数值），取消路径不执行
		}
		if t.currentPkg != "" {
			return t.currentPkg + "." + fnE.Value, true
		}
		return fnE.Value, true
	case *parser.InfixExpr:
		if fnE.Operator != "." {
			return "", false
		}
		if name, ok := dottedPureName(fnE); ok {
			return name, true
		}
		return "", false
	}
	return "", false
}
