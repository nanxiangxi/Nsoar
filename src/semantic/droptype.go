package semantic

import (
	"Nsoar/core"
	"strings"
)

// inlineValueSize 当前层可内联的值结构体大小（全标量字段，可嵌套同层）。
// 与翻译层 Translator.valueStructSize 判据一致（字符串/容器/固定数组除外）。
func inlineValueSize(t *core.Type, seen map[*core.Type]bool) (int64, bool) {
	if t == nil || t.Kind != core.TypeStruct || core.IsRegionOwner(t, nil) {
		return 0, false
	}
	if seen[t] {
		return 0, false
	}
	seen[t] = true
	defer delete(seen, t)
	var size int64
	for _, f := range t.Fields {
		ft := f.Type
		if ft == nil {
			return 0, false
		}
		switch ft.Kind {
		case core.TypeI128, core.TypeU128:
			size += 16
			continue
		case core.TypeI8, core.TypeU8, core.TypeI16, core.TypeU16,
			core.TypeI32, core.TypeU32, core.TypeI64, core.TypeU64,
			core.TypeF32, core.TypeF64, core.TypeBool:
			size += 8
			continue
		case core.TypeString, core.TypeFunc:
			size += 8
			continue
		case core.TypeEnum:
			// 无载荷 enum 降为 i64（8 字节标量），与 translator 的
			// inlineFieldSize 一致；带载荷 enum 是区域句柄，不能按字节内联。
			if ft.EnumHasPayload() {
				return 0, false
			}
			size += 8
			continue
		case core.TypeStruct:
			fs, ok := inlineValueSize(ft, seen)
			if !ok {
				return 0, false
			}
			size += fs
			continue
		}
		return 0, false
	}
	return size, true
}

// 但内建 Option 本体/错误元组保持运行时专用指针布局。
func dropTypeHandle(t *core.Type) bool {
	if t == nil {
		return false
	}
	name := t.Name
	if strings.HasPrefix(name, "Option_") || strings.HasPrefix(name, "__tuple_") {
		return false
	}
	return core.IsRegionOwner(t, nil)
}

// ============================================================================
// 结构化析构描述构建（§8 D1）
//
// 与 dropDescOfType 的字符串构建**并行**：缓存键、片段创建顺序、字段递归
// 顺序完全一致，序列化断言（core.SerializeDropDesc）必须逐字节等于旧
// desc/table。D2 起 lower 直接消费这份 DAG，D3 删除字符串与解析器。
// ============================================================================

// DropTypeOfType 返回类型的结构化描述根 + 描述表（D1 诊断/测试用）。
func (a *Analyzer) DropTypeOfType(t *core.Type) (*core.DropType, []*core.DropType) {
	return a.dropTypeOfType(t)
}

func (a *Analyzer) dropTypeOfType(t *core.Type) (*core.DropType, []*core.DropType) {
	root := a.dropTypeOf(t)
	return root, a.dropTypeFrags
}

func (a *Analyzer) dropTypeOf(t *core.Type) *core.DropType {
	if t == nil {
		return &core.DropType{Kind: core.DescScalar, FragID: -1}
	}
	if t.Kind == core.TypeStruct {
		if drop := a.structDropper(descKeyOf(t)); drop != "" {
			inner := a.structDropType(t)
			return &core.DropType{
				Kind: core.DescUser, FragID: -1, Handle: dropTypeHandle(t),
				DropperID: DropperID(drop),
				ClonerID:  clonerID(a.structCloner(descKeyOf(t))),
				Inner:     inner,
			}
		}
		return a.structDropType(t)
	}
	switch t.Kind {
	case core.TypeString:
		return &core.DropType{Kind: core.DescString, FragID: -1}
	case core.TypeI128, core.TypeU128:
		return &core.DropType{Kind: core.DescWide, FragID: -1}
	case core.TypeArray:
		return &core.DropType{Kind: core.DescArray, FragID: -1, Elem: a.arrayElemDropType(t.ElemType)}
	case core.TypeMap:
		k := byte('s')
		if s := mapKeyKindDigit(t.KeyType); s != "" {
			k = s[0]
		}
		return &core.DropType{Kind: core.DescMap, FragID: -1, KeyKind: k, Val: a.dropTypeOf(t.ValueType)}
	case core.TypeFunc:
		return &core.DropType{Kind: core.DescFunc, FragID: -1}
	case core.TypeEnum:
		if t.EnumHasPayload() {
			return a.enumPayloadDropType(t)
		}
		return &core.DropType{Kind: core.DescScalar, FragID: -1}
	}
	return &core.DropType{Kind: core.DescScalar, FragID: -1}
}

// enumBodySlotCount 枚举本体槽数（含 tag）：最大变体载荷的槽宽之和 + 1。
func enumBodySlotCount(t *core.Type) int {
	max := 1
	if t == nil {
		return max
	}
	for _, v := range t.Variants {
		slots := 1
		for _, f := range v.Fields {
			if f.Type != nil {
				slots += int(f.Type.SlotBytes() / 8)
			}
		}
		if slots > max {
			max = slots
		}
	}
	return max
}

// dropTypeNeedsRelease 结构描述是否含需要释放的堆内容（决定结构体本体
// 落栈还是按堆管理）。环安全：同一节点只访问一次。
func dropTypeNeedsRelease(dt *core.DropType) bool {
	return dropTypeNeedsReleaseIn(dt, map[*core.DropType]bool{})
}

func dropTypeNeedsReleaseIn(dt *core.DropType, seen map[*core.DropType]bool) bool {
	if dt == nil || seen[dt] {
		return false
	}
	seen[dt] = true
	switch dt.Kind {
	case core.DescString, core.DescFunc, core.DescMap, core.DescUser:
		return true
	case core.DescArray:
		return dropTypeNeedsReleaseIn(dt.Elem, seen)
	case core.DescEnum:
		for _, vs := range dt.Variants {
			for _, f := range vs {
				if dropTypeNeedsReleaseIn(f, seen) {
					return true
				}
			}
		}
	case core.DescStruct:
		for _, f := range dt.Fields {
			if dropTypeNeedsReleaseIn(f, seen) {
				return true
			}
		}
	}
	return false
}

func (a *Analyzer) arrayElemDropType(t *core.Type) *core.DropType {
	if t != nil {
		switch t.Kind {
		case core.TypeI8, core.TypeU8:
			return &core.DropType{Kind: core.DescScalar1, FragID: -1}
		case core.TypeI16, core.TypeU16:
			return &core.DropType{Kind: core.DescScalar2, FragID: -1}
		case core.TypeI32, core.TypeU32, core.TypeF32:
			return &core.DropType{Kind: core.DescScalar4, FragID: -1}
		}
	}
	return a.dropTypeOf(t)
}

func (a *Analyzer) structDropType(t *core.Type) *core.DropType {
	key := descKeyOf(t)
	if id, ok := a.dropTypeIndex[key]; ok {
		return a.dropTypeFrags[id]
	}
	id := len(a.dropTypeFrags)
	node := &core.DropType{Kind: core.DescStruct, FragID: id,
		Handle: dropTypeHandle(t)}
	// 内建 Option<T>：槽里是运行时池对象指针，不是内联本体；
	// 释放/克隆必须走 nsoar_option_free/clone（D299/D303）。
	// 所有 Option_* 本体都由 nsoar_option_alloc 池化分配（HeapBody 只描述
	// 「是否恒为堆本体」，池化与否看类型族），否则普通 Option 局部量在
	// 降低层会被当成内联槽，本体无人释放。
	if t.HeapBody || strings.HasPrefix(t.Name, "Option_") {
		node.Pooled = true
	} else if a.structDropper(descKeyOf(t)) == "" && a.structCloner(descKeyOf(t)) == "" {
		if sz, ok := inlineValueSize(t, map[*core.Type]bool{}); ok {
			node.Inline = true
			node.Size = sz
		}
	}
	a.dropTypeIndex[key] = id
	a.dropTypeFrags = append(a.dropTypeFrags, node)
	for _, f := range t.Fields {
		node.Fields = append(node.Fields, a.dropTypeOf(f.Type))
	}
	return node
}

func (a *Analyzer) enumPayloadDropType(t *core.Type) *core.DropType {
	key := "$enum:" + descKeyOf(t)
	if id, ok := a.dropTypeIndex[key]; ok {
		return a.dropTypeFrags[id]
	}
	if a.dropTypeEnumVisiting[t] {
		return &core.DropType{Kind: core.DescScalar, FragID: -1}
	}
	a.dropTypeEnumVisiting[t] = true
	defer delete(a.dropTypeEnumVisiting, t)
	id := len(a.dropTypeFrags)
	node := &core.DropType{
		Kind: core.DescEnum, FragID: id,
		Handle:       dropTypeHandle(t),
		SlotCount:    enumBodySlotCount(t),
		VariantCount: len(t.Variants),
	}
	a.dropTypeIndex[key] = id
	a.dropTypeFrags = append(a.dropTypeFrags, node)
	for vi := range t.Variants {
		var fields []*core.DropType
		for _, f := range t.Variants[vi].Fields {
			fields = append(fields, a.dropTypeOf(f.Type))
		}
		node.Variants = append(node.Variants, fields)
	}
	return node
}

// DropTypeNeedsRelease 导出给翻译器/校验器：类型是否有需要 ARC/析构的字段。
func DropTypeNeedsRelease(dt *core.DropType) bool {
	return dropTypeNeedsRelease(dt)
}

// maskMovedFields 返回一份「已显式 .move() 的字段置为惰性」的结构描述副本。
//
// 背景：`val m := b.items.move()` 把字段所有权交出去后，宿主收尾的整型
// 描述仍会释放该字段 → 双重释放。DropType.Fields 与 Type.Fields **同序**
// （structDropType 按 t.Fields 顺序追加），因此可按字段名下标的把对应
// 条目替换成惰性标量。
//
// 返回 nil 表示无法屏蔽（非结构体 / 字段表长度不一致）——调用方应保守
// 跳过整块释放（只泄漏，绝不悬垂）。
//
// 屏蔽副本不再沿用原 FragID：递归结构体的描述是 DAG，深层实例与根共用
// 同一片段号；若副本沿用旧号，序列化表里该号会被屏蔽版占用，深层同名字段
// 也跟着变惰性（泄漏方向）。alloc != nil 时给副本分配**新片段号**，深层
// 引用仍指原节点（未屏蔽）。nil 时保留旧行为（独立单测/无注册表场景）。
func maskMovedFields(dt *core.DropType, t *core.Type, moved map[string]bool,
	alloc func(*core.DropType) int) *core.DropType {
	if dt == nil || t == nil || len(moved) == 0 {
		return nil
	}
	if dt.Kind != core.DescStruct || len(dt.Fields) != len(t.Fields) {
		return nil
	}
	cp := *dt
	cp.Fields = append([]*core.DropType(nil), dt.Fields...)
	masked := false
	for i, f := range t.Fields {
		if moved[f.Name] {
			cp.Fields[i] = &core.DropType{Kind: core.DescScalar, FragID: -1}
			masked = true
		}
	}
	if !masked {
		return nil
	}
	if alloc != nil {
		cp.FragID = alloc(&cp)
	}
	return &cp
}

// DropTypeHasOwnedContainer 类型树里是否含数组/Map（**本体**需要释放的容器）。
//
// 与 DropTypeNeedsRelease 的区别：后者只判断堆内容（string/Map 的元素、
// 用户析构），用于「本体落栈还是堆」。但数组/Map 的**本体**（cell + 数据段）
// 是独立分配（静态 region 的 arrayNewH/mapNew），即使元素全标量
// （`[]i64`）也必须释放本体，否则每个数组都泄漏一个身份单元。
//
// 区域继承返回的结构体（本体在 arena、不 free）靠这个判断决定是否仍需
// release_desc（释放字段里的静态容器本体）。
func DropTypeHasOwnedContainer(dt *core.DropType) bool {
	return dropTypeHasOwnedContainerIn(dt, map[*core.DropType]bool{})
}

func dropTypeHasOwnedContainerIn(dt *core.DropType, seen map[*core.DropType]bool) bool {
	if dt == nil || seen[dt] {
		return false
	}
	seen[dt] = true
	switch dt.Kind {
	case core.DescArray, core.DescMap, core.DescUser:
		return true
	case core.DescStruct:
		for _, f := range dt.Fields {
			if dropTypeHasOwnedContainerIn(f, seen) {
				return true
			}
		}
		return false
	case core.DescEnum:
		for _, vs := range dt.Variants {
			for _, f := range vs {
				if dropTypeHasOwnedContainerIn(f, seen) {
					return true
				}
			}
		}
		return false
	}
	return false
}

// nonInlineDropType 把「内联槽」描述复制成「独立本体（指针）」描述。
//
// 描述必须与**表示**一致：OwnOnStack 的值本体在槽里（inline），析构按字段
// 字节释放、不 free 本体；OwnOnHeap 的值由翻译层用 struct.new 分配独立
// 本体（指针），析构必须 free 本体。语义层把值结构体定型为 OwnOnHeap
// （被 move/逃逸）时，若仍带着 inline 描述，降低层会生成空析构
// （实测 `Wrap{i128}` 每次构造泄漏 16 字节）。
func nonInlineDropType(dt *core.DropType) *core.DropType {
	if dt == nil || !dt.Inline {
		return dt
	}
	cp := *dt
	cp.Inline = false
	cp.Size = 0
	return &cp
}
