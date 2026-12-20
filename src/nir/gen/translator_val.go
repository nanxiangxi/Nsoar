package nirgen

import (
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
	"fmt"
	"strings"
)

// translateVal 翻译值声明
func (t *Translator) translateVal(fn *nir.Function, block *nir.BasicBlock, stmt *parser.ValStmt) {
	// 合成全局初始化函数：声明直接写入模块全局槽，不建立局部变量。
	if t.inGlobalInit && len(stmt.Names) == 1 {
		if gi := t.initGlobals[stmt.Names[0].Value]; gi != nil {
			t.translateGlobalInitStmt(fn, block, gi)
			return
		}
	}
	// 多值解包：val a, b := f()（sret：调用方提供缓冲，调用后逐槽读取）
	//
	// 包内的函数体由翻译器**另行解析**（semantic 分析的是另一份 AST），
	// 因此语义层写在 ValStmt.MultiRetTypes 上的结果不可见——此时按被调
	// 函数的 NIR 元数据（MultiRetTypes）补齐（D213）。
	if len(stmt.Names) > 1 && len(stmt.MultiRetTypes) == 0 && len(stmt.Values) == 1 {
		// `val a, b := f()! !>` 的挂起标记/错误处理包裹着 CallExpr，逐层拆开
		callExpr := stmt.Values[0]
		for {
			if se, ok := callExpr.(*parser.SuspendExpr); ok {
				callExpr = se.Value
				continue
			}
			if eh, ok := callExpr.(*parser.ErrorHandlerExpr); ok {
				callExpr = eh.Expr
				continue
			}
			break
		}
		if call, ok := callExpr.(*parser.CallExpr); ok {
			if def := t.multiReturnCallee(call); def != nil && len(def.MultiRetTypes) > 0 {
				// 直接用 NIR 类型串：nirTypeOfSource 对已是 NIR 名的串是幂等的，
				// 而槽位读取本就按 NIR 类型进行。
				stmt.MultiRetTypes = append([]string(nil), def.MultiRetTypes...)
				call.MultiReturns = stmt.MultiRetTypes
				call.MultiError = def.ErrorType != ""
			}
		}
	}
	if len(stmt.Names) > 1 && len(stmt.MultiRetTypes) == len(stmt.Names) &&
		len(stmt.Values) == 1 {
		n := len(stmt.Names)
		nirTypes := make([]string, n)
		for i := range stmt.MultiRetTypes {
			nirTypes[i] = t.nirTypeOfSource(stmt.MultiRetTypes[i])
		}
		offsets := t.multiRetOffsets(nirTypes)
		buf := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.StackAllocInst{Result: buf, Size: t.multiRetBufferSize(nirTypes)})
		saved := t.pendingRetPtr
		savedCall := t.pendingMultiCall
		t.pendingRetPtr = buf
		// `val a, b := f()!` 的挂起标记包裹着真正的 CallExpr；拆开后
		// 才能把「本次多值调用」传给 wait 分支写 sret 缓冲。
		pendingCallExpr := stmt.Values[0]
		if se, ok := pendingCallExpr.(*parser.SuspendExpr); ok {
			pendingCallExpr = se.Value
		}
		if call, ok := pendingCallExpr.(*parser.CallExpr); ok {
			t.pendingMultiCall = call
		}
		multiErrValue := t.translateExpr(fn, block, stmt.Values[0])
		// 多返回值 + !E：调用返回 i16 错误索引，成功值写入 buf。
		// 错误型 spawn 的隐藏结构体需要把它作为字段保存。
		t.lastMultiErrVR = multiErrValue
		t.pendingRetPtr = saved
		t.pendingMultiCall = savedCall
		// 多返回值 + !>：调用会分叉成功/错误块，值在汇合块之后读取。
		if t.switchMergeBlock != nil {
			block = t.switchMergeBlock
		}
		for i, name := range stmt.Names {
			typ := nirTypes[i]
			get := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.TupleGetInst{Result: get, Buffer: buf, Index: i, Offset: offsets[i], Typ: typ})
			t.recordDecl(name.Value)
			t.varTypes[name.Value] = typ
			if m := t.markers.Get(name.GetID()); m != nil {
				t.varMarkers[name.Value] = m
			}
			block.AddInst(&nir.ValDeclInst{Name: name.Value, Typ: typ, Init: get})
			t.fnVarRegion[name.Value] = nir.VarRegionUnknown
			t.fnVarScope[name.Value] = t.topScopeRegionID()
		}
		return
	}
	for i, name := range stmt.Names {
		t.recordDecl(name.Value) // 记录到当前词法作用域（作用域结束 drop 展开用）
		typ := "i64"
		if i < len(stmt.Types) && stmt.Types[i] != nil {
			// 声明类型归一化：枚举 → i64、类型别名 → 目标类型、
			// 并发内建泛型 → chan_/task_/shared_ 编码。
			typ = t.nirTypeOfSource(stmt.Types[i].Value)
		} else if i < len(stmt.Values) && stmt.Values[i] != nil {
			// 无注解的 try_scope 作为表达式初始化：类型来自块值
			// （规范 §2.6），不能沿用默认 i64。
			if se, ok := stmt.Values[i].(*parser.ScopeExpr); ok && se.IsTry {
				if t := t.inferTypeFromExprWithContext(stmt.Values[i]); t != "" {
					typ = t
				}
			} else if id, ok := stmt.Values[i].(*parser.Identifier); ok {
				// 具名函数值：类型为 fn_<参数个数>_<返回类型>，
				// 变量调用走闭包对象间接 ABI。
				if _, def := t.namedFunctionValue(id.Value); def != nil {
					typ = fnTypeName(nirParamTypeNames(def.Params), def.ReturnType)
				}
			} else if name, ok := dottedFunctionName(stmt.Values[i]); ok && t.isPackageFunctionValue(name) {
				// 包限定具名函数值：pkg.Func
				if _, def := t.namedFunctionValue(name); def != nil {
					typ = fnTypeName(nirParamTypeNames(def.Params), def.ReturnType)
				}
			} else if arr, ok := stmt.Values[i].(*parser.ArrayLit); ok {
				// 函数值数组：元素类型必须是 fn_...，否则 arr[0](...) 的
				// 返回类型推断落空（被当成 i64/void）。
				if len(arr.Elems) > 0 {
					if et := t.inferTypeFromExprWithContext(arr.Elems[0]); strings.HasPrefix(et, "fn_") {
						typ = "[]" + et
					}
				}
			} else if mp, ok := stmt.Values[i].(*parser.MapLit); ok {
				if len(mp.Vals) > 0 {
					if vt := t.inferTypeFromExprWithContext(mp.Vals[0]); strings.HasPrefix(vt, "fn_") {
						typ = "map[string]" + vt
					}
				}
			} else if call, ok := stmt.Values[i].(*parser.CallExpr); ok {
				// 返回函数值的具名函数调用：沿用被调方 NIR 返回类型。
				if cid, ok := call.Func.(*parser.Identifier); ok {
					actual := t.resolveQualifiedFunc(cid.Value)
					if def := t.module.GetFunction(actual); def != nil &&
						strings.HasPrefix(def.ReturnType, "fn_") {
						typ = def.ReturnType
					}
				}
			}
		}

		// 显式容器注解为字面量提供目标元素/值类型（未定型字面量窄化）。
		hasTypeAnnot := i < len(stmt.Types) && stmt.Types[i] != nil
		declaredArrayElem := ""
		declaredMapVal := ""
		declaredMapKey := ""
		if hasTypeAnnot && i < len(stmt.Values) && stmt.Values[i] != nil {
			if _, isArr := stmt.Values[i].(*parser.ArrayLit); isArr && isArrayNIRType(typ) {
				declaredArrayElem = t.nirTypeOfSource(arrayElemNIRType(typ))
				if declaredArrayElem != "" {
					if n, fixed := fixedArrayNIRLen(typ); fixed {
						typ = fixedArrayNIRType(n, declaredArrayElem)
					} else {
						typ = "[]" + declaredArrayElem
					}
				}
			}
			// Map 字面量：注解同时提供**键类型与值类型**（09_map.md §2）。
			// 键类型不再固定 string——`map[int]string = {}` 的空字面量必须
			// 从注解拿到 int 键，否则运行时会按字符串去哈希整数键。
			if _, isMap := stmt.Values[i].(*parser.MapLit); isMap && strings.HasPrefix(typ, "map[") {
				mapKey, mapVal := splitMapNIRType(typ)
				if mapKey != "" && mapVal != "" {
					declaredMapKey = mapKey
					declaredMapVal = t.nirTypeOfSource(mapVal)
					if declaredMapVal != "" {
						typ = "map[" + mapKey + "]" + declaredMapVal
					}
				}
			}
		}

		var initVal nir.Value
		if i < len(stmt.Values) && stmt.Values[i] != nil {
			// 清掉上一条语句遗留的「常量已按 128 位强制计算」标记。
			t.constExprTyp = ""
			// 检查是否是闭包表达式
			if closureExpr, isClosure := stmt.Values[i].(*parser.ClosureExpr); isClosure {
				// 翻译闭包：生成独立函数并构造闭包对象 [fnptr, captures...]
				initVal = t.translateExpr(fn, block, stmt.Values[i])
				// 记录函数名映射（返回类型推断用）
				if t.lastClosureName != "" {
					t.closureFuncs[name.Value] = t.lastClosureName
				}
				// fn 类型串：fn_<paramCount>_<ret>（funcPtrRetTypes 据此注册，
				// 变量调用走统一的间接调用 ABI）
				retName := "i64"
				if len(closureExpr.ReturnTypes) > 0 {
					retName = closureExpr.ReturnTypes[0].Value
				}
				typ = fnTypeName(paramTypeNames(closureExpr.Params), retName)
			} else {
				// 逃逸分析判定为局部的结构体 → 栈本体（不上堆）；
				// 判定为 arena 的数组 → 作用域 arena 分配（作用域回滚整体回收）；
				// 其余表达式走常规翻译（会触发泛型特化等）
				if _, isArr := stmt.Values[i].(*parser.ArrayLit); isArr {
					// S5：不可变 val 的字面量数组长度恒定（元素赋值/push 均不可改）。
					if !stmt.IsMut {
						if lit, ok := stmt.Values[i].(*parser.ArrayLit); ok {
							t.arrayLens[name.Value] = int64(len(lit.Elems))
						}
					}
					if t.curFnInherited {
						// 区域继承函数：局部数组进本函数 arena，随返回值 region
						// transfer 移交调用方（调用方作用域回收）。
						t.pendingArena = true
						t.varRegion[name.Value] = true
						t.varRegionIDs[name.Value] = t.topScopeRegionID()
						t.markTopScopeArena()
					} else if m := t.markers.Get(name.GetID()); m != nil && m.InLocalRegion() {
						t.pendingArena = true
						t.varRegion[name.Value] = true
						t.varRegionIDs[name.Value] = t.topScopeRegionID()
						t.markTopScopeArena() // SADA：本作用域含 arena 数组
					}
				}
				// 继承函数返回值（OwnInCalleeRegion）：本体在 arena 帧中。记录其释放/克隆
				// 描述符——所有权转移点（push/set/assign/传参）检测到 arena 值流入
				// 宿主时，用它调 nsoar_clone_desc 深克隆到堆（编译器自动晋升，
				// 用户无感，运行时无簿记——只是一次静态决定的函数调用）。
				//
				// 来源不止裸调用：`f() !> { ... }` 的成功值同样来自被调函数
				// （可能继承 arena），handler 回退值则指向本函数字面量。语义层
				// 的 declareVar 已对 ErrorHandlerExpr 标上 OwnInCalleeRegion，这里必须
				// 一并登记，否则 `val e := build() !> {...}` 的 e 被当作堆值，
				// 存入容器后按堆描述 free arena 内存（ASan bad-free，实测）。
				switch stmt.Values[i].(type) {
				case *parser.CallExpr, *parser.ErrorHandlerExpr, *parser.ScopeExpr:
					if m := t.markers.Get(name.GetID()); m != nil && m.InCalleeRegion() {
						t.arenaDescs[name.Value] = arenaDesc{Type: m.DropType, SrcRegion: t.topScopeRegionID()}
						// 分配发生在当前作用域顶部（表达式翻译不改变活跃层数）
						t.arenaValDepth[name.Value] = len(t.declScopes) - 1
					}
				}
				// Chan<T> 注解为 chan.new 提供元素类型
				if strings.HasPrefix(typ, "chan_") {
					savedHint := t.chanElemHint
					savedAuto := t.chanAutoSpsc
					savedRecvOnly := t.chanRecvOnly
					t.chanElemHint = strings.TrimPrefix(typ, "chan_")
					// 语义层已证明单发送者 + 单接收者 → 发射 nsoar_chan_new_spsc
					t.chanAutoSpsc = t.markers != nil && func() bool {
						m := t.markers.Get(name.GetID())
						return m != nil && m.AutoSpsc
					}()
					// 端点角色推导：只接收的句柄不计发送端计数（§5.2.2）
					t.chanRecvOnly = t.markers != nil && func() bool {
						m := t.markers.Get(name.GetID())
						return m != nil && m.ChanReceiverOnly
					}()
					initVal = t.translateExpr(fn, block, stmt.Values[i])
					t.chanElemHint = savedHint
					t.chanAutoSpsc = savedAuto
					t.chanRecvOnly = savedRecvOnly
				} else if strings.HasPrefix(typ, "Option_") {
					// Option<T> 注解为 Option.None 提供元素类型（D303）
					savedOpt := t.optionElemHint
					savedOptSrc := t.optionElemSrcHint
					t.optionElemHint = optionElemNIRType(typ)
					// 源码元素名（Option<Box<i64>> → Box<i64>）：D381 Option.Some 实参推断
					if i < len(stmt.Types) && stmt.Types[i] != nil {
						if b, args := parseGenericName(stmt.Types[i].Value); b == "Option" && len(args) == 1 {
							t.optionElemSrcHint = args[0]
						}
					}
					initVal = t.translateExpr(fn, block, stmt.Values[i])
					t.optionElemHint = savedOpt
					t.optionElemSrcHint = savedOptSrc
				} else if sl, isStructLit := stmt.Values[i].(*parser.StructLit); isStructLit &&
					!t.isHandleType(t.structLitLookupName(sl)) &&
					t.canStackStruct(name) &&
					// **区域继承函数里的局部值结构体不进栈**：返回路径会把它
					// `clone_desc` 成静态堆本体（`r> s` 复制语义），而调用方按
					// `Own=callee-region` 不释放 → 每轮泄漏一份本体
					// （`fn mk(): S { val mut s := S{...}; s.a = ...; r> s }`
					// 实测 30 万轮 32MB）。走 arena → 随返回 region 移交给
					// 调用方作用域回收，与 `r> S{...}` 字面量同一处置。
					!t.curFnInherited {
					initVal = t.translateStructLitStack(fn, block, sl)
					if initVal == nil { // 超限回退堆分配
						initVal = t.translateExpr(fn, block, stmt.Values[i])
					}
				} else {
					savedArrayHint := t.arrayElemHint
					savedMapHint := t.mapValueHint
					savedMapKeyHint := t.mapKeyHint
					savedEnumHint := t.enumInstanceHint
					savedIntHint := t.intExprHint
					t.arrayElemHint = declaredArrayElem
					t.mapValueHint = declaredMapVal
					t.mapKeyHint = declaredMapKey
					// 128 位标量目标：常量算术按 i128/u128 计算（见 intExprHint）。
					if typ == "i128" || typ == "u128" {
						t.intExprHint = typ
					}
					// 泛型枚举实例注解：`val b Maybe<i64> = Maybe.None` 让 RHS
					// 的 `Maybe.None`（无实参）推断出实例类型（D380）。
					if strings.Contains(typ, "<") && t.genericEnums[func() string {
						b := typ
						if i := strings.Index(b, "<"); i >= 0 {
							b = b[:i]
						}
						return b
					}()] != nil {
						t.enumInstanceHint = typ
					}
					initVal = t.translateExpr(fn, block, stmt.Values[i])
					t.arrayElemHint = savedArrayHint
					t.mapValueHint = savedMapHint
					t.mapKeyHint = savedMapKeyHint
					t.enumInstanceHint = savedEnumHint
					t.intExprHint = savedIntHint
					// 区域继承函数里的局部结构体字面量：translateStructLit 已
					// 置 pendingArena 分配进本函数 arena。登记 arenaValDepth，
					// 让 `r> s` 的 arenaExprDepth 识别它是 arena 值（跳过
					// 「值结构体返回值复制」的 clone_desc —— 那份 clone 是
					// 静态堆本体，调用方按 callee-region 不释放 → 每轮泄漏）。
					if t.curFnInherited {
						if _, isStructLit := stmt.Values[i].(*parser.StructLit); isStructLit {
							t.arenaValDepth[name.Value] = len(t.declScopes) - 1
							t.varRegion[name.Value] = true
						}
					}
				}

				// 如果表达式设置了 switchMergeBlock（如错误处理），切换到新块
				// 注意：不要清除 switchMergeBlock，让 translateFunction 处理
				if t.switchMergeBlock != nil {
					block = t.switchMergeBlock
				}

				// 从翻译结果推断类型
				inferred := t.inferTypeFromExprWithContext(stmt.Values[i])
				if len(stmt.Names) > 0 {
				}
				if inferred != "" && typ == "i64" {
					typ = inferred
				}
				// 对于数组字面量，记录完整容器类型（支持嵌套：[][]i64）。
				// 有显式 []T 注解时保留声明的元素类型（字面量按其窄化）。
				if arrLit, isArray := stmt.Values[i].(*parser.ArrayLit); isArray && !hasTypeAnnot {
					typ = t.containerLitNIRType(arrLit)
				}
				// 对于 Map 字面量，记录为 "map[string]<值类型>"（保留值类型供下标类型推断）；
				// 有显式 map[K]V 注解时保留声明的值类型。
				if mapLit, isMap := stmt.Values[i].(*parser.MapLit); isMap && !hasTypeAnnot {
					valNir := "i64"
					if len(mapLit.Vals) > 0 {
						// 值类型递归推断（数组/Map 嵌套时保留完整类型，
						// 否则 m["k"][0] 会按 i8* 读取 → IR 类型错误）
						if v := t.inferTypeFromExprWithContext(mapLit.Vals[0]); v != "" {
							valNir = v
						}
					}
					typ = "map[string]" + valNir
				}
			}
		}

		// 记录变量类型
		t.varTypes[name.Value] = typ
		// 记录声明点 marker（使用点按变量名查询；见 varMarkers / stackVarNames）。
		if t.markers != nil {
			if m := t.markers.Get(name.GetID()); m != nil {
				t.varMarkers[name.Value] = m
				if m.Ownership == semantic.OwnOnStack && t.stackStructBodySize(typ) > 0 {
					t.stackVarNames[name.Value] = true
				}
			}
		}
		// P2b-2c：非逃逸纯值结构体的变量槽直接存放本体字节。
		rootInlineSize, rootInline := t.rootInlineVarSize(name, typ)
		// 枚举变量的源码类型名（纯标签枚举的 NIR 类型是 i64，
		// 方法解析 / 返回类型推断需要源码枚举名，D332）
		if i < len(stmt.Values) && stmt.Values[i] != nil {
			if en := t.enumNameOfExpr(stmt.Values[i]); en != "" {
				t.varEnumNames[name.Value] = en
			}
		}
		// 显式注解 / 推断出的带载荷枚举 NIR 类型（Xxx_tagged / pkg.Xxx_tagged）
		// 也要还原成源码枚举名：否则 `val a pkg.E = ...; a.Method()` 生成
		// `pkg_E_tagged_Method` 未定义符号。
		if _, has := t.varEnumNames[name.Value]; !has {
			if en := t.enumNameFromNIRType(typ); en != "" {
				t.varEnumNames[name.Value] = en
			}
		}

		// 如果是函数类型，记录函数指针返回类型
		if strings.HasPrefix(typ, "fn_") {
			t.funcPtrRetTypes[name.Value] = fnReturnType(typ)

			// 如果是通过函数调用返回的闭包，记录捕获数量
			// 注意：无初始化器的声明 `val mut f fn() : int` 的 Values 长度为 0，
			// 必须做下标检查（否则编译器自身 panic）。
			var callExpr *parser.CallExpr
			if i < len(stmt.Values) && stmt.Values[i] != nil {
				callExpr, _ = stmt.Values[i].(*parser.CallExpr)
			}
			if callExpr != nil {
				if id, ok := callExpr.Func.(*parser.Identifier); ok {
					// 查找该函数返回的闭包捕获数量
					calleeName := id.Value
					if t.currentPkg != "" {
						calleeName = t.currentPkg + "." + calleeName
					}
					if captures, ok := t.funcReturnCaptures[calleeName]; ok {
						t.closureVarCaptures[name.Value] = captures
					} else if captures, ok := t.funcReturnCaptures[id.Value]; ok {
						t.closureVarCaptures[name.Value] = captures
					}
				}
			}
		}

		// 字符串别名：保留引用（赋值获得独立所有权）
		if typ == "string" && i < len(stmt.Values) && stmt.Values[i] != nil {
			if _, isClosure := stmt.Values[i].(*parser.ClosureExpr); !isClosure {
				if !t.isStringFreshExpr(stmt.Values[i]) {
					t.emitRetain(block, initVal)
				}
			}
		}
		// 函数值别名：retain（绑定获得独立引用；闭包字面量/调用结果是新引用）
		if isFnNIRType(typ) && i < len(stmt.Values) && stmt.Values[i] != nil && initVal != nil {
			if !t.isFnFreshExpr(stmt.Values[i]) {
				t.emitClosureRetain(block, initVal)
			}
		}

		// 零值：结构体/数组/Map 的缺省初始化必须是可用的空对象。
		// 若留空，槽里是 null 指针（读取字段会崩溃、push/set 会静默无效）。
		if initVal == nil && (i >= len(stmt.Values) || stmt.Values[i] == nil) {
			// 纯值结构体的零值：本体放**栈**（与字面量栈路径一致）。走
			// zeroNIRValue 的 struct.new 会得到一份堆本体，而值结构体没有
			// drop 标记 → 每次声明泄漏一份本体（实测 `val p Point`）。
			if m := t.markers.Get(name.GetID()); m != nil && m.Ownership == semantic.OwnOnStack {
				if sz := t.stackStructBodySize(typ); sz > 0 {
					vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
					block.AddInst(&nir.StackAllocInst{Result: vr, Size: sz})
					block.AddInst(&nir.CallInst{
						Func:    "nsoar_memzero",
						Args:    []nir.Value{vr, &nir.ConstInt{Val: sz}},
						RetType: "void",
					})
					initVal = vr
				}
			}
			if initVal == nil {
				initVal = t.zeroNIRValue(block, typ)
			}
		}

		// clonedInit 记录本绑定是否已经克隆/物化过副本：后面的各条「按值复制」
		// 路径对**同一个初值**不能再克隆一次。多块互补失败曾发射两次嵌套
		// clone_desc，内层副本永不释放（每轮循环泄漏一次，实测
		// array/23_struct_elem_clone 等用例被 S7-R4 抓到）。
		clonedInit := false
		// 线性核心：ForceCopy 视图作为初始化值（`val y := x`，x 是视图）：
		// 声明点物化独立副本，y 与 x 各自拥有、各自释放。
		if initVal != nil && i < len(stmt.Values) && stmt.Values[i] != nil {
			prev := initVal
			initVal = t.emitViewCopyIfNeeded(block, stmt.Values[i], initVal)
			if initVal != prev {
				clonedInit = true
			}
		}

		// 定长数组是值类型：绑定时深克隆，副本与原值互相独立
		// （数组字面量是新建对象，直接转移）。
		if initVal != nil && i < len(stmt.Values) && stmt.Values[i] != nil && !clonedInit {
			if _, fixed := fixedArrayNIRLen(typ); fixed && !t.isFreshFixedArrayExpr(stmt.Values[i]) &&
				!isExprResultValueInit(stmt.Values[i]) {
				initVal = t.cloneFixedArrayValue(block, initVal, typ)
				clonedInit = true
			}
		}

		// 全局容器/结构体读取本身已深克隆（loadGlobalValue clone=true）：
		// 那份就是独立拥有副本，绑定不能再克隆一次（否则内层副本泄漏）。
		if !clonedInit && i < len(stmt.Values) && stmt.Values[i] != nil &&
			t.exprHasGlobalRoot(stmt.Values[i]) && !isReadOnlyScalarType(typ) {
			clonedInit = true
		}

		// 借用视图（arr[i] / obj.field）绑定到新变量：
		//   - marker.BorrowView（§9.1）：对象句柄视图，直接绑定、不克隆；
		//   - marker.ValueNoClone：内联值类型的只读副本省略。
		// 其余情况按值复制/深克隆。
		//
		// clonedInit 记录本绑定是否已经克隆过：下面的「值类型结构体按值复制」
		// 对**同一个初值**不能再克隆一次。两块的跳过条件在
		// `rootInline=false 且 borrowViewNoClone=false` 时互补失败 → 曾发射
		// 两次嵌套 clone_desc，内层副本永不释放（每轮循环泄漏一次，
		// 实测 array/23_struct_elem_clone 等 61 个用例被 S7-R4 抓到）。
		if initVal != nil && i < len(stmt.Values) && stmt.Values[i] != nil &&
			!clonedInit &&
			t.isBorrowedElemExpr(stmt.Values[i]) && t.isFieldValueHeapType(typ) &&
			(rootInline || !t.borrowViewNoClone(name.GetID())) {
			if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
				// **内联值结构体**（字段全标量、槽内字节）：按值复制到栈槽。
				// 走 `emitArenaClone` 会深克隆出一个独立堆本体，而值结构体
				// 没有 drop → 每轮循环泄漏一份本体（`val csz := t.sizes[i]`
				// 实测出现；soar 的 StBuild 命中，20k 帧 8MB→48MB）。
				if dt.Inline {
					if copied := t.emitValueStructCopy(block, initVal, typ); copied != nil {
						initVal = copied
						clonedInit = true
					}
				}
				if !clonedInit {
					initVal = t.emitArenaClone(block, initVal, arenaDesc{Type: dt})
					clonedInit = true
				}
			}
		}

		// **值类型结构体赋值：按值复制**（05_内存管理 §2.1）。
		//
		// `val q := p`，p 是值类型结构体（字段全为标量）时，规范要求 q 拿到
		// 一份**独立副本**：之后 `p.x = 99` 不能改变 q。但 Nsoar 结构体本体
		// 恒在堆上、变量槽存指针——只拷指针就是共享本体（实测 `val q := p;
		// p.x = 99` 后 q.x 读到 99，违背值语义，并由此衍生出传参/入容器的一
		// 整族双重释放与悬垂缺陷）。
		//
		// 字面量/调用结果是**新建对象**（isFreshStructExpr），本就归本绑定
		// 独占，直接转移不克隆。移动类型结构体按 move 语义也不克隆。
		if initVal != nil && i < len(stmt.Values) && stmt.Values[i] != nil {
			if _, isStruct := t.structFields[typ]; isStruct && !t.isMoveStructNIR(typ) &&
				(t.structDropper == nil || t.structDropper(typ) == "") {
				// 借用视图 + 宿主只读 → 语义层已判定与宿主同寿命，不再克隆
				// （否则与上一条借用视图克隆叠加成两次深拷贝，trees 10x）。
				borrowedView := t.isBorrowedElemExpr(stmt.Values[i]) &&
					(rootInline || t.borrowViewNoClone(name.GetID()))
				// if/switch/match 表达式结果：结果槽里已经是由 y> 路径物化的
				// **堆副本**（语义层同时把本变量定型为 OwnOnHeap/ValueHeapBody），
				// 这里直接接管，不再复制——再复制会多出一份本体（栈副本还会
				// 被后续 drop 当成堆本体 free）。
				heapSlot := false
				if m := t.markers.Get(name.GetID()); m != nil && m.Ownership == semantic.OwnOnHeap {
					switch stmt.Values[i].(type) {
					case *parser.MatchStmt, *parser.IfStmt, *parser.SwitchStmt:
						heapSlot = true
					}
				}
				if !t.isFreshStructExpr(stmt.Values[i]) && !borrowedView && !clonedInit && !heapSlot {
					// 纯值结构体：按值复制到**栈槽**（InlineCopy，ARC 感知）。
					// 深克隆会分配堆本体而值结构体没有 drop → 每轮泄漏
					// （实测 `val q := p` 100 万次循环 OOM）。
					if copied := t.emitValueStructCopy(block, initVal, typ); copied != nil {
						initVal = copied
					} else if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
						initVal = t.emitArenaClone(block, initVal, arenaDesc{Type: dt})
					}
				}
			}
		}

		// 数值类型不同（如 val x int8 = 1、val y float64 = n）→ 插入拓宽/转换
		if initVal != nil {
			src := ""
			if i < len(stmt.Values) && stmt.Values[i] != nil {
				src = t.inferTypeFromExprWithContext(stmt.Values[i])
			}
			// 常量表达式已按 128 位目标强制计算：值就是目标类型，
			// 不能再按源码推断的 i64 做二次转换（会生成 sext i128 to i128）。
			if forced := t.constExprTyp; forced != "" {
				if forced == typ {
					src = typ
				}
				t.constExprTyp = ""
			}
			initVal = t.coerceNumeric(block, initVal, src, typ)
		}

		// 纯值结构体、堆本体且语义层已 move：源本体不再由作用域 drop。
		// 被调方收到的是按值副本（不接管所有权），调用返回后必须由调用方
		// 释放这份堆本体——调用点据此记录。
		if !rootInline {
			if _, isStruct := t.structFields[typ]; isStruct && !t.isMoveStructNIR(typ) &&
				t.structDropper(typ) == "" {
				if m := t.markers.Get(name.GetID()); m != nil && m.IsMoved &&
					m.Ownership == semantic.OwnOnHeap {
					t.heapMovedValueStructs[t.curFnName+"@"+t.resolveVarName(name.Value)] = typ
				}
			}
		}

		// 添加绑定声明指令
		block.AddInst(&nir.ValDeclInst{
			Name:  name.Value,
			Typ:   typ,
			Init:  initVal,
			IsMut: stmt.IsMut,
			// P2b-2c：槽内直接存放值结构体本体（非逃逸且拥有）。
			InlineSlot: rootInline,
			InlineSize: rootInlineSize,
			// 声明行（D315）：调试器据此显示变量在源码哪一行声明
			Line: stmt.GetPos().Line,
		})
		var initExpr parser.Expr
		if i < len(stmt.Values) {
			initExpr = stmt.Values[i]
		}
		t.noteVarOrigin(name, initExpr)
	}
}

// activeVarNames 当前词法作用域栈内仍有效的局部变量（外→内、声明顺序）。
// 取消清理按逆序释放，正好是 LIFO。
func (t *Translator) activeVarNames() []string {
	if len(t.declScopes) == 0 {
		return nil
	}
	var out []string
	for _, sc := range t.declScopes {
		out = append(out, sc.names...)
	}
	return out
}

// stampCancelVars 给可能的挂起点记录活跃变量（供取消清理链使用）。
func (t *Translator) stampCancelVars(call *nir.CallInst) {
	if call == nil {
		return
	}
	if v := t.activeVarNames(); len(v) > 0 {
		call.ActiveVars = v
	}
}

// stampLastCall 给刚加入块的 CallInst 记录活跃变量
func (t *Translator) stampLastCall(block *nir.BasicBlock) {
	if n := len(block.Instrs); n > 0 {
		if c, ok := block.Instrs[n-1].(*nir.CallInst); ok {
			t.stampCancelVars(c)
		}
	}
}

// pushDeclScope 进入词法作用域（记录该层声明的变量）
func (t *Translator) pushDeclScope() {
	// MAL §3：编译器为每个词法作用域自动创建 region，分配编译期编号。
	// S6-1：编号是**函数内** DFS 前序（1..N），函数边界由 translateFunction
	// 重置；同时记录括号区间 (Born, Dies) 供区间包含证明使用。
	t.regionCounter++
	parent := 0
	if n := len(t.declScopes); n > 0 {
		parent = t.declScopes[n-1].regionID
	}
	t.regionBornClock++
	t.fnRegionPlan = append(t.fnRegionPlan, nir.RegionInfo{
		ID: t.regionCounter, Parent: parent, Born: t.regionBornClock,
		Class: nir.RegionScope,
	})
	// S3 阶段 2：marker 槽名同样在入栈时分配（与 region 编号同生命周期）。
	// 具名局部变量 → 状态机帧槽，跨挂起点有效。
	t.markSeq++
	slot := fmt.Sprintf("__nsoar_rmark_%d", t.markSeq)
	t.declScopes = append(t.declScopes, declScope{regionID: t.regionCounter, markSlot: slot})
}

// popDeclScope 离开词法作用域，返回该层声明的变量名
func (t *Translator) popDeclScope() []string {
	if len(t.declScopes) == 0 {
		return nil
	}
	top := t.declScopes[len(t.declScopes)-1]
	t.lastPoppedMarkSlot = top.markSlot
	// S6-1：回填该作用域的退出括号编号（区间 [Born, Dies]）。
	if top.regionID > 0 && top.regionID <= len(t.fnRegionPlan) {
		t.regionBornClock++
		t.fnRegionPlan[top.regionID-1].Dies = t.regionBornClock
		t.lastPoppedRegionID = top.regionID
	}
	names := top.names
	t.declScopes = t.declScopes[:len(t.declScopes)-1]
	for _, n := range names {
		delete(t.varRegion, n)
		delete(t.arrayLens, n)
	}
	return names
}

// topMarkSlot 返回栈顶作用域的 marker 变量名（必须在 pop 前读取）。
func (t *Translator) topMarkSlot() string {
	if len(t.declScopes) == 0 {
		return ""
	}
	return t.declScopes[len(t.declScopes)-1].markSlot
}

// pushLexScope 进入词法块：同时建立变量作用域与块级 defer 作用域。
// 变量作用域与 defer 作用域必须严格同层进出（索引对齐），break/continue/return
// 才能按块找到正确范围的 defer。
func (t *Translator) pushLexScope() {
	t.pushDeclScope()
	t.deferStack = append(t.deferStack, nil)
	t.deferDescStack = append(t.deferDescStack, nil)
}

// popLexScope 离开词法块：fallthrough 路径上先执行本块 defer（LIFO），再弹出
// defer/变量作用域。已终结的块（return/break/continue 已发射）不会重复执行。
func (t *Translator) popLexScope(fn *nir.Function, block *nir.BasicBlock) []string {
	t.emitBlockDefers(fn, block)
	if n := len(t.deferStack); n > 0 {
		t.deferStack = t.deferStack[:n-1]
	}
	return t.popDeclScope()
}

// markTopScopeArena 把当前栈顶作用域标记为「含 arena 分量」（SADA 判定）。
// 在声明 arena 数组（AllocRegion）、继承函数调用、任何 arena region 分配
// 消费点、对 arena 数组 push 扩容时调用——纯标量/堆作用域不再发射
// push/pop，热循环零 arena 开销。
// 同时标记 fn 层（declScopes[0]）：闭包体与嵌套层的 arena 分配落在
// 外层帧（闭包体/嵌套层若未 push），fn 层必须知道本函数含 arena 分量。
// 保守传播保证「零漏判」——代价是含 arena 的函数 fn 层恒 push，
// 收益是纯标量函数（如 total 递归 7000 万次）fn 层零调用。
func (t *Translator) markTopScopeArena() {
	if len(t.declScopes) > 0 {
		t.declScopes[len(t.declScopes)-1].arenaNeeded = true
		t.declScopes[0].arenaNeeded = true // fn 层保守传播
	}
}

// topScopeArenaNeeded 返回栈顶作用域是否需要 arena（push 决策；必须在 pop 前读取）
func (t *Translator) topScopeArenaNeeded() bool {
	if t.noRegionMark {
		return false
	}
	if len(t.declScopes) == 0 {
		return false
	}
	top := &t.declScopes[len(t.declScopes)-1]
	// 继承函数的返回值本体生在本层区域内 → 本层不得 push：
	// push 后既不能 pop（会释放返回值），不 pop 又会让 mark 数永久不配对
	// （后续 LIFO pop 会错误回滚调用方活对象）。不 push 则区域并入调用方帧。
	return top.arenaNeeded
}

// emitScopeBeginHead 在块首插入 arena 水位记录（头插——begin 必须先于体内指令执行）。
// arena 由调用方在 popDeclScope 前捕获（SADA）——本函数在 pop 之后调用，
// 不能读栈顶。仅当作用域含 arena 分量时发射。
// 注意：Arena 必须设为 true——codegen 依据该标志决定是否发射 push 调用，
// 漏设会导致 push 被静默吞掉而 ScopeEnd 的 pop 照常发射（push/pop 失衡）。
// emitScopeBeginHead 在给定块头部发射 ScopeBeginInst。
// regionID 是该词法作用域的 region 编译期编号（调用方在 popLexScope 之前
// 用 topScopeRegionID 读取——pop 之后栈顶已不是本层）。
func (t *Translator) emitScopeBeginHead(block *nir.BasicBlock, label string, arena bool, regionID int) {
	if !arena {
		return
	}
	// S3 阶段 2：marker 存进具名局部变量（状态机 → 帧槽，跨挂起点有效）。
	// ValDecl + ScopeBegin 头插：mark 必须先于体内指令执行。
	slot := t.lastPoppedMarkSlot
	insts := make([]nir.Instruction, 0, 2)
	if slot != "" {
		insts = append(insts, &nir.ValDeclInst{Name: slot, Typ: "i64"})
	}
	insts = append(insts, &nir.ScopeBeginInst{Label: label,
		RegionID: regionID, MarkSlot: slot})
	block.Instrs = append(insts, block.Instrs...)
}

// arenaRegionID 把「是否 arena 分配」翻译成 region 编号：
// arena=true → 当前词法作用域 region（>0）；false → 0（静态/堆）。
// MAL §8：指令不再携带独立的 Arena bool，region 编归属即分配策略。
func (t *Translator) arenaRegionID(arena bool) int {
	if !arena || len(t.declScopes) == 0 {
		return 0
	}
	return t.declScopes[len(t.declScopes)-1].regionID
}

// arenaRegionForVar 返回给**已声明变量**扩容时应使用的 region：
// 数组的存储必须与变量同寿命，使用声明作用域的 region；查不到声明
// 记录（形参等）时回退当前作用域。
//
// 注意运行时的 arena 分配只认**栈顶（ambient）region**（RegionID 只选择
// 分配原语，不携带目标 id）。因此目标 region 与当前作用域 region 不一致
// 时不能用 arena 路径——否则本体实际分配进内层 region，块退出即回收，
// 外层变量的句柄悬垂。此时退回堆（0）。
func (t *Translator) arenaRegionForVar(name string, arena bool) int {
	if !arena {
		return 0
	}
	target := 0
	if id, ok := t.varRegionIDs[name]; ok && id > 0 {
		target = id
	} else {
		target = t.arenaRegionID(true)
	}
	return t.ambientArenaRegion(target)
}

// ambientArenaRegion 只有在目标 region 就是当前栈顶 region 时才允许
// 走 arena 分配（运行时分配落在栈顶 region）；否则返回 0（堆）。
func (t *Translator) ambientArenaRegion(target int) int {
	if target <= 0 {
		return 0
	}
	if t.topScopeRegionID() == target {
		return target
	}
	return 0
}

// topScopeRegionID 返回栈顶作用域的 region 编译期编号（必须在 pop 前读取）。
// fn 层编号恒 1；无作用域时返回 0。
func (t *Translator) topScopeRegionID() int {
	if len(t.declScopes) == 0 {
		return 0
	}
	return t.declScopes[len(t.declScopes)-1].regionID
}

// srcRegionOfExpr 取值来源（被读的变量/容器）所在 region 的编译期编号。
//
// 用于 promoteArenaArg 的 SrcRegion：persistelide 要拿它和宿主 region 做
// 「区间包含」证明（§4.2）。字段读取 `n.on_click` / 索引 `arr[i]` 的值来源
// 是**被读对象**的 region，不是当前（可能是更内层的 if/循环分支）作用域的
// region——用 topScopeRegionID 会得到内层 id（如 2），与宿主 1 不相含 →
// 消除失败 → 严格持久化误拒（`msgs.push(n.on_click)` 带载荷枚举 / `arr[0]`
// 这类完全合法的写法）。
// 找不到来源（字面量/调用等）→ 退回 topScopeRegionID（与旧行为一致）。
func (t *Translator) srcRegionOfExpr(e parser.Expr) int {
	switch x := e.(type) {
	case *parser.Identifier:
		if id, ok := t.varRegionIDs[x.Value]; ok && id > 0 {
			return id
		}
		// 非数组局部（值结构体/带载荷枚举等）在 fnVarScope 里登记了「声明作用域 region」，
		// 这也正是它本体所在 region（struct.new 用 arenaRegionID 同源）。
		if id, ok := t.fnVarScope[x.Value]; ok && id > 0 {
			return id
		}
	case *parser.InfixExpr:
		if x.Operator == "." {
			return t.srcRegionOfExpr(x.Left)
		}
	case *parser.IndexExpr:
		return t.srcRegionOfExpr(x.Left)
	}
	return t.topScopeRegionID()
}

// closeScopePush 作用域翻译完成、push 决策定型时调用（必须在 popDeclScope 之前）：
// 若该层发射了 push，回填注册于此层的所有提前退出点（各需多弹一层 mark）。
// 纯编译期回填——运行时只看到 Pops 准确的 region.release 序列。
func (t *Translator) closeScopePush(pushed bool) {
	if len(t.declScopes) == 0 {
		return
	}
	if pushed {
		top := &t.declScopes[len(t.declScopes)-1]
		for _, se := range top.pending {
			se.Pops++
			// 按「内层先关闭」的顺序追加 → 最后一个是最外层的 mark。
			se.MarkSlots = append(se.MarkSlots, top.markSlot)
		}
	}
}

// newScopeEnd 构造**正常路径**退出点（作用域自身结束）：与 closeScopePush
// 不同，这个退出点不经过 pending 回填，Pops 由调用方按本层是否 push 给出。
// pops>0 时带上刚 pop 的作用域的 marker 槽（pop 之后调用）。
func (t *Translator) newScopeEnd(label string, vars []string, pops int) *nir.ScopeEndInst {
	se := &nir.ScopeEndInst{Label: label, Vars: vars, Pops: pops}
	if pops > 0 && t.lastPoppedMarkSlot != "" {
		se.MarkSlots = append(se.MarkSlots, t.lastPoppedMarkSlot)
	}
	return se
}

// registerEarlyExit 把提前退出点（break/continue/return 的 ScopeEnd 占位）注册到
// [floor..栈顶] 的所有仍打开的作用域层。之后每层若定型为 push，
// 该退出点 Pops+1——准确数量在所有层关闭后自动得出。
func (t *Translator) registerEarlyExit(se *nir.ScopeEndInst, floor int) {
	if floor < 0 {
		floor = 0
	}
	for i := floor; i < len(t.declScopes); i++ {
		t.declScopes[i].pending = append(t.declScopes[i].pending, se)
	}
}

// applyDeclOrders 把 recordDecl 登记的词法声明序号回填到 ValDeclInst。
// 只在函数/闭包体翻译结束时调用一次（ValDecl 可能先于 recordDecl 发射）。
func (t *Translator) applyDeclOrders(fn *nir.Function) {
	if fn == nil || len(t.declOrders) == 0 {
		return
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if d, ok := inst.(*nir.ValDeclInst); ok {
				if ord, ok := t.declOrders[d.Name]; ok {
					d.DeclOrder = ord
				}
				// 线性核心元数据（NIR 级证明用）。
				if m := t.varMarker(d.Name); m != nil {
					d.Linear = m.Linear
					d.BorrowSlot = m.BorrowView
					d.NeedsDrop = m.NeedDrop
					d.NoRelease = m.DropType != nil && !semantic.DropTypeNeedsRelease(m.DropType)
					d.ConsumedByMove = m.IsMoved || m.InCalleeRegion() || (m.Captured && !m.NeedDrop)
				}
			}
		}
	}
}

// recordDecl 记录变量声明到当前词法作用域
func (t *Translator) recordDecl(name string) {
	if len(t.declScopes) > 0 {
		scope := &t.declScopes[len(t.declScopes)-1]
		scope.names = append(scope.names, name)
	}
	// §5.3：登记词法声明序号（同一变量只记首次）。
	if t.declOrders != nil && name != "" {
		if _, ok := t.declOrders[name]; !ok {
			t.declOrder++
			t.declOrders[name] = t.declOrder
		}
	}
	// 同步记录到当前循环体（break/continue 时需要知道循环体内声明了哪些变量）
	if len(t.loopBodyVarsStack) > 0 {
		top := len(t.loopBodyVarsStack) - 1
		t.loopBodyVarsStack[top] = append(t.loopBodyVarsStack[top], name)
	}
}

// declCapture 编译器注入块（如 !> 处理块）开始时的声明记录位置。
// 处理块的局部变量属于**处理块自己**的作用域：随块退出释放，不能登记到
// 外层函数/循环体。否则同名局部会共享作用域变量表与栈槽：循环内处理块的
// `val e := ...` 会进 loop_exit 的 vars，循环外另一个处理块的同名 e 又进
// fn_exit，S8 按名字绑定后把上一轮已消费的令牌当成重绑/双放（36 号用例）。
type declCapture struct {
	namesLen int
	loopLen  int
	loopTop  int
}

func (t *Translator) beginDeclCapture() declCapture {
	c := declCapture{namesLen: 0, loopLen: 0, loopTop: -1}
	if len(t.declScopes) > 0 {
		c.namesLen = len(t.declScopes[len(t.declScopes)-1].names)
	}
	if n := len(t.loopBodyVarsStack); n > 0 {
		c.loopTop = n - 1
		c.loopLen = len(t.loopBodyVarsStack[n-1])
	}
	return c
}

// endDeclCapture 摘出注入块内直接声明的变量名，并撤销它们在外层作用域
// 与循环体变量表中的登记（释放点由调用方在块出口发射 ScopeEnd）。
func (t *Translator) endDeclCapture(c declCapture) []string {
	var names []string
	if len(t.declScopes) > 0 {
		scope := &t.declScopes[len(t.declScopes)-1]
		if c.namesLen <= len(scope.names) {
			names = append(names, scope.names[c.namesLen:]...)
			scope.names = scope.names[:c.namesLen]
		}
	}
	if c.loopTop >= 0 && c.loopTop < len(t.loopBodyVarsStack) {
		lb := t.loopBodyVarsStack[c.loopTop]
		if c.loopLen <= len(lb) {
			t.loopBodyVarsStack[c.loopTop] = lb[:c.loopLen]
		}
	}
	for _, n := range names {
		delete(t.varRegion, n)
		delete(t.arrayLens, n)
	}
	return names
}

// noteVarOrigin S6-1：记录变量持有对象的 origin region（区间证明用；
// 纯编译期元数据，运行时零状态）。
//
// 分类保守方向：无法确定来源（参数转手、未知调用结果、借用视图的宿主
// 未知）一律标 Unknown，绝不把「可能静态」的对象标成短命作用域——宿主
// 区间被低估会让包含证明产生假阳性。
func (t *Translator) noteVarOrigin(name *parser.Identifier, init parser.Expr) {
	if name == nil || t.fnVarRegion == nil {
		return
	}
	n := name.Value
	// 声明作用域（S6-3）：借用视图的区间比较用它与宿主 origin。
	if len(t.declScopes) > 0 {
		t.fnVarScope[n] = t.topScopeRegionID()
	}
	// 作用域 arena 分配（数组/Map 字面量）或区域继承函数的返回值：
	// 本体在当前调用点作用域。
	if t.varRegion[n] {
		t.fnVarRegion[n] = t.topScopeRegionID()
		return
	}
	if _, ok := t.arenaDescs[n]; ok {
		t.fnVarRegion[n] = t.topScopeRegionID()
		return
	}
	switch e := init.(type) {
	case *parser.ArrayLit, *parser.MapLit:
		// 非 AllocRegion 的容器走运行时静态 region（allocStatic*）。
		t.fnVarRegion[n] = nir.VarRegionStatic
	case *parser.StructLit:
		if vt, ok := t.varTypes[name.Value]; ok && t.isHandleType(vt) {
			t.fnVarRegion[n] = nir.VarRegionStatic
		} else if t.canStackStruct(name) {
			// 栈本体在 entry alloca，生命周期按函数根区间保守处理。
			if len(t.declScopes) > 0 {
				t.fnVarRegion[n] = t.declScopes[0].regionID
			}
		} else {
			t.fnVarRegion[n] = nir.VarRegionStatic
		}
	case *parser.Identifier:
		if r, ok := t.fnVarRegion[e.Value]; ok {
			t.fnVarRegion[n] = r
		} else {
			t.fnVarRegion[n] = nir.VarRegionUnknown
		}
	case *parser.IndexExpr:
		// 借用视图：origin 跟宿主一致；宿主不是已知变量则未知。
		if base, ok := e.Left.(*parser.Identifier); ok {
			if r, ok2 := t.fnVarRegion[base.Value]; ok2 {
				t.fnVarRegion[n] = r
			} else {
				t.fnVarRegion[n] = nir.VarRegionUnknown
			}
		} else {
			t.fnVarRegion[n] = nir.VarRegionUnknown
		}
	case *parser.InfixExpr:
		// 字段视图 `obj.f`：origin 跟基对象一致；链式/复杂形态保守 Unknown。
		if e.Operator == "." {
			if base, ok := e.Left.(*parser.Identifier); ok {
				if r, ok2 := t.fnVarRegion[base.Value]; ok2 {
					t.fnVarRegion[n] = r
					return
				}
			}
		}
		t.fnVarRegion[n] = nir.VarRegionUnknown
	case *parser.ClosureExpr:
		t.fnVarRegion[n] = nir.VarRegionStatic
	case *parser.CallExpr, *parser.ErrorHandlerExpr, *parser.ScopeExpr:
		// 未登记 arenaDescs 的调用结果：可能是静态新对象，也可能是形参
		// 句柄的转手——无法区分，保守 Unknown。
		t.fnVarRegion[n] = nir.VarRegionUnknown
	case *parser.IntLit, *parser.FloatLit, *parser.StringLit, *parser.BoolLit:
		// 标量/字符串无 region 语义（字符串是 ARC），按静态处理不影响证明。
		t.fnVarRegion[n] = nir.VarRegionStatic
	default:
		// 未知表达式（前缀/二元/切片/枚举构造等）：保守 Unknown。
		t.fnVarRegion[n] = nir.VarRegionUnknown
	}
}

// unionDeclNames 合并当前栈上所有词法作用域声明的变量（去重）
// 用于 return 提前退出时释放所有仍在作用域内的变量
func (t *Translator) unionDeclNames() []string {
	return t.unionDeclNamesFrom(0)
}

// unionDeclNamesFrom 合并 declScopes[floor..] 声明的变量（去重）。
// break 提前退出时从 break 目标所在层开始释放。
func (t *Translator) unionDeclNamesFrom(floor int) []string {
	if floor < 0 {
		floor = 0
	}
	seen := make(map[string]bool)
	var out []string
	for i := floor; i < len(t.declScopes); i++ {
		for _, n := range t.declScopes[i].names {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// setFnReturn 设置函数返回终结指令
// 先插入函数退出作用域标记（携带词法作用域变量表，injector 据此展开 drop）
// ============================================================================
// 字符串引用计数 — retain / release 辅助函数
// 用于实现字符串变量的 ARC 内存管理
// ============================================================================

// multiReturnCallee 在多值解包 `val a, b := f()` 处定位被调具名函数，
// 供翻译器在没有语义层 MultiRetTypes 标注时（包文件体另行解析）回退。
func (t *Translator) multiReturnCallee(call *parser.CallExpr) *nir.Function {
	var name string
	switch f := call.Func.(type) {
	case *parser.Identifier:
		base := f.Value
		if i := strings.Index(base, "<"); i > 0 {
			base = base[:i]
		}
		name = base
	case *parser.InfixExpr:
		if f.Operator != "." {
			return nil
		}
		right, ok := f.Right.(*parser.Identifier)
		if !ok {
			return nil
		}
		// 包限定自由函数：pkg.fn 直接解析。
		if lid, isId := f.Left.(*parser.Identifier); isId &&
			t.loadedPkgNames[lid.Value] {
			name = lid.Value + "." + right.Value
			break
		}
		// 方法调用：按接收者的源码类型解析 `Type.method`（NIR 函数名）。
		if rt := t.inferTypeFromExprWithContext(f.Left); rt != "" {
			base := rt
			if i := strings.Index(base, "<"); i > 0 {
				base = base[:i]
			}
			if k := t.resolveStructKey(base); k != "" {
				name = k + "." + right.Value
			} else {
				name = base + "." + right.Value
			}
		} else {
			name = resolveInfixName(f)
		}
	default:
		return nil
	}
	if name == "" {
		return nil
	}
	return t.module.GetFunction(t.resolveQualifiedFunc(name))
}

// isExprResultValueInit 初始化值来自 if/switch/match/try_scope/错误处理表达式
// 的隐藏结果槽：槽内已经是物化好的独立副本（y> 路径负责克隆/转移），绑定
// 应直接接管——再复制一份会让槽内那份无人释放（fixed_array/17、21、22 实测）。
func isExprResultValueInit(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.MatchStmt, *parser.IfStmt, *parser.SwitchStmt:
		return true
	case *parser.ScopeExpr:
		return x.IsTry
	case *parser.ErrorHandlerExpr:
		return true
	}
	return false
}
