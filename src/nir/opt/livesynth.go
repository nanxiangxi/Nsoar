package niropt

import (
	"Nsoar/nir"
	"Nsoar/semantic"
	"sort"
)

// ============================================================================
// S8-D：路径敏感出口释放合成
//
// 背景：语义层按**标记**在 ScopeEnd 展开释放，而 move 标记是函数级静态的：
// 一个变量在某条分支被 `r>` 返回/转移后，注入器会把它的作用域释放**整体**
// 去掉；在另一条没有转移的分支上它仍然活着 → 那条路径泄漏
// （memory/88 `pick` 的 `none`）。正确做法是路径敏感释放。
//
// 本 pass 在 NIR2（注入后）上、S8 验证前运行：
//   - 复用 S8 的前向 may-live/may-dead 数据流；
//   - 在每个函数出口（Return / 无终结块），对仍存活且**从未在任何到达该
//     出口的路径上被消费**（live 且非 dead）、且分配点**支配**该出口的令牌，
//     若它绑定到带释放 marker 的局部变量，就在出口前插入一条 DropInst。
//
// 安全性：
//   - 只处理 `Ownership == OwnOnHeap` / 用户析构的变量：region/栈本体由
//     区域回滚/帧回收，不插入逐值释放（避免 free arena/栈地址）；
//   - 分配支配出口 + 无 dead 位 → 该路径上值一定存在且未被转移，释放唯一；
//   - 同一变量同一出口只插一条；已有 ScopeEnd 释放会让令牌 dead → 跳过。
//
// 该 pass 是**释放合成**，不是放宽验证：合成后 S8 仍逐令牌复核；证不出归宿
// 的临时值照旧拒绝编译。
// ============================================================================

// SynthesizeExitDrops 返回插入的释放指令数。
func SynthesizeExitDrops(m *nir.Module, markers *semantic.MemoryMarkers,
	extra []*semantic.MemoryMarkers, inherited func(string) bool) int {
	if m == nil {
		return 0
	}
	byFunc := markerIndex(markers, extra)
	total := 0
	for _, fn := range m.Functions {
		if fn == nil || len(fn.Blocks) == 0 {
			continue
		}
		mks := funcMarkers(byFunc, m, fn)
		if len(mks) == 0 {
			continue
		}
		byName := make(map[string]*semantic.NodeMarker, len(mks))
		for _, mk := range mks {
			if mk != nil && mk.VarName != "" {
				byName[mk.VarName] = mk
			}
		}
		a := newFnLeak(m, fn, calleeVarSet(mks), inherited)
		inStates, reach := a.computeFlow()
		if len(inStates) == 0 {
			continue
		}
		for _, b := range fn.Blocks {
			if b == nil || !reach[b] || !isExitBlock(b) {
				continue
			}
			st := inStates[b]
			if st == nil || !st.ready {
				continue
			}
			// 用**块执行后**的状态：返回令牌已在此刻交出，块内的转移/释放
			// 也已生效（入口状态会把「即将被返回的令牌」误判为泄漏）。
			out := st.clone()
			a.transferBlock(out, b, nil)
			st = out
			// 变量名 → 令牌（同一变量只插一条）。只处理**必然存活**的令牌：
			// 所有到达该出口的路径都已分配且未消费（may-live 汇合取并集会
			// 把条件分配/条件释放的令牌也算进来，在这里 drop 会重复释放或
			// 释放未初始化槽）。
			chosen := make(map[string]int)
			for t := range st.must {
				if t < 0 || a.isRegionTok(t) {
					continue
				}
				bits := st.bits[t]
				if bits&stLive == 0 || bits&stDead != 0 {
					continue
				}
				name := a.exitOwnerName(st, t, byName)
				if name == "" {
					continue
				}
				if _, ok := chosen[name]; !ok {
					chosen[name] = t
				}
			}
			if len(chosen) == 0 {
				continue
			}
			names := make([]string, 0, len(chosen))
			for name := range chosen {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				di := synthesizeDrop(name, byName[name])
				if di == nil {
					continue
				}
				b.Instrs = append(b.Instrs, di)
				total++
			}
		}
	}
	return total
}

// exitOwnerName 令牌在该出口应由哪个变量释放：优先令牌自身的变量名，
// 其次在变量绑定表里找持有它且带释放 marker 的局部变量。
func (a *fnLeak) exitOwnerName(st *flowState, tok int, byName map[string]*semantic.NodeMarker) string {
	okName := func(name string) bool {
		mk := byName[name]
		if mk == nil || !hasSynthesizableDrop(mk) {
			return false
		}
		if bs, ok := st.bstat[name]; ok {
			if b, held := bs[tok]; held {
				return b&stDead == 0
			}
		}
		return false
	}
	if lt := a.toks[tok]; lt != nil && lt.varOf != "" && okName(lt.varOf) {
		return lt.varOf
	}
	names := make([]string, 0, len(st.bstat))
	for name := range st.bstat {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if okName(name) {
			return name
		}
	}
	return ""
}

// hasSynthesizableDrop 该 marker 描述的变量能否在此处补一条逐值释放。
func hasSynthesizableDrop(mk *semantic.NodeMarker) bool {
	if mk == nil || mk.DropType == nil {
		return false
	}
	// 普通作用域释放（NeedDrop）或「在别的路径被转移」（IsMoved）的变量：
	// 后者仍保留 DropKind/DropType 元数据，供在**未转移的出口路径**补释放。
	if !mk.NeedDrop && !mk.IsMoved {
		return false
	}
	if mk.BorrowView || mk.InCalleeRegion() || mk.OnStack() || mk.InRegion() {
		return false
	}
	if mk.Ownership != semantic.OwnOnHeap && mk.DropperFn == "" {
		return false
	}
	return true
}

func synthesizeDrop(name string, mk *semantic.NodeMarker) *nir.DropInst {
	if !hasSynthesizableDrop(mk) || name == "" {
		return nil
	}
	return &nir.DropInst{
		Val:        &nir.VarRef{Name: name},
		VarName:    name,
		Kind:       mk.DropKind,
		DropType:   mk.DropType,
		DropperFn:  mk.DropperFn,
		PooledFree: mk.PooledFree,
		HeapBody:   mk.Ownership == semantic.OwnOnHeap,
	}
}

// isExitBlock 该块是否是函数出口（正常/状态机返回，或无终结指令的落空块）。
func isExitBlock(b *nir.BasicBlock) bool {
	switch b.Terminator.(type) {
	case nil, *nir.ReturnInst, *nir.StateReturnInst:
		return true
	}
	return false
}

