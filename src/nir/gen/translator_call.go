package nirgen

import (
	"strings"

	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
)

// viewNeedsCopyExpr 该表达式是借用视图，且语义层已判定在所有权转移点
// 需要物化独立副本（ForceCopy）。翻译器在这些点自动克隆，用户无需 .clone()。
func (t *Translator) viewNeedsCopyExpr(expr parser.Expr) bool {
	// match 载荷绑定变量是 subject 载荷的**借用视图**：在任何所有权转移点
	// （入容器/字段/返回/拥有型实参）都要物化独立副本。字符串走 ARC
	// retain，纯值结构体由按值复制块处理——这里只覆盖「独立堆本体」形态，
	// 避免与既有复制路径叠加成双重克隆。
	if id, ok := expr.(*parser.Identifier); ok && t.matchBindings[id.Value] {
		typ := t.inferTypeFromExprWithContext(expr)
		if typ == "" || typ == "string" || !t.isFieldValueHeapType(typ) {
			return false
		}
		if _, isStruct := t.structFields[typ]; isStruct && !t.isMoveStructNIR(typ) {
			return false
		}
		return true
	}
	// 闭包形参是调用方值的借用：在转移位置物化副本（与 match 载荷绑定
	// 同一规则）。值结构体由按值复制块处理，字符串走 ARC retain。
	if id, ok := expr.(*parser.Identifier); ok && t.closureBorrowParams[id.Value] {
		typ := t.inferTypeFromExprWithContext(expr)
		if typ == "" || typ == "string" || !t.isFieldValueHeapType(typ) {
			return false
		}
		if _, isStruct := t.structFields[typ]; isStruct && !t.isMoveStructNIR(typ) {
			return false
		}
		return true
	}
	if t.markers == nil || expr == nil {
		return false
	}
	if id, ok := expr.(*parser.Identifier); ok {
		m := t.varMarker(id.Value)
		return m != nil && m.ForceCopy
	}
	m := t.markers.Get(expr.GetID())
	return m != nil && m.ForceCopy
}

// varMarker 按「当前函数 + 变量名」查语义 marker（视图 ForceCopy 标记挂在
// 声明节点上，而翻译器在**使用点**只能看到变量名）。
func (t *Translator) varMarker(name string) *semantic.NodeMarker {
	if t.markers == nil || name == "" {
		return nil
	}
	// 声明点登记的精确映射优先（curFnName 在函数体翻译阶段为空，按函数名
	// 扫描不可用）。
	if m, ok := t.varMarkers[name]; ok {
		return m
	}
	key := t.curFnName + "\x00" + name
	if m, ok := t.varMarkerCache[key]; ok {
		return m
	}
	var found *semantic.NodeMarker
	for _, m := range t.markers.All() {
		if m == nil || m.VarName != name {
			continue
		}
		if m.FuncName == t.curFnName ||
			(t.curFnName != "" && strings.HasSuffix(t.curFnName, "."+m.FuncName)) ||
			(m.FuncName != "" && strings.HasSuffix(m.FuncName, "."+t.curFnName)) {
			found = m
			break
		}
	}
	t.varMarkerCache[key] = found
	return found
}

// emitViewCopyIfNeeded 若表达式是 ForceCopy 视图，发射一次边界深克隆。
func (t *Translator) emitViewCopyIfNeeded(block *nir.BasicBlock, expr parser.Expr, val nir.Value) nir.Value {
	if !t.viewNeedsCopyExpr(expr) {
		return val
	}
	// 新构造的枚举值（`Ev.Variant(...)` / `Ev.Tag`）不是借用视图：不存在需要
	// 物化的共享存储，语义层按位置打的 ForceCopy 对它没有意义。克隆只会产出
	// 一份无人释放的副本（实测 `size(Node.Empty)` 每次调用泄漏一份标签本体）。
	if t.isFreshEnumValueExpr(expr) {
		return val
	}
	typ := t.inferTypeFromExprWithContext(expr)
	if typ == "" {
		return val
	}
	return t.cloneCrossBoundary(block, typ, val)
}

// cloneCrossBoundary 跨任务/通道边界复制一份独立所有权（MAL §9.4）。
// 用户 `.clone()` 与裸 send 的透明拷贝共用这一实现，保证两条路径语义一致。
func (t *Translator) cloneCrossBoundary(block *nir.BasicBlock, recvType string, val nir.Value) nir.Value {
	// 带用户析构的类型（sync.* 句柄包装）：用户 fn clone 复制独立所有权。
	if cloner := t.userCloneFn(recvType); cloner != "" {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		// S8-A：合成调用也要抄所有权契约（否则 L6 报「契约缺失」，
		// 且 callSinks 会跳过实参转移判定）。
		block.AddInst(&nir.CallInst{Result: vr, Func: cloner,
			Args: []nir.Value{val}, RetType: "i8*",
			ArgOwned: t.ownedArgsFor(cloner, 1)})
		return vr
	}
	if strings.HasPrefix(recvType, "shared_") {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_shared_clone",
			Args: []nir.Value{val}, RetType: "i8*"})
		return vr
	}
	if recvType == "string" {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_string_copy",
			Args: []nir.Value{val}, RetType: "i8*"})
		return vr
	}
	// 必须用带递归类型表的克隆描述（cloneTypeFor），否则递归枚举字段
	// 会漏拷 → 副本与原值共享子块 → 双重释放（D381）。
	dt := t.cloneTypeFor(recvType)
	if descIsLazy(dt) {
		return val // 标量/未知：按值复制
	}
	// 纯值结构体（Inline：槽内字节）：克隆 = 按值复制。走 nsoar_clone_desc
	// 会分配一份独立堆本体重，而值结构体没有 drop 标记（栈/槽值）→ 每次
	// `.clone()` 泄漏一份本体（实测数组元素交换循环每轮 +1 个静态对象）。
	if dt != nil && dt.Inline {
		if cp := t.emitValueStructCopy(block, val, recvType); cp != nil {
			return cp
		}
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	cloneFunc, retType := "nsoar_clone_desc", "i8*"
	if descIsHandleDesc(dt, t.structHandles) {
		cloneFunc, retType = "nsoar_clone_desc_h", "i64"
	}
	block.AddInst(&nir.CallInst{Result: vr, Func: cloneFunc,
		Args:    []nir.Value{val, &nir.ConstDesc{Type: dt}, &nir.ConstCString{Val: ""}},
		RetType: retType})
	return vr
}

// disposeInheritedCloneSource 克隆源是「区域继承函数调用的返回值」时，
// 在克隆完成后释放其字段资源（本体随 arena 回滚，字段不会）。
//
// 只处理直接调用（临时值、无别名）；变量/字段/元素视图的所有权在宿主，
// 不能在这里释放。字符串/标量没有字段资源，跳过。
func (t *Translator) disposeInheritedCloneSource(block *nir.BasicBlock, expr parser.Expr, val nir.Value) {
	if block == nil || val == nil || expr == nil {
		return
	}
	call, ok := expr.(*parser.CallExpr)
	if !ok || !t.calleeInherited(call) {
		return
	}
	typ := t.inferTypeFromExprWithContext(expr)
	if typ == "" || typ == "string" {
		return
	}
	dt := t.tempDisposeDesc(block, val, typ)
	if dt == nil || descIsLazy(dt) {
		return
	}
	t.emitReleaseDesc(block, val, "", dt)
}

// callReturnsString 调用表达式是否返回 string（含类型推断失败的链式方法
// 兜底：用接收者静态类型 + 方法返回类型）。
func (t *Translator) callReturnsString(c *parser.CallExpr) bool {
	if c == nil {
		return false
	}
	if t.inferTypeFromExprWithContext(c) == "string" {
		return true
	}
	if inf, ok := c.Func.(*parser.InfixExpr); ok && inf.Operator == "." {
		if rid, ok := inf.Right.(*parser.Identifier); ok {
			if rt := t.inferTypeFromExprWithContext(inf.Left); rt != "" {
				if fn := t.resolveQualifiedFunc(rt + "." + rid.Value); fn != "" {
					return t.fnReturnTypeOf(fn) == "string"
				}
			}
		}
	}
	return false
}

// isMapGetBorrow 该调用是否是 Map 内部视图（借用）的唯一字符串返回内建。
// 接收者类型推断不出时保守按借用处理（悬垂优先于泄漏）。
func (t *Translator) isMapGetBorrow(c *parser.CallExpr) bool {
	if c == nil {
		return false
	}
	inf, ok := c.Func.(*parser.InfixExpr)
	if !ok || inf.Operator != "." {
		return false
	}
	rid, ok := inf.Right.(*parser.Identifier)
	if !ok || rid.Value != "get" {
		return false
	}
	rt := t.inferTypeFromExprWithContext(inf.Left)
	if rt == "" {
		// 无法区分 Map.get（借用视图）与用户方法 get（可能交出拥有引用）：
		// 两种处理会分别导致悬垂或泄漏，按“证不出即拒绝”报翻译错误。
		t.addError("无法静态确定 'get' 调用的接收者类型（Map.get 是借用视图，用户方法可能交出拥有引用）；请为接收者或中间表达式显式标注类型")
		return true
	}
	return strings.HasPrefix(rt, "map")
}

// stringCallArgOwned 字符串返回调用是否按统一 ABI 把一份**拥有引用**交给
// 调用方。除 Map.get 视图外，所有字符串返回调用（自由函数/方法/包函数）
// 都由被调方在 return 前 retain 或直接返回新构造/转移的引用。
func (t *Translator) stringCallArgOwned(c *parser.CallExpr) bool {
	return c != nil && t.callReturnsString(c) && !t.isMapGetBorrow(c)
}

// disposeFreshStringKey Map get/del/has 的键实参是**新建字符串**（拼接/
// 调用结果）时，查找/删除只借用键，调用方持有的那份引用必须在指令后释放。
// 漏掉时每次 `m.get(ToLower(name))` 泄漏一个小写化字符串（http.Response.Header
// 实测；S8 字符串 ARC 令牌发现）。
func (t *Translator) disposeFreshStringKey(block *nir.BasicBlock, expr parser.Expr, key nir.Value) {
	if block == nil || expr == nil || key == nil {
		return
	}
	if t.inferTypeFromExprWithContext(expr) != "string" {
		return
	}
	if t.isStringFreshExpr(expr) {
		t.emitRelease(block, key)
	}
}

// implicitChanCopy 裸通道 send 实参的透明拷贝（MAL §9.4）：仅当语义层标记
// ImplicitChanCopy 时复制；显式 .move()/.clone()/.share() 不经过这里。
func (t *Translator) implicitChanCopy(block *nir.BasicBlock, expr parser.Expr, val nir.Value) nir.Value {
	if t.markers == nil || expr == nil {
		return val
	}
	if m := t.markers.Get(expr.GetID()); m == nil || !m.ImplicitChanCopy {
		return val
	}
	typ := t.inferTypeFromExprWithContext(expr)
	return t.cloneCrossBoundary(block, typ, val)
}

// translateCall 翻译函数调用
func (t *Translator) translateCall(fn *nir.Function, block *nir.BasicBlock, expr *parser.CallExpr) nir.Value {
	// 新建字符串作为**方法接收者**（`greet(i).len()`）：被调方只借用接收者，
	// 方法返回非 string 时结果不可能别名接收者 → 调用返回后释放该临时引用。
	// 漏掉会让每个「临时字符串 + 标量方法」泄漏一个字符串（实测 30 万次
	// `greet(i).len()` 增长 ~14MB）。
	var freshStrReceivers []nir.Value
	// 新建拥有型接收者（枚举/容器/结构体字面量）的调用后释放清单
	var freshRecvTemps []readonlyTemp
	// 编译期契约 assume(cond)（08_array.md §3.1）：语义层已打标记。
	// 只读实参位置上的内建 Option 临时值（对象池块）：调用后归还池。
	var freshOptionArgs []nir.Value
	// 只发射 AssumeInst 供静态证明使用，**不生成任何运行期检查**。
	if t.markers != nil && len(expr.Args) == 1 {
		if m := t.markers.Get(expr.GetID()); m != nil && m.Assume {
			cond := t.translateExpr(fn, block, expr.Args[0])
			block.AddInst(&nir.AssumeInst{Cond: cond})
			return &nir.ConstInt{Val: 0}
		}
	}
	// 内建 Option 构造器（D303）：Option.Some(v) / Option.None
	if ctor, ok := optionCtorName(expr.Func); ok {
		return t.translateOptionCtor(fn, block, expr.Args, ctor)
	}
	// 枚举变体构造器（D331）：Shape.Circle(3)
	if enumName, variant, ok := t.enumCtorOf(expr); ok {
		return t.translateEnumCtor(fn, block, expr, enumName, variant)
	}
	// 编译期常量函数：零参调用直接折成立即数（见 WithConstFns）。
	// 运行时的字段偏移（nsoar_task_off_<field>() 等）走这条路径——否则
	// 热路径每个任务几十次跨编译单元调用；发布构建靠 ThinLTO 折叠，
	// 但 debug/ASan/跨架构构建禁用 LTO，那时就是真实调用。
	if len(t.constFns) > 0 && len(expr.Args) == 0 {
		if id, ok := expr.Func.(*parser.Identifier); ok {
			if v, hit := t.constFns[id.Value]; hit {
				return &nir.ConstInt{Val: v}
			}
		}
	}

	// 多返回值调用：取出待传入的 sret 缓冲（必须在翻译实参前消费，
	// 否则实参里的嵌套调用会误用它）
	retPtr := t.pendingRetPtr
	t.pendingRetPtr = nil

	// 类型别名转换：Small(x) 与底层数值类型转换等价（类型系统 §8）。
	// 只有目标解析为标量数值类型时按转换处理；结构体/枚举别名仍按普通调用
	// 处理（语义层已拒绝）。
	if id, ok := expr.Func.(*parser.Identifier); ok && len(expr.Args) == 1 {
		if dst, ok := t.aliasCastTarget(id.Value); ok {
			val := t.translateExpr(fn, block, expr.Args[0])
			src := t.inferTypeFromExprWithContext(expr.Args[0])
			return t.coerceNumeric(block, val, src, dst)
		}
	}
	// 包限定别名转换：pkg.Small(x)
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 1 {
		if name, ok := dottedPureName(infix); ok && strings.Contains(name, ".") {
			if dst, ok := t.aliasCastTarget(name); ok {
				val := t.translateExpr(fn, block, expr.Args[0])
				src := t.inferTypeFromExprWithContext(expr.Args[0])
				return t.coerceNumeric(block, val, src, dst)
			}
		}
	}

	// Task<T> 内建方法：wait() / cancel()（运行时任务句柄）
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			recvType := t.inferTypeFromExprWithContext(infix.Left)
			if strings.HasPrefix(recvType, "task_") {
				if right.Value == "wait" {
					handle := t.translateExpr(fn, block, infix.Left)
					elemType := strings.TrimPrefix(recvType, "task_")
					// spawn 多返回值：任务结果是隐藏结构体对象，按字段解包
					// 写入调用方的 sret 缓冲（val a, b := t.wait()!）。
					if strings.HasPrefix(elemType, "__TaskResult_") {
						raw := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.CallInst{Result: raw, Func: "nsoar_task_wait",
							Args: []nir.Value{handle}, RetType: "i64"})
						t.stampLastCall(block)
						obj := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.IntToPtrInst{Result: obj, IntVal: raw, Typ: elemType})
						var errVR nir.Value
						if fields, ok := t.structFields[elemType]; ok {
							idx := t.structFieldIndices[elemType]
							ordered := make([]string, len(fields))
							for fname, i := range idx {
								if fname == "err" {
									continue
								}
								if i >= 0 && i < len(ordered) {
									ordered[i] = fname
								}
							}
							nirTypes := make([]string, len(ordered))
							for i, fname := range ordered {
								nirTypes[i] = fields[fname]
							}
							offsets := t.multiRetOffsets(nirTypes)
							for i, fname := range ordered {
								if retPtr == nil {
									break
								}
								fv := &nir.VirtualRegister{ID: t.builder.NewVR()}
								block.AddInst(&nir.StructGetInst{Result: fv, Obj: obj,
									Field: fname, FieldType: nirTypes[i], ObjType: elemType,
									FieldIndex: i, FieldOffset: t.structFieldOffset(elemType, fname)})
								block.AddInst(&nir.TupleSetInst{Buffer: retPtr, Index: i,
									Offset: offsets[i], Val: fv, Typ: nirTypes[i]})
							}
						}
						if t.taskResultErrStructs[elemType] {
							ev := &nir.VirtualRegister{ID: t.builder.NewVR()}
							block.AddInst(&nir.StructGetInst{Result: ev, Obj: obj,
								Field: "err", FieldType: "i64", ObjType: elemType,
								FieldIndex: t.structFieldIndices[elemType]["err"], FieldOffset: t.structFieldOffset(elemType, "err")})
							truncErr := &nir.VirtualRegister{ID: t.builder.NewVR()}
							block.AddInst(&nir.TruncInst{Result: truncErr, Val: ev, To: "i16"})
							errVR = truncErr
						}
						return errVR
					}
					// 带错误类型的任务结果：元组 {value, error}
					if strings.HasPrefix(elemType, "__tuple_") {
						innerType := tupleValueTypeName(elemType)
						vrID := t.builder.NewVR()
						vr := &nir.VirtualRegister{ID: vrID}
						// 运行时返回 long long；指针结果（string/结构体等）
						// 需要 inttoptr 还原，标量（float/bool/窄整数）按
						// 打包方式对称还原。
						callResult := vr
						retTy := innerType
						conv := ""
						isPtr := nirTypeIsPointer(innerType)
						if isPtr {
							callResult = &nir.VirtualRegister{ID: t.builder.NewVR()}
							retTy = "i64"
						} else if c := taskResultConv(innerType); c != "" {
							callResult = &nir.VirtualRegister{ID: t.builder.NewVR()}
							retTy = "i64"
							conv = c
						}
						if fn.ErrorType != "" {
							slot := t.ensureTaskErrSlot(block)
							block.AddInst(&nir.CallInst{Result: callResult, Func: "nsoar_task_wait_ex",
								Args: []nir.Value{handle, slot}, RetType: retTy})
							t.stampLastCall(block)
						} else {
							block.AddInst(&nir.CallInst{Result: callResult, Func: "nsoar_task_wait_or_panic",
								Args: []nir.Value{handle}, RetType: retTy})
							t.stampLastCall(block)
						}
						if callResult != vr {
							if isPtr {
								block.AddInst(&nir.IntToPtrInst{Result: vr, IntVal: callResult, Typ: innerType})
								return vr
							}
							return t.taskResultUnpack(block, callResult, conv)
						}
						return vr
					}
					vrID := t.builder.NewVR()
					vr := &nir.VirtualRegister{ID: vrID}
					if nir.IsWideSlot(elemType) {
						// 128 位结果（D378）：等待侧取回低 64 位 + 高 64 位，
						// 拼回 i128。结果槽是任务对象的双字槽，不装箱。
						hiSlot := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.AllocaInst{Result: hiSlot, Typ: "i64"})
						lo := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.CallInst{Result: lo, Func: "nsoar_task_wait_wide",
							Args: []nir.Value{handle, hiSlot}, RetType: "i64"})
						t.stampLastCall(block)
						hi := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.LoadInst{Result: hi, Typ: "i64", Ptr: hiSlot})
						// 拼接：lo | (hi << 64)
						loWide := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.ZExtInst{Result: loWide, Val: lo, To: "i128"})
						hiWide := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.ZExtInst{Result: hiWide, Val: hi, To: "i128"})
						hiShift := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.ShlInst{Result: hiShift, LHS: hiWide,
							RHS: &nir.ConstInt{Val: 64}, Typ: "i128"})
						block.AddInst(&nir.BitOrInst{Result: vr, LHS: loWide, RHS: hiShift, Typ: "i128"})
						return vr
					}
					if nirTypeIsPointer(elemType) {
						raw := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.CallInst{Result: raw, Func: "nsoar_task_wait",
							Args: []nir.Value{handle}, RetType: "i64"})
						t.stampLastCall(block)
						block.AddInst(&nir.IntToPtrInst{Result: vr, IntVal: raw, Typ: elemType})
					} else if conv := taskResultConv(elemType); conv != "" {
						raw := &nir.VirtualRegister{ID: t.builder.NewVR()}
						block.AddInst(&nir.CallInst{Result: raw, Func: "nsoar_task_wait",
							Args: []nir.Value{handle}, RetType: "i64"})
						t.stampLastCall(block)
						return t.taskResultUnpack(block, raw, conv)
					} else {
						block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_task_wait",
							Args: []nir.Value{handle}, RetType: "i64"})
						t.stampLastCall(block)
					}
					return vr
				}
				if right.Value == "cancel" {
					handle := t.translateExpr(fn, block, infix.Left)
					block.AddInst(&nir.CallInst{Func: "nsoar_task_cancel",
						Args: []nir.Value{handle}, RetType: "void"})
					return &nir.ConstInt{Val: 0}
				}
			}
		}
	}

	// 通道内建：chan.new(cap) / send / recv / close / clone
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		right, rok := infix.Right.(*parser.Identifier)
		if rok {
			// chan.new(cap) / chan.new_spsc(cap)：元素类型来自 val 声明的 Chan<T> 注解
			if left, lok := infix.Left.(*parser.Identifier); lok && left.Value == "chan" &&
				(right.Value == "new" || right.Value == "new_spsc" || right.Value == "new_unbounded") && len(expr.Args) == 1 {
				capVal := t.translateExpr(fn, block, expr.Args[0])
				elem := t.chanElemHint
				if elem == "" {
					elem = "i64"
				}
				vrID := t.builder.NewVR()
				vr := &nir.VirtualRegister{ID: vrID}
				ctor := "nsoar_chan_new"
				if right.Value == "new_spsc" {
					ctor = "nsoar_chan_new_spsc"
				} else if right.Value == "new_unbounded" {
					ctor = "nsoar_chan_new_unbounded"
				} else if right.Value == "new" && t.chanAutoSpsc {
					// 语义层已证明单发送者 + 单接收者 → 位置推进免原子 RMW，
					// 且免掉运行期身份认领（_auto 版本，D293）
					ctor = "nsoar_chan_new_spsc_auto"
					t.chanAutoSpsc = false // 只作用于本次构造
				} else if right.Value == "new" && t.chanRecvOnly {
					// 端点角色推导（§5.2.2）：本句柄只接收 → 创建时不计发送端，
					// 使「spawn 生产者后自己收」能自动关闭（§5.2.1）。
					ctor = "nsoar_chan_new_recvonly"
					t.chanRecvOnly = false // 只作用于本次构造
				}
				block.AddInst(&nir.CallInst{Result: vr, Func: ctor,
					Args:    []nir.Value{capVal, t.descArg(elem), &nir.ConstCString{Val: ""}},
					RetType: "i64"})
				return vr
			}
			recvType := t.inferTypeFromExprWithContext(infix.Left)
			if strings.HasPrefix(recvType, "chan_") {
				elem := strings.TrimPrefix(recvType, "chan_")
				handle := t.translateExpr(fn, block, infix.Left)
				switch right.Value {
				case "send":
					if len(expr.Args) == 1 {
						// 发送实参位置的泛型枚举上下文推断（D381）：元素类型来自
						// Chan<T> 的 T。否则 `ch.send(Box.Wrap(5))` 里 Box.Wrap
						// 退化成普通函数调用（call void @Box_Wrap）。
						savedSendHint := t.enumInstanceHint
						elemSrc := strings.TrimSuffix(elem, "_tagged")
						if b, _, isGen := enumGenericHintFor(elemSrc); isGen {
							if _, isTmpl := t.genericEnums[t.resolveGenericEnumBase(b)]; isTmpl {
								t.enumInstanceHint = elemSrc
							}
						}
						val := t.retainExprValue(fn, block, expr.Args[0])
						val = t.implicitChanCopy(block, expr.Args[0], val)
						t.enumInstanceHint = savedSendHint
						block.AddInst(&nir.CallInst{Func: "nsoar_chan_send",
							Args:    []nir.Value{handle, val},
							RetType: "void"})
						t.stampLastCall(block)
						return &nir.ConstInt{Val: 0}
					}
				case "recv":
					if len(expr.Args) == 0 {
						t.ensureOptionType(elem)
						bufID := t.builder.NewVR()
						bufVR := &nir.VirtualRegister{ID: bufID}
						block.AddInst(&nir.StackAllocInst{Result: bufVR, Size: 16})
						vrID := t.builder.NewVR()
						vr := &nir.VirtualRegister{ID: vrID}
						block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_chan_recv_into",
							Args:    []nir.Value{handle, bufVR},
							RetType: "i8*"})
						t.stampLastCall(block)
						return vr
					}
				case "close":
					block.AddInst(&nir.CallInst{Func: "nsoar_chan_close",
						Args: []nir.Value{handle}, RetType: "void"})
					return &nir.ConstInt{Val: 0}
				case "clone":
					vrID := t.builder.NewVR()
					vr := &nir.VirtualRegister{ID: vrID}
					block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_chan_clone",
						Args: []nir.Value{handle}, RetType: "i64"})
					// 记录「该通道变量被克隆过」：克隆出的句柄可能被用来发送，
					// 所以这个变量不能再被判为「纯接收」（见 semantic/chan_role.go），
					// 否则会选 `new_recvonly`（sender_refs 从 0 开始），
					// 主线程还在 spawn 时只要有任务跑完就会把计数降到 0 →
					// 通道提前关闭 → 后续任务「向已关闭的通道发送」
					// （实测 spawn_join 20 万任务下约 50% 失败）。
					if id, isID := infix.Left.(*parser.Identifier); isID {
						t.clonedChans[id.Value] = true
					}
					return vr
				}
			}
		}
	}

	// 跨边界修饰符：.move() / .clone() / .share()
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			recvType := t.inferTypeFromExprWithContext(infix.Left)
			switch right.Value {
			case "move":
				val := t.translateExpr(fn, block, infix.Left)
				// 借用视图上的显式 .move()：视图是声明点物化的副本，
				// 跨边界转移必须再复制一份，源变量仍按视图语义保持可用。
				if t.viewNeedsCopyExpr(infix.Left) {
					val = t.emitViewCopyIfNeeded(block, infix.Left, val)
				}
				return val
			case "clone":
				savedCloneCtx := t.inExplicitClone
				t.inExplicitClone = true
				val := t.translateExpr(fn, block, infix.Left)
				t.inExplicitClone = savedCloneCtx
				cloned := t.cloneCrossBoundary(block, recvType, val)
				// 克隆源是**区域继承调用**的返回值（arena 本体）：本体随
				// region 回滚回收，但字段里的静态/堆资源（字符串、克隆出的
				// 容器）不会随回滚释放 → 克隆完成后补 release_desc。
				// 漏掉时每轮泄漏克隆源里的一整套静态对象（递归枚举
				// `inner(d-1).clone()` 实测每轮 +3 个静态对象）。
				t.disposeInheritedCloneSource(block, infix.Left, val)
				return cloned
			case "share":
				val := t.translateExpr(fn, block, infix.Left)
				vrID := t.builder.NewVR()
				vr := &nir.VirtualRegister{ID: vrID}
				block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_shared_new",
					Args:    []nir.Value{val, t.descArg(recvType), &nir.ConstCString{Val: ""}},
					RetType: "i8*"})
				return vr
			}
		}
	}

	// Shared<T>.get()：只读读取标量负载（结构体字段走自动解引用）
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok && right.Value == "get" {
			if recvType := t.inferTypeFromExprWithContext(infix.Left); strings.HasPrefix(recvType, "shared_") {
				elem := strings.TrimPrefix(recvType, "shared_")
				handle := t.translateExpr(fn, block, infix.Left)
				if elem == "string" {
					vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
					block.AddInst(&nir.CallInst{Result: vr, Func: "nsoar_shared_get",
						Args: []nir.Value{handle}, RetType: "i8*"})
					return vr
				}
				// 标量负载：控制块槽为 64 位，按源码类型还原
				raw := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.CallInst{Result: raw, Func: "nsoar_shared_get",
					Args: []nir.Value{handle}, RetType: "i64"})
				if conv := taskResultConv(elem); conv != "" {
					return t.taskResultUnpack(block, raw, conv)
				}
				return raw
			}
		}
	}

	// 一等函数值调用：arr[i](...) / obj.field(...)（元素/字段类型为 fn_...）
	// 闭包对象 ABI 与变量调用一致：传对象 + 显式实参，间接调用。
	if fnType := t.fnValueType(expr.Func); fnType != "" {
		obj := t.translateExpr(fn, block, expr.Func)
		if retPtr != nil && expr == t.pendingMultiCall {
			return t.emitClosureCallSret(fn, block, retPtr, obj, expr.Args)
		}
		return t.emitClosureCall(fn, block, obj, expr.Args, fnReturnType(fnType))
	}

	funcName := ""
	var args []nir.Value

	// 解析函数名
	if id, ok := expr.Func.(*parser.Identifier); ok {
		// 检查是否是函数指针调用（编译时内联）
		if actualFunc, ok := t.funcPtrMapping[id.Value]; ok {
			funcName = actualFunc
		} else if retType, ok := t.funcPtrRetTypes[id.Value]; ok {
			// 闭包/函数指针变量（一等值）：闭包对象 [fnptr, captures...]。
			// ABI：实参 = 对象 + 显式实参（捕获由闭包函数自身从对象加载）
			objID := t.builder.NewVR()
			objVR := &nir.VirtualRegister{ID: objID}
			objType := "i8*"
			if vt, ok := t.varTypes[id.Value]; ok && strings.HasPrefix(vt, "fn_") {
				objType = vt // → codegen i8*
			}
			block.AddInst(&nir.ValRefInst{Result: objVR, Name: t.resolveVarName(id.Value), Typ: objType})

			// 多返回值闭包：sret 缓冲作为隐式首参（与具名函数 ABI 一致）
			multiSret := retPtr != nil && expr == t.pendingMultiCall
			args := []nir.Value{}
			argTypes := []string{}
			if multiSret {
				args = append(args, retPtr)
				argTypes = append(argTypes, "i8*")
			}
			args = append(args, objVR)
			argTypes = append(argTypes, "i8*")
			argVals := make([]nir.Value, 0, len(expr.Args))
			for _, argExpr := range expr.Args {
				av := t.translateExpr(fn, block, argExpr)
				args = append(args, av)
				argVals = append(argVals, av)
				argTypes = append(argTypes, nirCallArgType(t.inferTypeFromExprWithContext(argExpr)))
			}
			callRetType := retType
			if multiSret {
				callRetType = "void"
			}

			// 加载函数指针 (closure[0])
			fnPtrValID := t.builder.NewVR()
			fnPtrVal := &nir.VirtualRegister{ID: fnPtrValID}
			block.AddInst(&nir.ArrGetInst{Result: fnPtrVal, Arr: objVR,
				Index: &nir.ConstInt{Val: 0}, ElemType: "i64", RawArr: true,
				// 闭包槽读：下标是常量且槽数在分配点已知 → 编译期可证。
				BoundsProven: true})
			fnPtrID := t.builder.NewVR()
			fnPtr := &nir.VirtualRegister{ID: fnPtrID}
			block.AddInst(&nir.IntToPtrInst{Result: fnPtr, IntVal: fnPtrVal, Typ: "ptr"})

			// void 调用不能带未使用的结果 VR：DCE 会把它当作无用指令删掉，
			// 导致函数值/闭包根本不执行（多返回值 sret 同理）。
			var retVR *nir.VirtualRegister
			if !multiSret && callRetType != "void" {
				retVR = &nir.VirtualRegister{ID: t.builder.NewVR()}
			}
			block.AddInst(&nir.CallIndirectInst{
				Result:   retVR,
				FnPtr:    fnPtr,
				Args:     args,
				RetType:  callRetType,
				ArgTypes: argTypes,
			})
			t.disposeIndirectCallArgs(block, expr.Args, argVals)
			return retVR
		} else {
			// 简单函数调用: func(args)
			funcName = id.Value
			// 显式类型实参：identity<int>(...)（语义层已归一化为 TypeArgs；
			// 包文件体可能未经语义层，这里再从名称中提取一次）
			if base, typeArgs := parseGenericName(funcName); len(typeArgs) > 0 {
				qualifiedBase := base
				if t.currentPkg != "" {
					qualifiedBase = t.qualifySourceFuncName(base)
				}
				if _, isGeneric := t.genericFuncs[qualifiedBase]; isGeneric {
					funcName = base
					if len(expr.TypeArgs) == 0 {
						expr.TypeArgs = typeArgs
					}
				}
			}
			// 如果在标准库上下文中，自动限定函数名
			// （extern 例外：符号名就是声明名，限定会变成不存在的符号）
			if t.currentPkg != "" && !t.externFuncs[funcName] {
				funcName = t.qualifySourceFuncName(funcName)
			}
		}
	} else if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		// 解析完整的点分隔名称（支持 geometry.Point.new 这种多级调用）
		fullName := resolveInfixName(infix)
		rightName := ""
		if right, ok := infix.Right.(*parser.Identifier); ok {
			rightName = right.Value
		}

		// 接收者是结构体时，同名的容器内置方法（len/get/set/push...）
		// 必须让位给用户方法（例如结构体方法 get 不能编译成 Map.get）。
		recvIsStruct := false
		if rt := t.inferTypeFromExprWithContext(infix.Left); rt != "" {
			if _, ok := t.structFields[strings.TrimPrefix(rt, "shared_")]; ok {
				recvIsStruct = true
			}
		}

		// mem.* 内存原语（文档 01_语法/19_unsafe.md §5）
		if prim, isMem := memNamespaceCallNIR(expr); isMem {
			if v, ok := t.translateMemPrimitive(fn, block, expr, prim); ok {
				return v
			}
		}

		// C char*（FFI 回程类型，文档 20_extern.md §12）：.toString() / .isNull()。
		// cstr 的 NIR 类型名就是 "cstr"（LLVM i8*）。
		if !recvIsStruct && t.inferTypeFromExprWithContext(infix.Left) == "cstr" {
			switch rightName {
			case "isNull":
				if len(expr.Args) == 0 {
					p := t.translateExpr(fn, block, infix.Left)
					vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
					block.AddInst(&nir.ICmpInst{
						Result: vr, Cond: "eq", LHS: p, RHS: &nir.ConstInt{Val: 0}, Typ: "cstr",
					})
					return vr
				}
			case "toString":
				if len(expr.Args) == 0 {
					p := t.translateExpr(fn, block, infix.Left)
					vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
					block.AddInst(&nir.CallInst{
						Result: vr, Func: "nsoar_cstr_to_string",
						Args: []nir.Value{p}, RetType: "string", StringFresh: true,
					})
					t.stampLastCall(block)
					return vr
				}
			}
		}

		// 不透明外部句柄（extern type）：.isNull() → 与 0 比较（句柄是 i8*）。
		if !recvIsStruct && t.externTypeNames[t.inferTypeFromExprWithContext(infix.Left)] {
			if rightName == "isNull" && len(expr.Args) == 0 {
				p := t.translateExpr(fn, block, infix.Left)
				vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.ICmpInst{
					Result: vr, Cond: "eq", LHS: p, RHS: &nir.ConstInt{Val: 0},
					Typ: t.inferTypeFromExprWithContext(infix.Left),
				})
				return vr
			}
		}

		// 裸指针方法（文档 01_语法/19_unsafe.md §4）：isNull/load/store/offset/cast。
		// 语义层已校验这些方法只在 unsafe 块内调用（isNull 除外）。
		if !recvIsStruct {
			recvNIR := t.inferTypeFromExprWithContext(infix.Left)
			if isPtrNIRType(recvNIR) {
				// `cast<T>` 的 `<T>` 可能仍并在方法名里（包体另行解析的 AST）
				methodName, typeArgs := splitCastName(rightName, expr.TypeArgs)
				if methodName == "cast" && len(expr.TypeArgs) == 0 {
					expr.TypeArgs = typeArgs
				}
				if v, ok := t.translatePtrMethod(fn, block, expr, methodName, recvNIR); ok {
					return v
				}
			}
		}

		// 特殊处理内置方法 .len()
		if rightName == "len" && len(expr.Args) == 0 && !recvIsStruct {
			arr := t.translateReadOnlyRoot(fn, block, infix.Left)
			// direct_load ABI：只读数组形参已拆成 (dp, ln)，长度直接读 `__ln`。
			// 必须先于 ArrLenInst —— 后者的 Arr 期望句柄 i64，传数据段指针
			// 会读错内存（实测 generics/57 越界）。
			if id, isIdent := infix.Left.(*parser.Identifier); isIdent {
				if alias, ok := t.directArrAlias[id.Value]; ok {
					vrID := t.builder.NewVR()
					vr := &nir.VirtualRegister{ID: vrID}
					block.AddInst(&nir.ValRefInst{Result: vr, Name: alias[1], Typ: "i64"})
					return vr
				}
			}
			// 检查是数组还是 Map（非标识符 receiver（如 c.tags）用上下文推断）
			leftType := ""
			if leftID, ok := infix.Left.(*parser.Identifier); ok {
				leftType = t.varTypes[leftID.Value]
			}
			if leftType == "" {
				leftType = t.inferTypeFromExprWithContext(infix.Left)
			}
			// Shared<string>：句柄 → 负载指针后再取字符串长度
			if strings.HasPrefix(leftType, "shared_") {
				base := strings.TrimPrefix(leftType, "shared_")
				if base == "string" {
					loaded := &nir.VirtualRegister{ID: t.builder.NewVR()}
					block.AddInst(&nir.CallInst{Result: loaded, Func: "nsoar_shared_get",
						Args: []nir.Value{arr}, RetType: "i8*"})
					arr = loaded
				}
				leftType = base
			}
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			switch {
			case leftType == "string":
				// 字符串长度在 [len] 槽（数组长度在 -16，字符串 rc 在 -16）：
				// 误用 ArrLen 会读到 rc（恒 1）。必须走 StrLen。
				block.AddInst(&nir.StrLenInst{Result: vr, Str: arr})
			case isArrayNIRType(leftType):
				// 数组/切片在前：`[]map[...]` 的字符串里含 "map"，若先判 map
				// 会把 slice-of-map 误当 Map 调 map_len（读到错误布局，D382）。
				block.AddInst(&nir.ArrLenInst{Result: vr, Arr: arr})
			case strings.HasPrefix(leftType, "map"):
				block.AddInst(&nir.MapLenInst{Result: vr, Map: arr})
			default:
				block.AddInst(&nir.ArrLenInst{Result: vr, Arr: arr})
			}
			// 临时接收者的释放（`greet(i).len()` / `[1, 2].len()`）：`.len()`
			// 只借用接收者，结果是不可能别名的标量 → 求值后立即释放临时值。
			// 漏掉会让每个「临时字符串/容器 + .len()」泄漏一个对象
			// （实测 30 万次循环增长 ~14MB）。
			if leftType == "string" && t.isStringFreshExpr(infix.Left) {
				t.emitRelease(block, arr)
			} else if isFreshContainerLitExpr(infix.Left) {
				if typ := t.inferTypeFromExprWithContext(infix.Left); typ != "" {
					if dt := t.tempDisposeDesc(block, arr, typ); !descIsLazy(dt) {
						t.emitDropDesc(block, arr, "", dt)
					}
				}
			} else if call, ok := infix.Left.(*parser.CallExpr); ok &&
				!t.calleeInherited(call) && !t.isMapGetCall(call) {
				// 拥有型**调用结果**作为 `.len()` 接收者（`Split(s, ",").len()`、
				// `x.get().len()`）：结果归调用方，`.len()` 只读 → 求值后释放
				// （继承函数返回的本体在 arena 帧里，不在此列；Map.get 是宿主
				// 值槽的借用视图，也不能释放；字符串走上面的 ARC 分支）。
				// 方法调用同理（语言层函数/方法一律返回拥有型副本）；
				// 此前只认 isPlainOrPkgCall，特化泛型方法返回值永不释放
				// （S8-A 实测 generics/68）。
				if typ := t.inferTypeFromExprWithContext(infix.Left); typ != "" && typ != "string" {
					if dt := t.tempDisposeDesc(block, arr, typ); !descIsLazy(dt) {
						t.emitDropDesc(block, arr, "", dt)
					}
				}
			}
			return vr
		}

		// 特殊处理数组 .cap()（容量；只读，不改变数组）
		if rightName == "cap" && len(expr.Args) == 0 && !recvIsStruct {
			arr := t.translateExpr(fn, block, infix.Left)
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			block.AddInst(&nir.CallInst{
				Func:    "nsoar_array_cap_h",
				Args:    []nir.Value{arr},
				RetType: "i64",
				Result:  vr,
			})
			return vr
		}

		// 特殊处理 Map 方法 .keys()、.values()
		if rightName == "keys" && len(expr.Args) == 0 && !recvIsStruct {
			m := t.translateExpr(fn, block, infix.Left)
			mapKeyT, mapValT := splitMapNIRType(t.inferTypeFromExprWithContext(infix.Left))
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			block.AddInst(&nir.MapKeysInst{Result: vr, Map: m, ValType: mapValT, KeyType: mapKeyT})
			return vr
		}
		if rightName == "values" && len(expr.Args) == 0 && !recvIsStruct {
			mapVal := t.translateExpr(fn, block, infix.Left)
			// 快照语义：值按语义层描述逐个深克隆，结果数组拥有元素
			// （借用视图会让 Map 覆盖/删除后的读取悬垂）
			mk := t.markers.Get(expr.GetID())
			if mk != nil && mk.DropType != nil && mk.DropType.Kind == core.DescArray {
				vrID := t.builder.NewVR()
				vr := &nir.VirtualRegister{ID: vrID}
				// 第 4 参是 Map 节点的值槽宽（机器字），第 5 参是快照数组
				// 的元素宽度（密集布局：[]u32 用 4 字节元素）。
				_, vt := splitMapNIRType(t.inferTypeFromExprWithContext(infix.Left))
				elemDT := mk.DropType.Elem
				if elemDT == nil {
					elemDT = t.nirTypeToDropType(vt)
				}
				valSz := nir.SlotBytes(vt)
				elemSz := nir.ElemBytes(vt)
				if sz, ok := t.valueStructSize(vt); ok {
					// P2b-2b：Map 值/快照数组元素都按内联本体大小。
					valSz = sz
					elemSz = sz
				}
				block.AddInst(&nir.CallInst{
					Result: vr,
					Func:   "nsoar_map_values_desc_h",
					Args: []nir.Value{mapVal, &nir.ConstDesc{Type: elemDT},
						&nir.ConstCString{Val: ""},
						&nir.ConstInt{Val: valSz},
						&nir.ConstInt{Val: elemSz}},
					RetType: "i64",
				})
				return vr
			}
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			_, mapValT := splitMapNIRType(t.inferTypeFromExprWithContext(infix.Left))
			block.AddInst(&nir.MapValuesInst{Result: vr, Map: mapVal, ValType: mapValT})
			return vr
		}

		// 特殊处理数组方法 .push()、.pop()、.remove()
		// 特殊处理数组 .reserve(n)：预分配容量，不改 len（D374）。
		//
		// 语义等价于 Go 的 make([]T, n) / Rust 的 Vec::with_capacity(n)：
		// 已知最终规模时避免逐次扩容的 realloc + 全量复制。没有它，
		// `[]T{}` + N 次 push 的峰值内存比预分配高 1.5–2×
		// （matmul 实测 45.8MB vs Go 29.9MB）。
		//
		// 与 push 一样可能 realloc，结果必须写回接收者原位。
		if rightName == "reserve" && len(expr.Args) == 1 && !recvIsStruct {
			nVal := t.translateExpr(fn, block, expr.Args[0])
			// 元素类型随指令走（D378）：reserve 按真实元素槽宽预留容量。
			reserveElem := ""
			if rt := t.inferTypeFromExprWithContext(infix.Left); isArrayNIRType(rt) {
				reserveElem = arrayElemNIRType(rt)
			}
			switch lv := infix.Left.(type) {
			case *parser.Identifier:
				if _, isLocal := t.varTypes[lv.Value]; !isLocal {
					if gi := t.lookupGlobal(lv.Value); gi != nil {
						arr := t.translateRootForMutation(fn, block, lv)
						vrID := t.builder.NewVR()
						vr := &nir.VirtualRegister{ID: vrID}
						block.AddInst(&nir.ArrReserveInst{Result: vr, Arr: arr, N: nVal, ElemType: reserveElem, RegionID: t.arenaRegionID(true)})
						block.AddInst(&nir.GlobalStoreInst{
							Name: t.globalNIR[gi], Typ: t.globalTypeString(gi), Val: vr})
						return vr
					}
				}
				arr := t.translateExpr(fn, block, lv)
				vrID := t.builder.NewVR()
				vr := &nir.VirtualRegister{ID: vrID}
				// arena 判定读**语义层的 Ownership 终判**——这是编译期唯一
				// 可靠的来源。varRegion 只在「数组字面量初始化」时置位，
				// `val mut a []i64 = []` 不走那条路径；NodeID 也跨不过两份
				// AST，必须按「变量名 + 函数名」查。
				// 判错的后果是给 arena 内存调 realloc（ASan bad-free）。
				arena := t.varRegion[lv.Value]
				if !arena && t.markers != nil {
					if t.markers.IsLocalRegionByName(lv.Value, fn.Name) {
						arena = true
					}
				}
				block.AddInst(&nir.ArrReserveInst{Result: vr, Arr: arr, N: nVal, ElemType: reserveElem, RegionID: t.arenaRegionForVar(lv.Value, arena)})
				block.AddInst(&nir.WriteInst{Name: t.resolveVarName(lv.Value), Val: vr})
				return vr
			}
			// 其他接收者形态（字段/元素）：就地调用，不回写（保守：
			// reserve 失败只是不预分配，语义不变）
			arr := t.translateExpr(fn, block, infix.Left)
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			block.AddInst(&nir.ArrReserveInst{Result: vr, Arr: arr, N: nVal, ElemType: reserveElem})
			return vr
		}

		if rightName == "push" && len(expr.Args) == 1 && !recvIsStruct {
			// push 可能 realloc → 返回的新指针必须写回接收者的原位
			// （obj.field / arr[i] / m[k] 此前丢弃新指针 → 旧缓冲区已 free，
			//   后续字段访问悬垂；2026-10-22 修复）
			var arr nir.Value
			var pushArena bool
			var pushVarName string
			var wbIdent *parser.Identifier
			var wbBase, wbIndex nir.Value
			var wbField, wbFieldType string
			var wbFieldIdx int
			var wbObjType string
			// Map 值的键/值类型在 MapGet 处已经解析过，回写必须复用同一对，
			// 否则会退化成无后缀的 `nsoar_map_set`（运行时不导出该符号，
			// 链接期 undefined symbol）。此前回写分支重新用 `infix.Left`
			// （即 `m[k]`，类型是**值类型** `[]T`）去推 Map 类型 → 必然落空。
			var wbMapKeyType, wbMapValType string
			wbKind := 0 // 0=标识符 1=数组元素 2=Map 值 3=结构体字段 4=其他（不回写） 5=全局变量
			var wbGlobal *semantic.GlobalInfo
			switch lv := infix.Left.(type) {
			case *parser.Identifier:
				if _, isLocal := t.varTypes[lv.Value]; !isLocal {
					wbGlobal = t.lookupGlobal(lv.Value)
				}
				if wbGlobal != nil {
					arr = t.translateRootForMutation(fn, block, lv)
					wbKind = 5
				} else {
					arr = t.translateExpr(fn, block, lv)
					pushArena = t.varRegion[lv.Value]
					pushVarName = lv.Value
					wbIdent = &parser.Identifier{Value: t.resolveVarName(lv.Value)}
				}
			case *parser.IndexExpr:
				base := t.translateExpr(fn, block, lv.Left)
				index := t.translateExpr(fn, block, lv.Index)
				baseType := t.inferTypeFromExprWithContext(lv.Left)
				vrID := t.builder.NewVR()
				vr := &nir.VirtualRegister{ID: vrID}
				if strings.HasPrefix(baseType, "map") {
					keyT, valT := splitMapNIRType(baseType)
					block.AddInst(&nir.MapGetInst{Result: vr, Map: base, Key: index, KeyType: keyT, ValType: valT})
					wbKind = 2
					wbMapKeyType, wbMapValType = keyT, valT
				} else {
					elemType := "i8*"
					if elem := arrayElemNIRType(baseType); elem != "" {
						elemType = elem
					}
					block.AddInst(&nir.ArrGetInst{Result: vr, Arr: base, Index: index, ElemType: elemType})
					wbKind = 1
				}
				arr = vr
				wbBase, wbIndex = base, index
			case *parser.InfixExpr:
				if lv.Operator == "." {
					if lid, ok := lv.Left.(*parser.Identifier); ok && t.loadedPkgNames[lid.Value] {
						if rid, ok := lv.Right.(*parser.Identifier); ok {
							if gi := t.lookupQualifiedGlobal(lid.Value, rid.Value); gi != nil {
								wbGlobal = gi
								wbKind = 5
								arr = t.translateRootForMutation(fn, block, lv)
								break
							}
						}
					}
					obj := t.translateRootForMutation(fn, block, lv.Left)
					objType := t.inferTypeFromExprWithContext(lv.Left)
					wbObjType = objType
					if r, ok := lv.Right.(*parser.Identifier); ok {
						wbField = r.Value
					}
					if fields, ok := t.structFields[objType]; ok {
						wbFieldType = fields[wbField]
					}
					if idxs, ok := t.structFieldIndices[objType]; ok {
						wbFieldIdx = idxs[wbField]
					}
					vrID := t.builder.NewVR()
					vr := &nir.VirtualRegister{ID: vrID}
					block.AddInst(&nir.StructGetInst{Result: vr, Obj: obj, ObjType: objType, Field: wbField,
						FieldType: wbFieldType, FieldIndex: wbFieldIdx,
						FieldOffset: t.structFieldOffset(objType, wbField)})
					arr = vr
					wbBase = obj
					wbKind = 3
				} else {
					arr = t.translateExpr(fn, block, infix.Left)
					wbKind = 4
				}
			default:
				arr = t.translateExpr(fn, block, infix.Left)
				wbKind = 4
			}
			// 结构体字面量 push 进 **arena 数组**：本体也分配进同一 arena。
			//
			// 为什么：数组本体在作用域 arena 里（`nsoar_array_arena`），作用域
			// 结束由 `region.release` 整块回收——此时数组元素的**本体**却来自
			// `nsoar_struct_new`（独立 malloc），于是 `region.release` 回收不到它们，
			// 只能靠 drop 逐个 `free`。基准 `trees`（7000 万节点）实测：
			// drop 占 5.05s / 总 6.79s = 74%（IR 里是
			// `nsoar_release_desc(arr, "a@0", "S3iii")` 逐元素 mem.free）。
			//
			// 元素本体进同一 arena 后，作用域回滚一次性回收，drop 消失。
			// 安全性：arena 数组的槽只能被 arena 数组自己持有（元素是借用视图，
			// 出容器必须深克隆——由 promoteArenaArg / isBorrowedElemExpr 保证），
			// 所以元素本体与数组本体同寿命，不存在「元素比宿主活得久」。
			// 结构体字段若指向堆对象（字符串/容器），drop 仍需跑——
			// 见 injector 的 DropStack 处理（只释放字段，不 free 本体）。
			arenaElem := false
			if pushArena {
				if _, isStructLit := expr.Args[0].(*parser.StructLit); isStructLit {
					arenaElem = true
				}
			}
			var val nir.Value
			promoted := false
			// push 实参位置的泛型枚举上下文推断（D381）：`xs.push(Box.Wrap(1))`
			// 的元素类型来自接收者 `[]Box<i64>`。取元素源码类型作 enumInstanceHint，
			// 否则 `Box.Wrap` / `Box.Empty` 退化成字段访问/普通调用。
			savedPushHint := t.enumInstanceHint
			if recvNIR := t.inferTypeFromExprWithContext(infix.Left); recvNIR != "" {
				if elem := arrayElemNIRType(recvNIR); elem != "" {
					if b, _, isGen := enumGenericHintFor(elem); isGen {
						if _, isTmpl := t.genericEnums[t.resolveGenericEnumBase(b)]; isTmpl {
							t.enumInstanceHint = elem
						}
					}
				}
			}
			// 元素类型/内联判定提前：字面量可以直接在本函数栈上构造，
			// push 把它整块搬进容器（所有权转移），不需要为每个元素在
			// region 里分配一个随后立即废弃的本体。
			pushElemType := ""
			if rt := t.inferTypeFromExprWithContext(infix.Left); isArrayNIRType(rt) {
				pushElemType = arrayElemNIRType(rt)
			}
			_, pushInlineElem := t.valueStructSize(pushElemType)
			if pushInlineElem {
				if sl, ok := expr.Args[0].(*parser.StructLit); ok {
					val = t.translateStructLitStack(fn, block, sl)
				}
			}
			// 实参里的新建枚举本体必须与容器同寿命：arena 数组用数组
			// 声明作用域的 region（0 = 堆数组强制堆分配）。否则本体落进
			// 当前内层作用域 arena，块退出后被回收，容器里的句柄指向
			// 复用内存（循环内 push 后每个元素都读成最后一轮的值）。
			savedFreshEnumRegion := t.freshEnumRegion
			if pushArena {
				t.freshEnumRegion = t.arenaRegionForVar(pushVarName, pushArena)
			} else {
				t.freshEnumRegion = 0
			}
			if val != nil {
				// 栈本体字面量：push 按内联宽度整块复制，所有权转移进数组。
			} else if arenaElem {
				// 字面量直接分配进 arena（翻译前设标志，避免二次分配）
				savedArena := t.pendingArena
				t.pendingArena = true
				val = t.translateExpr(fn, block, expr.Args[0])
				t.pendingArena = savedArena
			} else {
				// 字符串别名入容器：retain（容器持有独立引用，深释放时按引用计数平衡）
				val = t.retainExprValue(fn, block, expr.Args[0])
				// arena 值入容器：编译器自动晋升（深克隆到堆），容器持有独立所有权
				promotedVal, did := t.promoteArenaArg(fn, block, expr.Args[0], val, nir.PromoteStore)
				if did {
					val = promotedVal
					promoted = true
				}
			}
			t.freshEnumRegion = savedFreshEnumRegion
			// 定长数组元素值语义：数组槽持有独立副本
			if !promoted {
				if recvType := t.inferTypeFromExprWithContext(infix.Left); isArrayNIRType(recvType) {
					if _, fixed := fixedArrayNIRLen(arrayElemNIRType(recvType)); fixed &&
						!t.isFreshFixedArrayExpr(expr.Args[0]) {
						val = t.cloneFixedArrayValue(block, val, arrayElemNIRType(recvType))
					}
				}
			}
			//
			// 值类型结构体（字段全为标量）的按值语义：`xs.push(x)` 之后 `x`
			// 仍然可读可写，容器里那份必须与 `x` 互不影响 —— 这和 `arr.push`
			// 的只读实参规则一致（08_array.md §8：实参不转移所有权）。
			//
			// 只标记「堆分配」不够：变量和容器会**共享同一个本体**，两边各自
			// 在作用域结束时释放一次 → 双重释放；其中一方若被提前 free，另一
			// 方读到的是复用后的内存。
			//
			// 实测：`regexp.insertPlus` 里 `val mut sp := Inst{op: Op.Split, ...}`
			// 传给 `insertInstAt`，后者 `p.prog.push(inst)`。`sp` 与 `prog[1]`
			// 原本是同一块堆内存，`insertPlus` 返回时 `sp` 被释放，`prog[1]`
			// 随即读到垃圾（`op=2` 而不是 `op=3`）——`Compile("[0-9]+")` 拿到
			// `[Class, Class, Match]`，NFA 永远不会回到量词分支，匹配退化成
			// 单个字符。
			//
			// move 类型结构体（含 string/容器字段）走的是所有权转移，不克隆。
			{
				recvType := t.inferTypeFromExprWithContext(infix.Left)
				elem := arrayElemNIRType(recvType)
				if _, isStruct := t.structFields[elem]; isArrayNIRType(recvType) && isStruct && !t.isMoveStructNIR(elem) &&
					(t.structDropper == nil || t.structDropper(elem) == "") {
					// 字面量 / 调用结果（含显式 `.clone()`）已是新建对象，所有权
					// 直接转移；再克隆一次只会多出一份**永不释放**的内层副本
					// （实测 `xs.push(q.clone())` → 两次 clone_desc，S7-R4 抓到）。
					//
					// 内联值结构体元素：push 自身做**字段级 ARC 复制**（InlineCopy），
					// 源只需有效，不需要预克隆；预克隆出的是堆本体，拷贝完就泄漏
					// （实测 `xs.push(p)` 100 万次循环 OOM）。只有非内联（堆指针）
					// 元素才需要深克隆——数组析构会 free 元素本体。
					_, inlineElem := t.valueStructSize(elem)
					if !inlineElem && !t.isFreshStructExpr(expr.Args[0]) {
						if dt := t.nirTypeToDropType(elem); !descIsLazy(dt) {
							cloneFunc, cloneRet := "nsoar_clone_desc", "i8*"
							if descIsHandleDesc(dt, t.structHandles) {
								cloneFunc, cloneRet = "nsoar_clone_desc_h", "i64"
							}
							cloneVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
							block.AddInst(&nir.CallInst{
								Result:  cloneVR,
								Func:    cloneFunc,
								Args:    []nir.Value{val, &nir.ConstDesc{Type: dt}, &nir.ConstCString{Val: ""}},
								RetType: cloneRet,
							})
							val = cloneVR
						}
					}
				}
			}
			t.enumInstanceHint = savedPushHint
			// 线性核心：视图作为整体值入容器 → 使用点物化独立副本。
			val = t.emitViewCopyIfNeeded(block, expr.Args[0], val)
			// ArrPushInst 返回新的数组指针（可能因 realloc 而改变）
			pushVRID := t.builder.NewVR()
			pushVR := &nir.VirtualRegister{ID: pushVRID}
			// 元素类型必须随指令走：元素槽宽（8/16 字节）由它静态决定（D378），
			// 缺了它 128 位元素会按一字槽写入 → 高 64 位丢失。
			// pushElemType 已在实参翻译前计算（字面量栈构造路径需要它）。
			// P6：把数组句柄槽地址随 push 交给 codegen，零值数组首次 push 的
			// 新句柄由慢路径直接写回该槽，不再发射独立回写指令。
			var pushCell nir.Value
			switch wbKind {
			case 1:
				cell := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.ElemAddrInst{Result: cell, Base: wbBase, Index: wbIndex, ElemSize: 8})
				pushCell = cell
			case 3:
				cell := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.ElemAddrInst{Result: cell, Base: wbBase,
					Offset: t.structFieldOffset(wbObjType, wbField)})
				pushCell = cell
			case 5:
				cell := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.GlobalAddrInst{Result: cell, Name: t.globalNIR[wbGlobal],
					Typ: t.globalTypeString(wbGlobal)})
				pushCell = cell
			}
			// 内联值结构体元素：只有**栈本体字面量**按字节搬运（源在栈上、
			// 随帧消失，MoveInline=true）。变量/调用结果的 push 是值语义
			// **复制**（08_array §8）——MoveInline=false，codegen 走字段级
			// ARC 复制，源保持所有权。此前对标识符也置 MoveInline，数组与
			// 源共享字段指针，源析构后数组元素悬垂（S8 判为消费后再用）。
			pushMoveInline := pushInlineElem
			if _, isLit := expr.Args[0].(*parser.StructLit); !isLit {
				pushMoveInline = false
			}
			// 调用结果作为内联元素：复制后源临时本体仍需调用方释放。
			if pushInlineElem && !pushMoveInline {
				if call, ok := expr.Args[0].(*parser.CallExpr); ok && !t.calleeInherited(call) {
					if dt := t.heapDropTypeFor(pushElemType); !descIsLazy(dt) {
						t.emitDropDesc(block, val, "", dt)
					}
				}
			}
			// arena 数组的 push 用 bump 扩容路径（realloc 不能用于 arena 内存）。
			// 新存储必须落在数组**声明作用域**的 region：用当前内层 region 时，
			// 内层块退出即回收，外层变量悬垂（循环内 push 后返回读全 0）。
			block.AddInst(&nir.ArrPushInst{Result: pushVR, Arr: arr, Val: val, ElemType: pushElemType, RegionID: t.arenaRegionForVar(pushVarName, pushArena), MoveInline: pushMoveInline, Cell: pushCell})
			// 新指针写回原位置（有 Cell 的形态由 push 慢路径写回）
			switch wbKind {
			case 0:
				// 局部变量保留显式回写：批量追加 pass 依赖它做循环合并，
				// 且非空数组的回写由 eliminateStablePushWritebacks 消除。
				block.AddInst(&nir.WriteInst{Name: wbIdent.Value, Val: pushVR})
			case 1, 3, 5:
				// Cell 已交给 ArrPushInst。
			case 2:
				block.AddInst(&nir.MapSetInst{Map: wbBase, Key: wbIndex, Val: pushVR, KeyType: wbMapKeyType, ValType: wbMapValType})
			}
			return pushVR
		}
		if rightName == "pop" && len(expr.Args) == 0 && !recvIsStruct {
			arr := t.translateRootForMutation(fn, block, infix.Left)
			// 元素类型决定弹出值的 load 宽度；缺省按 i8*（与旧行为一致）
			elemType := t.arrayElemTypeOf(infix.Left)
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			block.AddInst(&nir.ArrPopInst{Result: vr, Arr: arr, ElemType: elemType})
			return vr
		}
		if rightName == "remove" && len(expr.Args) == 1 && !recvIsStruct {
			if rt := t.inferTypeFromExprWithContext(infix.Left); isArrayNIRType(rt) {
				t.checkArrayConstIndex(infix.Left, rt, expr.Args[0])
			}
			arr := t.translateRootForMutation(fn, block, infix.Left)
			idx := t.translateExpr(fn, block, expr.Args[0])
			removeVRID := t.builder.NewVR()
			removeVR := &nir.VirtualRegister{ID: removeVRID}
			block.AddInst(&nir.ArrRemoveInst{Result: removeVR, Arr: arr, Index: idx,
				ElemType: t.arrayElemTypeOf(infix.Left)})
			// 更新原变量
			if leftID, ok := infix.Left.(*parser.Identifier); ok {
				if _, isLocal := t.varTypes[leftID.Value]; !isLocal {
					if gi := t.lookupGlobal(leftID.Value); gi != nil {
						block.AddInst(&nir.GlobalStoreInst{Name: t.globalNIR[gi], Typ: t.globalTypeString(gi), Val: removeVR})
						return removeVR
					}
				}
				block.AddInst(&nir.WriteInst{Name: t.resolveVarName(leftID.Value), Val: removeVR})
			} else if infixLeft, ok := infix.Left.(*parser.InfixExpr); ok && infixLeft.Operator == "." {
				if lid, ok := infixLeft.Left.(*parser.Identifier); ok && t.loadedPkgNames[lid.Value] {
					if rid, ok := infixLeft.Right.(*parser.Identifier); ok {
						if gi := t.lookupQualifiedGlobal(lid.Value, rid.Value); gi != nil {
							block.AddInst(&nir.GlobalStoreInst{Name: t.globalNIR[gi], Typ: t.globalTypeString(gi), Val: removeVR})
						}
					}
				}
			}
			return removeVR
		}

		// 特殊处理 Map 方法 .set()、.get()、.del()、.has()、.len()
		if rightName == "set" && len(expr.Args) == 2 && !recvIsStruct {
			m := t.translateRootForMutation(fn, block, infix.Left)
			// 键：运行时 nsoar_map_set 内部拷贝 → 无需 retain
			key := t.translateExpr(fn, block, expr.Args[0])
			// Map 值类型 128 位时，常量值按目标宽度计算
			// （`m.set("k", maxi64 + 1)` 之前按 i64 回绕）。
			_, recvValT := splitMapNIRType(t.inferTypeFromExprWithContext(infix.Left))
			savedIntHint := t.intExprHint
			if (recvValT == "i128" || recvValT == "u128") && isConstIntExpr(expr.Args[1]) {
				t.intExprHint = recvValT
			}
			t.constExprTyp = ""
			// 值为字符串别名：retain（Map 持有独立引用，深释放时按引用计数平衡）
			val := t.retainExprValue(fn, block, expr.Args[1])
			t.intExprHint = savedIntHint
			t.constExprTyp = ""
			// arena 值入 Map：编译器自动晋升（深克隆到堆）
			promotedVal, promoted := t.promoteArenaArg(fn, block, expr.Args[1], val, nir.PromoteStore)
			if promoted {
				val = promotedVal
			}
			// 定长数组值语义：Map 持有独立副本
			if srcType := t.inferTypeFromExprWithContext(expr.Args[1]); !promoted {
				if _, fixed := fixedArrayNIRLen(srcType); fixed && !t.isFreshFixedArrayExpr(expr.Args[1]) {
					val = t.cloneFixedArrayValue(block, val, srcType)
				}
			}
			// 覆盖已有键时按值描述释放旧值（惰性 'i' 跳过）。
			// 入口按键类型单态化：`_s` 字符串 / `_i` 标量。
			setKeyT, _ := splitMapNIRType(t.inferTypeFromExprWithContext(infix.Left))
			_, setValT := splitMapNIRType(t.inferTypeFromExprWithContext(infix.Left))
			t.emitMapSetDesc(block, m, key, val, setKeyT, setValT, t.isFreshStructExpr(expr.Args[1]))
			t.disposeFreshStringKey(block, expr.Args[0], key)
			return m
		}
		if rightName == "get" && len(expr.Args) == 1 && !recvIsStruct {
			m := t.translateExpr(fn, block, infix.Left)
			key := t.translateExpr(fn, block, expr.Args[0])
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			// 值类型交给 MapGetInst：codegen 按**静态类型**把机器字转成
			// 使用者要的形式（整数 ptrtoint、浮点 bitcast、指针原样）。
			// 之前在翻译器里硬编码 `map[string]` 前缀特判，键类型泛型化后
			// 对 `map[int]int` 失效 → get 结果被当指针参与算术，非法 IR。
			recvType := ""
			if id, ok := infix.Left.(*parser.Identifier); ok {
				recvType = t.varTypes[id.Value]
			}
			if recvType == "" {
				recvType = t.inferTypeFromExprWithContext(infix.Left)
			}
			keyT, valT := splitMapNIRType(recvType)
			block.AddInst(&nir.MapGetInst{Result: vr, Map: m, Key: key, KeyType: keyT, ValType: valT})
			t.disposeFreshStringKey(block, expr.Args[0], key)
			return vr
		}
		if rightName == "del" && len(expr.Args) == 1 && !recvIsStruct {
			m := t.translateRootForMutation(fn, block, infix.Left)
			key := t.translateExpr(fn, block, expr.Args[0])
			delRecv := t.inferTypeFromExprWithContext(infix.Left)
			delKeyT, delValT := splitMapNIRType(delRecv)
			inst := &nir.MapDelInst{Map: m, Key: key, KeyType: delKeyT, ValType: delValT}
			// 被删值需要在删除前按值类型释放（含用户析构 D token）。
			recvType := ""
			if id, ok := infix.Left.(*parser.Identifier); ok {
				recvType = t.varTypes[id.Value]
			}
			if recvType == "" {
				recvType = t.inferTypeFromExprWithContext(infix.Left)
			}
			if strings.HasPrefix(recvType, "map[") {
				if idx := strings.Index(recvType, "]"); idx >= 0 && idx+1 < len(recvType) {
					if dt := t.nirTypeToDropType(recvType[idx+1:]); !descIsLazy(dt) {
						inst.DropType = dt
					}
				}
			}
			block.AddInst(inst)
			t.disposeFreshStringKey(block, expr.Args[0], key)
			return m
		}
		if rightName == "has" && len(expr.Args) == 1 && !recvIsStruct {
			m := t.translateReadOnlyRoot(fn, block, infix.Left)
			key := t.translateExpr(fn, block, expr.Args[0])
			vrID := t.builder.NewVR()
			vr := &nir.VirtualRegister{ID: vrID}
			hasRecv := t.inferTypeFromExprWithContext(infix.Left)
			hasKeyT, hasValT := splitMapNIRType(hasRecv)
			block.AddInst(&nir.MapHasInst{Result: vr, Map: m, Key: key, KeyType: hasKeyT, ValType: hasValT})
			t.disposeFreshStringKey(block, expr.Args[0], key)
			// has 运行时返回 i64(0/1)：归一化为 bool(i1)（if 条件/逻辑运算需要 i1）
			outID := t.builder.NewVR()
			outVR := &nir.VirtualRegister{ID: outID}
			block.AddInst(&nir.ICmpInst{Result: outVR, Cond: "ne", LHS: vr, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
			return outVR
		}
		if rightName == "len" && len(expr.Args) == 0 && !recvIsStruct {
			// 检查是数组还是 Map
			leftType := ""
			if leftID, ok := infix.Left.(*parser.Identifier); ok {
				leftType = t.varTypes[leftID.Value]
			}
			if leftType == "" {
				leftType = t.inferTypeFromExprWithContext(infix.Left)
			}
			if isMapTypeName(leftType) {
				m := t.translateReadOnlyRoot(fn, block, infix.Left)
				vrID := t.builder.NewVR()
				vr := &nir.VirtualRegister{ID: vrID}
				block.AddInst(&nir.MapLenInst{Result: vr, Map: m})
				return vr
			}
		}

		// 解析左侧名称
		leftName := ""
		if leftID, ok := infix.Left.(*parser.Identifier); ok {
			leftName = leftID.Value
		} else if leftInfix, ok := infix.Left.(*parser.InfixExpr); ok && leftInfix.Operator == "." {
			leftName = resolveInfixName(leftInfix)
		}

		// 判断调用类型
		_, isVar := t.varTypes[leftName]
		_, isType := t.typeNames[leftName]

		// 链式接收者（self.count.Add(...) / self.sem.Release() / arr[i].push(...)）：
		// 左侧既不是简单变量也不是类型名 → 用推断出的接收者类型走方法调用路径。
		// 缺这一步时方法名会退化成 self_count_Add 这类无效符号。
		chainRecvType := ""
		if !isVar && !isType {
			if rt := t.inferTypeFromExprWithContext(infix.Left); rt != "" {
				rt = strings.TrimPrefix(rt, "shared_")
				// 带载荷枚举的 NIR 类型是 `Xxx_tagged`，方法按源码枚举名登记
				if en := t.enumNameFromNIRType(rt); en != "" {
					chainRecvType = en
				} else if k := t.resolveStructKey(rt); k != "" {
					// 跨包泛型实例的类型串有两种写法（推断 `Box<lib.Circle>` /
					// 登记 `lib.Box<Circle>`），跨包短名（推断 `Circle` /
					// 登记 `lib.Circle`）同理 → 必须归一，否则链式
					// `b.item.area()` 退化成 `@b_item_area` 未定义符号（D378）。
					chainRecvType = k
				}
			}
		}
		if chainRecvType != "" {
			isVar = true
		}

		if isVar {
			// 方法调用：将接收者作为第一个参数。
			//
			// 全局变量作为接收者时**不能克隆**：`G.method()` 的语义是直接
			// 作用于全局本体（01_val.md §4.5），旧实现走 translateExpr，
			// 对全局结构体深拷贝后调用，方法内的 self 修改全部丢失
			// （实测 `G.inc()` 后 G.n 仍是 1）。translateRootForMutation
			// 对全局根关闭 noCloneGlobal，得到指向全局本体的句柄。
			var receiver nir.Value
			if t.exprHasGlobalRoot(infix.Left) {
				receiver = t.translateRootForMutation(fn, block, infix.Left)
			} else {
				receiver = t.translateExpr(fn, block, infix.Left)
			}
			args = append(args, receiver)
			// 记录「新建字符串接收者」候选；是否释放等返回类型确定后决定
			// （返回 string 可能别名接收者 → 不能在这里释放）。
			if t.isStringFreshExpr(infix.Left) {
				freshStrReceivers = append(freshStrReceivers, receiver)
			}
			// 新建的**拥有型接收者**（枚举/容器/结构体字面量）：方法只借用
			// self，调用返回后由调用方释放这份临时本体（`Shape.Circle(1).area()`、
			// `Point{...}.get()` 每调用一次泄漏一份本体）。
			if t.isFreshEnumValueExpr(infix.Left) || isFreshContainerLitExpr(infix.Left) {
				if typ := t.inferTypeFromExprWithContext(infix.Left); typ != "" {
					if dt := t.tempDisposeDesc(block, receiver, typ); !descIsLazy(dt) {
						freshRecvTemps = append(freshRecvTemps, readonlyTemp{val: receiver, typ: typ, dt: dt})
					}
				}
			} else if call, ok := infix.Left.(*parser.CallExpr); ok &&
				!t.calleeInherited(call) && !t.isMapGetCall(call) {
				// 拥有型**调用结果**作为方法接收者（`Make(9).describe()`、
				// `x.get().len()`）：方法只借用 self，结果归调用方 → 调用后
				// 释放（继承函数结果在 arena 帧里，不在此列；字符串由
				// freshStrReceivers 处理）。
				//
				// 方法调用（非裸函数）同样适用：语言层函数/方法一律返回
				// 拥有型副本（`r> self.value` 会克隆），不存在引用返回；
				// 唯一例外是 Map.get（返回宿主值槽的借用视图），必须排除。
				// 此前只认 isPlainOrPkgCall，特化泛型方法 `Box<i64>.get()`
				// 的返回值永不释放（S8-A 实测 generics/68）。
				if typ := t.inferTypeFromExprWithContext(infix.Left); typ != "" && typ != "string" {
					if dt := t.tempDisposeDesc(block, receiver, typ); !descIsLazy(dt) {
						freshRecvTemps = append(freshRecvTemps, readonlyTemp{val: receiver, typ: typ, dt: dt})
					}
				}
			}
			varType := t.varTypes[leftName]
			// 枚举变量：NIR 类型是 i64/_tagged，方法符号按源码枚举名登记
			if en := t.enumNameOfVar(leftName); en != "" {
				varType = en
			}
			if chainRecvType != "" {
				varType = chainRecvType // 链式接收者：用推断类型，不污染 varTypes
			}
			funcName = varType + "." + rightName
			// 语义层已解析出包限定的方法目标时优先使用：跨包同名结构体
			// （net.Conn / tls.Conn）仅凭裸类型名无法区分。
			// 泛型接收者（`Box<i64>`）仍走下面的特化路径。
			if t.useResolvedFunc(expr.ResolvedFunc, varType) {
				funcName = expr.ResolvedFunc
				if resolved := t.resolveQualifiedFunc(funcName); resolved != "" {
					funcName = resolved
				}
			}

			// 检查是否是泛型类型的方法调用
			baseName, typeArgs := parseGenericName(varType)
			if len(typeArgs) > 0 {
				// 特化泛型结构体
				t.specializeStruct(baseName, typeArgs)
				// 在全部泛型 impl 块中查找并特化方法
				t.specializeGenericImplMethod(baseName, typeArgs, rightName)
				// 更新函数名为特化后的名称
				specializedName := baseName + "_" + t.genericInstanceSuffix(typeArgs)
				funcName = specializedName + "." + rightName
			}

			// 如果简单名称不存在，尝试包限定名称
			if t.module.GetFunction(funcName) == nil {
				// 本包方法在定义时带包前缀（pkg.Type.method）；接收者类型是
				// 本包结构体时先试本包限定名（主程序命名空间为 "main"）。
				if q := t.methodPkg() + "." + funcName; t.module.GetFunction(q) != nil {
					funcName = q
				}
			}
			if t.module.GetFunction(funcName) == nil {
				// 遍历已加载的包，查找匹配的函数
				for importPath := range t.loadedPkgs {
					// 从 importPath 提取包名（最后一段）
					pkgName := importPath
					if idx := strings.LastIndex(importPath, "/"); idx >= 0 {
						pkgName = importPath[idx+1:]
					}
					candidate := pkgName + "." + funcName
					if t.module.GetFunction(candidate) != nil {
						funcName = candidate
						break
					}
				}
			}
		} else if isType {
			// 静态方法调用：Point.new()；包内结构体常写短名 → 解析包限定注册名。
			// 泛型类型：`lib.Box<int>.New` / `Pair<int,string>.new` → 特化后按 NIR 后缀命名。
			//
			// **类型别名**：`type Color nested.Color` 后写 `pk.Color.RGB(...)`：
			// 方法实际登记在**目标类型**上（`nested.Color.RGB`，typeNames 里
			// `pk.Color → nested.Color` 有映射）。直接拿 `pk.Color.RGB` 查
			// 函数会落空 → 返回类型退化成 void（`alloca void` 非法 IR）。
			// 先把别名归一到目标类型再拼方法名。
			staticType := leftName
			if mapped, ok := t.typeNames[leftName]; ok && mapped != "" && mapped != leftName {
				staticType = mapped
			}
			if baseName, typeArgs := parseGenericName(staticType); len(typeArgs) > 0 {
				baseName = t.resolveGenericBase(baseName)
				t.specializeStruct(baseName, typeArgs)
				t.specializeGenericImplMethod(baseName, typeArgs, rightName)
				funcName = baseName + "_" + t.genericInstanceSuffix(typeArgs) + "." + rightName
			} else {
				funcName = t.resolveQualifiedFunc(staticType + "." + rightName)
			}
		} else {
			// 检查是否是泛型类型的静态方法调用
			baseName, typeArgs := parseGenericName(leftName)
			if len(typeArgs) > 0 {
				baseName = t.resolveGenericBase(baseName)
				// 特化泛型结构体
				t.specializeStruct(baseName, typeArgs)
				// 在全部泛型 impl 块中查找并特化方法
				t.specializeGenericImplMethod(baseName, typeArgs, rightName)
				// 构建特化函数名
				specializedName := baseName + "_" + t.genericInstanceSuffix(typeArgs)
				funcName = specializedName + "." + rightName
			} else {
				// 包限定调用：geometry.Point.new() 或 fmt.Println()
				funcName = t.resolveQualifiedFunc(fullName)
			}
		}
	}

	// 翻译参数
	// 先检查目标函数是否有函数指针参数
	var targetFn *nir.Function
	if fn := t.module.GetFunction(funcName); fn != nil {
		targetFn = fn
	}

	// 函数指针实参分类：
	//   static = 具名函数 → 编译期内联（不传值，被调方直接调用该函数）
	//   object = 闭包值/内联闭包 → 传闭包对象，被调方走间接调用 ABI
	fnArgStatic := make(map[int]bool)
	fnArgObject := make(map[int]bool)
	if targetFn != nil {
		for i, p := range targetFn.Params {
			if !strings.HasPrefix(p.Type, "fn_") || i >= len(expr.Args) {
				continue
			}
			static := false
			if id, ok := expr.Args[i].(*parser.Identifier); ok {
				if t.module.GetFunction(id.Value) != nil {
					_, isClosureVar := t.closureFuncs[id.Value]
					_, isFnVar := t.funcPtrRetTypes[id.Value]
					static = !isClosureVar && !isFnVar
				}
			}
			if static {
				fnArgStatic[i] = true
			} else {
				fnArgObject[i] = true
			}
		}
	}

	// 收集调用后需要释放的临时字符串参数（新引用在调用消费后释放）
	var freshStringArgs []nir.Value
	// 收集调用后需要释放的只读实参临时字面量（调用方是它们唯一的所有者）
	var freshReadonlyTemps []readonlyTemp
	// 闭包字面量（新建引用计数对象）：借给 fn 形参后由调用方释放本次引用
	var freshClosureArgs []nir.Value
	// 泛型函数调用的形参源码类型（D381）：泛型特化发生在本循环之后
	// （见下方 isGeneric 分支），此刻 targetFn 还是 nil、fnParamSrcTypes 查不到。
	// 为让实参位置的泛型枚举构造（`show<T>(Box.Wrap(x))`）能拿到形参源码类型
	// `Box<i64>`，这里提前推断类型实参并替换形参类型，供下方 hint 逻辑使用。
	var genericParamSrcTypes []string
	if targetFn == nil {
		gd := t.genericFuncs[funcName]
		if gd == nil {
			if mapped := t.mapPackageAlias(funcName); mapped != funcName {
				gd = t.genericFuncs[mapped]
			}
		}
		if gd != nil {
			var typeArgs []string
			if len(expr.TypeArgs) > 0 && len(expr.TypeArgs) == len(gd.TypeParams) {
				typeArgs = make([]string, len(expr.TypeArgs))
				for i, a := range expr.TypeArgs {
					typeArgs[i] = t.nirTypeOfSource(t.genericSourceArg(a))
				}
			} else {
				typeArgs = t.inferTypeArgs(gd, expr)
			}
			tpMap := make(map[string]string, len(gd.TypeParams))
			for i, tp := range gd.TypeParams {
				if tp.Name != nil && i < len(typeArgs) {
					tpMap[tp.Name.Value] = t.sourceTypeName(typeArgs[i])
				}
			}
			genericParamSrcTypes = make([]string, len(gd.Params))
			for i, p := range gd.Params {
				if p.Type != nil {
					genericParamSrcTypes[i] = substituteTypeParams(p.Type.Value, tpMap)
				}
			}
		}
	}
	// 形参下标偏移：方法调用时接收者已作为第 0 个实参放进 args，
	// 而 expr.Args[i] 对应的是 targetFn.Params[i+1]。少了这个偏移，
	// `rs[0].bump(10)` 会拿 self 的形参类型去校验 10、拿 self 的只读/mut
	// 效果去处理第 1 个实参——实测把 i64 实参按 i64* 传，直接段错误。
	paramOffset := 0
	// direct_load ABI 预特化：实参循环要用**特化后**的形参表判断哪些形参
	// 被拆分成 (dp,len)。而泛型特化原本发生在实参循环之后 → 查不到表。
	// 这里提前特化一次（specializeFunction 幂等，后续重复调用命中缓存）。
	if gd, isGen := t.genericFuncs[funcName]; isGen {
		var ta []string
		if len(expr.TypeArgs) > 0 && len(expr.TypeArgs) == len(gd.TypeParams) {
			ta = make([]string, len(expr.TypeArgs))
			for i, a := range expr.TypeArgs {
				ta[i] = t.nirTypeOfSource(t.genericSourceArg(a))
			}
		} else {
			ta = t.inferTypeArgs(gd, expr)
		}
		if len(ta) > 0 {
			preName := t.specializeFunction(gd, ta)
			if preName != "" {
				funcName = preName
			}
		}
	}
	// 形参效果表的查询键：效果按**源码名**登记（semantic.paramEffects 的键
	// 是 fnAsts 名），而预特化后 funcName 已变成 `sumAll_i64` 这类特化名 →
	// 直接查表必然落空，所有泛型实参被保守当成拥有型（实测 `sumAll(a)` 对
	// 只读的定长数组实参多克隆一份，临时泄漏）。映射回源码名与被调方
	// translateFunction 的 roEffectName 推导完全一致（两侧必须同一判据，
	// 否则调用方按拥有型传、被调方按 direct_load ABI 收，ABI 不符）。
	effectName := funcName
	if src := t.fnSourceNames[effectName]; src != "" {
		effectName = src
	}
	if len(args) > 0 {
		paramOffset = 1
	}
	for i, arg := range expr.Args {
		pi := i + paramOffset
		// 具名函数参数：编译期内联，不传递实参
		if fnArgStatic[i] {
			continue
		}
		// 实参位置的泛型枚举上下文推断（D381）：`f(Box.Wrap(Box.Wrap(42)))`
		// 里外层 `Box.Wrap` 需要知道形参源码类型 `Box<Box<i64>>` 才能推出
		// 内层实例。fnParamSrcTypes 按源码形参顺序（不含 self），故用实参下标 i。
		savedArgEnumHint := t.enumInstanceHint
		savedArrayHint := t.arrayElemHint
		savedMapValueHint := t.mapValueHint
		savedMapKeyHint := t.mapKeyHint
		savedIntHint := t.intExprHint
		t.constExprTyp = ""
		if targetFn != nil {
			if sts := t.fnParamSrcTypes[targetFn.Name]; i < len(sts) {
				if st := sts[i]; st != "" {
					if b, _, ok := enumGenericHintFor(st); ok {
						if _, isTemplate := t.genericEnums[b]; isTemplate {
							t.enumInstanceHint = st
						}
					}
				}
			}
			// 容器字面量实参按形参提供元素/键值类型提示（B）：此前
			// `take([41, 2])`（形参 []i8）里字面量按首元素推断成 []i64，
			// 被调方按 []i8 读取时不匹配（第二元素读到 0）。
			//
			// 必须用**源码形参类型**：direct_load ABI 已把 `[]i8` 拆成
			// `(dp i8*, ln i64)` 两个物理参数，targetFn.Params[i] 不再是
			// 容器类型。
			srcType := ""
			if sts := t.fnParamSrcTypes[targetFn.Name]; i < len(sts) {
				srcType = sts[i]
			}
			if srcType != "" {
				pt := t.nirTypeOfSource(srcType)
				if (pt == "i128" || pt == "u128") && isConstIntExpr(arg) {
					t.intExprHint = pt
				}
				if _, isArr := arg.(*parser.ArrayLit); isArr && isArrayNIRType(pt) {
					t.arrayElemHint = t.nirTypeOfSource(arrayElemNIRType(pt))
				}
				if _, isMap := arg.(*parser.MapLit); isMap && strings.HasPrefix(pt, "map[") {
					if k, v := splitMapNIRType(pt); k != "" && v != "" {
						t.mapKeyHint = k
						t.mapValueHint = t.nirTypeOfSource(v)
					}
				}
			}
		} else if i < len(genericParamSrcTypes) {
			// 泛型函数：用已替换类型参数的形参源码类型作 hint（D381）
			if st := genericParamSrcTypes[i]; st != "" {
				if b, _, ok := enumGenericHintFor(st); ok {
					if _, isTemplate := t.genericEnums[b]; isTemplate {
						t.enumInstanceHint = st
					}
				}
			}
		}
		// 只读实参位置上的新建拥有型字面量：被调方只读、不接管所有权，
		// 调用返回后由**调用方**显式释放（见本循环末尾收集的
		// freshReadonlyTemps）。分配按常规路径（heap/static），不用
		// pendingArena——arena 数组的 drop 是 no-op（由 region 回滚），
		// 元素里的字符串会因此无人释放。
		//
		// 拥有型实参不能这么做——被调方可能把值存进容器，帧回收后即悬垂。
		outerArena := t.pendingArena
		argReadOnly := t.isReadOnlyParam != nil && t.isReadOnlyParam(effectName, pi)
		argMut := t.isMutParam != nil && t.isMutParam(effectName, pi)
		var argVal nir.Value
		// 只读实参位置上的结构体字面量：本体放**栈**（值语义，调用期间有效）。
		// 被调方只读 → 不会保存指针；调用返回后仅需释放字段（release_desc）。
		// 走堆/静态路径会让值结构体每次调用泄漏一份本体（实测
		// `sum(P{x,y})` 循环线性增长），而静态本体又无法用统一的 drop 释放
		// （内联值结构体的描述是 inline，drop 生成 noop）。
		argStacked := false
		// 实参翻译所在的块（consumeMergeBlock 可能切换到合流块；字面量的
		// 分配指令仍在翻译时的块里，构建临时值描述必须扫这个块）。
		argBlock := block
		if argMut && t.exprHasGlobalRoot(arg) {
			// mut 实参下一步取的是**槽地址**（global_addr），按值读出来的
			// 克隆是死代码 → 临时泄漏。按「变更根」读取，直接用全局本体。
			argVal = t.translateRootForMutation(fn, block, arg)
		} else if cb := t.externCallbackParams[funcName]; cb != nil && cb[i] {
			// C 回调实参（文档 20_extern.md §14）：具名顶层函数取**代码地址**
			// （PtrToIntInst/FuncRef）作为裸函数指针传，不走闭包对象 ABI。
			// 要求是不捕获的具名函数（语义层已校验）；这里只看标识符。
			cbName := ""
			if id, isID := arg.(*parser.Identifier); isID {
				cbName = id.Value
			} else if nm, ok := dottedFunctionName(arg); ok {
				cbName = nm
			}
			sym := t.resolveFuncCodeSymbol(cbName)
			if sym != "" {
				vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.PtrToIntInst{
					Result: vr, Ptr: &nir.FunctionRef{Name: sym}, Typ: "i64",
				})
				argVal = vr
			} else {
				argVal = t.translateExpr(fn, block, arg)
			}
		} else {
			if argReadOnly {
				if sl, ok := arg.(*parser.StructLit); ok {
					// 仅纯值结构体走栈本体：区域所有者结构体（含容器字段）
					// 的值是 i64 句柄，栈 alloca 会交出指针 → ABI 不符。
					// 带用户析构的结构体也不栈分配（临时值仍需调用用户 drop，
					// 走堆 + desc 析构才能配对）。
					ln := t.structLitLookupName(sl)
					hasDropper := t.structDropper != nil && t.structDropper(ln) != ""
					if !t.isHandleType(ln) && !hasDropper {
						if v := t.translateStructLitStack(fn, block, sl); v != nil {
							argVal = v
							argStacked = true
						}
					}
				}
			}
			if !argStacked {
				argVal = t.translateExpr(fn, block, arg)
			}
		}
		// 实参原始值（值结构体的调用后清理按它来；后面的「按值复制」块会
		// 把 argVal 换成栈副本）。
		origArgVal := argVal
		// 新建枚举值的判定必须在**形参 hint 仍生效**时做：泛型枚举
		// `Box.Wrap(...)` 需要 enumInstanceHint 归一化成实例名才能命中
		// `enumPayloadSlots`（hint 恢复后再判会得到模板名 → 漏判 → 临时值
		// 无归宿，S8-A 实测 combo/26/27 泄漏标签本体）。
		argFreshEnum := t.isFreshEnumValueExpr(arg)
		t.enumInstanceHint = savedArgEnumHint
		t.arrayElemHint = savedArrayHint
		t.mapValueHint = savedMapValueHint
		t.mapKeyHint = savedMapKeyHint
		t.intExprHint = savedIntHint
		block = t.consumeMergeBlock(block)
		// 数值实参按形参声明类型做拓宽/收窄（规范：整数字面量与拓宽路径可隐式转换）。
		// 语义层已校验兼容性；这里负责让 LLVM 调用签名与实参位宽一致。
		if targetFn != nil && pi < len(targetFn.Params) &&
			!strings.HasPrefix(targetFn.Params[pi].Type, "fn_") {
			srcT := t.inferTypeFromExprWithContext(arg)
			// 常量已按 128 位形参类型强制计算：值就是形参类型，跳过二次转换。
			if forced := t.constExprTyp; forced != "" {
				if forced == targetFn.Params[pi].Type {
					srcT = forced
				}
				t.constExprTyp = ""
			}
			argVal = t.coerceNumeric(block, argVal, srcT, targetFn.Params[pi].Type)
		}
		// arena 值（继承函数返回 / Ownership=OwnInCalleeRegion 变量）交给
		// 可变参数：所有权转移给被调方，被调方收尾会深释放。arena 本体归
		// 调用方帧回收，必须晋升为独立堆副本；只读参数是借用，调用方仍持有
		// 帧，无需晋升。
		//
		// `mut` 参数（D309）虽然也是「借用」（调用方保所有权），但被调方会
		// push/扩容——而 arena 数组的 push 必须走 bump 路径，被调方看不到
		// 调用方的 arena 标记（参数不是局部变量，varRegion 查不到）→ 会走
		// realloc，对 arena 内存 realloc 直接堆损坏（实测 0xC0000374）。
		// 所以 mut 参数遇到 arena 值也必须晋升成堆副本。
		readonlyArg := t.isReadOnlyParam != nil && t.isReadOnlyParam(effectName, pi)
		mutArg := t.isMutParam != nil && t.isMutParam(effectName, pi)
		// 线性核心：视图传入消费型/未知实参位置 → 使用点物化副本。
		argCopied := false
		if !readonlyArg {
			prev := argVal
			argVal = t.emitViewCopyIfNeeded(block, arg, argVal)
			if argVal != prev {
				argCopied = true
			}
		}
		// mut 实参不在这里晋升：下一步会换成「实参槽地址」（见下方
		// mutateAddressOfPlace），晋升出的值随即被丢弃——实测 NIR 里每个
		// `mut` 结构体/数组实参都发射一次 clone_desc，结果无人使用（S7-R4
		// 判为临时泄漏；全局 mut 实参、`val a := f(); reg.register(a)` 都命中）。
		// 借用语义下被调方通过地址读写，值不按值逃逸，本就不需要副本；
		// Identifier 形式需要确实晋升的由下方 promoteArenaArgForMut 负责。
		//
		// promotedArg：promoteArenaArg 已为字段视图（`b.items`）物化过独立
		// 副本时，下方「字段链传入变更函数 → 深拷」会再克隆一次，两次克隆的
		// 第一份直接变死值（S7-R4 实测 double clone）。
		promotedArg := false
		if !readonlyArg && !mutArg && !argCopied {
			// srcVal 保留晋升前的 arena 源（释放字段用它，不能用克隆后的值）。
			srcVal := argVal
			if promoted, did := t.promoteArenaArg(fn, block, arg, argVal, nir.PromoteCallArg); did {
				if promoted != argVal {
					promotedArg = true
				}
				argVal = promoted
				// 拥有型实参位置上的**区域继承变量**（`val root := make(...)`
				// 传给消费型形参）：promoteArenaArg 已把它深克隆到堆交给
				// 被调方（克隆的字段由被调方释放），但**源 arena 节点的字段
				// 资源**（字符串/容器）不会随 arena 帧回滚释放 —— 而变量此刻
				// 已被语义层标成 moved，注入器不再在作用域结束补 `structrel`。
				// → 每轮泄漏一整套字段（实测递归 `consume(root)` 2000 轮漏
				// 255872B = 3 个 concat + 1 个 intToStr）。
				//
				// 在克隆之后立刻只释放**字段**（`nsoar_release_desc`：不 free
				// 本体，本体由 arena 回滚回收），与 `.clone()` 分支的
				// disposeInheritedCloneSource 同一思路。
				if promotedArg {
					if id, isID := arg.(*parser.Identifier); isID {
						if d, ok := t.arenaDescs[id.Value]; ok && d.Type != nil && !descIsLazy(d.Type) && !d.Type.Inline {
							t.emitReleaseDesc(block, srcVal, "", d.Type)
						}
					}
				}
			}
		}
		// mut 参数（D309）按引用传递：调用点必须交出**实参自身的槽地址**。
		//
		// 实参形态不止「裸变量」：结构体字段（`bump(w.s, 1)`）、数组元素
		// （`bump(xs[0], 1)`）、全局变量（`bump(G, 1)`）同样是可写位置。
		// 此前这些形态都退化成「传值」，被调方把值当指针写 → 段错误
		// （字段/元素）或非法 IR `* %G`（全局）。这里统一走 t.mutArgAddressOf。
		// 身份单元伴生实参（`mut []T` 形参专用，见 nir.Param.CellFor）：
		// 在原句柄槽实参之后追加一个 i8*。递归快路径直传本函数自己的
		// cell 参数（零解析）；其余形态在调用点解析一次。
		var cellArg nir.Value
		argIsAddr := false
		if mutArg {
			if id, ok := arg.(*parser.Identifier); ok {
				slot := t.resolveVarName(id.Value)
				// 局部 arena 数组传给 mut 参数：**不再晋升为堆副本**。
				//
				// 原先必须晋升的理由是「被调方看不到调用方的 arena 标记，会对
				// arena 内存 realloc」。现在被调方的 mut 数组形参自身已标记为
				// arena 来源（translator_fn.go），push 走 nsoar_array_push_arena
				// 的 bump 路径，不会 realloc —— 晋升的前提已消失。
				//
				// 保留晋升的代价是灾难性的：`trees` 的 build 每层递归都把整个
				// 数组深克隆一遍，O(n²)（实测 depth=14 从 <10ms 劣化到 44s）。
				// 去掉后整棵树留在调用方的 arena 帧里，作用域回滚一次性回收。
				//
				// 仅当**数组实参真的在 arena 里**时走这条路；结构体/Map 的
				// arena 值仍按原逻辑晋升（它们没有 push 路径，被调方会按堆
				// 描述 free 本体）。
				// mut 形参是**借用**：只有当被调方真的把该形参存出（进容器/字段/
				// 返回/整体别名）时才需要把 arena 实参晋升成独立副本；纯粹在
				// 函数内原地读写的（如 soar.Frame(mut app App, ...)）不克隆。
				// 否则循环里每帧深拷贝整个 App（含 Canvas 像素 614KB）→ 每帧
				// 泄漏 614KB（编译器缺陷，2000 帧 1.2GB）。
				mustPromote := true
				if t.isMutParamEscape != nil {
					mustPromote = t.isMutParamEscape(effectName, pi)
				}
				if mustPromote {
					if promoted, did := t.promoteArenaArgForMut(block, arg, argVal); did {
						block.AddInst(&nir.WriteInst{Name: slot, Val: promoted})
					}
				}
			}
			if addr, ok := t.mutateAddressOfPlace(fn, block, arg); ok {
				argVal = addr
				argIsAddr = true
			}
			if t.cellEnabledFor(funcName, i) {
				cellArg = t.emitMutCellArg(block, arg, argVal, argIsAddr,
					t.arrayElemTypeOf(arg))
			}
		}
		// 借用视图数组（keys()/视图切片）传入变更函数：深克隆为自有副本。
		// 被调方会就地修改/覆盖释放——视图元素归源所有，直接传入会释放他人所有权；
		// 只读被调方仅读取，无需克隆（语义层此时也不 move，视图保持原状）
		//
		// mut 参数已在上一步换成「实参槽地址」，后续所有「传值前克隆」都
		// 不再适用（克隆出的是值，被调方按引用写回会落到临时副本上）。
		if !mutArg && !argCopied && !promotedArg {
			if id, ok := arg.(*parser.Identifier); ok && t.borrowedElemArr[id.Value] {
				readonly := t.isReadOnlyParam != nil && t.isReadOnlyParam(effectName, i)
				if !readonly {
					if vt, ok := t.varTypes[id.Value]; ok && isArrayNIRType(vt) {
						cloneVRID := t.builder.NewVR()
						cloneVR := &nir.VirtualRegister{ID: cloneVRID}
						// MAL 句柄编码：数组克隆走 _h 版返回句柄 i64。
						block.AddInst(&nir.CallInst{Result: cloneVR, Func: "nsoar_clone_desc_h",
							Args: []nir.Value{argVal, t.descArg(vt), &nir.ConstCString{Val: ""}}, RetType: "i64"})
						argVal = cloneVR
					}
				}
			}
		}
		// （数组字面量/调用结果已由调用方独占，可直接转移）。
		// argCopied：跨边界视图复制（emitViewCopyIfNeeded）已经物化过独立
		// 副本，这里再克隆一份只会多出一个无人释放的临时值（S7-R4 实测
		// `sumAll(a)` 定长数组实参被连续克隆两次）。
		if !mutArg && !argCopied && !promotedArg {
			if argType := t.inferTypeFromExprWithContext(arg); argType != "" {
				if _, fixed := fixedArrayNIRLen(argType); fixed {
					readonly := t.isReadOnlyParam != nil && t.isReadOnlyParam(effectName, i)
					if !readonly && !t.isFreshFixedArrayExpr(arg) {
						argVal = t.cloneFixedArrayValue(block, argVal, argType)
					}
				}
			}
		}
		// 结构体字段容器作为实参传给「会修改参数」的被调方：字段是借用视图，
		// 所有权仍在宿主（调用方结构体）手里。直接传入会让被调方释放/替换
		// 宿主仍在使用的存储（push 扩容后尤其明显）→ 自动深拷贝为自有副本，
		// 与 keys()/切片视图传参的克隆规则一致。只读参数仅读取，无需克隆。
		// 只有真正的字段链（`obj.field`）才是借用视图；裸标识符是变量本身，
		// 语义层已按可变参数把所有权 move 给被调方，不能再克隆（克隆会让
		// 源值无人释放，与「修改参数按移动处理」的规范相反）。
		//
		// mut 参数例外：上一步已交出宿主字段的**地址**，被调方的修改直接
		// 落在宿主上（这才是借用的语义），不能克隆成副本。
		//
		// 新建枚举值（`Ev.Tag` / `Ev.Variant(...)`）形如 `X.Y`，会被
		// structFieldChain 误认成字段链；它的左值是**类型名**不是宿主变量，
		// 本体刚由 struct.new 构造，不存在借用视图 → 绝不能克隆。
		if !mutArg && !argCopied && !promotedArg && !argFreshEnum {
			if _, path, isField := structFieldChain(arg); isField && len(path) > 0 {
				readonly := t.isReadOnlyParam != nil && t.isReadOnlyParam(effectName, i)
				argType := t.inferTypeFromExprWithContext(arg)
				if !readonly && t.isFieldValueHeapType(argType) {
					// 纯值结构体字段（如 Color/Font，内联、无堆内容、无用户 drop）：
					// 按值复制到栈槽即可（与下方 Identifier 分支同规则）。走堆克隆
					// 会生成一个没有 drop 的堆副本 → **每次调用泄漏一本体**（实测
					// `cv.FillRoundRect(..., th.field)` 每帧泄漏 ~100B）。
					copied := false
					if _, isStruct := t.structFields[argType]; isStruct && !t.isMoveStructNIR(argType) {
						if t.structDropper == nil || t.structDropper(argType) == "" {
							if cv := t.emitValueStructCopy(block, argVal, argType); cv != nil {
								argVal = cv
								copied = true
							}
						}
					}
					if !copied {
						if dt := t.cloneTypeFor(argType); !descIsLazy(dt) {
							argVal = t.emitArenaClone(block, argVal, arenaDesc{Type: dt})
						}
					}
				}
			}
		}
		// **值类型结构体传参：按值复制**。
		//
		// 规范（05_内存管理 §2.1 / §2.4）：值类型结构体（字段全为标量）的
		// 赋值/传参/返回都是**复制**——被调方拿到独立副本，调用方源变量照常
		// 可用，互不影响。这与「移动类型传参 = 所有权转移」是两条完全不同的
		// 路径，不能都走「传指针」。
		//
		// 为什么必须在这里克隆：Nsoar 的结构体本体恒在堆上、变量槽存指针。
		// 若传参只拷指针，被调方与调用方共享同一本体。被调方按「拥有」释放
		// 它（declareMutParam 生成 drop），调用方作用域结束时再释放一次 →
		// 双重释放；若调用方先结束，被调方读到的就是复用内存。
		//
		// 移动类型结构体**不克隆**（其所有权本就转移给被调方，克隆会造成
		// 源值无人释放）。只读参数也不克隆——它只是借用，调用方仍持有。
		if !mutArg && !argCopied && !promotedArg {
			if _, ok := arg.(*parser.Identifier); ok {
				argType := t.inferTypeFromExprWithContext(arg)
				if _, isStruct := t.structFields[argType]; isStruct && !t.isMoveStructNIR(argType) {
					if dropper := t.structDropper(argType); dropper == "" {
						readonly := t.isReadOnlyParam != nil && t.isReadOnlyParam(effectName, i)
						if !readonly {
							// 纯值结构体：按值复制到栈槽（InlineCopy，ARC 感知），
							// 不用深克隆（堆副本没有 drop → 每次传参泄漏一本体）。
							if copied := t.emitValueStructCopy(block, argVal, argType); copied != nil {
								argVal = copied
							} else if dt := t.cloneTypeFor(argType); !descIsLazy(dt) {
								argVal = t.emitArenaClone(block, argVal, arenaDesc{Type: dt})
							}
						}
					}
				}
			}
		}
		// 纯值结构体在**非只读**形参位置：语言层按 move 处理（struct/32：
		// 被调方修改参数后源不可再用），但翻译层交给被调方的是**按值副本**
		// （栈槽 InlineCopy），被调方从不释放值结构体参数 → 源本体若堆分配
		// 就没有人释放。调用返回后由调用方释放这份堆本体：
		//   - 变量实参：语义层已 move（IsMoved）且本体堆分配（OwnOnHeap）；
		//   - 字面量实参：临时堆本体（调用后即死）。
		if !mutArg && !readonlyArg && !argCopied && !promotedArg {
			argType := t.inferTypeFromExprWithContext(arg)
			sk := t.resolveStructKey(argType)
			if sk == "" {
				sk = argType
			}
			if _, isStruct := t.structFields[sk]; isStruct && !t.isMoveStructNIR(sk) &&
				t.structDropper(sk) == "" {
				var dispose nir.Value
				switch ex := arg.(type) {
				case *parser.Identifier:
					// 变量源：只在该变量「堆本体 + 已 move」时由调用点收尾
					// （声明处已记录；未 move 的源仍由作用域 drop 释放）。
					if _, ok := t.heapMovedValueStructs[t.curFnName+"@"+t.resolveVarName(ex.Value)]; ok {
						dispose = origArgVal
					}
				case *parser.StructLit:
					if !argStacked {
						dispose = origArgVal
					}
				}
				if dispose != nil {
					if dt := t.heapDropTypeFor(sk); !descIsLazy(dt) {
						freshReadonlyTemps = append(freshReadonlyTemps,
							readonlyTemp{val: dispose, typ: sk, dt: dt})
					}
				}
			}
		}
		// 只读实参位置上的**新建拥有型字面量**（数组/Map/结构体字面量、
		// 带载荷枚举构造）：被调方只读、不接管所有权，调用返回后必须由
		// 调用方释放——否则每次调用泄漏一份本体/字段（实测
		// `sum(P{x,y})`、`first([x])`、`size(Node.Empty)` 循环均线性增长）。
		// 已克隆（argCopied）或已晋升（promotedArg）的值归宿主，不在此列；
		// 外层 pendingArena（返回字面量等）分配在 region 中的值随作用域回收。
		if argReadOnly && !mutArg && !argCopied && !promotedArg {
			if argStacked {
				// 栈本体：调用返回后只需释放字段（本体随帧消失）。
				if typ := t.inferTypeFromExprWithContext(arg); typ != "" {
					freshReadonlyTemps = append(freshReadonlyTemps,
						readonlyTemp{val: argVal, typ: typ, release: true})
				}
			} else if !outerArena && (isFreshContainerLitExpr(arg) || argFreshEnum ||
				isExplicitCloneExpr(arg)) {
				if typ := t.inferTypeFromExprWithContext(arg); typ != "" {
					if dt := t.tempDisposeDesc(argBlock, argVal, typ); !descIsLazy(dt) {
						freshReadonlyTemps = append(freshReadonlyTemps,
							readonlyTemp{val: argVal, typ: typ, dt: dt})
					}
				}
			} else if !outerArena {
				// 拥有型**调用结果**（非继承函数返回）与内建 Option 临时值：
				// 被调方只借用，调用返回后同样由调用方释放。继承函数返回的
				// 本体在 arena 帧里（region 回收），不能单独释放。方法调用
				// 排除在外（可能返回字段借用视图）。
				typ := t.inferTypeFromExprWithContext(arg)
				if typ != "" {
					record := false
					releaseOnly := false
					switch ex := arg.(type) {
					case *parser.CallExpr:
						// 字符串由 freshStringArgs 统一释放（这里再释放会双重释放）。
						record = typ != "string" && t.isPlainOrPkgCall(ex) && !t.calleeInherited(ex)
						// **区域继承调用的返回**（本体在调用方 arena 帧、随 region
						// 回滚）：本体不能单独释放，但元素里的**堆内容**（ARC 字符串
						// / 子容器）不随回滚消失 → 必须 release_desc 只释放字段。
						// 漏掉时，把返回当内联临时实参传走（`frame(mk(i))` /
						// `Frame(app, m.view())`）每轮泄漏全部元素字符串（实测
						// 4 万轮漏 4 万块）；写成 `val v := mk(i)` 时由 marker 的
						// dropStack/release_desc 释放，所以只有内联临时实参这种
						// 形态才漏。方法调用同样适用（`m.view()` 返回 View<M>
						// 字面量 → IsFuncInherited 为真）——region 继承已保证本体
						// 不是字段借用视图，只释放字段不会碰到别人的内存。
						if !record && typ != "string" && t.calleeInherited(ex) {
							if dt := t.tempDisposeDesc(argBlock, argVal, typ); !descIsLazy(dt) {
								releaseOnly = true
							}
						}
					case *parser.InfixExpr:
						record = t.isFreshStructExpr(ex) && strings.HasPrefix(typ, "Option_")
					}
					if record {
						if dt := t.tempDisposeDesc(argBlock, argVal, typ); !descIsLazy(dt) {
							freshReadonlyTemps = append(freshReadonlyTemps,
								readonlyTemp{val: argVal, typ: typ, dt: dt})
						}
					} else if releaseOnly {
						if dt := t.tempDisposeDesc(argBlock, argVal, typ); !descIsLazy(dt) {
							freshReadonlyTemps = append(freshReadonlyTemps,
								readonlyTemp{val: argVal, typ: typ, dt: dt, release: true})
						}
					}
				}
			}
		}
		// 只读实参位置上的内建 Option 临时值：Option 本体由运行时对象池
		// 分配（`nsoar_option_alloc`），被调方只借用 → 调用返回后归还池块，
		// 否则每次 `show(Option.None)` 泄漏一个池块（esc/109 实测）。
		// 拥有型形参由被调方按 desc 释放（PooledFree），不在此列。
		if argReadOnly && !mutArg && !argCopied && !promotedArg && isFreshOptionExpr(arg) {
			freshOptionArgs = append(freshOptionArgs, argVal)
		}
		// 闭包字面量实参：`nsoar_closure_new` 新建的引用计数对象。fn 形参
		// 恒为借用（paramTypeOwnsToken 对 fn_ 返回 false），被调方不接管
		// 所有权 → 调用返回后由调用方释放本次新建的引用。漏掉会让每次
		// 高阶调用泄漏一个闭包对象（实测 30 万次循环 OOM/段错误）。
		if _, isClosureLit := arg.(*parser.ClosureExpr); isClosureLit {
			freshClosureArgs = append(freshClosureArgs, argVal)
		}
		// direct_load ABI（MAL §3.7.4）：被调方的只读数组形参已拆成
		// `(dp i8*, ln i64)` 两个物理参数。
		//
		// 两种情形：
		//   a) 实参是**句柄**（普通数组变量/调用结果）→ 这里解析一次；
		//   b) 实参已是**数据段指针**（本函数自己的只读数组形参，经
		//      directArrAlias 改写后 argVal 就是 `__dp`）→ 直接传，
		//      长度取对应的 `__ln`，零解析。
		//
		// 情形 b 是递归的关键：`total(nodes, ...)` 在 `total` 内部调用时，
		// nodes 已是 `nodes__dp` —— 整条递归链只解析一次。
		expanded := false
		// 泛型特化场景：实参在 `specializeFunction` 之前处理，此时
		// `funcName` 还是源码名（`pick`），而已注册的键是特化名
		// （`pick__LB__RB_i64`，分隔符 `__`）。只认 `__` 边界，
		// 避免把 `pick` 误配到另一个同前缀函数。
		da := t.directArrByFunc[funcName]
		if da == nil {
			prefix := funcName + "__"
			for k, v := range t.directArrByFunc {
				if strings.HasPrefix(k, prefix) {
					da = v
					break
				}
			}
		}
		if da != nil {
			if _, ok := da[i]; ok {
				// 情形 b：实参本身已是本函数的拆包数组形参（当前别名表里有它）。
				// **必须用实参名查别名表**：被调方形参名与本函数形参名可以不同
				// （`copyIdx(args)` 的形参是 xs、实参是 args）。此前按被调方形参名
				// 查并额外要求两个名字相同，只有递归自调用（形参名与实参名相同）
				// 才碰巧成立；其余情况退化成情形 a，把已是数据指针的 `args__dp`
				// 当句柄 `arr.deref` → 零页读（实测 c14）。
				if id, isIdent := arg.(*parser.Identifier); isIdent {
					if alias, isAlias := t.directArrAlias[id.Value]; isAlias {
						lnVR := t.builder.NewVR()
						block.AddInst(&nir.ValRefInst{
							Result: &nir.VirtualRegister{ID: lnVR},
							Name:   alias[1],
							Typ:    "i64",
						})
						args = append(args, argVal, &nir.VirtualRegister{ID: lnVR})
						expanded = true
					}
				}
				if !expanded {
					// 情形 a：解析一次句柄，再取长度
					dp := t.builder.NewVR()
					ln := t.builder.NewVR()
					block.AddInst(&nir.ArrDerefInst{
						Result: &nir.VirtualRegister{ID: dp},
						Arr:    argVal,
					})
					lenVR := &nir.VirtualRegister{ID: ln}
					block.AddInst(&nir.ArrLenInst{Result: lenVR, Arr: argVal})
					args = append(args, &nir.VirtualRegister{ID: dp}, lenVR)
					expanded = true
				}
			}
		}
		// extern fn 的 []u8 密集字节缓冲形参（文档 20_extern.md §13）：
		// C 侧是 uint8_t*，调用点把数组句柄解析成数据段指针（ArrDerefInst）。
		if bp := t.externBytesParams[funcName]; bp != nil && bp[i] && !expanded {
			dp := t.builder.NewVR()
			block.AddInst(&nir.ArrDerefInst{
				Result: &nir.VirtualRegister{ID: dp},
				Arr:    argVal,
			})
			args = append(args, &nir.VirtualRegister{ID: dp})
			expanded = true
		}
		if !expanded {
			args = append(args, argVal)
		}
		if cellArg != nil {
			args = append(args, cellArg)
		}
		// MAL FFI（19_unsafe.md §8）：extern 调用的 string 实参自动降维为
		// C 可见的 char*。Nsoar 的 string 在 LLVM 里就是数据段指针
		// （[rc][len][bytes...]\0，bytes 段本身 NUL 终止），与 char* 同构，
		// 因此无需任何转换指令——这正是「编译器自动 pin」在实现上的形态：
		// 用户传 string，C 侧拿到有效 char*，返回后照常使用。
		// （见下方 argTypes 推断：string 实参对 extern 函数按 i8* 传。）
		// 记录临时字符串参数（字面量/拼接/调用产生的新引用）。
		// 字面量不记录：静态字面量 rc=-1，release 恒为 no-op，只是白付
		// 一次调用（strings 基准每次迭代都会命中这条）。
		if _, isLit := arg.(*parser.StringLit); !isLit &&
			t.inferTypeFromExprWithContext(arg) == "string" && t.isFreshStringExpr(arg) {
			freshStringArgs = append(freshStringArgs, argVal)
		} else if _, isLit := arg.(*parser.StringLit); !isLit {
			// 方法返回字符串按 ARC ABI 归调用方所有（被调方返回别名时已在
			// return 前 retain）：只读实参位置上的临时串调用后必须释放。
			// 借用型内建方法由 stringCallArgOwned 排除（string.toString
			// 恒等返回 self、map.get 返回 Map 内部字符串视图）。
			if c, ok := arg.(*parser.CallExpr); ok && t.stringCallArgOwned(c) {
				freshStringArgs = append(freshStringArgs, argVal)
			}
		}
	}

	// 检查是否是泛型函数调用。别名导入的泛型函数（g.Make）需先归一化为规范
	// 包名（lib.Make）才能命中 genericFuncs（泛型函数按规范名登记，不进入 module）。
	// 包限定 + 显式类型实参 `lib.Make<i64>(...)`：funcName 带 `<...>`，
	// 剥掉后查泛型定义并把实参并入 expr.TypeArgs（D380）。
	if bi := strings.IndexByte(funcName, '<'); bi >= 0 {
		base := funcName[:bi]
		if _, ok := t.genericFuncs[base]; ok {
			if len(expr.TypeArgs) == 0 {
				if _, args := parseGenericName(funcName); len(args) > 0 {
					expr.TypeArgs = args
				}
			}
			funcName = base
		}
	}
	genericDef, isGeneric := t.genericFuncs[funcName]
	if !isGeneric {
		if mapped := t.mapPackageAlias(funcName); mapped != funcName {
			if d, ok := t.genericFuncs[mapped]; ok {
				genericDef, isGeneric = d, true
				funcName = mapped
			}
		}
	}
	if isGeneric {
		var typeArgs []string
		if len(expr.TypeArgs) > 0 && len(expr.TypeArgs) == len(genericDef.TypeParams) {
			// 显式指定优先（规范 §4.1）；统一为 NIR 类型名（与推断路径一致）
			typeArgs = make([]string, len(expr.TypeArgs))
			for i, a := range expr.TypeArgs {
				typeArgs[i] = t.nirTypeOfSource(t.genericSourceArg(a))
			}
		} else {
			typeArgs = t.inferTypeArgs(genericDef, expr)
		}
		// 创建特化版本（必须在推断返回类型之前）
		specializedName := t.specializeFunction(genericDef, typeArgs)
		funcName = specializedName
	}

	// 检查是否是高阶函数调用（有函数指针参数）。
	// 泛型特化函数的函数体会因函数指针参数而延迟翻译（见 translateFunction），
	// 此时 module 里还没有定义，需用 delayedFuncDefs 里的声明继续判定。
	if hoTarget := t.module.GetFunction(funcName); hoTarget != nil || t.delayedFuncDefs[funcName] != nil {
		// 检查是否有函数指针参数
		hasFuncPtr := false
		if hoTarget != nil {
			for _, p := range hoTarget.Params {
				if strings.HasPrefix(p.Type, "fn_") {
					hasFuncPtr = true
					break
				}
			}
		} else if def := t.delayedFuncDefs[funcName]; def != nil {
			for _, p := range def.Params {
				if p.Type != nil && strings.HasPrefix(p.Type.Value, "fn_") {
					hasFuncPtr = true
					break
				}
			}
		}

		if hasFuncPtr {
			// 方法的形参表里第一个是隐式 `self`，而实参表里没有它：所有
			// 「形参下标 ↔ 实参下标」的换算都必须减去这个偏移，否则方法带
			// fn 形参时 `_dyn` 特化不会被创建 → 调用点指向一个只有声明的
			// 符号 → 链接期 undefined symbol（D306）。
			argOffset := 0
			if hoTarget != nil {
				argOffset = len(hoTarget.Params) - len(expr.Args)
			} else if d := t.delayedFuncDefs[funcName]; d != nil {
				argOffset = len(d.Params) - len(expr.Args)
			}
			if argOffset < 0 {
				argOffset = 0
			}
			// 泛型特化：调用点此前按泛型基名取签名，可能拿不到函数指针实参
			// 的分类（module 里没有定义）；这里按特化签名重新分类。
			if len(fnArgStatic) == 0 && len(fnArgObject) == 0 {
				var paramTypes []string
				if hoTarget != nil {
					for _, p := range hoTarget.Params {
						paramTypes = append(paramTypes, p.Type)
					}
				} else {
					for _, p := range t.delayedFuncDefs[funcName].Params {
						if p.Type != nil {
							paramTypes = append(paramTypes, p.Type.Value)
						}
					}
				}
				for i, typ := range paramTypes {
					ai := i - argOffset
					if !strings.HasPrefix(typ, "fn_") || ai < 0 || ai >= len(expr.Args) {
						continue
					}
					static := false
					if id, ok := expr.Args[ai].(*parser.Identifier); ok {
						if t.module.GetFunction(id.Value) != nil {
							_, isClosureVar := t.closureFuncs[id.Value]
							_, isFnVar := t.funcPtrRetTypes[id.Value]
							static = !isClosureVar && !isFnVar
						}
					}
					if static {
						fnArgStatic[ai] = true
					} else {
						fnArgObject[ai] = true
					}
				}
			}
			// 记录函数指针映射
			if hoTarget != nil {
				t.recordFuncPtrMapping(hoTarget, expr)
			}

			// 为每次不同的函数指针参数创建特化版本：
			// 具名函数参与命名（静态内联）；闭包对象统一后缀 _dyn
			specializedName := funcName
			for i := range expr.Args {
				if fnArgStatic[i] {
					if id, ok := expr.Args[i].(*parser.Identifier); ok {
						specializedName += "_" + id.Value
					}
				} else if fnArgObject[i] {
					specializedName += "_dyn"
				}
			}

			// 如果特化版本不存在，创建它
			if t.module.GetFunction(specializedName) == nil && specializedName != funcName {
				// _dyn 特化体复制自 funcName 的函数体：语义 marker 也按
				// funcName（特化名）记录，按键映射回来源函数名。
				t.module.SetMarkerFuncName(specializedName, funcName)
				// 形参效果表按源码名登记：_dyn/具名特化名必须映射回源码名，
				// 否则 isReadOnlyParam 落空 → 只读形参被误判为拥有型（S8-A L4）。
				if _, ok := t.fnSourceNames[specializedName]; !ok {
					srcEffect := funcName
					if s := t.fnSourceNames[funcName]; s != "" {
						srcEffect = s
					}
					t.fnSourceNames[specializedName] = srcEffect
				}
				// 复制函数定义并翻译
				if originalStmt, ok := t.delayedFuncDefs[funcName]; ok {
					// AST 形参表**不含**接收者（self 在 stmt.Receiver 里），
					// 与 NIR 形参表的口径不同，偏移要单独算。
					astOffset := len(originalStmt.Params) - len(expr.Args)
					if astOffset < 0 {
						astOffset = 0
					}
					// 创建特化副本
					specializedStmt := *originalStmt
					specializedStmt.Name = &parser.Identifier{Value: specializedName}
					// 仅移除「具名函数内联」的参数；闭包对象参数保留（运行时传对象）
					var newParams []parser.Param
					for i, p := range specializedStmt.Params {
						ai := i - astOffset
						if p.Type != nil && strings.HasPrefix(p.Type.Value, "fn_") &&
							ai >= 0 && fnArgStatic[ai] {
							continue
						}
						newParams = append(newParams, p)
					}
					specializedStmt.Params = newParams
					// 对象参数不得残留旧的静态映射（同一 impl 的不同调用点）
					for ai := range fnArgObject {
						pi := ai + astOffset
						if pi < len(originalStmt.Params) && originalStmt.Params[pi].Name != nil {
							delete(t.funcPtrMapping, originalStmt.Params[pi].Name.Value)
						}
					}
					// 标记闭包对象参数：不延迟翻译，参数走运行时间接调用
					if len(fnArgObject) > 0 {
						m := make(map[string]bool)
						for ai := range fnArgObject {
							pi := ai + astOffset
							if pi < len(originalStmt.Params) && originalStmt.Params[pi].Name != nil {
								m[originalStmt.Params[pi].Name.Value] = true
							}
						}
						t.objectFnParams[specializedName] = m
					}
					// 注册特化函数
					t.registerFunction(&specializedStmt)
					// 翻译特化函数体
					t.translateFunction(&specializedStmt)
				}
			}
			funcName = specializedName
		}
	}

	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}

	// 推断返回类型（特化后函数已注册，可以正确推断）
	retType := t.inferCallReturnType(expr)

	// SADA 判定源 3：继承函数调用的返回值本体落在调用方 arena 帧
	// （Ownership=OwnInCalleeRegion）→ 当前作用域含 arena 分量，必须发射 push/pop 隔离
	if t.fnIsInherited(funcName) {
		t.markTopScopeArena()
	}

	// 多返回值函数：隐式首参 __retptr；无解包上下文（语句/丢弃）时分配临时缓冲
	multiTarget := t.module.GetFunction(funcName)
	if multiTarget != nil && len(multiTarget.MultiRetTypes) > 0 {
		if retPtr == nil {
			tmp := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.StackAllocInst{Result: tmp, Size: t.multiRetBufferSize(multiTarget.MultiRetTypes)})
			retPtr = tmp
		}
		args = append([]nir.Value{retPtr}, args...)
		// 多返回值 + !E：调用返回 i16 错误索引，成功值已写入 retPtr；
		// 无错误组时函数返回 void，调用结果不可用。
		if multiTarget.ErrorType != "" {
			retType = "i16"
		} else {
			vr = nil
			retType = "void"
		}
	}

	call := &nir.CallInst{
		Result:  vr,
		Func:    funcName,
		Args:    args,
		RetType: retType,
		// S8 字符串 ARC 契约：与绑定点使用**同一个**新鲜度判定，避免
		// 验证器把借用返回（如 net.Conn.Read）当成拥有型令牌。
		StringFresh: t.isStringFreshExpr(expr),
	}
	// S8-A：把被调方的形参所有权契约抄到调用点（物理实参口径）。
	// 验证器据此判断哪些实参是转移、哪些是借用——不靠标记、不靠调用方
	// 自己再推一遍效果表。
	call.ArgOwned = t.ownedArgsFor(call.Func, len(args))
	block.AddInst(call)
	t.stampLastCall(block)

	// 释放调用消费的临时字符串参数（调用已同步返回，可以安全释放）
	for _, freshArg := range freshStringArgs {
		t.emitRelease(block, freshArg)
	}
	// 释放只读实参位置上的临时字面量本体/字段（被调方从未持有它们）。
	// 放在调用之后：被调方读取期间必须存活；同步返回后即可回收。
	for _, tmp := range freshReadonlyTemps {
		if tmp.release {
			// 只释放字段（本体在栈上/arena 帧里，不能 free）。
			if tmp.dt != nil {
				t.emitReleaseDesc(block, tmp.val, "", tmp.dt)
			} else {
				t.emitReleaseDesc(block, tmp.val, "", t.cloneTypeFor(tmp.typ))
			}
			continue
		}
		t.emitDropDesc(block, tmp.val, "", tmp.dt)
	}
	// 闭包字面量实参：被调方按借用接收（存储时会自行 retain），调用返回后
	// 释放调用方这次新建的引用。
	for _, c := range freshClosureArgs {
		t.emitClosureRelease(block, c)
	}
	// 只读实参位置上的内建 Option 临时值：调用后归还对象池块。
	for _, o := range freshOptionArgs {
		block.AddInst(&nir.CallInst{Func: "nsoar_option_free",
			Args: []nir.Value{o}, RetType: "void"})
	}
	// 新建拥有型接收者（枚举/容器/结构体字面量）：方法只借用 self，
	// 调用返回后释放临时本体。
	for _, tmp := range freshRecvTemps {
		t.emitDropDesc(block, tmp.val, "", tmp.dt)
	}
	// 新建字符串接收者（`greet(i).len()`）：返回非 string 时释放该临时引用。
	if retType != "string" {
		for _, r := range freshStrReceivers {
			t.emitRelease(block, r)
		}
	}

	return vr
}

// dropTypeOfTemp 按临时值**实际分配指令**的类型构建析构描述。
//
// 不能用表达式推断的类型：容器字面量的键/元素类型受形参 hint 定型——
// `takeMap({1+1: 7+8})` 的形参是 map[i8]i8，运行时按整数键建表，而表达式
// 推断会得到 map[string]... → 描述里的键种类变成字符串 → 析构按字符串
// 释放整数键槽（实测段错误）。分配指令是唯一权威来源。
func (t *Translator) dropTypeOfTemp(block *nir.BasicBlock, val nir.Value, fallback string) *core.DropType {
	vr, ok := val.(*nir.VirtualRegister)
	if ok && vr != nil {
		for i := len(block.Instrs) - 1; i >= 0; i-- {
			switch x := block.Instrs[i].(type) {
			case *nir.MapNewInst:
				if x.Result == vr {
					return t.nirDropTypeIn("map["+x.KeyType+"]"+x.ValType, true, nil)
				}
			case *nir.ArrNewInst:
				if x.Result == vr {
					return t.nirDropTypeIn("[]"+x.ElemType, true, nil)
				}
			case *nir.StructNewInst:
				if x.Result == vr {
					return t.nirDropTypeIn(x.Name, true, nil)
				}
			}
		}
	}
	return t.cloneTypeFor(fallback)
}

// readonlyTemp 只读实参位置上的新建拥有型字面量（调用方唯一所有者）。
type readonlyTemp struct {
	val nir.Value
	typ string         // 源码类型名（release 路径的 cloneTypeFor 输入）
	dt  *core.DropType // 堆形态的析构描述（按实际分配指令构建）
	// release=true 表示本体在栈上（translateStructLitStack）：调用后只
	// 释放字段，不能 free 本体。
	release bool
}

// ownedArgsFor 从被调方签名抄「实参所有权契约」（S8-A `CallInst.ArgOwned`）。
//
// 所有**调用点**（含编译器合成的用户 clone/drop 调用）都必须走这里，
// 否则 `callSinks` 里 `len(ArgOwned) == len(Args)` 的守卫会让实参所有权
// 循环整段跳过（fail-open）→ S8 的 L6 交叉核对会报「契约缺失」。
//
// 返回 nil = 被调方不可解析（内部原语/预编译）或形态不对齐（sret/变参）：
// 此时 L6 不做核对（无法对齐）。
func (t *Translator) ownedArgsFor(funcName string, nargs int) []bool {
	fn := t.module.GetFunction(funcName)
	if fn == nil || len(fn.Params) != nargs || nargs == 0 {
		return nil
	}
	owned := make([]bool, nargs)
	for j := range owned {
		owned[j] = fn.Params[j].Owned
	}
	return owned
}

// cellEnabledFor 被调方的第 i 个源码形参是否带「身份单元伴生参数」。
//
// 与 directArrByFunc 的查找同构：先按特化后函数名精确查，查不到再按
// `名字__` 前缀找特化实例（实参循环早于 specializaFunction 的遗留路径）。
func (t *Translator) cellEnabledFor(funcName string, i int) bool {
	if t.cellByFunc != nil {
		if ca := t.cellByFunc[funcName]; ca != nil {
			_, ok := ca[i]
			return ok
		}
		prefix := funcName + "__"
		for k, v := range t.cellByFunc {
			if strings.HasPrefix(k, prefix) {
				_, ok := v[i]
				return ok
			}
		}
	}
	// **跨包回退**：`cellByFunc` 只在**被调方翻译时**（translateFunction）登记，
	// 而 `loadPackage` 是「注册签名 → 翻译包体」两步，主程序翻译可能先于
	// 被调方包体的翻译执行 → 此时表里还没有该函数 → 调用点漏发 `__cell`
	// 实参，而被调方签名多一个 i8* 形参 → ABI 不匹配 → 段错误（实测
	// `lib.Fill(mut props []string)` 被 `lib.ParseCss` 内部调用、再被另一个
	// 包的 wrapper 间接调用时崩溃）。
	//
	// 回退查 module 里**已注册的签名**：`mut []T` 形参后面紧跟它的伴生参数
	// （`Param.CellFor == 形参名`）。签名在注册阶段就定了，与函数体翻译无关。
	if fn := t.module.GetFunction(funcName); fn != nil {
		idx := i + selfParamCount(fn) // 源码形参 i → 物理形参下标
		if idx >= 0 && idx+1 < len(fn.Params) &&
			fn.Params[idx+1].CellFor == fn.Params[idx].Name {
			return true
		}
	}
	return false
}

// selfParamCount 该函数签名前面是否有接收者形参（0 或 1）。
func selfParamCount(fn *nir.Function) int {
	if fn == nil || len(fn.Params) == 0 {
		return 0
	}
	if fn.Params[0].Name == "self" {
		return 1
	}
	return 0
}

// emitMutCellArg 为 `mut []T` 形参生成身份单元实参（MAL §3.2 + §3.7.4）。
//
// 两种形态：
//   - **递归快路径**：实参就是本函数的同名 `mut` 数组形参 → 直传它的
//     `__cell` 参数。整条递归链只在最外层解析一次，与只读数组的
//     `(dp, len)` ABI 完全同构。
//   - **普通路径**：从调用方槽地址解析一次。零值数组（句柄 0）在此
//     **物化**成空数组并写回槽，保证被调方拿到的单元在整个调用期内
//     非空且恒定 —— 扩容只改写单元内容、不改单元地址（§3.2）。
//
// elemType 只用来算元素步长（物化空数组时用）。
func (t *Translator) emitMutCellArg(block *nir.BasicBlock, arg parser.Expr,
	addrOrVal nir.Value, isAddr bool, elemType string) nir.Value {
	if id, ok := arg.(*parser.Identifier); ok {
		slot := t.resolveVarName(id.Value)
		if cellName, ok2 := t.cellAlias[slot]; ok2 {
			vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.ValRefInst{Result: vr, Name: cellName, Typ: "i8*"})
			return vr
		}
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	if isAddr {
		elemSz := nir.ElemBytes(elemType)
		if sz, ok := t.valueStructSize(elemType); ok {
			elemSz = sz
		}
		block.AddInst(&nir.CallInst{
			Result:  vr,
			Func:    "nsoar_array_cell_of_slot",
			Args:    []nir.Value{addrOrVal, &nir.ConstInt{Val: elemSz}},
			RetType: "i8*",
		})
		return vr
	}
	// 没有稳定存储位置（语义层已保证 mut 实参是可写左值，理论不可达）：
	// 退回纯解析，不物化。
	block.AddInst(&nir.CallInst{
		Result:  vr,
		Func:    "nsoar_array_cell_h",
		Args:    []nir.Value{addrOrVal},
		RetType: "i8*",
	})
	return vr
}

// mutateAddressOfPlace 取「可写位置」的存储地址，供 mut 参数按引用传递（D309）。
//
// 支持三种位置：
//   - 裸变量：交给调用方的 ValAddrInst 路径（局部槽 / mut 形参槽 / 全局符号）；
//   - `obj.field`（含嵌套链）：基对象指针 + 字段字节偏移；
//   - `arr[i]`：数组本体 + 下标 × 槽宽。
//
// 返回 false 表示该表达式没有稳定存储位置（字面量、函数调用结果、Map 元素等）；
// 调用方据此保持原有「传值」行为——语义层已保证 mut 实参必须是可写左值，
// 走到这里的非左值只可能是错误恢复路径。
//
// 关键点：字段/元素地址必须来自**宿主本体**，而不是先把字段读出来再取址。
// `bump(w.s, 1)` 的语义是「把 w.s 这个槽借出去」，被调方的写入要落回 w 里。
func (t *Translator) mutateAddressOfPlace(fn *nir.Function, block *nir.BasicBlock,
	arg parser.Expr) (nir.Value, bool) {

	switch a := arg.(type) {
	case *parser.Identifier:
		slot := t.resolveVarName(a.Value)
		// 局部变量（含 mut 形参槽）：变量名就是 alloca 槽。
		if _, isLocal := t.varTypes[slot]; isLocal {
			vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.ValAddrInst{Result: vr, Name: slot, AsMutArg: true})
			return vr, true
		}
		// 全局变量：模块级符号本身就是地址（没有 alloca 槽，ValAddrInst
		// 会退化成空指针 → 非法 IR `* %G`）。
		if gi := t.lookupGlobal(slot); gi != nil {
			name := t.globalNIR[gi]
			if name == "" {
				name = slot
			}
			vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.GlobalAddrInst{Result: vr, Name: name, Typ: t.nirTypeOfCore(gi.Type)})
			return vr, true
		}
		// 既不是局部也不是全局：无法取址（函数名等），保持传值。
		return nil, false

	case *parser.InfixExpr:
		if a.Operator != "." {
			return nil, false
		}
		fieldName, ok := a.Right.(*parser.Identifier)
		if !ok {
			return nil, false
		}
		// 包限定全局变量：`pkg.Var`（结构体字段取址必须排除这种情况，
		// 否则会把包名当结构体实例去找字段下标）。
		if lid, isID := a.Left.(*parser.Identifier); isID {
			if _, isLocal := t.varTypes[lid.Value]; !isLocal && t.loadedPkgNames[lid.Value] {
				if gi := t.lookupQualifiedGlobal(lid.Value, fieldName.Value); gi != nil {
					name := t.globalNIR[gi]
					if name == "" {
						name = lid.Value + "_" + fieldName.Value
					}
					vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
					block.AddInst(&nir.GlobalAddrInst{Result: vr, Name: name, Typ: t.nirTypeOfCore(gi.Type)})
					return vr, true
				}
			}
		}
		// 基对象本体指针（结构体是一段字段槽；取本体而非字段值）
		base := t.translateRootForMutation(fn, block, a.Left)
		objType := strings.TrimPrefix(t.inferTypeFromExprWithContext(a.Left), "shared_")
		_, known := t.structFieldIndices[objType][fieldName.Value]
		if !known {
			// 未知结构体（跨包/泛型未展开）：退回传值，避免发出错误偏移。
			return nil, false
		}
		fieldType := t.structFields[objType][fieldName.Value]
		_, inlineBody := t.valueStructSize(fieldType)
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ElemAddrInst{
			Result: vr, Base: base,
			Offset:     t.structFieldOffset(objType, fieldName.Value),
			AsMutArg:   true,
			InlineBody: inlineBody,
		})
		return vr, true

	case *parser.IndexExpr:
		arrType := t.inferTypeFromExprWithContext(a.Left)
		if !isArrayNIRType(arrType) {
			// Map 元素等没有稳定槽（哈希表内部布局由运行时管理）。
			return nil, false
		}
		arr := t.translateExpr(fn, block, a.Left)
		idx := t.translateExpr(fn, block, a.Index)
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ElemAddrInst{
			Result: vr, Base: arr, Index: idx, ElemSize: 8, AsMutArg: true,
		})
		return vr, true
	}
	return nil, false
}

// fnValueType 判断调用目标表达式是否为「fn 类型值」（数组元素 / 结构体字段）。
// 仅索引与字段访问参与；方法调用/包限定调用的推断结果不是 fn_ 前缀。
func (t *Translator) fnValueType(e parser.Expr) string {
	switch e.(type) {
	case *parser.Identifier:
		// 变量里存的函数值（含 match 绑定 `Op.F(f) => f(21)` 的 f）。
		// 具名函数走静态调用路径，不能当函数值。
		id := e.(*parser.Identifier)
		if _, def := t.namedFunctionValue(id.Value); def != nil {
			return ""
		}
		if typ, ok := t.varTypes[id.Value]; ok && strings.HasPrefix(typ, "fn_") {
			return typ
		}
	case *parser.IndexExpr, *parser.InfixExpr, *parser.CallExpr:
		if infix, ok := e.(*parser.InfixExpr); ok {
			// 具名函数（静态方法 P.split / 包函数 pkg.Func）作为调用目标时
			// 走普通调用路径，不能误判为「字段里的函数值」。
			if name, isName := dottedFunctionName(infix); isName && t.isNamedFunctionValue(name) {
				return ""
			}
			// 实例方法调用 obj.method(...) 有接收者 ABI，不是函数值调用。
			if _, _, _, isMethod := t.methodValueTarget(infix); isMethod {
				return ""
			}
		}
		typ := t.inferTypeFromExprWithContext(e)
		if strings.HasPrefix(typ, "fn_") {
			return typ
		}
	}
	return ""
}

// emitClosureCallSret 发射多返回值闭包调用：sret 缓冲作为隐式首参，
// 随后是闭包对象与显式实参；被调闭包函数返回 void。
func (t *Translator) emitClosureCallSret(fn *nir.Function, block *nir.BasicBlock,
	retPtr nir.Value, obj nir.Value, argExprs []parser.Expr) nir.Value {
	args := []nir.Value{retPtr, obj}
	argTypes := []string{"i8*", "i8*"}
	argVals := make([]nir.Value, 0, len(argExprs))
	for _, a := range argExprs {
		av := t.translateExpr(fn, block, a)
		args = append(args, av)
		argVals = append(argVals, av)
		argTypes = append(argTypes, nirCallArgType(t.inferTypeFromExprWithContext(a)))
	}
	fnPtrVal := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ArrGetInst{Result: fnPtrVal, Arr: obj,
		Index: &nir.ConstInt{Val: 0}, ElemType: "i64", RawArr: true,
		// 闭包槽读：下标是常量且槽数在分配点已知 → 编译期可证。
		BoundsProven: true})
	fnPtr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.IntToPtrInst{Result: fnPtr, IntVal: fnPtrVal, Typ: "ptr"})
	block.AddInst(&nir.CallIndirectInst{
		FnPtr:    fnPtr,
		Args:     args,
		RetType:  "void",
		ArgTypes: argTypes,
	})
	t.disposeIndirectCallArgs(block, argExprs, argVals)
	return nil
}

// disposeIndirectCallArgs 函数值调用按**借用**传实参（15_generics §8：
// 调用不转移实参所有权）：新建临时实参（字面量 / 调用结果 / 枚举或
// Option 构造）在调用返回后由调用方释放；变量与视图仍归原宿主，不在此列。
func (t *Translator) disposeIndirectCallArgs(block *nir.BasicBlock, exprs []parser.Expr, vals []nir.Value) {
	outerArena := t.pendingArena
	for i, e := range exprs {
		if i >= len(vals) || e == nil || vals[i] == nil {
			continue
		}
		typ := t.inferTypeFromExprWithContext(e)
		if typ == "" {
			continue
		}
		if typ == "string" {
			if t.isStringFreshExpr(e) {
				t.emitRelease(block, vals[i])
			}
			continue
		}
		if isFnNIRType(typ) {
			if t.isFnFreshExpr(e) {
				t.emitClosureRelease(block, vals[i])
			}
			continue
		}
		if !t.ownsTempExpr(e) {
			continue
		}
		if outerArena && (isFreshContainerLitExpr(e) || t.isFreshEnumValueExpr(e)) {
			continue // 外层 region 分配随作用域整体回收
		}
		if dt := t.tempDisposeDesc(block, vals[i], typ); !descIsLazy(dt) {
			t.emitDropDesc(block, vals[i], "", dt)
		}
	}
}

// ownsTempExpr 新建的拥有型临时值（被调方只借用 → 调用后归调用方释放）。
func (t *Translator) ownsTempExpr(e parser.Expr) bool {
	if e == nil {
		return false
	}
	if sus, ok := e.(*parser.SuspendExpr); ok {
		return t.ownsTempExpr(sus.Value)
	}
	if isFreshContainerLitExpr(e) || t.isFreshEnumValueExpr(e) || t.isFreshStructExpr(e) || isFreshOptionExpr(e) {
		return true
	}
	if call, ok := e.(*parser.CallExpr); ok {
		if t.isMapGetCall(call) || t.calleeInherited(call) {
			return false
		}
		typ := t.inferTypeFromExprWithContext(e)
		return typ != "" && typ != "string" && !isFnNIRType(typ)
	}
	return false
}

func (t *Translator) emitClosureCall(fn *nir.Function, block *nir.BasicBlock, obj nir.Value,
	argExprs []parser.Expr, retType string) nir.Value {
	args := []nir.Value{obj}
	argTypes := []string{"i8*"}
	argVals := make([]nir.Value, 0, len(argExprs))
	for _, a := range argExprs {
		av := t.translateExpr(fn, block, a)
		args = append(args, av)
		argVals = append(argVals, av)
		argTypes = append(argTypes, nirCallArgType(t.inferTypeFromExprWithContext(a)))
	}
	fnPtrValID := t.builder.NewVR()
	fnPtrVal := &nir.VirtualRegister{ID: fnPtrValID}
	block.AddInst(&nir.ArrGetInst{Result: fnPtrVal, Arr: obj,
		Index: &nir.ConstInt{Val: 0}, ElemType: "i64", RawArr: true,
		// 闭包槽读：下标是常量且槽数在分配点已知 → 编译期可证。
		BoundsProven: true})
	fnPtrID := t.builder.NewVR()
	fnPtr := &nir.VirtualRegister{ID: fnPtrID}
	block.AddInst(&nir.IntToPtrInst{Result: fnPtr, IntVal: fnPtrVal, Typ: "ptr"})
	// void 调用不得携带未使用的结果 VR（DCE 会把整条调用删掉）。
	var retVR *nir.VirtualRegister
	if retType != "void" {
		retVR = &nir.VirtualRegister{ID: t.builder.NewVR()}
	}
	block.AddInst(&nir.CallIndirectInst{
		Result:   retVR,
		FnPtr:    fnPtr,
		Args:     args,
		RetType:  retType,
		ArgTypes: argTypes,
	})
	// 借用实参：新建临时值调用后由调用方释放（在结果 VR 生成之后发射，
	// 与返回值的读取顺序无关——临时实参只被被调方借用）。
	t.disposeIndirectCallArgs(block, argExprs, argVals)
	return retVR
}

// recordFuncPtrMapping 记录函数指针参数的映射
func (t *Translator) recordFuncPtrMapping(targetFn *nir.Function, callExpr *parser.CallExpr) {
	// 检查函数参数中是否有函数指针类型
	for i, param := range targetFn.Params {
		if strings.HasPrefix(param.Type, "fn_") && i < len(callExpr.Args) {
			// 具名函数参数：静态映射为直接调用（无闭包对象）
			if id, ok := callExpr.Args[i].(*parser.Identifier); ok {
				// 闭包变量/函数指针值：传的是闭包对象，被调方走间接调用 ABI
				if _, isClosureVar := t.closureFuncs[id.Value]; isClosureVar {
					continue
				}
				if _, isFnVar := t.funcPtrRetTypes[id.Value]; isFnVar {
					continue
				}
				t.funcPtrMapping[param.Name] = id.Value
			}
			// 内联闭包参数：已翻译为一等闭包对象 → 不再静态映射
		}
	}
}

// aliasCastTarget 判断 name 是否为可作数值转换的类型别名，返回目标 NIR 类型。
// 结构体/枚举（含错误类型）别名不参与转换；同名真实函数优先。
func (t *Translator) aliasCastTarget(name string) (string, bool) {
	if name == "" || t.typeNames[name] == "" {
		return "", false
	}
	if _, isLocal := t.varTypes[name]; isLocal {
		return "", false
	}
	if t.module.GetFunction(name) != nil {
		return "", false
	}
	if t.currentPkg != "" && t.module.GetFunction(t.currentPkg+"."+name) != nil {
		return "", false
	}
	if _, ok := t.genericFuncs[name]; ok {
		return "", false
	}
	if t.currentPkg != "" {
		if _, ok := t.genericFuncs[t.currentPkg+"."+name]; ok {
			return "", false
		}
	}
	under := name
	for i := 0; i < 16; i++ {
		mapped, ok := t.typeNames[under]
		if !ok || mapped == under {
			break
		}
		under = mapped
	}
	if _, isStruct := t.structFields[under]; isStruct {
		return "", false
	}
	if _, isEnum := t.structFieldIndices[under]; isEnum {
		return "", false
	}
	if isIntNirType(under) || isFloatNirType(under) {
		return under, true
	}
	return "", false
}

// isMoveStructNIR 该 NIR 类型名是否是**区域所有者**（= 移动类型）。
//
// 判据的唯一实现在 `core.IsRegionOwner`（MAL §6.1）；语义层在分析完成后
// 把它对每个已知类型求值一次，经 `WithRegionOwnerTable` 注入到这里。
// **翻译层不得再递归推导字段**——此前这里有一份等价实现，两处一旦分叉
// 就会出现「语义层认为值类型、翻译器认为 move」的所有权错配。
//
// 只有两类**类型形状**在此直接回答（不涉及字段递归）：
//   - 泛型实例化结构体（名字含 '<'）→ 区域所有者（15_generics.md §8）；
//   - 容器形状前缀（`[]T` / `map` / `chan_` / `task_` / `shared_`）→ 是。
//
// 表里查不到的名字（翻译器合成且语义层未登记的类型）按**值类型**处理：
// 方向安全（多点一次深拷贝/retain，不会共享本体）。
func (t *Translator) isMoveStructNIR(name string) bool {
	if name == "" {
		return false
	}
	if strings.Contains(name, "<") {
		return true
	}
	// 内建 Option<T>：本体是池化堆对象，是否「移动类型」由载荷决定——
	// 语义层 isMoveType(Option<T>) 同样是看字段：T 是容器/移动结构体时
	// Option 整体是移动类型（push/赋值/传参转移本体），否则是值语义
	// （复制后源仍需释放）。翻译层的 NIR 名 `Option_<T>` 不在
	// RegionOwnerNIRTable（该表按源码符号名登记），必须在这里归一。
	// 分叉后果实测：`xs.push(o)`（o Option<[]i64>）语义层判 move（源不 drop），
	// 翻译层判值类型又深克隆一份 → 源本体无人释放（map/63 L1 泄漏）。
	if strings.HasPrefix(name, "Option_") {
		return t.isMoveStructNIR(strings.TrimPrefix(name, "Option_"))
	}
	if strings.HasPrefix(name, "[]") || strings.HasPrefix(name, "map") ||
		strings.HasPrefix(name, "chan_") || strings.HasPrefix(name, "task_") ||
		strings.HasPrefix(name, "shared_") {
		return true
	}
	if owner, ok := t.regionOwners[name]; ok {
		return owner
	}
	return false
}

// isFreshStructExpr 表达式是否是「新建」的结构体值（字面量/调用结果），
// 绑定/传参时可直接转移，无需按值复制。
// isFreshContainerLitExpr 返回值是否是新建容器字面量（本体归返回体）。
// 这类值不需要 `retArenaDepth == -2` 的“形状未知”兜底克隆：字面量本身
// 已按 pendingArena 在返回作用域分配，region.transfer 会移交尾段；
// 再克隆一次只会复制其中的静态容器/字符串并泄漏源副本。
func isFreshContainerLitExpr(expr parser.Expr) bool {
	switch expr.(type) {
	case *parser.StructLit, *parser.ArrayLit, *parser.MapLit:
		return true
	}
	return false
}

// isFreshEnumValueExpr 带载荷枚举变体构造（`Ev.Variant(...)` / `Ev.Tag`）：
// 翻译器为它新建标签结构体（struct.new），所有权归表达式结果，不需要再克隆。
func (t *Translator) isFreshEnumValueExpr(expr parser.Expr) bool {
	var funcExpr parser.Expr
	switch e := expr.(type) {
	case *parser.CallExpr:
		funcExpr = e.Func
	case *parser.InfixExpr:
		funcExpr = e
	default:
		return false
	}
	inf, ok := funcExpr.(*parser.InfixExpr)
	if !ok || inf.Operator != "." {
		return false
	}
	et, ok := t.enumAccessType(inf.Left)
	if !ok || !t.isPayloadEnum(et) {
		return false
	}
	return true
}

func (t *Translator) isFreshStructExpr(expr parser.Expr) bool {
	switch e := expr.(type) {
	case *parser.StructLit, *parser.CallExpr, *parser.ErrorHandlerExpr:
		return true
	case *parser.InfixExpr:
		// `Option.Some(x)` / `Option.None`：内建 Option 由运行时对象池**新建**
		// （nsoar_option_alloc），所有权归表达式结果；再克隆只会多一份
		// 永不释放的副本（map/58 实测）。
		if e.Operator == "." {
			if lid, ok := e.Left.(*parser.Identifier); ok && !t.loadedPkgNames[lid.Value] {
				if lid.Value == "Option" {
					return true
				}
			}
		}
		return false
	case *parser.SuspendExpr:
		// `ch.recv()!` / `f()!`：`!` 只是挂起标记，包装的是调用表达式。
		// 调用结果（含 Option<T> 本体）由被调方新建并归调用方所有——
		// 与裸 CallExpr 完全同构，必须一并视为新值。
		//
		// 漏掉它会让 `val msg := ch.recv()!` 走「值类型结构体赋值」路径
		// 无条件深克隆：每条通道消息一次 malloc + memcpy，1M 消息实测
		// 多分配 37MB、耗时从 8ms 涨到 110ms。
		return t.isFreshStructExpr(e.Value)
	}
	return false
}

// isFreshOptionExpr 表达式是否构造内建 Option 值（`Option.Some(x)` / `Option.None`）：
// 本体由运行时对象池新建（nsoar_option_alloc），所有权归表达式结果。
func isFreshOptionExpr(e parser.Expr) bool {
	var fnExpr parser.Expr
	switch x := e.(type) {
	case *parser.CallExpr:
		fnExpr = x.Func
	case *parser.InfixExpr:
		fnExpr = x
	default:
		return false
	}
	inf, ok := fnExpr.(*parser.InfixExpr)
	if !ok || inf.Operator != "." {
		return false
	}
	lid, ok := inf.Left.(*parser.Identifier)
	return ok && lid != nil && lid.Value == "Option"
}
