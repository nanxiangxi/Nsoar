package niropt

import "Nsoar/nir"

// ============================================================================
// P6：删除「恒非 nil 数组」的 push 句柄回写
//
// 运行时契约（arena.nsr）：非空数组 push **永不改变句柄**（身份单元不变），
// 只有零值数组（句柄 0）的首次 push 会分配并返回新句柄。因此对编译器已
// 证明「所有定义值都非 nil」的数组变量，`a.push(x)` 之后的 `a = <push结果>`
// 回写是纯空操作，可以删除。
//
// 证明来源与 `proveArrayNonNull` 同一不动点（`analyzeArrayNonNull`），
// 禁止第二套非空推导。
// ============================================================================

func (o *optimizer) eliminateStablePushWritebacks() int {
	n := 0
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		n += eliminateStablePushWritebacksInFn(fn)
	}
	return n
}

func eliminateStablePushWritebacksInFn(fn *nir.Function) int {
	good, valRefName, _ := analyzeArrayNonNull(fn)
	if len(good) == 0 {
		return 0
	}
	type site struct {
		bi, ii int
		inst   nir.Instruction
	}
	uses := make(map[nir.Value][]site)
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			for _, u := range inst.Uses() {
				if u != nil {
					uses[u] = append(uses[u], site{bi, ii, inst})
				}
			}
		}
	}
	remove := make(map[int]map[int]bool)
	count := 0
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			push, ok := inst.(*nir.ArrPushInst)
			if !ok || push.Result == nil {
				continue
			}
			vr, ok := push.Arr.(*nir.VirtualRegister)
			if !ok {
				continue
			}
			name, ok := valRefName[vr.ID]
			if !ok || !good[name] {
				continue
			}
			cons := uses[push.Result]
			if len(cons) != 1 || cons[0].bi != bi || cons[0].ii <= ii {
				continue // 多消费者/跨块/顺序异常：保守保留
			}
			w, ok := cons[0].inst.(*nir.WriteInst)
			if !ok || w.Name != name || w.Val != push.Result {
				continue
			}
			if remove[bi] == nil {
				remove[bi] = make(map[int]bool)
			}
			remove[bi][cons[0].ii] = true
			count++
		}
	}
	if count == 0 {
		return 0
	}
	for bi, b := range fn.Blocks {
		if len(remove[bi]) == 0 {
			continue
		}
		out := make([]nir.Instruction, 0, len(b.Instrs)-len(remove[bi]))
		for ii, inst := range b.Instrs {
			if !remove[bi][ii] {
				out = append(out, inst)
			}
		}
		b.Instrs = out
	}
	return count
}
