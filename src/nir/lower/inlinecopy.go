package nirlower

import (
	"Nsoar/nir"
	"sort"
	"strings"
)

// ============================================================================
// P2b-2：内联值结构体的字段级复制
//
// 值结构体在父结构体字段位置是**内联字节**（MAL §6.1）。写入该字段时不能
// 直接存指针，也不能无脑 memcpy（字符串/闭包字段是 ARC 指针，复制需 retain）。
// 这里生成 `inlinecopy_<hash>(dst i8*, src i8*)`：从源 blob 按字段语义复制
// 到目标内联存储。clone 生成器与 StructSet 降级共用同一份实现。
// ============================================================================

// isInlineValueType 该类型在数组元素/Map 值位置是否按内联字节布局。
func (l *lowerer) isInlineValueType(typ string) bool {
	if l.module == nil {
		return false
	}
	_, ok := l.module.InlineValueSize(typ)
	return ok
}

// generateInlineCopyFuncs 为模块内所有可内联值结构体预生成字段复制函数，
// 供 codegen 的数组元素/Map 值写入直接调用（与 StructSet 共用实现）。
func (l *lowerer) generateInlineCopyFuncs() {
	if l.module == nil || !l.module.ValueInline {
		return
	}
	l.module.InlineCopyFuncs = make(map[string]string, len(l.module.StructLayouts))
	l.module.InlineReleaseFuncs = make(map[string]string, len(l.module.StructLayouts))
	names := make([]string, 0, len(l.module.StructLayouts))
	for typ := range l.module.StructLayouts {
		names = append(names, typ)
	}
	sort.Strings(names)
	for _, typ := range names {
		if n, ok := l.inlineNodeOfType(typ, map[string]bool{}); ok {
			if fn, ok2 := l.ensureInlineCopy(n); ok2 && fn != "" {
				l.module.InlineCopyFuncs[typ] = fn
			}
			// 槽级释放：内联变量槽里装的就是结构体**本体字节**（本体不归
			// 槽所有，属于宿主栈帧/大块），所以必须用 release 变体
			// （structrel_*，只逐字段释放、不回收本体）。
			//
			// 注意不能用 structdrop_*：那是「值独占本体」的语义，末尾会走
			// nsoar_free_body 回收本体。它现在对 inlineVal 节点恰好不发回收
			// 指令，但那是 emitStructDropFunc 内部的守卫，不是调用点的契约；
			// 把意图放在调用名上，才不会在后续重构里被悄悄改坏
			// （详见 lowerer.structRels 的说明）。
			if nodeNeedsRelease(n) {
				if fn, ok2 := l.ensureStructRel(n); ok2 && fn != "" {
					l.module.InlineReleaseFuncs[typ] = fn
				}
			}
		}
	}
}

// inlineNodeOfType 由 Module.StructLayouts 构造值结构体的内联 descNode。
func (l *lowerer) inlineNodeOfType(typ string, seen map[string]bool) (descNode, bool) {
	sz, ok := l.module.InlineValueSize(typ)
	if !ok || seen[typ] {
		return descNode{}, false
	}
	ftypes, ok := l.module.StructLayouts[typ]
	if !ok {
		return descNode{}, false
	}
	seen[typ] = true
	defer delete(seen, typ)
	n := descNode{kind: 'S', inlineVal: true, size: sz}
	for _, ft := range ftypes {
		child, ok := l.inlineFieldNode(ft, seen)
		if !ok {
			return descNode{}, false
		}
		n.fields = append(n.fields, child)
	}
	return n, true
}

func (l *lowerer) inlineFieldNode(ft string, seen map[string]bool) (descNode, bool) {
	switch ft {
	case "string":
		return descNode{kind: 's'}, true
	case "i128", "u128":
		return descNode{kind: 'w'}, true
	case "i1", "bool", "i8", "u8", "i16", "u16", "i32", "u32", "i64", "u64", "f32", "f64", "isize", "usize":
		return descNode{kind: 'i'}, true
	}
	if strings.HasPrefix(ft, "fn_") {
		return descNode{kind: 'f'}, true
	}
	if _, ok := l.module.InlineValueSize(ft); ok {
		return l.inlineNodeOfType(ft, seen)
	}
	return descNode{}, false
}

// lowerStructSet 把「内联值结构体字段写入」降级成字段级复制调用；
// 其余字段形态保持原指令（由 codegen 直接发射）。
func (l *lowerer) lowerStructSet(inst *nir.StructSetInst) []nir.Instruction {
	if inst.FieldDrop == nil || l.module == nil || !l.module.ValueInline {
		return []nir.Instruction{inst}
	}
	if isInternalStructObj(inst.ObjType) {
		return []nir.Instruction{inst}
	}
	node := l.coreDescNode(inst.FieldDrop, false)
	if !node.inlineVal {
		return []nir.Instruction{inst}
	}

	base := nir.Value(inst.Obj)
	var out []nir.Instruction
	if l.module.IsHandleType(inst.ObjType) {
		ptr := &nir.VirtualRegister{ID: l.nextVRID()}
		out = append(out, &nir.CallInst{Result: ptr, Func: "nsoar_handle_to_ptr",
			Args: []nir.Value{inst.Obj}, RetType: "i8*"})
		base = ptr
	}
	addr := &nir.VirtualRegister{ID: l.nextVRID()}
	out = append(out, &nir.ElemAddrInst{Result: addr, Base: base, Offset: inst.FieldOffset})
	if ci, ok := inst.Val.(*nir.ConstInt); ok && ci.Val == 0 {
		out = append(out, &nir.CallInst{Func: "nsoar_memzero",
			Args: []nir.Value{addr, &nir.ConstInt{Val: node.size}}, RetType: "void"})
		return out
	}
	fn, ok := l.ensureInlineCopy(node)
	if !ok {
		// 无法展开的形态：保持原指令（codegen 的兜底路径）。
		return []nir.Instruction{inst}
	}
	out = append(out, &nir.CallInst{Func: fn, Args: []nir.Value{addr, inst.Val}, RetType: "void"})
	return out
}

// isInternalStructObj Option / 错误元组 / tagged 枚举 / 闭包使用专用布局，
// 不参与值内联（与 codegen.inlineFieldSize 同规则）。
func isInternalStructObj(objType string) bool {
	return strings.HasPrefix(objType, "Option_") ||
		strings.HasPrefix(objType, "__tuple_") ||
		strings.HasSuffix(objType, "_tagged") ||
		objType == "closure"
}

// ensureInlineCopy 生成（必要时复用）内联字段复制函数。
func (l *lowerer) ensureInlineCopy(n descNode) (string, bool) {
	if !n.inlineVal || !l.nodeSupported(n) {
		return "", false
	}
	key := serialize(n)
	if l.inlineCopies == nil {
		l.inlineCopies = make(map[string]string)
	}
	if name, ok := l.inlineCopies[key]; ok {
		return name, name != ""
	}
	name := "inlinecopy_" + descHash(key)
	l.inlineCopies[key] = name

	fn := nir.NewFunction(name, "void")
	fn.AddParam("dst", "i8*")
	fn.AddParam("src", "i8*")
	vreg := func() *nir.VirtualRegister { return &nir.VirtualRegister{ID: l.nextVRID()} }
	e := fn.NewBlock("entry")
	dst := vreg()
	e.AddInst(&nir.ValRefInst{Result: dst, Name: "dst", Typ: "i8*"})
	src := vreg()
	e.AddInst(&nir.ValRefInst{Result: src, Name: "src", Typ: "i8*"})
	cloneInlineInto(e, src, dst, n, vreg)
	e.SetTerminator(&nir.ReturnInst{})
	l.module.AddFunction(fn)
	return name, true
}
