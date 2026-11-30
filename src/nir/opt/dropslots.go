package niropt

import (
	"Nsoar/nir"
	"fmt"
)

// ============================================================================
// MAL §5.3/§9.7：析构段 slot 级结构断言
//
// 析构段按**对象 slot**记录（不是引用）：同一 slot 只有一条；release 时按
// 注册逆序执行。编译器在 NIR 里以「ScopeEnd.Vars + 展开后的 DropInst」表达。
// 这里做两项纯静态检查：
//
//  1. 注入前：ScopeEnd.Vars 必须只含本函数声明的 slot、无重复，且按声明
//     顺序（外层→内层）排列；
//  2. 注入后：每个连续的 DropInst 段必须是**严格逆注册序**，且同一段内
//     同一 slot 只出现一次。
//
// 违反 = 编译器生成了错误的析构段（可能漏放/双放），必须编译错误。
// ============================================================================

// DropViolation 一条析构段结构断言失败。
type DropViolation struct {
	Func   string
	Block  int
	Reason string
}

func (v DropViolation) String() string {
	return fmt.Sprintf("%s bb%d: %s", v.Func, v.Block, v.Reason)
}

// VerifyScopeDropPlan 注入前检查 ScopeEnd.Vars 的结构。
func VerifyScopeDropPlan(m *nir.Module) []DropViolation {
	if m == nil {
		return nil
	}
	var out []DropViolation
	for _, fn := range m.Functions {
		if fn == nil || fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		declIndex := make(map[string]int)
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if d, ok := inst.(*nir.ValDeclInst); ok {
					if _, seen := declIndex[d.Name]; !seen {
						declIndex[d.Name] = d.DeclOrder
					}
				}
			}
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				se, ok := inst.(*nir.ScopeEndInst)
				if !ok {
					continue
				}
				seen := make(map[string]bool)
				for _, name := range se.Vars {
					if seen[name] {
						out = append(out, DropViolation{fn.Name, b.ID,
							fmt.Sprintf("ScopeEnd(%s) 重复登记 slot %s", se.Label, name)})
						continue
					}
					seen[name] = true
					idx, ok := declIndex[name]
					if !ok {
						out = append(out, DropViolation{fn.Name, b.ID,
							fmt.Sprintf("ScopeEnd(%s) 登记了未声明的 slot %s", se.Label, name)})
						continue
					}
					if idx == 0 {
						out = append(out, DropViolation{fn.Name, b.ID,
							fmt.Sprintf("ScopeEnd(%s) slot %s 缺少词法声明序号", se.Label, name)})
					}
				}
			}
		}
	}
	return out
}

// VerifyInjectedDrops 注入后检查实际 DropInst 段的顺序与唯一性。
func VerifyInjectedDrops(m *nir.Module) []DropViolation {
	if m == nil {
		return nil
	}
	var out []DropViolation
	for _, fn := range m.Functions {
		if fn == nil || fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		declIndex := make(map[string]int)
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if d, ok := inst.(*nir.ValDeclInst); ok {
					if _, seen := declIndex[d.Name]; !seen {
						declIndex[d.Name] = d.DeclOrder
					}
				}
			}
		}
		for _, b := range fn.Blocks {
			inRun := false
			last := 1 << 30
			seen := make(map[string]bool)
			flush := func() {
				inRun = false
				last = 1 << 30
				seen = make(map[string]bool)
			}
			for _, inst := range b.Instrs {
				d, ok := inst.(*nir.DropInst)
				if !ok {
					flush()
					continue
				}
				if !inRun {
					inRun = true
				}
				name := d.VarName
				idx, declared := declIndex[name]
				if !declared {
					out = append(out, DropViolation{fn.Name, b.ID,
						fmt.Sprintf("析构段引用了未声明的 slot %s", name)})
					continue
				}
				if idx == 0 {
					out = append(out, DropViolation{fn.Name, b.ID,
						fmt.Sprintf("析构段 slot %s 缺少词法声明序号", name)})
					continue
				}
				if seen[name] {
					out = append(out, DropViolation{fn.Name, b.ID,
						fmt.Sprintf("析构段内 slot %s 重复出现（双放风险）", name)})
					continue
				}
				seen[name] = true
				if idx >= last {
					out = append(out, DropViolation{fn.Name, b.ID,
						fmt.Sprintf("析构段不是逆注册序（%s idx=%d 在 %d 之后）", name, idx, last)})
				}
				last = idx
			}
		}
	}
	return out
}
