package niropt

import (
	"Nsoar/nir"
	"strings"
)

// ============================================================================
// S5 静态边界：守卫事实（guard facts）
//
// 语言要求「证不出越界 → 编译错误」。除了循环归纳变量/填充长度，最常见的
// 可证形态是**显式守卫**：
//
//	if i >= 0 {
//	    if i < xs.len() {
//	        xs[i]          // 这里 0 <= i < len 静态成立
//	    }
//	}
//
// 证明要件：
//   1. 分支条件直接给出 `var < len(arr)`（或 `var <= C` 等）与
//      `var >= 0`（下界）；
//   2. 变量在函数内**从不被写**（stableVars）——否则守卫值与访问值可能不同；
//   3. 访问块被守卫分支的 then 块**支配**（所有路径都经过守卫）。
//
// 事实按「块下标集合」生效，多个守卫（嵌套 >=0 / <len）可叠加。
// 保守方向：只认有符号比较与稳定变量；证不出宁可漏证。
// ============================================================================

// guardFact 一个守卫分支给出的区间事实。
type guardFact struct {
	varName string
	// upperKey 非空：`var < len(该数组表达式)`（数组身份见 arrayKey）。
	upperKey string
	// hasUpperConst/upperConst：`var < upperConst`（常量上界，开区间）。
	hasUpperConst bool
	upperConst    int64
	// hasLower/lower：`var >= lower`。
	hasLower bool
	lower    int64
	// lenKey/lenMin：`len(该数组) >= lenMin`（常量下标证明用；varName 为空）。
	lenKey string
	lenMin int64
	// scope 该事实生效的块下标集合（守卫 then 块支配的块）。
	scope map[int]bool
	// startBlock/startIdx assume 事实在**同块内**从语句之后生效：
	// startBlock 为该块下标，startIdx 为 assume 指令下标；
	// 分支守卫事实 startBlock = -1（目标块从头生效）。
	startBlock int
	startIdx   int
	// blockOnly 非稳定变量/容器的 assume 只能用**同块**事实：从 startIdx 之后、
	// 到该变量下一次写回（writeIdxs）之前有效。跨块无法保证没被改写。
	// 对长度事实（varName 为空）同样适用：writeIdxs 记录会改变长度身份的
	// 指令下标（写回根/索引变量、pop/remove、同键 map.set/del、全局写回）。
	blockOnly bool
	writeIdxs []int
	// scopedByWrite 非稳定变量的**分支守卫**事实：scope 已经过「写回可达」
	// 剔除（nonStableGuardScope），因此允许通过稳定变量检查。见 §S5 守卫。
	scopedByWrite bool
}

// collectGuardFacts 收集函数内的守卫区间事实。
func (o *optimizer) collectGuardFacts(fn *nir.Function) []guardFact {
	if len(fn.Blocks) == 0 || o.stableVars == nil {
		return nil
	}
	dom := computeDominators(fn)
	var out []guardFact
	addFact := func(p guardFact) {
		// 长度下界事实（varName 为空）与变量无关；变量事实要求变量稳定，
		// 或已被标记为「同块 + 写回前有效」（blockOnly），
		// 或作用域已按「写回可达」剔除（scopedByWrite，分支守卫专用）。
		if p.varName != "" && !o.stableVars[p.varName] && !p.blockOnly && !p.scopedByWrite {
			return
		}
		out = append(out, p)
	}
	for _, block := range fn.Blocks {
		cond, ok := block.Terminator.(*nir.CondBranchInst)
		if !ok {
			continue
		}
		cmp, ok := valRefOf(cond.Cond, block)
		if !ok {
			continue
		}
		partials := o.guardFactsFromCmp(cmp)
		tIdx := indexOfBlock(fn, cond.ThenBlock)
		if tIdx < 0 {
			continue
		}
		// 早退守卫：`if cond { return }` ⇒ 后续块里 !cond 成立。
		// 只有 then 分支必然终止（return，或一路 branch 到 return）才可靠：
		// 否则 then 会 fallthrough 到汇合块，而那里 cond 可能为真。
		// 注意：与正向事实相互独立——`k >= len` 的正向事实为空，
		// 但它的否定 `k < len` 正是早退路径需要的。
		if o.blockAlwaysTerminates(fn, tIdx) {
			if eIdx := indexOfBlock(fn, cond.ElseBlock); eIdx >= 0 && eIdx != tIdx {
				negs := o.negatedGuardFacts(cmp)
				if len(negs) > 0 {
					escope := make(map[int]bool)
					for bIdx, ds := range dom {
						if ds[eIdx] {
							escope[bIdx] = true
						}
					}
					for _, p := range negs {
						p.scope = escope
						p.startBlock = -1
						if p.varName != "" && !o.stableVars[p.varName] {
							// 非稳定变量：只在「被守卫块支配且沿途无写回」的块里成立
							alive := o.nonStableGuardScope(fn, eIdx, p.varName, dom)
							if alive == nil {
								continue
							}
							p.scope = alive
							p.scopedByWrite = true
						}
						addFact(p)
					}
				}
			}
		}
		if len(partials) == 0 {
			continue
		}
		scope := make(map[int]bool)
		for bIdx, ds := range dom {
			if ds[tIdx] {
				scope[bIdx] = true
			}
		}
		for _, p := range partials {
			p.scope = scope
			p.startBlock = -1 // 分支事实：目标块从头生效
			if p.varName != "" && !o.stableVars[p.varName] {
				// 非稳定变量（循环计数器等）：守卫事实只在「then 块支配且
				// 从 then 块到该块的所有路径都没有写回该变量」的块里成立。
				alive := o.nonStableGuardScope(fn, tIdx, p.varName, dom)
				if alive == nil {
					continue
				}
				p.scope = alive
				p.scopedByWrite = true
			}
			addFact(p)
		}
	}
	// 编译期契约 `assume(cond)`：同块内从该语句之后生效；支配块内全生效。
	for bi, block := range fn.Blocks {
		for idx, inst := range block.Instrs {
			ai, ok := inst.(*nir.AssumeInst)
			if !ok {
				continue
			}
			cmp, ok := valRefOf(ai.Cond, block)
			if !ok {
				continue
			}
			partials := o.guardFactsFromCmp(cmp)
			if len(partials) == 0 {
				continue
			}
			scope := make(map[int]bool)
			for bIdx, ds := range dom {
				if ds[bi] {
					scope[bIdx] = true
				}
			}
			for _, p := range partials {
				p.scope = scope
				p.startBlock = bi
				p.startIdx = idx
				// 非稳定变量（循环变量/计算下标）：契约只在同块、到写回前有效。
				if p.varName != "" && !o.stableVars[p.varName] {
					p.blockOnly = true
					for j := idx + 1; j < len(block.Instrs); j++ {
						switch w := block.Instrs[j].(type) {
						case *nir.WriteInst:
							if w.Name == p.varName {
								p.writeIdxs = append(p.writeIdxs, j)
							}
						case *nir.ValAddrInst:
							if w.Name == p.varName {
								p.writeIdxs = append(p.writeIdxs, j)
							}
						}
					}
				}
				// 长度事实（`len(arr) >= C`）：容器/索引变量一旦被改写，
				// 契约就不再对访问点的同一表达式成立。保守地只允许在**同块**
				// 且无失效指令之前使用。
				if p.lenKey != "" {
					p.blockOnly = true
					for j := idx + 1; j < len(block.Instrs); j++ {
						if o.invalidatesLenKey(block.Instrs[j], p.lenKey) {
							p.writeIdxs = append(p.writeIdxs, j)
						}
					}
				}
				addFact(p)
			}
		}
	}
	return out
}

// blockWritesVar 该块里是否写回（或取了地址）变量 name。
func blockWritesVar(b *nir.BasicBlock, name string) bool {
	if b == nil {
		return false
	}
	for _, inst := range b.Instrs {
		switch x := inst.(type) {
		case *nir.WriteInst:
			if x.Name == name {
				return true
			}
		case *nir.ValAddrInst:
			if x.Name == name {
				return true
			}
		}
	}
	return false
}

// nonStableGuardScope 非稳定变量（循环计数器等）的分支守卫能成立的块集合。
//
// 分支守卫的事实「进 then 块那一刻 cond 为真」只在 then 块**支配**的块里
// 成立；但它还要求变量在此期间没被写回。做法：
//  1. base = then 块支配的所有块（dom）。
//  2. killed = base 里所有写回该变量的块，以及在 base 内**从它们可达**的块。
//  3. valid = base \ killed。
//
// 为什么这是充分的：若某条从 then 块到 b 的路径上出现写回块 w，则 w 在 base
// 中（b 被 then 块支配 ⇒ 路径上每个块都被 then 块支配），w 可达 b ⇒ b ∈ killed。
// 反之 b ∈ valid 时任何到达路径都没经过写回块，值未变。
// 返回 nil 表示这处守卫对该变量不成立（保守丢弃）。
func (o *optimizer) nonStableGuardScope(fn *nir.Function, startIdx int, varName string, dom map[int]map[int]bool) map[int]bool {
	if startIdx < 0 || startIdx >= len(fn.Blocks) {
		return nil
	}
	base := make(map[int]bool)
	for bIdx, ds := range dom {
		if ds[startIdx] {
			base[bIdx] = true
		}
	}
	killed := make(map[int]bool)
	var queue []int
	for bIdx := range base {
		if bIdx >= 0 && bIdx < len(fn.Blocks) && blockWritesVar(fn.Blocks[bIdx], varName) {
			killed[bIdx] = true
			queue = append(queue, bIdx)
		}
	}
	for len(queue) > 0 {
		b := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if b < 0 || b >= len(fn.Blocks) {
			continue
		}
		for _, s := range successors(fn.Blocks[b]) {
			si := indexOfBlock(fn, s)
			if si < 0 || !base[si] || killed[si] {
				continue
			}
			killed[si] = true
			queue = append(queue, si)
		}
	}
	valid := make(map[int]bool)
	for bIdx := range base {
		if !killed[bIdx] {
			valid[bIdx] = true
		}
	}
	if len(valid) == 0 {
		return nil
	}
	return valid
}

// blockAlwaysTerminates 判断从该块出发的路径是否都直接 return。
// 只沿无条件 branch 追（有界）；遇到条件分支即保守返回 false。
func (o *optimizer) blockAlwaysTerminates(fn *nir.Function, idx int) bool {
	for steps := 0; steps < 64; steps++ {
		if idx < 0 || idx >= len(fn.Blocks) {
			return false
		}
		switch t := fn.Blocks[idx].Terminator.(type) {
		case *nir.ReturnInst:
			return true
		case *nir.BranchInst:
			idx = indexOfBlock(fn, t.Target)
		default:
			return false
		}
	}
	return false
}

// negatedGuardFacts 提取「条件为假」时成立的区间事实。
// 只实现可安全表达的部分；拿不准的一律不产生事实（保守方向）。
//
// 典型形态：`if parts.len() < 3 { r> ... }` 之后访问 parts[1]，
// 需要在后续块里知道 `len(parts) >= 3`。
func (o *optimizer) negatedGuardFacts(cmp *nir.ICmpInst) []guardFact {
	if cmp == nil {
		return nil
	}
	rhsConst, rhsIsConst := cmp.RHS.(*nir.ConstInt)
	lhsConst, lhsIsConst := cmp.LHS.(*nir.ConstInt)
	lhsVar := o.valueName(cmp.LHS)
	lhsLen := o.arrLenKeyOf(cmp.LHS)
	rhsLen := o.arrLenKeyOf(cmp.RHS)
	var out []guardFact
	switch cmp.Cond {
	case "slt": // lhs < rhs 为假 ⇒ lhs >= rhs
		if lhsLen != "" && rhsIsConst {
			// len < C 为假 ⇒ len >= C
			out = append(out, guardFact{lenKey: lhsLen, lenMin: rhsConst.Val})
		}
		if rhsIsConst && lhsVar != "" && lhsLen == "" {
			// i < C 为假 ⇒ i >= C
			out = append(out, guardFact{varName: lhsVar, hasLower: true, lower: rhsConst.Val})
		}
	case "sle": // lhs <= rhs 为假 ⇒ lhs > rhs
		if lhsLen != "" && rhsIsConst {
			// len <= C 为假 ⇒ len >= C+1
			out = append(out, guardFact{lenKey: lhsLen, lenMin: rhsConst.Val + 1})
		}
		if rhsIsConst && lhsVar != "" && lhsLen == "" {
			out = append(out, guardFact{varName: lhsVar, hasLower: true, lower: rhsConst.Val + 1})
		}
	case "sgt": // lhs > rhs 为假 ⇒ lhs <= rhs
		if rhsIsConst && lhsVar != "" && lhsLen == "" {
			// i > C 为假 ⇒ i <= C ⇒ i < C+1
			out = append(out, guardFact{varName: lhsVar, hasUpperConst: true, upperConst: rhsConst.Val + 1})
		}
	case "sge": // lhs >= rhs 为假 ⇒ lhs < rhs
		if rhsIsConst && lhsVar != "" && lhsLen == "" {
			// i >= C 为假 ⇒ i < C
			out = append(out, guardFact{varName: lhsVar, hasUpperConst: true, upperConst: rhsConst.Val})
		}
		if lhsVar != "" && rhsLen != "" {
			// i >= len 为假 ⇒ i < len（早退越界守卫的常见写法）
			out = append(out, guardFact{varName: lhsVar, upperKey: rhsLen})
		}
	case "ne": // lhs != rhs 为假 ⇒ lhs == rhs
		// 长度等式：早退写法 `if parts.len() != 3 { r> ... }`。
		if lhsLen != "" && rhsIsConst {
			out = append(out, guardFact{lenKey: lhsLen, lenMin: rhsConst.Val})
		}
		if rhsLen != "" && lhsIsConst {
			out = append(out, guardFact{lenKey: rhsLen, lenMin: lhsConst.Val})
		}
		if lhsVar != "" && lhsLen == "" && rhsIsConst {
			out = append(out,
				guardFact{varName: lhsVar, hasLower: true, lower: rhsConst.Val},
				guardFact{varName: lhsVar, hasUpperConst: true, upperConst: rhsConst.Val + 1})
		}
		if rhsLen == "" && lhsIsConst {
			if name := o.valueName(cmp.RHS); name != "" {
				out = append(out,
					guardFact{varName: name, hasLower: true, lower: lhsConst.Val},
					guardFact{varName: name, hasUpperConst: true, upperConst: lhsConst.Val + 1})
			}
		}
	}
	return out
}

// guardFactsFromCmp 从单个 icmp 提取区间事实（可能同时给出上下界）。
func (o *optimizer) guardFactsFromCmp(cmp *nir.ICmpInst) []guardFact {
	var out []guardFact
	lhsVar := o.valueName(cmp.LHS)
	rhsVar := o.valueName(cmp.RHS)
	lhsLen := o.arrLenKeyOf(cmp.LHS)
	rhsLen := o.arrLenKeyOf(cmp.RHS)
	addVar := func(name string) *guardFact {
		out = append(out, guardFact{varName: name})
		return &out[len(out)-1]
	}
	switch cmp.Cond {
	case "slt", "sle": // lhs < rhs / lhs <= rhs
		// 常量 < len：`C < len`（slt）⇒ len >= C+1；`C <= len` ⇒ len >= C。
		if rhsLen != "" {
			if ci, ok := cmp.LHS.(*nir.ConstInt); ok {
				out = append(out, guardFact{lenKey: rhsLen, lenMin: ci.Val})
				if cmp.Cond == "slt" {
					out[len(out)-1].lenMin = ci.Val + 1
				}
			}
		}
		if lhsVar != "" {
			f := addVar(lhsVar)
			if rhsLen != "" {
				// 只有**严格**小于才给出上界：`var <= len` 允许 var == len，
				// 那只在界外，不能作为证明。
				if cmp.Cond == "slt" {
					f.upperKey = rhsLen
				}
			} else if ci, ok := cmp.RHS.(*nir.ConstInt); ok {
				f.hasUpperConst = true
				f.upperConst = ci.Val
				if cmp.Cond == "sle" {
					f.upperConst = ci.Val + 1 // var <= C ⇒ var < C+1
				}
			}
		}
	case "sgt", "sge": // lhs > rhs / lhs >= rhs
		// 长度下界：`len > C` ⇒ len >= C+1；`len >= C` ⇒ len >= C。
		if lhsLen != "" {
			if ci, ok := cmp.RHS.(*nir.ConstInt); ok {
				min := ci.Val
				if cmp.Cond == "sgt" {
					min = ci.Val + 1
				}
				out = append(out, guardFact{lenKey: lhsLen, lenMin: min})
			}
		}
		// 反向写法：len(arr) > var ⇒ var < len
		if lhsLen != "" && rhsVar != "" {
			// sgt：var < len；sge：var <= len（不是严格上界）→ 只在 sgt 时采用
			if cmp.Cond == "sgt" {
				f := addVar(rhsVar)
				f.upperKey = lhsLen
			}
		}
		// 下界：var > C / var >= C
		if lhsVar != "" {
			if ci, ok := cmp.RHS.(*nir.ConstInt); ok {
				f := addVar(lhsVar)
				f.hasLower = true
				f.lower = ci.Val
				if cmp.Cond == "sgt" {
					f.lower = ci.Val + 1
				}
			}
		}
	case "eq": // lhs == rhs
		// 长度等式：`len(arr) == C` ⇒ len >= C（常量下标证明足够）。
		if lhsLen != "" {
			if ci, ok := cmp.RHS.(*nir.ConstInt); ok {
				out = append(out, guardFact{lenKey: lhsLen, lenMin: ci.Val})
			}
		}
		if rhsLen != "" {
			if ci, ok := cmp.LHS.(*nir.ConstInt); ok {
				out = append(out, guardFact{lenKey: rhsLen, lenMin: ci.Val})
			}
		}
		// 变量等式：`i == C` ⇒ i >= C 且 i < C+1。
		if lhsVar != "" && lhsLen == "" {
			if ci, ok := cmp.RHS.(*nir.ConstInt); ok {
				f := addVar(lhsVar)
				f.hasLower = true
				f.lower = ci.Val
				f.hasUpperConst = true
				f.upperConst = ci.Val + 1
			}
		}
		if rhsVar != "" && rhsLen == "" {
			if ci, ok := cmp.LHS.(*nir.ConstInt); ok {
				f := addVar(rhsVar)
				f.hasLower = true
				f.lower = ci.Val
				f.hasUpperConst = true
				f.upperConst = ci.Val + 1
			}
		}
	}
	return out
}

// arrLenKeyOf 若 v 是某数组 `.len()` 的结果 VR，返回该数组的表达式键。
// 只读数组形参的 direct ABI（`xs__ln`）同样归一成 `xs`。
func (o *optimizer) arrLenKeyOf(v nir.Value) string {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return ""
	}
	// 长度身份键优先：克隆/全局/Map 值也能与访问点归并（见 lenKeyOf）。
	if key := o.arrLenKeyLen[vr.ID]; key != "" {
		return key
	}
	if n, ok2 := o.valRefNames[vr.ID]; ok2 && strings.HasSuffix(n, "__ln") {
		return strings.TrimSuffix(n, "__ln")
	}
	return ""
}

// guardProvesSafe 用守卫事实证明一次访问在界内。
//
// 需要**同时**有「上界 < len(arr)」与「下界 >= 0」两条事实；缺一不可
// （数组下标是有符号 i64，负数同样越界）。
func (o *optimizer) guardProvesSafe(arr, idx nir.Value, guards []guardFact, blkIdx, instIdx int) bool {
	// factActive 该事实在访问点（块 + 指令下标）是否已生效。
	factActive := func(g guardFact) bool {
		if !g.scope[blkIdx] {
			return false
		}
		if g.blockOnly {
			// 非稳定变量：只在同块、且该变量在访问点之前没有被写回。
			if blkIdx != g.startBlock {
				return false
			}
			for _, w := range g.writeIdxs {
				if w < instIdx {
					return false
				}
			}
		}
		if g.startBlock == blkIdx && instIdx <= g.startIdx {
			return false // assume 语句之前，契约尚未生效
		}
		return true
	}
	arrKey := o.lenKeyOf(arr)
	// 常量下标：只需长度下界守卫（`if xs.len() > 0 { xs[0] }`）。
	if ci, ok := idx.(*nir.ConstInt); ok {
		if ci.Val < 0 || arrKey == "" {
			return false
		}
		for _, g := range guards {
			if g.lenKey == "" || g.lenKey != arrKey || !factActive(g) {
				continue
			}
			if ci.Val < g.lenMin {
				return true
			}
		}
		return false
	}
	name := o.valueName(idx)
	if name == "" {
		return false
	}
	hasLower, hasUpper := false, false
	for _, g := range guards {
		if g.varName != name || !factActive(g) {
			continue
		}
		if g.hasLower && g.lower >= 0 {
			hasLower = true
		}
		if g.upperKey != "" && arrKey != "" && g.upperKey == arrKey {
			hasUpper = true
		}
	}
	return hasLower && hasUpper
}

// computeDominators 计算块级支配集合（dom[b] = 所有支配 b 的块下标，含 b）。
//
// 标准迭代数据流：dom[entry] = {entry}；其余初值全集，迭代到不动点。
// 不可达块（无前驱）只支配自身——对可达访问没有影响。
func computeDominators(fn *nir.Function) map[int]map[int]bool {
	n := len(fn.Blocks)
	idx := make(map[*nir.BasicBlock]int, n)
	for i, b := range fn.Blocks {
		idx[b] = i
	}
	succ := make([][]int, n)
	preds := make([][]int, n)
	for i, b := range fn.Blocks {
		switch t := b.Terminator.(type) {
		case *nir.BranchInst:
			if j, ok := idx[t.Target]; ok {
				succ[i] = append(succ[i], j)
			}
		case *nir.CondBranchInst:
			if j, ok := idx[t.ThenBlock]; ok {
				succ[i] = append(succ[i], j)
			}
			if j, ok := idx[t.ElseBlock]; ok {
				succ[i] = append(succ[i], j)
			}
		}
	}
	for i := 0; i < n; i++ {
		for _, j := range succ[i] {
			preds[j] = append(preds[j], i)
		}
	}
	all := make(map[int]bool, n)
	for i := 0; i < n; i++ {
		all[i] = true
	}
	dom := make([]map[int]bool, n)
	dom[0] = map[int]bool{0: true}
	for i := 1; i < n; i++ {
		d := make(map[int]bool, n)
		for k := range all {
			d[k] = true
		}
		dom[i] = d
	}
	clone := func(m map[int]bool) map[int]bool {
		c := make(map[int]bool, len(m))
		for k := range m {
			c[k] = true
		}
		return c
	}
	changed := true
	for changed {
		changed = false
		for i := 1; i < n; i++ {
			var next map[int]bool
			if len(preds[i]) == 0 {
				next = map[int]bool{i: true}
			} else {
				for k, p := range preds[i] {
					if k == 0 {
						next = clone(dom[p])
					} else {
						for x := range next {
							if !dom[p][x] {
								delete(next, x)
							}
						}
					}
				}
				next[i] = true
			}
			if !sameSet(dom[i], next) {
				dom[i] = next
				changed = true
			}
		}
	}
	out := make(map[int]map[int]bool, n)
	for i := 0; i < n; i++ {
		out[i] = dom[i]
	}
	return out
}

// sameSet 两个块集合是否相同。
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

// invalidatesLenKey 判断一条指令是否会让 assume 的长度事实失效：
//   - 写回/取地址了键里出现的变量（根对象或下标变量 → 表达式指向别的数组）；
//   - pop/remove 该数组（长度缩短，`len >= C` 不再成立）；
//   - map.set/del 同一个键（值数组被替换）；
//   - 全局写回该符号（可能换成更短的数组）；
//   - 把该数组交给任意调用（可能以 mut 形参改动它）。克隆调用除外
//     （只复制，且访问表达式自身就是一次克隆）。
func (o *optimizer) invalidatesLenKey(inst nir.Instruction, key string) bool {
	idents := keyIdents(key)
	switch x := inst.(type) {
	case *nir.WriteInst:
		return idents[x.Name]
	case *nir.ValAddrInst:
		return idents[x.Name]
	case *nir.ArrPopInst:
		return o.lenKeyOf(x.Arr) == key
	case *nir.ArrRemoveInst:
		return o.lenKeyOf(x.Arr) == key
	case *nir.GlobalStoreInst:
		return sameGlobalKey(key, x.Name)
	case *nir.MapSetInst:
		return o.mapElemKey(x.Map, x.Key) == key
	case *nir.MapDelInst:
		return o.mapElemKey(x.Map, x.Key) == key
	case *nir.CallInst:
		return o.callInvalidatesLenKey(x.Func, x.Args, key)
	case *nir.CallIndirectInst:
		return o.callInvalidatesLenKey("", x.Args, key)
	case *nir.StateCallInst:
		return o.callInvalidatesLenKey("", x.Args, key)
	}
	return false
}

// callInvalidatesLenKey 调用是否可能改动 key 指向的数组。
// nsoar_map_set/del 按「map + 常量键」精确判断；克隆是纯复制，不失效；
// 其余调用只要实参里有同一数组就保守地视为可能改动。
func (o *optimizer) callInvalidatesLenKey(fnName string, args []nir.Value, key string) bool {
	if strings.HasPrefix(fnName, "nsoar_clone_desc") {
		return false
	}
	if strings.HasPrefix(fnName, "nsoar_map_set") || strings.HasPrefix(fnName, "nsoar_map_del") {
		if len(args) >= 2 {
			return o.mapElemKey(args[0], args[1]) == key
		}
		return true
	}
	for _, a := range args {
		if o.lenKeyOf(a) == key {
			return true
		}
	}
	return false
}

// sameGlobalKey key 是否就是全局符号 name 的长度身份（含其字段/元素）。
func sameGlobalKey(key, name string) bool {
	prefix := "g:" + name
	if key == prefix {
		return true
	}
	if !strings.HasPrefix(key, prefix) {
		return false
	}
	rest := key[len(prefix):]
	return strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "[")
}

// keyIdents 抽取表达式键里出现的变量名（根对象与下标变量）。
// 保守方向：字段名也会被当作变量名，多失效总比错证明安全。
func keyIdents(key string) map[string]bool {
	out := make(map[string]bool)
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		tok := key[start:end]
		start = -1
		if tok == "" || tok == "g" || tok == "map" || tok == "vr" ||
			tok == "keys" || tok == "values" || tok == "v" {
			return
		}
		if tok[0] >= '0' && tok[0] <= '9' {
			return
		}
		out[tok] = true
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
	}
	flush(len(key))
	return out
}
