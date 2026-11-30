package niropt

import (
	"fmt"
	"sort"
	"strings"

	"Nsoar/nir"
)

// ============================================================================
// S6-4a：region 聚类分析（report-only，不改变生成代码）
//
// 对每个作用域内的 arena 分配变量求 live 区间（定义点 → 最后使用点），
// 按区间重叠关系求连通分量：
//   - 同一个分量内的对象生命周期重叠，必须共用一个 region；
//   - 不同分量在时间上分离，是「拆成独立 region、提前回收」的候选。
//
// 保守方向：RPO 序号只是近似；报告只给统计数据，S6-4b 发射簇级
// mark/release 前必须做 CFG 级（含提前退出/循环回边）复核。
// 设计见 docs/开发流程/内存管理/设计-S6跨region与聚类.md §7。
// ============================================================================

// ClusterReport 一个作用域的聚类分析结果。
type ClusterReport struct {
	Func       string
	Scope      int      // RegionID
	Vars       []string // 候选分配变量
	Components int      // 生命周期重叠的连通分量数
	Splits     int      // 可拆出的独立 region 数（Components-1）
	Fallback   string   // 非空：保守回退原因（不发射簇）
}

// AnalyzeRegionClusters 统计模块内可聚类的 region 作用域。
func AnalyzeRegionClusters(m *nir.Module) []ClusterReport {
	if m == nil {
		return nil
	}
	var out []ClusterReport
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 || len(fn.RegionPlan) == 0 {
			continue
		}
		out = append(out, analyzeClustersInFunction(fn)...)
	}
	return out
}

type varInterval struct {
	name  string
	scope int
	def   int64
	last  int64
	multi bool // 跨多个基本块使用（CFG 级复核前不发射）
	loops bool // 位于含回边的循环结构内
}

func analyzeClustersInFunction(fn *nir.Function) []ClusterReport {
	rank, blocks := rpoBlocks(fn)
	seqOf := func(bi, ii int) int64 { return int64(bi)*1_000_000 + int64(ii) }
	_ = blocks

	defs := make(map[int]nir.Instruction)
	valRef := make(map[int]string)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
					defs[vr.ID] = inst
				}
			}
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				valRef[vr.Result.ID] = vr.Name
			}
		}
	}

	// 候选：ValDecl 绑定的分配结果（数组/结构体/Map/调用），且 origin 是作用域。
	byScope := make(map[int]map[string]*varInterval)
	for _, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			vd, ok := inst.(*nir.ValDeclInst)
			if !ok || vd.Name == "" {
				continue
			}
			scope, ok := fn.VarRegion[vd.Name]
			if !ok || scope <= 0 {
				continue
			}
			vr, ok := vd.Init.(*nir.VirtualRegister)
			if !ok || vr == nil {
				continue
			}
			d := defs[vr.ID]
			if d == nil || !isAllocationDef(d) {
				continue // 视图/形参转手不算独立分配
			}
			if byScope[scope] == nil {
				byScope[scope] = make(map[string]*varInterval)
			}
			byScope[scope][vd.Name] = &varInterval{
				name: vd.Name, scope: scope,
				def: seqOf(rank[b], ii), last: seqOf(rank[b], ii),
			}
		}
	}
	if len(byScope) == 0 {
		return nil
	}

	// 使用点：ValRef 名字 / WriteInst / ValAddrInst；终止指令的 Uses。
	defBlock := make(map[string]int)
	for bi, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vd, ok := inst.(*nir.ValDeclInst); ok {
				defBlock[vd.Name] = bi
			}
		}
	}
	recordUse := func(bi int, seq int64, name string) {
		for _, vars := range byScope {
			if v, ok := vars[name]; ok {
				if seq > v.last {
					v.last = seq
				}
				if defBlock[name] != bi {
					v.multi = true
				}
			}
		}
	}
	recordVR := func(bi int, seq int64, v nir.Value) {
		vr, ok := v.(*nir.VirtualRegister)
		if !ok {
			return
		}
		if name, ok2 := valRef[vr.ID]; ok2 {
			recordUse(bi, seq, name)
		}
	}
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			seq := seqOf(rank[b], ii)
			for _, u := range inst.Uses() {
				recordVR(bi, seq, u)
			}
			switch x := inst.(type) {
			case *nir.WriteInst:
				recordUse(bi, seq, x.Name)
			case *nir.ValAddrInst:
				recordUse(bi, seq, x.Name)
			}
		}
		if b.Terminator != nil {
			seq := seqOf(rank[b], len(b.Instrs)+1)
			for _, u := range b.Terminator.Uses() {
				recordVR(bi, seq, u)
			}
		}
	}
	hasLoop := hasBackEdge(fn)

	var out []ClusterReport
	scopes := make([]int, 0, len(byScope))
	for s := range byScope {
		scopes = append(scopes, s)
	}
	sort.Ints(scopes)
	for _, scope := range scopes {
		var names []string
		var ivs []*varInterval
		for n, v := range byScope[scope] {
			names = append(names, n)
			ivs = append(ivs, v)
		}
		sort.Slice(ivs, func(i, j int) bool { return ivs[i].def < ivs[j].def })
		comps := countOverlapComponents(ivs)
		rep := ClusterReport{
			Func: fn.Name, Scope: scope, Vars: names,
			Components: comps, Splits: comps - 1,
		}
		// 保守回退：落在循环/跨块使用/只有一个对象时不拆。
		for _, v := range ivs {
			if v.multi || hasLoop {
				rep.Fallback = "cfg"
				break
			}
		}
		if comps <= 1 && rep.Fallback == "" {
			rep.Fallback = "single-component"
		}
		out = append(out, rep)
	}
	return out
}

// isAllocationDef 该定义是否创建独立对象（可分配到某个 region）。
func isAllocationDef(d nir.Instruction) bool {
	switch d.(type) {
	case *nir.ArrNewInst, *nir.StructNewInst, *nir.CallInst:
		return true
	}
	return false
}

// countOverlapComponents 按区间重叠求连通分量数。
func countOverlapComponents(ivs []*varInterval) int {
	if len(ivs) == 0 {
		return 0
	}
	comps := 0
	curEnd := int64(-1)
	for _, v := range ivs {
		if curEnd < 0 || v.def > curEnd {
			comps++
			curEnd = v.last
			continue
		}
		if v.last > curEnd {
			curEnd = v.last
		}
	}
	return comps
}

// rpoBlocks 反向后序块编号（用于近似程序顺序）。不可达块排在后面。
func rpoBlocks(fn *nir.Function) (map[*nir.BasicBlock]int, []*nir.BasicBlock) {
	idx := make(map[*nir.BasicBlock]int, len(fn.Blocks))
	for i, b := range fn.Blocks {
		idx[b] = i
	}
	succ := func(b *nir.BasicBlock) []*nir.BasicBlock {
		switch t := b.Terminator.(type) {
		case *nir.BranchInst:
			return []*nir.BasicBlock{t.Target}
		case *nir.CondBranchInst:
			return []*nir.BasicBlock{t.ThenBlock, t.ElseBlock}
		}
		return nil
	}
	seen := make(map[*nir.BasicBlock]bool)
	var post []*nir.BasicBlock
	var dfs func(b *nir.BasicBlock)
	dfs = func(b *nir.BasicBlock) {
		if b == nil || seen[b] {
			return
		}
		seen[b] = true
		for _, s := range succ(b) {
			dfs(s)
		}
		post = append(post, b)
	}
	if len(fn.Blocks) > 0 {
		dfs(fn.Blocks[0])
	}
	for _, b := range fn.Blocks {
		dfs(b)
	}
	rank := make(map[*nir.BasicBlock]int, len(fn.Blocks))
	ordered := make([]*nir.BasicBlock, 0, len(post))
	for i := len(post) - 1; i >= 0; i-- {
		rank[post[i]] = len(ordered)
		ordered = append(ordered, post[i])
	}
	return rank, ordered
}

// hasBackEdge 是否存在回边（循环）——含循环的作用域暂不聚类。
func hasBackEdge(fn *nir.Function) bool {
	rank, _ := rpoBlocks(fn)
	for _, b := range fn.Blocks {
		var succs []*nir.BasicBlock
		switch t := b.Terminator.(type) {
		case *nir.BranchInst:
			succs = []*nir.BasicBlock{t.Target}
		case *nir.CondBranchInst:
			succs = []*nir.BasicBlock{t.ThenBlock, t.ElseBlock}
		}
		for _, s := range succs {
			if s != nil && rank[s] <= rank[b] {
				return true
			}
		}
	}
	return false
}

// SummarizeRegionClusters 统计：可拆簇总数。
func SummarizeRegionClusters(reps []ClusterReport) (scopes, splits int) {
	for _, r := range reps {
		if r.Splits > 0 && r.Fallback == "" {
			splits += r.Splits
		}
		scopes++
	}
	return scopes, splits
}

// FormatRegionClusters 渲染稳定报告。
func FormatRegionClusters(reps []ClusterReport) string {
	sorted := append([]ClusterReport(nil), reps...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Func != sorted[j].Func {
			return sorted[i].Func < sorted[j].Func
		}
		return sorted[i].Scope < sorted[j].Scope
	})
	var b []byte
	for _, r := range sorted {
		b = append(b, fmt.Sprintf("  %s scope=%d vars=%d components=%d splits=%d fallback=%s\n",
			r.Func, r.Scope, len(r.Vars), r.Components, r.Splits, r.Fallback)...)
	}
	return string(b)
}

// ============================================================================
// S6-4b：簇级 mark/release 发射（保守子集）
//
// 仅处理同时满足下列条件的函数（否则完全不改，宁可不优化）：
//   - 单一基本块、无挂起/取消清理/defer；
//   - 函数根作用域里所有 arena 分配都是「继承返回调用」且返回
//     `[]标量` / `[]string`（元素读取不会把 arena 内部指针交出去）；
//   - 块内所有 Arena 分配指令都绑定到这些候选变量（没有游离 arena 临时）；
//   - 所有返回 region 所有者的用户调用都绑定到候选（没有未绑定的继承尾段）；
//   - 候选变量不写回、不取地址、不逃逸（存容器/返回/传参/闭包捕获）。
//
// 在生命周期分量之间插入 nsoar_arena_rewind（pop+push 一层 mark），
// 让早死分量在下一分量分配前回收。默认开启；NSOAR_REGION_CLUSTER=0
// 回滚，=report 只统计不发射。
// ============================================================================

type clusterCand struct {
	name    string
	defIdx  int
	lastIdx int
}

// InsertClusterRewinds 执行 S6-4b 重写，返回改写的函数数。
func InsertClusterRewinds(m *nir.Module) int {
	if m == nil {
		return 0
	}
	n := 0
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) != 1 || len(fn.RegionPlan) == 0 {
			continue
		}
		if insertClusterRewindsInBlock(fn) {
			n++
		}
	}
	return n
}

func insertClusterRewindsInBlock(fn *nir.Function) bool {
	b := fn.Blocks[0]
	defs := make(map[int]nir.Instruction)
	valRefs := make(map[string]map[int]bool)
	for _, inst := range b.Instrs {
		for _, d := range inst.Defs() {
			if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
				defs[vr.ID] = inst
			}
		}
		if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
			if valRefs[vr.Name] == nil {
				valRefs[vr.Name] = make(map[int]bool)
			}
			valRefs[vr.Name][vr.Result.ID] = true
		}
		switch x := inst.(type) {
		case *nir.CallInst:
			if x.Suspend || len(x.CancelDrops) > 0 || strings.Contains(x.Func, "defer") {
				return false
			}
		case *nir.CancelDropsInst:
			return false
		}
	}

	// 候选：根作用域 arena 值，且必须是继承返回调用、类型可安全读取。
	candInit := make(map[int]bool)
	var cands []*clusterCand
	for ii, inst := range b.Instrs {
		vd, ok := inst.(*nir.ValDeclInst)
		if !ok || vd.Name == "" {
			continue
		}
		scope, has := fn.VarRegion[vd.Name]
		if !has || scope <= 0 {
			continue // 静态/未知来源不占作用域 arena
		}
		vr, ok := vd.Init.(*nir.VirtualRegister)
		if !ok || vr == nil {
			return false
		}
		call, ok := defs[vr.ID].(*nir.CallInst)
		if !ok || strings.HasPrefix(call.Func, "nsoar_") || !isClusterableType(call.RetType) {
			return false
		}
		cands = append(cands, &clusterCand{name: vd.Name, defIdx: ii})
		candInit[vr.ID] = true
	}
	if len(cands) < 2 {
		return false
	}

	// 块内所有 arena 分配必须绑定到候选；未绑定的 region 所有者返回值拒绝。
	for _, inst := range b.Instrs {
		switch x := inst.(type) {
		case *nir.ArrNewInst:
			if x.RegionID > 0 && (x.Result == nil || !candInit[x.Result.ID]) {
				return false
			}
		case *nir.StructNewInst:
			if x.RegionID > 0 && (x.Result == nil || !candInit[x.Result.ID]) {
				return false
			}
		case *nir.CallInst:
			if x.Result == nil || candInit[x.Result.ID] {
				continue
			}
			if strings.HasPrefix(x.Func, "nsoar_") {
				continue // 运行时 static/heap 或堆克隆
			}
			if isRegionRetType(x.RetType) {
				return false // 未绑定的潜在 arena 尾段
			}
		}
	}

	// 逐候选：拒绝逃逸/写回，并求 SSA 依赖闭包的最后使用点。
	for _, c := range cands {
		vals := valRefs[c.name]
		isVal := func(v nir.Value) bool {
			vr, ok := v.(*nir.VirtualRegister)
			return ok && vals[vr.ID]
		}
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.WriteInst:
				if x.Name == c.name || isVal(x.Val) {
					return false
				}
			case *nir.ValAddrInst:
				if x.Name == c.name {
					return false
				}
			case *nir.ArrPushInst:
				if isVal(x.Val) {
					return false
				}
			case *nir.ArrSetInst:
				if isVal(x.Val) {
					return false
				}
			case *nir.MapSetInst:
				if isVal(x.Val) {
					return false
				}
			case *nir.StructSetInst:
				if isVal(x.Val) {
					return false
				}
			case *nir.GlobalStoreInst:
				if isVal(x.Val) {
					return false
				}
			case *nir.ReturnInst:
				if isVal(x.Val) {
					return false
				}
			case *nir.CallInst:
				for _, a := range x.Args {
					if isVal(a) {
						return false
					}
				}
			case *nir.CallIndirectInst:
				for _, a := range x.Args {
					if isVal(a) {
						return false
					}
				}
			case *nir.StateCallInst:
				for _, a := range x.Args {
					if isVal(a) {
						return false
					}
				}
			}
		}
		live := make(map[int]bool)
		for id := range vals {
			live[id] = true
		}
		last := c.defIdx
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
		c.lastIdx = last
	}

	// 按区间重叠求分量；在非最后分量结束处插入 rewind。
	sort.Slice(cands, func(i, j int) bool { return cands[i].defIdx < cands[j].defIdx })
	insertAfter := make(map[int]bool)
	curEnd := -1
	compEnd := -1
	flush := func() {
		if compEnd >= 0 {
			insertAfter[compEnd] = true
		}
		compEnd = -1
	}
	for _, c := range cands {
		if curEnd < 0 || c.defIdx > curEnd {
			flush()
			curEnd = c.lastIdx
			compEnd = c.lastIdx
			continue
		}
		if c.lastIdx > curEnd {
			curEnd = c.lastIdx
		}
		if c.lastIdx > compEnd {
			compEnd = c.lastIdx
		}
	}
	flush()
	// 最后一个分量的结束点在作用域收尾，无需 rewind。
	maxEnd := -1
	for _, c := range cands {
		if c.lastIdx > maxEnd {
			maxEnd = c.lastIdx
		}
	}
	delete(insertAfter, maxEnd)
	if len(insertAfter) == 0 {
		return false
	}
	out := make([]nir.Instruction, 0, len(b.Instrs)+len(insertAfter))
	for ii, inst := range b.Instrs {
		out = append(out, inst)
		if insertAfter[ii] {
			out = append(out, &nir.CallInst{Func: "nsoar_arena_rewind", RetType: "void"})
		}
	}
	b.Instrs = out
	return true
}

// isClusterableType 只允许 `[]标量` / `[]string`：元素读取不会把 arena
// 内部指针交给外部（结构体/Map/嵌套容器会）。
func isClusterableType(t string) bool {
	if !strings.HasPrefix(t, "[]") {
		return false
	}
	elem := t[2:]
	return elem == "string" || inlineScalarType(elem)
}

// isRegionRetType 返回类型是否可能是 region 所有者（数组/Map/结构体/枚举）。
func isRegionRetType(t string) bool {
	if t == "" || t == "void" || t == "string" || t == "i8*" {
		return false
	}
	if inlineScalarType(t) {
		return false
	}
	return true
}
