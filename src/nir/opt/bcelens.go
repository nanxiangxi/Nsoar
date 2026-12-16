package niropt

import "Nsoar/nir"

// ============================================================================
// S5 静态边界：直行 push 长度（单块顺序分析）
//
// `val mut a := []i64{}; a.push(1); a[0]` 是最常见的「先构造、再按下标读」
// 形态。函数级常量长度事实（collectConstArrayLens）只记录创建点长度 0，看不到
// push；填充循环由 collectFillFacts 处理。这里补**同一基本块内、顺序执行**的
// push 计数：块内没有控制流汇合，逐条模拟即可得到访问点的精确长度。
//
// 只分析入口块（块 0）：其它块可能有多个前驱，进入长度未知，模拟不安全。
// 任何可能改变长度的操作（pop/remove/取地址/写回未知值）都让该数组降级为
// 「长度未知」，宁可漏证不可错证。
// ============================================================================

// proveSequentialPushLens 在入口块内按顺序维护数组长度并标记常量下标访问。
func (o *optimizer) proveSequentialPushLens(fn *nir.Function) {
	if len(fn.Blocks) == 0 {
		return
	}
	b := fn.Blocks[0]
	// 入口块若被回边指向（循环/重入），顺序模拟不成立。
	for _, blk := range fn.Blocks {
		switch t := blk.Terminator.(type) {
		case *nir.BranchInst:
			if t.Target == b {
				return
			}
		case *nir.CondBranchInst:
			if t.ThenBlock == b || t.ElseBlock == b {
				return
			}
		}
	}
	lens := make(map[string]int64) // 变量名 → 当前长度
	vrLens := make(map[int]int64)  // 值 VR → 当前长度
	stateLen := func(v nir.Value) (int64, bool) {
		if vr, ok := v.(*nir.VirtualRegister); ok {
			if n, ok2 := vrLens[vr.ID]; ok2 {
				return n, true
			}
			if nm := o.valRefNames[vr.ID]; nm != "" {
				if n, ok2 := lens[nm]; ok2 {
					return n, true
				}
			}
		}
		return 0, false
	}
	nameOf := func(v nir.Value) string {
		if vr, ok := v.(*nir.VirtualRegister); ok {
			return o.valRefNames[vr.ID]
		}
		return ""
	}
	for _, inst := range b.Instrs {
		switch x := inst.(type) {
		case *nir.ArrNewInst:
			if x.Result != nil {
				if ci, ok := x.Size.(*nir.ConstInt); ok {
					vrLens[x.Result.ID] = ci.Val
				}
			}
		case *nir.ValDeclInst:
			if x.Name == "" {
				continue
			}
			if vr, ok := x.Init.(*nir.VirtualRegister); ok {
				if n, ok2 := stateLen(vr); ok2 && o.bindableArrayLen(fn, x.Name, x.IsMut) {
					lens[x.Name] = n
					continue
				}
			}
			delete(lens, x.Name)
		case *nir.WriteInst:
			if x.Name == "" {
				continue
			}
			if n, ok2 := stateLen(x.Val); ok2 {
				lens[x.Name] = n
			} else {
				delete(lens, x.Name)
			}
		case *nir.ValAddrInst:
			// 取地址 = 可能被间接改写（mut 借用实参）→ 长度未知。
			delete(lens, x.Name)
		case *nir.ArrPushInst:
			if nm := nameOf(x.Arr); nm != "" {
				if n, ok2 := lens[nm]; ok2 {
					lens[nm] = n + 1
					if x.Result != nil {
						// push 返回新数组并写回原变量（`write %a, %v`）：
						// 写回值就是同一数组，长度事实必须跟着走。
						vrLens[x.Result.ID] = n + 1
					}
				}
			}
		case *nir.ArrPopInst:
			if nm := nameOf(x.Arr); nm != "" {
				if n, ok2 := lens[nm]; ok2 && n > 0 {
					lens[nm] = n - 1
					if x.Result != nil {
						vrLens[x.Result.ID] = n - 1
					}
				} else {
					delete(lens, nm)
				}
			}
		case *nir.ArrRemoveInst:
			// remove 使长度减 1，但元素前移；常量下标的界仍可用减 1 后的长度。
			if nm := nameOf(x.Arr); nm != "" {
				if n, ok2 := lens[nm]; ok2 && n > 0 {
					lens[nm] = n - 1
					if x.Result != nil {
						vrLens[x.Result.ID] = n - 1
					}
				} else {
					delete(lens, nm)
				}
			}
		case *nir.ArrGetInst:
			o.checkSeqConstIndex(x.Arr, x.Index, stateLen, x)
		case *nir.ArrSetInst:
			o.checkSeqConstIndex(x.Arr, x.Index, stateLen, x)
		}
	}
}

// checkSeqConstIndex 常量下标 + 直行长度已知 → 标记已证明。
func (o *optimizer) checkSeqConstIndex(arr, idx nir.Value,
	stateLen func(nir.Value) (int64, bool), inst nir.Instruction) {
	ci, ok := idx.(*nir.ConstInt)
	if !ok || ci.BigVal != "" {
		return
	}
	n, ok2 := stateLen(arr)
	if !ok2 || ci.Val < 0 || ci.Val >= n {
		return
	}
	switch x := inst.(type) {
	case *nir.ArrGetInst:
		x.BoundsProven = true
	case *nir.ArrSetInst:
		x.BoundsProven = true
	}
}
