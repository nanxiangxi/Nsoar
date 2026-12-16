package niropt

import "Nsoar/nir"

// ============================================================================
// 阶段3 附加 pass：循环内长度缓存（Loop Length Hoisting）
//
// 目标：`for i < xs.len() { ... }` 的循环条件每轮都要重新执行
// `arr.len`（codegen 展开为「判空 + 读 [len] 头槽 + phi」，4–5 条指令），
// 而 `xs.len()` 在循环期间**根本不变**（循环体没有 push/remove/pop）。
//
// 做法：把 `arr.len` 提到循环 preheader 算一次，条件里的 icmp 改用它。
// 这是标准 LICM 的一个受限特例——只处理「循环条件中的 arr.len」，
// 保守且安全：
//
//	前提 1：循环体**没有**对该数组的 push/pop/remove（否则长度会变）。
//	前提 2：循环体没有把该数组变量重新赋值成别的数组（WriteInst）。
//	前提 3：arr.len 的源是 val_ref 的数组变量（可追踪名字）。
//
// 为什么 Nsoar 必须自己做：实测 `clang -O2` 对这种形态**不会**把长度
// 提到循环外——因为 NIR 里的 `arr.len` 被展开成「判空 + 读头槽 + phi」，
// 而 phi 依赖循环内的块，LLVM 的 LICM 需要证明「数组指针在循环内不变」
// 才能提升，这又依赖它能否看穿 `%xs` 是循环不变（它是 alloca 里的槽，
// 循环内没有 store 才成立——LLVM 有时能证明，有时不能）。
// 我们比 LLVM 多知道一件事：**这是 Nsoar 的数组变量，语义上只有
// push/pop/remove/重新赋值能改长度**。据此可以直接判定，无需别名分析。
// ============================================================================

// hoistLoopLengths 对模块内所有函数做循环长度提升。
func (o *optimizer) hoistLoopLengths() {
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.hoistLengthsInFunction(fn)
	}
}

// hoistLengthsInFunction 在单个函数内提升循环条件里的 arr.len。
func (o *optimizer) hoistLengthsInFunction(fn *nir.Function) {
	// VR → 指令 定位表（整个函数）
	type loc struct {
		block *nir.BasicBlock
		index int
	}
	instAt := make(map[int]loc) // VR ID → 产生它的指令位置
	o.valRefNames = make(map[int]string)
	o.arrLenSrc = make(map[int]string)
	for _, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			if vr := defVR(inst); vr != nil {
				instAt[vr.ID] = loc{block: b, index: ii}
			}
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				o.valRefNames[vr.Result.ID] = vr.Name
			}
		}
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if al, ok := inst.(*nir.ArrLenInst); ok && al.Result != nil {
				if src := o.valueName(al.Arr); src != "" {
					o.arrLenSrc[al.Result.ID] = src
				}
			}
		}
	}

	for _, header := range fn.Blocks {
		cond, ok := header.Terminator.(*nir.CondBranchInst)
		if !ok {
			continue
		}
		// 条件必须是 icmp（经 VR）
		cmp := findICmpInBlock(header, cond.Cond)
		if cmp == nil {
			continue
		}
		// 只处理 `<` / `<=`：一边是归纳变量、另一边是 arr.len
		var lenVR *nir.VirtualRegister
		if v, ok2 := cmp.RHS.(*nir.VirtualRegister); ok2 {
			if isArrLenResult(fn, v.ID) {
				lenVR = v
			}
		}
		if lenVR == nil {
			if v, ok2 := cmp.LHS.(*nir.VirtualRegister); ok2 {
				if isArrLenResult(fn, v.ID) {
					lenVR = v
				}
			}
		}
		if lenVR == nil {
			continue
		}
		// 找 arr.len 指令本身
		lenLoc, ok3 := instAt[lenVR.ID]
		if !ok3 {
			continue
		}
		lenInst, ok4 := lenLoc.block.Instrs[lenLoc.index].(*nir.ArrLenInst)
		if !ok4 {
			continue
		}
		// 源数组必须是可追踪的变量名（val_ref）
		arrName := o.valueName(lenInst.Arr)
		if arrName == "" {
			continue
		}
		// 收集循环体
		if !loopBackTo(fn, cond.ThenBlock, header) {
			continue
		}
		body := collectLoopBody(fn, cond.ThenBlock, header)
		// 前提：循环体内不得改变该数组的长度（push/pop/remove/重新赋值）
		if bodyMutatesArrayLen(body, arrName) {
			continue
		}
		// 前提：arr.len 所在块必须就是 header（否则它已在别处，无需提升）
		if lenLoc.block != header {
			continue
		}
		// 找 preheader：header 的唯一前驱中，不在循环体里的那个
		pre := findPreheader(fn, header, body)
		if pre == nil {
			continue
		}
		// 关键安全条件：preheader 里不能已经对该数组做过 drop / 重新赋值。
		//
		// 反例（memory/54_grow_array_in_loop）：`for i<n {a.push(i)}` 之后的
		// 第二个循环 `for k < a.len()`，其 preheader 是第一个循环的 exit 块，
		// 该块末尾有 `drop %a` —— 数组本体已释放。把 arr.len 提到那里会读
		// 已释放内存，且生成的 IR 违反 SSA 支配性
		// （"Instruction does not dominate all uses"）。
		if blockInvalidatesArray(pre, arrName) {
			continue
		}
		// preheader 里必须能看到该数组的绑定（val_decl 或 write），否则
		// 数组是在循环体内才建立的 —— 提升无意义且可能越界支配。
		if !blockDefinesArray(pre, arrName) {
			continue
		}
		// 在 preheader 末尾（terminator 之前）插入一份 arr.len，改条件引用
		newVR := &nir.VirtualRegister{ID: o.vrNext}
		o.vrNext++
		newLen := &nir.ArrLenInst{Result: newVR, Arr: lenInst.Arr}
		insertBeforeTerminator(pre, newLen)
		// 条件里的引用改成新 VR
		if cmp.LHS == lenVR {
			cmp.LHS = newVR
		}
		if cmp.RHS == lenVR {
			cmp.RHS = newVR
		}
		// header 里原来的 arr.len 若已无人使用，交给 DCE 回收。
	}
	o.valRefNames = nil
	o.arrLenSrc = nil
}

// bodyMutatesArrayLen 判断循环体是否改变了该数组的长度或身份：
//   - `push` / `pop` / `remove` 调用（NIR 里是 ArrPush/ArrPop/ArrRemove 指令）
//   - 对该数组变量重新赋值（WriteInst/ValDeclInst 名字相同）
//   - 把该数组（或其 ValRef 别名）作为实参传给任何调用：mut 切片形参是
//     by-reference，被调方可能 push/pop，调用方必须每轮重读 len。
func bodyMutatesArrayLen(body []*nir.BasicBlock, arrName string) bool {
	// 收集该数组变量的 ValRef 别名 VR（调用实参通常先 val_ref 再传）。
	aliases := make(map[int]bool)
	for _, b := range body {
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Name == arrName {
				aliases[vr.Result.ID] = true
			}
		}
	}
	usesAlias := func(inst nir.Instruction) bool {
		for _, u := range inst.Uses() {
			if vr, ok := u.(*nir.VirtualRegister); ok && aliases[vr.ID] {
				return true
			}
		}
		return false
	}
	for _, b := range body {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ArrPushInst, *nir.ArrPopInst, *nir.ArrRemoveInst:
				// 无法从指令直接拿到数组名（操作数是 VR），保守：只要循环体里
				// 有任何一个 push/pop/remove，就放弃提升。
				// 代价是「循环里 push 另一个无关数组」时漏优化，安全性优先。
				return true
			case *nir.CallInst, *nir.CallIndirectInst, *nir.StateCallInst:
				if usesAlias(inst) {
					return true
				}
			case *nir.WriteInst:
				if x.Name == arrName {
					return true
				}
			case *nir.ValDeclInst:
				if x.Name == arrName {
					return true
				}
			}
		}
	}
	return false
}

// blockInvalidatesArray 判断块内是否对该数组做了释放或重新赋值
// （释放后再读长度是 UB；重新赋值后原数组已不是同一个）。
func blockInvalidatesArray(b *nir.BasicBlock, arrName string) bool {
	for _, inst := range b.Instrs {
		switch x := inst.(type) {
		case *nir.DropInst:
			if x.VarName == arrName {
				return true
			}
		case *nir.WriteInst:
			if x.Name == arrName {
				return true
			}
		case *nir.ValDeclInst:
			// 同一块内重新声明同名变量：遮蔽了原数组，不能在其之前提升
			if x.Name == arrName {
				return true
			}
		}
	}
	return false
}

// blockDefinesArray 判断块内是否建立了该数组的绑定（val_decl/write）。
func blockDefinesArray(b *nir.BasicBlock, arrName string) bool {
	for _, inst := range b.Instrs {
		switch x := inst.(type) {
		case *nir.ValDeclInst:
			if x.Name == arrName {
				return true
			}
		case *nir.WriteInst:
			if x.Name == arrName {
				return true
			}
		}
	}
	return false
}

// findPreheader 找 header 的 preheader：唯一一个不在循环体里的前驱。
func findPreheader(fn *nir.Function, header *nir.BasicBlock, body []*nir.BasicBlock) *nir.BasicBlock {
	inBody := make(map[*nir.BasicBlock]bool, len(body))
	for _, b := range body {
		inBody[b] = true
	}
	var pre *nir.BasicBlock
	for _, b := range fn.Blocks {
		for _, succ := range successors(b) {
			if succ != header {
				continue
			}
			if inBody[b] || b == header {
				continue
			}
			if pre != nil && pre != b {
				return nil // 多个 preheader：放弃
			}
			pre = b
		}
	}
	return pre
}

// insertBeforeTerminator 把指令插到块末尾（terminator 之前）。
// NIR 的 BasicBlock 用 Instrs + Terminator 分离表示，直接 append 即可。
func insertBeforeTerminator(b *nir.BasicBlock, inst nir.Instruction) {
	b.Instrs = append(b.Instrs, inst)
}

// findICmpInBlock 在块内找到产生该 VR 的 ICmpInst。
func findICmpInBlock(b *nir.BasicBlock, v nir.Value) *nir.ICmpInst {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return nil
	}
	for _, inst := range b.Instrs {
		if ic, ok2 := inst.(*nir.ICmpInst); ok2 && ic.Result != nil && ic.Result.ID == vr.ID {
			return ic
		}
	}
	return nil
}

// isArrLenResult 判断某个 VR 是否由 ArrLenInst 产生。
func isArrLenResult(fn *nir.Function, vrID int) bool {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if al, ok := inst.(*nir.ArrLenInst); ok && al.Result != nil && al.Result.ID == vrID {
				return true
			}
		}
	}
	return false
}

// defVR 返回指令定义的结果 VR（没有则 nil）。
func defVR(inst nir.Instruction) *nir.VirtualRegister {
	if d := inst.Defs(); len(d) > 0 {
		if vr, ok := d[0].(*nir.VirtualRegister); ok {
			return vr
		}
	}
	return nil
}
