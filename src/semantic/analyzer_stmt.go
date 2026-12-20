package semantic

import (
	"Nsoar/constexpr"
	"Nsoar/core"
	"Nsoar/parser"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// analyzeProgram 第二遍：分析程序语义
func (a *Analyzer) analyzeProgram(program *parser.Program) {
	for _, stmt := range program.Stmts {
		a.analyzeStmt(stmt)
	}
}

// analyzeStmt 分析单个语句
func (a *Analyzer) analyzeStmt(stmt parser.Stmt) {
	// 多文件包拼接后统一分析：按语句声明所在文件切换 currentFile，
	// 使「本文件私有」可见性判定（符号 File vs 引用文件）与泛型私有
	// 唯一名（FilePrivateQualifiedName）按真实文件生效。
	if stmt != nil {
		if f := stmt.GetPos().File; f != "" {
			a.currentFile = f
			a.st.SetActiveFile(f)
		}
	}
	switch s := stmt.(type) {
	case *parser.PackageStmt:
		// 包声明已处理
	case *parser.ImportStmt:
		a.analyzeImport(s)
	case *parser.ValStmt:
		a.analyzeVal(s)
	case *parser.FnStmt:
		if a.fnDepth > 0 {
			// 函数只能在顶层声明；函数体内再写 fn 不是闭包（闭包用闭包表达式）
			a.diags.Error(s.GetPos(), "函数只能在顶层声明（不支持嵌套命名函数，闭包请使用闭包表达式）")
			return
		}
		a.analyzeFn(s)
	case *parser.StructStmt:
		// 第一遍已处理
	case *parser.TypeAliasStmt:
		a.analyzeTypeAlias(s)
	case *parser.InterfaceStmt:
		a.analyzeInterface(s)
	case *parser.ImplStmt:
		a.analyzeImpl(s)
	case *parser.IfStmt:
		a.analyzeIf(s)
	case *parser.ForStmt:
		a.analyzeFor(s)
	case *parser.SwitchStmt:
		a.analyzeSwitch(s, false)
	case *parser.MatchStmt:
		a.analyzeMatch(s, false)
	case *parser.SelectStmt:
		a.analyzeSelect(s)
	case *parser.ReturnStmt:
		a.analyzeReturn(s)
	case *parser.BreakStmt:
		if a.loopDepth == 0 && a.switchDepth == 0 {
			a.diags.Error(s.GetPos(), "break 只能出现在循环或 switch 内")
		}
	case *parser.ContinueStmt:
		if a.loopDepth == 0 {
			a.diags.Error(s.GetPos(), "continue 只能出现在循环内")
		}
	case *parser.ExprStmt:
		// 独立语句位置允许赋值表达式（for 的 update 也是 ExprStmt）
		savedAllow := a.allowAssignExpr
		a.allowAssignExpr = true
		savedDiscard := a.discardRoot
		a.discardRoot = s.Expr // 根表达式的值被丢弃（!> 结果未使用）
		a.analyzeExpr(s.Expr)
		a.discardRoot = savedDiscard
		a.allowAssignExpr = savedAllow
	case *parser.DeferStmt:
		// defer 是**块作用域**（Zig 风格）：离开所在块时执行，循环体每轮
		// 自然各执行一次；由翻译器在块结束/提前退出路径上按 LIFO 发射，
		// 因此循环内合法，也不再需要「静态注册只能一次」的限制。
		// defer 表达式参与类型检查/未定义检查/所有权分析：
		// 实参在 defer 语句处求值并转移所有权（与翻译器的早求值策略一致）
		a.analyzeExpr(s.Expr)
	case *parser.BlockStmt:
		a.analyzeBlock(s)
	case *parser.UnsafeStmt:
		// unsafe 已从用户语法移除（19_unsafe.md §1）：解析器已给出明确诊断，
		// 这里只把块体当普通块继续分析，避免级联噪音。
		// 特权源（运行时内核/标准库）不再写 unsafe 块——它们直接使用底层
		// 原语，由 isPrivilegedSource() 放行。
		a.analyzeBlock(s.Body)
	}
}

// analyzeImport 分析导入语句
func (a *Analyzer) analyzeImport(stmt *parser.ImportStmt) {
	pkgName := extractPackageName(stmt.Path)
	if stmt.Alias != nil {
		pkgName = stmt.Alias.Value
	}

	a.st.Define(&Symbol{
		Name: pkgName,
		Kind: SymPackage,
	})

	// 加载包的函数签名（用于返回类型推断）
	a.loadPackageSymbols(stmt.Path, pkgName, stmt.GetPos(), a.filePath)
}

// analyzeVal 分析值声明
func (a *Analyzer) analyzeVal(stmt *parser.ValStmt) {
	// 顶层值声明：第一遍已预注册为全局常量/变量；这里做初始化检查。
	if a.st.IsGlobal() {
		if gi := a.globalByNode[stmt.ID]; gi != nil {
			a.analyzeGlobalVal(gi)
		}
		return
	}

	// thread_local 只能出现在包级（规范 19_unsafe.md §5.5）。
	if stmt.IsThreadLocal {
		a.diags.Error(stmt.GetPos(), "thread_local 只能声明在包级，不能出现在函数体内")
		return
	}

	kind := SymConstant
	if stmt.IsMut {
		kind = SymVariable
	}

	// 多值解包：val a, b := f()（f 声明为多返回值，sret ABI）
	if len(stmt.Names) > 1 {
		if len(stmt.Values) == 1 {
			expr := stmt.Values[0]
			if call := unwrapSuspendCall(expr); call != nil {
				if types, srcs, ok := a.multiReturnTypes(call); ok && len(types) == len(stmt.Names) {
					stmt.MultiRetTypes = srcs
					prev := a.multiRetAllowed
					a.multiRetAllowed = call
					a.analyzeExpr(expr)
					a.multiRetAllowed = prev
					// 统一类型标注（val a, b int = f()）：每个名字都按该类型检查。
					// 翻译器按 MultiRetTypes 逐槽读取，因此标注必须与返回值类型
					// 完全一致，不能借数值拓宽改变槽位类型。
					for i := range stmt.Names {
						if i >= len(stmt.Types) || stmt.Types[i] == nil {
							continue
						}
						tp := stmt.Types[i]
						a.checkTypeAccess(tp.Value, tp.GetPos())
						if decl := a.resolveTypeNameAt(tp.Value, tp.GetPos()); decl != nil &&
							!decl.Equals(types[i]) {
							a.diags.Error(tp.GetPos(),
								"声明类型不兼容: 不能将 '%s' 初始化为 '%s'",
								types[i].String(), decl.String())
						}
					}
					for i, name := range stmt.Names {
						a.bindValName(stmt, name, kind, types[i], nil, -1)
					}
					// 继承函数（返回字面量 → arena 帧交给调用方）：解包出的
					// 值可能指向该帧，不做单独 drop（与单返回值 OwnInCalleeRegion 一致）。
					// 泛型函数的具体实例在单态化时才确定继承性 → 保守标记。
					//
					// 注意：多返回分量**不**统一改 InCalleeRegion。字符串分量由
					// 被调方 retain 一份新引用（必须 drop），数组/容器分量的元素
					// 也可能持有静态/堆资源（region 回滚只回收 arena 本体，不会
					// 释放元素字段）。保留调用方的逐分量 drop：运行时
					// arrayFreeStorage/drop 对 arena 句柄安全（只处理静态部分），
					// arena 本体仍由调用作用域的 region release 回收。
					// （整组改 InCalleeRegion 曾导致 regexp.Compile 的 err 字符串
					// 与 classes 元素里的克隆数组每轮泄漏。）
					return
				}
			}
		}
		a.diags.Error(stmt.GetPos(), "多值声明需要右侧是返回 %d 个值的函数调用", len(stmt.Names))
		// 容错：仍以 i64 绑定各名称，避免级联未定义错误
		for _, name := range stmt.Names {
			a.bindValName(stmt, name, kind, core.I64Type, nil, -1)
		}
		return
	}

	for i, name := range stmt.Names {
		var valType *core.Type
		if i < len(stmt.Types) && stmt.Types[i] != nil {
			if typeNameUsesVoid(stmt.Types[i].Value) {
				a.diags.Error(stmt.Types[i].GetPos(), "不能声明 void 类型的变量")
				valType = core.I64Type // 容错：避免级联类型不兼容错误
			} else {
				a.checkTypeAccess(stmt.Types[i].Value, stmt.Types[i].GetPos())
				valType = a.resolveTypeNameAt(stmt.Types[i].Value, stmt.Types[i].GetPos())
			}
		}
		var initEx parser.Expr
		if i < len(stmt.Values) && stmt.Values[i] != nil {
			initEx = stmt.Values[i]
		}
		if initEx != nil {
			// 先分析初始化表达式再推断类型：泛型结构体字面量（`Box<int> {…}`）
			// 的类型实参在分析阶段才归一化/实例化，提前推断只能得到 nil。
			// val 初始化是显式赋值转移点：允许 .move()/.clone()/.share()（规范 §2.4）。
			a.crossModifierAllowed++
			// 显式数组注解为字面量元素提供目标类型（分析期优先于首元素推断）。
			savedElemHint := a.arrayElemTypeHint
			savedIntHint := a.intExprTypeHint
			if i < len(stmt.Types) && stmt.Types[i] != nil {
				if t := a.resolveTypeNameAt(stmt.Types[i].Value, stmt.Types[i].GetPos()); t != nil {
					if t.Kind == core.TypeArray && t.ElemType != nil {
						a.arrayElemTypeHint = t.ElemType
					} else if t.Kind == core.TypeI128 || t.Kind == core.TypeU128 {
						a.intExprTypeHint = t
					}
				}
			}
			a.analyzeExpr(initEx)
			a.arrayElemTypeHint = savedElemHint
			a.intExprTypeHint = savedIntHint
			a.crossModifierAllowed--
		}
		if valType == nil && initEx != nil {
			// 空数组字面量没有元素类型来源：必须显式标注或写 []T{}
			if al, ok := initEx.(*parser.ArrayLit); ok && len(al.Elems) == 0 && al.TypeHint == nil {
				a.diags.Error(initEx.GetPos(), "空数组字面量必须提供元素类型（如 []int{} 或显式类型标注）")
				valType = core.NewArrayType(core.I64Type)
			}
			// Option.None 的元素类型也没有来源（D303）：占位类型不能落进变量。
			if infix, ok := initEx.(*parser.InfixExpr); ok {
				if ctor, isOpt := optionCtorOf(infix); isOpt && ctor == "None" {
					a.diags.Error(initEx.GetPos(),
						"无法推断 Option.None 的元素类型，请显式标注（如 val o Option<int> = Option.None）")
					valType = core.NewOptionType(core.I64Type)
				}
			}
			if valType == nil {
				valType = InferExprType(initEx, a.st)
			}
			// 无返回值表达式（void 调用、push/remove/set 等语句型内建方法）
			// 不能作为值初始化——否则翻译器会生成 alloca void 的非法 IR。
			if valType != nil && valType.Kind == core.TypeVoid {
				a.diags.Error(initEx.GetPos(), "表达式没有返回值，不能用于 val 初始化")
				valType = core.I64Type
			}
		}
		if valType == nil {
			valType = core.I64Type
		}
		// Big 常量按目标类型校验范围（未标注时按推断类型）。目标类型已知
		// 才能区分 i128 与 u128 的合法上限；单独的字面量上限检查只拦
		// 明显超出 128 位整数的值。
		bigChecked := false
		if valType != nil && valType.IsInteger() && initEx != nil {
			bigChecked = a.checkBigLiteralTarget(initEx, valType, initEx.GetPos())
		}
		// 常量运算溢出（`val x := 9223372036854775807 + 1`）必须报编译错误：
		// 不能交给 int64 回绕后静默得到错误值。只报告「非法常量」类错误，
		// 「不是编译期常量」由常规类型检查流程处理。
		if initEx != nil && valType != nil && valType.IsNumeric() {
			if _, isConst, err := constexpr.EvalConstant(initEx, &globalConstEnv{a: a}); isConst && err != nil {
				var ce *constexpr.Error
				if errors.As(err, &ce) &&
					(strings.Contains(ce.Msg, "超出类型") || strings.Contains(ce.Msg, "溢出")) {
					a.diags.Error(ce.Pos, "%s", ce.Msg)
				}
			}
		}
		// 显式类型声明：初始化值的类型必须与声明类型兼容（规范 §5）。
		// 字面量按声明类型解释，不做“不同数值类型”的限制。
		// chan.new 是特例：构造表达式的元素类型由声明处的 Chan<T> 注解决定
		// （并发规范 §2.5），不能按无注解时推断出的 Chan<int64> 判为不兼容。
		declaredChanNew := isChanNewCall(initEx) && valType != nil && valType.Kind == core.TypeChan
		// 编译期零成本 SPSC：`val ch: Chan<T> = chan.new(cap)` 若能证明
		// 单发送者 + 单接收者，翻译器直接发射 nsoar_chan_new_spsc。
		// 判定从严（见 semantic/spsc_detect.go），不满足则保持通用 MPMC。
		if declaredChanNew && i < len(stmt.Types) && stmt.Types[i] != nil &&
			isPlainChanNewCall(initEx) && a.canAutoSpsc(name.Value) {
			a.markers.GetOrCreate(name.GetID()).AutoSpsc = true
		}
		// 空 Map 字面量 {} 的值类型由显式标注决定（与空数组 [] 一致）
		declaredEmptyMap := false
		if ml, ok := initEx.(*parser.MapLit); ok && len(ml.Keys) == 0 && valType != nil && valType.Kind == core.TypeMap {
			declaredEmptyMap = true
		}
		if i < len(stmt.Types) && stmt.Types[i] != nil && initEx != nil && !declaredChanNew && !declaredEmptyMap && !bigChecked {
			if initType := InferExprType(initEx, a.st); initType != nil &&
				!valType.Equals(initType) && !a.isTypeCompatible(initType, valType) {
				if !a.literalCompatHandled(initEx, valType, initEx.GetPos()) {
					a.diags.Error(initEx.GetPos(), "声明类型不兼容: 不能将 '%s' 初始化为 '%s'",
						initType.String(), valType.String())
				}
			}
		}
		// 句柄（Chan/Task/Shared）没有有意义的零值：只写类型、不初始化会得到
		// nil 句柄，使用时 panic 或静默返回 0。必须显式初始化。
		if initEx == nil && !a.st.IsGlobal() {
			if isHandleType(valType) {
				a.diags.Error(stmt.GetPos(),
					"%s 句柄没有零值，必须初始化（通道用 chan.new，任务用 spawn，共享值用 .share()）",
					valType.String())
			} else if structContainsHandle(valType, map[string]bool{}) {
				a.diags.Error(stmt.GetPos(),
					"%s 含句柄字段，不能用零值声明（请用结构体字面量初始化句柄字段）",
					valType.String())
			}
		}
		// 函数值不承载挂起效果（`fn()` 类型没有 `!`）：把**可能挂起**的具名
		// 函数赋给函数值变量/形参，后续经间接调用时挂起无法被编译器追踪——
		// states 后端会生成未定义的 `_dyn` 符号（链接期报错，不清晰）。
		// 在赋值点直接拒绝，给出明确诊断（D378）。
		if valType != nil && valType.Kind == core.TypeFunc && initEx != nil {
			if fnName, ok := a.suspendFuncValueCallee(initEx); ok && a.fnMaySuspend(fnName) {
				a.diags.Error(initEx.GetPos(),
					"函数 '%s' 可能挂起，不能赋给函数值（函数值类型没有挂起效果，间接调用无法追踪挂起；请改为直接调用或 spawn）",
					fnName)
			}
		}
		a.bindValName(stmt, name, kind, valType, initEx, i)
	}
}

// isHandleType 判断类型是否是并发句柄（没有零值）。
func isHandleType(t *core.Type) bool {
	if t == nil {
		return false
	}
	return t.Kind == core.TypeChan || t.Kind == core.TypeTask || t.Kind == core.TypeShared
}

// structContainsHandle 判断结构体（递归）是否含并发句柄字段。
// seen 防止自引用/互相引用结构体导致无限递归。
func structContainsHandle(t *core.Type, seen map[string]bool) bool {
	if t == nil || t.Kind != core.TypeStruct {
		return false
	}
	if t.Name != "" {
		if seen[t.Name] {
			return false
		}
		seen[t.Name] = true
	}
	for _, f := range t.Fields {
		if isHandleType(f.Type) || structContainsHandle(f.Type, seen) {
			return true
		}
	}
	return false
}

// unwrapSuspendCall 去掉 `!` / `!>` 包装，取出调用表达式。
// 两个包装可以嵌套：`f()! !>` 解析成 ErrorHandler(Suspend(call))（D295），
// 所以要循环剥，直到既不是 SuspendExpr 也不是 ErrorHandlerExpr 为止。
func unwrapSuspendCall(expr parser.Expr) *parser.CallExpr {
	for {
		if se, ok := expr.(*parser.SuspendExpr); ok {
			expr = se.Value
			continue
		}
		if eh, ok := expr.(*parser.ErrorHandlerExpr); ok {
			expr = eh.Expr
			continue
		}
		break
	}
	if call, ok := expr.(*parser.CallExpr); ok {
		return call
	}
	return nil
}

// multiReturnTypes 查询调用的多返回值类型（核心类型 + 源码类型名）。
// 仅支持具名自由函数（方法/闭包的多返回值暂不支持）。
func (a *Analyzer) multiReturnTypes(call *parser.CallExpr) ([]*core.Type, []string, bool) {
	// spawn 多返回值任务的 wait()：`t` 的类型是 Task<__TaskResult_N>，
	// 结果结构体的字段就是要解包的值列表。
	if infix, ok := call.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok && right.Value == "wait" {
			if rt := InferExprType(infix.Left, a.st); rt != nil && rt.Kind == core.TypeTask &&
				rt.ElemType != nil && rt.ElemType.Kind == core.TypeStruct &&
				strings.HasPrefix(rt.ElemType.Name, "__TaskResult_") {
				types := make([]*core.Type, len(rt.ElemType.Fields))
				srcs := make([]string, len(rt.ElemType.Fields))
				for i, f := range rt.ElemType.Fields {
					types[i] = f.Type
					srcs[i] = coreTypeCanonicalName(f.Type)
				}
				call.MultiReturns = srcs
				// 错误型任务的 wait()：MultiError 决定翻译层走多返回错误处理路径。
				call.MultiError = a.taskDeclErrorType(infix.Left) != ""
				return types, srcs, true
			}
		}
	}
	// 闭包 / 函数值调用：返回类型列表记录在函数类型的 MultiReturns 上。
	if ft := InferExprType(call.Func, a.st); ft != nil &&
		ft.Kind == core.TypeFunc && len(ft.MultiReturns) > 0 {
		srcs := make([]string, len(ft.MultiReturns))
		for i, t := range ft.MultiReturns {
			srcs[i] = coreTypeCanonicalName(t)
		}
		call.MultiReturns = srcs
		call.MultiError = false
		return ft.MultiReturns, srcs, true
	}
	name := a.extractFuncName(call)
	suffixOnly := false
	if name == "" {
		// 接收者不是点号标识符链（`m[k].Method()`、`f().Method()`）：
		// extractFuncName 取不到名字。取右端方法名，只走下面的方法后缀
		// 匹配，避免把方法名误配到同名包级多返回值函数。
		if infix, isInfix := call.Func.(*parser.InfixExpr); isInfix && infix.Operator == "." {
			if right, isID := infix.Right.(*parser.Identifier); isID {
				name = right.Value
				suffixOnly = true
			}
		}
	}
	if name == "" {
		return nil, nil, false
	}
	// 显式泛型类型实参 `pair<int>(...)`：语义层归一化发生在 analyzeCallExpr，
	// 解包检查在此之前，需要自行拆分名字取出类型实参。
	var explicitArgs []string
	if id, ok := call.Func.(*parser.Identifier); ok {
		if base, args, has := splitGenericTypeName(id.Value); has {
			name = base
			explicitArgs = args
		}
	}
	if len(call.TypeArgs) > 0 {
		explicitArgs = call.TypeArgs
	}
	lookup := func(n string) ([]*core.Type, *fnEntry, bool) {
		if e := a.fnAsts[n]; e != nil && e.stmt != nil && len(e.stmt.TypeParams) > 0 {
			return nil, e, true // 泛型声明：返回类型需按类型实参替换
		}
		types, ok := a.multiReturns[n]
		if !ok {
			return nil, nil, false
		}
		return types, a.fnAsts[n], true
	}
	var types []*core.Type
	var entry *fnEntry
	ok := false
	if !suffixOnly {
		types, entry, ok = lookup(name)
		if !ok {
			// 包内函数在 multiReturns 里按限定名 `pkg.Name` 登记，而函数体内的
			// 调用写的是短名 → 先按当前包拼限定名回查（D213）。
			// 本文件私有函数（小写开头）的登记键带文件哈希 `pkg._f<hash>_name`
			// （registerPackageFileDecls），`pkg.Name` 拼不出来，必须单独回查，
			// 否则包内调用私有泛型/多返回值函数全部落空。
			if pkg := a.st.ActivePackage(); pkg != "" {
				if qualified, e, found := lookup(pkg + "." + name); found {
					types, entry, ok = qualified, e, true
				} else if core.IsFilePrivateName(name) && a.currentFile != "" {
					if qualified, e, found2 := lookup(core.FilePrivateQualifiedName(pkg, a.currentFile, name)); found2 {
						types, entry, ok = qualified, e, true
					}
				}
			}
		}
	}
	if !ok {
		// 方法调用：extractFuncName 给出的是「接收者变量.方法名」，
		// 符号表/多返回表里登记的是「类型名.方法名」→ 按方法名后缀匹配。
		suffix := name
		pkgQualified := false
		recvName := ""
		if infix, isInfix := call.Func.(*parser.InfixExpr); isInfix &&
			infix.Operator == "." {
			if right, isID := infix.Right.(*parser.Identifier); isID {
				suffix = right.Value
			}
			// 接收者是**包名**时是包限定调用（`pkg.Func`），不是方法调用：
			// 此时后缀匹配会把 `driver.Compile` 误配到 `regexp.Compile`
			// 这类同名多返回值函数上（实测 cmd/build 编译失败）。
			// 包限定调用只接受「完整名相等」，不走段后缀。
			if l, isID := infix.Left.(*parser.Identifier); isID {
				if s := a.st.Resolve(l.Value); s != nil && s.Kind == SymPackage {
					pkgQualified = true
				}
			}
			// 方法调用：把接收者静态类型也纳入匹配，避免把 `obj.Get()`
			// 误配到同名包级多返回值函数（`http.Get`）——否则单返回值
			// 方法会被误报「多返回值函数必须解包」。
			if !pkgQualified {
				if rt := InferExprType(infix.Left, a.st); rt != nil && rt.Name != "" {
					recvName = rt.Name
					if i := strings.LastIndexByte(recvName, '.'); i >= 0 {
						recvName = recvName[i+1:]
					}
				}
			}
		}
		for n, ts := range a.multiReturns {
			matched := false
			if pkgQualified {
				matched = n == name
			} else if recvName != "" {
				matched = n == recvName+"."+suffix ||
					strings.HasSuffix(n, "."+recvName+"."+suffix)
			} else {
				matched = strings.HasSuffix(n, "."+suffix)
			}
			if matched {
				types, entry, ok = ts, a.fnAsts[n], true
				break
			}
		}
	}
	if !ok || entry == nil || entry.stmt == nil {
		return nil, nil, false
	}
	if len(entry.stmt.TypeParams) > 0 {
		types, srcs, ok := a.genericMultiReturnTypes(call, entry.stmt, explicitArgs)
		if ok {
			call.MultiReturns = srcs
			call.MultiError = entry.stmt.ErrorType != nil
		}
		return types, srcs, ok
	}
	if len(types) == 0 || len(entry.stmt.ReturnTypes) != len(types) {
		return nil, nil, false
	}
	srcs := make([]string, len(types))
	for i, rt := range entry.stmt.ReturnTypes {
		srcs[i] = rt.Value
	}
	// 多返回值与 !E 组合：调用处仍按解包声明处理；翻译器据此选择
	// 「sret 写值 + 返回 i16 错误索引」的 ABI。
	call.MultiReturns = srcs
	call.MultiError = entry.stmt.ErrorType != nil
	return types, srcs, true
}

// genericMultiReturnTypes 计算泛型函数调用的具体多返回类型：
// 类型实参来自显式指定（`pair<int>` / `expr.TypeArgs`）或实参推断，
// 再把返回类型模式（T / []T / Base<T>）中的类型参数替换为具体类型。
func (a *Analyzer) genericMultiReturnTypes(call *parser.CallExpr,
	def *parser.FnStmt, explicitArgs []string) ([]*core.Type, []string, bool) {
	if len(def.ReturnTypes) < 2 {
		return nil, nil, false
	}
	bindings, ok := a.genericMultiBindings(call, def, explicitArgs)
	if !ok {
		return nil, nil, false
	}
	types := make([]*core.Type, len(def.ReturnTypes))
	srcs := make([]string, len(def.ReturnTypes))
	for i, rt := range def.ReturnTypes {
		concrete := substituteTypeParamNames(rt.Value, bindings)
		srcs[i] = concrete
		t := a.resolveTypeNameAt(concrete, rt.GetPos())
		if t == nil {
			if sym := a.st.Resolve(concrete); sym != nil && sym.Kind == SymStruct {
				t = sym.Type
			}
		}
		if t == nil {
			return nil, nil, false
		}
		types[i] = t
	}
	return types, srcs, true
}

// genericMultiBindings 求泛型调用的类型参数绑定（显式优先，其次实参推断）。
// 任一类型参数未确定时返回 false（诊断由 checkGenericCallInference 负责）。
func (a *Analyzer) genericMultiBindings(call *parser.CallExpr,
	def *parser.FnStmt, explicitArgs []string) (map[string]string, bool) {
	paramIndex := make(map[string]int, len(def.TypeParams))
	for i, tp := range def.TypeParams {
		if tp.Name != nil {
			paramIndex[tp.Name.Value] = i
		}
	}
	bindings := make([]string, len(def.TypeParams))
	bound := make([]bool, len(def.TypeParams))
	if len(explicitArgs) > 0 {
		if len(explicitArgs) != len(def.TypeParams) {
			return nil, false
		}
		for i, arg := range explicitArgs {
			bindings[i] = strings.TrimSpace(arg)
			bound[i] = true
		}
	}
	for i, p := range def.Params {
		if i >= len(call.Args) || p.Type == nil {
			continue
		}
		tpName, ok := typeParamInParamType(p.Type.Value, paramIndex)
		if !ok {
			continue
		}
		idx := paramIndex[tpName]
		if bound[idx] {
			continue
		}
		at := InferExprType(call.Args[i], a.st)
		if at == nil {
			continue
		}
		name := a.inferredArgName(p.Type.Value, at)
		if name == "" {
			continue
		}
		bindings[idx] = name
		bound[idx] = true
	}
	out := make(map[string]string, len(def.TypeParams))
	for i, tp := range def.TypeParams {
		if !bound[i] || tp.Name == nil {
			return nil, false
		}
		out[tp.Name.Value] = bindings[i]
	}
	return out, true
}

// substituteTypeParamNames 把类型模式中的类型参数名替换为具体类型名。
// 支持 T、[]T 与 Base<T, U>。
func substituteTypeParamNames(pattern string, bindings map[string]string) string {
	pattern = strings.TrimSpace(pattern)
	if concrete, ok := bindings[pattern]; ok {
		return concrete
	}
	if n, elem, ok := core.ParseFixedArrayType(pattern); ok {
		return "[" + strconv.Itoa(n) + "]" + substituteTypeParamNames(elem, bindings)
	}
	if strings.HasPrefix(pattern, "[]") {
		return "[]" + substituteTypeParamNames(pattern[2:], bindings)
	}
	if base, args, has := splitGenericTypeName(pattern); has {
		for i := range args {
			args[i] = substituteTypeParamNames(args[i], bindings)
		}
		return base + "<" + strings.Join(args, ",") + ">"
	}
	return pattern
}

// calleeMayInheritArena 判断多值解包的被调方是否可能是 arena 继承函数：
// 普通函数查继承表；泛型函数在单态化前无法确定，保守返回 true（跳过 drop，
// 泄漏优先于悬垂）。
func (a *Analyzer) calleeMayInheritArena(call *parser.CallExpr) bool {
	name := a.extractFuncName(call)
	if name == "" {
		return false
	}
	base := name
	if id, ok := call.Func.(*parser.Identifier); ok {
		if b, _, has := splitGenericTypeName(id.Value); has {
			base = b
		}
	}
	if a.callGenericAst(base) != nil {
		return true
	}
	return a.IsFuncInherited(name) || a.IsFuncInherited(base)
}

// isChanNewCall 判断表达式是否为 chan.new(cap) / chan.new_spsc(cap) 构造调用。
func isChanNewCall(expr parser.Expr) bool {
	call, ok := expr.(*parser.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	left, ok := infix.Left.(*parser.Identifier)
	if !ok || left.Value != "chan" {
		return false
	}
	right, ok := infix.Right.(*parser.Identifier)
	return ok && (right.Value == "new" || right.Value == "new_spsc" || right.Value == "new_unbounded")
}

// isPlainChanNewCall 判断表达式是否恰好是 chan.new(cap)（不含 new_spsc/new_unbounded）。
func isPlainChanNewCall(expr parser.Expr) bool {
	call, ok := expr.(*parser.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	left, ok := infix.Left.(*parser.Identifier)
	if !ok || left.Value != "chan" {
		return false
	}
	right, ok := infix.Right.(*parser.Identifier)
	return ok && right.Value == "new"
}

// bindValName 绑定一个 val 名称（类型、作用域、drop 标记、归属函数）。
// initEx 为 nil 表示多值解包（初始化来自 sret 缓冲，不重复分析表达式）。
// declIndex 为该名称在声明中的序号（多值解包传 -1），用于通道元素类型回填。
func (a *Analyzer) bindValName(stmt *parser.ValStmt, name *parser.Identifier, kind SymbolKind, valType *core.Type, initEx parser.Expr, declIndex int) {
	// 初始化表达式已由调用方（analyzeVal）分析
	if initEx != nil {
		// 如果初始化表达式是变量且是移动类型，转移所有权
		if rightID, ok := initEx.(*parser.Identifier); ok {
			if valType != nil && a.isMoveType(valType) {
				a.bc.MoveVariable(rightID.Value, rightID.GetID(), rightID.GetPos())
			}
		}
	}

	// 变量遮蔽：语义层把内层声明改写为唯一内部名（NIR/借用检查/marker
	// 均以内部名为键），引用在解析后同步重写；同一作用域重复声明仍报错。
	sourceName := name.Value
	a.renameShadowed(name)

	sym := &Symbol{
		Name:        name.Value,
		Kind:        kind,
		Type:        valType,
		ExportLevel: getExportLevel(name.Value),
		IsMut:       stmt.IsMut,
		Pos:         name.GetPos(),
	}
	// 无 Chan<T> 注解的 `val ch := chan.new(cap)`：元素类型待定，
	// 由首个 send 的实参类型确定（并发规范 §2.5）。
	if isChanNewCall(initEx) && valType != nil && valType.Kind == core.TypeChan &&
		declIndex >= 0 && (declIndex >= len(stmt.Types) || stmt.Types[declIndex] == nil) {
		sym.ChanPending = true
		sym.DeclVal = stmt
		sym.DeclIndex = declIndex
	}
	// Task 变量记住声明处，wait()! 据此回溯 spawn 的被调函数，
	// 在编译期校验任务错误类型是否由当前函数签名声明。
	if initEx != nil && valType != nil && valType.Kind == core.TypeTask && declIndex >= 0 {
		sym.DeclVal = stmt
		sym.DeclIndex = declIndex
	}

	// `_` 是忽略占位符，可以在同一解包中重复出现（规范 §4）
	if !a.defineVarSymbol(sourceName, sym) && sourceName != "_" {
		a.diags.Error(name.GetPos(), "变量 '%s' 已在当前作用域中定义", sourceName)
	}

	// 变量声明对所有权/内存标记系统的**全部**影响，统一由 declareVar 处理
	// （见 decl.go）。此前这段是 90 多行分散的 RegisterVariable / SetDropKind /
	// MarkHeapBody / DropperFn / LocalAlloc / OwnInCalleeRegion / DropDesc 调用——
	// 新增表达式形态时极易漏掉其中几项，而漏掉的后果是静默的内存错误。
	a.declareVar(name.Value, name.GetID(), name.GetPos(), valType, initEx)
}

// isContainerTypeName 判断语义层类型串是否为数组/Map（arena 容器）。
func isContainerTypeName(t string) bool {
	return strings.HasPrefix(t, "[]") || strings.HasPrefix(t, "map[")
}

// sourceIsCalleeRegion 判断表达式（标识符）的值是否来自区域继承（OwnInCalleeRegion）。
// 转移给新变量后，接收方也不得 drop（本体随 arena 帧回收）。
func (a *Analyzer) sourceIsCalleeRegion(expr parser.Expr) bool {
	id, ok := expr.(*parser.Identifier)
	if !ok {
		return false
	}
	st := a.bc.GetVariableState(id.Value)
	if st == nil || st.AllocNodeID == core.InvalidNodeID {
		return false
	}
	m := a.markers.Get(st.AllocNodeID)
	return m != nil && m.InCalleeRegion()
}

// defineVarSymbol 以**源码名**注册变量符号。声明若被改名为唯一内部名
// （shadow / reused），再把内部名也注册为可解析的键：引用在解析时会被
// 改写成 Symbol.Name，之后的方法接收者/类型推断会按新名字再次查找。
func (a *Analyzer) defineVarSymbol(srcName string, sym *Symbol) bool {
	ok := a.st.DefineAs(srcName, sym)
	if srcName != "_" && sym.Name != "" && sym.Name != srcName {
		a.st.DefineAs(sym.Name, sym)
	}
	return ok
}

// renameShadowed 处理变量遮蔽：外层是变量/常量时，把内层声明的
// Identifier.Value 改写为唯一内部名（调用方用源码名作为符号表键）。
// 遮蔽函数/类型/包名仍然报错（会破坏调用/类型解析）。
// 同作用域重名不在此处理（由 DefineAs 返回 false 报错）。
func (a *Analyzer) renameShadowed(name *parser.Identifier) {
	if name == nil {
		return
	}
	// `_` 是忽略占位符：不是真实绑定，不参与唯一化（重复出现合法，
	// 且其中间值由翻译器按丢弃处理）。
	if name.Value == "_" {
		return
	}
	// 同作用域重名：交给 DefineAs 报「重复定义」，这里不改名。
	if a.st.ResolveInCurrent(name.Value) != nil {
		return
	}
	// 同一函数内**先出现的内层变量已退出作用域**、随后又声明同名变量时，
	// 可见作用域里没有同名符号，旧逻辑不会改名；但翻译器/代码生成按名
	// 组织栈槽与析构类型，两块不同类型的同名变量会共用一处存储。
	// 因此按「本函数是否已用过该名字」唯一化（引用侧在符号解析时改写成
	// Symbol.Name，见 analyzer_expr.go）。
	id := name.GetID()
	if a.fnSeenDeclIDs[id] {
		return // 同一声明节点被重复分析
	}
	a.fnSeenDeclIDs[id] = true
	if a.fnDeclaredNames[name.Value] {
		name.Value = fmt.Sprintf("%s__reused_%d", name.Value, id)
		return
	}
	a.fnDeclaredNames[name.Value] = true
	outer := a.st.Resolve(name.Value)
	if outer == nil {
		return
	}
	if outer.Kind != SymVariable && outer.Kind != SymConstant {
		a.diags.Error(name.GetPos(),
			"变量 '%s' 遮蔽了外层符号（函数/类型/包名不允许遮蔽，请重命名）", name.Value)
		return
	}
	name.Value = fmt.Sprintf("%s__shadow_%d", name.Value, name.GetID())
}

// analyzeFn 分析函数
func (a *Analyzer) analyzeFn(stmt *parser.FnStmt) {
	if stmt.Body == nil {
		return // intrinsic 函数无函数体
	}

	// 多文件包拼接：按**函数声明所在文件**切换 activeFile。
	//
	// 必须在函数体分析之前切：`collectStmt`/`checkStmt` 只在**顶层语句**
	// 切文件，函数体内的语句不会再切。若上一个文件的函数体把 activeFile
	// 留在别处，本函数体内对「本文件私有」符号的引用就会被误判为跨文件
	// 访问（实测：内嵌运行时编译时 sched_scope.nsr 的 `zeroed` 报错）。
	//
	// **不 restore**：调用方（checkStmt）下一个语句会自己按 stmt.Pos.File
	// 重新切；在这里恢复成「进入前的值」反而会把上一次的脏值带回来
	// （实测 savedActiveFile=arena.nsr 覆盖了本函数应有的 sched_scope.nsr）。
	if f := stmt.GetPos().File; f != "" {
		a.currentFile = f
		a.st.SetActiveFile(f)
	}

	// 泛型函数跳过语义分析（单态化后会重新分析）
	if len(stmt.TypeParams) > 0 {
		return
	}

	funcName := stmt.Name.Value
	savedFuncName := a.currentFunc
	a.currentFunc = funcName
	defer func() { a.currentFunc = savedFuncName }()
	// 每个函数（含单态化后的重新分析）独立的「已声明变量名」集合：
	// 同函数内不同作用域的同名变量在翻译前统一改名，避免共享 NIR 局部名。
	savedDeclNames, savedSeenDecls := a.fnDeclaredNames, a.fnSeenDeclIDs
	a.fnDeclaredNames, a.fnSeenDeclIDs = make(map[string]bool), make(map[parser.NodeID]bool)
	defer func() { a.fnDeclaredNames, a.fnSeenDeclIDs = savedDeclNames, savedSeenDecls }()
	savedFnStmt := a.currentFnStmt
	a.currentFnStmt = stmt
	defer func() { a.currentFnStmt = savedFnStmt }()
	// 保存声明的返回类型：方法在符号表中以 "Struct.method" 注册，按短名
	// 查不到函数符号，return 检查用这里的声明做后备（07_struct.md §4）。
	savedRetTypes, savedRetValid := a.currentRetTypes, a.currentRetTypesValid
	a.currentRetTypes, a.currentRetTypesValid = nil, true
	for _, rt := range stmt.ReturnTypes {
		t := ResolveTypeName(rt.Value, a.st)
		if t == nil {
			if sym := a.st.Resolve(rt.Value); sym != nil &&
				(sym.Kind == SymStruct || sym.Kind == SymEnum) {
				t = sym.Type
			}
		}
		if t == nil {
			a.currentRetTypesValid = false // 无法解析 → 跳过返回类型检查
		}
		a.currentRetTypes = append(a.currentRetTypes, t)
	}
	defer func() { a.currentRetTypes, a.currentRetTypesValid = savedRetTypes, savedRetValid }()
	// 签名声明的错误类型集合（传播形态 `!>` 的合法性依据，规范 §3.3/§4.3/§4.4）
	savedDeclaredErr, savedDeclaredErrList := a.currentFnDeclaredErr, a.currentFnDeclaredErrList
	a.currentFnDeclaredErr = map[string]bool{}
	a.currentFnDeclaredErrList = nil
	for _, t := range declaredErrorTypes(stmt.ErrorType) {
		if a.currentFnDeclaredErr[t] {
			a.diags.Error(stmt.GetPos(), "重复声明错误组 '!%s'", t)
			continue
		}
		a.currentFnDeclaredErr[t] = true
		a.currentFnDeclaredErrList = append(a.currentFnDeclaredErrList, t)
	}
	defer func() {
		a.currentFnDeclaredErr, a.currentFnDeclaredErrList = savedDeclaredErr, savedDeclaredErrList
	}()
	// 方法接收者状态（只读方法禁止改 self；可变方法要求 mut 接收者）
	savedRecvName, savedRecvMut := a.receiverName, a.receiverMut
	a.receiverName, a.receiverMut = "", false
	if stmt.Receiver != nil && stmt.Receiver.Name != nil {
		a.receiverName = stmt.Receiver.Name.Value
		a.receiverMut = stmt.Receiver.IsMut
	}
	defer func() { a.receiverName, a.receiverMut = savedRecvName, savedRecvMut }()
	// 函数边界重置循环深度（嵌套函数/闭包体独立）
	savedLoopDepth := a.loopDepth
	a.loopDepth = 0
	defer func() { a.loopDepth = savedLoopDepth }()
	// 函数体是隐式根 scope：spawn 在函数体内合法（翻译器负责隐式收尾）
	savedScopeDepth := a.scopeDepth
	a.scopeDepth = 1
	defer func() { a.scopeDepth = savedScopeDepth }()
	// 借用/所有权状态按函数隔离：同名参数/局部不得继承其他函数的
	// moved/dropped 状态（此前泛型特化体会误读主程序的 dropped 状态）
	savedBcStates := a.bc.BeginFunction()
	defer a.bc.EndFunction(savedBcStates)

	// 进入函数作用域
	a.st.EnterScope(funcName)
	a.bc.EnterScope()

	// 注册参数
	//
	// 逃逸（变更/交出）参数：调用点按同一张效果表把实参所有权转移给
	// 被调函数（analyzer_expr.go 实参分析），因此本函数是该值的最终持有者，
	// 作用域结束必须释放；只读参数是借用，由调用方释放（否则双释放）。
	// 释放标记挂在「可变参数槽」上（翻译器为这类参数建立
	// `__mut_param_<name>` 槽：push/realloc 与整体重新赋值都改写槽，
	// 形参本身是 SSA 值不能改写）——语义与翻译器必须用同一判定与同一名字。
	effectKey := funcName
	if a.paramEffectOverride != "" {
		effectKey = a.paramEffectOverride
	}
	// 方法：效果表键是 `Type.method`，且接收者占第 0 格（见
	// computeParamEffects 的 off=1）。用裸方法名/裸下标查表会永远落空，
	// 把只读形参误当成拥有型参数 → 被调方多释放一次调用方的值。
	effectIndexBase := 0
	if stmt.Receiver != nil {
		effectIndexBase = 1
		if a.currentImplType != "" && a.paramEffectOverride == "" {
			effectKey = a.currentImplType + "." + funcName
		} else if stmt.Receiver.TypeName != nil && stmt.Receiver.TypeName.Value != "" &&
			stmt.Receiver.TypeName.Value != "self" && a.paramEffectOverride == "" {
			effectKey = stmt.Receiver.TypeName.Value + "." + funcName
		}
	}
	for i, p := range stmt.Params {
		paramType := core.I64Type
		if p.Type != nil {
			paramType = a.resolveTypeNameAt(p.Type.Value, p.Type.GetPos())
			if paramType == nil {
				paramType = core.I64Type
			}
		}
		a.st.Define(&Symbol{
			Name:    p.Name.Value,
			Kind:    SymVariable,
			Type:    paramType,
			IsParam: true,
			Pos:     p.Name.GetPos(),
		})
		// 形参对所有权/标记系统的影响统一由 declareMutParam 处理（见 decl.go）
		a.declareMutParam(&p, paramType, funcName, effectKey, i+effectIndexBase)
	}

	// 注册接收者
	if stmt.Receiver != nil {
		recvType := a.resolveTypeNameAt(stmt.Receiver.TypeName.Value, stmt.Receiver.TypeName.GetPos())
		if recvType == nil {
			recvType = core.PtrType
		}
		a.st.Define(&Symbol{
			Name:  stmt.Receiver.Name.Value,
			Kind:  SymVariable,
			Type:  recvType,
			IsMut: stmt.Receiver.IsMut,
			Pos:   stmt.Receiver.Name.GetPos(),
		})
		// 注册到借用检查器
		a.bc.RegisterVariable(stmt.Receiver.Name.Value, stmt.Receiver.Name.GetID(), stmt.Receiver.Name.GetPos())
	}

	// 分析函数体（嵌套深度用于拒绝函数体内的 fn 声明）
	a.fnDepth++
	// 函数体顶层的 `y>` 是误用：y> 只属于**值位置**的 if/switch/match 分支，
	// 用来给外层交出值。函数体不是值位置，写在这等于丢弃一个值
	// （用户视角是「yield 到一个没人接收的地方」，比静默忽略更糟）。
	// 之前只在分支体内检查，顶层漏掉了 → `fn main() { y> 1 }` 静默通过。
	for _, y := range directBlockYields(stmt.Body) {
		a.diags.Error(y.GetPos(), "y> 只能用于值位置的 if/switch/match 分支，不能直接写在函数体里")
	}
	a.analyzeBlock(stmt.Body)
	a.fnDepth--

	// 返回完整性：声明了返回类型时，所有执行路径都必须以 r> 结束。
	// void 返回类型本身已由声明检查报错（源码禁止 void），这里不再重复要求 r>。
	declaresVoid := false
	for _, t := range a.currentRetTypes {
		if t != nil && t.Kind == core.TypeVoid {
			declaresVoid = true
		}
	}
	if len(stmt.ReturnTypes) > 0 && !declaresVoid && a.currentRetTypesValid && !blockAlwaysReturns(stmt.Body) {
		a.diags.Error(stmt.GetPos(),
			"函数 '%s' 声明了返回类型，但存在未以 r> 返回的执行路径", funcName)
	}

	// 退出函数作用域
	a.bc.ExitScope(stmt.Body.GetPos())
	a.st.ExitScope()
}

// fnHasRegionVars 判断函数是否标记了作用域 arena 变量
//
// 名字要对得上**跨包限定名**：标记里的 FuncName 是裸名（`ResolveStyle0`），
// 而导入方调用点给的是 `soar.ResolveStyle0`。精确比较会漏判 → 该函数被当作
// 区域继承（返回 Fresh）→ 调用方按 OwnInCalleeRegion 不释放，而它实际返回
// 的是堆克隆 → 每帧每节点泄漏一份本体（soar 的 ResolveStyle0 实测）。
// 匹配规则与 return_summary 的 fnAstForName 后缀匹配一致。
func (a *Analyzer) fnHasRegionVars(funcName string) bool {
	if a == nil || funcName == "" {
		return false
	}
	short := funcName
	if i := strings.LastIndexByte(short, '.'); i >= 0 {
		short = short[i+1:]
	}
	for _, m := range a.markers.All() {
		if !m.InLocalRegion() || m.FuncName == "" {
			continue
		}
		if m.FuncName == funcName || m.FuncName == short {
			return true
		}
		if strings.HasSuffix(funcName, "."+m.FuncName) {
			return true
		}
	}
	return false
}

// structDropper 取结构体的用户析构函数名（约定 impl 里的 fn drop）；
// 空串表示该类型没有自定义析构（走常规 desc 深释放）。
func (a *Analyzer) structDropper(structName string) string {
	if a == nil || structName == "" {
		return ""
	}
	// 必须用完整 key（pkg.Type）查：短名会让导入包的同名类型互相命中。
	return a.structDroppers[structName]
}

// DroppersByID 返回「drop 函数 ID（FNV-1a，16 位十六进制）→ 函数名」。
//
// desc 里的 `D<dropID><cloneID><inner>` 只带 ID；NIR 降级要把字段级用户
// 析构变成**直接调用**（MAL §9.7：析构段由编译期生成，运行时不再查表），
// 因此在这里一次性反查出 ID → 名字，随模块带给降级层。
func (a *Analyzer) DroppersByID() map[string]string {
	if a == nil {
		return nil
	}
	out := make(map[string]string, len(a.structDroppers))
	for _, fn := range a.structDroppers {
		if fn == "" {
			continue
		}
		out[DropperID(fn)] = fn
	}
	return out
}

// ClonersByID 返回「clone 函数 ID（FNV-1a，16 位十六进制）→ 函数名」。
//
// 与 DroppersByID 对称：desc 里的 `D<dropID><cloneID><inner>` 只带 ID，
// 克隆编译期化（S2-E2）需要把它变成对用户 clone 的直接调用。
func (a *Analyzer) ClonersByID() map[string]string {
	if a == nil {
		return nil
	}
	out := make(map[string]string, len(a.structCloners))
	for _, fn := range a.structCloners {
		if fn == "" {
			continue
		}
		out[DropperID(fn)] = fn
	}
	return out
}

// RegionOwnerNIRTable 返回「NIR 类型名 → 是否区域所有者」（MAL §6.1 单一判据）。
//
// 判据本身只有 `core.IsRegionOwner` 一份；语义层在所有分析完成后把它对每个
// 已知类型求值一次，翻译层只做查表（此前 `isMoveStructNIR` 在 NIR 侧复刻了
// 同样的递归推导，两处一旦分叉就会出现 string/泛型边界上的行为差异）。
//
// 键覆盖两种形态：短名（翻译层 `structFields` 的键）与 `pkg.短名`。
// 带载荷枚举的翻译层布局名是 `Xxx_tagged`，一并登记。
func (a *Analyzer) RegionOwnerNIRTable() map[string]bool {
	out := make(map[string]bool)
	if a == nil {
		return out
	}
	a.st.EachTypeSymbol(func(sym *Symbol) {
		if sym.Name == "" || sym.Type == nil {
			return
		}
		owner := core.IsRegionOwner(sym.Type, nil)
		out[sym.Name] = owner
		if sym.Pkg != "" {
			out[sym.Pkg+"."+sym.Name] = owner
		}
		// 翻译层把带载荷枚举登记成 `<名字>_tagged` 的结构体布局名。
		if sym.Kind == SymEnum {
			out[sym.Name+"_tagged"] = owner
			if sym.Pkg != "" {
				out[sym.Pkg+"."+sym.Name+"_tagged"] = owner
			}
		}
	})
	return out
}

// structCloner 取结构体的用户克隆函数名（约定 impl 里的 fn clone）；空串表示没有。
func (a *Analyzer) structCloner(structName string) string {
	if a == nil || structName == "" {
		return ""
	}
	// 必须用完整 key（pkg.Type）查（同 structDropper）。
	return a.structCloners[structName]
}

// StructDroppersGet 导出「结构体名 → 析构函数名」查表函数给翻译器
// （跨边界受控传递与任务捕获释放需要）。
func (a *Analyzer) StructDroppersGet(structName string) string {
	return a.structDropper(structName)
}

// StructClonersGet 导出「结构体名 → 用户克隆函数名」查表函数给翻译器
// （带自定义析构的类型在深克隆描述里需要它）。
func (a *Analyzer) StructClonersGet(structName string) string {
	return a.structCloner(structName)
}

// registerStructCloner 记录某结构体的克隆函数（约定 impl 的 fn clone(self) : T）
func (a *Analyzer) registerStructCloner(structName, pkgPrefix, methodName string) {
	if structName == "" || methodName == "" {
		return
	}
	// 调用名必须与 NIR 函数名一致，两种上下文命名不同：
	//   本包编译（pkgPrefix=""）→ `Struct.method`（符号 Struct_method）；
	//   包被加载进调用方（pkgPrefix="sync"）→ `sync.Struct.method`
	//   （符号 sync_Struct_method）。
	// 此前主包记成裸 `clone` → desc 的 cloneID 与 codegen 登记对不上，
	// S2-E2 改成直接调用后表现为 `undefined symbol: clone`。
	full := methodName
	if pkgPrefix != "" {
		full = pkgPrefix + "." + structName + "." + methodName
	} else {
		full = structName + "." + methodName
	}
	key := structName
	if pkgPrefix != "" {
		key = pkgPrefix + "." + structName
	}
	a.structCloners[key] = full
}

// registerStructDropper 记录某结构体的析构函数（pkg 限定名用于生成的调用名）
func (a *Analyzer) registerStructDropper(structName, pkgPrefix, methodName string) {
	if structName == "" || methodName == "" {
		return
	}
	// 生成的调用名必须能映射到 impl 方法（NIR 名为 Struct.method /
	// pkg.Struct.method）。主包结构体此前只记 "drop" → 链接期未定义符号。
	full := methodName
	if pkgPrefix != "" {
		full = pkgPrefix + "." + structName + "." + methodName
	} else {
		full = structName + "." + methodName
	}
	key := structName
	if pkgPrefix != "" {
		key = pkgPrefix + "." + structName
	}
	a.structDroppers[key] = full
}

// IsFuncInherited 判断函数是否区域继承（退出不回收 arena 帧）
func (a *Analyzer) genericFuncForName(name string) *parser.FnStmt {
	if a == nil || a.st == nil {
		return nil
	}
	if def := a.st.GenericFunc(name); def != nil {
		return def
	}
	// 本文件私有泛型：按当前文件取内部唯一名（不同文件允许同名）
	if a.currentPkg != "" && a.currentFile != "" && core.IsFilePrivateName(name) {
		key := core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, name)
		if def := a.st.GenericFunc(key); def != nil {
			return def
		}
	}
	for key, def := range a.st.genericFuncs {
		if def == nil {
			continue
		}
		if strings.HasSuffix(key, "."+name) || strings.HasSuffix(name, "."+key) {
			return def
		}
	}
	return nil
}

// callAstForName 按**调用点写出的名字**查找函数的 AST 条目（含泛型）。
//
// 为什么不能只用 `a.fnAsts[name]`：包级函数在 fnAsts 里的登记键是**限定名**——
// 共享/导出名是 `pkg.Name`，本文件私有名是 `pkg._f<hash>_Name`
// （registerPackageFileDecls）。包体内部（以及 Analyzer.AnalyzeSpecializedFunc
// 的特化窗口）的调用点写的是**短名**，直接查表必然落空。
//
// 落空的后果不是「查不到」这么温和：registerPackageFileDecls 对返回类型具体的
// 泛型函数还会用 `core.NewFuncType(nil, retType)`（**0 个形参**）注册一个
// SymFunction 只用于返回类型推断；包内调用点因此拿到 0 形参的 funcType，
// 而 isGenericCall 判定同样落空 → 参数个数检查按 0 个形参执行 →
// `fn Boxer<T>(xs []T) : i64` 在包内被调用报
// 「函数调用参数数量不匹配: 期望 0 个参数, 得到 1 个」（实测）。
//
// 依次尝试：原名 → 本文件私有内部名 → 当前包限定名。
func (a *Analyzer) callAstForName(name string) *fnEntry {
	if a == nil || name == "" {
		return nil
	}
	if e := a.fnAsts[name]; e != nil {
		return e
	}
	if a.currentPkg != "" && a.currentFile != "" {
		if core.IsFilePrivateName(name) {
			if e := a.fnAsts[core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, name)]; e != nil {
				return e
			}
		}
		if !strings.Contains(name, ".") {
			if e := a.fnAsts[a.currentPkg+"."+name]; e != nil {
				return e
			}
		}
	}
	return nil
}

// callGenericAst 取调用目标的**泛型**声明条目；非泛型/找不到返回 nil。
func (a *Analyzer) callGenericAst(name string) *fnEntry {
	e := a.callAstForName(name)
	if e == nil || e.stmt == nil || len(e.stmt.TypeParams) == 0 {
		return nil
	}
	return e
}

// fnAstForName 按源码名或包限定后缀查找普通函数 AST。
func (a *Analyzer) fnAstForName(name string) *fnEntry {
	if a == nil {
		return nil
	}
	if e := a.fnAsts[name]; e != nil {
		return e
	}
	if a.currentPkg != "" && a.currentFile != "" && core.IsFilePrivateName(name) {
		key := core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, name)
		if e := a.fnAsts[key]; e != nil {
			return e
		}
	}
	for key, e := range a.fnAsts {
		if e == nil || e.stmt == nil {
			continue
		}
		if strings.HasSuffix(key, "."+name) || strings.HasSuffix(name, "."+key) {
			return e
		}
		// 方法调用：调用点名字是接收者变量名（`s.next`），而键是类型名
		// （`S.next`）。先按接收者的静态类型精确解析；解析不到再退化为
		// 方法短名，但只在候选**唯一**时采用——多个类型有同名方法时
		// map 遍历顺序会让摘要随机指向另一个方法（不安全方向）。
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			recv, method := name[:i], name[i+1:]
			if sym := a.st.Resolve(recv); sym != nil && sym.Type != nil && sym.Type.Name != "" {
				if e := a.fnAsts[methodKeyOf(sym.Type, method)]; e != nil {
					return e
				}
			}
			var match *fnEntry
			count := 0
			for key, e := range a.fnAsts {
				if e == nil || e.stmt == nil {
					continue
				}
				if j := strings.LastIndexByte(key, '.'); j >= 0 && key[j+1:] == method {
					match = e
					count++
				}
			}
			if count == 1 {
				return match
			}
		}
	}
	return nil
}

// fnAstAmbiguous 方法短名对应多个类型的方法体：摘要必须按「未知」处理
// （保守地视为区域继承），不能随机挑一个。
func (a *Analyzer) fnAstAmbiguous(name string) bool {
	if a == nil {
		return false
	}
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	method := name[i+1:]
	count := 0
	for key, e := range a.fnAsts {
		if e == nil || e.stmt == nil {
			continue
		}
		if j := strings.LastIndexByte(key, '.'); j >= 0 && key[j+1:] == method {
			count++
			if count > 1 {
				return true
			}
		}
	}
	return false
}

// PackageFileASTs 导出「文件路径 → 已解析包 AST」。
//
// 翻译器必须用这份 AST，而不是自己重新 Parse：MemoryMarkers 按 NodeID
// 索引，而 NodeID 每次 Parse 都会新分配。重新解析会让跨包函数体里的
// arena/OwnInCalleeRegion 标记全部失配（见 analyzer.go 的 pkgFileASTs 注释）。
func (a *Analyzer) PackageFileASTs() map[string]*parser.Program {
	if a == nil {
		return nil
	}
	return a.pkgFileASTs
}

// InheritedReturnTypes 导出区域继承函数返回类型的结构化描述（§8 D3）。
// 翻译器用它发射 ConstDesc，不再解析描述串。
func (a *Analyzer) InheritedReturnTypes() map[string]*core.DropType {
	if a == nil {
		return nil
	}
	// P5：从返回来源摘要派生继承集合，不再维护独立的 fnInherit 表。
	inherited := func(name string) bool { return a.IsFuncInherited(name) }
	candidates := make(map[string]bool)
	for name := range a.fnAsts {
		candidates[name] = true
	}
	if a.st != nil {
		for name := range a.st.genericFuncs {
			candidates[name] = true
		}
	}
	out := make(map[string]*core.DropType, len(candidates))
	for name := range candidates {
		if !inherited(name) {
			continue
		}
		sym := a.resolveFuncSym(name)
		if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeFunc || sym.Type.ReturnType == nil {
			continue
		}
		out[name] = a.dropTypeOf(sym.Type.ReturnType)
	}
	return out
}

// resolveFuncSym 按短名或限定名后缀解析函数符号。
//
// 与 fnAstForName 的后缀匹配保持一致：跨包函数的符号是 `pkg.Func`，
// 而 fnInherit 里存的是短名 `Func`。
func (a *Analyzer) resolveFuncSym(name string) *Symbol {
	if a == nil || a.st == nil {
		return nil
	}
	// 这是编译器内部的元数据查找（取函数签名用于继承/drop 判定与返回
	// 摘要），不是源码里的跨文件访问。此时 activeFile 可能停留在上一次
	// 分析的任意文件（尤其 finalizeReturnSummaries 的遍历），直接用
	// Resolve 会把被查函数误报成「本文件私有被跨文件访问」——实测多文件
	// 项目中 fn main 被这样误报。查符号期间临时关掉可见性诊断。
	saved := a.st.suppressFilePrivate
	a.st.SetSuppressFilePrivate(true)
	sym := a.st.Resolve(name)
	a.st.SetSuppressFilePrivate(saved)
	if sym != nil {
		return sym
	}
	// 后缀匹配：跨包函数在全局作用域登记为 `pkg.Func`
	if a.st.global != nil {
		for key, sym := range a.st.global.symbols {
			if strings.HasSuffix(key, "."+name) {
				return sym
			}
		}
	}
	return nil
}

// AnalyzeSpecializedFunc 分析泛型特化函数体（单态化后补语义分析）
//
// 泛型函数在 pass1 被跳过；translator 单态化生成特化函数时回调本方法，
// 为特化体补上类型检查、借用分析和内存标记（drop 描述串）。
// 特化函数体与泛型共享同一份 AST，因此 marker 必须放在独立表中返回
// （同一泛型的多个特化 NodeID 相同，合并会互相覆盖 FuncName/DropDesc）。
//
// typeParams: 类型参数名 → 具体类型名（语义层名字，如 "T"→"i64"/"MyStruct"），
// 在函数作用域外层临时注入符号表，供 ResolveTypeName 解析。
// sourceName: 泛型定义的源码名（参数效果表按源码名登记；特化名查不到）。
// 返回本次分析产生的 marker 表（nil 表示无体可析）。
func (a *Analyzer) AnalyzeSpecializedFunc(fn *parser.FnStmt, typeParams map[string]string, sourceName string) *MemoryMarkers {
	if fn == nil || fn.Body == nil {
		return nil
	}
	// 参数效果按源码名查询：调用点也是按源码名（基础函数名）决定是否转移
	// 实参所有权，两侧必须一致，否则会出现「调用方不动 + 被调方释放」双释放。
	savedEffectOverride := a.paramEffectOverride
	a.paramEffectOverride = sourceName
	defer func() { a.paramEffectOverride = savedEffectOverride }()

	// 跨包泛型特化：特化体按所属包的上下文分析（sourceName 形如 lib.Box_string.New / lib.Make），
	// 否则包内以短名引用的类型（如 Box<T>）会被误判为「必须使用包限定名」。
	savedActivePkg := a.st.ActivePackage()
	savedCurrentPkg, savedCurrentFile := a.currentPkg, a.currentFile
	if idx := strings.IndexByte(sourceName, '.'); idx > 0 {
		a.st.SetActivePackage(sourceName[:idx])
		a.currentPkg = sourceName[:idx]
	}
	// 声明文件同样要还原：特化体在**调用点**分析，currentFile 是调用方的。
	// 文件私有全局值/函数按声明文件判定可见性，用错文件会把合法引用判成
	// 跨文件访问或直接查不到。
	if declFile := fn.GetPos().File; declFile != "" {
		a.currentFile = declFile
		a.st.SetActiveFile(declFile)
	}
	defer func() {
		a.st.SetActivePackage(savedActivePkg)
		a.currentPkg, a.currentFile = savedCurrentPkg, savedCurrentFile
		a.st.SetActiveFile(savedCurrentFile)
	}()

	// 特化分析的 marker 单独收集（避免与主程序/其他特化的 NodeID 冲突）
	// 借用检查器（ExitScope 写 NeedDrop/DropDesc）必须同步切换到新表
	savedMarkers := a.markers
	a.markers = NewMemoryMarkers()
	savedBcMarkers := a.bc.SetMarkers(a.markers)
	defer func() {
		a.markers = savedMarkers
		a.bc.SetMarkers(savedBcMarkers)
	}()

	// 类型参数注入：临时作用域（analyzeFn 的函数作用域是其子作用域，可见）
	scopeName := "__typeparam_" + fn.Name.Value
	a.st.EnterScope(scopeName)
	defer a.st.ExitScope()
	// 包级全局值的短名。
	//
	// collectPackageGlobals 只把短名定义在**逐文件的临时作用域**里（常量求值/
	// 类型推断用完就退出了），限定名 `pkg.name` 才留在全局作用域。特化体重
	// 分析发生在包体分析之后，此时短名已不可见 → 泛型函数体里引用同包的
	// `val threshold := 12` 报「未定义的标识符」（实测 sort.nsr 的
	// `insertThreshold`）。这里按声明文件的可见性规则补登记一次：
	//   · 文件私有名（小写开头）只在声明文件可见；
	//   · 共享/导出名同包处处可见。
	for _, gi := range a.globalList {
		if gi.Pkg != a.currentPkg {
			continue
		}
		if core.IsFilePrivateName(gi.Name) && gi.File != "" && gi.File != a.currentFile {
			continue
		}
		a.defineGlobalShort(gi.Name, gi)
	}
	// 包内**函数**的短名：同一条理由缺了它。包体分析用逐文件作用域
	// （analyzePackageFiles 里 EnterScope/ExitScope），分析完就退出，短名
	// 不再可见；特化体在调用点分析，此时 `val x := AppendStr(...)` 里的
	// 短名解析失败 → 类型推断退化成 i64 → DropKind=""、NeedDrop=false →
	// 该变量永不释放（soar 的 StBuild 里 `val anc2 := AppendStr(anc, …)`
	// 每帧泄漏一个 []string：每节点一次）。
	//
	// 只登记**包级函数**（键 `pkg.Name`、无接收者）：方法键是
	// `pkg.Type.method`，短名 `method` 绝不能在包作用域里可见，否则
	// `x.toString()` 会被解析成包级函数 `fmt.toString`（实测炸掉 fmt）。
	//
	// **intrinsic（`__` 前缀）不登记**：它们不需要短名——调用点的存在性
	// 检查已按 AllowIntrinsic 放行。登记了反而有害：`__print` 在符号表里
	// 带签名，于是实参类型检查开始生效，而 `x.toString()` 的语义层返回
	// 类型本来就推断不出来（`i64.toString` 是 NIR 层生成的内建）→ 误报
	// 「参数 1 类型不匹配: 期望 'string', 得到 'i64'」（实测炸掉 fmt）。
	if a.currentPkg != "" {
		prefix := a.currentPkg + "."
		for name, entry := range a.fnAsts {
			if entry == nil || entry.stmt == nil || entry.stmt.Name == nil {
				continue
			}
			if entry.pkg != a.currentPkg || entry.stmt.Receiver != nil ||
				len(entry.stmt.TypeParams) > 0 || entry.stmt.IsIntrinsic {
				continue
			}
			if !strings.HasPrefix(name, prefix) {
				continue
			}
			short := name[len(prefix):]
			// 方法键（`Type.method`）与文件私有内部名（`_f<hash>_name`）
			// 都不以短名暴露。
			if short == "" || strings.Contains(short, ".") || strings.HasPrefix(short, "_f") {
				continue
			}
			if a.st.ResolveInCurrent(short) != nil {
				continue
			}
			if sym := a.st.Resolve(name); sym != nil {
				_ = a.st.Define(&Symbol{
					Name:        short,
					Kind:        sym.Kind,
					Type:        sym.Type,
					ExportLevel: sym.ExportLevel,
					Pkg:         sym.Pkg,
					File:        sym.File,
				})
			}
		}
	}
	// 同时登记类型参数绑定（canonicalGenericArg / 泛型实例名依赖它把 T 解析为具体类型），
	// 否则特化体内 `Box<T> { ... }` 会被当作未绑定占位而跳过实例化/类型校验。
	tpBindings := make(map[string]string, len(typeParams))
	for name, typeName := range typeParams {
		tpBindings[name] = typeName
	}
	a.st.BindTypeParams(tpBindings)
	defer a.st.UnbindTypeParams()
	for name, typeName := range typeParams {
		t := ResolveTypeName(typeName, a.st)
		if t == nil {
			if sym := a.st.Resolve(typeName); sym != nil && (sym.Kind == SymStruct || sym.Kind == SymEnum) {
				t = sym.Type
			}
		}
		if t == nil {
			// 具体类型无法解析：退化为 int（desc 惰性、只影响不释放方向，安全）
			t = core.I64Type
		}
		// 以 SymStruct 身份注入：ResolveTypeName 经由 sym.Type 返回具体类型
		a.st.Define(&Symbol{
			Name: name,
			Kind: SymStruct,
			Type: t,
		})
	}

	// 分析函数体（fn.Name 已是特化名 → marker.FuncName 与 NIR 函数名一致）
	// 临时放开 __ 内部函数限制：标准库泛型体（如 fmt.Println）合法调用 intrinsic
	savedAllowIntrinsic := a.AllowIntrinsic
	a.AllowIntrinsic = true
	a.analyzeFn(fn)
	a.AllowIntrinsic = savedAllowIntrinsic

	result := a.markers
	return result
}

// analyzeImpl 分析 impl 块
func (a *Analyzer) analyzeImpl(stmt *parser.ImplStmt) {
	// 泛型 impl：方法体在单态化回调中分析（规范 §3.3），此处不重复分析
	if stmt.StructName != nil && (len(stmt.TypeParams) > 0 || strings.Contains(stmt.StructName.Value, "<")) {
		return
	}
	// impl 必须绑定已声明的结构体（内置类型扩展除外）
	if stmt.StructName != nil && stmt.StructName.Value != "" {
		name := stmt.StructName.Value
		if a.st.Resolve(name) == nil && core.ResolveTypeName(name) == nil {
			a.diags.Error(stmt.StructName.GetPos(), "impl 的结构体 '%s' 未定义", name)
			return
		}
	}
	// 接口实现校验（检查是否实现了接口的所有方法）
	if stmt.Interface != nil && stmt.StructName != nil {
		a.verifyInterfaceImpl(stmt, stmt.StructName.Value, stmt.Interface.Value)
	}

	for _, method := range stmt.Methods {
		// 接收者类型补全：`fn self.Method(...)` 的 TypeName 在解析器里记为
		// "self"。这里替换为 impl 的结构体名，否则 analyzeFn 会把 self 当成
		// 未知指针类型 → `self.field.Method()` 的字段类型推断失败 →
		// 自定义并发模型（基于 sync.Atomic/Semaphore 字段）的挂起效果漏判。
		if method.Receiver != nil && stmt.StructName != nil &&
			(method.Receiver.TypeName == nil || method.Receiver.TypeName.Value == "" ||
				method.Receiver.TypeName.Value == "self") {
			method.Receiver.TypeName = &parser.Identifier{Value: stmt.StructName.Value}
		}
		// 方法 AST 以 `Type.method` 登记（D365）。
		//
		// 参数效果分析（只读/mut 判定）与挂起效果分析都按「限定名」查 fnAsts，
		// 而 analyzeFn 只登记了裸方法名（`bump`）。此前主程序的 impl 方法因此
		// 在效果表里查不到：`mut` 形参被当作普通形参、调用点传值，而被调方
		// 的签名是 `i64*`（mut 参数按引用）→ ABI 不匹配，实测
		// `rs[0].bump(10)` 直接段错误。泛型（generics.go）与跨包
		// （packageload.go）路径早已这样登记，主程序路径漏了。
		if stmt.StructName != nil && method.Name != nil {
			key := methodKeyForName(a.methodPkg(), stmt.StructName.Value, method.Name.Value)
			if _, exists := a.fnAsts[key]; !exists {
				a.fnAsts[key] = &fnEntry{stmt: method}
			}
		}
		// 约定：impl 中名为 clone 的方法 = 该类型的克隆（跨边界显式复制所有权）
		if stmt.StructName != nil && method.Name != nil && method.Name.Value == "clone" &&
			method.Receiver != nil && len(method.Params) == 0 {
			// 普通结构体的 `.clone()` 固定为编译器内置深拷贝，用户定义永远不会
			// 被调用；只有含自定义析构（fn drop）的句柄包装类型才允许自定义 clone。
			if !a.structDropDecls[stmt.StructName.Value] {
				a.diags.Error(method.GetPos(),
					"普通结构体的 '.clone()' 由编译器内置深拷贝，不能定义 'fn self clone()'")
			} else {
				a.registerStructCloner(stmt.StructName.Value, a.methodPkg(), "clone")
			}
		}
		// 约定：impl 中名为 drop 的方法 = 该类型的析构函数
		if stmt.StructName != nil && method.Name != nil && method.Name.Value == "drop" {
			a.registerStructDropper(stmt.StructName.Value, a.methodPkg(), "drop")
			// 析构在作用域收尾处同步执行，不得挂起（否则收尾点成为隐藏挂起点）
			if blocksSuspend(a, method) {
				a.diags.Error(method.GetPos(), "析构函数 'drop' 不得包含挂起点（作用域收尾是同步路径）")
			}
		}
		savedImplType := a.currentImplType
		if stmt.StructName != nil {
			a.currentImplType = stmt.StructName.Value
		}
		a.analyzeFn(method)
		a.currentImplType = savedImplType
	}
}

// blocksSuspend 判断方法体是否含挂起点（析构不得挂起）
func blocksSuspend(a *Analyzer, method *parser.FnStmt) bool {
	if method == nil || method.Body == nil {
		return false
	}
	for _, st := range method.Body.Stmts {
		if a.stmtHasSuspend(st) {
			return true
		}
	}
	return false
}

// interfaceKeyAliases 返回接口名的查找键：写出的名字（可能是 pkg.Interface）
// 以及去掉包限定后的短名。
func interfaceKeyAliases(name string) []string {
	keys := []string{name}
	if i := strings.LastIndex(name, "."); i >= 0 && i+1 < len(name) {
		keys = append(keys, name[i+1:])
	}
	return keys
}

// verifyInterfaceImpl 验证 impl 块是否实现了接口的所有方法
func (a *Analyzer) verifyInterfaceImpl(stmt *parser.ImplStmt, typeName, ifaceName string) {
	var ifaceMethods []parser.MethodSig
	exists := false
	for _, key := range interfaceKeyAliases(ifaceName) {
		if m, ok := a.interfaceDefs[key]; ok {
			ifaceMethods, exists = m, true
			break
		}
	}
	if !exists {
		a.diags.Error(stmt.Pos, "接口 '%s' 未定义", ifaceName)
		return
	}

	// 构建已实现方法的集合（按方法名 → 方法定义，用于签名比对）
	implementedMethods := make(map[string]*parser.FnStmt)
	for _, method := range stmt.Methods {
		if method != nil && method.Name != nil {
			implementedMethods[method.Name.Value] = method
		}
	}

	// 检查是否实现了接口的所有方法，并逐一比对签名（参数个数/类型/返回类型）
	for _, ifaceMethod := range ifaceMethods {
		if ifaceMethod.Name == nil {
			continue
		}
		methodName := ifaceMethod.Name.Value
		impl, ok := implementedMethods[methodName]
		if !ok {
			a.diags.Error(stmt.Pos, "类型 '%s' 未实现接口 '%s' 的方法 '%s'", typeName, ifaceName, methodName)
			continue
		}
		a.checkInterfaceMethodSignature(typeName, ifaceName, impl, ifaceMethod)
	}
}

// checkInterfaceMethodSignature 比对实现方法与接口方法签名的参数个数、各参数类型与返回类型。
// 仅覆盖非泛型 impl（泛型 impl 的接口一致性本轮不做）。
func (a *Analyzer) checkInterfaceMethodSignature(typeName, ifaceName string, impl *parser.FnStmt, ifaceMethod parser.MethodSig) {
	methodName := ifaceMethod.Name.Value
	// 接口方法签名可能带接收者 `self`（`fn toString(self)`），实现方法的接收者
	// 独立存放在 Receiver，不在 Params 中；比对前剥离接口侧的前导 self。
	ifaceParams := ifaceMethod.Params
	if len(ifaceParams) > 0 && ifaceParams[0].Name != nil && ifaceParams[0].Name.Value == "self" {
		ifaceParams = ifaceParams[1:]
	}
	// 参数个数（两端均不含接收者）
	if len(impl.Params) != len(ifaceParams) {
		a.diags.Error(impl.GetPos(),
			"类型 '%s' 的方法 '%s' 参数数量与接口 '%s' 不一致: 期望 %d 个，得到 %d 个",
			typeName, methodName, ifaceName, len(ifaceParams), len(impl.Params))
		return
	}
	// 各参数类型
	for i := range ifaceParams {
		want := ifaceParams[i].Type
		got := impl.Params[i].Type
		if want == nil || got == nil {
			continue
		}
		wt := ResolveTypeName(want.Value, a.st)
		gt := ResolveTypeName(got.Value, a.st)
		if wt != nil && gt != nil && !wt.Equals(gt) {
			a.diags.Error(impl.Params[i].Type.GetPos(),
				"类型 '%s' 的方法 '%s' 第 %d 个参数类型与接口 '%s' 不一致: 期望 '%s'，得到 '%s'",
				typeName, methodName, i+1, ifaceName, wt.String(), gt.String())
		}
	}
	// 返回类型（接口单个返回类型；实现多个返回视为不一致）
	hasIfaceRet := ifaceMethod.ReturnType != nil
	implRetCount := 0
	for _, r := range impl.ReturnTypes {
		if r != nil {
			implRetCount++
		}
	}
	if hasIfaceRet {
		if implRetCount != 1 {
			a.diags.Error(impl.GetPos(),
				"类型 '%s' 的方法 '%s' 返回类型与接口 '%s' 不一致: 期望 1 个返回类型 '%s'，得到 %d 个",
				typeName, methodName, ifaceName, ifaceMethod.ReturnType.Value, implRetCount)
			return
		}
		wt := ResolveTypeName(ifaceMethod.ReturnType.Value, a.st)
		gt := ResolveTypeName(impl.ReturnTypes[0].Value, a.st)
		if wt != nil && gt != nil && !wt.Equals(gt) {
			a.diags.Error(impl.ReturnTypes[0].GetPos(),
				"类型 '%s' 的方法 '%s' 返回类型与接口 '%s' 不一致: 期望 '%s'，得到 '%s'",
				typeName, methodName, ifaceName, wt.String(), gt.String())
		}
	} else if implRetCount > 0 {
		a.diags.Error(impl.ReturnTypes[0].GetPos(),
			"类型 '%s' 的方法 '%s' 返回类型与接口 '%s' 不一致: 接口无返回值，实现却返回 '%s'",
			typeName, methodName, ifaceName, impl.ReturnTypes[0].Value)
	}
}

// isChanRecvExpr 判断表达式是否是 `ch.recv()`（不含 select 分支）。
// 用于区分「无分配 Option（帧内）」与「堆 Option（select）」。
func isChanRecvExpr(e parser.Expr) bool {
	// `ch.recv()!` 是 SuspendExpr（挂起标记），内层才是 CallExpr。
	if se, ok := e.(*parser.SuspendExpr); ok {
		e = se.Value
	}
	call, ok := e.(*parser.CallExpr)
	if !ok {
		return false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." || len(call.Args) != 0 {
		return false
	}
	id, ok := infix.Right.(*parser.Identifier)
	return ok && id.Value == "recv"
}

// suspendFuncValueCallee 判断初始化表达式是否为「具名函数的引用」（作为一等值），
// 返回其名字；不是则 ok=false。用于在赋值点检查「挂起函数不能当函数值」（D378）。
//
// 只识别裸标识符与包限定点链（pkg.Func / Type.static）——闭包字面量由
// nir/state 的 closureMaySuspend 单独拒绝，无需在此处理。
func (a *Analyzer) suspendFuncValueCallee(e parser.Expr) (string, bool) {
	switch x := e.(type) {
	case *parser.Identifier:
		// 先看是不是具名函数（包级函数在 fnAsts 里）；命中即函数引用。
		// 注意：包级函数也能被 st.Resolve 查到，所以**不能**先按「解析到
		// 符号就判定为本地变量」——那会把包级函数误判掉。
		if _, ok := a.fnAsts[x.Value]; ok {
			return x.Value, true
		}
		for n := range a.fnAsts {
			if strings.HasSuffix(n, "."+x.Value) {
				return n, true
			}
		}
		return "", false
	case *parser.InfixExpr:
		if x.Operator != "." {
			return "", false
		}
		// 只处理纯标识符点链
		var segs []string
		var walk func(parser.Expr) bool
		walk = func(n parser.Expr) bool {
			switch y := n.(type) {
			case *parser.Identifier:
				segs = append([]string{y.Value}, segs...)
				return true
			case *parser.InfixExpr:
				if y.Operator != "." {
					return false
				}
				if !walk(y.Left) {
					return false
				}
				if rid, ok := y.Right.(*parser.Identifier); ok {
					segs = append(segs, rid.Value)
					return true
				}
				return false
			}
			return false
		}
		if !walk(x) || len(segs) < 2 {
			return "", false
		}
		name := strings.Join(segs, ".")
		if _, ok := a.fnAsts[name]; ok {
			return name, true
		}
		for n := range a.fnAsts {
			if strings.HasSuffix(n, "."+name) || strings.HasSuffix(name, "."+n) {
				return n, true
			}
		}
		return "", false
	}
	return "", false
}

// aliasStructDropper 同时登记「可见别名.Type → 同一析构符号」。
//
// 包内类型对象按**规范包名**或**导入别名**两种身份出现：Type.Pkg 可能是
// 别名（加载窗口），而 NIR 定义/描述串按规范包名。两种 key 都指向同一个
// 规范符号，避免别名导入时 desc 查不到析构（不生成 drop 或链接到别名符号）。
func (a *Analyzer) aliasStructDropper(aliasPkg, structName, fn string) {
	if a == nil || aliasPkg == "" || structName == "" || fn == "" {
		return
	}
	a.structDroppers[aliasPkg+"."+structName] = fn
}

func (a *Analyzer) aliasStructCloner(aliasPkg, structName, fn string) {
	if a == nil || aliasPkg == "" || structName == "" || fn == "" {
		return
	}
	a.structCloners[aliasPkg+"."+structName] = fn
}
