package niropt

import (
	"fmt"
	"sort"
	"strings"

	"Nsoar/core"
	"Nsoar/nir"
)

// ============================================================================
// S6-3a：借用视图克隆候选分析（report-only，不改变生成代码）
//
// 编译器在 `val x := host[i]` / `host.field` 处，若宿主可能被修改、或语义层
// 未判定「宿主只读」，会发射 nsoar_clone_desc 深拷贝。S6-3 的目标是：当
//   - 宿主 origin region 包含 x 的声明作用域（区间包含证明），
//   - 宿主在绑定后到 x 最后使用前未被改写，
//   - x 不逃逸（不存容器/不返回/不传参/不取地址），
//   - 克隆描述不含嵌套容器（深拷贝才需要的字段），
// 时省略这次克隆。
//
// 默认执行 ElideProvenViewClones（删除已证明安全的克隆）；
// NSOAR_REGION_ZEROCOPY=report 只统计，=0 回滚。
// 设计见 设计-S6跨region与聚类.md §6。
// ============================================================================

// ViewCloneFinding 一个借用视图克隆候选的判定。
type ViewCloneFinding struct {
	Func      string
	Var       string
	Source    int // 宿主 origin region
	DeclScope int // 视图变量声明作用域
	Owned     bool
	Verdict   RegionVerdict
	Reason    string
}

// AnalyzeViewClones 统计模块内的借用视图克隆候选。
func AnalyzeViewClones(m *nir.Module) []ViewCloneFinding {
	if m == nil {
		return nil
	}
	var out []ViewCloneFinding
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 || len(fn.RegionPlan) == 0 {
			continue
		}
		fs, _ := analyzeViewClonesInFunction(fn)
		out = append(out, fs...)
	}
	return out
}

// viewEdit 一条可安全执行的零拷贝重写：ValDecl 改为直接绑定视图，
// 删除克隆链，并把变量从所有 drop/取消清理列表中移除。
type viewEdit struct {
	fn     *nir.Function
	decl   *nir.ValDeclInst
	name   string
	view   nir.Value
	clones []*nir.CallInst
}

func analyzeViewClonesInFunction(fn *nir.Function) ([]ViewCloneFinding, []viewEdit) {
	c := &regionProofCtx{
		fn:     fn,
		defs:   make(map[int]nir.Instruction),
		names:  make(map[int]string),
		initVR: make(map[int]string),
		plan:   fn.RegionPlan,
		vars:   fn.VarRegion,
	}
	// name → 该变量的 ValRef 结果 VR 集合（用于识别 x 的使用点）。
	nameVRs := make(map[string]map[int]bool)
	declCount := make(map[string]int)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
					c.defs[vr.ID] = inst
				}
			}
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				c.names[vr.Result.ID] = vr.Name
				if nameVRs[vr.Name] == nil {
					nameVRs[vr.Name] = make(map[int]bool)
				}
				nameVRs[vr.Name][vr.Result.ID] = true
			}
			if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name != "" {
				declCount[vd.Name]++
				if vr, ok := vd.Init.(*nir.VirtualRegister); ok && vr != nil {
					c.initVR[vr.ID] = vd.Name
				}
			}
		}
	}
	owned := make(map[string]bool)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if se, ok := inst.(*nir.ScopeEndInst); ok {
				for _, v := range se.Vars {
					owned[v] = true
				}
			}
		}
	}
	var edits []viewEdit

	var out []ViewCloneFinding
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			vd, ok := inst.(*nir.ValDeclInst)
			if !ok || vd.Name == "" {
				continue
			}
			initVR, ok := vd.Init.(*nir.VirtualRegister)
			if !ok || initVR == nil {
				continue
			}
			call, ok := c.defs[initVR.ID].(*nir.CallInst)
			if !ok || !strings.HasPrefix(call.Func, "nsoar_clone_desc") || len(call.Args) == 0 {
				continue // 不是声明处的克隆
			}
			viewVR, ok := call.Args[0].(*nir.VirtualRegister)
			if !ok || viewVR == nil {
				continue
			}
			// 声明路径可能叠加多次克隆（已知重复克隆）：沿克隆链回溯到
			// 真正的视图定义，否则会把候选漏掉。
			chain := []*nir.CallInst{call}
			for {
				inner, ok := c.defs[viewVR.ID].(*nir.CallInst)
				if !ok || !strings.HasPrefix(inner.Func, "nsoar_clone_desc") || len(inner.Args) == 0 {
					break
				}
				next, ok := inner.Args[0].(*nir.VirtualRegister)
				if !ok || next == nil {
					break
				}
				chain = append(chain, inner)
				viewVR = next
			}
			if !isViewDef(c.defs[viewVR.ID]) {
				continue // 只分析借用视图（下标/字段/Map 取值）
			}
			f := ViewCloneFinding{Func: fn.Name, Var: vd.Name}
			f.Source = c.hostOriginOf(viewVR)
			f.DeclScope = fn.VarScope[vd.Name]
			f.Owned = owned[vd.Name]
			if declCount[vd.Name] > 1 {
				f.Verdict, f.Reason = RegionVerdictRefuted, "shadowed"
				out = append(out, f)
				continue
			}
			if f.Source == nir.VarRegionUnknown || f.DeclScope <= 0 {
				f.Verdict, f.Reason = RegionVerdictUnknown, "containment"
				out = append(out, f)
				continue
			}
			if !RegionContains(fn.RegionPlan, f.Source, f.DeclScope) {
				f.Verdict, f.Reason = RegionVerdictRefuted, "containment"
				out = append(out, f)
				continue
			}
			if cloneNeedsDeepCopy(call) {
				f.Verdict, f.Reason = RegionVerdictRefuted, "deep-copy-needed"
				out = append(out, f)
				continue
			}
			hostName := c.baseNameOf(viewVR)
			if hostName == "" {
				f.Verdict, f.Reason = RegionVerdictUnknown, "host-unknown"
				out = append(out, f)
				continue
			}
			// 逃逸扫描的边界是「视图读取」本身：克隆链与 ValDecl 都是绑定
			// 的一部分，不属于绑定前的宿主使用。
			vbi, vii := instPosition(fn, c.defs[viewVR.ID])
			if vbi < 0 {
				f.Verdict, f.Reason = RegionVerdictUnknown, "host-unknown"
				out = append(out, f)
				continue
			}
			if c.hostEscapedBefore(fn, hostName, nameVRs, vbi, vii) {
				f.Verdict, f.Reason = RegionVerdictRefuted, "host-escaped"
				out = append(out, f)
				continue
			}
			use := c.classifyViewUses(fn, vd.Name, nameVRs, bi, ii)
			if use.escape {
				f.Verdict, f.Reason = RegionVerdictRefuted, "escape"
				out = append(out, f)
				continue
			}
			if use.mutation {
				f.Verdict, f.Reason = RegionVerdictRefuted, "view-mutated"
				out = append(out, f)
				continue
			}
			if use.cfg {
				f.Verdict, f.Reason = RegionVerdictUnknown, "cfg"
				out = append(out, f)
				continue
			}
			if c.hostMutatedBetween(fn, hostName, nameVRs, bi, ii, use.lastBlock, use.lastIdx) {
				f.Verdict, f.Reason = RegionVerdictRefuted, "host-mutated"
				out = append(out, f)
				continue
			}
			// 静态宿主的视图若跨调用/safe point 使用，别的任务/别名可能改写
			// 它（观察语义会变）——当前保守拒绝。
			if f.Source == nir.VarRegionStatic && use.call {
				f.Verdict, f.Reason = RegionVerdictRefuted, "concurrent-alias"
				out = append(out, f)
				continue
			}
			f.Verdict, f.Reason = RegionVerdictProven, "readonly-view"
			if f.Owned {
				f.Reason = "readonly-view+drop"
			}
			out = append(out, f)
			edits = append(edits, viewEdit{fn: fn, decl: vd, name: vd.Name,
				view: viewVR, clones: chain})
		}
	}
	return out, edits
}

// isViewDef 该定义是否是借用视图（元素/字段/Map 取值）。
func isViewDef(d nir.Instruction) bool {
	switch d.(type) {
	case *nir.ArrGetInst, *nir.StructGetInst, *nir.MapGetInst:
		return true
	}
	return false
}

// instPosition 返回指令在函数内的 (块, 块内下标)；找不到返回 (-1,-1)。
func instPosition(fn *nir.Function, target nir.Instruction) (int, int) {
	if target == nil {
		return -1, -1
	}
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			if inst == target {
				return bi, ii
			}
		}
	}
	return -1, -1
}

// cloneNeedsDeepCopy 克隆描述是否需要深拷贝（含数组/Map/枚举/用户析构/
// 递归引用）。desc 为 "@N-" 时真实结构在第二实参（片段表）里。
// 只有「标量/字符串/全标量结构体」的克隆才可能安全地退化为视图。
func cloneNeedsDeepCopy(call *nir.CallInst) bool {
	if len(call.Args) >= 2 {
		if cd, ok := call.Args[1].(*nir.ConstDesc); ok {
			// §8 D2：结构树直接判定（与字符串文法等价）。
			return cd.Type == nil || descTypeNeedsDeepCopy(cd.Type, map[*core.DropType]bool{})
		}
	}
	desc, table := "", ""
	if len(call.Args) >= 2 {
		if s, ok := call.Args[1].(*nir.ConstCString); ok {
			desc = s.Val
		}
	}
	if len(call.Args) >= 3 {
		if s, ok := call.Args[2].(*nir.ConstCString); ok {
			table = s.Val
		}
	}
	if strings.Contains(desc, "@") {
		desc = table
	}
	// 'a'/'A' 数组、'm' Map、'T' 枚举、'D' 用户析构、'@' 仍无法展开 → 深拷贝。
	return strings.ContainsAny(desc, "aAmTD@")
}

// descTypeNeedsDeepCopy 结构描述是否要求深拷贝：容器/枚举/用户析构任意
// 可达即真；结构体递归看字段（seen 防环）。
func descTypeNeedsDeepCopy(dt *core.DropType, seen map[*core.DropType]bool) bool {
	if dt == nil || seen[dt] {
		return false
	}
	seen[dt] = true
	switch dt.Kind {
	case core.DescArray, core.DescMap, core.DescEnum, core.DescUser:
		return true
	case core.DescStruct:
		for _, f := range dt.Fields {
			if descTypeNeedsDeepCopy(f, seen) {
				return true
			}
		}
	}
	return false
}

// baseNameOf 沿视图链回溯到宿主变量名（用于宿主改写扫描）。
func (c *regionProofCtx) baseNameOf(v nir.Value) string {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return ""
	}
	if name, ok := c.names[vr.ID]; ok {
		return name
	}
	if d := c.defs[vr.ID]; d != nil {
		switch x := d.(type) {
		case *nir.ArrGetInst:
			return c.baseNameOf(x.Arr)
		case *nir.StructGetInst:
			return c.baseNameOf(x.Obj)
		case *nir.MapGetInst:
			return c.baseNameOf(x.Map)
		}
	}
	return ""
}

// viewUseInfo 视图变量的使用分类。
type viewUseInfo struct {
	escape    bool // 存容器/返回/传参/取地址/写别的变量
	mutation  bool // 写穿视图/对视图容器 push 等
	cfg       bool // 跨基本块使用
	call      bool // 绑定到使用之间出现过调用（静态宿主需保守拒绝）
	lastBlock int
	lastIdx   int
}

// classifyViewUses 扫描变量 name 的全部使用点。
func (c *regionProofCtx) classifyViewUses(fn *nir.Function, name string, nameVRs map[string]map[int]bool, defBlock, defIdx int) viewUseInfo {
	info := viewUseInfo{lastBlock: defBlock, lastIdx: defIdx}
	vals := nameVRs[name]
	isVal := func(v nir.Value) bool {
		vr, ok := v.(*nir.VirtualRegister)
		return ok && vals[vr.ID]
	}
	// 投影（b.x / b[i]）是视图存储本身：读它延长生命周期，写它 = 改写视图。
	isProj := func(v nir.Value) bool { return c.baseNameOf(v) == name }
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			used := false
			for _, u := range inst.Uses() {
				if isVal(u) || isProj(u) {
					used = true
					break
				}
			}
			if !used {
				// 直接按名字写的两条指令。
				switch x := inst.(type) {
				case *nir.WriteInst:
					if x.Name == name {
						used = true
						info.mutation = true
					}
				case *nir.ValAddrInst:
					if x.Name == name {
						used = true
						info.escape = true
					}
				}
			}
			if !used {
				continue
			}
			if bi != defBlock {
				info.cfg = true
			}
			if bi > info.lastBlock || (bi == info.lastBlock && ii > info.lastIdx) {
				info.lastBlock, info.lastIdx = bi, ii
			}
			switch x := inst.(type) {
			case *nir.ArrPushInst:
				if isVal(x.Val) {
					info.escape = true
				}
				if isProj(x.Arr) {
					info.mutation = true
				}
			case *nir.ArrSetInst:
				if isVal(x.Val) {
					info.escape = true
				}
				if isProj(x.Arr) {
					info.mutation = true
				}
			case *nir.MapSetInst:
				if isVal(x.Val) {
					info.escape = true
				}
				if isProj(x.Map) {
					info.mutation = true
				}
			case *nir.StructSetInst:
				if isVal(x.Val) {
					info.escape = true
				}
				if isProj(x.Obj) {
					info.mutation = true
				}
			case *nir.GlobalStoreInst:
				if isVal(x.Val) || isProj(x.Val) {
					info.escape = true
				}
			case *nir.ReturnInst:
				if isVal(x.Val) || isProj(x.Val) {
					info.escape = true
				}
			case *nir.CallInst:
				info.call = true
				for _, a := range x.Args {
					if isVal(a) {
						info.escape = true
					}
				}
			case *nir.CallIndirectInst:
				info.call = true
				for _, a := range x.Args {
					if isVal(a) {
						info.escape = true
					}
				}
			case *nir.StateCallInst:
				info.call = true
				for _, a := range x.Args {
					if isVal(a) {
						info.escape = true
					}
				}
			case *nir.ArrPopInst:
				if isProj(x.Arr) {
					info.mutation = true
				}
			case *nir.ArrRemoveInst:
				if isProj(x.Arr) {
					info.mutation = true
				}
			case *nir.MapDelInst:
				if isProj(x.Map) {
					info.mutation = true
				}
			case *nir.WriteInst:
				if x.Name == name {
					info.mutation = true
				}
				if isVal(x.Val) {
					info.escape = true // 写进别的变量 = 视图别名逃逸
				}
			case *nir.ValDeclInst:
				if isVal(x.Init) {
					info.escape = true // val c := b（值语义复制/别名）
				}
			}
		}
	}
	// 绑定到最后使用之间只要出现过调用，静态宿主就可能被别的任务/别名改写。
	if info.lastBlock == defBlock && defBlock < len(fn.Blocks) {
		b := fn.Blocks[defBlock]
		for ii := defIdx + 1; ii <= info.lastIdx && ii < len(b.Instrs); ii++ {
			switch b.Instrs[ii].(type) {
			case *nir.CallInst, *nir.CallIndirectInst, *nir.StateCallInst:
				info.call = true
			}
		}
	}
	return info
}

// hostEscapedBefore 绑定之前宿主是否已经逃逸（存入容器/全局、返回、
// 传参、取地址、写进别的变量、或出现无法识别的使用）。
//
// 若宿主在绑定前已经逃逸，外部别名可能在之后改写它，零拷贝视图会观察到
// 与深拷贝不同的值——必须拒绝。绑定前的就地 push/set 是允许的。
func (c *regionProofCtx) hostEscapedBefore(fn *nir.Function, host string, nameVRs map[string]map[int]bool, defBlock, defIdx int) bool {
	vals := nameVRs[host]
	if len(vals) == 0 {
		return true
	}
	touches := func(v nir.Value) bool {
		vr, ok := v.(*nir.VirtualRegister)
		return ok && vals[vr.ID]
	}
	// 投影（a[0] / a[0].x / m[k]）也属于 host 的存储：作为值交出 = 逃逸。
	proj := func(v nir.Value) bool { return c.baseNameOf(v) == host }
	usesHost := func(inst nir.Instruction) bool {
		for _, u := range inst.Uses() {
			if touches(u) || proj(u) {
				return true
			}
		}
		return false
	}
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			if bi == defBlock && ii >= defIdx {
				continue // 绑定之后（跨块为保守近似）
			}
			if !usesHost(inst) {
				continue
			}
			switch x := inst.(type) {
			case *nir.ArrGetInst, *nir.ArrLenInst, *nir.StructGetInst,
				*nir.MapGetInst, *nir.MapKeysInst, *nir.MapValuesInst:
				// 只读使用。
			case *nir.ArrPushInst:
				if proj(x.Val) {
					return true
				}
			case *nir.ArrSetInst:
				if proj(x.Val) {
					return true
				}
			case *nir.MapSetInst:
				if proj(x.Val) {
					return true
				}
			case *nir.StructSetInst:
				if proj(x.Val) {
					return true
				}
			case *nir.ArrPopInst, *nir.ArrRemoveInst, *nir.MapDelInst:
				// 绑定前的就地修改：允许。
			case *nir.WriteInst:
				if x.Name != host {
					return true // 写进别的变量 = 别名逃逸
				}
			case *nir.GlobalStoreInst, *nir.ReturnInst, *nir.ValAddrInst:
				return true
			case *nir.CallInst, *nir.CallIndirectInst, *nir.StateCallInst:
				return true
			default:
				return true // 无法识别的使用：保守拒绝
			}
		}
	}
	return false
}

// hostMutatedBetween 视图绑定到其最后使用之间，宿主是否被改写。
// 只做同块分析；跨块由 classifyViewUses 的 cfg 先行拒绝。
func (c *regionProofCtx) hostMutatedBetween(fn *nir.Function, host string, nameVRs map[string]map[int]bool, defBlock, defIdx, lastBlock, lastIdx int) bool {
	if lastBlock != defBlock || defBlock >= len(fn.Blocks) {
		return true // 保守：跨块无法证明
	}
	vals := nameVRs[host]
	if len(vals) == 0 {
		return true // 宿主不是可见变量：无法证明
	}
	// 投影（a[0] / a[0].x）也是宿主的存储：写穿它 = 改写宿主。
	proj := func(v nir.Value) bool { return c.baseNameOf(v) == host }
	b := fn.Blocks[defBlock]
	for ii := defIdx + 1; ii <= lastIdx && ii < len(b.Instrs); ii++ {
		inst := b.Instrs[ii]
		switch x := inst.(type) {
		case *nir.ArrPushInst:
			if proj(x.Arr) || proj(x.Val) {
				return true
			}
		case *nir.ArrSetInst:
			if proj(x.Arr) || proj(x.Val) {
				return true
			}
		case *nir.ArrPopInst:
			if proj(x.Arr) {
				return true
			}
		case *nir.ArrRemoveInst:
			if proj(x.Arr) {
				return true
			}
		case *nir.MapSetInst:
			if proj(x.Map) || proj(x.Val) {
				return true
			}
		case *nir.MapDelInst:
			if proj(x.Map) {
				return true
			}
		case *nir.StructSetInst:
			if proj(x.Obj) || proj(x.Val) {
				return true
			}
		case *nir.GlobalStoreInst:
			if x.Name == host || proj(x.Val) {
				return true
			}
		case *nir.WriteInst:
			if x.Name == host || proj(x.Val) {
				return true
			}
		case *nir.ValAddrInst:
			if x.Name == host {
				return true
			}
		case *nir.CallInst:
			for _, a := range x.Args {
				if proj(a) {
					return true
				}
			}
		case *nir.CallIndirectInst:
			for _, a := range x.Args {
				if proj(a) {
					return true
				}
			}
		case *nir.StateCallInst:
			for _, a := range x.Args {
				if proj(a) {
					return true
				}
			}
		}
	}
	return false
}

// ElidedView 一次「克隆 → 直接视图」重写的结果。
//
// 供上层把语义标记同步成视图语义（NeedDrop=false / OwnAsBorrow）：
// 重写后该绑定不再拥有对象、不参与释放，标记若仍写「需要释放」就会与
// 生成代码矛盾（S7-1 释放覆盖复核会把它报成泄漏）。
type ElidedView struct {
	Func string
	Var  string
}

// ElideProvenViewClones 对 Proved 的借用视图克隆执行零拷贝重写（S6-3b）。
// 返回 (处理的视图变量数, 重写明细)。必须显式开启（NSOAR_REGION_ZEROCOPY=1）。
//
// 重写内容：
//  1. ValDecl 直接绑定视图（不再克隆）；
//  2. 未被其他指令使用的克隆调用删除；
//  3. 变量从所有 ScopeEnd.Vars / 取消清理列表中移除（视图不拥有对象，
//     不能释放宿主存储）。
func ElideProvenViewClones(m *nir.Module) (int, []ElidedView) {
	if m == nil {
		return 0, nil
	}
	elided := 0
	var out []ElidedView
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 || len(fn.RegionPlan) == 0 {
			continue
		}
		_, edits := analyzeViewClonesInFunction(fn)
		if len(edits) == 0 {
			continue
		}
		names := make(map[string]bool, len(edits))
		for _, e := range edits {
			e.decl.Init = e.view
			names[e.name] = true
			out = append(out, ElidedView{Func: fn.Name, Var: e.name})
		}
		// 从 drop / 取消清理列表中移除视图变量。
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.ScopeEndInst:
					x.Vars = filterNames(x.Vars, names)
				case *nir.CallInst:
					if len(x.CancelDrops) > 0 {
						d := x.CancelDrops[:0]
						for _, cd := range x.CancelDrops {
							if !names[cd.Name] {
								d = append(d, cd)
							}
						}
						x.CancelDrops = d
					}
				}
			}
		}
		// 迭代删除已无使用的克隆调用（链式：外层先死，内层随后）。
		removed := make(map[*nir.CallInst]bool)
		cancelRemoved := make(map[*nir.CancelDropsInst]bool)
		for changed := true; changed; {
			changed = false
			used := usedVRIDs(fn, removed, cancelRemoved)
			for _, e := range edits {
				for _, cl := range e.clones {
					if removed[cl] || cl.Result == nil || used[cl.Result.ID] {
						continue
					}
					removed[cl] = true
					changed = true
				}
			}
		}
		for _, b := range fn.Blocks {
			out := b.Instrs[:0]
			for _, inst := range b.Instrs {
				if cl, ok := inst.(*nir.CallInst); ok && removed[cl] {
					continue
				}
				if cd, ok := inst.(*nir.CancelDropsInst); ok {
					if names[cd.Drop.Name] {
						cancelRemoved[cd] = true
						continue
					}
				}
				out = append(out, inst)
			}
			b.Instrs = out
		}
		elided += len(edits)
	}
	return elided, out
}

func filterNames(in []string, drop map[string]bool) []string {
	if len(in) == 0 {
		return in
	}
	out := in[:0]
	for _, n := range in {
		if !drop[n] {
			out = append(out, n)
		}
	}
	return out
}

// usedVRIDs 计算函数的全部 use（排除已删除的克隆/取消清理指令）。
func usedVRIDs(fn *nir.Function, removed map[*nir.CallInst]bool, cancelRemoved map[*nir.CancelDropsInst]bool) map[int]bool {
	used := make(map[int]bool)
	mark := func(vs []nir.Value) {
		for _, u := range vs {
			if vr, ok := u.(*nir.VirtualRegister); ok && vr != nil {
				used[vr.ID] = true
			}
		}
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if cl, ok := inst.(*nir.CallInst); ok && removed[cl] {
				continue
			}
			if cd, ok := inst.(*nir.CancelDropsInst); ok && cancelRemoved[cd] {
				continue
			}
			mark(inst.Uses())
		}
		if b.Terminator != nil {
			mark(b.Terminator.Uses())
		}
	}
	return used
}

// SummarizeViewClones 统计候选/可证/拒绝数量。
func SummarizeViewClones(fs []ViewCloneFinding) (candidates, proven, refuted, unknown int) {
	for _, f := range fs {
		candidates++
		switch f.Verdict {
		case RegionVerdictProven:
			proven++
		case RegionVerdictRefuted:
			refuted++
		default:
			unknown++
		}
	}
	return
}

// FormatViewClones 渲染稳定报告。
func FormatViewClones(fs []ViewCloneFinding) string {
	sorted := append([]ViewCloneFinding(nil), fs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Func != sorted[j].Func {
			return sorted[i].Func < sorted[j].Func
		}
		return sorted[i].Var < sorted[j].Var
	})
	var b []byte
	for _, f := range sorted {
		b = append(b, fmt.Sprintf("  %s %-14s src=%d scope=%d owned=%v %s (%s)\n",
			f.Func, f.Var, f.Source, f.DeclScope, f.Owned, f.Verdict, f.Reason)...)
	}
	return string(b)
}
