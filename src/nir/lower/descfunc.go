package nirlower

import (
	"Nsoar/core"
	"Nsoar/nir"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
)

// ============================================================================
// S2：析构的编译期展开（MAL §5.3 / §9.7）
//
// 生成三类函数（都不进运行时 desc 解释器）：
//
//	structdrop_<hash>(p i8*)      释放 p 处结构体本体的字段（入口自带判空）
//	arrdrop_<hash>(h i64)         释放数组的每个元素
//	mapdrop_<hash>(ctx,k,v)       Map 遍历回调（配合 nsoar_map_walk_h）
//
// 支持范围（本阶段）：desc 节点 i / w / s / S（含嵌套 S）/ a / A（含嵌套数组，
// 值槽是句柄）/ T（带载荷枚举）/ D（用户析构，ID 可反查时直调）/ '@N' 表引用，
// 含**成环**的递归类型（'R' 节点 + 先占名后生成的 fragdrop 自递归函数）。
// 函数值（f）、Map 节点与 ID 不可反查的用户析构仍交给 desc 深释放。
//
// 约束：编译器不读容器头（MAL §9.8）——数组长度/元素地址走运行时访问器
// `nsoar_array_data_h` / `nsoar_array_len` / `nsoar_array_get`；Map 遍历走
// `nsoar_map_walk_h`。
//
// 函数按**节点序列化**去重：不同来源的描述只要结构相同就复用同一函数。
// ============================================================================

// generateArrayDropFuncs 在降级前扫描所有 DropInst，规划数组/结构体/Map 的
// 编译期析构。lowerDrop 只查表，不在降级迭代中追加函数。
func (l *lowerer) generateArrayDropFuncs() {
	l.arrayDrops = map[string]string{}
	l.enumDrops = map[string]string{}
	l.structDrops = map[string]string{}
	l.mapDrops = map[string]string{}
	l.mapCbs = map[string]string{}
	l.userDrops = map[string]string{}
	l.fragDrops = map[string]string{}
	l.structRels = map[string]string{}
	l.enumRels = map[string]string{}
	l.fragRels = map[string]string{}

	for _, fn := range l.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				d, ok := inst.(*nir.DropInst)
				if !ok {
					continue
				}
				if d.DropType == nil {
					continue
				}
				root, ok2 := l.dropRoot(d)
				if !ok2 {
					continue
				}
				switch root.kind {
				case 'a', 'A':
					l.ensureArrayDrop(root)
				case 'm':
					l.planMapDrop(root)
				case 'S':
					if l.nodeSupported(root) {
						l.ensureStructDrop(root)
						// 栈本体（本体不归调用方）另需 release 变体：
						// lowerDrop 的 inlineDescRelease 只查表、不在降级
						// 迭代中追加函数。
						if d.Kind == core.DropStack {
							l.ensureStructRel(root)
						}
					}
				case 'T':
					if l.nodeSupported(root) {
						l.ensureEnumDrop(root)
						if d.Kind == core.DropStack {
							l.ensureEnumRel(root)
						}
					}
				case 'D':
					// 用户析构：ID 可反查时生成判空包装并直接调用。
					if l.nodeSupported(root) {
						l.ensureChild(root)
					}
				}
			}
		}
	}
}

// planMapDrop 规划一个 Map 的析构，生成 mapdrop_<hash>(h i64)：
//  1. 如需释放键/值，先 nsoar_map_walk_h 调回调；
//  2. 再 nsoar_map_free_storage 回收节点/桶/控制块。
//
// 即使键与值都无需析构，也必须生成（存储仍要回收）。
func (l *lowerer) planMapDrop(root descNode) {
	l.ensureMapDrop(root)
}

// ensureMapDrop 取得（必要时生成）Map 的完整析构函数。
func (l *lowerer) ensureMapDrop(n descNode) (string, bool) {
	if n.kind != 'm' || len(n.fields) != 1 {
		return "", false
	}
	key := serialize(n)
	if name, ok := l.mapDrops[key]; ok {
		return name, name != ""
	}
	if !l.nodeSupported(n) {
		return "", false
	}
	val := n.fields[0]
	cb := ""
	if n.keyKind == 's' || nodeNeedsRelease(val) {
		var ok bool
		cb, ok = l.ensureMapCallback(n.keyKind, val)
		if !ok {
			return "", false
		}
	}
	name := "mapdrop_" + descHash(key)
	l.mapDrops[key] = name
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	fn := nir.NewFunction(name, "void")
	fn.AddParam("h", "i64")
	entry := fn.NewBlock("entry")
	h := vreg()
	entry.AddInst(&nir.ValRefInst{Result: h, Name: "h", Typ: "i64"})
	if cb != "" {
		cbVR := vreg()
		entry.AddInst(&nir.PtrToIntInst{Result: cbVR,
			Ptr: &nir.FunctionRef{Name: cb}, Typ: "i64"})
		entry.AddInst(&nir.CallInst{Func: "nsoar_map_walk_h",
			Args: []nir.Value{h, cbVR, &nir.ConstInt{Val: 0},
				&nir.ConstInt{Val: val.width()}},
			RetType: "void"})
	}
	entry.AddInst(&nir.CallInst{Func: "nsoar_map_free_storage",
		Args:    []nir.Value{h, &nir.ConstInt{Val: val.width()}},
		RetType: "void"})
	entry.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
	return name, true
}

func descHash(key string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return fmt.Sprintf("%08x", h.Sum32())
}

// nodeNeedsRelease 该描述是否含有需要释放的堆内容（递归看字段/元素/变体）。
func nodeNeedsRelease(n descNode) bool {
	switch n.kind {
	case 's':
		return true
	case 'D', 'f', 'm', 'R':
		// 用户析构 / 函数值 / Map：一定含堆内容（Map/函数值本阶段不支持，
		// 父类型会因 nodeSupported=false 回退 desc，不会静默跳过释放）。
		return true
	case 'S':
		if n.pooled {
			return true // Option 池对象：必须回收
		}
		// 句柄结构体：本体是独立分配（struct.new + ptr_to_handle），即使
		// 字段全惰性也必须回收本体（emitStructDropFunc 的 static_free_handle）。
		// 返回 false 会让 ensureValDrop 选 noop → `Box<i64>{value:x}` 泄漏本体。
		if n.handle {
			return true
		}
		// 非内联结构体：本体是**独立分配**（struct.new 指针），即使字段全
		// 惰性也必须回收本体（emitStructDropFunc 的 nsoar_free_body）。
		// 内联槽值（inlineVal）的本体在槽里，才不需要 free。
		if !n.inlineVal {
			return true
		}
		for _, f := range n.fields {
			if nodeNeedsRelease(f) {
				return true
			}
		}
	case 'a', 'A':
		// 数组**本体**（身份单元 + 数据段）恒为独立分配：即使元素全是标量、
		// 无需逐元素释放，也必须回收本体。返回 elem 的判据会让
		// `ensureValDrop` 选 noop → `first([i])`、`for x in [1,2]` 泄漏数组。
		return true
	case 'T':
		// 句柄枚举：本体同样需要回收（emitEnumDropFunc 的 static_free_handle）。
		if n.handle {
			return true
		}
		for _, vs := range n.variants {
			for _, f := range vs {
				if nodeNeedsRelease(f) {
					return true
				}
			}
		}
	}
	return false
}

// nodeSimpleStruct 字段只含 i/w/s 的结构体（可完全内联，无需子函数）。
func nodeSimpleStruct(n descNode) bool {
	if n.kind != 'S' || n.pooled {
		return false
	}
	for _, f := range n.fields {
		if f.kind != 'i' && f.kind != 'w' && f.kind != 's' {
			return false
		}
	}
	return true
}

// nodeSupported 本阶段可静态展开的形态（递归定义）。
//
// 'R'（成环表引用）按表解析片段本体；seen 记录已在展开栈上的片段，回边直接
// 视为可展开（该片段自身的检查会在同一趟里给出结论，回边不会掩盖不可展开项）。
func (l *lowerer) nodeSupported(n descNode) bool {
	return l.nodeSupportedIn(n, map[string]bool{})
}

func (l *lowerer) nodeSupportedIn(n descNode, seen map[string]bool) bool {
	switch n.kind {
	case 'i', 'w', 's':
		return true
	case 'f':
		// 函数值：ARC release（运行时 nsoar_closure_release 自带判空）。
		return true
	case 'S':
		if n.pooled {
			return true
		}
		for _, f := range n.fields {
			if !l.nodeSupportedIn(f, seen) {
				return false
			}
		}
		return true
	case 'a', 'A':
		return len(n.fields) == 1 && l.nodeSupportedIn(n.fields[0], seen)
	case 'T':
		for _, vs := range n.variants {
			for _, f := range vs {
				if !l.nodeSupportedIn(f, seen) {
					return false
				}
			}
		}
		return true
	case 'D':
		// 用户析构：ID 能反查到函数名即可直接调用。
		return n.dropper != ""
	case 'm':
		// Map 值：遍历原语 + 生成回调（布局只在运行时）。
		return len(n.fields) == 1 && l.nodeSupportedIn(n.fields[0], seen)
	case 'R':
		key := n.table + "\x00" + strconv.Itoa(n.frag)
		if seen[key] {
			return true // 回边：片段本体的检查由外层这一趟负责
		}
		frag := descFragment(n.table, n.frag)
		if frag == "" {
			return false
		}
		seen[key] = true
		sub := &descCursor{s: frag, table: n.table,
			seen: map[int]bool{n.frag: true}, tbl: l.descTables()}
		root, ok := sub.parse()
		return ok && l.nodeSupportedIn(root, seen)
	}
	return false
}

// firstUnsupported 诊断用：返回第一个无法静态展开的子节点描述（空串=无）。
// 仅在 ensureValDrop 已判定失败后调用，正常路径不付出额外遍历。
func (l *lowerer) firstUnsupported(n descNode) string {
	return l.firstUnsupportedIn(n, map[string]bool{})
}

func (l *lowerer) firstUnsupportedIn(n descNode, seen map[string]bool) string {
	switch n.kind {
	case 'i', 'w', 's', 'f':
		return ""
	case 'S':
		if n.pooled {
			return ""
		}
		for _, f := range n.fields {
			if s := l.firstUnsupportedIn(f, seen); s != "" {
				return s
			}
		}
		return ""
	case 'a', 'A':
		if len(n.fields) != 1 {
			return "a-arity:" + serialize(n)
		}
		return l.firstUnsupportedIn(n.fields[0], seen)
	case 'T':
		for _, vs := range n.variants {
			for _, f := range vs {
				if s := l.firstUnsupportedIn(f, seen); s != "" {
					return s
				}
			}
		}
		return ""
	case 'D':
		if n.dropper == "" {
			return "D-no-dropper:" + serialize(n)
		}
		return ""
	case 'm':
		if len(n.fields) != 1 {
			return "m-arity:" + serialize(n)
		}
		return l.firstUnsupportedIn(n.fields[0], seen)
	case 'R':
		key := n.table + "\x00" + strconv.Itoa(n.frag)
		if seen[key] {
			return ""
		}
		frag := descFragment(n.table, n.frag)
		if frag == "" {
			return "R-missing:" + strconv.Itoa(n.frag)
		}
		seen[key] = true
		sub := &descCursor{s: frag, table: n.table,
			seen: map[int]bool{n.frag: true}, tbl: l.descTables()}
		root, ok := sub.parse()
		if !ok {
			return "R-parse-fail:" + strconv.Itoa(n.frag)
		}
		return l.firstUnsupportedIn(root, seen)
	}
	return "kind:" + string(n.kind)
}

// serialize 把节点序列化成稳定的键（用于函数去重）。
func serialize(n descNode) string {
	// 句柄节点用前缀 H 区分：同一字段结构在句柄/指针两种表示下必须生成
	// 不同的析构/克隆函数（load i64+deref vs 直接 i8*）。
	if n.handle {
		n.handle = false
		return "H" + serialize(n)
	}
	if n.inlineVal {
		n.inlineVal = false
		return "I" + strconv.FormatInt(n.size, 10) + ":" + serialize(n)
	}
	// Option 池对象与用户 `{ok bool; value T}` 结构体字段布局相同，
	// 但释放/克隆 ABI 不同，缓存键必须区分。
	if n.pooled {
		n.pooled = false
		return "P" + serialize(n)
	}
	switch n.kind {
	case 'i':
		// 窄标量数组元素（i1/i2/i4）与普通 8 字节槽必须区分：克隆/析构按
		// width() 步长读写，混用会越界（[]u8 按 8 字节步长读 → 段错误）。
		if n.scalarSize > 0 {
			return "i" + strconv.FormatInt(n.scalarSize, 10)
		}
	case 'S':
		var sb strings.Builder
		sb.WriteByte('S')
		sb.WriteString(strconv.Itoa(len(n.fields)))
		sb.WriteByte(':')
		for _, f := range n.fields {
			sb.WriteString(serialize(f))
		}
		return sb.String()
	case 'a', 'A':
		if len(n.fields) == 1 {
			return string(n.kind) + serialize(n.fields[0])
		}
	case 'T':
		var sb strings.Builder
		sb.WriteByte('T')
		sb.WriteString(strconv.Itoa(n.bodySlots))
		sb.WriteByte(':')
		sb.WriteString(strconv.Itoa(len(n.variants)))
		sb.WriteByte(':')
		for _, vs := range n.variants {
			sb.WriteString(strconv.Itoa(len(vs)))
			sb.WriteByte(':')
			for _, f := range vs {
				sb.WriteString(serialize(f))
			}
		}
		return sb.String()
	case 'D':
		return "D:" + n.dropper + ":" + n.cloner
	case 'R':
		return "R:" + descHash(n.table) + ":" + strconv.Itoa(n.frag)
	case 'm':
		if len(n.fields) == 1 {
			return "m" + string(n.keyKind) + ":" + serialize(n.fields[0])
		}
	}
	return string(n.kind)
}

// ensureArrayDrop 取得（必要时生成）数组析构函数。
//
// 返回 ("", true) 表示「元素无堆内容，整个析构是 no-op」；
// 返回 ("", false) 表示不可静态展开（交给 desc）。
func (l *lowerer) ensureArrayDrop(n descNode) (string, bool) {
	if (n.kind != 'a' && n.kind != 'A') || len(n.fields) != 1 {
		return "", false
	}
	elem := n.fields[0]
	key := serialize(n)
	if name, ok := l.arrayDrops[key]; ok {
		return name, true
	}
	if !l.nodeSupported(elem) {
		return "", false
	}
	// 先占名：元素递归回指本数组类型时（枚举载荷 `a@N-`）直接命中缓存，
	// 否则会二次生成同名函数（实测 enum/60：invalid redefinition）。
	name := "arrdrop_" + descHash(key)
	l.arrayDrops[key] = name
	elemChild := ""
	if elem.inlineVal {
		// 内联值结构体元素：析构在数组函数内直接按字段展开，无子函数。
		l.emitArrayDropFunc(name, elem, "")
		return name, true
	}
	switch elem.kind {
	case 'S':
		if !nodeSimpleStruct(elem) {
			nm, ok := l.ensureStructDrop(elem)
			if !ok {
				l.abandonReserved(name, nir.Param{Name: "h", Type: "i64"})
				delete(l.arrayDrops, key)
				return "", false
			}
			elemChild = nm
		}
	case 'T', 'D', 'a', 'A', 'm', 'R':
		nm, ok := l.ensureChild(elem)
		if !ok {
			l.abandonReserved(name, nir.Param{Name: "h", Type: "i64"})
			delete(l.arrayDrops, key)
			return "", false
		}
		if nm == "" {
			// 子节点自身无需释放元素内容：数组函数仍然要生成，
			// 由 exit 回收静态存储（数组本体 + 数据段）。
			elemChild = ""
		} else {
			elemChild = nm
		}
	}
	l.emitArrayDropFunc(name, elem, elemChild)
	return name, true
}

// abandonReserved 子节点规划失败时的收尾：
//   - 已占用的名字补一个空定义，保证成环时提前拿到的调用点不悬空符号；
//   - 从缓存删除，让上层按「不可展开」回退 desc（空定义不会被可达路径用到）。
func (l *lowerer) abandonReserved(name string, params ...nir.Param) {
	if name == "" {
		return
	}
	fn := nir.NewFunction(name, "void")
	fn.Params = params
	e := fn.NewBlock("entry")
	e.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
}

// ensureChild 取得字段/元素/值节点的子析构函数。
// 返回 ("", true) 表示该节点无需子函数（惰性值或整体 no-op）。
func (l *lowerer) ensureChild(n descNode) (string, bool) {
	switch n.kind {
	case 'S':
		return l.ensureStructDrop(n)
	case 'T':
		return l.ensureEnumDrop(n)
	case 'a', 'A':
		return l.ensureArrayDrop(n)
	case 'D':
		if n.dropper == "" {
			return "", false
		}
		return l.ensureUserDropWrapper(n.dropper, n.handle)
	case 'R':
		return l.ensureFragmentDrop(n)
	case 'm':
		return l.ensureMapDrop(n)
	}
	return "", true
}

// ensureFragmentDrop 取得（必要时生成）递归类型表片段 N 的析构函数：
//
//	fragdrop_<hash>(p i8*)   // p 指向片段类型本体（与 structdrop 同 ABI）
//
// 片段可能成环（`S1@0-` 里的 `@0-` 再指回自己）：先占名再生成，自引用字段
// 直接调用这个名字（互递归同理）。不可展开时生成走 `nsoar_release_desc`
// 的兜底函数——已占用的名字必须有定义，成环路径的调用点才不会悬空。
func (l *lowerer) ensureFragmentDrop(n descNode) (string, bool) {
	return l.ensureFragmentVariant(n, true)
}

// ensureFragmentRel 同 ensureFragmentDrop，但**不回收根本体**。
func (l *lowerer) ensureFragmentRel(n descNode) (string, bool) {
	return l.ensureFragmentVariant(n, false)
}

func (l *lowerer) ensureFragmentVariant(n descNode, freeBody bool) (string, bool) {
	key := n.table + "\x00" + strconv.Itoa(n.frag)
	cache, prefix := l.fragDrops, "fragdrop_"
	if !freeBody {
		cache, prefix = l.fragRels, "fragrel_"
	}
	if name, ok := cache[key]; ok {
		return name, name != ""
	}
	frag := descFragment(n.table, n.frag)
	if frag == "" {
		cache[key] = ""
		return "", false
	}
	// 片段自身放进 seen：片段内的 `@N`（自引用）立即变成 'R' 节点。
	c := &descCursor{s: frag, table: n.table,
		seen: map[int]bool{n.frag: true}, tbl: l.descTables()}
	root, ok := c.parse()
	if !ok || !l.nodeSupported(root) {
		cache[key] = ""
		return "", false
	}
	name := prefix + descHash(key)
	cache[key] = name // 先占名：自引用字段会取到它
	switch root.kind {
	case 'S':
		children := make([]string, len(root.fields))
		for i, f := range root.fields {
			cn, ok2 := l.ensureChild(f)
			if !ok2 {
				l.emitFragmentFallback(name, n)
				return "", false
			}
			children[i] = cn
		}
		l.emitStructDropFunc(name, root, children, freeBody)
		return name, true
	case 'T':
		children := make([][]string, len(root.variants))
		for vi, vs := range root.variants {
			children[vi] = make([]string, len(vs))
			for k, f := range vs {
				cn, ok2 := l.ensureChild(f)
				if !ok2 {
					l.emitFragmentFallback(name, n)
					return "", false
				}
				children[vi][k] = cn
			}
		}
		l.emitEnumDropFunc(name, root, children, freeBody)
		return name, true
	}
	// 片段只由 struct/enum 产生（semantic 的 descFragments），其它形态不应出现。
	cache[key] = ""
	return "", false
}

// emitFragmentFallback 为无法静态展开的片段生成 desc 兜底析构。
func (l *lowerer) emitFragmentFallback(name string, n descNode) {
	fn := nir.NewFunction(name, "void")
	fn.AddParam("p", "i8*")
	e := fn.NewBlock("entry")
	p := &nir.VirtualRegister{ID: l.nextVRID()}
	e.AddInst(&nir.ValRefInst{Result: p, Name: "p", Typ: "i8*"})
	e.AddInst(&nir.CallInst{Func: "nsoar_release_desc",
		Args: []nir.Value{p,
			&nir.ConstCString{Val: "@" + strconv.Itoa(n.frag) + "-"},
			&nir.ConstCString{Val: n.table}},
		RetType: "void"})
	e.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
}

// ensureUserDropWrapper 生成用户析构的判空包装：
//
//	userdrop_<hash>(p i8*|i64) { if p != null { <userDrop>(p) } }
//
// 字段槽/元素槽可能是空指针/空句柄（零值槽），而用户 drop 不做判空；
// 包装让调用点可以无条件调用（与 structdrop/enumdrop 入口一致）。
func (l *lowerer) ensureUserDropWrapper(dropper string, handle bool) (string, bool) {
	if dropper == "" {
		return "", false
	}
	key := dropper
	typ := "i8*"
	if handle {
		key += "\x00h"
		typ = "i64"
	}
	if name, ok := l.userDrops[key]; ok {
		return name, true
	}
	name := "userdrop_" + descHash(key)
	l.userDrops[key] = name

	fn := nir.NewFunction(name, "void")
	fn.AddParam("p", typ)
	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	p := &nir.VirtualRegister{ID: l.nextVRID()}
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "p", Typ: typ})
	nn := &nir.VirtualRegister{ID: l.nextVRID()}
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p,
		RHS: &nir.ConstInt{Val: 0}, Typ: typ})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: body, ElseBlock: exit})
	body.AddInst(&nir.CallInst{Func: dropper, Args: []nir.Value{p}, RetType: "void"})
	body.SetTerminator(&nir.BranchInst{Target: exit})
	exit.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
	return name, true
}

// emitNodeRelease 对「基址 base + 偏移 off」处的值发射释放：
//
//	s → load i8* + string_release
//	S/T → load 本体指针 + 子 structdrop/enumdrop（两者入口自带判空）
//	a/A → load 句柄 i64 + 子 arrdrop（自带 nil 处理）
//
// child 为空表示该节点无需子函数（整体 no-op）。
func emitNodeRelease(block *nir.BasicBlock, base nir.Value, off int64, n descNode, child string, vreg func() *nir.VirtualRegister) {
	switch n.kind {
	case 's':
		addr := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: addr, Base: base, Offset: off})
		v := vreg()
		block.AddInst(&nir.LoadInst{Result: v, Typ: "i8*", Ptr: addr})
		block.AddInst(&nir.CallInst{Func: "nsoar_string_release",
			Args: []nir.Value{v}, RetType: "void"})
	case 'S', 'T', 'D', 'R':
		if child == "" {
			return
		}
		addr := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: addr, Base: base, Offset: off})
		v := vreg()
		typ := "i8*"
		if n.handle {
			typ = "i64"
		}
		block.AddInst(&nir.LoadInst{Result: v, Typ: typ, Ptr: addr})
		block.AddInst(&nir.CallInst{Func: child, Args: []nir.Value{v}, RetType: "void"})
	case 'a', 'A':
		if child == "" {
			return
		}
		addr := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: addr, Base: base, Offset: off})
		v := vreg()
		block.AddInst(&nir.LoadInst{Result: v, Typ: "i64", Ptr: addr})
		block.AddInst(&nir.CallInst{Func: child, Args: []nir.Value{v}, RetType: "void"})
	case 'f':
		// 函数值：ARC 递减（nsoar_closure_release 自带判空）。
		addr := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: addr, Base: base, Offset: off})
		v := vreg()
		block.AddInst(&nir.LoadInst{Result: v, Typ: "i8*", Ptr: addr})
		block.AddInst(&nir.CallInst{Func: "nsoar_closure_release",
			Args: []nir.Value{v}, RetType: "void"})
	case 'm':
		// Map：槽里是句柄 i64；child 是生成的 mapdrop（释放键/值 +
		// 回收节点/桶/控制块）。
		if child == "" || len(n.fields) != 1 {
			return
		}
		addr := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: addr, Base: base, Offset: off})
		v := vreg()
		block.AddInst(&nir.LoadInst{Result: v, Typ: "i64", Ptr: addr})
		block.AddInst(&nir.CallInst{Func: child, Args: []nir.Value{v}, RetType: "void"})
	}
}

// emitInlineRelease 释放**内联值结构体字段**：base+off 是本体地址，
// 字段按偏移递归（string/闭包 ARC、嵌套内联结构体），不加载外层指针。
func emitInlineRelease(block *nir.BasicBlock, base nir.Value, off int64,
	n descNode, vreg func() *nir.VirtualRegister) {
	var foff int64
	for _, f := range n.fields {
		addr := vreg()
		block.AddInst(&nir.ElemAddrInst{Result: addr, Base: base, Offset: off + foff})
		switch {
		case f.inlineVal:
			emitInlineRelease(block, base, off+foff, f, vreg)
		case f.kind == 's':
			v := vreg()
			block.AddInst(&nir.LoadInst{Result: v, Typ: "i8*", Ptr: addr})
			block.AddInst(&nir.CallInst{Func: "nsoar_string_release",
				Args: []nir.Value{v}, RetType: "void"})
		case f.kind == 'f':
			v := vreg()
			block.AddInst(&nir.LoadInst{Result: v, Typ: "i8*", Ptr: addr})
			block.AddInst(&nir.CallInst{Func: "nsoar_closure_release",
				Args: []nir.Value{v}, RetType: "void"})
		}
		foff += fieldWidth(f)
	}
}

// ensureStructDrop 取得（必要时生成）结构体本体的析构函数。
//
// 函数入口自带判空（堆结构体指针可能为空、数组元素槽可能为零值），
// 因此调用方可以在任何地方无条件调用。
func (l *lowerer) ensureStructDrop(n descNode) (string, bool) {
	return l.ensureStructVariant(n, true)
}

// ensureStructRel 同 ensureStructDrop，但**不回收根本体**
// （对应 nsoar_release_desc：本体不归调用方所有）。见 lowerer.structRels。
func (l *lowerer) ensureStructRel(n descNode) (string, bool) {
	return l.ensureStructVariant(n, false)
}

func (l *lowerer) ensureStructVariant(n descNode, freeBody bool) (string, bool) {
	if n.kind != 'S' || !l.nodeSupported(n) {
		return "", false
	}
	key := serialize(n)
	cache, prefix := l.structDrops, "structdrop_"
	if !freeBody {
		cache, prefix = l.structRels, "structrel_"
	}
	if name, ok := cache[key]; ok {
		return name, name != ""
	}
	// 先占名：字段递归回指本结构体时直接命中缓存（同 ensureArrayDrop）。
	name := prefix + descHash(key)
	cache[key] = name
	children := make([]string, len(n.fields))
	if n.pooled {
		// Option<T>：本体由运行时池回收，但 value 槽（偏移 8）可能持有
		// string/容器/结构体——必须先按类型析构值，再回收 Option 块。
		for i, f := range n.fields {
			cn, ok := l.ensureChild(f)
			if !ok {
				l.abandonReserved(name, nir.Param{Name: "p", Type: "i8*"})
				delete(cache, key)
				return "", false
			}
			children[i] = cn
		}
		l.emitStructDropFunc(name, n, children, freeBody)
		return name, true
	}
	for i, f := range n.fields {
		if f.inlineVal {
			continue // 内联字段由父函数直接处理，不生成子函数
		}
		cn, ok := l.ensureChild(f)
		if !ok {
			l.abandonReserved(name, nir.Param{Name: "p", Type: "i8*"})
			delete(cache, key)
			return "", false
		}
		children[i] = cn
	}
	l.emitStructDropFunc(name, n, children, freeBody)
	return name, true
}

// emitStructDropFunc 生成 structdrop(p i8*)。
// children[i] 非空时是第 i 个字段的析构函数（结构体本体或数组句柄）。
//
// freeBody 控制**根本体**是否回收（见 lowerer.structRels 的说明）：drop
// 语义为 true；release 语义（本体不归调用方所有，如数组元素槽）为 false。
func (l *lowerer) emitStructDropFunc(name string, n descNode, children []string, freeBody bool) {
	fn := nir.NewFunction(name, "void")
	typ := "i8*"
	if n.handle {
		typ = "i64"
	}
	fn.AddParam("p", typ)

	entry := fn.NewBlock("entry")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")

	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	p := vreg()
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "p", Typ: typ})
	nn := vreg()
	var zero nir.Value = &nir.ConstInt{Val: 0}
	if n.handle {
		zero = &nir.ConstInt{Val: 0}
	}
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p, RHS: zero, Typ: typ})
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: body, ElseBlock: exit})

	if n.pooled {
		// Option<T> 本体是运行时池对象：先按类型析构 value 槽，再回收块。
		// 布局 [ok@0][value@8]；标量 value 无需处理。
		var off int64
		for i, f := range n.fields {
			if f.kind != 'i' && f.kind != 'w' {
				if f.inlineVal {
					// 值本身是内联值结构体，但 Option 槽里存的是本体指针。
					if children[i] != "" {
						addr := vreg()
						body.AddInst(&nir.ElemAddrInst{Result: addr, Base: p, Offset: off})
						v := vreg()
						body.AddInst(&nir.LoadInst{Result: v, Typ: "i8*", Ptr: addr})
						body.AddInst(&nir.CallInst{Func: children[i],
							Args: []nir.Value{v}, RetType: "void"})
					}
				} else {
					emitNodeRelease(body, p, off, f, children[i], vreg)
				}
			}
			off += fieldWidth(f)
		}
		body.AddInst(&nir.CallInst{Func: "nsoar_option_free",
			Args: []nir.Value{p}, RetType: "void"})
		body.SetTerminator(&nir.BranchInst{Target: exit})
		exit.SetTerminator(&nir.ReturnInst{})
		l.module.AddFunction(fn)
		return
	}

	base := p
	if n.handle {
		base = vreg()
		body.AddInst(&nir.CallInst{Result: base, Func: "nsoar_handle_to_ptr",
			Args: []nir.Value{p}, RetType: "i8*"})
	}

	var off int64
	for i, f := range n.fields {
		if f.inlineVal {
			emitInlineRelease(body, base, off, f, vreg)
		} else {
			emitNodeRelease(body, base, off, f, children[i], vreg)
		}
		off += fieldWidth(f)
	}
	// 句柄结构体本体可能是静态 region 的独立分配（structNew/clone）；
	// 字段释放完后回收本体。arena 句柄由 region 回滚回收，函数内 no-op。
	if !freeBody {
		// release 语义：本体不归调用方所有（数组元素槽 / 内联值槽 /
		// 只读形参视图），只释放堆字段。
	} else if n.handle {
		body.AddInst(&nir.CallInst{Func: "nsoar_static_free_handle",
			Args: []nir.Value{p}, RetType: "void"})
	} else if !n.inlineVal {
		// 非内联、非句柄的结构体值：本体是独立分配（`nsoar_struct_new`，
		// 静态 region），字段释放后必须回收本体。内联值结构体的本体在槽里
		// （inlineVal），不能 free。漏掉这一支会让每个「含 string/容器字段
		// 的非句柄结构体」或「i128 值结构体」泄漏一份本体
		// （实测 Wrap{i128} 循环 30 万次 OOM）。
		body.AddInst(&nir.CallInst{Func: "nsoar_free_body",
			Args: []nir.Value{p}, RetType: "void"})
	}
	body.SetTerminator(&nir.BranchInst{Target: exit})
	exit.SetTerminator(&nir.ReturnInst{})

	l.module.AddFunction(fn)
}

// ensureEnumDrop 取得（必要时生成）带载荷枚举的析构函数：
//
//	enumdrop_<hash>(p i8*)   // p 指向枚举本体（槽 0 是 tag）
//
// 入口自带判空；按 tag 分派到对应变体的字段释放（字段从偏移 8 起）。
func (l *lowerer) ensureEnumDrop(n descNode) (string, bool) {
	return l.ensureEnumVariant(n, true)
}

// ensureEnumRel 同 ensureEnumDrop，但**不回收根本体**。
func (l *lowerer) ensureEnumRel(n descNode) (string, bool) {
	return l.ensureEnumVariant(n, false)
}

func (l *lowerer) ensureEnumVariant(n descNode, freeBody bool) (string, bool) {
	if n.kind != 'T' || !l.nodeSupported(n) {
		return "", false
	}
	key := serialize(n)
	cache, prefix := l.enumDrops, "enumdrop_"
	if !freeBody {
		cache, prefix = l.enumRels, "enumrel_"
	}
	if name, ok := cache[key]; ok {
		return name, name != ""
	}
	// 先占名：变体字段递归回指本枚举时直接命中缓存（同 ensureArrayDrop）。
	name := prefix + descHash(key)
	cache[key] = name
	children := make([][]string, len(n.variants))
	for vi, vs := range n.variants {
		children[vi] = make([]string, len(vs))
		for k, f := range vs {
			cn, ok := l.ensureChild(f)
			if !ok {
				l.abandonReserved(name, nir.Param{Name: "p", Type: "i8*"})
				delete(cache, key)
				return "", false
			}
			children[vi][k] = cn
		}
	}
	l.emitEnumDropFunc(name, n, children, freeBody)
	return name, true
}

// emitEnumDropFunc 生成 enumdrop(p i8*)。
// freeBody 同 emitStructDropFunc：drop 为 true，release 为 false。
func (l *lowerer) emitEnumDropFunc(name string, n descNode, children [][]string, freeBody bool) {
	fn := nir.NewFunction(name, "void")
	typ := "i8*"
	if n.handle {
		typ = "i64"
	}
	fn.AddParam("p", typ)
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	entry := fn.NewBlock("entry")
	exit := fn.NewBlock("exit")

	p := vreg()
	entry.AddInst(&nir.ValRefInst{Result: p, Name: "p", Typ: typ})
	nn := vreg()
	entry.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: p,
		RHS: &nir.ConstInt{Val: 0}, Typ: typ})
	body0 := fn.NewBlock("tag")
	entry.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: body0, ElseBlock: exit})

	base := p
	if n.handle {
		base = vreg()
		body0.AddInst(&nir.CallInst{Result: base, Func: "nsoar_handle_to_ptr",
			Args: []nir.Value{p}, RetType: "i8*"})
	}

	tag := vreg()
	body0.AddInst(&nir.LoadInst{Result: tag, Typ: "i64", Ptr: base})

	varBlocks := make([]*nir.BasicBlock, len(n.variants))
	for i := range n.variants {
		varBlocks[i] = fn.NewBlock("var")
	}
	// 分派链：tag == 0 ? var0 : (tag == 1 ? var1 : … exit)
	checker := body0
	for vi := range n.variants {
		next := exit
		var nextCheck *nir.BasicBlock
		if vi+1 < len(n.variants) {
			nextCheck = fn.NewBlock("chk")
			next = nextCheck
		}
		c := vreg()
		checker.AddInst(&nir.ICmpInst{Result: c, Cond: "eq", LHS: tag,
			RHS: &nir.ConstInt{Val: int64(vi)}, Typ: "i64"})
		checker.SetTerminator(&nir.CondBranchInst{Cond: c, ThenBlock: varBlocks[vi], ElseBlock: next})
		if nextCheck != nil {
			checker = nextCheck
		}
	}
	// 每个变体：字段从偏移 8（tag 槽）之后按槽宽累加。
	for vi, vs := range n.variants {
		var off int64 = 8
		for k, f := range vs {
			emitNodeRelease(varBlocks[vi], base, off, f, children[vi][k], vreg)
			off += f.width()
		}
		varBlocks[vi].SetTerminator(&nir.BranchInst{Target: exit})
	}
	// 与 structdrop 同一规则（见 emitStructDropFunc）：句柄枚举的本体可能是
	// 静态 region 的独立分配（struct.new + ptr_to_handle）；字段释放完后必须
	// 回收本体。arena 句柄的 tag 不匹配 → 运行时 no-op，由 region 回滚回收。
	// 漏掉这一步会让每个带载荷枚举泄漏一份本体（实测 100 万次循环增长
	// 40MB；`val e := Node.Empty` 的 drop 只释放载荷、不 free 本体）。
	if freeBody && n.handle {
		exit.AddInst(&nir.CallInst{Func: "nsoar_static_free_handle",
			Args: []nir.Value{p}, RetType: "void"})
	}
	exit.SetTerminator(&nir.ReturnInst{})

	l.module.AddFunction(fn)
}

// ensureMapCallback 取得（必要时生成）Map 遍历回调：
//
//	fn(ctx i64, k i8*, v i8*)   // k/v 指向节点里的键/值槽
func (l *lowerer) ensureMapCallback(keyKind byte, val descNode) (string, bool) {
	if !l.nodeSupported(val) {
		return "", false
	}
	key := string(keyKind) + "|" + serialize(val)
	if name, ok := l.mapCbs[key]; ok {
		return name, name != ""
	}
	// 先占名：值递归回指同一 Map 类型时直接命中缓存（同 ensureArrayDrop）。
	name := "mapdrop_" + descHash(key)
	l.mapCbs[key] = name
	valChild := ""
	if !val.inlineVal && val.kind != 'i' && val.kind != 'w' {
		nm, ok := l.ensureChild(val)
		if !ok {
			l.abandonReserved(name, nir.Param{Name: "ctx", Type: "i64"}, nir.Param{Name: "k", Type: "i8*"}, nir.Param{Name: "v", Type: "i8*"})
			delete(l.mapCbs, key)
			return "", false
		}
		valChild = nm
	}
	l.emitMapCallbackFunc(name, keyKind, val, valChild)
	return name, true
}

// emitMapCallbackFunc 生成 Map 遍历回调。
func (l *lowerer) emitMapCallbackFunc(name string, keyKind byte, val descNode, valChild string) {
	fn := nir.NewFunction(name, "void")
	fn.AddParam("ctx", "i64")
	fn.AddParam("k", "i8*")
	fn.AddParam("v", "i8*")
	entry := fn.NewBlock("entry")

	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	if keyKind == 's' {
		k := vreg()
		entry.AddInst(&nir.ValRefInst{Result: k, Name: "k", Typ: "i8*"})
		ks := vreg()
		entry.AddInst(&nir.LoadInst{Result: ks, Typ: "i8*", Ptr: k})
		entry.AddInst(&nir.CallInst{Func: "nsoar_string_release",
			Args: []nir.Value{ks}, RetType: "void"})
	}
	// 值：v 指向节点里的值槽；容器槽语义：内联值结构体按本体字节
	// 逐字段释放，其余走 emitNodeRelease（指针/句柄/ARC 槽）。
	if val.kind != 'i' && val.kind != 'w' {
		v := vreg()
		entry.AddInst(&nir.ValRefInst{Result: v, Name: "v", Typ: "i8*"})
		emitNodeReleaseSlot(entry, v, val, valChild, vreg)
	}
	entry.SetTerminator(&nir.ReturnInst{})

	l.module.AddFunction(fn)
}

// emitArrayDropFunc 生成数组析构函数。
//
//	elemChild 非空：元素是复杂结构体（本体指针）或嵌套数组（句柄）。
func (l *lowerer) emitArrayDropFunc(name string, elem descNode, elemChild string) {
	fn := nir.NewFunction(name, "void")
	fn.AddParam("h", "i64")

	// 先建齐全部块（entry / cond / body [/ rel] / next / exit）。
	entry := fn.NewBlock("entry")
	cond := fn.NewBlock("cond")
	body := fn.NewBlock("body")
	var rel *nir.BasicBlock
	if elem.kind == 'S' && elemChild == "" {
		rel = fn.NewBlock("rel")
	}
	next := fn.NewBlock("next")
	exit := fn.NewBlock("exit")

	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }

	// entry: d = data(h); n = len(d); slot = 0; br cond
	h := vreg()
	entry.AddInst(&nir.ValRefInst{Result: h, Name: "h", Typ: "i64"})
	d := vreg()
	entry.AddInst(&nir.CallInst{Result: d, Func: "nsoar_array_data_h",
		Args: []nir.Value{h}, RetType: "i8*"})
	n := vreg()
	entry.AddInst(&nir.CallInst{Result: n, Func: "nsoar_array_len",
		Args: []nir.Value{d}, RetType: "i64"})
	slot := vreg()
	entry.AddInst(&nir.AllocaInst{Result: slot, Typ: "i64"})
	entry.AddInst(&nir.StoreInst{Val: &nir.ConstInt{Val: 0}, Ptr: slot})
	entry.SetTerminator(&nir.BranchInst{Target: cond})

	// cond: i = load slot; i < n ? body : exit
	i := vreg()
	cond.AddInst(&nir.LoadInst{Result: i, Typ: "i64", Ptr: slot})
	c := vreg()
	cond.AddInst(&nir.ICmpInst{Result: c, Cond: "slt", LHS: i, RHS: n, Typ: "i64"})
	cond.SetTerminator(&nir.CondBranchInst{Cond: c, ThenBlock: body, ElseBlock: exit})

	// body: p = get(d, i, elemSize)
	// 循环条件已保证 i < len 且 d 非空（n 由 d 读出），免判空/免边界检查。
	elemSize := elem.width()
	p := vreg()
	body.AddInst(&nir.CallInst{Result: p, Func: "nsoar_array_get",
		Args:         []nir.Value{d, i, &nir.ConstInt{Val: elemSize}},
		RetType:      "i8*",
		BoundsProven: true,
		NullProven:   true,
	})

	switch {
	case elem.inlineVal:
		// 内联值结构体元素：p 指向本体字节，按字段偏移直接释放
		// （字段仅标量/string/fn/嵌套值结构体，无容器句柄）。
		emitInlineRelease(body, p, 0, elem, vreg)
		body.SetTerminator(&nir.BranchInst{Target: next})
	case elem.kind == 's':
		sv := vreg()
		body.AddInst(&nir.LoadInst{Result: sv, Typ: "i8*", Ptr: p})
		body.AddInst(&nir.CallInst{Func: "nsoar_string_release",
			Args: []nir.Value{sv}, RetType: "void"})
		body.SetTerminator(&nir.BranchInst{Target: next})
	case (elem.kind == 'S' || elem.kind == 'T' || elem.kind == 'D' || elem.kind == 'R') && elemChild != "":
		// 元素槽是结构体/枚举（句柄 i64 或本体指针 i8*）；子函数自带判空。
		ev := vreg()
		typ := "i8*"
		if elem.handle {
			typ = "i64"
		}
		body.AddInst(&nir.LoadInst{Result: ev, Typ: typ, Ptr: p})
		body.AddInst(&nir.CallInst{Func: elemChild, Args: []nir.Value{ev}, RetType: "void"})
		body.SetTerminator(&nir.BranchInst{Target: next})
	case elem.kind == 'a' || elem.kind == 'A':
		// 元素槽是嵌套数组句柄（i64）；数组析构函数已含 nil 处理。
		hv := vreg()
		body.AddInst(&nir.LoadInst{Result: hv, Typ: "i64", Ptr: p})
		body.AddInst(&nir.CallInst{Func: elemChild, Args: []nir.Value{hv}, RetType: "void"})
		body.SetTerminator(&nir.BranchInst{Target: next})
	case elem.kind == 'm':
		// 元素槽是 Map 句柄（i64）；child 是生成的 mapdrop（内部遍历
		// 释放键/值 + 回收节点/桶/控制块）。
		if elemChild == "" || len(elem.fields) != 1 {
			body.SetTerminator(&nir.BranchInst{Target: next})
			break
		}
		hv := vreg()
		body.AddInst(&nir.LoadInst{Result: hv, Typ: "i64", Ptr: p})
		body.AddInst(&nir.CallInst{Func: elemChild, Args: []nir.Value{hv}, RetType: "void"})
		body.SetTerminator(&nir.BranchInst{Target: next})
	case elem.kind == 'f':
		// 函数值：ARC 递减（自带判空）。
		fv := vreg()
		body.AddInst(&nir.LoadInst{Result: fv, Typ: "i8*", Ptr: p})
		body.AddInst(&nir.CallInst{Func: "nsoar_closure_release",
			Args: []nir.Value{fv}, RetType: "void"})
		body.SetTerminator(&nir.BranchInst{Target: next})
	case elem.kind == 'S':
		// 简单结构体：判空后逐字段内联释放
		ev := vreg()
		if elem.handle {
			hv := vreg()
			body.AddInst(&nir.LoadInst{Result: hv, Typ: "i64", Ptr: p})
			body.AddInst(&nir.CallInst{Result: ev, Func: "nsoar_handle_to_ptr",
				Args: []nir.Value{hv}, RetType: "i8*"})
		} else {
			body.AddInst(&nir.LoadInst{Result: ev, Typ: "i8*", Ptr: p})
		}
		nn := vreg()
		body.AddInst(&nir.ICmpInst{Result: nn, Cond: "ne", LHS: ev,
			RHS: &nir.ConstInt{Val: 0}, Typ: "i8*"})
		body.SetTerminator(&nir.CondBranchInst{Cond: nn, ThenBlock: rel, ElseBlock: next})
		var off int64
		for _, f := range elem.fields {
			if f.kind == 's' {
				addr := vreg()
				rel.AddInst(&nir.ElemAddrInst{Result: addr, Base: ev, Offset: off})
				fv := vreg()
				rel.AddInst(&nir.LoadInst{Result: fv, Typ: "i8*", Ptr: addr})
				rel.AddInst(&nir.CallInst{Func: "nsoar_string_release",
					Args: []nir.Value{fv}, RetType: "void"})
			}
			off += f.width()
		}
		rel.SetTerminator(&nir.BranchInst{Target: next})
	default:
		// 不应到达（nodeSupported 已在生成前校验）；保守收尾。
		body.SetTerminator(&nir.BranchInst{Target: next})
	}

	// next: i2 = i + 1; store; br cond
	i2 := vreg()
	next.AddInst(&nir.AddInst{Result: i2, LHS: i, RHS: &nir.ConstInt{Val: 1}, Typ: "i64"})
	next.AddInst(&nir.StoreInst{Val: i2, Ptr: slot})
	next.SetTerminator(&nir.BranchInst{Target: cond})

	exit.AddInst(&nir.CallInst{Func: "nsoar_array_free_storage",
		Args:    []nir.Value{h, &nir.ConstInt{Val: elemSize}},
		RetType: "void"})
	exit.SetTerminator(&nir.ReturnInst{})

	l.module.AddFunction(fn)
}
