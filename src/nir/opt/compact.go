package niropt

import (
	"fmt"
	"sort"

	"Nsoar/nir"
)

// ============================================================================
// S6-5a：compact 安全点提示（MAL §3.6/§9.10）
//
// 只对「单基本块、无挂起、无 direct_load 区间」的函数插入一条
// CompactInst{RegionID: root}：
//   - 安全点 = 根 region 所有值（VarRegion==1）的 SSA 依赖闭包最后使用之后；
//   - 该点之后不再有根 region 的句柄被使用，运行时可以安全压实该 region；
//   - 纯提示：S6-5a 运行时 no-op，不改变句柄/slot/direct_load。
//
// 真实物理压实（搬移 chunk、更新 block_table）需要 compaction-safe 的 mark
// 表示，单列 S6-5b；本 pass 不参与物理决策。
// ============================================================================

// CompactPoint 一条可插入的安全点（诊断用）。
type CompactPoint struct {
	Func     string
	RegionID int
	Block    int
	Index    int
}

// InsertCompactHints 插入 compact 提示，返回插入数量。默认开启；
// NSOAR_REGION_COMPACT=0 回滚，=report 只统计。
func InsertCompactHints(m *nir.Module) []CompactPoint {
	if m == nil {
		return nil
	}
	var out []CompactPoint
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) != 1 || len(fn.RegionPlan) == 0 {
			continue
		}
		if p, ok := compactPointFor(fn); ok {
			out = append(out, p)
		}
	}
	return out
}

// ApplyCompactHints 在安全点插入 CompactInst（从后往前插，避免下标漂移）。
func ApplyCompactHints(m *nir.Module) int {
	points := InsertCompactHints(m)
	sort.Slice(points, func(i, j int) bool {
		if points[i].Block != points[j].Block {
			return points[i].Block > points[j].Block
		}
		return points[i].Index > points[j].Index
	})
	n := 0
	for _, p := range points {
		fn := m.GetFunction(p.Func)
		if fn == nil || p.Block >= len(fn.Blocks) {
			continue
		}
		b := fn.Blocks[p.Block]
		if p.Index < 0 || p.Index >= len(b.Instrs) {
			continue
		}
		inst := &nir.CompactInst{RegionID: p.RegionID}
		pos := p.Index + 1
		b.Instrs = append(b.Instrs, nil)
		copy(b.Instrs[pos+1:], b.Instrs[pos:])
		b.Instrs[pos] = inst
		n++
	}
	return n
}

func compactPointFor(fn *nir.Function) (CompactPoint, bool) {
	b := fn.Blocks[0]
	valRefs := make(map[string]map[int]bool)
	hasRoot := false
	for _, inst := range b.Instrs {
		if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
			if valRefs[vr.Name] == nil {
				valRefs[vr.Name] = make(map[int]bool)
			}
			valRefs[vr.Name][vr.Result.ID] = true
		}
		switch x := inst.(type) {
		case *nir.CallInst:
			if x.Suspend || x.HoistArrLoad {
				return CompactPoint{}, false
			}
		case *nir.ArrGetInst:
			if x.HoistArrLoad {
				return CompactPoint{}, false
			}
		case *nir.ArrSetInst:
			if x.HoistArrLoad {
				return CompactPoint{}, false
			}
		}
	}
	live := make(map[int]bool)
	last := -1
	for name, region := range fn.VarRegion {
		if region != 1 {
			continue
		}
		hasRoot = true
		for id := range valRefs[name] {
			live[id] = true
		}
	}
	if !hasRoot {
		return CompactPoint{}, false
	}
	for ii, inst := range b.Instrs {
		hit := false
		for _, u := range inst.Uses() {
			if vr, ok := u.(*nir.VirtualRegister); ok && live[vr.ID] {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		if ii > last {
			last = ii
		}
		for _, d := range inst.Defs() {
			if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
				live[vr.ID] = true
			}
		}
	}
	// 终结指令若仍使用根 region 值，则块内没有「之后」的安全点。
	if b.Terminator != nil {
		for _, u := range b.Terminator.Uses() {
			if vr, ok := u.(*nir.VirtualRegister); ok && live[vr.ID] {
				return CompactPoint{}, false
			}
		}
	}
	// 无使用或最后使用就是块尾：没有「之后」的安全点。
	if last < 0 || last >= len(b.Instrs)-1 {
		return CompactPoint{}, false
	}
	return CompactPoint{Func: fn.Name, RegionID: 1, Block: 0, Index: last}, true
}

// SummarizeCompactPoints 统计数量。
func SummarizeCompactPoints(ps []CompactPoint) int { return len(ps) }

// FormatCompactPoints 渲染诊断。
func FormatCompactPoints(ps []CompactPoint) string {
	s := ""
	for _, p := range ps {
		s += fmt.Sprintf("  %s region=%d block=%d after=%d\n", p.Func, p.RegionID, p.Block, p.Index)
	}
	return s
}
