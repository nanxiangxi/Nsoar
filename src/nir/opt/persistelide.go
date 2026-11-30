package niropt

import (
	"Nsoar/nir"
	"fmt"
)

// ============================================================================
// P2a：包含证明驱动的自动晋升消除（MAL §6.3 / §9.2）
//
// 编译器在「region 值存入宿主」处默认插入深拷贝（CallInst.AutoPromote）。
// 若源 region **包含**宿主 region（§9.2 区间包含），对象在宿主存活期内不会
// 被回收，直接存句柄/对象即可——宿主析构段只跑一次，源临时值不再单独释放。
//
// 本 pass 只处理**单消费者直存**形态：
//
//	%c = nsoar_clone_desc(%src, ...)        ; AutoPromote
//	arr.push(%c) / arr[i]=%c / m.set=%c / obj.f=%c
//
// 判定 Proven 后把存储实参换回 %src 并删除克隆。其余形态（绑定变量后再存、
// 跨边界、索引视图来源）一律保持克隆，等后续扩展或 strict 诊断。
// ============================================================================

type persistHostCtx struct {
	defs   map[int]nir.Instruction
	names  map[int]string
	initVR map[int]string
	vars   map[string]int
}

// ElideContainedPromotions 删除被包含证明覆盖的自动晋升克隆，返回删除数。
func ElideContainedPromotions(m *nir.Module) int {
	if m == nil {
		return 0
	}
	n := 0
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 || len(fn.RegionPlan) == 0 {
			continue
		}
		n += elideContainedPromotionsInFn(fn)
	}
	return n
}

type persistUseSite struct {
	bi, ii int
	inst   nir.Instruction
}

// newPersistHostCtx 建立函数的 def/use 与变量 region 索引（消除/诊断共用）。
func newPersistHostCtx(fn *nir.Function) (*persistHostCtx, map[nir.Value][]persistUseSite) {
	c := &persistHostCtx{
		defs:   make(map[int]nir.Instruction),
		names:  make(map[int]string),
		initVR: make(map[int]string),
		vars:   fn.VarRegion,
	}
	uses := make(map[nir.Value][]persistUseSite)
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
					c.defs[vr.ID] = inst
				}
			}
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				c.names[vr.Result.ID] = vr.Name
			}
			if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name != "" {
				if vr, ok := vd.Init.(*nir.VirtualRegister); ok && vr != nil {
					c.initVR[vr.ID] = vd.Name
				}
			}
			for _, u := range inst.Uses() {
				if u != nil {
					uses[u] = append(uses[u], persistUseSite{bi, ii, inst})
				}
			}
		}
	}
	return c, uses
}

func elideContainedPromotionsInFn(fn *nir.Function) int {
	c, uses := newPersistHostCtx(fn)

	remove := make(map[int]map[int]bool)
	elided := 0
	for bi, b := range fn.Blocks {
		for ii, inst := range b.Instrs {
			call, ok := inst.(*nir.CallInst)
			if !ok || !call.AutoPromote || call.PromoteKind != nir.PromoteStore ||
				call.Result == nil || call.PromoteSrcRegion <= 0 {
				continue
			}
			cons := uses[call.Result]
			if len(cons) != 1 {
				continue // 多消费者/无消费者：保守保留
			}
			host, ok := persistHostRegion(c, cons[0].inst)
			if !ok {
				continue
			}
			if !RegionContains(fn.RegionPlan, call.PromoteSrcRegion, host) {
				continue
			}
			if !replaceStoredValue(cons[0].inst, call.Result, call.Args[0]) {
				continue
			}
			if remove[bi] == nil {
				remove[bi] = make(map[int]bool)
			}
			remove[bi][ii] = true
			elided++
		}
	}
	if elided == 0 {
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
	return elided
}

// replaceStoredValue 把存储指令的值实参从 from 换成 to；形态不匹配返回 false。
func replaceStoredValue(inst nir.Instruction, from, to nir.Value) bool {
	if to == nil {
		return false
	}
	switch x := inst.(type) {
	case *nir.ArrPushInst:
		if x.Val == from {
			x.Val = to
			return true
		}
	case *nir.ArrSetInst:
		if x.Val == from {
			x.Val = to
			return true
		}
	case *nir.MapSetInst:
		if x.Val == from {
			x.Val = to
			return true
		}
	case *nir.StructSetInst:
		if x.Val == from {
			x.Val = to
			return true
		}
	}
	return false
}

// persistHostRegion 返回一条存储指令的宿主 region；非存储形态返回 false。
func persistHostRegion(c *persistHostCtx, inst nir.Instruction) (int, bool) {
	switch x := inst.(type) {
	case *nir.ArrPushInst:
		return persistHostOrigin(c, x.Arr)
	case *nir.ArrSetInst:
		return persistHostOrigin(c, x.Arr)
	case *nir.MapSetInst:
		return persistHostOrigin(c, x.Map)
	case *nir.StructSetInst:
		return persistHostOrigin(c, x.Obj)
	}
	return 0, false
}

func persistHostOrigin(c *persistHostCtx, v nir.Value) (int, bool) {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok || vr == nil {
		return 0, false
	}
	if name, ok := c.names[vr.ID]; ok {
		if r, ok2 := c.vars[name]; ok2 {
			return r, true
		}
		return 0, false
	}
	if name, ok := c.initVR[vr.ID]; ok {
		if r, ok2 := c.vars[name]; ok2 {
			return r, true
		}
	}
	d := c.defs[vr.ID]
	switch x := d.(type) {
	case *nir.ArrNewInst:
		if x.RegionID > 0 {
			return x.RegionID, true
		}
		return nir.VarRegionStatic, true
	case *nir.StructNewInst:
		if x.RegionID > 0 {
			return x.RegionID, true
		}
		return nir.VarRegionStatic, true
	case *nir.MapNewInst:
		return nir.VarRegionStatic, true
	case *nir.ArrReserveInst:
		return persistHostOrigin(c, x.Arr)
	case *nir.ArrGetInst:
		return persistHostOrigin(c, x.Arr)
	case *nir.StructGetInst:
		return persistHostOrigin(c, x.Obj)
	case *nir.MapGetInst:
		return persistHostOrigin(c, x.Map)
	}
	return 0, false
}

// PromoteExplainOne 解释单个未被消除的 PromoteStore 克隆的原因。
// 仅在已有 NIR 上做只读分析（不改变指令）。
func explainOnePromotion(fn *nir.Function, c *persistHostCtx, uses map[nir.Value][]persistUseSite, call *nir.CallInst) string {
	cons := uses[call.Result]
	if call.PromoteSrcRegion <= 0 {
		return "no-src-region"
	}
	if len(fn.RegionPlan) == 0 {
		return "no-region-plan"
	}
	if len(cons) == 0 {
		return "unused-clone"
	}
	if len(cons) != 1 {
		return fmt.Sprintf("multi-use(%d)", len(cons))
	}
	host, ok := persistHostRegion(c, cons[0].inst)
	if !ok {
		return "host-region-unknown"
	}
	if !RegionContains(fn.RegionPlan, call.PromoteSrcRegion, host) {
		return fmt.Sprintf("not-contained(src=%d host=%d)", call.PromoteSrcRegion, host)
	}
	src := call.Args[0]
	inst := cons[0].inst
	shape := false
	switch x := inst.(type) {
	case *nir.ArrPushInst:
		shape = x.Val == call.Result
	case *nir.ArrSetInst:
		shape = x.Val == call.Result
	case *nir.MapSetInst:
		shape = x.Val == call.Result
	case *nir.StructSetInst:
		shape = x.Val == call.Result
	}
	if !shape || src == nil {
		return "store-shape"
	}
	return fmt.Sprintf("elidable? (src=%d host=%d)", call.PromoteSrcRegion, host)
}

// ExplainContainedPromotions 对仍未消除的 PromoteStore 克隆逐条给出原因分类。
// 必须在 ElideContainedPromotions 之后调用（此时剩余的都是未被证明包含的）。
func ExplainContainedPromotions(m *nir.Module) []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		c, uses := newPersistHostCtx(fn)
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				call, ok := inst.(*nir.CallInst)
				if !ok || !call.AutoPromote || call.PromoteKind != nir.PromoteStore || call.Result == nil {
					continue
				}
				out = append(out, fmt.Sprintf("  %s fn=%s kind=%s reason=%s",
					call.PromotePos.String(), fn.Name, call.PromoteKind.String(),
					explainOnePromotion(fn, c, uses, call)))
			}
		}
	}
	return out
}
