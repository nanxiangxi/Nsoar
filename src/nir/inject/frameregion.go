package nirinject

import (
	"Nsoar/nir"
	"Nsoar/semantic"
)

// ============================================================================
// §8 / S6-4：帧级 region 收割元数据
//
// 语义层知道哪些变量的本体落在**当前/调用方帧**的 region 里
// （Ownership == OwnInRegion / OwnInCalleeRegion），以及它们是否已 move /
// 被闭包捕获。这些信息在 NIR 上表达为 ValDeclInst 的两个纯元数据位，
// 由 nir/opt 的 region 收割分析消费（原 inject/liveness.go 的独立 pass
// 已合并进 region 粒度分析）。
//
// 这里只做「标记」，不插入任何指令；所有安全规则仍在 opt 的证明里。
// ============================================================================

// forEachMarker 遍历主表 + 泛型特化补充表的全部 marker
func forEachMarker(markers *semantic.MemoryMarkers, extra []*semantic.MemoryMarkers,
	yield func(*semantic.NodeMarker)) {
	if markers != nil {
		for _, m := range markers.All() {
			yield(m)
		}
	}
	for _, table := range extra {
		if table == nil {
			continue
		}
		for _, m := range table.All() {
			yield(m)
		}
	}
}

// MarkFrameRegions 把语义层的 region 归属写到 ValDeclInst 元数据上。
// 返回被标记的声明数量（诊断用）。
func MarkFrameRegions(m *nir.Module, markers *semantic.MemoryMarkers,
	extra []*semantic.MemoryMarkers) int {
	if m == nil {
		return 0
	}
	byName := make(map[string][]*semantic.NodeMarker)
	forEachMarker(markers, extra, func(marker *semantic.NodeMarker) {
		if marker.VarName == "" {
			return
		}
		byName[marker.VarName] = append(byName[marker.VarName], marker)
	})

	marked := 0
	for _, fn := range m.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				decl, ok := inst.(*nir.ValDeclInst)
				if !ok || decl.Name == "" {
					continue
				}
				for _, marker := range byName[decl.Name] {
					if !funcMatches(marker.FuncName, fn.Name) {
						// 泛型/函数值特化体：按 Module.MarkerFuncNames 映射回源码名。
						if mapped := m.MarkerFuncNameOf(fn.Name); mapped == fn.Name ||
							!funcMatches(marker.FuncName, mapped) {
							continue
						}
					}
					inCallee := marker.InCalleeRegion()
					inLocal := marker.InLocalRegion()
					if !inCallee && !inLocal {
						continue
					}
					if !decl.RegionBody {
						decl.RegionBody = true
						marked++
					}
					// 本函数字面量 region 必须在作用域收尾回收，不能提前
					// 收割；已 move / 被捕获的值可能被外部持有，同理。
					if inLocal || marker.IsMoved || marker.Captured {
						decl.RegionBodySticky = true
					}
				}
			}
		}
	}
	return marked
}
