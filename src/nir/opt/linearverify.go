package niropt

import (
	"Nsoar/nir"
	"fmt"
)

// ============================================================================
// L3：NIR 级线性所有权证明
//
// 语义层已经保证每个 Linear token 恰好消费一次；本 pass 在 NIR 上做结构
// 复核，防止翻译/降级路径漏掉消费或把借用视图误登记为拥有者：
//
//   - Linear && !BorrowSlot 的变量必须满足其一：
//       ConsumedByMove（move/捕获/调用方 region）
//       NeedsDrop（析构段存在）
//       NoRelease（无可释放字段，region/栈回收即消费）
//   - NeedsDrop 必须在某个 ScopeEnd.Vars（注入前）或 DropInst（注入后）中出现；
//   - BorrowSlot 不得同时 NeedsDrop（借用不拥有、不释放）。
//
// 纯静态检查，不改变 NIR。
// ============================================================================

// LinearViolation 一条 NIR 线性所有权证明失败。
type LinearViolation struct {
	Func   string
	Block  int
	Reason string
}

func (v LinearViolation) String() string {
	return fmt.Sprintf("%s bb%d: %s", v.Func, v.Block, v.Reason)
}

// VerifyLinearOwnership 在注入前/后的 NIR 上复核线性消费。
func VerifyLinearOwnership(m *nir.Module) []LinearViolation {
	if m == nil {
		return nil
	}
	var out []LinearViolation
	for _, fn := range m.Functions {
		if fn == nil || fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		// 消费集合：ScopeEnd.Vars（注入前）与 DropInst.VarName（注入后）。
		consumed := make(map[string]bool)
		hasDropInst := false
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.ScopeEndInst:
					for _, n := range x.Vars {
						consumed[n] = true
					}
				case *nir.DropInst:
					hasDropInst = true
					consumed[x.VarName] = true
				}
			}
		}
		_ = hasDropInst
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				d, ok := inst.(*nir.ValDeclInst)
				if !ok || !d.Linear {
					continue
				}
				if d.BorrowSlot {
					if d.NeedsDrop {
						out = append(out, LinearViolation{fn.Name, b.ID,
							fmt.Sprintf("借用视图 %s 被登记了析构段（借用不拥有对象）", d.Name)})
					}
					continue
				}
				if d.ConsumedByMove || d.NoRelease {
					continue
				}
				if !d.NeedsDrop {
					out = append(out, LinearViolation{fn.Name, b.ID,
						fmt.Sprintf("线性值 %s 未被消费（无 move/drop/捕获/region 归属）", d.Name)})
					continue
				}
				if !consumed[d.Name] {
					out = append(out, LinearViolation{fn.Name, b.ID,
						fmt.Sprintf("线性值 %s 标记 NeedsDrop 但未出现在任何析构段/ DropInst", d.Name)})
				}
			}
		}
	}
	return out
}
