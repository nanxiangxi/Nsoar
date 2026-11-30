package niropt

import "Nsoar/nir"

// ============================================================================
// S5 静态边界：未证明访问清单
//
// BCE 只做「证明→标记」，不负责报错。S5 要求「证不出 → 编译错误」，
// 因此需要一份**完整**的未证明访问清单（不是遇到第一个就停），
// 供构建阶段统一报错，也供证明能力补齐时做覆盖率测量。
//
// 只检查 NIR3（降级前）的用户数组访问：
//   - ArrGetInst / ArrSetInst 带 BoundsProven = false 即未证明；
//   - 编译器内部生成的访问（字面量填充、闭包槽、克隆/析构生成函数）由
//     构造点直接置 BoundsProven=true，不会进入清单。
// ============================================================================

// BoundsViolation 一处未证明的数组访问。
type BoundsViolation struct {
	Func  string
	File  string
	Line  int
	IsSet bool
	Index string // 索引值描述（变量名/常量/表达式）
}

// BoundsViolations 返回模块内所有未证明的数组访问（按函数/块顺序）。
func BoundsViolations(m *nir.Module) []BoundsViolation {
	var out []BoundsViolation
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.ArrGetInst:
					if !x.BoundsProven {
						out = append(out, BoundsViolation{Func: fn.Name, File: fn.File,
							Line: m.GetLine(inst), Index: x.Index.String()})
					}
				case *nir.ArrSetInst:
					if !x.BoundsProven {
						out = append(out, BoundsViolation{Func: fn.Name, File: fn.File,
							Line: m.GetLine(inst), IsSet: true, Index: x.Index.String()})
					}
				}
			}
		}
	}
	return out
}
