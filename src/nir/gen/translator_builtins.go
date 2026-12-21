package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
	"sort"
	"strings"
)

// addError 添加翻译错误。
// 注意：不得 os.Exit —— `nsoar test` 在同一进程内编译，退出会中断整个测试套件。
// 错误由 Translate 返回给调用方（build/std），由它们统一报告并中止管线。
func (t *Translator) addError(msg string) {
	t.errors = append(t.errors, msg)
}

// registerBuiltinToString 注册内置类型的 toString 方法（自动生成）
func (t *Translator) registerBuiltinToString() {
	// int 类型的 toString（含窄整数：先扩展到 i64）
	t.generateToStringMethod("i64.toString", "i64", "__int_to_string")
	t.generateToStringMethod("int.toString", "i64", "__int_to_string")
	t.generateToStringMethod("i8.toString", "i8", "__int_to_string")
	t.generateToStringMethod("i16.toString", "i16", "__int_to_string")
	t.generateToStringMethod("i32.toString", "i32", "__int_to_string")

	// 128 位整数（D377）：走专用的 128 位转换函数。
	// 不能复用 __int_to_string——它只接受 i64，把 i128 直接传进去会
	// 生成 `tail call void @i128_toString(i128)`（返回值丢失、签名不匹配，
	// LLVM 报 use of undefined value）。
	t.generateToStringMethod("i128.toString", "i128", "__int128_to_string")
	t.generateToStringMethod("u128.toString", "u128", "__uint128_to_string")

	// 无符号整数：无符号格式化，u8/u16/u32 先零扩展到 i64
	t.generateToStringMethod("u64.toString", "u64", "__uint_to_string")
	t.generateToStringMethod("u8.toString", "u8", "__uint_to_string")
	t.generateToStringMethod("u16.toString", "u16", "__uint_to_string")
	t.generateToStringMethod("u32.toString", "u32", "__uint_to_string")

	// float 类型的 toString（f32 先拓宽到 double）
	t.generateToStringMethod("f64.toString", "f64", "__float_to_string")
	t.generateToStringMethod("float.toString", "f64", "__float_to_string")
	t.generateToStringMethod("f32.toString", "f32", "__float_to_string")

	// bool 类型的 toString
	t.generateToStringMethod("i1.toString", "i1", "__bool_to_string")
	t.generateToStringMethod("bool.toString", "i1", "__bool_to_string")

	// string 类型的 toString（直接返回自身）
	t.generateStringToString()
}

// generateToStringMethod 生成内置类型的 toString 方法。
// 运行时转换函数统一接收 i64/double：窄整数先按符号/零扩展，f32 先拓宽到
// double，u64 走无符号格式化（避免 > 2^63 被打印成负数）。
func (t *Translator) generateToStringMethod(name, typeName, convertFunc string) {
	fn := nir.NewFunction(name, "string")
	// 内置 toString 转发器：每个编译单元都会生成一份完全等价的实现
	// （标准库各包独立编译 + 主程序），标 weak 让它们可以共存（D242）。
	fn.Weak = true
	fn.AddParam("self", typeName)
	t.module.AddFunction(fn)

	// 生成函数体：return convertFunc(convert(self))
	block := fn.NewBlock("entry")
	// 使用 ValRefInst 引用 self 参数
	selfRefVRID := t.builder.NewVR()
	selfRefVR := &nir.VirtualRegister{ID: selfRefVRID}
	block.AddInst(&nir.ValRefInst{Result: selfRefVR, Name: "self", Typ: typeName})

	var arg nir.Value = selfRefVR
	switch typeName {
	case "i8", "i16", "i32":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.SExtInst{Result: vr, Val: selfRefVR, To: "i64"})
		arg = vr
	case "u8", "u16", "u32":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ZExtInst{Result: vr, Val: selfRefVR, To: "i64"})
		arg = vr
	case "f32":
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.FPExtInst{Result: vr, Val: selfRefVR, To: "f64"})
		arg = vr
	}

	// 调用转换函数（使用 __ 前缀，让 mapFuncName 自动映射）
	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	block.AddInst(&nir.CallInst{
		Result:  vr,
		Func:    convertFunc,
		Args:    []nir.Value{arg},
		RetType: "string",
		// 运行时转换函数分配新字符串（拥有引用归调用方）。
		StringFresh: true,
	})
	block.SetTerminator(&nir.ReturnInst{Val: vr})
}

// generateStringToString 生成 string 类型的 toString 方法（直接返回自身）
func (t *Translator) generateStringToString() {
	fn := nir.NewFunction("string.toString", "string")
	fn.Weak = true // 与 generateToStringMethod 同理（每编译单元各一份，D242）
	fn.AddParam("self", "string")
	t.module.AddFunction(fn)

	block := fn.NewBlock("entry")
	// 使用 ValRefInst 引用 self 参数，然后 retain 一份交出（统一字符串返回
	// ABI：调用结果归调用方所有；调用点不再额外 retain）。
	selfRefVRID := t.builder.NewVR()
	selfRefVR := &nir.VirtualRegister{ID: selfRefVRID}
	block.AddInst(&nir.ValRefInst{Result: selfRefVR, Name: "self", Typ: "string"})
	t.emitRetain(block, selfRefVR)
	block.SetTerminator(&nir.ReturnInst{Val: selfRefVR})
}

// inferCallReturnType 推断函数调用的返回类型
// resolveQualifiedFunc 把「Struct.Method」/「Fn」解析成模块中真实注册的函数名：
// 包内 impl 方法注册为 pkg.Struct.Method（包函数为 pkg.Fn），而调用点常写短名
// （Semaphore.From / Mutex.Lock）→ 逐个尝试当前包与已加载包前缀。
// 缺这一步时静态/方法调用的返回类型退化为 void，字段存储会引用未定义值。
// fnReturnTypeOf 取模块中已注册函数的返回类型（无此函数返回空串 → 调用方退化处理）
func (t *Translator) fnReturnTypeOf(name string) string {
	if name == "" {
		return ""
	}
	if fn := t.module.GetFunction(name); fn != nil {
		return fn.ReturnType
	}
	return ""
}

// qualifySourceFuncName 把包内短函数名限定为实际注册名。
// 本文件私有函数使用按文件区分的内部唯一名；共享/导出名使用 pkg.name。
func (t *Translator) qualifySourceFuncName(name string) string {
	if t.currentPkg == "" {
		return name
	}
	if t.currentFile != "" && core.IsFilePrivateName(name) {
		cand := core.FilePrivateQualifiedName(t.currentPkg, t.currentFile, name)
		if t.module.GetFunction(cand) != nil {
			return cand
		}
		if _, ok := t.genericFuncs[cand]; ok {
			return cand
		}
	}
	return t.currentPkg + "." + name
}

func (t *Translator) resolveQualifiedFunc(name string) string {
	if name == "" {
		return ""
	}
	if t.module.GetFunction(name) != nil {
		return name
	}
	// 别名导入：alias.Fn / alias.Type.method → pkg.Fn / pkg.Type.method
	if mapped := t.mapPackageAlias(name); mapped != name {
		if t.module.GetFunction(mapped) != nil {
			return mapped
		}
	}
	if t.currentPkg != "" {
		// 本文件私有函数：同名不同文件各有内部唯一符号（05_naming.md §4）
		if t.currentFile != "" && core.IsFilePrivateName(name) {
			cand := core.FilePrivateQualifiedName(t.currentPkg, t.currentFile, name)
			if t.module.GetFunction(cand) != nil {
				return cand
			}
		}
		if cand := t.currentPkg + "." + name; t.module.GetFunction(cand) != nil {
			return cand
		}
	}
	// 主程序（currentPkg 为空）的方法/关联函数定义在 "main" 命名空间
	// （Type.method → main.Type.method），静态调用 Point.New 必须补前缀。
	if t.currentPkg == "" {
		if cand := t.methodPkg() + "." + name; t.module.GetFunction(cand) != nil {
			return cand
		}
	}
	for importPath := range t.loadedPkgs {
		pkg := packageNameFromPath(importPath)
		cand := pkg + "." + name
		if t.module.GetFunction(cand) != nil {
			return cand
		}
	}
	return name
}

// mapPackageAlias 把限定名的首段从可见别名替换为规范包名。
func (t *Translator) mapPackageAlias(name string) string {
	idx := strings.IndexByte(name, '.')
	if idx <= 0 || t.pkgAliasTargets == nil {
		return name
	}
	if canonical, ok := t.pkgAliasTargets[name[:idx]]; ok {
		return canonical + name[idx:]
	}
	return name
}

func (t *Translator) inferCallReturnType(expr *parser.CallExpr) string {
	// 语义层已解析出包限定的方法目标：直接查其签名。
	// 跨包同名类型（net.Conn / tls.Conn）与「本包方法带包前缀」都依赖它，
	// 否则仅凭裸 `Type.method` 查不到 → 返回类型退化成 void（非法 IR）。
	if expr.ResolvedFunc != "" {
		name := expr.ResolvedFunc
		if resolved := t.resolveQualifiedFunc(name); resolved != "" {
			name = resolved
		}
		if fn := t.module.GetFunction(name); fn != nil {
			return fn.ReturnType
		}
	}
	// 枚举变体构造器（D331）：Shape.Circle(3) → 标签结构体类型
	if enumName, _, ok := t.enumCtorOf(expr); ok {
		return enumTaggedTypeName(enumName)
	}
	// 类型别名 / byte、char 转换：返回目标底层 NIR 类型
	if len(expr.Args) == 1 {
		switch f := expr.Func.(type) {
		case *parser.Identifier:
			if dst, ok := t.aliasCastTarget(f.Value); ok {
				return dst
			}
		case *parser.InfixExpr:
			if name, ok := dottedPureName(f); ok {
				if dst, ok := t.aliasCastTarget(name); ok {
					return dst
				}
			}
		}
	}
	// mem.* 内存原语（文档 01_语法/19_unsafe.md §5）：返回类型固定，
	// 且必须在这里返回——否则会落到下面的「方法调用」分支被当成
	// 未知方法（返回 void），导致 alloca void 的非法 IR。
	if prim, isMem := memNamespaceCallNIR(expr); isMem {
		switch prim {
		case "alloc", "zeroed", "realloc":
			return "ptr"
		case "sizeOf":
			return "i64"
		case "addressOf":
			if len(expr.Args) == 1 {
				if at := t.inferTypeFromExprWithContext(expr.Args[0]); at != "" {
					return "ptr_" + at
				}
			}
			return "ptr"
		case "dataOf":
			return "ptr"
		case "stringFrom":
			return "string"
		case "allocString":
			return "string"
		case "loadPtr":
			return "ptr"
		case "loadPtrInvariant":
			return "ptr"
		case "loadI64Invariant":
			return "i64"
		case "intToPtr":
			return "ptr"
		case "ptrToInt":
			return "i64"
		case "atomicLoad", "atomicLoadAcquire", "atomicAdd", "atomicSub", "atomicCas":
			return "i64"
		case "atomicStore", "atomicStoreRelease", "atomicFence":
			return "void"
		case "call":
			// mem.call<R>(...)：返回类型就是显式类型实参 R（文档 §5.6）
			if len(expr.TypeArgs) == 1 {
				return t.nirTypeOfSource(expr.TypeArgs[0])
			}
			return "void"
		default: // free / copy / move / zero
			return "void"
		}
	}

	// 通道构造：元素类型来自当前 val 注解提示，缺省 int64
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if left, lok := infix.Left.(*parser.Identifier); lok && left.Value == "chan" {
			if right, rok := infix.Right.(*parser.Identifier); rok &&
				(right.Value == "new" || right.Value == "new_spsc" || right.Value == "new_unbounded") {
				elem := t.chanElemHint
				if elem == "" {
					elem = "i64"
				}
				return "chan_" + elem
			}
		}
	}
	// Task<T> wait()/cancel()
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			recvType := t.inferTypeFromExprWithContext(infix.Left)
			if strings.HasPrefix(recvType, "task_") {
				if right.Value == "wait" {
					return tupleValueTypeName(strings.TrimPrefix(recvType, "task_"))
				}
				if right.Value == "cancel" {
					return "void"
				}
			}
			if strings.HasPrefix(recvType, "chan_") {
				elem := strings.TrimPrefix(recvType, "chan_")
				switch right.Value {
				case "recv":
					return t.ensureOptionType(elem)
				case "clone":
					return recvType
				case "send", "close":
					return "void"
				}
			}
			// Shared<T>.get()：返回负载的源码类型
			if strings.HasPrefix(recvType, "shared_") && right.Value == "get" {
				return strings.TrimPrefix(recvType, "shared_")
			}
			// 跨边界修饰符
			switch right.Value {
			case "move", "clone":
				if recvType != "" {
					return recvType
				}
			case "share":
				if recvType != "" {
					return "shared_" + strings.TrimPrefix(recvType, "shared_")
				}
			}
		}
	}
	// 一等函数值调用：返回类型来自元素/字段的 fn 类型
	if ft := t.fnValueType(expr.Func); ft != "" {
		return fnReturnType(ft)
	}
	// 获取函数名
	funcName := ""
	if id, ok := expr.Func.(*parser.Identifier); ok {
		// 检查是否是函数指针调用（编译时内联）
		if actualFunc, ok := t.funcPtrMapping[id.Value]; ok {
			if fn := t.module.GetFunction(actualFunc); fn != nil {
				return fn.ReturnType
			}
			return "i64"
		}

		// 检查是否是闭包调用
		if closureFn, ok := t.closureFuncs[id.Value]; ok {
			if fn := t.module.GetFunction(closureFn); fn != nil {
				return fn.ReturnType
			}
			return "i64"
		}

		// 检查是否是函数指针参数调用
		if retType, ok := t.funcPtrRetTypes[id.Value]; ok {
			return retType
		}

		funcName = id.Value
		// 显式类型实参：把 identity<int> 归一化为 identity（规范 §3.4）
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
		if t.currentPkg != "" {
			// extern 例外：符号名即声明名，不能被包限定（否则链接不到）
			if !t.externFuncs[funcName] {
				funcName = t.qualifySourceFuncName(funcName)
			}
		}
	} else if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		// 解析完整的点分隔名称
		// 注意：完整的点分隔名（resolveInfixName）不再直接使用——静态方法分支要先把
		// 类型别名的左侧归一化（别名 → 目标类型）再拼方法名，见下方。
		rightName := ""
		if right, ok := infix.Right.(*parser.Identifier); ok {
			rightName = right.Value
		}

		// 内置数组/Map/字符串方法的返回类型。
		// 必须按**接收者类型**判定，否则用户结构体上同名方法（get/set/len…）
		// 会被误当成内置方法（实测 `Point.get() : int` 被推断成 i8*）。
		recvType := t.inferTypeFromExprWithContext(infix.Left)
		isArr := isArrayNIRType(recvType) || recvType == "array"
		isMap := strings.HasPrefix(recvType, "map")
		isStr := recvType == "string"
		// 裸指针方法（文档 01_语法/19_unsafe.md §4）：ptr<T> 的 NIR 类型是
		// "ptr_<T>"，指针本身恒为一个机器字（i8*），元素类型只决定 load/store。
		isPtr := strings.HasPrefix(recvType, "ptr")
		// ptr.cast<T>()：目标元素类型来自显式类型实参。解析器把 `<T>` 并入
		// 方法名，语义层通常已拆回 expr.TypeArgs——但**包体另行解析**时
		// （translator 对导入包有独立 AST）这里可能仍是合并形态，必须兜底
		// 自行拆分，否则推断落到 void → `alloca void` 非法 IR（D217）。
		castBase, castArgs := rightName, expr.TypeArgs
		if b, ta := parseGenericName(rightName); len(ta) > 0 {
			castBase, castArgs = b, ta
		}
		if castBase == "cast" && isPtr {
			if len(castArgs) == 1 {
				return "ptr_" + t.nirTypeOfSource(castArgs[0])
			}
			return "ptr"
		}
		// 接收者的真实元素类型：`cast<T>()` 是恒等转换，但其**返回类型**是
		// ptr_T，因此链式调用的元素类型必须从 cast 的目标类型取。
		castElemType := recvType
		if castBase == "cast" && isPtr && len(castArgs) == 1 {
			castElemType = "ptr_" + t.nirTypeOfSource(castArgs[0])
		}
		switch rightName {
		case "isNull":
			if isPtr {
				return "bool"
			}
		case "load":
			if isPtr {
				// cast<T>() 链：`p.cast<uint8>().load()` 的接收者表达式类型是
				// ptr_uint8，而不是外层的 ptr（否则变量声明成 i64，与按 i8
				// 读取的指令冲突 → 非法 IR）。
				return ptrNIRElem(castElemType)
			}
		case "store":
			if isPtr {
				return "void"
			}
		case "offset":
			if isPtr {
				return recvType
			}
		}
		// Shared<string>.len()：句柄自动解引用后取字符串长度
		isSharedStr := strings.HasPrefix(recvType, "shared_") &&
			strings.TrimPrefix(recvType, "shared_") == "string"
		// C char*（FFI 回程类型）：.toString() → string；.isNull() → bool
		if recvType == "cstr" {
			switch rightName {
			case "toString":
				return "string"
			case "isNull":
				return "bool"
			}
		}
		// 不透明外部句柄：.isNull() → bool
		if t.externTypeNames[recvType] && rightName == "isNull" {
			return "bool"
		}
		switch rightName {
		case "len":
			if isArr || isMap || isStr || isSharedStr {
				return "i64"
			}
		case "push":
			if isArr {
				return "void"
			}
		case "pop":
			if isArr {
				// 元素类型：[]T → T（数组元素槽统一 8 字节）
				if elem := t.arrayElemTypeOf(infix.Left); elem != "" {
					return elem
				}
				return "i8*"
			}
		case "cap":
			if isArr {
				return "i64"
			}
		case "remove":
			if isArr {
				return "void"
			}
		case "set":
			if isMap {
				return "void"
			}
		case "get":
			if isMap {
				// map[string]V → V；整数值经 PtrToInt 由调用处解释
				if i := strings.Index(recvType, "]"); i >= 0 && i+1 < len(recvType) {
					vt := recvType[i+1:]
					if vt == "i64" {
						return "i64"
					}
					return vt
				}
				return "i8*"
			}
		case "del":
			if isMap {
				return "void"
			}
		case "has":
			if isMap {
				// MapHasInst 产出 i1（运行时 i64 已归一化比较）
				return "bool"
			}
		case "keys":
			if isMap {
				// map[K]V → []K（历史上固定 []string：整数键的 .keys()
				// 被静态推断成 []string，索引得到 string → 类型错误）。
				if strings.HasPrefix(recvType, "map[") {
					if i := strings.Index(recvType, "]"); i > 4 {
						return "[]" + recvType[4:i]
					}
				}
				return "[]string"
			}
		case "values":
			if isMap {
				// map[K]V → []V（此前固定 []int，字符串值数组按 i64 读 → 悬垂指针）
				if i := strings.Index(recvType, "]"); i >= 0 && i+1 < len(recvType) {
					return "[]" + recvType[i+1:]
				}
				return "[]i64"
			}
		}

		// 解析左侧名称
		leftName := ""
		if leftID, ok := infix.Left.(*parser.Identifier); ok {
			leftName = leftID.Value
		} else if leftInfix, ok := infix.Left.(*parser.InfixExpr); ok && leftInfix.Operator == "." {
			leftName = resolveInfixName(leftInfix)
		}

		// 链式接收者（self.count.FetchAdd(...) / self.sem.Release()）：
		// 左侧不是简单变量 → 用推断出的接收者类型解析方法名。
		// 缺这一步时返回类型退化为 void（字段/临时变量被推断成 void 类型）。
		chainRecvType := ""
		if _, ok := t.varTypes[leftName]; !ok {
			if rt := t.inferTypeFromExprWithContext(infix.Left); rt != "" {
				rt = strings.TrimPrefix(rt, "shared_")
				// 枚举也支持 impl 方法（`impl Dir { fn self isUp() }`），
				// 它的变体表登记在 structFieldIndices 而不是 structFields，
				// 因此这里必须同时认枚举（否则返回类型退化成 void）。
				// 带载荷枚举的 NIR 类型是 `Xxx_tagged`，需还原成源码枚举名。
				if en := t.enumNameFromNIRType(rt); en != "" {
					chainRecvType = en
				} else if k := t.resolveStructKey(rt); k != "" {
					// 泛型实例的名字写法可能与登记键不同（D377），用归一后的键
					chainRecvType = k
				}
			}
		}
		if chainRecvType != "" {
			// 链式接收者也可以是泛型实例（字段访问等，如 `nested.value.show()`）：
			// 特化函数名是 `Box_i64.show`，不是源码名 `Box<i64>.show` —— 直接
			// resolveQualifiedFunc 会落空 → 返回类型退化成 ""（调用方按 i64
			// 处理，`fmt.Println(nested.value.show())` 会把字符串指针当整数打印）。
			if baseName, typeArgs := parseGenericName(chainRecvType); len(typeArgs) > 0 {
				specializedName := baseName + "_" + t.genericInstanceSuffix(typeArgs)
				funcName = specializedName + "." + rightName
				if t.module.GetFunction(funcName) == nil {
					t.specializeStruct(baseName, typeArgs)
					t.specializeGenericImplMethod(baseName, typeArgs, rightName)
				}
				// 走与普通路径相同的包限定回退
				if t.module.GetFunction(funcName) == nil {
					if q := t.methodPkg() + "." + funcName; t.module.GetFunction(q) != nil {
						funcName = q
					}
				}
				return t.fnReturnTypeOf(funcName)
			}
			return t.fnReturnTypeOf(t.resolveQualifiedFunc(chainRecvType + "." + rightName))
		}

		// 方法调用：从变量类型推断函数名
		if varType, ok := t.varTypes[leftName]; ok {
			// 枚举变量：NIR 类型是 i64/_tagged，方法名必须用源码枚举名解析
			if en := t.enumNameOfVar(leftName); en != "" {
				varType = en
			}
			funcName = varType + "." + rightName
			// 检查是否是泛型类型的方法调用
			baseName, typeArgs := parseGenericName(varType)
			if len(typeArgs) > 0 {
				// 构建特化函数名
				specializedName := baseName + "_" + t.genericInstanceSuffix(typeArgs)
				funcName = specializedName + "." + rightName
				// 确保特化函数存在
				if t.module.GetFunction(funcName) == nil {
					t.specializeStruct(baseName, typeArgs)
					t.specializeGenericImplMethod(baseName, typeArgs, rightName)
				}
			}
			// 如果简单名称不存在，尝试包限定名称
			if t.module.GetFunction(funcName) == nil {
				if q := t.methodPkg() + "." + funcName; t.module.GetFunction(q) != nil {
					funcName = q
				}
			}
			if t.module.GetFunction(funcName) == nil {
				for importPath := range t.loadedPkgs {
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
		} else {
			// 检查是否是泛型类型的静态方法调用
			//
			// 类型别名：`type Color nested.Color` 后 `pk.Color.RGB(...)`
			// 的方法登记在**目标类型**上（`nested.Color.RGB`）。用别名拼
			// `pk.Color.RGB` 查不到 → 返回类型退化成 void（非法 IR）。
			// 与 translateCall 的静态方法分支同源：先归一别名。
			staticType := leftName
			if mapped, ok := t.typeNames[leftName]; ok && mapped != "" && mapped != leftName {
				staticType = mapped
			}
			baseName, typeArgs := parseGenericName(staticType)
			if len(typeArgs) > 0 {
				specializedName := baseName + "_" + t.genericInstanceSuffix(typeArgs)
				funcName = specializedName + "." + rightName
				// 确保特化函数存在
				if t.module.GetFunction(funcName) == nil {
					t.specializeStruct(baseName, typeArgs)
					t.specializeGenericImplMethod(baseName, typeArgs, rightName)
				}
			} else {
				funcName = t.resolveQualifiedFunc(staticType + "." + rightName)
			}
		}
	}

	// 从 NIR 模块查找函数返回类型
	if funcName != "" {
		if fn := t.module.GetFunction(funcName); fn != nil {
			return fn.ReturnType
		}
		// 别名导入的泛型函数（g.Make）：归一化为规范名后才能命中 genericFuncs
		if mapped := t.mapPackageAlias(funcName); mapped != funcName {
			if _, ok := t.genericFuncs[mapped]; ok {
				funcName = mapped
			}
		}
		// 包限定 + 显式类型实参 `lib.Wrap<i64>(...)`：funcName 可能仍带 `<...>`，
		// 登记名是 `lib.Wrap`。剥掉后查泛型定义，并把实参并入 expr.TypeArgs（D380）。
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
		// 泛型函数：定位精确的特化版本（泛型函数本身不注册到模块）
		if genericDef, isGeneric := t.genericFuncs[funcName]; isGeneric {
			var typeArgs []string
			if len(expr.TypeArgs) > 0 && len(expr.TypeArgs) == len(genericDef.TypeParams) {
				typeArgs = make([]string, len(expr.TypeArgs))
				for i, a := range expr.TypeArgs {
					typeArgs[i] = t.nirTypeOfSource(t.genericSourceArg(a))
				}
			} else {
				typeArgs = t.inferTypeArgs(genericDef, expr)
			}
			specializedName := genericDef.Name.Value
			for _, arg := range typeArgs {
				specializedName += "_" + arg
			}
			if fn := t.module.GetFunction(specializedName); fn != nil {
				return fn.ReturnType
			}
			// 特化函数尚未生成（本调用稍后才触发单态化）：按类型实参
			// 确定性替换返回类型。不能回退到「任意同名前缀的特化版本」——
			// map 迭代顺序会让 `identity<T>` 在 string 实例中被推断成
			// i64 版本的返回类型（变量栈槽类型错误，链接失败/堆损坏）。
			if len(genericDef.ReturnTypes) > 0 {
				sourceMap := make(map[string]string, len(genericDef.TypeParams))
				for i, tp := range genericDef.TypeParams {
					if tp.Name != nil && i < len(typeArgs) {
						sourceMap[tp.Name.Value] = t.sourceTypeName(typeArgs[i])
					}
				}
				if sub := substituteTypeParams(genericDef.ReturnTypes[0].Value, sourceMap); sub != "" {
					return t.nirTypeOfSource(sub)
				}
			}
		}
	}

	// 默认返回 void
	return "void"
}

// translateArrayLit 翻译数组字面量
func (t *Translator) translateArrayLit(fn *nir.Function, block *nir.BasicBlock, expr *parser.ArrayLit) nir.Value {
	// 区域继承函数里的数组字面量同样归本函数 arena（见 translateStructLit
	// 的说明：`S{ xs: [] }` 的字段数组原先落静态 region → 泄漏）。
	if t.curFnInherited {
		t.pendingArena = true
	}
	// 声明位置的目标元素类型（val xs []int8 = [...]）优先；
	// 字面量自身没有独立类型，元素按声明类型解释。
	elemHint := t.arrayElemHint
	t.arrayElemHint = "" // 嵌套数组仍按自身元素推断
	// 推断元素类型
	elemType := "i64"
	if elemHint != "" {
		elemType = elemHint
	} else if len(expr.Elems) > 0 {
		if inferred := t.inferTypeFromExprWithContext(expr.Elems[0]); inferred != "" && inferred != "void" {
			elemType = inferred
		} else if ct, ok := t.enumCtorConcreteNIRType(expr.Elems[0]); ok {
			// 泛型枚举构造元素（D381）：`[Box.Wrap(1), Box.Empty]` 的
			// `Box.Wrap(1)` 脱离 hint 无类型 → 从变体载荷反解实例类型。
			elemType = ct
			t.ensureOptionType(elemType)
		}
	} else if expr.TypeHint != nil {
		// 空数组的类型提示: []int{} / []string{}
		hint := expr.TypeHint.Value
		if mapped, ok := t.typeNames[hint]; ok {
			hint = mapped
		}
		elemType = hint
	}

	// 创建数组（pendingArena：非逃逸局部 → 作用域 arena 分配）
	sizeVal := &nir.ConstInt{Val: int64(len(expr.Elems))}
	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	block.AddInst(&nir.ArrNewInst{Result: vr, ElemType: elemType, Size: sizeVal, RegionID: t.arenaRegionID(t.pendingArena)})
	t.pendingArena = false

	// 逐个设置元素
	for i, elem := range expr.Elems {
		// 元素是泛型枚举构造时，按元素类型设 hint（D381）
		savedElemEnumHint := t.enumInstanceHint
		if b, _, isGen := enumGenericHintFor(elemType); isGen {
			if _, isTmpl := t.genericEnums[t.resolveGenericEnumBase(b)]; isTmpl {
				t.enumInstanceHint = elemType
			}
		}
		// 元素是 Option 类型时，为 Option.None 提供元素类型（D381）：
		// `[]Option<Box<i64>>{..., Option.None}` 的 None 需要 elemHint。
		savedElemOptHint := t.optionElemHint
		savedElemOptSrcHint := t.optionElemSrcHint
		// 128 位元素：常量算术按元素类型计算（`[]i128 = [maxi64 + 1]`）。
		savedIntHint := t.intExprHint
		if elemType == "i128" || elemType == "u128" {
			t.intExprHint = elemType
		}
		if strings.HasPrefix(elemType, "Option_") {
			t.optionElemHint = optionElemNIRType(elemType)
			// elemType 是 NIR 名 `Option_Box<i64>`，元素源码名取 `Option_` 之后。
			if b, a := parseGenericName(elemType); b == "Option" && len(a) == 1 {
				t.optionElemSrcHint = a[0]
			} else if rest := strings.TrimPrefix(elemType, "Option_"); rest != elemType && strings.Contains(rest, "<") {
				t.optionElemSrcHint = rest
			}
		}
		// 内联值结构体元素字面量：栈上构造源本体，ArrSet 的字段级 inlinecopy
		// 复制后由这里释放源本体的字段引用（本体随帧消失）。堆源本体会在
		// 复制后无人释放（struct/35、fixed_array/23 实测）。
		var elemVal nir.Value
		stackedElem := false
		if sl, ok := elem.(*parser.StructLit); ok {
			if _, inline := t.valueStructSize(elemType); inline && !t.isHandleType(elemType) {
				if v := t.translateStructLitStack(fn, block, sl); v != nil {
					elemVal = v
					stackedElem = true
				}
			}
		}
		if elemVal == nil {
			elemVal = t.retainExprValue(fn, block, elem) // 字符串别名自动 retain
		}
		t.enumInstanceHint = savedElemEnumHint
		t.optionElemHint = savedElemOptHint
		t.optionElemSrcHint = savedElemOptSrcHint
		t.intExprHint = savedIntHint
		// if/switch/match 表达式在合流块产值：元素写入必须发射到合流块
		block = t.consumeMergeBlock(block)
		// 借用视图作为数组元素：槽位持有独立所有权，必须先物化副本
		// （`[b.xs]` / match 绑定变量等）。已复制则跳过后续晋升/复制。
		prevElem := elemVal
		elemVal = t.emitViewCopyIfNeeded(block, elem, elemVal)
		elemCopied := elemVal != prevElem
		// arena 值进入容器：自动晋升为堆副本（容器析构会 free 元素本体）
		promoted := false
		if !elemCopied {
			promotedVal, did := t.promoteArenaArg(fn, block, elem, elemVal, nir.PromoteStore)
			if did {
				elemVal = promotedVal
				promoted = true
			}
		}
		// 定长数组元素值语义：数组中每个槽持有独立副本
		if !promoted && !elemCopied {
			if _, fixed := fixedArrayNIRLen(elemType); fixed && !t.isFreshFixedArrayExpr(elem) {
				elemVal = t.cloneFixedArrayValue(block, elemVal, elemType)
			}
		}
		// 窄整数元素按 8 字节槽存储：先扩展到 i64（读取时按 ElemType 截取）。
		// 字面量本身已是 i64；变量则做符号/零扩展，避免 i8 槽写入越界。
		if n, ok := parseNirNumeric(elemType); ok && !n.isFloat && n.bits < 64 {
			elemVal = t.coerceNumeric(block, elemVal,
				t.inferTypeFromExprWithContext(elem), "i64")
		}
		// 128 位元素：窄值必须扩到 i128/u128（裸字面量 1 写入 i128 槽
		// 若不扩展，高半字是未初始化内存）。常量算术已按元素类型计算时
		// （constExprTyp）跳过二次转换。
		if elemType == "i128" || elemType == "u128" {
			srcT := t.inferTypeFromExprWithContext(elem)
			if forced := t.constExprTyp; forced != "" {
				if forced == elemType {
					srcT = elemType
				}
				t.constExprTyp = ""
			}
			elemVal = t.coerceNumeric(block, elemVal, srcT, elemType)
		}
		idxVal := &nir.ConstInt{Val: int64(i)}
		block.AddInst(&nir.ArrSetInst{Arr: vr, Index: idxVal, Val: elemVal, ElemType: elemType,
			// 字面量填充：下标由 for i < len(elems) 控制，编译期可证。
			BoundsProven: true})
		if stackedElem {
			t.emitReleaseDesc(block, elemVal, "", t.cloneTypeFor(elemType))
		}
	}

	return vr
}

// translateMapLit 翻译 Map 字面量
func (t *Translator) translateMapLit(fn *nir.Function, block *nir.BasicBlock, expr *parser.MapLit) nir.Value {
	// 推断键值类型。值类型优先用声明标注；字面量没有标注时由首个值
	// 表达式推断——内联值结构体的节点值槽宽/写入语义都依赖精确类型。
	keyType := "string"
	mapValHint := t.mapValueHint
	valType := mapValHint
	keyHint := t.mapKeyHint
	t.mapValueHint = ""
	t.mapKeyHint = ""
	// 键类型优先级：声明标注 > 字面量首键推断 > 默认 string。
	// 标注必须优先：`map[i8]i8 = {2: 3}` 的首键默认推断是 i64，若用它覆盖
	// 标注，运行时会按错误键宽建 Map（B 常量窄化依赖这里）。
	if keyHint != "" {
		keyType = keyHint
	} else if len(expr.Keys) > 0 {
		if inferred := inferTypeFromExpr(expr.Keys[0]); inferred != "" {
			keyType = inferred
		}
	}
	if valType == "" && len(expr.Vals) > 0 {
		if inferred := t.inferTypeFromExprWithContext(expr.Vals[0]); inferred != "" && inferred != "void" {
			valType = inferred
			mapValHint = inferred
		}
	}
	if valType == "" {
		valType = "i8*"
	}

	// 创建 Map
	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	block.AddInst(&nir.MapNewInst{Result: vr, KeyType: keyType, ValType: valType})

	// 值位置的泛型枚举上下文推断（D381）：`{"a": Box.Wrap(1)}` 的值类型
	// 无 hint，从变体载荷反解实例类型，元素翻译时设 enumInstanceHint。
	valEnumHint := ""
	if len(expr.Vals) > 0 {
		if vt := t.inferTypeFromExprWithContext(expr.Vals[0]); vt == "" || vt == "void" {
			if ct, ok := t.enumCtorConcreteNIRType(expr.Vals[0]); ok {
				valEnumHint = ct
			}
		}
	}

	// 逐个设置键值对
	for i := range expr.Keys {
		keyVal := t.translateExpr(fn, block, expr.Keys[i])
		// 键可能是 if/switch/match 表达式：后续求值必须接到合流块
		block = t.consumeMergeBlock(block)
		savedMapEnumHint := t.enumInstanceHint
		if b, _, isGen := enumGenericHintFor(valEnumHint); isGen {
			if _, isTmpl := t.genericEnums[t.resolveGenericEnumBase(b)]; isTmpl {
				t.enumInstanceHint = valEnumHint
			}
		}
		valVal := t.retainExprValue(fn, block, expr.Vals[i]) // 字符串别名自动 retain
		t.enumInstanceHint = savedMapEnumHint
		block = t.consumeMergeBlock(block)
		// 借用视图作为 Map 值：Map 持有独立所有权，必须先物化副本
		// （`{"k": b.xs}` / match 绑定变量等），否则与宿主共享同一堆对象。
		prevVal := valVal
		valVal = t.emitViewCopyIfNeeded(block, expr.Vals[i], valVal)
		valCopied := valVal != prevVal
		// arena 值进入 Map：自动晋升为堆副本（Map 析构会 free 值本体）
		promoted := false
		if !valCopied {
			promotedVal, did := t.promoteArenaArg(fn, block, expr.Vals[i], valVal, nir.PromoteStore)
			if did {
				valVal = promotedVal
				promoted = true
			}
		}
		// 定长数组值语义：Map 持有独立副本，源变量保持可用
		if srcType := t.inferTypeFromExprWithContext(expr.Vals[i]); !promoted && !valCopied {
			if _, fixed := fixedArrayNIRLen(srcType); fixed && !t.isFreshFixedArrayExpr(expr.Vals[i]) {
				valVal = t.cloneFixedArrayValue(block, valVal, srcType)
			}
		}
		// Map 运行时按 long long 存值：窄整数先符号/零扩展到 i64
		//（读取时按 Map 声明的值类型截取回窄类型）。
		if n, ok := parseNirNumeric(mapValHint); ok && !n.isFloat && n.bits < 64 {
			valVal = t.coerceNumeric(block, valVal,
				t.inferTypeFromExprWithContext(expr.Vals[i]), "i64")
		}
		// desc 化写入：字面量重复键时释放旧值（惰性 'i' 跳过）
		// keyType 已经是键类型（不是 `map[K]V` 整体串），直接取单态化后缀。
		t.emitMapSetDesc(block, vr, keyVal, valVal, keyType, mapValHint, t.isFreshStructExpr(expr.Vals[i]))
		// 新建字符串键（拼接/调用结果）由 Map 内部拷贝/retain 一份，调用方
		// 这份临时引用在写入后释放（否则每次 `{k(): 1}` 泄漏一个键串）。
		t.disposeFreshStringKey(block, expr.Keys[i], keyVal)
	}

	return vr
}

// translateStructLit 翻译结构体字面量
func (t *Translator) translateStructLit(fn *nir.Function, block *nir.BasicBlock, expr *parser.StructLit) nir.Value {
	lookupName := t.structLitLookupName(expr)
	// 区域继承函数里的字面量本体生在本函数 arena 帧（随返回值 transfer
	// 移交调用方，调用方作用域回收）。此前只给「return 字面量」置
	// pendingArena：`val mut s := S{ xs: [] }` 这种局部结构体走静态 region，
	// 而语义层把继承函数的局部值当「区域继承值」不生成 drop → 本体与字段
	// 容器全部泄漏（实测每轮 3 个静态对象，simple struct-return 探针）。
	if t.curFnInherited {
		t.pendingArena = true
	}
	// 创建结构体（仅分配内存，Fields 仅用于确定字段数量）
	// pendingArena：区域继承场景（return 字面量）→ 作用域 arena 分配
	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	// 大小必须按**声明字段数**（与 drop desc / 字段索引一致），不能按字面量
	// 提供的字段数。`Node { name: "a" }` 只给了 1 个字段，但 Node 声明了
	// name/kids 两个槽；按 1 个分配会让 `kids` 写到对象外（堆越界，实测
	// 段错误/字段静默丢失）。
	fieldCount := len(expr.Fields)
	if idx, ok := t.structFieldIndices[lookupName]; ok && len(idx) > 0 {
		if len(idx) > fieldCount {
			fieldCount = len(idx)
		}
	}
	nilFields := make([]nir.Value, fieldCount)
	// 字段类型表：结构体本体大小 = Σ SlotBytes(字段类型)（D378）。
	// 含 128 位字段时不再是「字段数 × 8」，必须按真实槽宽分配。
	fieldTypes := make([]string, fieldCount)
	if fields, ok := t.structFields[lookupName]; ok {
		indices := t.structFieldIndices[lookupName]
		for name, ft := range fields {
			if idx, ok := indices[name]; ok && idx < fieldCount {
				fieldTypes[idx] = ft
			}
		}
	}
	// 全部声明字段都被显式提供 → 后续 struct.set 会写满整块，
	// 分配阶段不必清零（省掉每对象一次 memZero）。
	// expr.Fields 是 map[string]Expr（按字段名去重），因此长度即可比较。
	allSet := fieldCount > 0 && len(expr.Fields) >= fieldCount
	block.AddInst(&nir.StructNewInst{Result: vr, Name: lookupName, Fields: nilFields,
		FieldTypes: fieldTypes, RegionID: t.arenaRegionID(t.pendingArena), AllFieldsSet: allSet})
	t.pendingArena = false

	v := t.structLitSets(fn, block, expr, lookupName, vr)
	t.lastValueNIRType = lookupName
	return v
}

// structLitLookupName 计算字段查找名（含泛型特化副作用：specializeStruct）
func (t *Translator) structLitLookupName(expr *parser.StructLit) string {
	structName := ""
	if expr.Name != nil {
		structName = expr.Name.Value
	}

	lookupName := structName
	// 包限定/别名限定结构体字面量：pkg.Point / alias.Point / P → 短类型名
	//（结构体字段表按短名登记；跨包同名短类型是既有设计风险）。
	// 别名（type P Point）也必须映射，否则字段索引全为 0 → 字段互相覆盖。
	if !strings.Contains(structName, "<") {
		if mapped, ok := t.typeNames[structName]; ok && mapped != structName {
			if _, isStruct := t.structFields[mapped]; isStruct {
				structName = mapped
				lookupName = mapped
			}
		}
	}
	baseName, typeArgs := parseGenericName(structName)
	if len(typeArgs) > 0 {
		// 如果在特化函数体内，替换类型参数
		if t.currentTypeParams != nil {
			for i, arg := range typeArgs {
				if concrete, ok := t.currentTypeParams[arg]; ok {
					typeArgs[i] = concrete
				}
			}
		}
		// 跨包泛型：短名（包体内 `Box<T>`）须按当前包解析为规范键 `lib.Box`，
		// 使字段表/规范名与 specializeStruct 内的登记一致。
		baseName = t.resolveGenericBase(baseName)
		// 特化泛型结构体，使用源码规范名查找字段（与值类型推断一致）
		t.specializeStruct(baseName, typeArgs)
		lookupName = t.genericCanonicalName(baseName, typeArgs)
		// 旁路记录实例名：泛型 Body AST 被各单态化版本共享，不能改写 expr.Name
		if expr.Name != nil {
			t.structLitTypeNames[expr] = lookupName
		}
		return lookupName
	}
	// 类型推断形式：`Box { value: 42 }`（规范 §4.2/§4.3）。
	// 特化上下文（currentTypeParams 非空）同样适用：字段值类型可能就是
	// 类型参数（`Box { value: x }`），genericSourceArg 会按当前绑定解析。
	if genericDef, ok := t.genericStructs[t.resolveGenericBase(structName)]; ok {
		resolvedName := t.resolveGenericBase(structName)
		if args, ok := t.inferStructLiteralTypeArgs(genericDef, expr); ok {
			t.specializeStruct(resolvedName, args)
			lookupName = t.genericCanonicalName(resolvedName, args)
			if expr.Name != nil {
				t.structLitTypeNames[expr] = lookupName
			}
			return lookupName
		}
	}
	return lookupName
}

// structLitSets 为结构体 VR 生成逐字段 StructSetInst（字符串别名自动 retain）
// structFieldSourceType 返回结构体字段的**源码类型名**（去掉 `_tagged` 后缀），
// 供泛型枚举字段值的上下文推断（D381）。字段表存的是 NIR 类型（`Box<i64>_tagged`），
// 这里还原成源码名 `Box<i64>`。
func (t *Translator) structFieldSourceType(structName, field string) string {
	fields, ok := t.structFields[structName]
	if !ok {
		return ""
	}
	ft, ok := fields[field]
	if !ok {
		return ""
	}
	// 泛型枚举字段的 NIR 类型直接就是源码名（`Box<i64>`），原样返回；
	// 若带 `_tagged` 后缀则去掉。
	if strings.HasSuffix(ft, "_tagged") {
		return strings.TrimSuffix(ft, "_tagged")
	}
	if strings.Contains(ft, "<") {
		return ft
	}
	return ""
}

func (t *Translator) structLitSets(fn *nir.Function, block *nir.BasicBlock, expr *parser.StructLit, lookupName string, vr nir.Value) nir.Value {
	// 按结构体声明顺序发射（map 迭代顺序随机 → 生成代码不可复现；
	// 字段求值顺序也随之确定）
	names := make([]string, 0, len(expr.Fields))
	for name := range expr.Fields {
		names = append(names, name)
	}
	indices := t.structFieldIndices[lookupName]
	sort.Slice(names, func(i, j int) bool {
		ii, iok := indices[names[i]]
		jj, jok := indices[names[j]]
		if iok != jok {
			return iok // 已知索引的字段在前
		}
		if ii != jj {
			return ii < jj
		}
		return names[i] < names[j]
	})
	// 未提供的字段：堆分配已经 memzero（标量/字符串/容器零值安全），
	// 但**带载荷枚举**是堆指针，nil 不是合法零值（match 要读 tag）——
	// 必须显式构造首变体的零值块（D331）。
	fields := t.structFields[lookupName]
	for fieldName, idx := range indices {
		if _, provided := expr.Fields[fieldName]; provided {
			continue
		}
		ft := fields[fieldName]
		if !t.isPayloadEnumTagged(ft) {
			continue
		}
		if zv := t.zeroNIRValue(block, ft); zv != nil {
			// 普通结构体的枚举字段补齐零值：字段偏移按普通结构体前缀和。
			block.AddInst(&nir.StructSetInst{
				Obj: vr, ObjType: lookupName, Field: fieldName, Val: zv, FieldType: ft, FieldIndex: idx,
				FieldOffset: t.structFieldOffset(lookupName, fieldName),
			})
		}
	}
	for _, fieldName := range names {
		valExpr := expr.Fields[fieldName]
		// 字段类型先解析：空数组/空 Map 字面量没有自身元素信息，必须由
		// 字段声明类型提供（`Parser { prog: [] }` 的 prog 是 []Inst）。
		fieldType := "i64"
		fieldIndex := 0
		if fields, ok := t.structFields[lookupName]; ok {
			if ft, ok := fields[fieldName]; ok {
				fieldType = ft
			}
		}
		if indices, ok := t.structFieldIndices[lookupName]; ok {
			if idx, ok := indices[fieldName]; ok {
				fieldIndex = idx
			}
		}
		// 字段值位置的泛型枚举上下文推断（D381）：`Holder { b: Box.Wrap(77) }`
		// 的字段类型是 `Box<i64>`，据此设 enumInstanceHint，否则 `Box.Wrap`
		// 退化成字段访问/普通调用。字段类型取源码泛型枚举名（含 `<`）。
		savedFieldHint := t.enumInstanceHint
		if ft := t.structFieldSourceType(lookupName, fieldName); ft != "" {
			if b, _, isGen := enumGenericHintFor(ft); isGen {
				if _, isTmpl := t.genericEnums[t.resolveGenericEnumBase(b)]; isTmpl {
					t.enumInstanceHint = ft
				}
			}
		}
		// 容器字面量 hint：空 `[]` / `map {}` 按字段类型定型。
		savedArrayHint := t.arrayElemHint
		savedMapHint := t.mapValueHint
		savedMapKeyHint := t.mapKeyHint
		savedIntHint := t.intExprHint
		t.arrayElemHint = ""
		t.mapValueHint = ""
		t.mapKeyHint = ""
		// 128 位字段：常量值按字段类型计算（`S { v: maxi64 + 1 }`）。
		if (fieldType == "i128" || fieldType == "u128") && isConstIntExpr(valExpr) {
			t.intExprHint = fieldType
		}
		t.constExprTyp = ""
		if isArrayNIRType(fieldType) {
			t.arrayElemHint = arrayElemNIRType(fieldType)
		} else if strings.HasPrefix(fieldType, "map[") {
			kt, vt := splitMapNIRType(fieldType)
			t.mapKeyHint = kt
			t.mapValueHint = vt
		}
		// 内联值结构体字段的字面量：直接在**栈**上构造源本体。父字段槽
		// 会按字段级 inlinecopy 复制（ARC 感知），源本体只需在本次写入期间
		// 有效。走堆 struct.new 会让源本体被复制后无人释放（每构造一次
		// 泄漏一份 Box/Inner 本体：memory/22、struct/09 实测）。
		var val nir.Value
		stackedField := false
		if sl, ok := valExpr.(*parser.StructLit); ok {
			if _, inline := t.valueStructSize(fieldType); inline && !t.isHandleType(fieldType) {
				if v := t.translateStructLitStack(fn, block, sl); v != nil {
					val = v
					stackedField = true
				}
			}
		}
		if val == nil {
			val = t.retainExprValue(fn, block, valExpr) // 字符串别名自动 retain
		}
		t.arrayElemHint = savedArrayHint
		t.mapValueHint = savedMapHint
		t.mapKeyHint = savedMapKeyHint
		t.enumInstanceHint = savedFieldHint
		t.intExprHint = savedIntHint
		// if/switch/match 表达式在合流块产值：字段写入必须发射到合流块
		block = t.consumeMergeBlock(block)
		// 线性核心：视图作为结构体字段值 → 物化独立副本。
		val = t.emitViewCopyIfNeeded(block, valExpr, val)
		// arena 值写入结构体字段：自动晋升为堆副本（结构体析构会 free 字段本体）
		promotedVal, promoted := t.promoteArenaArg(fn, block, valExpr, val, nir.PromoteStore)
		if promoted {
			val = promotedVal
		}
		// 定长数组字段值语义：源变量仍可用，字段必须持有独立副本
		// （字面量/按值返回的调用结果已是新副本，可转移所有权）。
		if _, fixed := fixedArrayNIRLen(fieldType); fixed && !promoted && !t.isFreshFixedArrayExpr(valExpr) {
			val = t.cloneFixedArrayValue(block, val, fieldType)
		}
		// **值类型结构体字段值语义：源变量仍可用，字段必须持有独立副本**。
		//
		// `Tok { pos: pos }` 里 pos 是值类型结构体（字段全标量或仅含 string
		// 这类 ARC 值）。规范（05_内存管理 §2.1）要求复制——字段里那份与源
		// 变量互不影响。只拷指针会让 Tok.pos 与源变量共享本体：源作用域结束
		// 后 Tok.pos 悬垂（memory/56 实测读到 140704306896178 这类复用栈槽）。
		//
		// 字面量/调用结果已是新建对象，直接转移。移动类型结构体字段按 move
		// 语义（所有权转移，源在语义层已被标 moved）不克隆。
		if _, isStruct := t.structFields[fieldType]; isStruct && !t.isMoveStructNIR(fieldType) &&
			!promoted && !t.isFreshStructExpr(valExpr) {
			if dt := t.cloneTypeFor(fieldType); !descIsLazy(dt) {
				val = t.emitArenaClone(block, val, arenaDesc{Type: dt})
			}
		}
		// 未定型字面量按字段类型窄化（语义层已做可表示性检查）；
		// 同时覆盖数值拓宽/浮点转换。
		val = t.coerceReturnOrArg(block, val, valExpr, fieldType)
		// Option<T> 本体可能在调用帧里（D266 无分配）：装进容器字段必须深拷贝成
		// 堆块，否则容器析构会在栈地址上 free，且帧被下次 recv 复用时字段被改写（D299）
		val = t.cloneBoolBodyForContainer(block, val, fieldType, !t.isFreshStructExpr(valExpr))
		block.AddInst(&nir.StructSetInst{Obj: vr, ObjType: lookupName, Field: fieldName, Val: val, FieldType: fieldType,
			FieldDrop: t.cloneTypeFor(fieldType), FieldIndex: fieldIndex,
			FieldOffset: t.structFieldOffset(lookupName, fieldName)})
		// 栈本体源：字段已被 inlinecopy 复制（ARC retain）→ 释放源本体里
		// 我们持有的那份字段引用（本体随帧消失，不能 free）。
		if stackedField {
			t.emitReleaseDesc(block, val, "", t.cloneTypeFor(fieldType))
		}
	}
	return vr
}

// canStackStruct 逃逸分析终判结果查询（语义 ExitScope 已定型 Ownership：
// 栈 = 未 move、未捕获、结构体本体；此处仅消费判定，不做二次推断）
func (t *Translator) canStackStruct(nameIdent *parser.Identifier) bool {
	if t.markers == nil || nameIdent == nil {
		return false
	}
	// P2b：区域所有者结构体在句柄模式下一律走 region 分配 + 句柄表示，
	// 不能再把本体放进栈 alloca（否则槽里会是 ptr 而非 i64）。
	if vt, ok := t.varTypes[nameIdent.Value]; ok && t.isHandleType(vt) {
		return false
	}
	m := t.markers.Get(nameIdent.GetID())
	return m != nil && m.Ownership == semantic.OwnOnStack
}

// stackStructBodySize 纯值结构体的栈本体字节数；0 表示不可栈
// （句柄/移动结构体、未知字段、超 512B）。用于零值声明与字面量栈路径。
func (t *Translator) stackStructBodySize(typ string) int64 {
	if typ == "" || t.isHandleType(typ) || t.isMoveStructNIR(typ) {
		return 0
	}
	// 带用户析构的结构体一律堆本体（语义层同样定型 OwnOnHeap）：用户 drop
	// 之后由降低层 free 本体，栈表示会让 drop 无本体可释放/无法配对。
	if t.structDropper != nil && t.structDropper(typ) != "" {
		return 0
	}
	fields, ok := t.structFields[typ]
	if !ok {
		return 0
	}
	// 空结构体（0 字段）仍占一个机器字：栈内联时按 8 字节开槽。
	if len(fields) == 0 {
		return 8
	}
	var size int64
	for _, ft := range fields {
		size += t.fieldStorageSize(ft)
	}
	if size <= 0 || size > 512 {
		return 0
	}
	return size
}

// translateStructLitStack 栈本体结构体字面量：StackAlloc + 声明点清零 + 字段写入
// 字段数按声明类型（drop desc 按类型字段遍历），超限（>512B）回退堆分配
// 返回 nil 表示不可栈分配（调用方走常规堆路径）
func (t *Translator) translateStructLitStack(fn *nir.Function, block *nir.BasicBlock, expr *parser.StructLit) nir.Value {
	lookupName := t.structLitLookupName(expr)
	// 带用户析构的结构体是资源包装：本体可能被返回/捕获到帧外，必须在
	// 静态/堆（struct.new），不能放栈（返回栈本体 → 调用方读到复用栈槽）。
	if t.structDropper != nil && t.structDropper(lookupName) != "" {
		return nil
	}

	fieldCount := 0
	if indices, ok := t.structFieldIndices[lookupName]; ok {
		fieldCount = len(indices)
	}
	if fieldCount == 0 {
		fieldCount = len(expr.Fields)
	}
	// 本体大小 = Σ 各字段槽宽（含 128 位字段占两字，D378）。按「字段数×8」
	// 会让含 i128 字段的栈结构体只分配一半空间 → store i128 越界写坏相邻栈
	//（实测 Box<i128> 只 alloca 8 字节却存 16 字节）。
	var size int64
	if fields, ok := t.structFields[lookupName]; ok {
		for _, ft := range fields {
			size += t.fieldStorageSize(ft)
		}
	}
	if size <= 0 {
		size = int64(fieldCount) * 8
	}
	if size <= 0 {
		// 空结构体（声明存在、0 字段）：仍占一个机器字。
		if _, ok := t.structFields[lookupName]; ok {
			size = 8
		}
	}
	if size <= 0 || size > 512 {
		return nil // 超限或未知：堆分配
	}

	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}
	allFieldsSet := fieldCount > 0 && len(expr.Fields) >= fieldCount
	block.AddInst(&nir.StackAllocInst{Result: vr, Size: size, NoZero: allFieldsSet})
	// 声明点清零：入口已清一次；循环复用槽位时残留上一轮已释放指针必须擦除。
	// 字面量提供了**全部字段**时随后每个字段都会被覆盖，清零是多余的
	//（热路径 push 每元素省一次 size 字节写；同时告知 codegen 入口无需 memset）。
	if !allFieldsSet {
		block.AddInst(&nir.CallInst{
			Func:    "nsoar_memzero",
			Args:    []nir.Value{vr, &nir.ConstInt{Val: size}},
			RetType: "void",
		})
	}
	return t.structLitSets(fn, block, expr, lookupName, vr)
}

// cloneBoolBodyForContainer 当容器字段/元素类型是内建 `Option<T>` 时，
// 把值深拷贝到一个独立堆块（D299）。
//
// 背景：`chan.recv()` 的 Option 本体写进调用方帧（D266，无分配），生命周期
// 只到本条语句。容器若直接存这个指针，会同时踩两个坑：
//
//	① 容器析构按堆本体释放 → 在栈地址上 free（ASan: bad-free）；
//	② 下一次 recv 复用同一帧缓冲 → 字段被悄悄改写（悬垂读）。
func (t *Translator) cloneBoolBodyForContainer(block *nir.BasicBlock, val nir.Value, typ string, clone bool) nir.Value {
	if !strings.HasPrefix(typ, "Option_") || !clone {
		return val
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.CallInst{
		Result:  vr,
		Func:    "nsoar_option_clone",
		Args:    []nir.Value{val},
		RetType: "i8*",
	})
	return vr
}
