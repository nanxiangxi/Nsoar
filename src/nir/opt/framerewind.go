package niropt

import (
	"Nsoar/nir"
	"strings"
)

// ============================================================================
// §8 / S6-4：帧级 region 提前收割（原 nir/inject/liveness.go 合并而来）
//
// 场景：区域继承函数返回的对象本体落在**调用方 fn 帧**的 region 里
// （Ownership == OwnInCalleeRegion）。这些对象在最后一次使用后即死亡，
// 但词法作用域要到 fn_exit 才回滚 → 死对象与后续分配同时存活，峰值翻倍。
//
// 方案：entry 块直线代码中，当全部帧级 region 变量到达最后使用点后，插入
// nsoar_arena_rewind()（= release+mark 单调用）：立即回滚 fn 水位，后续
// 分配继续正常进行。
//
// 安全规则（与原 pass 逐条一致，宁可不收割不可误收割）：
//   1. 区域继承函数本身不收割（它没有可独立回卷的 fn 尾段）
//   2. 候选 = entry 块声明 + RegionBody + 未 move/捕获 + 非 mut
//   3. entry 块存在 RegionBodySticky 声明（本函数字面量 region / 已 move /
//      被捕获）→ 放弃
//   4. 候选变量在非 entry 块被按名引用 → 放弃
//   5. 继承调用的结果 SSA 被 ValDeclInst 之外的指令消费 → 放弃
//   6. 候选 val_ref 的 SSA 传递闭包只允许标量消费；跨块使用 → 放弃
//   7. 收割点前 scope 深度必须恰为 1（仅 fn 层）
// ============================================================================

type frameUseSite struct {
	block int
	idx   int
	inst  nir.Instruction
}

// inheritedCallName 判断一个调用目标是否是区域继承函数。
// NIR 名字可能带包限定前缀，先精确查、再后缀匹配（与语义层一致）。
func inheritedCallName(m *nir.Module, name string) bool {
	if fn := m.GetFunction(name); fn != nil {
		return fn.Inherited
	}
	for _, fn := range m.Functions {
		if fn.Inherited && strings.HasSuffix(name, "."+fn.Name) {
			return true
		}
	}
	return false
}

// InsertFrameRewinds 对模块内所有函数尝试插入帧级 region 收割，返回插入数。
// 纯 NIR 分析；输入的 ValDeclInst.RegionBody* 必须已由语义层标记。
func InsertFrameRewinds(m *nir.Module) int {
	if m == nil {
		return 0
	}
	n := 0
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 || fn.Inherited {
			continue
		}
		if insertFrameRewindsInFn(m, fn) {
			n++
		}
	}
	return n
}

func insertFrameRewindsInFn(m *nir.Module, fn *nir.Function) bool {
	entry := fn.Blocks[0]

	// 规则 2/3：候选与「不可收割」判定。
	candidates := make(map[string]bool)
	for _, inst := range entry.Instrs {
		decl, ok := inst.(*nir.ValDeclInst)
		if !ok || decl.Name == "" {
			continue
		}
		if decl.RegionBodySticky {
			return false // 字面量 region / 已 move / 被捕获：放弃
		}
		if decl.RegionBody && !decl.IsMut {
			candidates[decl.Name] = true
		}
	}
	if len(candidates) == 0 {
		return false
	}

	// 全函数 def-use：SSA 值 → 消费指令列表
	consumers := make(map[nir.Value][]frameUseSite)
	for bi, block := range fn.Blocks {
		for ii, inst := range block.Instrs {
			for _, u := range inst.Uses() {
				if u == nil {
					continue
				}
				consumers[u] = append(consumers[u], frameUseSite{bi, ii, inst})
			}
		}
	}

	// 规则 4：候选变量在非 entry 块被按名引用 → 放弃
	for bi, block := range fn.Blocks {
		if bi == 0 {
			continue
		}
		for _, inst := range block.Instrs {
			switch t := inst.(type) {
			case *nir.ValRefInst:
				if candidates[t.Name] {
					return false
				}
			case *nir.DropInst:
				if candidates[t.VarName] {
					return false
				}
			case *nir.WriteInst:
				if candidates[t.Name] {
					return false
				}
			}
		}
	}

	// 规则 5：继承调用的结果 SSA 被 ValDeclInst 之外的指令消费 → 放弃
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			call, ok := inst.(*nir.CallInst)
			if !ok || call.Result == nil || !inheritedCallName(m, call.Func) {
				continue
			}
			for _, c := range consumers[call.Result] {
				if _, isDecl := c.inst.(*nir.ValDeclInst); !isDecl {
					return false
				}
			}
		}
	}

	// 规则 6：候选在 entry 块的最后使用位置（SSA 闭包只允许标量消费）。
	scalarRet := func(ret string) bool {
		return ret == "i64" || ret == "i1" || ret == "f64" || ret == "bool" || ret == "void"
	}
	// 写入目标可证明为标量：目标变量的声明初始化是常量或纯标量运算
	scalarTarget := func(name string) bool {
		for _, inst := range entry.Instrs {
			if decl, ok := inst.(*nir.ValDeclInst); ok && decl.Name == name {
				switch decl.Init.(type) {
				case *nir.ConstInt, *nir.ConstFloat, *nir.ConstBool:
					return true
				}
				return false
			}
		}
		return false
	}
	lastUse := make(map[string]int)
	for ii, inst := range entry.Instrs {
		vr, ok := inst.(*nir.ValRefInst)
		if !ok || !candidates[vr.Name] {
			continue
		}
		pos := ii
		queue := []nir.Value{vr.Result}
		visited := map[nir.Value]bool{vr.Result: true}
		bail := false
		for len(queue) > 0 && !bail {
			v := queue[0]
			queue = queue[1:]
			for _, c := range consumers[v] {
				if c.block != 0 {
					return false // 候选的值流跨块使用
				}
				// 白名单：只有可证明不搬运藏指针的消费形态才允许。
				switch t := c.inst.(type) {
				case *nir.CallInst:
					if !scalarRet(t.RetType) {
						bail = true
					}
				case *nir.WriteInst:
					if !scalarTarget(t.Name) {
						bail = true
					}
				case *nir.AddInst, *nir.SubInst, *nir.MulInst, *nir.DivInst, *nir.ModInst,
					*nir.ICmpInst, *nir.FCmpInst, *nir.AndInst, *nir.OrInst, *nir.NotInst,
					*nir.BitAndInst, *nir.BitOrInst, *nir.BitXorInst, *nir.BitNotInst,
					*nir.ShlInst, *nir.ShrInst, *nir.PtrToIntInst, *nir.SitToFpInst, *nir.FPToSiInst,
					*nir.SExtInst, *nir.ZExtInst, *nir.FPExtInst, *nir.FPTruncInst:
					// 纯运算：结果继承标量语义，继续传播
				default:
					// 未知消费形态（含取字段/存容器/绑定变量）→ 放弃
					bail = true
				}
				if bail {
					break
				}
				if c.idx > pos {
					pos = c.idx
				}
				for _, d := range c.inst.Defs() {
					if d != nil && !visited[d] {
						visited[d] = true
						queue = append(queue, d)
					}
				}
			}
		}
		if bail {
			return false
		}
		if pos > lastUse[vr.Name] {
			lastUse[vr.Name] = pos
		}
	}
	// 从未被读取的候选（只声明未使用）：最后使用 = 声明位置
	for name := range candidates {
		if _, ok := lastUse[name]; ok {
			continue
		}
		for ii, inst := range entry.Instrs {
			if decl, isDecl := inst.(*nir.ValDeclInst); isDecl && decl.Name == name {
				lastUse[name] = ii
				break
			}
		}
	}

	harvestIdx := -1
	for _, pos := range lastUse {
		if pos > harvestIdx {
			harvestIdx = pos
		}
	}
	if harvestIdx < 0 {
		return false
	}
	harvestIdx++

	// 规则 7：收割点前 scope 深度必须恰为 1（仅 fn 层）
	depth := 0
	for ii := 0; ii < harvestIdx && ii < len(entry.Instrs); ii++ {
		switch entry.Instrs[ii].(type) {
		case *nir.ScopeBeginInst:
			depth++
		case *nir.ScopeEndInst:
			depth--
		}
	}
	if depth != 1 {
		return false
	}

	rewind := &nir.CallInst{Func: "nsoar_arena_rewind", RetType: "void"}
	out := make([]nir.Instruction, 0, len(entry.Instrs)+1)
	out = append(out, entry.Instrs[:harvestIdx]...)
	out = append(out, rewind)
	out = append(out, entry.Instrs[harvestIdx:]...)
	entry.Instrs = out
	return true
}
