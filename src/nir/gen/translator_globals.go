package nirgen

import (
	"Nsoar/constexpr"
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
	"fmt"
	"path/filepath"
	"strings"
)

// registerGlobals 把语义层的全局值登记为 NIR 模块全局变量。
func (t *Translator) registerGlobals() {
	if t.globals == nil {
		return
	}
	for _, gi := range t.globals.List {
		if gi.Type == nil {
			continue
		}
		name := globalNIRName(gi)
		t.globalNIR[gi] = name
		if gi.IsExtern {
			// extern 全局变量（§9）：由 C 定义，这里只发 `external global`
			// 声明（不定义）。声明名即链接符号名（不做包前缀/下划线改写），
			// 因此 globalNIR 直接用它做 LLVM 符号名。
			t.globalNIR[gi] = gi.Name
			if !t.module.HasGlobal(gi.Name) {
				t.module.DeclareExternalGlobal(gi.Name, t.nirTypeOfCore(gi.Type))
			}
			continue
		}
		if gi.IsThreadLocal && gi.ThreadLocalABIName != "" {
			// thread_local_as：符号名就是显式 ABI 名（C 侧按它 extern）
			t.globalNIR[gi] = gi.ThreadLocalABIName
			t.module.AddThreadLocalGlobalWithABI(name, gi.ThreadLocalABIName, t.nirTypeOfCore(gi.Type))
		} else if gi.IsThreadLocal {
			t.module.AddThreadLocalGlobal(name, t.nirTypeOfCore(gi.Type))
		} else {
			t.module.AddGlobal(name, t.nirTypeOfCore(gi.Type), nil, false)
		}
	}
}

// globalNIRName 生成合法的 LLVM 全局符号名（唯一，含包/文件信息）。
func globalNIRName(gi *semantic.GlobalInfo) string {
	var b strings.Builder
	b.WriteString("g_")
	for _, r := range gi.Key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// nirTypeOfCore core.Type → NIR 类型串。
func (t *Translator) nirTypeOfCore(ty *core.Type) string {
	if ty == nil {
		return "i64"
	}
	switch ty.Kind {
	case core.TypeI8:
		return "i8"
	case core.TypeI16:
		return "i16"
	case core.TypeI32:
		return "i32"
	case core.TypeI64:
		return "i64"
	case core.TypeI128:
		return "i128"
	case core.TypeU8:
		return "u8"
	case core.TypeU16:
		return "u16"
	case core.TypeU32:
		return "u32"
	case core.TypeU64:
		return "u64"
	case core.TypeU128:
		return "u128"
	case core.TypeF32:
		return "f32"
	case core.TypeF64:
		return "f64"
	case core.TypeBool:
		return "i1"
	case core.TypeString:
		return "string"
	case core.TypeArray:
		if ty.FixedLen > 0 {
			return fixedArrayNIRType(ty.FixedLen, t.nirTypeOfCore(ty.ElemType))
		}
		return "[]" + t.nirTypeOfCore(ty.ElemType)
	case core.TypeMap:
		return "map[" + t.nirTypeOfCore(ty.KeyType) + "]" + t.nirTypeOfCore(ty.ValueType)
	case core.TypeStruct:
		return ty.Name
	case core.TypeEnum:
		// 带载荷枚举（D331）是标签结构体；纯标签枚举是 i64。
		if ty.EnumHasPayload() {
			return enumTaggedTypeName(ty.Name)
		}
		return "i64"
	case core.TypeChan:
		return "chan_" + t.nirTypeOfCore(ty.ElemType)
	case core.TypeTask:
		return "task_" + t.nirTypeOfCore(ty.ElemType)
	case core.TypeShared:
		return "shared_" + t.nirTypeOfCore(ty.ElemType)
	case core.TypePtr:
		// 裸 `ptr` → "ptr"；ptr<T> → "ptr_<elem>"（元素类型只影响 load/store）。
		if ty.ElemType == nil {
			return "ptr"
		}
		return "ptr_" + t.nirTypeOfCore(ty.ElemType)
	}
	return "i64"
}

// lookupGlobal 查找当前包/文件作用域可见的全局值。
func (t *Translator) lookupGlobal(name string) *semantic.GlobalInfo {
	if t.globals == nil {
		return nil
	}
	// 1) 当前文件可见的名字（私有 + 共享）；文件键统一为斜杠形式
	fileKey := filepath.ToSlash(filepath.Clean(t.currentFile))
	if m := t.globals.ByPkgFile[t.currentPkg+"\x00"+fileKey]; m != nil {
		if gi := m[name]; gi != nil {
			return gi
		}
	}
	// 2) 当前包的共享/导出名
	q := name
	if t.currentPkg != "" {
		q = t.currentPkg + "." + name
	}
	return t.globals.ByQualified[q]
}

// lookupQualifiedGlobal 查找 pkg.Name。
//
// **别名导入**：`impt g "mod/lib"` 时，包级全局值在语义层的 Qualified 是
// 按**可见名**登记的（`g.data`），而翻译器里的包名常常是**规范名**
// （`lib.data`）→ 直接查落空 → 全局值的类型丢失 → 下标访问报「无法确定
// 数组元素类型」（实测：把 `font` 升为顶层包后 soar 用 `impt cfont "font"`
// 别名导入，`fontData[idx]` 的 elemType 变空）。
//
// 查不到时按 `pkgAliasTargets`（可见名 → 规范名）映射一次再试。
func (t *Translator) lookupQualifiedGlobal(pkg, name string) *semantic.GlobalInfo {
	if t.globals == nil {
		return nil
	}
	if gi := t.globals.ByQualified[pkg+"."+name]; gi != nil {
		return gi
	}
	// 别名 → 规范名
	if canonical, ok := t.pkgAliasTargets[pkg]; ok && canonical != "" && canonical != pkg {
		if gi := t.globals.ByQualified[canonical+"."+name]; gi != nil {
			return gi
		}
	}
	// 规范名 → 别名（语义层按可见名登记时：`ccss.data`）
	for visible, canonical := range t.pkgAliasTargets {
		if canonical != pkg {
			continue
		}
		if gi := t.globals.ByQualified[visible+"."+name]; gi != nil {
			return gi
		}
	}
	return nil
}

// materializeConst 把一个常量值物化为 NIR 值（复合值每次新建副本）。
func (t *Translator) materializeConst(block *nir.BasicBlock, v *constexpr.Value) nir.Value {
	return t.materializeConstIn(block, v, false)
}

// materializeConstIn inContainer：当前值将写入数组元素槽。内联值结构体
// 元素在槽里按**字段内联**存储（lowerArrSet 做字段级复制），因此源本体
// 放栈即可；堆本体被复制后无人释放（embed/02 的 Part 数组实测泄漏）。
func (t *Translator) materializeConstIn(block *nir.BasicBlock, v *constexpr.Value, inContainer bool) nir.Value {
	switch v.Kind {
	case constexpr.KindInt:
		if v.Big != "" {
			return &nir.ConstInt{BigVal: v.Big}
		}
		return &nir.ConstInt{Val: v.Int}
	case constexpr.KindFloat:
		return &nir.ConstFloat{Val: v.Float}
	case constexpr.KindBool:
		return &nir.ConstBool{Val: v.Bool}
	case constexpr.KindString:
		return &nir.ConstString{Val: v.Str, ID: t.module.AddString(v.Str)}
	case constexpr.KindArray:
		elem := t.nirTypeOfCore(v.Type.ElemType)
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ArrNewInst{Result: vr, ElemType: elem, Size: &nir.ConstInt{Val: int64(len(v.Elems))}})
		for i := range v.Elems {
			ev := t.materializeConstIn(block, &v.Elems[i], true)
			block.AddInst(&nir.ArrSetInst{Arr: vr, Index: &nir.ConstInt{Val: int64(i)}, Val: ev,
				ElemType: elem,
				// 常量数组物化：i < len(Elems) 且 ArrNew 的 count 就是 len(Elems)。
				BoundsProven: true})
		}
		return vr
	case constexpr.KindMap:
		valTyp := "i64"
		if v.Type != nil && v.Type.ValueType != nil {
			valTyp = t.nirTypeOfCore(v.Type.ValueType)
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		// 常量 Map 的键一律是字符串（constexpr 只支持字符串键），
		// KeyType 必须写上：降级阶段按它选单态化入口（`_s`），
		// 空串会落到不存在的无后缀入口。
		block.AddInst(&nir.MapNewInst{Result: vr, KeyType: "string", ValType: valTyp})
		for i := range v.Vals {
			k := t.materializeConst(block, &v.Keys[i])
			val := t.materializeConst(block, &v.Vals[i])
			block.AddInst(&nir.MapSetInst{Map: vr, Key: k, Val: val, KeyType: "string", ValType: valTyp})
		}
		return vr
	case constexpr.KindStruct:
		fields := make([]nir.Value, 0, len(v.Fields))
		for i := range v.Fields {
			fields = append(fields, t.materializeConst(block, &v.Fields[i].Value))
		}
		name := v.Name
		if v.Type != nil {
			name = t.nirTypeOfCore(v.Type)
			if name == "i8*" {
				name = v.Type.Name
			}
		}
		// 数组元素位置的内联值结构体：栈本体（槽里按字段内联复制）。
		if inContainer {
			if sz, ok := t.valueStructSize(name); ok && sz > 0 && !t.isHandleType(name) && v.Type != nil {
				slot := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.StackAllocInst{Result: slot, Size: sz})
				block.AddInst(&nir.CallInst{Func: "nsoar_memzero",
					Args: []nir.Value{slot, &nir.ConstInt{Val: sz}}, RetType: "void"})
				_, foffs := t.structFieldLayoutFromDef(v.Type.Fields)
				for i, f := range v.Type.Fields {
					if i >= len(fields) {
						break
					}
					ft := t.nirTypeOfCore(f.Type)
					block.AddInst(&nir.StructSetInst{
						Obj: slot, ObjType: name, Field: f.Name, Val: fields[i],
						FieldType: ft, FieldDrop: t.cloneTypeFor(ft),
						FieldIndex: f.Index, FieldOffset: foffs[i],
					})
				}
				return slot
			}
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		var ftypes []string
		var foffs []int64
		if v.Type != nil {
			ftypes, foffs = t.structFieldLayoutFromDef(v.Type.Fields)
		}
		block.AddInst(&nir.StructNewInst{Result: vr, Name: name, Fields: fields, FieldTypes: ftypes})
		if v.Type != nil {
			for i, f := range v.Type.Fields {
				if i >= len(fields) {
					break
				}
				block.AddInst(&nir.StructSetInst{
					Obj:         vr,
					ObjType:     name,
					Field:       f.Name,
					Val:         fields[i],
					FieldType:   t.nirTypeOfCore(f.Type),
					FieldDrop:   t.cloneTypeFor(t.nirTypeOfCore(f.Type)),
					FieldIndex:  f.Index,
					FieldOffset: foffs[i],
				})
			}
		}
		return vr
	}
	return &nir.ConstInt{Val: 0}
}

// materializeZero 生成结构体零值（数组/Map/标量零值由全局 zeroinitializer 承担）。
func (t *Translator) materializeZero(block *nir.BasicBlock, ty *core.Type) nir.Value {
	if ty == nil {
		return nil
	}
	switch ty.Kind {
	case core.TypeArray:
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ArrNewInst{
			Result: vr, ElemType: t.nirTypeOfCore(ty.ElemType),
			Size: &nir.ConstInt{Val: 0},
		})
		return vr
	case core.TypeMap:
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.MapNewInst{Result: vr, KeyType: "string", ValType: "i8*"})
		return vr
	case core.TypeStruct:
		fields := make([]nir.Value, 0, len(ty.Fields))
		for _, f := range ty.Fields {
			fields = append(fields, t.zeroValueOf(block, f.Type))
		}
		name := ty.Name
		if mapped, ok := t.typeNames[name]; ok {
			name = mapped
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		ftypes, foffs := t.structFieldLayoutFromDef(ty.Fields)
		block.AddInst(&nir.StructNewInst{Result: vr, Name: name, Fields: fields, FieldTypes: ftypes})
		for i, f := range ty.Fields {
			block.AddInst(&nir.StructSetInst{
				Obj: vr, ObjType: name, Field: f.Name, Val: fields[i],
				FieldType: t.nirTypeOfCore(f.Type), FieldDrop: t.cloneTypeFor(t.nirTypeOfCore(f.Type)),
				FieldIndex:  f.Index,
				FieldOffset: foffs[i],
			})
		}
		return vr
	}
	return nil
}

func (t *Translator) zeroValueOf(block *nir.BasicBlock, ty *core.Type) nir.Value {
	if ty == nil {
		return &nir.ConstInt{Val: 0}
	}
	switch ty.Kind {
	case core.TypeBool:
		return &nir.ConstBool{Val: false}
	case core.TypeF32, core.TypeF64:
		return &nir.ConstFloat{Val: 0}
	case core.TypeString:
		return &nir.ConstString{Val: "", ID: t.module.AddString("")}
	case core.TypeArray, core.TypeMap:
		if v := t.materializeZero(block, ty); v != nil {
			return v
		}
		return &nir.ConstInt{Val: 0}
	case core.TypeStruct:
		if v := t.materializeZero(block, ty); v != nil {
			return v
		}
		return &nir.ConstInt{Val: 0}
	}
	return &nir.ConstInt{Val: 0}
}

// isFoldableGlobalConst 该全局常量的值是否可以内联成字面量。
//
// 只放行标量：整数、浮点、布尔。容器（数组/Map/结构体）有所有权与析构
// 语义、字符串是 ARC 引用计数——把它们的值内联到每个使用点会破坏
// 「一次构造、多处引用」的所有权模型。
func isFoldableGlobalConst(gi *semantic.GlobalInfo) bool {
	if gi.Type == nil || gi.Const == nil {
		return false
	}
	// **extern / thread_local 绝不折叠**：前者的值由外部（C）在运行时写入，
	// 后者每线程一份、可被任意代码改写。语义层为它们算出的 `Const` 只是
	// 零值占位，折叠会把「运行时的真实值」变成「编译期的 0」
	// （实测 extern/20 读到 0 而不是 C 侧的 555）。
	if gi.IsExtern || gi.IsThreadLocal {
		return false
	}
	// **i128 不折叠**：`ConstInt` 只有 Val(int64)/Big(十进制串) 两种载体，
	// 而 i128 字面量在 LLVM 层需要 `i128` 常量语法。折叠后按 i64 发射会
	// 丢掉高 64 位（实测 128 位全局常量 `42` 被打印成 811656739243220271146）。
	// i128 全局常量极少见，保留 `load` 完全正确。
	switch gi.Type.Kind {
	case core.TypeI8, core.TypeI16, core.TypeI32, core.TypeI64,
		core.TypeF32, core.TypeF64, core.TypeBool:
		return true
	}
	return false
}

// constToNIR 把标量常量转成 NIR 字面量（不可折叠的返回 nil）。
func (t *Translator) constToNIR(v *constexpr.Value) nir.Value {
	if v == nil {
		return nil
	}
	switch v.Kind {
	case constexpr.KindInt:
		if v.Big != "" {
			return &nir.ConstInt{BigVal: v.Big}
		}
		return &nir.ConstInt{Val: v.Int}
	case constexpr.KindFloat:
		return &nir.ConstFloat{Val: v.Float}
	case constexpr.KindBool:
		return &nir.ConstBool{Val: v.Bool}
	}
	return nil
}

// loadGlobalValue 读取全局值；按类型决定是否深拷贝/克隆句柄。
func (t *Translator) loadGlobalValue(block *nir.BasicBlock, gi *semantic.GlobalInfo, clone bool) nir.Value {
	// **不可变全局常量直接折叠成字面量**（MAL §3.7.1「后端配置是编译期
	// 常量，零运行时判断」的前提）。
	//
	// `val regionDirect := true` 这类后端开关必须是编译期常量，否则
	// 「换后端 = 换编译参数」退化成每次 deref 都分支一次。语义层已经把
	// 初始值算成了 `gi.Const`，这里直接用它、不再发 `load`。
	//
	// 只折叠**标量**（整数/浮点/布尔）：容器有所有权语义（要克隆、
	// 要析构），字符串是 ARC，都不适合内联成字面量。`IsMut` 全局绝不
	// 折叠——它随时可能被改写。
	if !gi.IsMut && gi.Const != nil && isFoldableGlobalConst(gi) {
		if v := t.constToNIR(gi.Const); v != nil {
			return v
		}
	}
	typ := t.globalTypeString(gi)
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.GlobalLoadInst{Result: vr, Name: t.globalNIR[gi], Typ: typ})
	if gi.Type == nil {
		return vr
	}
	switch gi.Type.Kind {
	case core.TypeArray, core.TypeMap, core.TypeStruct:
		if !clone {
			return vr
		}
		out := &nir.VirtualRegister{ID: t.builder.NewVR()}
		// MAL 句柄编码：数组/Map 全局值是句柄 i64 → clone 走 `_h` 版；
		// 结构体仍走指针版。
		cloneFunc := "nsoar_clone_desc"
		retType := "i8*"
		if descIsHandleDesc(gi.DropType, t.structHandles) {
			cloneFunc = "nsoar_clone_desc_h"
			retType = "i64"
		}
		// §8 D3：描述实参一律结构化（惰性值 = 标量节点，克隆为恒等）。
		var descVal nir.Value = &nir.ConstDesc{Type: &core.DropType{Kind: core.DescScalar, FragID: -1}}
		if !descIsLazy(gi.DropType) {
			descVal = &nir.ConstDesc{Type: gi.DropType}
		}
		block.AddInst(&nir.CallInst{
			Result:  out,
			Func:    cloneFunc,
			Args:    []nir.Value{vr, descVal, &nir.ConstCString{Val: ""}},
			RetType: retType,
		})
		return out
	case core.TypeChan:
		out := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{Result: out, Func: "nsoar_chan_clone", Args: []nir.Value{vr}, RetType: "i64"})
		return out
	case core.TypeShared:
		out := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{Result: out, Func: "nsoar_shared_clone", Args: []nir.Value{vr}, RetType: "i8*"})
		return out
	case core.TypeFunc:
		if !clone {
			return vr
		}
		t.emitClosureRetain(block, vr) // 函数值全局读取：获得独立引用
		return vr
	}
	return vr
}

// storeGlobalValue 写入全局变量（处理旧值释放/字符串 retain）。
func (t *Translator) storeGlobalValue(block *nir.BasicBlock, gi *semantic.GlobalInfo, val nir.Value, src parser.Expr, initMode bool) {
	typ := t.globalTypeString(gi)
	old := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.GlobalLoadInst{Result: old, Name: t.globalNIR[gi], Typ: typ, OldValue: true})

	if gi.Type != nil {
		switch gi.Type.Kind {
		case core.TypeString:
			if !initMode {
				if src == nil || !t.isStringFreshExpr(src) {
					t.emitRetain(block, val)
				}
			}
			block.AddInst(&nir.CallInst{Func: "nsoar_string_release", Args: []nir.Value{old}, RetType: "void"})
		case core.TypeArray, core.TypeMap, core.TypeStruct:
			if !descIsLazy(gi.DropType) {
				// MAL 句柄编码：数组/Map 全局值是句柄 i64 → drop 走 _h 版。
				dropFn := "nsoar_drop_desc"
				if descIsHandleDesc(gi.DropType, t.structHandles) {
					dropFn = "nsoar_drop_desc_h"
				}
				block.AddInst(&nir.CallInst{
					Func:    dropFn,
					Args:    []nir.Value{old, &nir.ConstDesc{Type: gi.DropType}, &nir.ConstCString{Val: ""}},
					RetType: "void",
				})
			}
		case core.TypeFunc:
			if !initMode {
				if src == nil || !t.isFnFreshExpr(src) {
					t.emitClosureRetain(block, val)
				}
			}
			t.emitClosureRelease(block, old)
		case core.TypeChan:
			if !initMode && !isFreshHandleExpr(src) {
				clone := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.CallInst{Result: clone, Func: "nsoar_chan_clone", Args: []nir.Value{val}, RetType: "i64"})
				val = clone
			}
			block.AddInst(&nir.CallInst{Func: "nsoar_chan_drop", Args: []nir.Value{old}, RetType: "void"})
		case core.TypeShared:
			if !initMode && !isFreshHandleExpr(src) {
				clone := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.CallInst{Result: clone, Func: "nsoar_shared_clone", Args: []nir.Value{val}, RetType: "i8*"})
				val = clone
			}
			block.AddInst(&nir.CallInst{Func: "nsoar_shared_drop", Args: []nir.Value{old}, RetType: "void"})
		}
	}
	block.AddInst(&nir.GlobalStoreInst{Name: t.globalNIR[gi], Typ: typ, Val: val})
}

func (t *Translator) globalTypeString(gi *semantic.GlobalInfo) string {
	if gi.TypeSrc != "" {
		return t.nirTypeOfSource(gi.TypeSrc)
	}
	return t.nirTypeOfCore(gi.Type)
}

// isFreshHandleExpr 判断表达式是否产生新的句柄引用。
func isFreshHandleExpr(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.SpawnExpr:
		return true
	case *parser.CallExpr:
		if infix, ok := x.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
			if right, ok := infix.Right.(*parser.Identifier); ok {
				switch right.Value {
				case "new", "new_spsc", "new_unbounded", "share", "clone":
					return true
				}
			}
		}
	}
	return false
}

// translateGlobalInitStmt 在合成初始化函数中处理一条全局声明。
func (t *Translator) translateGlobalInitStmt(fn *nir.Function, block *nir.BasicBlock, gi *semantic.GlobalInfo) {
	// 顶层多值解包 `val mut a, b := f()`（D300）：由组内第一个负责发起调用，
	// 逐槽写回同组的各个全局槽；其余成员在初始化函数里被跳过。
	if gi.MultiIndex == 0 && len(gi.MultiNames) > 1 {
		t.translateMultiGlobalInit(fn, block, gi)
		return
	}
	var val nir.Value
	switch {
	case gi.Const != nil:
		val = t.materializeConst(block, gi.Const)
	case gi.Init != nil:
		typ := t.globalTypeString(gi)
		if strings.HasPrefix(typ, "chan_") {
			saved := t.chanElemHint
			t.chanElemHint = strings.TrimPrefix(typ, "chan_")
			val = t.translateExpr(fn, block, gi.Init)
			t.chanElemHint = saved
		} else {
			// 容器字面量必须按**声明类型**解释元素（D439）：
			// `val mut L []PM = []` 的空字面量没有元素可推断，若不给 hint
			// 会默认按 i64（8 字节/槽）建数组，而后续 push/遍历按真实元素
			// 宽度（PM=16）读写 → 数据段越界，破坏相邻静态块头，表现为
			// 退出释放时段错误。局部声明一直有 hint（translator_memory），
			// 全局初始化此前漏了。
			sa, sv, sk := t.applyContainerHints(gi.Init, typ)
			val = t.translateExpr(fn, block, gi.Init)
			t.restoreContainerHints(sa, sv, sk)
		}
	default:
		val = t.materializeZero(block, gi.Type)
		if val == nil {
			return // 标量/字符串/容器零值已由 LLVM zeroinitializer 提供
		}
	}
	// 全局初始化表达式按目标类型做数值转换（B）：`val mut G i8 = 50 + 50`
	// 的二元表达式先按 i64 翻译，直接 store 会生成非法 IR（float 目标尤其
	// 明显：`store float 2`）。普通局部 val 在 translator_val 里已做同样处理。
	if gi.Const == nil && gi.Init != nil {
		typ := t.globalTypeString(gi)
		val = t.coerceNumeric(block, val, t.inferTypeFromExprWithContext(gi.Init), typ)
	}
	t.storeGlobalValue(block, gi, val, gi.Init, true)
}

// initUnit 一个合成的全局初始化单元。
//
// 设计要点（D414）：每个可变全局（顶层多值解包的一组算一个）生成独立初始化
// 函数，初始化顺序由 NIR 调用图推导，而不是只看初始化表达式的直接标识符。
// 这样 `val mut A = initA()` 中 initA 读取 B 时，B 会先初始化；经由函数
// 的循环依赖也能报错。
type initUnit struct {
	pkg     string
	file    string
	fnName  string
	globs   []*semantic.GlobalInfo
	isConst bool
	order   int
}

type fnScan struct {
	direct   map[string]bool // 直接读取的可变全局（NIR 全局符号）
	calls    []string        // 直接调用目标
	indirect bool            // 存在函数值/间接调用
}

type refSummary struct {
	refs    map[string]bool
	unknown bool
}

// buildGlobalInitFunctions 生成全局初始化函数与总入口。
//
// 与旧实现（按文件分组、只用初始化表达式里的直接标识符排序）不同：
//  1. 每个可变量/常量组生成独立初始化函数，先翻译再排序；
//  2. 从 NIR 扫描每个初始化函数（及其调用的函数）直接读取的全局；
//  3. 依赖图对函数体穿透；间接调用无法唯一解析时明确报错；
//  4. 包聚合函数按依赖包顺序调用，包内按推导顺序调用。
func (t *Translator) buildGlobalInitFunctions() {
	if t.globals == nil || len(t.globals.List) == 0 {
		return
	}

	prevInit := t.inGlobalInit
	prevMap := t.initGlobals
	prevPkg, prevFile := t.currentPkg, t.currentFile
	mainPkgName := prevPkg
	if mainPkgName == "" {
		mainPkgName = "main"
	}
	t.inGlobalInit = true

	var constUnits []*initUnit
	constByFile := make(map[string]*initUnit)
	var varUnits []*initUnit
	unitByGlobal := make(map[*semantic.GlobalInfo]*initUnit)

	addConst := func(gi *semantic.GlobalInfo) {
		key := gi.Pkg + "\x00" + gi.File
		u := constByFile[key]
		if u == nil {
			u = &initUnit{
				pkg:     gi.Pkg,
				file:    gi.File,
				fnName:  "nsr_init_c_" + sanitizeIdent(gi.Pkg+"_"+gi.File),
				isConst: true,
				order:   len(constUnits),
			}
			constByFile[key] = u
			constUnits = append(constUnits, u)
		}
		u.globs = append(u.globs, gi)
	}

	for _, gi := range t.globals.List {
		if gi.Type == nil || gi.IsExtern {
			continue // extern 变量由 C 定义，不发初始化（§9）
		}
		if !gi.IsMut {
			addConst(gi)
			continue
		}
		if gi.MultiIndex > 0 {
			continue // 多值解包由第一个成员所在单元统一发起
		}
		u := &initUnit{
			pkg:    gi.Pkg,
			file:   gi.File,
			fnName: "nsr_init_u_" + sanitizeIdent(gi.Key),
			order:  len(varUnits),
		}
		if len(gi.MultiNames) > 1 {
			pf := gi.Pkg + "\x00" + filepath.ToSlash(filepath.Clean(gi.File))
			for _, name := range gi.MultiNames {
				if member := t.globals.ByPkgFile[pf][name]; member != nil {
					u.globs = append(u.globs, member)
					unitByGlobal[member] = u
				}
			}
		} else {
			u.globs = append(u.globs, gi)
			unitByGlobal[gi] = u
		}
		varUnits = append(varUnits, u)
	}

	// 先翻译全部单元（此时还不知道顺序；翻译本身与顺序无关）。
	allUnits := append(append([]*initUnit{}, constUnits...), varUnits...)
	for _, u := range allUnits {
		t.translateInitUnit(u)
	}
	t.inGlobalInit = prevInit
	t.initGlobals = prevMap
	t.currentPkg, t.currentFile = prevPkg, prevFile

	// NIR 扫描：每个函数的直接全局读取与调用边。
	scans := make(map[string]*fnScan, len(t.module.Functions))
	byNIR := make(map[string]*semantic.GlobalInfo)
	for _, gi := range t.globals.List {
		if gi.Type == nil || gi.IsExtern || !gi.IsMut {
			continue
		}
		if name, ok := t.globalNIR[gi]; ok {
			byNIR[name] = gi
		}
	}
	for _, fn := range t.module.Functions {
		s := &fnScan{direct: make(map[string]bool)}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.CallInst:
					s.calls = append(s.calls, x.Func)
				case *nir.CallIndirectInst:
					s.indirect = true
				case *nir.GlobalLoadInst:
					if !x.OldValue {
						s.direct[x.Name] = true
					}
				case *nir.GlobalAddrInst:
					s.direct[x.Name] = true
				}
			}
		}
		scans[fn.Name] = s
	}

	// 每个可变单元的依赖（同一包内；跨包由包初始化顺序保证）。
	deps := make(map[*initUnit][]*initUnit)
	seenDep := make(map[*initUnit]map[*initUnit]bool)
	for _, u := range varUnits {
		if len(u.globs) == 0 {
			continue
		}
		summary := t.transitiveInitRefs(u.fnName, scans, make(map[string]*refSummary), make(map[string]bool))
		if summary.unknown {
			pos := u.globs[0].Decl.GetPos()
			t.addError(fmt.Sprintf("%s 全局初始化调用的函数包含无法静态解析的函数值调用，无法确定初始化顺序；请改为具名函数",
				pos.String()))
			continue
		}
		for name := range summary.refs {
			depGI := byNIR[name]
			if depGI == nil {
				continue
			}
			dep := unitByGlobal[depGI]
			if dep == nil || dep == u || dep.pkg != u.pkg {
				continue
			}
			if seenDep[u] == nil {
				seenDep[u] = make(map[*initUnit]bool)
			}
			if !seenDep[u][dep] {
				seenDep[u][dep] = true
				deps[u] = append(deps[u], dep)
			}
		}
	}

	// 包内拓扑排序：常量单元先于变量单元；变量按依赖顺序。
	orderedVars := make(map[string][]*initUnit)
	for _, u := range varUnits {
		orderedVars[u.pkg] = append(orderedVars[u.pkg], u)
	}
	for pkg, list := range orderedVars {
		orderedVars[pkg] = t.orderInitUnits(list, deps)
	}
	aggPkg := func(pkg string) string {
		if pkg == "" {
			return mainPkgName
		}
		return pkg
	}
	constUnitsByAgg := make(map[string][]*initUnit)
	for _, u := range constUnits {
		constUnitsByAgg[aggPkg(u.pkg)] = append(constUnitsByAgg[aggPkg(u.pkg)], u)
	}
	varUnitsByAgg := make(map[string][]*initUnit)
	for pkg, list := range orderedVars {
		varUnitsByAgg[aggPkg(pkg)] = list
	}

	// 包聚合函数：依赖包先 + 主包。
	savedPkgForAgg, savedFileForAgg := t.currentPkg, t.currentFile
	t.currentPkg, t.currentFile = "", ""
	defer func() { t.currentPkg, t.currentFile = savedPkgForAgg, savedFileForAgg }()

	var pkgOrder []string
	seenPkg := make(map[string]bool)
	addPkg := func(p string) {
		if !seenPkg[p] {
			seenPkg[p] = true
			pkgOrder = append(pkgOrder, p)
		}
	}
	for _, p := range t.globals.PackageOrder {
		if p != "" {
			addPkg(p)
		}
	}
	addPkg(mainPkgName)
	for _, u := range allUnits {
		addPkg(aggPkg(u.pkg))
	}

	var totalCalls []parser.Stmt
	for _, p := range pkgOrder {
		var calls []parser.Stmt
		// 常量单元按文件顺序。
		for _, u := range constUnitsByAgg[p] {
			calls = append(calls, &parser.ExprStmt{Expr: &parser.CallExpr{
				Func: &parser.Identifier{Value: u.fnName},
			}})
		}
		for _, u := range varUnitsByAgg[p] {
			calls = append(calls, &parser.ExprStmt{Expr: &parser.CallExpr{
				Func: &parser.Identifier{Value: u.fnName},
			}})
		}
		if len(calls) == 0 {
			continue
		}
		pkgFnName := "nsr_init_pkg_" + sanitizeIdent(p)
		pkgFn := &parser.FnStmt{Name: &parser.Identifier{Value: pkgFnName}, Body: &parser.BlockStmt{Stmts: calls}}
		t.registerFunction(pkgFn)
		t.translateFunction(pkgFn)
		markFuncWeak(t.module, pkgFnName)
		totalCalls = append(totalCalls, &parser.ExprStmt{Expr: &parser.CallExpr{
			Func: &parser.Identifier{Value: pkgFnName},
		}})
	}

	total := &parser.FnStmt{
		Name: &parser.Identifier{Value: "nsr_init_globals"},
		Body: &parser.BlockStmt{Stmts: totalCalls},
	}
	t.registerFunction(total)
	t.translateFunction(total)
	markFuncWeak(t.module, "nsr_init_globals")

	t.currentPkg, t.currentFile = prevPkg, prevFile
}

// translateInitUnit 翻译一个初始化单元为独立 NIR 函数。
func (t *Translator) translateInitUnit(u *initUnit) {
	t.initGlobals = make(map[string]*semantic.GlobalInfo, len(u.globs))
	for _, gi := range u.globs {
		t.initGlobals[gi.Name] = gi
	}
	t.currentPkg, t.currentFile = u.pkg, u.file
	body := &parser.BlockStmt{}
	for _, gi := range u.globs {
		if gi.MultiIndex > 0 {
			continue
		}
		vs := &parser.ValStmt{
			Names: []*parser.Identifier{{Value: gi.Name}},
			Types: []*parser.Identifier{{Value: gi.TypeSrc}},
		}
		if gi.Init != nil {
			vs.Values = []parser.Expr{gi.Init}
		}
		body.Stmts = append(body.Stmts, vs)
	}
	fn := &parser.FnStmt{Name: &parser.Identifier{Value: u.fnName}, Body: body}
	t.registerFunction(fn)
	t.translateFunction(fn)
}

// transitiveInitRefs 计算从 start 可达的所有函数直接读取的全局集合。
// 间接调用（函数值）无法解析目标 → unknown=true，调用方必须报错而不是
// 静默按错误顺序生成。
func (t *Translator) transitiveInitRefs(name string, scans map[string]*fnScan,
	memo map[string]*refSummary, visiting map[string]bool) *refSummary {
	if r, ok := memo[name]; ok {
		return r
	}
	if visiting[name] {
		// 递归回边：本次遍历已经收集了该强连通分量内各节点的直接读取。
		return &refSummary{refs: make(map[string]bool)}
	}
	s := scans[name]
	if s == nil {
		// 外部/预编译函数：不在本模块建边（导入包初始化顺序由包依赖保证）。
		r := &refSummary{refs: make(map[string]bool)}
		memo[name] = r
		return r
	}
	visiting[name] = true
	out := &refSummary{refs: make(map[string]bool), unknown: s.indirect}
	for g := range s.direct {
		out.refs[g] = true
	}
	for _, callee := range s.calls {
		sub := t.transitiveInitRefs(callee, scans, memo, visiting)
		for g := range sub.refs {
			out.refs[g] = true
		}
		if sub.unknown {
			out.unknown = true
		}
	}
	delete(visiting, name)
	memo[name] = out
	return out
}

// orderInitUnits 包内变量单元拓扑排序；用于函数穿透的循环依赖在
// orderInitUnits 内报告。常量单元不参与（已由调用方放在前面）。
func (t *Translator) orderInitUnits(list []*initUnit, deps map[*initUnit][]*initUnit) []*initUnit {
	state := make(map[*initUnit]int)
	var out []*initUnit
	var visit func(u *initUnit, path []string) bool
	visit = func(u *initUnit, path []string) bool {
		switch state[u] {
		case 1:
			label := initUnitLabel(u)
			pos := ""
			if len(u.globs) > 0 {
				pos = u.globs[0].Decl.GetPos().String()
			}
			t.addError(fmt.Sprintf("%s 全局变量初始化循环依赖（经由函数）: %s", pos,
				strings.Join(append(path, label), " -> ")))
			return false
		case 2:
			return true
		}
		state[u] = 1
		for _, dep := range deps[u] {
			if !visit(dep, append(path, initUnitLabel(u))) {
				return false
			}
		}
		state[u] = 2
		out = append(out, u)
		return true
	}
	for _, u := range list {
		if !visit(u, nil) {
			return out
		}
	}
	return out
}

func initUnitLabel(u *initUnit) string {
	if len(u.globs) == 0 {
		return u.fnName
	}
	if len(u.globs) > 1 {
		names := make([]string, 0, len(u.globs))
		for _, gi := range u.globs {
			names = append(names, gi.Name)
		}
		return strings.Join(names, ",")
	}
	return u.globs[0].Name
}

// translateRootForMutation 翻译赋值/变更操作的根对象：全局容器/结构体
// 本体不克隆。字段/下标链只要其根是可变全局，也必须走这里——否则
// `G.m.set(...)` 会先深拷贝 G，再修改副本，修改全部丢失。
func (t *Translator) translateRootForMutation(fn *nir.Function, block *nir.BasicBlock, e parser.Expr) nir.Value {
	if t.exprHasGlobalRoot(e) {
		t.noCloneGlobal++
		v := t.translateExpr(fn, block, e)
		t.noCloneGlobal--
		return v
	}
	return t.translateExpr(fn, block, e)
}

// translateReadOnlyRoot 翻译**只读**操作的根对象：全局容器/结构体本体不克隆。
//
// 读取长度 / 判键 / 取键值等操作不消费值；若按通用规则克隆全局容器，
// 会得到一个**永不释放的临时深拷贝**（每个 `G.len()` / `G.has(k)` 泄漏一份，
// 实测 embed/*、global/* 等 55 个用例被 S7-R4 抓到）。只读使用直接读全局本体，
// 语义等价（不写、不转移所有权）。
func (t *Translator) translateReadOnlyRoot(fn *nir.Function, block *nir.BasicBlock, e parser.Expr) nir.Value {
	if t.exprHasGlobalRoot(e) {
		t.noCloneGlobal++
		v := t.translateExpr(fn, block, e)
		t.noCloneGlobal--
		return v
	}
	return t.translateExpr(fn, block, e)
}

// exprHasGlobalRoot 表达式是否以可变全局变量为根（G / pkg.G / G.f / G[i]）。
func (t *Translator) exprHasGlobalRoot(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.Identifier:
		if _, isLocal := t.varTypes[x.Value]; isLocal {
			return false
		}
		// 类型名（枚举/结构体/别名）不是全局变量：`Node.Empty`、`Type.member`
		// 的左值在值空间里没有实体。把它当全局根会在声明点凭空克隆一份
		// （`val e := Node.Empty` 实测多克隆一次：克隆被 drop、源本体泄漏）。
		if t.isTypeNamespace(x.Value) {
			return false
		}
		return t.lookupGlobal(x.Value) != nil
	case *parser.InfixExpr:
		if x.Operator != "." {
			return false
		}
		if lid, ok := x.Left.(*parser.Identifier); ok && t.loadedPkgNames[lid.Value] {
			if rid, ok := x.Right.(*parser.Identifier); ok {
				return t.lookupQualifiedGlobal(lid.Value, rid.Value) != nil
			}
			return false
		}
		return t.exprHasGlobalRoot(x.Left)
	case *parser.IndexExpr:
		return t.exprHasGlobalRoot(x.Left)
	}
	return false
}

func sanitizeIdent(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

var _ = fmt.Sprintf

// resolveVarName 把源码变量名解析为实际写入名（参数槽等别名）。
func (t *Translator) resolveVarName(name string) string {
	if alias, ok := t.varAliases[name]; ok {
		return alias
	}
	return name
}

// zeroNIRValue 局部零值：数组/Map 构造空容器，结构体递归构造字段，
// 标量/字符串返回 nil（由 LLVM zeroinitializer 承担）。
//
// 带**环保护**：自引用结构体（`struct Node { next Node }` / extern struct
// 的 next 指针字段）若是外部的值语义路径会无限递归 → 栈溢出。已在解析
// 路径中见到环时，该字段退化成 0（nil 指针 / 零值）。
func (t *Translator) zeroNIRValue(block *nir.BasicBlock, typ string) nir.Value {
	return t.zeroNIRValueSeen(block, typ, nil)
}

func (t *Translator) zeroNIRValueSeen(block *nir.BasicBlock, typ string, seen map[string]bool) nir.Value {
	switch {
	case isArrayNIRType(typ):
		elem, n, isSlice, _ := parseArrayNIRType(typ)
		size := int64(0)
		if !isSlice {
			size = int64(n)
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ArrNewInst{Result: vr, ElemType: elem, Size: &nir.ConstInt{Val: size}})
		return vr
	case strings.HasPrefix(typ, "map["):
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.MapNewInst{Result: vr, KeyType: "string", ValType: "i8*"})
		return vr
	}
	switch typ {
	case "i1":
		return &nir.ConstBool{Val: false}
	case "f32", "f64", "double":
		return &nir.ConstFloat{Val: 0}
	case "string":
		return &nir.ConstString{Val: "", ID: t.module.AddString("")}
	}
	fields, isStruct := t.structFields[typ]
	if !isStruct {
		return nil
	}
	// 环保护：该类型已在递归栈上 → 返回 nil（调用方会填 0）。
	if seen == nil {
		seen = make(map[string]bool)
	}
	if seen[typ] {
		return nil
	}
	seen[typ] = true
	defer delete(seen, typ)
	idx := t.structFieldIndices[typ]
	names := make([]string, len(idx))
	for name, i := range idx {
		if i >= 0 && i < len(names) {
			names[i] = name
		}
	}
	vals := make([]nir.Value, len(names))
	for i, name := range names {
		ft := fields[name]
		// 内联值结构体字段的零值：**栈 blob**（与字面量路径同形）。
		// 走 zeroNIRValue 的 struct.new 会创建一份拥有型令牌，而 struct.set
		// 遇 FieldDrop.Inline 直接 return（不消费该令牌）→ S8 L1 误报「令牌
		// 未闭合」（`val mut o Outer` 且 Outer.inner 是内联值结构体 → 拒绝编译）。
		if _, inline := t.valueStructSize(ft); inline && !t.isHandleType(ft) {
			if sz := t.stackStructBodySize(ft); sz > 0 {
				vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.StackAllocInst{Result: vr, Size: sz})
				block.AddInst(&nir.CallInst{
					Func:    "nsoar_memzero",
					Args:    []nir.Value{vr, &nir.ConstInt{Val: sz}},
					RetType: "void",
				})
				vals[i] = vr
				continue
			}
		}
		if iv := t.zeroNIRValueSeen(block, ft, seen); iv != nil {
			vals[i] = iv
		} else {
			vals[i] = &nir.ConstInt{Val: 0}
		}
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	ftypes := make([]string, len(names))
	for i, name := range names {
		ftypes[i] = fields[name]
	}
	block.AddInst(&nir.StructNewInst{Result: vr, Name: typ, Fields: vals, FieldTypes: ftypes})
	for i, name := range names {
		block.AddInst(&nir.StructSetInst{
			Obj: vr, ObjType: typ, Field: name, Val: vals[i],
			FieldType: fields[name], FieldDrop: t.cloneTypeFor(fields[name]), FieldIndex: i,
			FieldOffset: t.structFieldOffset(typ, name),
		})
	}
	return vr
}

// markFuncWeak 把模块里的某个函数标为 weak（LLVM linkonce_odr）。
//
// 为什么聚合初始化函数需要 weak：每个编译单元都会生成一份
// nsr_init_globals / nsr_init_pkg_*（它们只做本单元的全局初值调用）。
// 构建静态库时各包各一份，最终程序自己也有一份；链接器按需抽取归档成员时
// 仍可能与主程序的定义撞名（duplicate symbol）。不同单元的同名实现语义等价
// （都是「初始化本单元全局」），标 linkonce_odr 后链接器任选其一，不会冲突。
func markFuncWeak(m *nir.Module, name string) {
	if fn := m.GetFunction(name); fn != nil {
		fn.Weak = true
	}
}

// translateMultiGlobalInit 顶层多值解包的初始化（D300）。
// 调用一次 → 把 sret 缓冲里的第 i 个槽写回第 i 个全局变量。
func (t *Translator) translateMultiGlobalInit(fn *nir.Function, block *nir.BasicBlock, gi *semantic.GlobalInfo) {
	call, _ := gi.Init.(*parser.CallExpr)
	n := len(gi.MultiNames)
	var retTypes []string
	if call != nil {
		if def := t.multiReturnCallee(call); def != nil {
			retTypes = append([]string(nil), def.MultiRetTypes...)
		}
	}
	if len(retTypes) != n {
		return // 语义层已报错，不生成半截代码
	}
	nirRetTypes := make([]string, n)
	for i := range retTypes {
		nirRetTypes[i] = t.nirTypeOfSource(retTypes[i])
	}
	offsets := t.multiRetOffsets(nirRetTypes)
	buf := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.StackAllocInst{Result: buf, Size: t.multiRetBufferSize(nirRetTypes)})
	savedPtr, savedCall := t.pendingRetPtr, t.pendingMultiCall
	t.pendingRetPtr, t.pendingMultiCall = buf, call
	t.translateExpr(fn, block, gi.Init)
	t.pendingRetPtr, t.pendingMultiCall = savedPtr, savedCall
	if t.switchMergeBlock != nil {
		block = t.switchMergeBlock
	}
	for i, name := range gi.MultiNames {
		member := t.initGlobals[name]
		if member == nil {
			continue
		}
		typ := nirRetTypes[i]
		get := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.TupleGetInst{Result: get, Buffer: buf, Index: i, Offset: offsets[i], Typ: typ})
		t.storeGlobalValue(block, member, get, gi.Init, true)
	}
}

// structFieldLayoutFromDef 从结构体定义字段列表算出 (各字段 NIR 类型, 各字段字节偏移)。
// 含 128 位字段时按真实槽宽累加（D378）——全局结构体常量的本体分配与
// 字段写入必须据此，否则 i128 字段越界写。
func (t *Translator) structFieldLayoutFromDef(fields []core.StructField) ([]string, []int64) {
	types := make([]string, len(fields))
	offs := make([]int64, len(fields))
	var off int64
	for i, f := range fields {
		ft := t.nirTypeOfCore(f.Type)
		types[i] = ft
		offs[i] = off
		off += t.fieldStorageSize(ft)
	}
	return types, offs
}
