package nirgen

import (
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// translateExpr 翻译表达式，返回结果值
func (t *Translator) translateExpr(fn *nir.Function, block *nir.BasicBlock, expr parser.Expr) nir.Value {
	if expr == nil {
		return nil
	}

	switch e := expr.(type) {
	case *parser.IntLit:
		if e.BigValue != "" {
			return &nir.ConstInt{BigVal: e.BigValue}
		}
		return &nir.ConstInt{Val: e.Value}
	case *parser.FloatLit:
		return &nir.ConstFloat{Val: e.Value}
	case *parser.StringLit:
		strID := t.module.AddString(e.Value)
		return &nir.ConstString{Val: e.Value, ID: strID}
	case *parser.BoolLit:
		return &nir.ConstBool{Val: e.Value}
	case *parser.NilLit:
		return &nir.ConstInt{Val: 0}
	case *parser.Identifier:
		// 局部变量优先；否则查当前包/文件可见的全局值（常量与变量都走存储）。
		if _, isLocal := t.varTypes[e.Value]; !isLocal {
			if gi := t.lookupGlobal(e.Value); gi != nil {
				// 数组/Map/结构体全局值读取一律深拷贝，避免局部 drop 全局本体。
				return t.loadGlobalValue(block, gi, t.noCloneGlobal == 0)
			}
			// 具名函数作为一等值：无捕获闭包对象（转发 thunk）。
			if t.isNamedFunctionValue(e.Value) {
				return t.emitNamedFunctionValue(fn, block, e.Value)
			}
		}
		// 生成 val_ref 指令
		vrID := t.builder.NewVR()
		vr := &nir.VirtualRegister{ID: vrID}
		// direct_load ABI：只读数组形参已拆成 (dp i8*, ln i64)。
		// 函数体内对它的引用直接读 `__dp` —— 值**就是**数据段指针，
		// 下游数组操作据此走 i8* 路径（与 RawArr 同构）。
		if dp, ok := t.directArrAlias[e.Value]; ok {
			block.AddInst(&nir.ValRefInst{Result: vr, Name: dp[0], Typ: "i8*"})
			// 标记为「已是数据段指针」：lower 看到 ValRef 的 Typ=="i8*"
			// 且名字以 __dp 结尾时，选 i8* 版运行时函数而非 _h 版。
			return vr
		}
		// 从类型追踪表查找变量类型和实际变量名
		vtyp := "i64"
		varName := e.Value
		if alias, ok := t.varAliases[e.Value]; ok {
			// 使用别名（如迭代变量的唯一名称）
			varName = alias
		}
		if vt, ok := t.varTypes[e.Value]; ok {
			// 如果 varTypes 中存储的是变量名（如 __error_123 或 captured_xxx），使用它
			// 否则，它是类型名（如 i16），使用原始变量名
			if strings.HasPrefix(vt, "__") && !strings.Contains(vt, ".") {
				varName = vt
				// 从 varActualTypes 获取实际类型
				if at, ok := t.varActualTypes[e.Value]; ok {
					vtyp = at
				}
			} else if strings.HasPrefix(vt, "captured_") {
				varName = vt
				vtyp = "i64"
			} else {
				vtyp = vt
			}
		}
		block.AddInst(&nir.ValRefInst{Result: vr, Name: varName, Typ: vtyp})
		return vr
	case *parser.InfixExpr:
		// 内建 Option 构造器的值形态（D303）：Option.None
		if ctor, ok := optionCtorName(e); ok && ctor == "None" {
			return t.translateOptionCtor(fn, block, nil, "None")
		}
		// 包限定具名函数 / 静态方法作为一等值：pkg.Func、Type.static
		if name, ok := dottedFunctionName(e); ok && t.isNamedFunctionValue(name) &&
			(t.isPackageFunctionValue(name) || t.isStaticMethodValueName(name)) {
			return t.emitNamedFunctionValue(fn, block, name)
		}
		// 实例方法值：绑定接收者 obj.method
		if obj, ok := t.emitBoundMethodValue(fn, block, e); ok {
			return obj
		}
		return t.translateInfix(fn, block, e)
	case *parser.PrefixExpr:
		return t.translatePrefix(fn, block, e)
	case *parser.CallExpr:
		return t.translateCall(fn, block, e)
	case *parser.ArrayLit:
		return t.translateArrayLit(fn, block, e)
	case *parser.MapLit:
		return t.translateMapLit(fn, block, e)
	case *parser.StructLit:
		return t.translateStructLit(fn, block, e)
	case *parser.IndexExpr:
		return t.translateIndexExpr(fn, block, e)
	case *parser.SliceExpr:
		return t.translateSliceExpr(fn, block, e)
	case *parser.CastExpr:
		return t.translateCast(fn, block, e)
	case *parser.AssignExpr:
		return t.translateAssignExpr(fn, block, e)
	case *parser.YieldExpr:
		val := t.translateExpr(fn, block, e.Value)
		// 嵌套 if/switch 表达式：值定义在合流块，写入外层结果槽前必须前移
		block = t.consumeMergeBlock(block)
		// if 表达式上下文中：y> 把值写入隐藏结果槽
		if n := len(t.ifResultStack); n > 0 {
			ctx := t.ifResultStack[n-1]
			// 非新建字符串（标识符/字段）→ 为结果槽 retain 一份；
			// 新建字符串所有权直接转移给结果槽。
			if ctx.Typ == "string" && !t.isStringFreshExpr(e.Value) {
				t.emitRetain(block, val)
			}
			// 函数值结果槽：别名 retain（新对象直接转移所有权给结果槽）
			if isFnNIRType(ctx.Typ) && !t.isFnFreshExpr(e.Value) {
				t.emitClosureRetain(block, val)
			}
			// 定长数组值语义：结果槽持有独立副本（源变量仍归块内作用域析构）
			if _, fixed := fixedArrayNIRLen(ctx.Typ); fixed && !t.isFreshFixedArrayExpr(e.Value) {
				val = t.cloneFixedArrayValue(block, val, ctx.Typ)
			}
			// 纯值结构体值语义：结果槽持有**堆副本**（源变量仍归块内作用域
			// 析构）。用堆而不是栈：绑定结果的变量按堆所有权释放本体
			// （ValueHeapBody），栈副本会被错误 free。
			if _, isStruct := t.structFields[ctx.Typ]; isStruct &&
				!t.isMoveStructNIR(ctx.Typ) && !t.isFreshStructExpr(e.Value) &&
				(t.structDropper == nil || t.structDropper(shortName(ctx.Typ)) == "") {
				if dt := t.cloneTypeFor(ctx.Typ); !descIsLazy(dt) {
					val = t.emitArenaClone(block, val, arenaDesc{Type: dt})
				}
			}
			block.AddInst(&nir.WriteInst{Name: ctx.Name, Val: val})
		}
		return val
	case *parser.IfStmt:
		// if 作为表达式（val 初始化等）：y> 写入隐藏结果槽
		return t.translateIfExpr(fn, block, e)
	case *parser.SwitchStmt:
		// switch 作为表达式：case/default 的 y> 写入隐藏结果槽
		return t.translateSwitchExpr(fn, block, e)
	case *parser.MatchStmt:
		// match 作为表达式：分支的 y> 写入隐藏结果槽
		return t.translateMatchExpr(fn, block, e)
	case *parser.SpawnExpr:
		return t.translateSpawn(fn, block, e)
	case *parser.SuspendExpr:
		// 挂起标记：值直通，但在被标记的调用指令上打精确标记
		// （nir/state pass 据此切分状态块；Fiber 后端不消费该标记）。
		before := len(block.Instrs)
		val := t.translateExpr(fn, block, e.Value)
		var last *nir.CallInst
		var target *nir.CallInst
		for i := before; i < len(block.Instrs); i++ {
			call, ok := block.Instrs[i].(*nir.CallInst)
			if !ok {
				continue
			}
			if vr, ok := val.(*nir.VirtualRegister); ok && call.Result == vr {
				call.Suspend = true
				// 记住它，但**不提前 return**：下面还要快照 defer（D255）。
				// 曾经这里直接 return，导致 CancelDefers 永远为空。
				target = call
				break
			}
			last = call
		}
		if target == nil && last != nil {
			last.Suspend = true
		}
		// 挂起点处快照当前有效的 defer（取消路径要执行它们，D255）。
		// 顺序：栈顶（最内层）先执行，与正常退出一致。
		if target == nil {
			target = last
		}
		if target != nil {
			var defs []nir.CancelDefer
			for si := len(t.deferDescStack) - 1; si >= 0; si-- {
				layer := t.deferDescStack[si]
				for j := len(layer) - 1; j >= 0; j-- {
					if layer[j] != nil {
						defs = append(defs, *layer[j])
					}
				}
			}
			if len(defs) > 0 {
				target.CancelDefers = defs
			}
		}
		return val
	case *parser.ScopeExpr:
		return t.translateScope(fn, block, e)
	case *parser.ErrorHandlerExpr:
		return t.translateErrorHandler(fn, block, e)
	case *parser.ErrorTagExpr:
		return t.translateErrorTag(fn, block, e)
	case *parser.BlockExpr:
		return t.translateBlockExpr(fn, block, e)
	case *parser.ClosureExpr:
		return t.translateClosure(fn, block, e)
	}

	return &nir.ConstInt{Val: 0}
}

// translateBlockExpr 翻译块表达式（!> { ... } 中的处理逻辑）
// 翻译块中的语句，返回最后一个表达式的值
// 注意：r> 语句在这里是返回值，不是函数返回
func (t *Translator) translateBlockExpr(fn *nir.Function, block *nir.BasicBlock, expr *parser.BlockExpr) nir.Value {
	if expr.Block == nil {
		return &nir.ConstInt{Val: 0}
	}

	// 翻译块中的所有语句
	var lastVal nir.Value
	for _, stmt := range expr.Block.Stmts {
		// 如果是 return 语句（r>），记录返回值但不生成 ReturnInst。
		// 裸 r> 在块表达式中只表示「没有块值」（如 handler 无回退值），
		// 不能按函数返回处理（否则会提前终止外层函数）。
		if retStmt, ok := stmt.(*parser.ReturnStmt); ok {
			if len(retStmt.Values) > 0 {
				lastVal = t.translateExpr(fn, block, retStmt.Values[0])
			}
			continue
		}
		// 对于表达式语句，直接翻译表达式并记录值。
		// void 调用（如 fmt.Println）没有值：不能把它的占位 VR 当块值，
		// 否则生成的 IR 会引用未定义值（`!> { 打印; }` 无 yield 时）。
		if exprStmt, ok := stmt.(*parser.ExprStmt); ok {
			v := t.translateExpr(fn, block, exprStmt.Expr)
			if t.inferTypeFromExprWithContext(exprStmt.Expr) != "void" {
				lastVal = v
			}
			continue
		}
		// 其他语句正常翻译
		t.translateStmt(fn, block, stmt)
	}

	// 如果没有返回值，返回 0
	if lastVal == nil {
		return &nir.ConstInt{Val: 0}
	}
	return lastVal
}

// translateErrorTag 翻译 Name::Tag 错误值表达式
// 返回错误值（目前作为整数索引处理）
func (t *Translator) translateErrorTag(fn *nir.Function, block *nir.BasicBlock, expr *parser.ErrorTagExpr) nir.Value {
	// 构建错误标签全名: GroupName.TagName
	fullName := expr.GroupName.Value + "." + expr.TagName.Value

	// 查找或分配错误索引
	idx, exists := t.errorTagIndex[fullName]
	if !exists {
		idx = t.nextErrorIndex
		t.errorTagIndex[fullName] = idx
		t.nextErrorIndex++
	}

	// 返回错误索引作为整数
	return &nir.ConstInt{Val: int64(idx)}
}

// translateClosure 翻译闭包/lambda 表达式
// 将闭包转换为独立的函数，返回函数指针
// 支持捕获外部变量（通过参数传递）
// translateScope 翻译 scope / try_scope（C2 切片：词法块 + 顺序执行；
// 自动等待/取消/错误聚合在 C3 接入运行时 scope 对象）。
func (t *Translator) translateScope(fn *nir.Function, block *nir.BasicBlock, expr *parser.ScopeExpr) nir.Value {
	entryBlock := block
	// scope 块是词法作用域：块内局部变量在块结束释放（与 if/for/switch 一致）。
	// 若 try_scope 产出容器字面量，本体可能来自本层 arena —— 此情形不 push，
	// 区域并入外层帧（漏放安全），避免块尾回滚把块值一并释放。
	t.pushLexScope()
	// 运行时结构化作用域：spawn 注册到当前 scope；scope 结束等待全部任务
	scopeID := t.builder.NewVR()
	scopeVR := &nir.VirtualRegister{ID: scopeID}
	beginFn := "nsoar_scope_begin"
	if expr.IsTry {
		beginFn = "nsoar_scope_begin_try"
	}
	block.AddInst(&nir.CallInst{Result: scopeVR, Func: beginFn,
		Args: []nir.Value{}, RetType: "i64"})

	// try_scope 是表达式：块值由 `y>` 或最后一条表达式语句产出
	// （并发规范 §2.6）。先建结果槽并压栈，y> 的翻译会写入该槽。
	slotName, slotTyp := "", ""
	hasYield := false
	if expr.IsTry {
		if expr.ValueType != "" {
			slotTyp = t.nirTypeOfSource(expr.ValueType)
		}
		if slotTyp == "" {
			slotTyp = t.inferScopeValueType(expr.Body)
		}
		hasYield = t.yieldTypeInBlock(expr.Body) != ""
		if slotTyp != "" {
			slotName = fmt.Sprintf("__try_scope_result_%d", t.builder.NewVR())
			var init nir.Value
			switch {
			case isFloatNirType(slotTyp):
				init = &nir.ConstFloat{Val: 0}
			case slotTyp == "i1":
				init = &nir.ConstBool{Val: false}
			case nirTypeIsPointer(slotTyp):
				init = nil
			default:
				init = &nir.ConstInt{Val: 0}
			}
			block.AddInst(&nir.ValDeclInst{Name: slotName, Typ: slotTyp, Init: init, IsMut: true})
			if slotTyp == "string" {
				// 结果槽的引用在表达式求值后移交给消费者；正常路径不在这里
				// 释放。块内提前 return（含错误路径）时消费者尚未取得它，
				// 由 setFnReturn 释放（此时 fnTryMoved 尚未置位）。
				t.fnTrySlots = append(t.fnTrySlots, slotName)
			}
			t.ifResultStack = append(t.ifResultStack, ifResultCtx{Name: slotName, Typ: slotTyp})
		}
	}

	// 产出容器的 try_scope（S4）：块值可能是本层 arena 中的字面量。
	// 不再用「禁止 push」把整帧并入外层——作用域照常 push，退出时用
	// region.transfer 把尾段移交给外层（只裁剪 mark，不回收内存），
	// 由外层作用域统一回收。纯值/字符串/结构体照常按块回收。
	arenaProducing := slotTyp != "" &&
		(isArrayNIRType(slotTyp) || strings.HasPrefix(slotTyp, "map"))
	bodyStart := len(block.Instrs)

	if expr.Body != nil {
		stmts := expr.Body.Stmts
		for i, stmt := range stmts {
			// 无 y> 时，最后一条表达式语句就是块值（规范 §2.6「最后表达式」）
			if slotTyp != "" && !hasYield && i == len(stmts)-1 {
				if es, ok := stmt.(*parser.ExprStmt); ok {
					if _, isYield := es.Expr.(*parser.YieldExpr); !isYield {
						val := t.translateExpr(fn, block, es.Expr)
						if slotTyp == "string" && !t.isStringFreshExpr(es.Expr) {
							t.emitRetain(block, val)
						}
						if isFnNIRType(slotTyp) && !t.isFnFreshExpr(es.Expr) {
							t.emitClosureRetain(block, val)
						}
						// 定长数组值语义：结果槽持有独立副本
						if _, fixed := fixedArrayNIRLen(slotTyp); fixed && !t.isFreshFixedArrayExpr(es.Expr) {
							val = t.cloneFixedArrayValue(block, val, slotTyp)
						}
						block.AddInst(&nir.WriteInst{Name: slotName, Val: val})
						continue
					}
				}
			}
			t.translateStmt(fn, block, stmt)
			if t.switchMergeBlock != nil {
				block = t.switchMergeBlock
				t.switchMergeBlock = nil
			}
			if t.forExitBlock != nil {
				block = t.forExitBlock
				t.forExitBlock = nil
			}
		}
	}
	// 块结束：释放块内局部变量并回滚本层 arena（SADA；与 if/for/switch 同规则）。
	// 先于运行时 scope 收尾发射，错误早返回路径由 setFnReturn 的 fn_exit 兜底。
	scopePushed := t.topScopeArenaNeeded()
	t.closeScopePush(scopePushed)
	scopeNames := t.popLexScope(fn, block)
	if len(scopeNames) > 0 || scopePushed {
		pops := 0
		if scopePushed {
			pops = 1
		}
		se := t.newScopeEnd("scope_exit", scopeNames, pops)
		if arenaProducing && scopePushed {
			// S4：块值（容器）在本层 arena 的尾段里 → 退出时移交外层。
			// drops 照常执行；region.release 抑制，marks 由 transfer 裁剪。
			se.NoRelease = true
			block.AddInst(se)
			if slot := t.lastPoppedMarkSlot; slot != "" {
				m := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.ValRefInst{Result: m, Name: slot, Typ: "i64"})
				block.AddInst(&nir.CallInst{Func: "nsoar_region_transfer",
					Args: []nir.Value{m}, RetType: "void"})
				t.stampLastCall(block)
			}
		} else {
			block.AddInst(se)
		}
	}
	if scopePushed && bodyStart <= len(entryBlock.Instrs) {
		// S3 阶段 2：marker 存进具名变量（状态机帧槽）；begin 插在 bodyStart，
		// 声明与 mark 必须先于体内指令。
		slot := t.lastPoppedMarkSlot
		begin := &nir.ScopeBeginInst{Label: "scope", MarkSlot: slot,
			RegionID: t.lastPoppedRegionID}
		instrs := entryBlock.Instrs
		prefix := make([]nir.Instruction, 0, 2)
		if slot != "" {
			prefix = append(prefix, &nir.ValDeclInst{Name: slot, Typ: "i64"})
		}
		prefix = append(prefix, begin)
		merged := make([]nir.Instruction, 0, len(instrs)+len(prefix))
		merged = append(merged, instrs[:bodyStart]...)
		merged = append(merged, prefix...)
		merged = append(merged, instrs[bodyStart:]...)
		entryBlock.Instrs = merged
	}

	if slotTyp != "" {
		t.ifResultStack = t.ifResultStack[:len(t.ifResultStack)-1]
	}

	if expr.IsTry {
		// try_scope：等待全部子任务（失败时兄弟任务已被取消），聚合首个错误。
		// 错误沿当前函数的 !E 传播（与普通 scope 一致），不占用块值；
		// 无错误类型 → 运行时明确 panic（禁止静默丢弃）。
		errID := t.builder.NewVR()
		errVR := &nir.VirtualRegister{ID: errID}
		block.AddInst(&nir.CallInst{Result: errVR, Func: "nsoar_scope_end_try",
			Args: []nir.Value{scopeVR}, RetType: "i64"})
		t.stampLastCall(block)
		// 运行时返回 long long，错误元组字段/全局索引是 u16 → 截断
		errTag := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: errTag, Val: errVR, To: "i16"})

		if fn.ErrorType != "" {
			contBlock := fn.NewBlock("try_scope_cont")
			errBlock := fn.NewBlock("try_scope_err")
			cmpID := t.builder.NewVR()
			cmpVR := &nir.VirtualRegister{ID: cmpID}
			block.AddInst(&nir.ICmpInst{Result: cmpVR, Cond: "ne", LHS: errTag,
				RHS: &nir.ConstInt{Val: 0}, Typ: "i16"})
			block.SetTerminator(&nir.CondBranchInst{Cond: cmpVR, ThenBlock: errBlock, ElseBlock: contBlock})

			t.emitErrorReturn(fn, errBlock, errTag)
			block = contBlock
		} else {
			// 无错误类型：非零标签即运行时错误（与 scope 相同的诊断路径）。
			// 同样必须 sext 到 i64：形参是 int（见下方普通 scope 分支的说明）。
			extID := t.builder.NewVR()
			extVR := &nir.VirtualRegister{ID: extID}
			block.AddInst(&nir.SExtInst{Result: extVR, Val: errTag, To: "i64"})
			block.AddInst(&nir.CallInst{Func: "nsoar_scope_panic_if_err",
				Args: []nir.Value{extVR}, RetType: "void"})
		}

		var result nir.Value = &nir.ConstInt{Val: 0}
		if slotTyp != "" {
			vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.ValRefInst{Result: vr, Name: slotName, Typ: slotTyp})
			result = vr
		}
		if block != entryBlock {
			// 表达式用法（translateVal）消费 switchMergeBlock，
			// 语句用法（函数体/块循环）消费 forExitBlock：两者都指向后续块，
			// 否则 val 初始化会在分支前的块里引用合流块中的值（支配性错误）。
			t.forExitBlock = block
			t.switchMergeBlock = block
		}
		if slotName != "" {
			// 结果引用已移交给表达式消费者：后续函数出口不再释放该槽。
			t.fnTryMoved[slotName] = true
		}
		return result
	}
	// 普通 scope：等待全部子任务，取首个未消费错误标签。
	// 错误沿当前函数的 !E 传播；无错误类型 → 运行时 panic（禁止静默丢弃）。
	errID := t.builder.NewVR()
	errVR := &nir.VirtualRegister{ID: errID}
	block.AddInst(&nir.CallInst{Result: errVR, Func: "nsoar_scope_end_err",
		Args: []nir.Value{scopeVR}, RetType: "i16"})
	t.stampLastCall(block)

	contBlock := fn.NewBlock("scope_cont")
	if fn.ErrorType != "" {
		errBlock := fn.NewBlock("scope_err")
		cmpID := t.builder.NewVR()
		cmpVR := &nir.VirtualRegister{ID: cmpID}
		block.AddInst(&nir.ICmpInst{Result: cmpVR, Cond: "ne", LHS: errVR,
			RHS: &nir.ConstInt{Val: 0}, Typ: "i16"})
		block.SetTerminator(&nir.CondBranchInst{Cond: cmpVR, ThenBlock: errBlock, ElseBlock: contBlock})

		// 错误块：按函数 ABI 提前返回（清理/defer/drop 由 setFnReturn 完成）
		t.emitErrorReturn(fn, errBlock, errVR)
	} else {
		// 窄整数实参 → i64 形参必须显式符号扩展。
		//
		// x86-64 SysV / Win64 ABI 对窄于 32 位的实参**不保证**寄存器高位：
		// 调用方可以只写低 16 位（实测 `movw %ax, %cx`），被调方读整个
		// 64 位寄存器就是垃圾。LLVM 在 IR 层不检查这个，所以必须在 IR 里
		// 显式 `sext i16 → i64`——否则没有错误时也会误判 `err != 0`。
		extID := t.builder.NewVR()
		extVR := &nir.VirtualRegister{ID: extID}
		block.AddInst(&nir.SExtInst{Result: extVR, Val: errVR, To: "i64"})
		block.AddInst(&nir.CallInst{Func: "nsoar_scope_panic_if_err",
			Args: []nir.Value{extVR}, RetType: "void"})
		block.SetTerminator(&nir.BranchInst{Target: contBlock})
	}
	// 续块交接：scope 体内的循环/分支会创建新的基本块。外层调用方持有的
	// block 仍是进入 scope 前的块，若不交接，scope 之后的语句会被发射到
	// 循环之前（顺序错乱：后续语句先执行，循环体在函数末尾才跑）。
	t.forExitBlock = contBlock
	return &nir.ConstInt{Val: 0}
}

// translateSpawn 翻译 spawn call_expr：
//  1. 在 spawn 点求值实参（所有权转移给任务）；
//  2. 合成零参数闭包 `fn() : T { r> callee(hidden_args...) }`；
//  3. 闭包对象交给运行时 nsoar_task_spawn，返回 Task 句柄。
func (t *Translator) translateSpawn(fn *nir.Function, block *nir.BasicBlock, expr *parser.SpawnExpr) nir.Value {
	call, ok := expr.Call.(*parser.CallExpr)
	if !ok {
		return &nir.ConstInt{Val: 0}
	}
	// 结果句柄是否被丢弃（独立 spawn 语句）：决定能否生成「自由任务」。
	wantDetached := t.discardExprResult
	t.discardExprResult = false

	// 1) 实参在 spawn 点求值并存入隐藏局部（由闭包捕获语义带入任务）
	hiddenArgs := make([]parser.Expr, len(call.Args))
	hiddenNames := make([]string, len(call.Args))
	argTypes := make([]string, len(call.Args))
	for i, arg := range call.Args {
		argVal := t.translateExpr(fn, block, arg)
		argType := t.inferTypeFromExprWithContext(arg)
		// arena/临时容器值跨任务边界必须晋升为独立堆所有权：
		// 任务结束时会按捕获类型释放（见 emitSpawnDropClosure），
		// 若直接持有 arena/栈指针，释放将 free 非堆内存 → 堆损坏。
		if promoted, did := t.promoteArenaArg(fn, block, arg, argVal, nir.PromoteBoundary); did {
			argVal = promoted
		} else {
			switch arg.(type) {
			case *parser.ArrayLit, *parser.MapLit, *parser.StructLit:
				if dt := t.nirTypeToDropType(argType); !descIsLazy(dt) {
					argVal = t.emitArenaClone(block, argVal, arenaDesc{Type: dt})
				}
			}
		}
		hidden := fmt.Sprintf("__spawn_arg_%d", t.builder.NewVR())
		block.AddInst(&nir.ValDeclInst{Name: hidden, Typ: argType, Init: argVal, IsMut: false})
		t.varTypes[hidden] = argType
		hiddenArgs[i] = &parser.Identifier{Value: hidden}
		hiddenNames[i] = hidden
		argTypes[i] = argType
	}

	// 2) 合成任务入口闭包
	callCopy := *call
	callCopy.Args = hiddenArgs
	retNirType := t.inferCallReturnType(call)
	if retNirType == "" {
		retNirType = "i64"
	}
	isTupleRet := strings.HasPrefix(retNirType, "__tuple_")
	// 任务结果经 i64 传递：int、void、错误元组与指针型值（string/容器/结构体）
	// 直接搬运；浮点/布尔/窄整数由闭包打包为 i64、等待侧对称还原。
	resultConv := taskResultConv(retNirType)
	// 128 位结果：闭包 ABI 仍是 i64，值由闭包体直接写进任务对象的
	// 16 字节结果槽，等待侧用 nsoar_task_wait_wide 读回（D378）。
	wideResult := !isTupleRet && nir.IsWideSlot(retNirType)
	if !isTupleRet && retNirType != "void" && !nirTypeIsPointer(retNirType) &&
		resultConv == "" && !wideResult &&
		retNirType != "i64" &&
		!isArrayNIRType(retNirType) &&
		!strings.HasPrefix(retNirType, "map[") && retNirType != "map" {
		t.addError(fmt.Sprintf(
			"spawn 暂不支持 '%s' 类型的返回值（支持 int/float/bool/窄整数/128 位整数/void/string/数组/Map/结构体/错误元组）", retNirType))
	}
	var bodyStmts []parser.Stmt
	closureRet := "i64"
	// 多返回值 spawn：合成隐藏结果结构体，闭包把 sret 缓冲的 N 个槽
	// 打包成结构体对象返回；wait() 侧按字段解包到调用方的 sret 缓冲。
	var multiStruct string
	if def := t.multiReturnCallee(call); def != nil && len(def.MultiRetTypes) > 0 {
		multiStruct = fmt.Sprintf("__TaskResult_%d", expr.ID)
		fields := make(map[string]string)
		idx := make(map[string]int)
		tmpNames := make([]*parser.Identifier, len(def.MultiRetTypes))
		fieldExprs := make(map[string]parser.Expr)
		for i, rt := range def.MultiRetTypes {
			fname := fmt.Sprintf("f%d", i)
			fields[fname] = rt
			idx[fname] = i
			tname := fmt.Sprintf("__taskret_%d_%d", expr.ID, i)
			tmpNames[i] = &parser.Identifier{Value: tname}
			fieldExprs[fname] = &parser.Identifier{Value: tname}
		}
		// 错误型多返回函数：额外字段 err 保存 i16 错误索引（以 i64 槽存放），
		// wait() 侧读出后交给 translateMultiErrorHandler 分流。
		if def.ErrorType != "" {
			fields["err"] = "i64"
			idx["err"] = len(def.MultiRetTypes)
			t.taskResultErrStructs[multiStruct] = true
		}
		t.typeNames[multiStruct] = multiStruct
		t.structFields[multiStruct] = fields
		t.structFieldIndices[multiStruct] = idx
		bodyStmts = append(bodyStmts, &parser.ValStmt{
			Names: tmpNames, Values: []parser.Expr{&callCopy},
		})
		bodyStmts = append(bodyStmts, &parser.ReturnStmt{Values: []parser.Expr{
			&parser.StructLit{Name: &parser.Identifier{Value: multiStruct}, Fields: fieldExprs},
		}})
		closureRet = multiStruct
		retNirType = multiStruct
		isTupleRet = false
		resultConv = ""
		wideResult = false
	} else if isTupleRet {
		closureRet = retNirType
		bodyStmts = append(bodyStmts, &parser.ReturnStmt{Values: []parser.Expr{&callCopy}})
	} else if retNirType == "void" {
		bodyStmts = append(bodyStmts, &parser.ExprStmt{Expr: &callCopy})
		bodyStmts = append(bodyStmts, &parser.ReturnStmt{Values: []parser.Expr{&parser.IntLit{Value: 0}}})
	} else {
		bodyStmts = append(bodyStmts, &parser.ReturnStmt{Values: []parser.Expr{&callCopy}})
	}
	closure := &parser.ClosureExpr{
		Params:      nil,
		ReturnTypes: []*parser.Identifier{{Value: closureRet}},
		Body:        &parser.BlockStmt{Stmts: bodyStmts},
	}
	// 标量结果（浮点/布尔/窄整数）：闭包按源码类型打包 i64，等待侧还原
	if !isTupleRet && resultConv != "" {
		t.pendingPackResult = retNirType
	}
	// 128 位结果：闭包体把值写进任务对象结果槽（emitReturn 处理）
	if wideResult {
		t.pendingWideResult = true
	}
	obj := t.translateExpr(fn, block, closure)
	t.pendingPackResult = ""
	t.pendingWideResult = false
	// 错误型多返回 spawn：把调用返回的 i16 错误索引写入隐藏结构体的 err 字段。
	// 写入位置在闭包的 return 之前，这样 wait() 侧能读出并走错误处理。
	if multiStruct != "" && t.taskResultErrStructs[multiStruct] && t.lastMultiErrVR != nil {
		if cf := t.module.GetFunction(t.lastClosureName); cf != nil && len(cf.Blocks) > 0 {
			cb := cf.Blocks[len(cf.Blocks)-1]
			// 找到 struct.new 的结果作为 err 字段写入目标
			for _, ci := range cb.Instrs {
				if sn, ok := ci.(*nir.StructNewInst); ok && sn.Name == multiStruct {
					errI64 := &nir.VirtualRegister{ID: t.builder.NewVR()}
					cb.AddInst(&nir.ZExtInst{Result: errI64, Val: t.lastMultiErrVR, To: "i64"})
					cb.AddInst(&nir.StructSetInst{Obj: sn.Result, ObjType: multiStruct,
						Field: "err", Val: errI64, FieldType: "i64",
						FieldIndex: t.structFieldIndices[multiStruct]["err"],
						FieldOffset: t.structFieldOffset(multiStruct, "err")})
					break
				}
			}
		}
	}
	t.lastMultiErrVR = nil

	// 任务结果描述：闭包统一返回 i64（指针结果由 emitReturn 的 ptrtoint 转换），
	// 未 wait 的任务在 task_free 时按此描述释放结果所有权。
	// 多返回隐藏结构体在此处已确定类型名，按结构体字段递归生成 drop/clone。
	// §8 D2：结构化描述以 ConstDesc 传给 lower（不再内嵌 desc 串）。
	resultDescArg := nir.Value(&nir.ConstCString{Val: ""})
	resultNeedsDrop := false
	valueType := retNirType
	if isTupleRet {
		valueType = tupleValueTypeName(retNirType)
	}
	if valueType != "void" && (nirTypeIsPointer(valueType) || isArrayNIRType(valueType)) {
		if dt := t.nirTypeToDropType(valueType); !descIsLazy(dt) {
			resultDescArg = &nir.ConstDesc{Type: dt}
			resultNeedsDrop = true
		}
	}

	// 3) 任务结束时的闭包释放函数（捕获值所有权归任务）。
	// 槽位布局以闭包实际捕获顺序为准（隐藏实参若未被使用/被重排，
	// 按实参顺序取槽位会释放错对象）；兜底用实参顺序。
	dropNames, dropTypes := hiddenNames, argTypes
	if caps, ok := t.closureCaptures[t.lastClosureName]; ok && len(caps) == len(hiddenNames) {
		dropNames = caps
		dropTypes = make([]string, len(caps))
		for i, n := range caps {
			dropTypes[i] = t.varTypes[n]
		}
	}
	// 捕获槽的所有权归属：被调函数对「非只读参数」会在自身收尾时析构
	// （闭包体内调用时这些形参是逃逸/可变参数），spawn_drop 不能再释放一次
	// （否则句柄引用计数减两次 → 任务内句柄失效，D178）。只读参数是借用，
	// 所有权随任务闭包保留 → 由 spawn_drop 释放。
	skipDrop := make([]bool, len(dropNames))
	if t.isReadOnlyParam != nil {
		effectName := t.spawnCalleeEffectName(call)
		argIndexOf := make(map[string]int, len(hiddenNames))
		for i, n := range hiddenNames {
			argIndexOf[n] = i
		}
		for i, n := range dropNames {
			ai, ok := argIndexOf[n]
			if !ok {
				continue
			}
			if !t.isReadOnlyParam(effectName, ai) {
				skipDrop[i] = true
			}
		}
	}
	dropName := t.emitSpawnDropClosure(dropNames, dropTypes, skipDrop)
	dropPtrID := t.builder.NewVR()
	dropPtr := &nir.VirtualRegister{ID: dropPtrID}
	block.AddInst(&nir.PtrToIntInst{Result: dropPtr, Ptr: &nir.FunctionRef{Name: dropName}, Typ: "i64"})

	// 4) 派生任务
	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	errFlag := int64(0)
	if isTupleRet {
		errFlag = 1
	}
	// 任务返回值是否落在任务 arena（继承函数返回的本体）：
	// 任务结束时 arena 被销毁，结果会在 wait 侧悬垂 → 运行时须提升为堆。
	arenaResult := int64(0)
	if !isTupleRet && valueType != "void" &&
		(nirTypeIsPointer(valueType) || isArrayNIRType(valueType)) &&
		t.isFuncInherited != nil {
		if cl := t.module.GetFunction(t.lastClosureName); cl != nil {
			for _, b := range cl.Blocks {
				for _, ins := range b.Instrs {
					c, ok := ins.(*nir.CallInst)
					if !ok {
						continue
					}
					if t.isFuncInherited(c.Func) ||
						(t.currentPkg != "" && t.isFuncInherited(t.currentPkg+"."+c.Func)) {
						arenaResult = 1
					}
				}
			}
		}
	}

	// 句柄丢弃标记：独立 spawn 语句。运行时即使无法走 detached（任务内派生/
	// try_scope），也要在 scope 收尾补释放「等待者引用」，否则每次泄漏一个任务。
	discardHandle := int64(0)
	if wantDetached {
		discardHandle = 1
	}
	// 任务入口闭包标记：C（全局状态可达性）与 states 后端都依赖它。
	// 旧实现只在 states 分支设置，fibers 后端下编译器不知道哪些函数会在
	// 任务里执行 → 共享全局推导为空，并发全局写无同步（实测计数器丢更新）。
	entry := t.lastClosureName
	if f := t.module.GetFunction(entry); f != nil {
		f.TaskEntry = true
	}
	if t.statesBackend {
		// 无栈状态机后端：任务入口闭包以 resume ABI 运行。
		// 帧大小占位 0，由 nir/state pass 在布局确定后回填。
		resumePtrID := t.builder.NewVR()
		resumePtr := &nir.VirtualRegister{ID: resumePtrID}
		block.AddInst(&nir.PtrToIntInst{Result: resumePtr,
			Ptr: &nir.FunctionRef{Name: entry}, Typ: "i64"})
		// 自由任务：句柄丢弃 + 无错误 + 结果为标量/void（无需按 desc 释放、
		// 非 arena 指针结果）——运行时完成即回收对象，不进 scope 链表。
		detached := int64(0)
		if wantDetached && !isTupleRet && errFlag == 0 && !resultNeedsDrop && arenaResult == 0 {
			detached = 1
		}
		block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_task_spawn_st",
			Args: []nir.Value{obj, dropPtr, &nir.ConstInt{Val: errFlag},
				resultDescArg, resumePtr, &nir.ConstInt{Val: 0},
				&nir.ConstInt{Val: arenaResult}, &nir.ConstInt{Val: detached},
				&nir.ConstInt{Val: discardHandle}},
			RetType: "i64"})
		return vr
	}
	block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_task_spawn_ex",
		Args: []nir.Value{obj, dropPtr, &nir.ConstInt{Val: errFlag}, resultDescArg,
			&nir.ConstInt{Val: arenaResult}, &nir.ConstInt{Val: discardHandle}},
		RetType: "i64"})
	return vr
}

// nirTypeIsPointer 判断 NIR 类型在 LLVM 中是否为指针（i8*）。
// 任务结果统一以 i64 传输，取回时需要 inttoptr 还原。
// taskResultConv 任务结果标量经 i64 传输时的还原方式（规范 LLVM 类型）：
// "" = 本身就是 i64 或非标量；"f64"/"f32" = 位模式还原；
// "i1"/"i8"/"i16"/"i32" = trunc 还原。源码名（float32/uint8/char…）一并归一化。
func taskResultConv(typ string) string {
	switch typ {
	case "f64":
		return "f64"
	case "f32":
		return "f32"
	case "bool", "i1":
		return "i1"
	}
	if k, ok := parseNirNumeric(typ); ok && !k.isFloat && k.bits < 64 {
		switch k.bits {
		case 8:
			return "i8"
		case 16:
			return "i16"
		case 32:
			return "i32"
		}
	}
	return ""
}

// taskResultUnpack 把任务结果槽（i64）还原为源码标量类型：
// 浮点按位模式 bitcast（f32 先 trunc 到位宽），窄整数 trunc。
func (t *Translator) taskResultUnpack(block *nir.BasicBlock, raw nir.Value, conv string) nir.Value {
	switch conv {
	case "f64":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: raw, From: "i64", To: "f64"})
		return vr
	case "f32":
		i32 := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: i32, Val: raw, To: "i32"})
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.BitcastInst{Result: vr, Val: i32, From: "i32", To: "f32"})
		return vr
	default:
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TruncInst{Result: vr, Val: raw, To: conv})
		return vr
	}
}

func nirTypeIsPointer(typ string) bool {
	if strings.HasPrefix(typ, "task_") || strings.HasPrefix(typ, "chan_") {
		return false // 句柄是 i64
	}
	// MAL 句柄编码：数组与 Map 都是句柄 i64（不是 i8* 指针）。
	if isArrayNIRType(typ) || strings.HasPrefix(typ, "map[") || typ == "map" {
		return false
	}
	// 标量：所有整数/浮点（源码名与规范名）以及 bool/void 都不是指针。
	// 只认 i8/i64 等规范名会漏掉 uint8/int16/float32 等源码名，
	// 把窄整数误判成指针（任务结果走 inttoptr 还原）。
	if _, ok := parseNirNumeric(typ); ok {
		return false
	}
	switch typ {
	case "bool", "i1", "void", "never":
		return false
	}
	return true
}

// spawnCalleeEffectName 取 spawn 被调函数在参数效果表里的键名，
// 供判断「实参所有权是否已交给被调方」。无法解析时返回空串
// （调用方按保守规则处理）。
func (t *Translator) spawnCalleeEffectName(call *parser.CallExpr) string {
	if call == nil || call.Func == nil {
		return ""
	}
	if id, ok := call.Func.(*parser.Identifier); ok {
		if actual, ok := t.funcPtrMapping[id.Value]; ok && actual != "" {
			return actual
		}
		name := id.Value
		if base, typeArgs := parseGenericName(name); len(typeArgs) > 0 {
			name = base
		}
		if src, ok := t.fnSourceNames[name]; ok && src != "" {
			name = src
		}
		if t.currentPkg != "" {
			name = t.qualifySourceFuncName(name)
		}
		return name
	}
	if infix, ok := call.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if name, ok := dottedPureName(infix); ok && name != "" {
			if resolved := t.resolveQualifiedFunc(name); resolved != "" {
				return resolved
			}
			return name
		}
	}
	return ""
}
