package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// translateIndexExpr 翻译索引表达式
func (t *Translator) translateIndexExpr(fn *nir.Function, block *nir.BasicBlock, expr *parser.IndexExpr) nir.Value {
	// 接收者类型：标识符查表；字段/下标链用上下文推断（嵌套下标必需）。
	// **先算再翻译 left**：元素/值是标量或字符串时，读取不需要容器本体；
	// 此时全局容器不克隆（否则每个 G[i] 都泄漏一份整容器的深拷贝）。
	baseType := ""
	if id, ok := expr.Left.(*parser.Identifier); ok {
		baseType = t.varTypes[id.Value]
		if baseType == "" {
			// 全局值不在 varTypes 中，用上下文推断取得真实类型
			baseType = t.inferTypeFromExprWithContext(expr.Left)
		}
	} else {
		baseType = t.inferTypeFromExprWithContext(expr.Left)
	}
	readOnlyElem := false
	if strings.HasPrefix(baseType, "map") {
		_, vt := splitMapNIRType(baseType)
		readOnlyElem = isReadOnlyScalarType(vt)
	} else if isArrayNIRType(baseType) {
		readOnlyElem = isReadOnlyScalarType(arrayElemNIRType(baseType))
	}
	var left nir.Value
	if readOnlyElem {
		left = t.translateReadOnlyRoot(fn, block, expr.Left)
	} else {
		left = t.translateExpr(fn, block, expr.Left)
	}
	index := t.translateExpr(fn, block, expr.Index)

	// Map 下标：m[key] → MapGet（运行时值为 i8* 或位模式，由使用处解释）
	if strings.HasPrefix(baseType, "map") {
		vrID := t.builder.NewVR()
		vr := &nir.VirtualRegister{ID: vrID}
		// 值类型交给 MapGetInst：降级阶段按**静态类型**把机器字转成
		// 使用者要的形式（整数 ptrtoint、浮点 bitcast、指针原样）。
		// 这里不能再做一次转换——那会生成 `ptrtoint i64 ... to i64` 非法 IR。
		keyT, valT := splitMapNIRType(baseType)
		block.AddInst(&nir.MapGetInst{Result: vr, Map: left, Key: index, KeyType: keyT, ValType: valT})
		// 键是新建字符串（拼接/调用结果）时查找只借用键，调用方持有的
		// 那份引用必须在读取后释放；漏掉会让每次 `m[ToLower(k)]` 泄漏。
		t.disposeFreshStringKey(block, expr.Index, index)
		return vr
	}

	// S5：常量下标可证越界 → 编译错误（数组；Map 的负整数键合法）。
	if isArrayNIRType(baseType) {
		t.checkArrayConstIndex(expr.Left, baseType, expr.Index)
	}

	// 数组元素类型：必须由声明的数组类型精确给出（D378）。
	//
	// 这里**不允许兜底**：元素类型决定元素槽宽（8 或 16 字节），
	// 猜错会让后续读取偏移错位、并让描述串按错误宽度推进。
	// 类型推断失败说明语义层没把类型补全——那是编译器的 bug，
	// 必须明确报错，不能静默按 i8* 处理。
	elemType := arrayElemNIRType(baseType)
	if elemType == "" {
		t.addError(expr.GetPos().String() + "：无法确定数组元素类型：下标访问的接收者类型未知（" +
			describeTypeOrUnknown(baseType) + "）")
		elemType = "i64" // 报错后给个占位，避免后续 nil 崩溃
	}

	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	// 定长数组 [N]T：长度来自**类型**，常量下标可直接证在界内。
	block.AddInst(&nir.ArrGetInst{Result: vr, Arr: left, Index: index, ElemType: elemType,
		BoundsProven: t.constIndexWithinFixedLen(baseType, expr.Index)})

	return vr
}

// describeTypeOrUnknown 把类型串格式化成诊断里可读的形式。
func describeTypeOrUnknown(typ string) string {
	if typ == "" {
		return "类型为空"
	}
	return "实际为 " + typ
}

// translateSliceExpr 翻译切片表达式
// 使用 inline 复制：直接在当前块中逐个复制元素，避免跨块引用问题
// 返回已完全初始化的新数组 VR
func (t *Translator) translateSliceExpr(fn *nir.Function, block *nir.BasicBlock, expr *parser.SliceExpr) nir.Value {
	// S5：常量切片边界可证非法 → 编译错误。
	t.checkSliceConstBounds(expr, t.inferTypeFromExprWithContext(expr.Left))
	left := t.translateExpr(fn, block, expr.Left)

	// low 默认 0；high 默认源长度（a[1:] / a[:2] / a[:]）
	low := nir.Value(&nir.ConstInt{Val: 0})
	if expr.Low != nil {
		low = t.translateExpr(fn, block, expr.Low)
	}
	var high nir.Value
	if expr.High != nil {
		high = t.translateExpr(fn, block, expr.High)
	} else {
		lenVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ArrLenInst{Result: lenVR, Arr: left})
		high = lenVR
	}

	// 元素所有权：一律深克隆/retain → 结果数组拥有独立副本。
	// 边界检查与逐元素复制在运行时完成（lo<0 / hi<lo / hi>len → panic）。
	// §8 D2：元素描述以结构树传给 lower；标记缺失时按源类型现场构建。
	var elemDT *core.DropType
	if t.markers != nil {
		if m := t.markers.Get(expr.GetID()); m != nil && m.DropType != nil {
			elemDT = m.DropType.Elem
		}
	}
	if elemDT == nil {
		elemDT = t.nirTypeToDropType(t.sliceElemNIRType(expr))
	}
	// 元素宽度：数组是密集布局（i8=1 / i16=2 / i32,f32=4 / i128=16 / 其余 8；
	// 可内联值结构体取递归本体大小），切片按同一宽度复制与分配。
	elemNIR := t.sliceElemNIRType(expr)
	elemSize := nir.ElemBytes(elemNIR)
	if sz, ok := t.valueStructSize(elemNIR); ok {
		elemSize = sz
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.CallInst{
		Result: vr,
		Func:   "nsoar_array_slice_desc_h",
		Args: []nir.Value{
			left, low, high,
			&nir.ConstInt{Val: elemSize},
			&nir.ConstDesc{Type: elemDT},
			&nir.ConstCString{Val: ""},
		},
		RetType: "i64",
	})
	return vr
}

// sliceElemNIRType 推断切片源数组的元素 NIR 类型（推不出时返回 ""，
// 下游按 8 字节保守处理）。
func (t *Translator) sliceElemNIRType(expr *parser.SliceExpr) string {
	if et := t.inferTypeFromExprWithContext(expr.Left); isArrayNIRType(et) {
		return arrayElemNIRType(et)
	}
	return ""
}

// translateCast 数值类型转换：float(x) → sitofp；int(f) → fptosi（向零截断）；
// 窄类型（int8(x)/int16(x)）→ trunc；同类直通。
func (t *Translator) translateCast(fn *nir.Function, block *nir.BasicBlock, expr *parser.CastExpr) nir.Value {
	val := t.translateExpr(fn, block, expr.Value)
	if expr.Value == nil || expr.Target == nil {
		return val
	}
	dst := expr.Target.Value
	if mapped, ok := t.typeNames[dst]; ok {
		dst = mapped
	}
	src := t.inferTypeFromExprWithContext(expr.Value)
	return t.coerceNumeric(block, val, src, dst)
}

// translateAssignExpr 翻译赋值表达式
// assignTargetEnumHint 计算赋值目标类型的泛型枚举源码名（用于右值上下文推断，D381）。
// 支持：
//   - 变量：varAliases/varTypes 里的类型
//   - Map 下标 m[k] 的值类型
//   - 数组下标 arr[i] 的元素类型
//   - 结构体字段 obj.field 的字段类型
//
// 返回的是可作 enumInstanceHint 的源码泛型枚举名（如 `Box<i64>`）；非泛型枚举返回 ""。
func (t *Translator) assignTargetEnumHint(left parser.Expr) string {
	cand := ""
	switch l := left.(type) {
	case *parser.Identifier:
		if vt, ok := t.varTypes[l.Value]; ok {
			cand = vt
		}
	case *parser.IndexExpr:
		base := t.inferTypeFromExprWithContext(l.Left)
		if strings.HasPrefix(base, "map[") {
			_, valT := splitMapNIRType(base)
			cand = valT
		} else {
			cand = arrayElemNIRType(base)
		}
	case *parser.InfixExpr:
		if l.Operator == "." {
			if fn, ok := l.Right.(*parser.Identifier); ok {
				recvType := t.inferTypeFromExprWithContext(l.Left)
				if ft, ok := t.resolveStructFieldType(recvType, fn.Value); ok {
					cand = ft
				}
			}
		}
	}
	if cand == "" {
		return ""
	}
	if strings.HasSuffix(cand, "_tagged") {
		cand = strings.TrimSuffix(cand, "_tagged")
	}
	if b, _, isGen := enumGenericHintFor(cand); isGen {
		if _, isTmpl := t.genericEnums[t.resolveGenericEnumBase(b)]; isTmpl {
			return cand
		}
	}
	return ""
}

// emitDropOldValue 赋值覆盖旧值前的释放（旧值仍由本作用域拥有）。
func (t *Translator) emitDropOldValue(block *nir.BasicBlock, name string) {
	typ, ok := t.varTypes[name]
	if !ok || typ == "" || typ == "string" {
		return // 字符串旧值由赋值 ARC 路径释放（retain/release 顺序敏感）
	}
	if t.varRegion[name] {
		return // 作用域 arena：region 回滚整体回收
	}
	if d, isArena := t.arenaDescs[name]; isArena {
		// 区域继承值：本体随 arena 帧回收，但**字段里的堆资源**
		// （字符串 ARC / Map / 克隆出的容器）不随回滚释放。覆盖写入
		// 丢掉这份旧值后必须只释放字段（`release_desc`：不 free 本体）。
		// 漏掉时每轮赋值泄漏一整套字段（`parts = Fields(...)` 覆盖
		// `Split(...)` 的结果，实测 20 万轮 8MB 上限 OOM）。
		if d.Type == nil || descIsLazy(d.Type) || d.Type.Inline {
			return
		}
		rvr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ValRefInst{Result: rvr, Name: name, Typ: typ})
		t.emitReleaseDesc(block, rvr, "", d.Type)
		return
	}
	if t.structDropper != nil && t.structDropper(typ) != "" {
		return // 资源包装按身份共享，不在此处释放（sync.*）
	}
	if _, szOK := t.valueStructSize(typ); szOK && t.stackVarNames[name] {
		return // 栈本体值结构体：随帧消失
	}
	rvr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ValRefInst{Result: rvr, Name: name, Typ: typ})
	if isFnNIRType(typ) {
		t.emitClosureRelease(block, rvr)
		return
	}
	if dt := t.heapDropTypeFor(typ); !descIsLazy(dt) {
		t.emitDropDesc(block, rvr, "", dt)
	}
}

func (t *Translator) translateAssignExpr(fn *nir.Function, block *nir.BasicBlock, expr *parser.AssignExpr) nir.Value {
	// 右值位置的泛型枚举上下文推断（D381）：`m[k] = Box.Wrap(10)` /
	// `arr[i] = Box.Wrap(x)` / `field = Box.Wrap(x)` 的右值类型来自目标。
	// 按目标（Map 值 / 数组元素 / 变量类型）设 enumInstanceHint。
	savedAssignHint := t.enumInstanceHint
	if hint := t.assignTargetEnumHint(expr.Left); hint != "" {
		t.enumInstanceHint = hint
	}
	// 翻译右侧值
	// 赋值目标是**栈本体的纯值结构体**变量、右值是结构体字面量：直接在栈上
	// 构造本体（与声明路径同款）。若走 translateExpr 会发射 heap struct.new，
	// 写入变量后既没有 drop（值结构体作用域收尾不释放堆本体）也没有临时值
	// 清理 → 每次赋值泄漏一份本体（memory/02 实测，S8-A 抓到）。
	var rightVal nir.Value
	stackLit := false
	stackLitType := ""
	if sl, isLit := expr.Right.(*parser.StructLit); isLit {
		targetType := ""
		identTarget := false
		switch lv := expr.Left.(type) {
		case *parser.Identifier:
			identTarget = true
			if dst, ok := t.varTypes[t.resolveVarName(lv.Value)]; ok {
				targetType = dst
			}
		case *parser.InfixExpr:
			if lv.Operator == "." {
				targetType = t.inferTypeFromExprWithContext(lv)
			}
		case *parser.IndexExpr:
			if at := t.inferTypeFromExprWithContext(lv.Left); isArrayNIRType(at) {
				targetType = arrayElemNIRType(at)
			}
		}
		if targetType != "" {
			if _, inline := t.valueStructSize(targetType); inline && !t.isHandleType(targetType) {
				okTarget := true
				if identTarget {
					// 标识符目标只有**栈本体变量**需要栈构造；堆本体变量
					// 的直接转移由 drop 收尾（旧行为）。
					okTarget = t.stackVarNames[t.resolveVarName(expr.Left.(*parser.Identifier).Value)]
				}
				if okTarget {
					if v := t.translateStructLitStack(fn, block, sl); v != nil {
						rightVal = v
						stackLit = true
						stackLitType = targetType
					}
				}
			}
		}
	}
	if !stackLit {
		rightVal = t.translateExpr(fn, block, expr.Right)
	}
	// 赋值点的区域逃逸：块内新建的 arena 值（如 Builder 句柄）写回外层
	// 变量时，块作用域 arena 释放后该值即悬垂。这里做**普通值语义深拷贝**
	// （不带 Promote 标记）：源是调用结果临时值，副本归外层变量，源随块
	// region 回收；与容器存 arena 值同构，但严格持久化不接受 Promote。
	if !stackLit {
		if call, ok := expr.Right.(*parser.CallExpr); ok {
			if m := t.markers.Get(call.GetID()); m != nil && m.InCalleeRegion() &&
				m.DropType != nil && !m.DropType.Pooled && !descIsLazy(m.DropType) {
				typ := t.inferTypeFromExprWithContext(expr.Right)
				if typ != "string" && !isNumericNIRType(typ) && !isFnNIRType(typ) {
					// **内联值结构体**（字段全标量、按值语义）：按值复制到栈槽。
					// 走 emitArenaClone 会深克隆出独立堆本体，而值结构体的
					// marker NeedDrop=false（栈本体）→ 永不释放 → 每轮泄漏
					// 一份 32B 本体（soar 的 `shownColor = st.fg.WithAlpha(110)`
					// 实测 20k 帧 8MB→48MB；隔离复现 `c = c.withA(9)` 32MB 都撑不住）。
					if m.DropType.Inline {
						if copied := t.emitValueStructCopy(block, rightVal, typ); copied != nil {
							rightVal = copied
						}
					} else {
						// 克隆只复制字段；**克隆源的字段资源**（字符串/容器）
						// 不会随 arena 帧回滚释放 —— 源是调用的临时值、无别名，
						// 克隆后立刻只释放字段（`nsoar_release_desc[_h]`：
						// 不 free 本体，本体由 region 回收）。
						// 漏掉时每轮泄漏一整套字段（`parts = strlib.Fields(...)`
						// 实测 30 万轮 OOM；soar 的 CssParseColor 命中同一条路径）。
						srcVal := rightVal
						rightVal = t.emitArenaClone(block, rightVal, arenaDesc{
							Type:      m.DropType,
							Pos:       expr.GetPos(),
							SrcRegion: t.topScopeRegionID(),
						})
						t.emitReleaseDesc(block, srcVal, "", m.DropType)
					}
				}
			}
		}
	}
	t.enumInstanceHint = savedAssignHint
	// if/switch 表达式在合流块中给出值：后续写入必须在合流块发射
	block = t.consumeMergeBlock(block)

	// 左侧是标识符：写入变量
	if leftID, ok := expr.Left.(*parser.Identifier); ok {
		// 视图右值（`y = x`，x 是 ForceCopy 视图 / match 载荷绑定）：写入
		// 拥有型变量前复制。已复制时下面的借用视图分支不能再克隆一次。
		prevAssignVal := rightVal
		rightVal = t.emitViewCopyIfNeeded(block, expr.Right, rightVal)
		assignCopied := rightVal != prevAssignVal
		// 全局变量（局部变量优先遮蔽）
		if _, isLocal := t.varTypes[leftID.Value]; !isLocal {
			if gi := t.lookupGlobal(leftID.Value); gi != nil {
				src := t.inferTypeFromExprWithContext(expr.Right)
				dst := t.globalTypeString(gi)
				rightVal = t.coerceNumeric(block, rightVal, src, dst)
				t.storeGlobalValue(block, gi, rightVal, expr.Right, false)
				return rightVal
			}
		}
		writeName := t.resolveVarName(leftID.Value)
		// 字符串赋值 ARC：先 retain 新值，再 release 旧值，最后写入
		// 顺序很重要：s = s 的自赋值需要先 retain 再 release，否则释放后成为悬垂指针
		if t.inferTypeFromExprWithContext(expr.Right) == "string" && !t.isStringFreshExpr(expr.Right) {
			t.emitRetain(block, rightVal) // 别名字符串：保留新值
		}
		// 函数值赋值 ARC：别名右值 retain（旧对象不在此释放——可能来自借用形参，
		// 释放会造成调用方悬垂；欠释放安全）。作用域收尾释放槽内当前值。
		if isFnNIRType(t.inferTypeFromExprWithContext(expr.Right)) && !t.isFnFreshExpr(expr.Right) {
			t.emitClosureRetain(block, rightVal)
		}
		if t.inferTypeFromExprWithContext(leftID) == "string" &&
			(!strings.HasPrefix(writeName, "__mut_param_") || t.fnOwnedParamSlots[writeName]) {
			// 释放旧值（加载当前值并 release；未初始化时为 null，release 安全）。
			// **借用**参数槽的初值是调用方的字符串，释放它会造成悬垂 → 跳过；
			// 拥有型参数槽（入口已 retain，见 translateFunction）必须释放旧值。
			oldVRID := t.builder.NewVR()
			oldVR := &nir.VirtualRegister{ID: oldVRID}
			block.AddInst(&nir.ValRefInst{Result: oldVR, Name: writeName, Typ: "string"})
			t.emitRelease(block, oldVR)
		}
		// 数值拓宽（x = y，x 更宽）：写入前插入转换
		if dst, ok := t.varTypes[writeName]; ok {
			src := t.inferTypeFromExprWithContext(expr.Right)
			if _, fixed := fixedArrayNIRLen(dst); fixed && !t.isFreshFixedArrayExpr(expr.Right) {
				// 定长数组值语义：赋值复制，源变量保持可用
				rightVal = t.cloneFixedArrayValue(block, rightVal, dst)
			} else {
				rightVal = t.coerceNumeric(block, rightVal, src, dst)
			}
			// match 载荷绑定变量是 subject 载荷的借用视图（D381）：把它赋给
			// 会被作用域析构的局部容器时，二者会释放同一块内存 → 双重释放。
			// 必须深拷贝出独立副本（典型：`match n { Node.Inner(xs) => { rs = xs } }`）。
			// 字段访问 `b.xs`（b 是绑定变量）同样是借用视图，同样要拷贝。
			//
			// 容器下标 / 结构体字段读取（`x = arr[i]` / `x = m[k]` / `x = o.f`）
			// 同样是借用视图（05_内存管理 §5）：所有权在宿主，视图不持有本体。
			// 赋给会被作用域收尾析构的局部变量后，二者释放同一块 → double-free。
			// 与 `val x := arr[i]` 的声明路径同款处理（translator_val.go:357）。
			// **值类型结构体赋值：按值复制**（05_内存管理 §2.1）。
			// `p = q` 之后 q 仍可用；共享本体时改 p 会连带改 q，且作用域
			// 收尾双重释放。字面量/调用结果是新建对象，直接转移——但只在
			// 接收方是**堆本体**（会被 drop）时成立；栈本体的值结构体变量
			// 作用域收尾不释放堆本体，直接转移会泄漏（memory/02 实测）。
			if _, isStruct := t.structFields[dst]; isStruct && !t.isMoveStructNIR(dst) &&
				(t.structDropper == nil || t.structDropper(dst) == "") {
				if !t.isFreshStructExpr(expr.Right) {
					// 纯值结构体按值复制到**栈槽**（InlineCopy，ARC 感知）；深克隆
					// 出的是没有 drop 的堆本体 → 每轮赋值泄漏一份（实测 `q = p`）。
					if copied := t.emitValueStructCopy(block, rightVal, dst); copied != nil {
						rightVal = copied
					} else if dt := t.cloneTypeFor(dst); !descIsLazy(dt) {
						rightVal = t.emitArenaClone(block, rightVal, arenaDesc{Type: dt})
					}
				} else if !stackLit && t.stackVarNames[writeName] {
					// 新建字面量/调用结果：本体是独立堆分配。复制进栈本体后
					// 立即释放临时本体，否则每次赋值泄漏一份。
					if copied := t.emitValueStructCopy(block, rightVal, dst); copied != nil {
						if dt := t.tempDisposeDesc(block, rightVal, dst); !descIsLazy(dt) {
							t.emitDropDesc(block, rightVal, "", dt)
						}
						rightVal = copied
					}
				}
			} else if !assignCopied &&
				(t.isMatchBindingViewExpr(expr.Right) || t.isBorrowedElemExpr(expr.Right)) &&
				t.isFieldValueHeapType(dst) {
				// match 载荷绑定 / 容器下标 / 字段读取：借用视图，赋给拥有型
				// 局部变量前必须深拷贝（否则与宿主双重释放）。
				if dt := t.cloneTypeFor(dst); !descIsLazy(dt) {
					rightVal = t.emitArenaClone(block, rightVal, arenaDesc{Type: dt})
				}
			}
		}
		// 旧值覆盖（语义层 DropOld）：赋值前旧值仍由本作用域拥有。必须在
		// 写入前释放，否则重绑丢失 = 泄漏（数组/Map/结构体/枚举/Option/
		// 定长数组/闭包对象；字符串的旧值释放由上面的 ARC 路径单独处理）。
		if t.markers != nil {
			if m := t.markers.Get(expr.GetID()); m != nil && m.DropOld {
				t.emitDropOldValue(block, writeName)
			}
		}
		block.AddInst(&nir.WriteInst{Name: writeName, Val: rightVal})
		return rightVal
	}

	// 左侧是包限定全局值：pkg.G = val
	if infix, ok := expr.Left.(*parser.InfixExpr); ok && infix.Operator == "." {
		if lid, ok := infix.Left.(*parser.Identifier); ok && t.loadedPkgNames[lid.Value] {
			if _, isLocal := t.varTypes[lid.Value]; !isLocal {
				if rid, ok := infix.Right.(*parser.Identifier); ok {
					if gi := t.lookupQualifiedGlobal(lid.Value, rid.Value); gi != nil {
						rightVal = t.coerceNumeric(block, rightVal,
							t.inferTypeFromExprWithContext(expr.Right), t.globalTypeString(gi))
						t.storeGlobalValue(block, gi, rightVal, expr.Right, false)
						return rightVal
					}
				}
			}
		}
	}

	// 左侧是索引表达式：arr[i] = val（数组元素存储：别名字符串 retain）
	if indexExpr, ok := expr.Left.(*parser.IndexExpr); ok {
		// Map 下标赋值 m[k] = v 与 m.set(k, v) 同语义（retain/晋升/按 desc 释放旧值）。
		// 曾错误落入数组路径 → 运行时按数组越界 panic。
		if strings.HasPrefix(t.inferTypeFromExprWithContext(indexExpr.Left), "map") {
			m := t.translateRootForMutation(fn, block, indexExpr.Left)
			key := t.translateExpr(fn, block, indexExpr.Index)
			val := rightVal
			// 线性核心：视图作为 Map 值时物化独立副本。
			prevVal := val
			val = t.emitViewCopyIfNeeded(block, expr.Right, val)
			valCopied := val != prevVal
			if t.inferTypeFromExprWithContext(expr.Right) == "string" && !t.isStringFreshExpr(expr.Right) {
				t.emitRetain(block, val)
			}
			// 函数值存入 Map：别名 retain（Map 持有独立引用；旧值由 set_desc 按 'f' 释放）
			if isFnNIRType(t.inferTypeFromExprWithContext(expr.Right)) && !t.isFnFreshExpr(expr.Right) {
				t.emitClosureRetain(block, val)
			}
			promotedVal, promoted := t.promoteArenaArg(fn, block, expr.Right, val, nir.PromoteStore)
			if promoted {
				val = promotedVal
			}
			// 定长数组值语义：Map 持有独立副本
			if srcType := t.inferTypeFromExprWithContext(expr.Right); !promoted {
				if _, fixed := fixedArrayNIRLen(srcType); fixed && !t.isFreshFixedArrayExpr(expr.Right) {
					val = t.cloneFixedArrayValue(block, val, srcType)
				}
			}
			// 借用视图作为右值（m2[k] / obj.field）：深克隆后存入，
			// 否则 Map 与视图共享同一堆对象 → 各自释放时双重释放。
			if !promoted && !valCopied && t.isBorrowedElemExpr(expr.Right) {
				typ := t.inferTypeFromExprWithContext(expr.Right)
				if t.isFieldValueHeapType(typ) {
					if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
						val = t.emitArenaClone(block, val, arenaDesc{Type: dt})
					}
				}
			}
			// 窄整数 Map 值按运行时机器字存储：先符号/零扩展到 i64
			mapType := t.inferTypeFromExprWithContext(indexExpr.Left)
			mapKeyT, mapValType := splitMapNIRType(mapType)
			if n, ok := parseNirNumeric(mapValType); ok && !n.isFloat && n.bits < 64 {
				val = t.coerceNumeric(block, val,
					t.inferTypeFromExprWithContext(expr.Right), "i64")
			}
			t.emitMapSetDesc(block, m, key, val, mapKeyT, mapValType, t.isFreshStructExpr(expr.Right))
			t.disposeFreshStringKey(block, indexExpr.Index, key)
			return rightVal
		}
		arr := t.translateRootForMutation(fn, block, indexExpr.Left)
		index := t.translateExpr(fn, block, indexExpr.Index)
		// 别名字符串存入数组：retain（容器持有独立引用）
		// 先 retain 新值再释放旧值：arr[i] = arr[j] 自赋值安全
		if t.inferTypeFromExprWithContext(expr.Right) == "string" && !t.isStringFreshExpr(expr.Right) {
			t.emitRetain(block, rightVal)
		}
		// 函数值存入数组元素：别名 retain（旧元素由下方 elemDesc 'f' 释放）
		if isFnNIRType(t.inferTypeFromExprWithContext(expr.Right)) && !t.isFnFreshExpr(expr.Right) {
			t.emitClosureRetain(block, rightVal)
		}
		// 定长数组元素值语义：先复制新值（arr[i] = arr[i] 时源仍是旧元素），
		// 再释放旧元素——否则元素与源变量共享描述符导致双重释放。
		arrType := t.inferTypeFromExprWithContext(indexExpr.Left)
		if isArrayNIRType(arrType) {
			t.checkArrayConstIndex(indexExpr.Left, arrType, indexExpr.Index)
		}
		if isArrayNIRType(arrType) {
			if _, fixed := fixedArrayNIRLen(arrayElemNIRType(arrType)); fixed &&
				!t.isFreshFixedArrayExpr(expr.Right) {
				rightVal = t.cloneFixedArrayValue(block, rightVal, arrayElemNIRType(arrType))
			}
		}
		// 线性核心：视图作为数组元素时物化独立副本。
		prevElemVal := rightVal
		rightVal = t.emitViewCopyIfNeeded(block, expr.Right, rightVal)
		elemValCopied := rightVal != prevElemVal
		// 借用视图作为右值（arr[j] / obj.field）：数组槽位持有独立所有权，
		// 必须先深克隆——否则两个槽位指向同一结构体，收尾时双重释放
		// （`a[0] = a[1]` 是典型触发形态）。
		if !elemValCopied && t.isBorrowedElemExpr(expr.Right) {
			elemNIR := ""
			if isArrayNIRType(arrType) {
				elemNIR = arrayElemNIRType(arrType)
			}
			if elemNIR != "" && t.isFieldValueHeapType(elemNIR) {
				if dt := t.cloneTypeFor(elemNIR); !descIsLazy(dt) {
					rightVal = t.emitArenaClone(block, rightVal, arenaDesc{Type: dt})
				}
			}
		}
		// arena 值存入数组元素：晋升为堆副本（与 map.set / 结构体字段同路）。
		// 此前数组元素赋值漏了这一步——`arr[i] = 返回集合的函数()` 会把调用方
		// arena 帧里的值直接存进槽位，帧回收后元素悬垂（段错误，D382）。
		if promoted, ok := t.promoteArenaArg(fn, block, expr.Right, rightVal, nir.PromoteStore); ok {
			rightVal = promoted
		}
		// 覆盖元素：按元素描述释放旧值（字符串 release / 容器深释放；惰性跳过）
		// 数组持有旧引用的所有权；越界读到 null 释放安全
		// 借用型数组（keys()/视图切片）：元素不归本数组所有 → 不释放
		if id, ok := indexExpr.Left.(*parser.Identifier); ok {
			if vt, ok := t.varTypes[id.Value]; ok && isArrayNIRType(vt) && !t.borrowedElemArr[id.Value] {
				if dt := t.nirTypeToDropType(arrayElemNIRType(vt)); !descIsLazy(dt) {
					oldVRID := t.builder.NewVR()
					oldVR := &nir.VirtualRegister{ID: oldVRID}
					block.AddInst(&nir.ArrGetInst{Result: oldVR, Arr: arr, Index: index, ElemType: arrayElemNIRType(vt)})
					// arena 数组（varRegion）的元素本体与数组同在一个 arena，
					// 不能 free 本体 —— 用 release_desc（只释放堆字段）。
					// 堆数组照旧用 drop_desc（连本体一起 free）。
					if t.varRegion[id.Value] {
						t.emitReleaseDesc(block, oldVR, "", dt)
					} else {
						t.emitDropDesc(block, oldVR, "", dt)
					}
				}
			}
		}
		// 窄整数元素按 8 字节槽存储：先扩展到 i64（读取时按 ElemType 截取）
		if isArrayNIRType(arrType) {
			if n, ok := parseNirNumeric(arrayElemNIRType(arrType)); ok && !n.isFloat && n.bits < 64 {
				rightVal = t.coerceNumeric(block, rightVal,
					t.inferTypeFromExprWithContext(expr.Right), "i64")
			}
		}
		block.AddInst(&nir.ArrSetInst{Arr: arr, Index: index, Val: rightVal,
			ElemType: arrayElemNIRType(arrType),
			// 定长数组常量下标：类型即长度，可直接证在界内。
			BoundsProven: t.constIndexWithinFixedLen(arrType, indexExpr.Index)})
		if stackLit {
			t.emitReleaseDesc(block, rightVal, "", t.cloneTypeFor(stackLitType))
		}
		return rightVal
	}

	// 左侧是点访问：obj.field = val（结构体字段存储：别名字符串 retain）
	if infixExpr, ok := expr.Left.(*parser.InfixExpr); ok && infixExpr.Operator == "." {
		obj := t.translateRootForMutation(fn, block, infixExpr.Left)
		fieldName := ""
		if right, ok := infixExpr.Right.(*parser.Identifier); ok {
			fieldName = right.Value
		}
		fieldIndex := 0
		fieldType := ""
		/* 接收者类型：标识符走 varTypes（快路径）；**嵌套字段**（如 self.inner.n）
		 * 的左侧是点访问表达式，必须走通用推断——否则 fieldType/fieldIndex 双双
		 * 缺失 → codegen 把空类型静默当作 i8*（字符串槽）→ 对 int 字段生成非法 IR。 */
		structType := ""
		if leftID, isID := infixExpr.Left.(*parser.Identifier); isID {
			if vt, ok := t.varTypes[leftID.Value]; ok {
				structType = vt
			}
		}
		if structType == "" {
			structType = t.inferTypeFromExprWithContext(infixExpr.Left)
		}
		if structType != "" {
			if indices, ok := t.structFieldIndices[structType]; ok {
				if idx, ok := indices[fieldName]; ok {
					fieldIndex = idx
				}
			}
			if fields, ok := t.structFields[structType]; ok {
				fieldType = fields[fieldName]
			}
		}
		// 别名字符串存入结构体字段：retain（容器持有独立引用）
		// 先 retain 新值再释放旧值：obj.f = obj.f 别名自赋值安全
		if t.inferTypeFromExprWithContext(expr.Right) == "string" && !t.isStringFreshExpr(expr.Right) {
			t.emitRetain(block, rightVal)
		}
		// 函数值存入结构体字段：别名 retain（旧字段由下方 fieldDesc 'f' 释放）
		if isFnNIRType(t.inferTypeFromExprWithContext(expr.Right)) && !t.isFnFreshExpr(expr.Right) {
			t.emitClosureRetain(block, rightVal)
		}
		// 定长数组字段值语义：先复制新值（自赋值 h.data = h.data 时源仍是旧值），
		// 再释放旧字段，最后写入——否则字段与源变量共享描述符，作用域收尾双重释放。
		if fieldType != "" {
			if _, fixed := fixedArrayNIRLen(fieldType); fixed && !t.isFreshFixedArrayExpr(expr.Right) {
				rightVal = t.cloneFixedArrayValue(block, rightVal, fieldType)
			}
			// 线性核心：视图作为字段值 → 物化独立副本。
			prevFieldVal := rightVal
			rightVal = t.emitViewCopyIfNeeded(block, expr.Right, rightVal)
			fieldValCopied := rightVal != prevFieldVal
			// 借用视图作为右值（obj2.f / arr[i]）：字段持有独立所有权，先深克隆，
			// 否则字段与原视图共享同一堆对象 → 收尾时双重释放。
			//
			// **内联值结构体**例外：按值语义复制到字段槽（`inlinecopy`），
			// 深克隆会分配独立堆本体而值结构体没有 drop → 每轮泄漏一份
			// （`s.fg = p.fg` 实测 30 万轮 16MB；`ResolveStyle0` 的
			// `st.fg = parent.fg` 命中同一条）。
			if !fieldValCopied && t.isBorrowedElemExpr(expr.Right) && t.isFieldValueHeapType(fieldType) {
				if dt := t.cloneTypeFor(fieldType); !descIsLazy(dt) {
					if dt.Inline {
						if copied := t.emitValueStructCopy(block, rightVal, fieldType); copied != nil {
							rightVal = copied
							fieldValCopied = true
						}
					}
					if !fieldValCopied {
						rightVal = t.emitArenaClone(block, rightVal, arenaDesc{Type: dt})
					}
				}
			}
			// arena 值作为右值（区域继承函数返回的本体在调用方帧里）：
			// 字段会持有独立所有权并在覆盖/收尾时 free，若不晋升就是
			// free 非 malloc 内存（ASan bad-free，实测 `self.cur = mk("z")`）。
			// 与字面量字段路径（structLitSets）同一条规则：所有权转移点必须克隆。
			if !t.isBorrowedElemExpr(expr.Right) {
				if promoted, ok := t.promoteArenaArg(fn, block, expr.Right, rightVal, nir.PromoteStore); ok {
					rightVal = promoted
				}
			}
		}
		// 覆盖字段：按字段描述释放旧值（字符串 release / 容器深释放；惰性跳过）
		// 结构体持有旧引用的所有权；未初始化为 null 释放安全
		//
		// **内联值结构体字段**（`valueStructSize` 成功且非句柄，如 App.win /
		// App.inp）的本体**嵌在宿主结构体里**，不是独立分配：只能用 release
		// 语义（只释放字段内的字符串/闭包，保留本体）；用 drop 语义会让
		// `nsoar_free_body(字段地址)` 把宿主本体当独立静态对象回收——字段
		// 恰在 offset 0 时（App.win）字段地址 == App 本体地址，整个 App 被
		// staticFreePtr 塞进空闲链，随后任意 208B 静态分配（如 app.clone()）
		// 复用并清零同一块 → 源对象与克隆全变 0（实测 wtest18），字段不在
		// offset 0 时则是块中间地址被当块头，触发 staticFreePtr 尺寸校验 panic。
		if fieldType != "" {
			if dt := t.nirTypeToDropType(fieldType); !descIsLazy(dt) {
				oldVRID := t.builder.NewVR()
				oldVR := &nir.VirtualRegister{ID: oldVRID}
				block.AddInst(&nir.StructGetInst{
					Result: oldVR, Obj: obj, ObjType: structType, Field: fieldName,
					FieldType: fieldType, FieldIndex: fieldIndex,
					FieldOffset: t.structFieldOffset(structType, fieldName),
				})
				if _, inline := t.valueStructSize(fieldType); inline && !t.isHandleType(fieldType) {
					t.emitReleaseDesc(block, oldVR, "", dt)
				} else {
					t.emitDropDesc(block, oldVR, "", dt)
				}
			}
		}
		// 未定型字面量按字段类型窄化（语义层已检查可表示性）
		if fieldType != "" {
			rightVal = t.coerceNumeric(block, rightVal,
				t.inferTypeFromExprWithContext(expr.Right), fieldType)
		}
		block.AddInst(&nir.StructSetInst{Obj: obj, ObjType: structType, Field: fieldName, Val: rightVal,
			FieldType: fieldType, FieldDrop: t.cloneTypeFor(fieldType), FieldIndex: fieldIndex,
			FieldOffset: t.structFieldOffset(structType, fieldName)})
		if stackLit {
			t.emitReleaseDesc(block, rightVal, "", t.cloneTypeFor(stackLitType))
		}
		return rightVal
	}

	return rightVal
}

// isMatchBindingViewExpr 表达式是否是「match 载荷绑定变量」的借用视图：
// 裸标识符 `xs`，或从其出发的字段/下标链 `b.xs`、`b.inner.xs`。
//
// 这些表达式不拥有堆本体（本体归 match 的 subject），赋给会被作用域析构的
// 局部变量/字段时必须深拷贝，否则两处释放同一块 → double-free。
func (t *Translator) isMatchBindingViewExpr(expr parser.Expr) bool {
	for {
		switch e := expr.(type) {
		case *parser.Identifier:
			return t.matchBindings[e.Value]
		case *parser.InfixExpr:
			if e.Operator != "." {
				return false
			}
			expr = e.Left
		case *parser.IndexExpr:
			expr = e.Left
		default:
			return false
		}
	}
}

// ============================================================================
// S5 静态边界（阶段 1）：常量下标可证越界 → 编译错误（MAL §3.9 / 05_内存管理）
//
// 规范：编译器能证明下标在界内则消除检查；证不出必须报错，不存在
// 「运行时越界 panic」。阶段 1 覆盖**编译期可直接判定**的形态：
//   · 常量下标（含一元负号），接收者是数组字面量或定长数组 [N]T；
//   · 常量切片边界（lo/hi 与同上长度）；
//   · 负数常量下标（任何数组：始终非法）。
// 动态下标的证明（循环归纳变量/守卫/切片长度）在后续阶段接入 BCE 结论。
// ============================================================================

// constIntValue 把整数字面量（含一元 +/-）解析为编译期常量。
func constIntValue(e parser.Expr) (int64, bool) {
	switch x := e.(type) {
	case *parser.IntLit:
		if x.BigValue != "" {
			return 0, false
		}
		return x.Value, true
	case *parser.PrefixExpr:
		if v, ok := constIntValue(x.Right); ok {
			switch x.Operator {
			case "-":
				return -v, true
			case "+":
				return v, true
			}
		}
	}
	return 0, false
}

// staticArrayLen 编译期可确定的数组长度：数组字面量 / 定长数组 [N]T。
func (t *Translator) staticArrayLen(recv parser.Expr, recvType string) (int64, bool) {
	if lit, ok := recv.(*parser.ArrayLit); ok {
		return int64(len(lit.Elems)), true
	}
	// 不可变 val 的字面量数组：长度在作用域内恒定（见 Translator.arrayLens）。
	if id, ok := recv.(*parser.Identifier); ok {
		if n, ok2 := t.arrayLens[id.Value]; ok2 {
			return n, true
		}
	}
	if n, ok := fixedArrayNIRLen(recvType); ok {
		return int64(n), true
	}
	return 0, false
}

// constIndexWithinFixedLen 定长数组 [N]T 的常量下标是否在界内。
// 长度来自类型本身，无需运行期信息 → 可直接标记为已证明（S5）。
func (t *Translator) constIndexWithinFixedLen(recvType string, idx parser.Expr) bool {
	v, ok := constIntValue(idx)
	if !ok {
		return false
	}
	n, ok := fixedArrayNIRLen(recvType)
	if !ok {
		return false
	}
	return v >= 0 && v < int64(n)
}

// checkArrayConstIndex 常量下标可证越界 → 编译错误。
func (t *Translator) checkArrayConstIndex(recv parser.Expr, recvType string, idx parser.Expr) {
	v, ok := constIntValue(idx)
	if !ok {
		return
	}
	pos := idx.GetPos()
	if v < 0 {
		t.addError(pos.String() + "：数组下标为负（" + fmt.Sprintf("%d", v) +
			"），编译期可证越界；越界必须是编译错误（MAL §3.9）")
		return
	}
	if n, ok2 := t.staticArrayLen(recv, recvType); ok2 && v >= n {
		t.addError(pos.String() + "：数组下标 " + fmt.Sprintf("%d", v) +
			" 超出长度 " + fmt.Sprintf("%d", n) + "，编译期可证越界（MAL §3.9）")
	}
}

// checkSliceConstBounds 常量切片边界可证非法 → 编译错误。
func (t *Translator) checkSliceConstBounds(expr *parser.SliceExpr, recvType string) {
	n, known := t.staticArrayLen(expr.Left, recvType)
	low, lowOK := int64(0), true
	if expr.Low != nil {
		low, lowOK = constIntValue(expr.Low)
	}
	high, highOK := n, known
	if expr.High != nil {
		high, highOK = constIntValue(expr.High)
	}
	pos := expr.GetPos()
	if lowOK && low < 0 {
		t.addError(pos.String() + "：切片下界为负（" + fmt.Sprintf("%d", low) + "），编译期可证越界（MAL §3.9）")
		return
	}
	if highOK && high < 0 {
		t.addError(pos.String() + "：切片上界为负（" + fmt.Sprintf("%d", high) + "），编译期可证越界（MAL §3.9）")
		return
	}
	if lowOK && highOK && high < low {
		t.addError(pos.String() + "：切片上界 " + fmt.Sprintf("%d", high) +
			" 小于下界 " + fmt.Sprintf("%d", low) + "，编译期可证越界（MAL §3.9）")
		return
	}
	if known && lowOK && low > n {
		t.addError(pos.String() + "：切片下界 " + fmt.Sprintf("%d", low) +
			" 超出长度 " + fmt.Sprintf("%d", n) + "，编译期可证越界（MAL §3.9）")
		return
	}
	if known && highOK && high > n {
		t.addError(pos.String() + "：切片上界 " + fmt.Sprintf("%d", high) +
			" 超出长度 " + fmt.Sprintf("%d", n) + "，编译期可证越界（MAL §3.9）")
	}
}
