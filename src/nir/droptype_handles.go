package nir

import "Nsoar/core"

// ClearDropTypeHandles 关闭 P2b 结构体句柄表示时，把所有可达 DropType 的
// Handle 位清零。语义层按 MAL §6.1 总是标出「区域所有者」，而容器/克隆
// 的表示模式由模块开关决定；表示关闭时生成器必须走指针 ABI。
func ClearDropTypeHandles(m *Module) {
	if m == nil {
		return
	}
	seen := map[*core.DropType]bool{}
	var walk func(*core.DropType)
	walk = func(dt *core.DropType) {
		if dt == nil || seen[dt] {
			return
		}
		seen[dt] = true
		dt.Handle = false
		walk(dt.Elem)
		walk(dt.Val)
		walk(dt.Inner)
		for _, f := range dt.Fields {
			walk(f)
		}
		for _, vs := range dt.Variants {
			for _, f := range vs {
				walk(f)
			}
		}
	}
	for _, fn := range m.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *CallInst:
					for _, a := range x.Args {
						if cd, ok := a.(*ConstDesc); ok {
							walk(cd.Type)
						}
					}
					for i := range x.CancelDrops {
						walk(x.CancelDrops[i].DropType)
					}
				case *CancelDropsInst:
					walk(x.Drop.DropType)
				case *DropInst:
					walk(x.DropType)
				case *MapDelInst:
					walk(x.DropType)
				}
			}
		}
	}
}

// walkModuleDescRoots 遍历模块指令里可达的全部描述根。
func walkModuleDescRoots(m *Module, yield func(*core.DropType)) {
	if m == nil {
		return
	}
	for _, fn := range m.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *CallInst:
					for _, a := range x.Args {
						if cd, ok := a.(*ConstDesc); ok {
							yield(cd.Type)
						}
					}
					for i := range x.CancelDrops {
						yield(x.CancelDrops[i].DropType)
					}
				case *CancelDropsInst:
					yield(x.Drop.DropType)
				case *DropInst:
					yield(x.DropType)
				case *MapDelInst:
					yield(x.DropType)
				}
			}
		}
	}
}

// ClearDropTypeInline 关闭 P2b-2 值内联时，把所有可达 DropType 的 Inline
// 标记清零（语义层按 §6.1 总是标出可内联值结构体，表示由模块开关决定）。
func ClearDropTypeInline(m *Module) {
	if m == nil {
		return
	}
	seen := map[*core.DropType]bool{}
	var walk func(*core.DropType)
	walk = func(dt *core.DropType) {
		if dt == nil || seen[dt] {
			return
		}
		seen[dt] = true
		dt.Inline = false
		dt.Size = 0
		walk(dt.Elem)
		walk(dt.Val)
		walk(dt.Inner)
		for _, f := range dt.Fields {
			walk(f)
		}
		for _, vs := range dt.Variants {
			for _, f := range vs {
				walk(f)
			}
		}
	}
	walkModuleDescRoots(m, walk)
}
