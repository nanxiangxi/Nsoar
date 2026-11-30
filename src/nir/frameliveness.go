package nir

// ============================================================================
// 状态机帧 spill 集合计算
//
// v1 曾是「所有值经帧槽往返」。本文件把范围收窄到真正需要的值：
//
//   spill = ∪ liveIn[b]              // 跨基本块存活（含恢复块重放调用的实参）
//         ∪ Alloca/StackAlloc 结果    // 其定义点不产生 SSA 值，必须走槽
//         ∪ 挂起调用的结果 VR         // B 与恢复块 R 各定义一次（文本重复）
//
// 其余 VR 只在**单个基本块内**使用，继续以 SSA 值参与计算——热路径上的
// 算术/字符串拼接不再每步 load/store。
//
// 为什么跨块一律 spill（而不是只 spill 跨挂起点的值）：
// 状态机切分会把续块 C 追加到函数块列表末尾，函数文本顺序不再保证
// 「定义先于使用」；若允许 SSA 跨块，LLVM 会因 dominance/文本顺序报错。
// 单块内 SSA 没有这个约束，而收益主要也来自块内表达式链。
// ============================================================================

// computeSpillSet 返回需要落槽的 VR ID 集合。
func ComputeSpillSet(fn *Function) map[int]bool {
	spill := make(map[int]bool)

	// 1) 跨块存活：所有基本块的 live-in 并集
	liveIn := blockLiveness(fn)
	for _, set := range liveIn {
		for id := range set {
			spill[id] = true
		}
	}

	// 2) 无 SSA 定义点的分配指令 → 必须由入口块写槽
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch it := inst.(type) {
			case *AllocaInst:
				spill[it.Result.ID] = true
			case *StackAllocInst:
				spill[it.Result.ID] = true
			case *StateCallInst:
				if it.Result != nil {
					// 调用在 B 与恢复块 R 各出现一次，共享同一 VR ID
					spill[it.Result.ID] = true
				}
			}
		}
	}
	return spill
}

// blockLiveness 标准块级活跃性分析（use/def，迭代到不动点）。
func blockLiveness(fn *Function) []map[int]bool {
	n := len(fn.Blocks)
	index := make(map[*BasicBlock]int, n)
	for i, b := range fn.Blocks {
		index[b] = i
	}

	use := make([]map[int]bool, n)
	def := make([]map[int]bool, n)
	succ := make([][]int, n)
	for i, b := range fn.Blocks {
		use[i] = make(map[int]bool)
		def[i] = make(map[int]bool)
		for _, inst := range b.Instrs {
			for _, u := range inst.Uses() {
				if vr, ok := u.(*VirtualRegister); ok {
					if !def[i][vr.ID] {
						use[i][vr.ID] = true
					}
				}
			}
			for _, d := range inst.Defs() {
				if vr, ok := d.(*VirtualRegister); ok {
					def[i][vr.ID] = true
				}
			}
		}
		if b.Terminator != nil {
			for _, u := range b.Terminator.Uses() {
				if vr, ok := u.(*VirtualRegister); ok {
					if !def[i][vr.ID] {
						use[i][vr.ID] = true
					}
				}
			}
		}
		switch t := b.Terminator.(type) {
		case *BranchInst:
			if j, ok := index[t.Target]; ok {
				succ[i] = append(succ[i], j)
			}
		case *CondBranchInst:
			if j, ok := index[t.ThenBlock]; ok {
				succ[i] = append(succ[i], j)
			}
			if j, ok := index[t.ElseBlock]; ok {
				succ[i] = append(succ[i], j)
			}
		}
		// 派发块是函数入口：CFG 上连到 start 与所有恢复块
		for _, inst := range b.Instrs {
			if d, ok := inst.(*StateDispatchInst); ok {
				if j, ok := index[d.Start]; ok {
					succ[i] = append(succ[i], j)
				}
				for _, r := range d.Resumes {
					if j, ok := index[r]; ok {
						succ[i] = append(succ[i], j)
					}
				}
			}
		}
	}

	liveOut := make([]map[int]bool, n)
	liveIn := make([]map[int]bool, n)
	for i := range fn.Blocks {
		liveOut[i] = make(map[int]bool)
		liveIn[i] = make(map[int]bool)
	}
	changed := true
	for changed {
		changed = false
		for i := n - 1; i >= 0; i-- {
			out := make(map[int]bool)
			for _, s := range succ[i] {
				for id := range liveIn[s] {
					out[id] = true
				}
			}
			in := make(map[int]bool)
			for id := range use[i] {
				in[id] = true
			}
			for id := range out {
				if !def[i][id] {
					in[id] = true
				}
			}
			if !sameSet(out, liveOut[i]) {
				liveOut[i] = out
				changed = true
			}
			if !sameSet(in, liveIn[i]) {
				liveIn[i] = in
				changed = true
			}
		}
	}
	return liveIn
}

func sameSet(a, b map[int]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}
