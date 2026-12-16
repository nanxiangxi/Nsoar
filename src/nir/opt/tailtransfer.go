package niropt

import (
	"Nsoar/nir"
	"fmt"
)

// ============================================================================
// §9.5 无洞 / 尾段移交证明
//
// 不变量：region 是 append-only 的栈；只允许「尾段移交」——
//
//	transfer/release 的 marker 必须是当前仍然打开的某个 mark；
//	操作把该 mark 及其之上的整段连续尾区一次裁剪，不存在只回收/移交
//	中间对象而留下后续对象（洞）的操作。
//
// 编译器生成的所有 transfer/release 都必须通过本证明。证明失败 = 编译器
// 产生了非法序列（运行时 O(1) 水位模型会被破坏），必须编译错误而不是放行。
//
// 分析只看 NIR3（注入后、状态机 lowering 前）：此时 region.release 已经由
// injector 按 ScopeEnd 发射，region.transfer 由翻译器发射；作用域以
// ScopeBegin/ScopeEnd + MarkSlot 表达。纯静态，零运行时代码。
// ============================================================================

// TailViolation 一条尾段/无洞证明失败。
type TailViolation struct {
	Func   string
	Block  int
	Reason string
}

func (v TailViolation) String() string {
	return fmt.Sprintf("%s bb%d: %s", v.Func, v.Block, v.Reason)
}

// VerifyTailTransfers 验证模块内所有 region.transfer/release 都是尾段操作。
func VerifyTailTransfers(m *nir.Module) []TailViolation {
	if m == nil {
		return nil
	}
	var out []TailViolation
	for _, fn := range m.Functions {
		out = append(out, verifyFnTail(fn)...)
	}
	return out
}

// verifyFnTail 对单个函数做标记栈数据流。
func verifyFnTail(fn *nir.Function) []TailViolation {
	if fn == nil || fn.IsIntrinsic || len(fn.Blocks) == 0 {
		return nil
	}
	var out []TailViolation
	report := func(b *nir.BasicBlock, format string, args ...any) {
		out = append(out, TailViolation{Func: fn.Name, Block: b.ID, Reason: fmt.Sprintf(format, args...)})
	}

	succ := func(b *nir.BasicBlock) []*nir.BasicBlock {
		switch t := b.Terminator.(type) {
		case *nir.BranchInst:
			if t.Target != nil {
				return []*nir.BasicBlock{t.Target}
			}
		case *nir.CondBranchInst:
			var r []*nir.BasicBlock
			if t.ThenBlock != nil {
				r = append(r, t.ThenBlock)
			}
			if t.ElseBlock != nil {
				r = append(r, t.ElseBlock)
			}
			return r
		}
		return nil
	}

	inStacks := make(map[*nir.BasicBlock][]string, len(fn.Blocks))
	reachable := make(map[*nir.BasicBlock]bool, len(fn.Blocks))
	entry := fn.Blocks[0]
	inStacks[entry] = []string{}
	reachable[entry] = true

	// 工作队列：块入栈变化时重新处理其前驱/后继。环形 CFG 用迭代到不动点。
	work := []*nir.BasicBlock{entry}
	queued := map[*nir.BasicBlock]bool{entry: true}
	iterations := 0
	maxIterations := len(fn.Blocks)*4 + 16
	for len(work) > 0 {
		iterations++
		if iterations > maxIterations {
			report(work[0], "mark 栈数据流未收敛（可能存在不可判定的循环边界）")
			break
		}
		b := work[0]
		work = work[1:]
		queued[b] = false

		in := append([]string(nil), inStacks[b]...)
		stack := append([]string(nil), in...)
		vrName := make(map[int]string)
		bad := false

		for _, inst := range b.Instrs {
			switch it := inst.(type) {
			case *nir.ValRefInst:
				if it.Result != nil {
					vrName[it.Result.ID] = it.Name
				}
			case *nir.ScopeBeginInst:
				if it.RegionID > 0 && it.MarkSlot != "" {
					stack = append(stack, it.MarkSlot)
				}
			case *nir.ScopeEndInst:
				if it.NoRelease {
					// drops 已执行；marks 交给随后的 transfer 一次裁剪。
					continue
				}
				if it.Pops == 0 {
					continue
				}
				if it.Pops > len(stack) {
					report(b, "ScopeEnd(%s) 回退 %d 层但标记栈只有 %d 层（无洞证明失败）",
						it.Label, it.Pops, len(stack))
					bad = true
					continue
				}
				// MarkSlots 按内→外顺序；栈顶是内层。逐层核对名字。
				for k := 0; k < it.Pops; k++ {
					if k >= len(it.MarkSlots) {
						report(b, "ScopeEnd(%s) Pops=%d 但 MarkSlots 只有 %d 个",
							it.Label, it.Pops, len(it.MarkSlots))
						bad = true
						break
					}
					want := it.MarkSlots[k]
					got := stack[len(stack)-1-k]
					if want != got {
						report(b, "ScopeEnd(%s) 第 %d 层 marker 期望 %s，实际栈顶为 %s（LIFO 被破坏）",
							it.Label, k, want, got)
						bad = true
					}
				}
				if !bad {
					stack = stack[:len(stack)-it.Pops]
				}
			case *nir.CallInst:
				isTransfer := it.Func == "nsoar_region_transfer"
				isRelease := it.Func == "nsoar_region_release"
				if !isTransfer && !isRelease {
					continue
				}
				if len(it.Args) == 0 {
					report(b, "%s 缺少 marker 实参", it.Func)
					bad = true
					continue
				}
				name := ""
				if vr, ok := it.Args[0].(*nir.VirtualRegister); ok {
					name = vrName[vr.ID]
				}
				if name == "" {
					report(b, "%s 的 marker 不是作用域 mark 变量（无法证明是尾段）", it.Func)
					bad = true
					continue
				}
				idx := -1
				for i := len(stack) - 1; i >= 0; i-- {
					if stack[i] == name {
						idx = i
						break
					}
				}
				if idx < 0 {
					report(b, "%s(%s) 使用了已关闭/失效的 marker（无洞证明失败）", it.Func, name)
					bad = true
					continue
				}
				// 尾段裁剪：移除该 mark 及其之上全部连续段。
				stack = stack[:idx]
			}
		}

		// 返回路径必须把标记栈清空；残留说明有作用域未回退/未移交。
		if _, isRet := b.Terminator.(*nir.ReturnInst); isRet && len(stack) > 0 {
			report(b, "return 时仍有 %d 层未关闭的 region 标记（尾段移交不完整）", len(stack))
		}

		if bad {
			continue
		}
		for _, s := range succ(b) {
			if s == nil {
				continue
			}
			reachable[s] = true
			if prev, ok := inStacks[s]; ok {
				if !sameStack(prev, stack) {
					report(s, "控制流汇合点 mark 栈不一致（%v vs %v）", prev, stack)
					continue
				}
				continue
			}
			inStacks[s] = append([]string(nil), stack...)
			if !queued[s] {
				queued[s] = true
				work = append(work, s)
			}
		}
	}
	// 不可达块不参与证明（死代码不生成运行时效果）。
	_ = reachable
	return out
}

func sameStack(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
