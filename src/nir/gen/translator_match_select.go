package nirgen

import (
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// translateSelect 翻译 select 多路通道等待：
// sel = select_new(n) → select_add(sel, ch)×n → idx = select_wait(sel, hasDefault)
// → 按 idx 分支到各 arm（select_take 取 Option<T> 绑定变量，随后 select_free）
// → 各 arm/default 汇合到 merge。select 是隐式挂起点（无 ! 标记，同 scope）。
func (t *Translator) translateSelect(fn *nir.Function, block *nir.BasicBlock, stmt *parser.SelectStmt) {
	mergeBlock := fn.NewBlock("select.merge")
	n := len(stmt.Arms)
	if n == 0 {
		// 语义层已报错；防御性处理：只翻译 default
		if stmt.Default != nil {
			for _, s := range stmt.Default.Stmts {
				t.translateStmt(fn, block, s)
				if t.switchMergeBlock != nil {
					block = t.switchMergeBlock
					t.switchMergeBlock = nil
				}
				if t.forExitBlock != nil {
					block = t.forExitBlock
					t.forExitBlock = nil
				}
				if block.Terminator != nil {
					break
				}
			}
		}
		if block.Terminator == nil {
			block.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
		t.switchMergeBlock = mergeBlock
		return
	}

	// break 目标：select 可被 break（同 switch）
	t.loopExitStack = append(t.loopExitStack, mergeBlock)
	t.breakFloorStack = append(t.breakFloorStack, len(t.declScopes)-1)

	// sel = nsoar_select_new(n)
	selID := t.builder.NewVR()
	sel := &nir.VirtualRegister{ID: selID}
	block.AddInst(&nir.CallInst{Result: sel, Func: "nsoar_select_new",
		Args: []nir.Value{&nir.ConstInt{Val: int64(n)}}, RetType: "i8*"})

	// nsoar_select_add(sel, ch)：通道表达式在挂起前求值一次。
	// send 分支用 add_send（可写即就绪）；句柄存入隐藏变量供选中后发送。
	selChans := make([]string, n)
	selChanTypes := make([]string, n)
	for i, arm := range stmt.Arms {
		handle := t.translateExpr(fn, block, arm.Chan)
		if arm.SendValue != nil {
			hidden := fmt.Sprintf("__sel_ch_%d", t.builder.NewVR())
			chanTyp := t.inferTypeFromExprWithContext(arm.Chan)
			block.AddInst(&nir.ValDeclInst{Name: hidden, Typ: chanTyp, Init: handle})
			t.varTypes[hidden] = chanTyp
			selChans[i] = hidden
			selChanTypes[i] = chanTyp
			hv := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.ValRefInst{Result: hv, Name: hidden, Typ: chanTyp})
			block.AddInst(&nir.CallInst{Func: "nsoar_select_add_send",
				Args: []nir.Value{sel, hv}, RetType: "void"})
		} else {
			block.AddInst(&nir.CallInst{Func: "nsoar_select_add",
				Args: []nir.Value{sel, handle}, RetType: "void"})
		}
	}

	// idx = nsoar_select_wait(sel, hasDefault)：有 default 时非阻塞（-1 → default）
	hasDefault := int64(0)
	if stmt.Default != nil {
		hasDefault = 1
	}
	idxID := t.builder.NewVR()
	idx := &nir.VirtualRegister{ID: idxID}
	block.AddInst(&nir.CallInst{Result: idx, Func: "nsoar_select_wait",
		Args: []nir.Value{sel, &nir.ConstInt{Val: hasDefault}}, RetType: "i64"})
	t.stampLastCall(block)

	// 各 arm 块
	armBlocks := make([]*nir.BasicBlock, n)
	for i := 0; i < n; i++ {
		armBlocks[i] = fn.NewBlock(fmt.Sprintf("select.arm.%d", i))
	}
	var defaultBlock *nir.BasicBlock
	if stmt.Default != nil {
		defaultBlock = fn.NewBlock("select.default")
	} else {
		defaultBlock = mergeBlock
	}

	// idx == i 分支链
	currentBlock := block
	for i := 0; i < n; i++ {
		cmpID := t.builder.NewVR()
		cmp := &nir.VirtualRegister{ID: cmpID}
		currentBlock.AddInst(&nir.ICmpInst{Result: cmp, Cond: "eq", LHS: idx,
			RHS: &nir.ConstInt{Val: int64(i)}, Typ: "i64"})
		var nextBlock *nir.BasicBlock
		if i+1 < n {
			nextBlock = fn.NewBlock(fmt.Sprintf("select.cmp.%d", i+1))
		} else {
			nextBlock = defaultBlock
		}
		currentBlock.SetTerminator(&nir.CondBranchInst{Cond: cmp,
			ThenBlock: armBlocks[i], ElseBlock: nextBlock})
		currentBlock = nextBlock
	}

	// 翻译各 arm：take → free → 绑定 Option<T> 变量 → 分支体（独立词法作用域）
	for i, arm := range stmt.Arms {
		armBlock := armBlocks[i]
		if arm.SendValue != nil {
			// send 分支：select 已判定可写；懒求值后走普通发送
			//（正常情况下不会阻塞；若期间被填满则按普通发送等待）。
			armBlock.AddInst(&nir.CallInst{Func: "nsoar_select_free",
				Args: []nir.Value{sel}, RetType: "void"})
			hv := &nir.VirtualRegister{ID: t.builder.NewVR()}
			armBlock.AddInst(&nir.ValRefInst{Result: hv, Name: selChans[i],
				Typ: selChanTypes[i]})
			val := t.retainExprValue(fn, armBlock, arm.SendValue)
			val = t.implicitChanCopy(armBlock, arm.SendValue, val)
			armBlock.AddInst(&nir.CallInst{Func: "nsoar_chan_send",
				Args:    []nir.Value{hv, val},
				RetType: "void"})
			t.stampLastCall(armBlock)

			t.pushLexScope()
			if arm.Body != nil {
				for _, st := range arm.Body.Stmts {
					t.translateStmt(fn, armBlock, st)
					if t.switchMergeBlock != nil {
						armBlock = t.switchMergeBlock
						t.switchMergeBlock = nil
					}
					if t.forExitBlock != nil {
						armBlock = t.forExitBlock
						t.forExitBlock = nil
					}
					if armBlock.Terminator != nil {
						break
					}
				}
			}
			armPushed := t.topScopeArenaNeeded()
			armRegion := t.topScopeRegionID()
			t.closeScopePush(armPushed)
			armNames := t.popLexScope(fn, armBlock)
			t.emitScopeBeginHead(armBlock, "select", armPushed, armRegion)
			if armBlock.Terminator == nil {
				if len(armNames) > 0 || armPushed {
					armPops := 0
					if armPushed {
						armPops = 1
					}
					armBlock.AddInst(t.newScopeEnd("select_exit", armNames, armPops))
				}
				armBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
			}
			continue
		}
		optTyp := t.ensureOptionType(t.chanElemOf(arm))
		// take 在 free 之前：free 会释放尚未取出的 result
		takeID := t.builder.NewVR()
		take := &nir.VirtualRegister{ID: takeID}
		armBlock.AddInst(&nir.CallInst{Result: take, Func: "nsoar_select_take",
			Args: []nir.Value{sel}, RetType: "i8*"})
		armBlock.AddInst(&nir.CallInst{Func: "nsoar_select_free",
			Args: []nir.Value{sel}, RetType: "void"})

		t.pushLexScope()
		if arm.Var != nil {
			t.varTypes[arm.Var.Value] = optTyp
			t.recordDecl(arm.Var.Value)
			armBlock.AddInst(&nir.ValDeclInst{Name: arm.Var.Value, Typ: optTyp,
				Init: take, IsMut: false})
		}
		if arm.Body != nil {
			for _, s := range arm.Body.Stmts {
				t.translateStmt(fn, armBlock, s)
				if t.switchMergeBlock != nil {
					armBlock = t.switchMergeBlock
					t.switchMergeBlock = nil
				}
				if t.forExitBlock != nil {
					armBlock = t.forExitBlock
					t.forExitBlock = nil
				}
			}
		}
		armPushed := t.topScopeArenaNeeded()
		armRegion := t.topScopeRegionID()
		t.closeScopePush(armPushed)
		armNames := t.popLexScope(fn, armBlock)
		t.emitScopeBeginHead(armBlock, "select", armPushed, armRegion)
		if armBlock.Terminator == nil {
			if len(armNames) > 0 || armPushed {
				armPops := 0
				if armPushed {
					armPops = 1
				}
				armBlock.AddInst(t.newScopeEnd("select_exit", armNames, armPops))
			}
			armBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
	}

	// default 路径：free 后执行分支体
	if stmt.Default != nil && defaultBlock != mergeBlock {
		defaultBlock.AddInst(&nir.CallInst{Func: "nsoar_select_free",
			Args: []nir.Value{sel}, RetType: "void"})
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
		defPushed := t.topScopeArenaNeeded()
		defRegion := t.topScopeRegionID()
		t.closeScopePush(defPushed)
		defNames := t.popLexScope(fn, defaultBlock)
		t.emitScopeBeginHead(defaultBlock, "select", defPushed, defRegion)
		if defaultBlock.Terminator == nil {
			if len(defNames) > 0 || defPushed {
				defPops := 0
				if defPushed {
					defPops = 1
				}
				defaultBlock.AddInst(t.newScopeEnd("select_exit", defNames, defPops))
			}
			defaultBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
	}

	// 入口块终结（防御：正常路径已被分支链终结）
	if block.Terminator == nil {
		block.SetTerminator(&nir.BranchInst{Target: mergeBlock})
	}

	t.loopExitStack = t.loopExitStack[:len(t.loopExitStack)-1]
	if len(t.breakFloorStack) > 0 {
		t.breakFloorStack = t.breakFloorStack[:len(t.breakFloorStack)-1]
	}
	t.switchMergeBlock = mergeBlock
}

// chanElemOf 取 select 分支通道表达式的元素 NIR 类型名（chan_<elem> → elem）
func (t *Translator) chanElemOf(arm *parser.SelectArm) string {
	if arm == nil || arm.Chan == nil {
		return "i64"
	}
	recvType := t.inferTypeFromExprWithContext(arm.Chan)
	if strings.HasPrefix(recvType, "chan_") {
		return strings.TrimPrefix(recvType, "chan_")
	}
	return "i64"
}

// emitSwitchEq 生成 subject == caseVal 的布尔比较（类型感知）：
// 字符串走 nsoar_string_eq（指针比较无效），浮点走 fcmp，整数走 icmp。
func (t *Translator) emitSwitchEq(block *nir.BasicBlock, subject, caseVal nir.Value, typ string) nir.Value {
	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	if typ == "string" {
		cmpID := t.builder.NewVR()
		cmpVR := &nir.VirtualRegister{ID: cmpID}
		block.AddInst(&nir.CallInst{Result: cmpVR, Func: "nsoar_string_eq",
			Args: []nir.Value{subject, caseVal}, RetType: "i64"})
		block.AddInst(&nir.ICmpInst{Result: vr, Cond: "ne", LHS: cmpVR,
			RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
		return vr
	}
	if isFloatNirType(typ) {
		block.AddInst(&nir.FCmpInst{Result: vr, Cond: "oeq", LHS: subject, RHS: caseVal, Typ: typ})
		return vr
	}
	// 整数/布尔：按 subject 的实际类型比较（bool 曾是 i1 却按 i64 比较 → 非法 IR）
	icmpTyp := "i64"
	switch typ {
	case "i1", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64":
		// 直接用声明位宽比较；u64 与 i64 位宽相同，走默认 i64 也对
		if typ != "u64" {
			icmpTyp = typ
		}
	}
	block.AddInst(&nir.ICmpInst{Result: vr, Cond: "eq", LHS: subject, RHS: caseVal, Typ: icmpTyp})
	return vr
}

// translateMatchExpr 翻译 match 表达式：
// 声明隐藏结果槽 → 翻译 match（各分支的 y> 写入槽）→ 合流块读取。
// 调用方（translateVal/translateReturn 等）负责消费 t.switchMergeBlock。
func (t *Translator) translateMatchExpr(fn *nir.Function, block *nir.BasicBlock, stmt *parser.MatchStmt) nir.Value {
	typ := t.inferMatchExprValueType(stmt)
	name := fmt.Sprintf("__match_result_%d", t.builder.NewVR())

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
	t.translateMatch(fn, block, stmt)
	t.ifResultStack = t.ifResultStack[:len(t.ifResultStack)-1]

	merge := t.switchMergeBlock
	if merge == nil {
		merge = block
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	merge.AddInst(&nir.ValRefInst{Result: vr, Name: name, Typ: typ})
	return vr
}

// inferMatchExprValueType match 表达式类型：优先使用语义层回填的统一类型
// （分支内局部变量在翻译阶段已不可见）；缺失时退回扫描第一个分支的 y>。
func (t *Translator) inferMatchExprValueType(stmt *parser.MatchStmt) string {
	if stmt.ValueType != nil {
		return t.nirTypeOfCore(stmt.ValueType)
	}
	for _, c := range stmt.Cases {
		if typ := t.yieldTypeInBlock(c.Body); typ != "" {
			return typ
		}
	}
	if typ := t.yieldTypeInBlock(stmt.Wildcard); typ != "" {
		return typ
	}
	return "i64"
}

// translateMatch 翻译 match 语句（枚举匹配）
// match 的控制流与 switch 类似，但使用枚举值比较
// translateMatchPattern 求值 match 模式的「标签」部分。
//
// 纯标签枚举：模式 `Color.Red` → 常量索引。
// 带载荷枚举（D331）：模式 `Shape.Circle(r)` → 返回 subject 的 tag 值，
// 由调用方与 subject 的 tag 比较（见 translateMatch 的 subjectTag）。
func (t *Translator) translateMatchPattern(block *nir.BasicBlock, pattern parser.Expr, payloadEnum string) nir.Value {
	// `Variant(...)`：只要点号链部分（实参是绑定占位符）
	if call, ok := pattern.(*parser.CallExpr); ok {
		pattern = call.Func
	}
	// 模式里的变体名（`Maybe.Some` → Some / `pkg.Maybe.Some` → Some）
	if infix, ok := pattern.(*parser.InfixExpr); ok && infix.Operator == "." {
		if variant, ok := infix.Right.(*parser.Identifier); ok && variant != nil {
			// 泛型枚举（D380）：payloadEnum 是 subject 的归一化实例名
			// （如 `Maybe<i64>`），模式的 `Maybe` 是模板占位——用 payloadEnum 查。
			if _, found := t.enumVariantOrder[payloadEnum][variant.Value]; found {
				return &nir.ConstInt{Val: int64(t.enumVariantOrder[payloadEnum][variant.Value])}
			}
		}
	}
	// 带载荷枚举的变体：变体序号就是 tag 常量
	if enumName, variant, ok := t.payloadEnumOfPattern(pattern); ok {
		_ = enumName
		_ = variant
		return &nir.ConstInt{Val: int64(t.enumVariantOrder[enumName][variant])}
	}
	return t.translateExpr(nil, block, pattern)
}

// payloadEnumOfPattern 判断模式 `Shape.Circle` 是否指向带载荷枚举的变体。
func (t *Translator) payloadEnumOfPattern(pattern parser.Expr) (string, string, bool) {
	infix, ok := pattern.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", "", false
	}
	variant, ok := infix.Right.(*parser.Identifier)
	if !ok || variant == nil {
		return "", "", false
	}
	enumName := ""
	switch left := infix.Left.(type) {
	case *parser.Identifier:
		enumName = left.Value
	case *parser.InfixExpr:
		if name, ok := dottedPureName(left); ok {
			if i := strings.LastIndexByte(name, '.'); i >= 0 {
				enumName = name[i+1:]
			}
		}
	}
	if enumName == "" {
		return "", "", false
	}
	if _, ok := t.payloadEnumOfVariant(enumName, variant.Value); !ok {
		return "", "", false
	}
	return enumName, variant.Value, true
}

// translateMatchSubjectForTag 取出 subject 的 tag 值（带载荷枚举专用）。
//
// 零值是首变体的零值块（结构体字面量未提供的字段由 structLitSets 显式
// 补上，见 D331），因此这里可以直接解引用。
func (t *Translator) translateMatchSubjectForTag(block *nir.BasicBlock, subject nir.Value, enumName string) nir.Value {
	taggedName := enumTaggedTypeName(enumName)
	indices := t.structFieldIndices[taggedName]
	idx, ok := indices["tag"]
	if !ok {
		return subject
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.StructGetInst{
		Result: vr, Obj: subject, ObjType: "__enum_tagged", Field: "tag",
		FieldType: "i64", FieldIndex: idx,
		FieldOffset: t.structFieldOffset(taggedName, "tag"),
	})
	return vr
}

// translateMatch 翻译 match：纯标签枚举按 i64 等值链；带载荷枚举（D331）
// 先取 subject 的 tag，再按 tag 比较，命中后从载荷槽解包绑定变量。
func (t *Translator) translateMatch(fn *nir.Function, block *nir.BasicBlock, stmt *parser.MatchStmt) {
	// 创建合并块（所有分支汇合点）
	mergeBlock := fn.NewBlock("match.merge")

	// 翻译匹配表达式
	subjectVal := t.translateExpr(fn, block, stmt.Subject)
	block = t.consumeMergeBlock(block)

	// 带载荷枚举：比较对象是 tag 而不是整个结构体
	payloadEnum := t.matchSubjectPayloadEnum(stmt.Subject)
	tagVal := subjectVal
	if payloadEnum != "" {
		tagVal = t.translateMatchSubjectForTag(block, subjectVal, payloadEnum)
	}

	// 为每个 case 创建基本块
	caseBlocks := make([]*nir.BasicBlock, len(stmt.Cases))
	for i := range stmt.Cases {
		caseBlocks[i] = fn.NewBlock(fmt.Sprintf("match.case.%d", i))
	}

	// 创建通配块（如果有）
	var wildcardBlock *nir.BasicBlock
	if stmt.Wildcard != nil {
		wildcardBlock = fn.NewBlock("match.wildcard")
	} else {
		wildcardBlock = mergeBlock
	}

	// 在入口块中生成条件分支链
	currentBlock := block
	for i, matchCase := range stmt.Cases {
		// 模式求值：带载荷枚举取「标签」，纯标签枚举取变体常量。
		// 模式写成 `Shape.Circle(r)` 时实参是绑定占位符，不能求值——
		// 只取点号链（Func）部分。
		caseVal := t.translateMatchPattern(currentBlock, matchCase.Pattern, payloadEnum)

		// 生成比较指令
		vrID := t.builder.NewVR()
		vr := &nir.VirtualRegister{ID: vrID}
		currentBlock.AddInst(&nir.ICmpInst{
			Result: vr,
			Cond:   "eq",
			LHS:    tagVal,
			RHS:    caseVal,
			Typ:    "i64",
		})

		// 确定下一个比较块
		var nextBlock *nir.BasicBlock
		if i+1 < len(stmt.Cases) {
			nextBlock = fn.NewBlock(fmt.Sprintf("match.cmp.%d", i+1))
		} else {
			nextBlock = wildcardBlock
		}

		// 条件分支
		currentBlock.SetTerminator(&nir.CondBranchInst{
			Cond:      vr,
			ThenBlock: caseBlocks[i],
			ElseBlock: nextBlock,
		})

		currentBlock = nextBlock
	}

	// 没有 case 时条件链为空：直接进入通配分支（或合并块）
	if len(stmt.Cases) == 0 && currentBlock.Terminator == nil {
		currentBlock.SetTerminator(&nir.BranchInst{Target: wildcardBlock})
	}

	// 翻译每个 case 分支体（独立词法作用域：变量 drop / arena 配对与 switch 一致）
	for i, matchCase := range stmt.Cases {
		caseBlock := caseBlocks[i]
		t.pushLexScope()
		// 载荷解包的绑定用内部唯一名并写 varAliases；分支结束恢复外层映射，
		// 否则外层同名变量被错误指向分支的 __pat 内部名（D378）。
		savedAliases := t.varAliases
		t.varAliases = make(map[string]string, len(savedAliases))
		for k, v := range savedAliases {
			t.varAliases[k] = v
		}
		// 绑定会覆盖 varTypes[源码名]（同名参数/外层变量的类型被改成载荷类型）——
		// 快照整个 varTypes，分支结束恢复，否则 match 后外层同名变量类型错乱。
		savedVarTypes := t.varTypes
		t.varTypes = make(map[string]string, len(savedVarTypes))
		for k, v := range savedVarTypes {
			t.varTypes[k] = v
		}
		// 载荷解包（D331）：把 subject 的载荷槽读进绑定变量。
		if payloadEnum != "" {
			t.bindMatchCasePayload(fn, caseBlock, subjectVal, payloadEnum, matchCase)
		}
		if matchCase.Body != nil {
			for _, s := range matchCase.Body.Stmts {
				t.translateStmt(fn, caseBlock, s)
				// 嵌套 switch/for/match 的后续语句接到其汇合/退出块
				if t.switchMergeBlock != nil {
					caseBlock = t.switchMergeBlock
					t.switchMergeBlock = nil
				}
				if t.forExitBlock != nil {
					caseBlock = t.forExitBlock
					t.forExitBlock = nil
				}
				if caseBlock.Terminator != nil {
					break
				}
			}
		}
		casePushed := t.topScopeArenaNeeded()
		caseRegion := t.topScopeRegionID()
		t.closeScopePush(casePushed)
		caseNames := t.popLexScope(fn, caseBlock)
		t.emitScopeBeginHead(caseBlock, "match.case", casePushed, caseRegion)
		if caseBlock.Terminator == nil {
			if len(caseNames) > 0 || casePushed {
				casePops := 0
				if casePushed {
					casePops = 1
				}
				caseBlock.AddInst(t.newScopeEnd("match_exit", caseNames, casePops))
			}
			caseBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
		t.varAliases = savedAliases // 恢复外层映射（绑定内部名不泄漏）
		t.varTypes = savedVarTypes  // 恢复外层类型（同名绑定的类型不泄漏）
	}

	// 翻译通配分支（同样独立作用域）
	if stmt.Wildcard != nil && wildcardBlock != mergeBlock {
		t.pushLexScope()
		for _, s := range stmt.Wildcard.Stmts {
			t.translateStmt(fn, wildcardBlock, s)
			if t.switchMergeBlock != nil {
				wildcardBlock = t.switchMergeBlock
				t.switchMergeBlock = nil
			}
			if t.forExitBlock != nil {
				wildcardBlock = t.forExitBlock
				t.forExitBlock = nil
			}
			if wildcardBlock.Terminator != nil {
				break
			}
		}
		wildPushed := t.topScopeArenaNeeded()
		wildRegion := t.topScopeRegionID()
		t.closeScopePush(wildPushed)
		wildNames := t.popLexScope(fn, wildcardBlock)
		t.emitScopeBeginHead(wildcardBlock, "match.wildcard", wildPushed, wildRegion)
		if wildcardBlock.Terminator == nil {
			if len(wildNames) > 0 || wildPushed {
				wildPops := 0
				if wildPushed {
					wildPops = 1
				}
				wildcardBlock.AddInst(t.newScopeEnd("match_exit", wildNames, wildPops))
			}
			wildcardBlock.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
	}

	// 设置入口块的终结指令
	if block.Terminator == nil {
		if len(stmt.Cases) > 0 {
			block.SetTerminator(&nir.BranchInst{Target: caseBlocks[0]})
		} else {
			block.SetTerminator(&nir.BranchInst{Target: mergeBlock})
		}
	}

	// 主语是拥有型调用结果（`match headStmt(xs) { ... }`）：匹配只读取
	// 载荷（绑定是借用视图），表达式结束后临时本体必须释放，否则每次
	// match 泄漏一份（memory/82 实测，S8-A 抓到）。
	if subjectVal != nil && t.isOwnedTempValue(stmt.Subject) {
		typ := t.inferTypeFromExprWithContext(stmt.Subject)
		if dt := t.tempDisposeDesc(mergeBlock, subjectVal, typ); !descIsLazy(dt) {
			t.emitDropDesc(mergeBlock, subjectVal, "", dt)
		}
	}

	// 标记 mergeBlock 为后续代码的插入点
	t.switchMergeBlock = mergeBlock
}
