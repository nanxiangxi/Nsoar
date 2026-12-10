package niropt

import (
	"Nsoar/nir"
	"os"
)

// mergeFillLoopsDisabled 回滚/消融开关（NSOAR_NO_FILL_LOOP=1）。
var mergeFillLoopsDisabled = os.Getenv("NSOAR_NO_FILL_LOOP") == "1"

// ============================================================================
// 填充循环合并：把
//
//	i := 0
//	for i < X { arr.push(CONST); i = i + 1 }
//
// 换成一次 `nsoar_array_fill_h(arr, elemSize, CONST, X)`。
//
// 动机与判定条件见 docs/开发流程/内存管理/设计-填充循环合并.md：
// 复用 BCE 的同形循环识别，但要求更严——循环体只能有 push、索引自增
// 与必要的 val_ref，push 值必须是 8 字节标量常量。证不出就保持原循环。
// ============================================================================

func (o *optimizer) mergeFillLoops() {
	if mergeFillLoopsDisabled {
		return
	}
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.mergeFillLoopsInFunction(fn)
	}
}

// fillLoopCandidate 一个已判定可合并的填充循环。
type fillLoopCandidate struct {
	header   *nir.BasicBlock
	exit     *nir.BasicBlock
	pre      *nir.BasicBlock
	arrName  string
	idxName  string
	push     *nir.ArrPushInst
	limitVar string // 非空：上界是稳定变量
	limitOff int64  // sle → 0；slt → -1
	limitVal int64  // 常量上界（limitVar 为空时有效）
	hasConst bool
}

func (o *optimizer) mergeFillLoopsInFunction(fn *nir.Function) {
	// 本 pass 用 o.valueName / indexStartsAtZero，需要它们依赖的分析表。
	savedNames, savedDefs, savedStable := o.valRefNames, o.vrDefs, o.stableVars
	defer func() {
		o.valRefNames, o.vrDefs, o.stableVars = savedNames, savedDefs, savedStable
	}()
	o.valRefNames = make(map[int]string)
	o.vrDefs = make(map[int]nir.Instruction)
	declared := make(map[string]bool)
	written := make(map[string]bool)
	addrTaken := make(map[string]bool)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				o.valRefNames[vr.Result.ID] = vr.Name
			}
			// 用通用 Defs() 建表：instResultID 只覆盖算术指令，漏掉
			// ArrNewInst 会让 arrayFromArrNew 判定失败（实测）。
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok {
					if _, isVR := inst.(*nir.ValRefInst); !isVR {
						o.vrDefs[vr.ID] = inst
					}
				}
			}
			switch x := inst.(type) {
			case *nir.ValDeclInst:
				declared[x.Name] = true
			case *nir.WriteInst:
				written[x.Name] = true
			case *nir.ValAddrInst:
				addrTaken[x.Name] = true
			}
		}
	}
	o.stableVars = make(map[string]bool)
	for name := range declared {
		if !written[name] && !addrTaken[name] {
			o.stableVars[name] = true
		}
	}

	// 每个循环最多合并一次；按函数原块列表扫描（合并只改终结块，不删块）。
	for _, header := range fn.Blocks {
		c := o.fillCandidate(fn, header)
		if c == nil {
			continue
		}
		o.applyFillCandidate(fn, c)
	}
}

// fillCandidate 判定 header 是否是「常量标量填充循环」。
func (o *optimizer) fillCandidate(fn *nir.Function, header *nir.BasicBlock) *fillLoopCandidate {
	cond, ok := header.Terminator.(*nir.CondBranchInst)
	if !ok {
		return nil
	}
	cmpr, ok := valRefOf(cond.Cond, header)
	if !ok {
		return nil
	}
	idxName, arrBound, _, limit, hasLimit, okBound, boundOff := o.matchIndexBound(fn, cmpr)
	limitVar := ""
	limitOff := int64(0)
	hasConst := false
	if okBound && hasLimit && boundOff == 0 {
		// `for i + C < N { push }` 填的是 N-C 个：本 pass 只处理从 0 起步、
		// 迭代 N 次的形态，带偏移一律保守跳过（见 loopFact.boundOff）。
		hasConst = true
	} else {
		idxName, limitVar, limitOff, okBound = o.symbolicBound(cmpr)
		if !okBound {
			return nil
		}
	}
	if idxName == "" || arrBound != "" || !loopBackTo(fn, cond.ThenBlock, header) {
		return nil
	}
	body := collectLoopBody(fn, cond.ThenBlock, header)
	pre := findPreheader(fn, header, body)
	if pre == nil {
		return nil
	}
	if !o.indexStartsAtZero(fn, idxName) {
		return nil
	}
	if writesIndexOtherThanInc(body, idxName, o.valRefNames) {
		return nil
	}

	// 循环体只允许：val_ref、一个 arr.push、两个 write（数组与索引）、
	// 一个 add（索引 +1）。任何其它指令（调用/读/析构/作用域）都放弃。
	var push *nir.ArrPushInst
	var pushWrite *nir.WriteInst
	var idxAdd *nir.AddInst
	var idxWrite *nir.WriteInst
	arrName := ""
	valRefNamesInBody := make(map[string]int)
	for _, b := range body {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ValRefInst:
				if x.Result != nil {
					valRefNamesInBody[o.valRefNames[x.Result.ID]]++
				}
			case *nir.ArrPushInst:
				if push != nil || x.Result == nil {
					return nil
				}
				if _, isConst := x.Val.(*nir.ConstInt); !isConst {
					return nil
				}
				if nir.ElemBytes(x.ElemType) > 8 || nir.ElemBytes(x.ElemType) < 1 || !isFillScalarElem(x.ElemType) {
					return nil
				}
				push = x
				arrName = o.valueName(x.Arr)
				if arrName == "" {
					return nil
				}
			case *nir.WriteInst:
				if vr, isVR := x.Val.(*nir.VirtualRegister); isVR && push != nil && vr.ID == push.Result.ID {
					if x.Name != arrName || pushWrite != nil {
						return nil
					}
					pushWrite = x
					continue
				}
				if idxWrite != nil || x.Name != idxName {
					return nil
				}
				idxWrite = x
			case *nir.AddInst:
				if idxAdd != nil {
					return nil
				}
				idxAdd = x
			default:
				return nil
			}
		}
	}
	if push == nil || pushWrite == nil || idxAdd == nil || idxWrite == nil {
		return nil
	}
	// val_ref(arr) 只能有一次（push 的接收者），且数组名必须一致。
	if valRefNamesInBody[arrName] != 1 {
		return nil
	}
	// 索引写回必须是 add(自己, 1)。
	addSelf, addOne := false, false
	for _, v := range []nir.Value{idxAdd.LHS, idxAdd.RHS} {
		if o.valueName(v) == idxName {
			addSelf = true
		}
		if ci, isCI := v.(*nir.ConstInt); isCI && ci.Val == 1 {
			addOne = true
		}
	}
	if !addSelf || !addOne {
		return nil
	}
	if vr, isVR := idxWrite.Val.(*nir.VirtualRegister); !isVR || vr.ID != idxAdd.Result.ID {
		return nil
	}
	// 数组必须由本函数内的 arr.new 创建（当前 region），否则静态 region
	// 数组的扩容路径不同，arrayReserveH 的语义不适用。
	if !o.arrayFromArrNew(fn, arrName) {
		return nil
	}
	// 数组与索引变量都不能被取地址（闭包捕获）：捕获方可能持有旧句柄，
	// 或依赖循环变量逐次变化；批量替换会改变可观察行为。
	if nameAddrTaken(fn, arrName) || nameAddrTaken(fn, idxName) {
		return nil
	}
	// 索引若在循环之后还被使用，符号上界下无法保证最终值正确 → 放弃。
	if limitVar != "" && indexUsedAfterLoop(fn, idxName, header, body) {
		return nil
	}
	if hasConst {
		if limit <= 0 {
			return nil
		}
	} else if o.valueName(cmpr.RHS) != limitVar {
		return nil
	}

	return &fillLoopCandidate{
		header: header, exit: cond.ElseBlock, pre: pre,
		arrName: arrName, idxName: idxName, push: push,
		limitVar: limitVar, limitOff: limitOff,
		limitVal: limit, hasConst: hasConst,
	}
}

// isFillScalarElem 只合并 8 字节标量元素；字符串/容器/结构体元素
// 需要 ARC / 析构，不能按裸 i64 写入。
func isFillScalarElem(t string) bool {
	if t == "" {
		return true // 未标注即默认 i64
	}
	if t == "string" || t == "ptr" || t == "i1" || t == "bool" {
		return false
	}
	if len(t) >= 2 && (t[:2] == "[]" || t[:2] == "fn" || t[:2] == "if") {
		return false
	}
	if len(t) > 4 && t[:4] == "map[" {
		return false
	}
	if len(t) > 5 && t[:5] == "chan." {
		return false
	}
	return true
}

// indexUsedAfterLoop 索引变量是否在循环退出之后的基本块里被读取。
func indexUsedAfterLoop(fn *nir.Function, name string, header *nir.BasicBlock, body []*nir.BasicBlock) bool {
	inBody := make(map[*nir.BasicBlock]bool, len(body))
	for _, b := range body {
		inBody[b] = true
	}
	pastHeader := false
	for _, b := range fn.Blocks {
		if b == header {
			pastHeader = true
			continue
		}
		if !pastHeader || inBody[b] {
			continue
		}
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Name == name {
				return true
			}
			for _, u := range inst.Uses() {
				if v, ok2 := u.(*nir.VirtualRegister); ok2 && o_valRefName(fn, v.ID) == name {
					return true
				}
			}
		}
	}
	return false
}

// o_valRefName 在 fn 里找 VR 的 val_ref 变量名（无全局状态）。
func o_valRefName(fn *nir.Function, id int) string {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil && vr.Result.ID == id {
				return vr.Name
			}
		}
	}
	return ""
}

// applyFillCandidate 把填充循环换成一次运行时调用：
//
//	handle = val_ref arr
//	count  = 上界（sle 时 +1）
//	res    = nsoar_array_fill_h(handle, elemSize, constVal, count)
//	write arr, res
//	write idx, count      （循环退出后索引的终值）
//	cond  = false         （跳到循环出口；body 块由 LLVM DCE 清除）
//
// 保留原 CFG 形状（不删块），避免打乱 ScopeEnd / phi 的前驱关系。
func (o *optimizer) applyFillCandidate(fn *nir.Function, c *fillLoopCandidate) {
	// ① 数组句柄（SSA val_ref，不是槽地址）
	handle := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	insertBeforeTerminator(c.pre, &nir.ValRefInst{Result: handle, Name: c.arrName, Typ: "i64"})

	// ② 填充个数：迭代次数（sle 的 limit 已由 matchIndexBound +1）
	var count nir.Value
	if c.hasConst {
		count = &nir.ConstInt{Val: c.limitVal}
	} else {
		lim := &nir.VirtualRegister{ID: o.vrNext}
		o.vrNext++
		insertBeforeTerminator(c.pre, &nir.ValRefInst{Result: lim, Name: c.limitVar, Typ: "i64"})
		if c.limitOff == 0 { // `i <= X` → X+1 次
			add := &nir.VirtualRegister{ID: o.vrNext}
			o.vrNext++
			insertBeforeTerminator(c.pre, &nir.AddInst{
				Result: add, LHS: lim, RHS: &nir.ConstInt{Val: 1}, Typ: "i64",
			})
			count = add
		} else { // `i < X` → X 次
			count = lim
		}
	}

	// ③ 一次 bulk fill
	res := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	insertBeforeTerminator(c.pre, &nir.CallInst{
		Result: res,
		Func:   "nsoar_array_fill_h",
		Args: []nir.Value{
			handle,
			&nir.ConstInt{Val: nir.ElemBytes(c.push.ElemType)},
			c.push.Val,
			count,
		},
		RetType: "i64",
	})
	insertBeforeTerminator(c.pre, &nir.WriteInst{Name: c.arrName, Val: res})
	insertBeforeTerminator(c.pre, &nir.WriteInst{Name: c.idxName, Val: count})

	// ④ 原条件恒 false：保留块与 phi 前驱，body 块变成死代码。
	never := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	insertBeforeTerminator(c.header, &nir.ICmpInst{
		Result: never, Cond: "eq",
		LHS: &nir.ConstInt{Val: 0}, RHS: &nir.ConstInt{Val: 1}, Typ: "i64",
	})
	if cb, ok := c.header.Terminator.(*nir.CondBranchInst); ok {
		cb.Cond = never
	}

	// ⑤ 长度事实：合并后的 len = count（符号上界时用 (变量, 偏移) 表示）。
	// 传给 BCE，否则筛法循环的 `m <= n` 边界检查会重新出现。
	if o.bulkFillByFunc[fn.Name] == nil {
		o.bulkFillByFunc[fn.Name] = make(map[string]fillFact)
	}
	if _, exists := o.bulkFillByFunc[fn.Name][c.arrName]; !exists {
		fact := fillFact{after: indexOfBlock(fn, c.pre)}
		if c.hasConst {
			fact.length = c.limitVal
		} else {
			fact.lenVar = c.limitVar
			fact.lenOff = c.limitOff + 1
		}
		o.bulkFillByFunc[fn.Name][c.arrName] = fact
	}
}

// arrayFromArrNew 数组变量是否由本函数内的 arr.new 创建且未被重绑定。
//
// 只有当前 region 的数组才走 arrayFillH 的 arena 扩容路径；静态 region
// 数组（参数/字段/调用结果）必须保持原 push 语义。
//
// 重绑定检查：push/append 的结果写回同一变量是允许的（句柄身份不变），
// 但 `a = src` 这类把变量改指向别的数组（参数/静态数组）的写入必须拒绝——
// 否则合并后的 fill/append 会对**外来数组**走 arena 扩容路径。
func (o *optimizer) arrayFromArrNew(fn *nir.Function, name string) bool {
	found := false
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if w, ok := inst.(*nir.WriteInst); ok && w.Name == name {
				vr, ok2 := w.Val.(*nir.VirtualRegister)
				if !ok2 {
					return false
				}
				switch o.vrDefs[vr.ID].(type) {
				case *nir.ArrPushInst, *nir.ArrAppendInst, *nir.ArrReserveInst:
					// 同一数组的扩容写回：身份不变，允许。
				default:
					return false
				}
				continue
			}
			vd, ok := inst.(*nir.ValDeclInst)
			if !ok || vd.Name != name || vd.Init == nil {
				continue
			}
			vr, ok2 := vd.Init.(*nir.VirtualRegister)
			if !ok2 {
				return false
			}
			def, exists := o.vrDefs[vr.ID]
			if !exists {
				return false
			}
			newInst, isNew := def.(*nir.ArrNewInst)
			if !isNew || newInst.RegionID <= 0 {
				return false
			}
			found = true
		}
	}
	return found
}

// nameAddrTaken 变量是否在函数内被取过地址（闭包捕获）。
func nameAddrTaken(fn *nir.Function, name string) bool {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if addr, ok := inst.(*nir.ValAddrInst); ok && addr.Name == name {
				return true
			}
		}
	}
	return false
}
