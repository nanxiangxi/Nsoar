package niropt

import "Nsoar/nir"

// ============================================================================
// S6-1 region 区间元数据的校验与包含判定（纯编译期）。
//
// 设计见 docs/开发流程/内存管理/设计-S6跨region与聚类.md §3：
//   enter(n) = ++bornClock; exit(n) = ++diesClock
//   A 包含 B ⟺ A.Born ≤ B.Born ∧ B.Dies ≤ A.Dies
// 区间只嵌套或不相交（括号序列）。
// ============================================================================

// RegionContains 判断 outer 的生命周期区间是否包含 inner。
// 未知/静态用 ID 表示：0 = 静态（包含一切有限区间），-1 = 未知（永不成立）。
func RegionContains(plan []nir.RegionInfo, outer, inner int) bool {
	if inner == nir.VarRegionUnknown || outer == nir.VarRegionUnknown {
		return false
	}
	if inner == nir.VarRegionStatic {
		// 静态对象只被静态 region 包含。
		return outer == nir.VarRegionStatic
	}
	if outer == nir.VarRegionStatic {
		return true
	}
	if outer <= 0 || inner <= 0 || outer > len(plan) || inner > len(plan) {
		return false
	}
	a, b := plan[outer-1], plan[inner-1]
	return a.Born <= b.Born && b.Dies <= a.Dies
}

// RegionByID 返回 region 元数据（不存在返回 ok=false）。
func RegionByID(plan []nir.RegionInfo, id int) (nir.RegionInfo, bool) {
	if id <= 0 || id > len(plan) {
		return nir.RegionInfo{}, false
	}
	return plan[id-1], true
}

// ValidateRegionPlan 校验一个函数的 region 表。返回空切片表示合法。
//
// 合法条件：
//   - ID = 下标+1（1..N 连续）；
//   - 根 Parent=0，其余 Parent 在 [1, ID)；
//   - 所有区间已回填（Born/Dies > 0）且 Born < Dies；
//   - 父子区间包含；任意两区间嵌套或不相交。
func ValidateRegionPlan(plan []nir.RegionInfo) []string {
	errs := ValidateRegionPlanFast(plan)
	if len(errs) > 0 {
		return errs
	}
	n := len(plan)
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			a, b := plan[i], plan[j]
			nested := (a.Born <= b.Born && b.Dies <= a.Dies) ||
				(b.Born <= a.Born && a.Dies <= b.Dies)
			disjoint := a.Dies < b.Born || b.Dies < a.Born
			if !nested && !disjoint {
				errs = append(errs, "区间既非嵌套也不相交")
			}
		}
	}
	return errs
}

// ValidateRegionPlanFast 只做 O(n) 的结构校验（构建期用）：ID 连续、
// Parent 合法、区间回填、父子包含。DFS 前序编号 + 父子包含已能保证
// 括号区间两两嵌套或不相交（全量校验留给单测）。
func ValidateRegionPlanFast(plan []nir.RegionInfo) []string {
	var errs []string
	n := len(plan)
	for i, r := range plan {
		if r.ID != i+1 {
			errs = append(errs, "RegionID 不连续")
			continue
		}
		if r.Parent < 0 || r.Parent >= r.ID {
			errs = append(errs, "Parent 越界")
		}
		if r.Born <= 0 || r.Dies <= 0 {
			errs = append(errs, "区间未回填")
		} else if r.Born >= r.Dies {
			errs = append(errs, "Born >= Dies")
		}
		if r.Parent > 0 && r.Parent <= n {
			p := plan[r.Parent-1]
			if !(p.Born <= r.Born && r.Dies <= p.Dies) {
				errs = append(errs, "子区间不被父区间包含")
			}
		}
	}
	return errs
}
