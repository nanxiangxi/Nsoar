package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strings"
)

// callMaySuspend 判断一次调用是否可能挂起：
//
//	Task.wait / Chan.send / Chan.recv / 可挂起用户函数（含方法）。
func (a *Analyzer) callMaySuspend(call *parser.CallExpr) bool {
	if call == nil {
		return false
	}
	if infix, ok := call.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		right, rok := infix.Right.(*parser.Identifier)
		if !rok {
			return false
		}
		if recvType := InferExprType(infix.Left, a.st); recvType != nil {
			switch recvType.Kind {
			case core.TypeTask:
				return right.Value == "wait"
			case core.TypeChan:
				return right.Value == "send" || right.Value == "recv"
			case core.TypeStruct:
				return a.fnMaySuspend(methodKeyOf(recvType, right.Value))
			}
		}
		if left, ok := infix.Left.(*parser.Identifier); ok {
			return a.fnMaySuspend(left.Value + "." + right.Value)
		}
		return false
	}
	if id, ok := call.Func.(*parser.Identifier); ok {
		// 运行时挂起点内建：time.Sleep / __sleep_ms / 同步原语等待
		if id.Value == "__sleep_ms" || id.Value == "__park_wait" ||
			id.Value == "__net_accept" || id.Value == "__net_read" ||
			id.Value == "__net_write" || id.Value == "__net_connect" ||
			id.Value == "__net_udp_sendto" || id.Value == "__net_udp_recv" ||
			id.Value == "__os_proc_read" || id.Value == "__os_proc_read_err" ||
			id.Value == "__os_proc_write" ||
			id.Value == "__tls_connect" || id.Value == "__tls_read" ||
			id.Value == "__tls_accept" ||
			id.Value == "__tls_write" {
			return true
		}
		// 显式类型实参的泛型调用 `f<i64>(...)`：标识符里带 `<...>`，而
		// fnAsts 的登记键是**基础函数名**。归一化在 fnMaySuspend 里统一做
		// （裸名与 `pkg.f<i64>` 两种形态都要处理）。
		return a.fnMaySuspend(id.Value)
	}
	return false
}

// fnMaySuspend 函数体是否包含挂起调用（记忆化 + 环保护）
//
// **名字必须先归一化再查缓存**。源码里的短名调用（`flatX(...)`）与 fnAsts
// 的登记名（`parser.flatX`）不同；此前先在短名下查缓存/环保护、之后才把
// name 改成登记名，于是：
//   - 缓存写在 `parser.flatX` 下，下次用 `flatX` 查还是 miss；
//   - 环保护登记在 `parser.flatX` 下，递归回到 `flatX` 时查不到 → 没保护。
//
// 两者叠加让「函数体里 N 个自我调用点」退化成 N^深度（实测 10 个调用点
// 要 25 秒，flatten.nsr 的 45 个直接编不动）。
func (a *Analyzer) fnMaySuspend(name string) bool {
	if name == "" {
		return false
	}
	// 显式类型实参的泛型调用 `f<i64>(...)` / `pkg.f<i64>(...)`：名字里带
	// `<...>`，而 fnAsts 的登记键是**基础函数名**（`f` / `pkg.f`）。若不剥离，
	// 整条链查不到 → 函数体内的挂起点漏判 → 调用点漏写 `!` 被放行
	// （实测裸名 `Sleepy<i64>(5)` 与限定名 `lib.Sleepy<i64>(5)` 均编译通过，
	// 而推断式 `Sleepy(5)` 正确报错）。
	//
	// 归一化放在这里（所有调用形态的汇合点）而不是 callMaySuspend 的某个
	// 分支：裸标识符与 InfixExpr 两条路径都会最终落到本函数。只在 base 确实
	// 解析为已登记的泛型声明时才剥离，避免把同名普通函数误判。
	if base, _, has := splitGenericTypeName(name); has {
		if a.callGenericAst(base) != nil {
			name = base
		}
	}
	// 归一化：短名 → fnAsts 里的登记名（包限定或「类型.方法」）
	if _, ok := a.fnAsts[name]; !ok {
		// 本文件私有函数（小写开头）的登记键是 `pkg._f<hash>_name`，后缀
		// 匹配 `"."+name` 永远落空 → 私有函数的挂起效果被漏判。
		// 这条与 callAstForName / isReadOnlyParam / mutParamFlags 的私有回查
		// 是同一套规则（05_naming.md §4）：登记键带文件哈希。
		if a.currentPkg != "" && a.currentFile != "" && !strings.Contains(name, ".") &&
			core.IsFilePrivateName(name) {
			if _, ok2 := a.fnAsts[core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, name)]; ok2 {
				name = core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, name)
			}
		}
	}
	if _, ok := a.fnAsts[name]; !ok {
		for n := range a.fnAsts {
			if strings.HasSuffix(n, "."+name) {
				name = n
				break
			}
		}
	}
	if v, ok := a.maySuspendCache[name]; ok {
		return v
	}
	if a.suspendVisiting[name] {
		return false
	}
	entry := a.fnAsts[name]
	if entry == nil || entry.stmt == nil || entry.stmt.Body == nil {
		a.maySuspendCache[name] = false
		return false
	}
	a.suspendVisiting[name] = true
	found := a.blockHasSuspend(entry.stmt.Body)
	delete(a.suspendVisiting, name)
	a.maySuspendCache[name] = found
	return found
}

func (a *Analyzer) blockHasSuspend(block *parser.BlockStmt) bool {
	if block == nil {
		return false
	}
	for _, stmt := range block.Stmts {
		if a.stmtHasSuspend(stmt) {
			return true
		}
	}
	return false
}

func (a *Analyzer) stmtHasSuspend(stmt parser.Stmt) bool {
	switch s := stmt.(type) {
	case *parser.ValStmt:
		for _, v := range s.Values {
			if a.exprHasSuspend(v) {
				return true
			}
		}
	case *parser.ExprStmt:
		return a.exprHasSuspend(s.Expr)
	case *parser.ReturnStmt:
		for _, v := range s.Values {
			if a.exprHasSuspend(v) {
				return true
			}
		}
	case *parser.IfStmt:
		if a.exprHasSuspend(s.Condition) || a.blockHasSuspend(s.Consequence) {
			return true
		}
		if s.Alternative != nil {
			return a.stmtHasSuspend(s.Alternative)
		}
	case *parser.ForStmt:
		if s.Init != nil && a.stmtHasSuspend(s.Init) {
			return true
		}
		if a.exprHasSuspend(s.Condition) || a.exprHasSuspend(s.IterExpr) {
			return true
		}
		if s.Update != nil && a.stmtHasSuspend(s.Update) {
			return true
		}
		return a.blockHasSuspend(s.Body)
	case *parser.SwitchStmt:
		if a.exprHasSuspend(s.Subject) {
			return true
		}
		for _, c := range s.Cases {
			for _, v := range c.Values {
				if a.exprHasSuspend(v) {
					return true
				}
			}
			if a.blockHasSuspend(c.Body) {
				return true
			}
		}
		return a.blockHasSuspend(s.Default)
	case *parser.SelectStmt:
		// select **带 default** 分支时不会挂起：所有通道都不就绪就立即返回
		// （只有分支体内的 `!` 调用才可能挂起，故仍需扫描分支体）。
		// 这一点直接决定「循环回边是否插 safepoint」——若把带 default 的
		// select 当挂起点，纯轮询循环（select+default）回边就不插 safepoint，
		// 单 worker 下这种循环会**饿死同 worker 的其他任务**（实测：轮询任务
		// 转 80 万次而生产者一次都没跑）。无 default 的 select 是真挂起点，
		// 保持「含它的函数对调用方视为可能挂起」。
		if s.Default != nil {
			for _, arm := range s.Arms {
				if a.blockHasSuspend(arm.Body) {
					return true
				}
			}
			return false
		}
		return true
	case *parser.MatchStmt:
		if a.exprHasSuspend(s.Subject) {
			return true
		}
		for _, c := range s.Cases {
			if a.exprHasSuspend(c.Pattern) || a.blockHasSuspend(c.Body) {
				return true
			}
		}
		return a.blockHasSuspend(s.Wildcard)
	case *parser.DeferStmt:
		return a.exprHasSuspend(s.Expr)
	case *parser.BlockStmt:
		return a.blockHasSuspend(s)
	case *parser.UnsafeStmt:
		// unsafe 是词法块：块内的 `!` 调用同样让函数可能挂起
		// （漏掉会让调用方不插 safepoint，长循环里饿死同 worker 任务）。
		return a.blockHasSuspend(s.Body)
	}
	return false
}

func (a *Analyzer) exprHasSuspend(expr parser.Expr) bool {
	if expr == nil {
		return false
	}
	// AST 在语义层会被回填（MultiReturns 等），且多返回值解包会把同一个
	// CallExpr 反复交给类型推断——推断路径可能再次进入效果分析，形成环。
	// 这里按节点身份做环保护：已在当前路径上的节点直接返回 false。
	// （此前 `val n, _ := f()` 触发 Go 栈溢出，是 drop 解释器迁移时才暴露的。）
	if a.exprVisiting == nil {
		a.exprVisiting = make(map[parser.Expr]bool)
	}
	if a.exprVisiting[expr] {
		return false
	}
	a.exprVisiting[expr] = true
	defer func() {
		if a.exprVisiting != nil {
			delete(a.exprVisiting, expr)
		}
	}()
	switch e := expr.(type) {
	case *parser.CallExpr:
		if a.callMaySuspend(e) {
			return true
		}
		if a.exprHasSuspend(e.Func) {
			return true
		}
		for _, arg := range e.Args {
			if a.exprHasSuspend(arg) {
				return true
			}
		}
	case *parser.InfixExpr:
		return a.exprHasSuspend(e.Left) || a.exprHasSuspend(e.Right)
	case *parser.PrefixExpr:
		return a.exprHasSuspend(e.Right)
	case *parser.IndexExpr:
		return a.exprHasSuspend(e.Left) || a.exprHasSuspend(e.Index)
	case *parser.SliceExpr:
		return a.exprHasSuspend(e.Left) || a.exprHasSuspend(e.Low) || a.exprHasSuspend(e.High)
	case *parser.ArrayLit:
		for _, el := range e.Elems {
			if a.exprHasSuspend(el) {
				return true
			}
		}
	case *parser.MapLit:
		for i := range e.Keys {
			if a.exprHasSuspend(e.Keys[i]) || a.exprHasSuspend(e.Vals[i]) {
				return true
			}
		}
	case *parser.StructLit:
		for _, v := range e.Fields {
			if a.exprHasSuspend(v) {
				return true
			}
		}
	case *parser.YieldExpr:
		return a.exprHasSuspend(e.Value)
	case *parser.MatchStmt:
		if a.exprHasSuspend(e.Subject) {
			return true
		}
		for _, c := range e.Cases {
			if a.exprHasSuspend(c.Pattern) || a.blockHasSuspend(c.Body) {
				return true
			}
		}
		return a.blockHasSuspend(e.Wildcard)
	case *parser.AssignExpr:
		return a.exprHasSuspend(e.Right)
	case *parser.ErrorHandlerExpr:
		return a.exprHasSuspend(e.Expr) || a.exprHasSuspend(e.Handler)
	case *parser.SuspendExpr:
		return true
	case *parser.ClosureExpr:
		// 保守：闭包体里的挂起调用视为可能挂起（即使尚未调用）
		return a.blockHasSuspend(e.Body)
	case *parser.ScopeExpr:
		// scope / try_scope 是**表达式**节点（不走 stmtHasSuspend），块体内的
		// `!` 调用同样让函数可能挂起（D302）。
		//
		// 漏掉的后果与 UnsafeStmt 那条注释相同，而且是两重的：
		//   1) 调用方不插 safepoint（纯 CPU 循环里的调用方会饿死同 worker 任务）；
		//   2) 「只在 scope 里挂起」的函数被当成不挂起，调用处**不写 `!` 也能
		//      编译通过**——实测 `main → run → caller → helper` 整条链上一个
		//      `!` 都没有，`recv` 真挂起后照样跑出正确结果，纯靠 nir/state 的
		//      状态机判定兜底。效果分析必须与之一致。
		return a.blockHasSuspend(e.Body)
	case *parser.SpawnExpr:
		// spawn 的调用在子任务执行，不阻塞当前任务；
		// 但实参表达式在当前任务求值，需要计入。
		if call, ok := e.Call.(*parser.CallExpr); ok {
			for _, arg := range call.Args {
				if a.exprHasSuspend(arg) {
					return true
				}
			}
			if infix, ok := call.Func.(*parser.InfixExpr); ok {
				return a.exprHasSuspend(infix.Left)
			}
		}
	}
	return false
}

// calleeFnValueType 调用目标是「fn 类型值」时返回其类型：
// 数组元素 arr[i]、结构体字段 obj.f、Map/调用返回的值 f()(...)。
// 方法调用 obj.method(...) 不是函数值调用（有接收者 ABI），必须走普通调用路径。
func (a *Analyzer) calleeFnValueType(fnExpr parser.Expr) *core.Type {
	switch fnExpr.(type) {
	case *parser.IndexExpr, *parser.InfixExpr, *parser.CallExpr:
		if infix, ok := fnExpr.(*parser.InfixExpr); ok && infix.Operator == "." {
			// `pkg.Fn(...)` 是**限定函数直接调用**，不是函数值调用：
			// InferExprType 现在会为包限定函数引用返回函数类型（支持
			// `val f := pkg.Fn`），这里必须排除包名，否则会把直接调用误判为
			// 函数值调用并按（可能为泛型模板的）签名报参数数量错误。
			if lid, ok := infix.Left.(*parser.Identifier); ok {
				if sym := a.st.Resolve(lid.Value); sym != nil && sym.Kind == SymPackage {
					return nil
				}
			}
			if a.dotAccessIsMethod(infix) {
				return nil
			}
		}
		if t := InferExprType(fnExpr, a.st); t != nil && t.Kind == core.TypeFunc {
			return t
		}
	}
	return nil
}

// dotAccessIsMethod 判断 obj.method 是否解析为用户方法（而非字段）。
func (a *Analyzer) dotAccessIsMethod(expr *parser.InfixExpr) bool {
	right, ok := expr.Right.(*parser.Identifier)
	if !ok {
		return false
	}
	leftType := InferExprType(expr.Left, a.st)
	if leftType == nil {
		if id, ok := expr.Left.(*parser.Identifier); ok {
			if sym := a.st.Resolve(id.Value); sym != nil && sym.Type != nil {
				leftType = sym.Type
			}
		}
	}
	if leftType == nil {
		return false
	}
	typeName := leftType.Name
	if leftType.Kind != core.TypeStruct || typeName == "" {
		return false
	}
	for _, field := range leftType.Fields {
		if field.Name == right.Value {
			return false // 字段优先
		}
	}
	_, ok = a.fnAsts[methodKeyOf(leftType, right.Value)]
	return ok
}

// checkErrorHandlerTarget 校验 !> 只能用于声明了错误类型的具名调用。
// 之前对任意表达式使用 !> 会生成非法 IR（翻译器硬编码元组解包）。
func (a *Analyzer) checkErrorHandlerTarget(e *parser.ErrorHandlerExpr) {
	// 允许 `f()! !>`：可挂起 + 可失败的调用需要同时写 `!` 和 `!>`（D295）。
	call := unwrapSuspendCall(e.Expr)
	if call == nil {
		a.diags.Error(e.GetPos(), "'!>' 只能用于函数调用")
		return
	}
	name := a.extractFuncName(call)
	if name == "" {
		a.diags.Error(call.GetPos(), "'!>' 只能用于具名函数调用")
		return
	}
	if a.calleeErrorType(name, call) == "" {
		a.diags.Error(e.GetPos(), "'!>' 的操作数 '%s' 未声明错误类型", name)
	}
}

// reportUnconsumedError 报告未被 `!>` 消费的错误（规范 §3.1/§4.2/§4.3）。
func (a *Analyzer) reportUnconsumedError(call *parser.CallExpr, errType string) {
	var missing []string
	for _, one := range strings.Split(errType, "|") {
		if one != "" && !a.currentFnDeclaredErr[one] {
			missing = append(missing, one)
		}
	}
	if len(missing) > 0 {
		missingText := strings.Join(missing, " !")
		if len(a.currentFnDeclaredErrList) == 0 {
			a.diags.Error(call.GetPos(), "函数 '%s' 体内调用了返回 '!%s' 的函数，但函数签名未声明错误类型；请在签名中添加 '!%s' 或使用 '!>' 消费错误",
				a.currentFunc, missingText, missingText)
		} else {
			a.diags.Error(call.GetPos(), "函数 '%s' 体内调用了返回 '!%s' 的函数，但函数签名只声明了 '!%s'；请补充 '!%s' 或使用 '!>' 消费错误",
				a.currentFunc, missingText, strings.Join(a.currentFnDeclaredErrList, " !"), missingText)
		}
		return
	}
	// 签名已声明也必须显式写 !>：声明不能替代处理（规范 §3.1）
	a.diags.Error(call.GetPos(), "调用返回 '!%s' 的函数必须使用 '!>' 消费或传播错误；函数签名声明了 '!%s' 不能替代显式处理",
		errType, strings.Join(a.currentFnDeclaredErrList, " !"))
}

// checkPropagationDecl 校验传播形态 `!>`：错误向上传播，当前函数签名必须
// 声明对应的错误类型（规范 §3.3/§4.3）。main 是错误传播的顶层边界，
// 允许直接传播（规范 §4.2 示例；越界后的行为见待确认歧义）。
func (a *Analyzer) checkPropagationDecl(e *parser.ErrorHandlerExpr) {
	call := unwrapSuspendCall(e.Expr)
	if call == nil {
		return
	}
	if a.currentFunc == "" || a.currentFunc == "main" {
		return
	}
	name := a.extractFuncName(call)
	if name == "" {
		return
	}
	decl := a.calleeErrorType(name, call)
	if decl == "" {
		return // 未声明错误类型的问题由 checkErrorHandlerTarget 报告
	}
	var missing []string
	for _, one := range strings.Split(decl, "|") {
		if one != "" && !a.currentFnDeclaredErr[one] {
			missing = append(missing, one)
		}
	}
	if len(missing) == 0 {
		return
	}
	joined := strings.Join(missing, " !")
	a.diags.Error(e.GetPos(), "函数 '%s' 使用 '!>' 传播错误 '!%s'，但函数签名未声明该错误类型；请在签名中补充 '!%s' 或改用 '!> { ... }' 在本函数内处理",
		a.currentFunc, joined, joined)
}

// calleeErrorType 返回具名调用声明的错误类型（联合类型以 '|' 连接）。
// 方法调用：extractFuncName 给出 "变量.m"，错误类型表键是 "Struct.m"。
func (a *Analyzer) calleeErrorType(name string, call *parser.CallExpr) string {
	// 错误型任务的 wait()：错误类型来自 spawn 的被调函数声明，
	// 由 taskDeclErrorType 从 `val t := spawn f()` 回溯。
	if infix, ok := call.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok && right.Value == "wait" {
			if et := a.taskDeclErrorType(infix.Left); et != "" {
				return et
			}
		}
	}
	// 显式类型实参的调用（`positive<int>(…)`）按基础函数名查错误类型表
	if base, _, has := splitGenericTypeName(name); has {
		name = base
	}
	if t, ok := a.funcErrorTypes[name]; ok {
		return t
	}
	// 包体内部以短名调用同包函数（`Risky(3)`）：错误类型表按**限定名**
	// （`lib.Risky`）登记，短名直接查必然落空 → 误报「'!>' 的操作数
	// 'Risky' 未声明错误类型」，整个「包内用 !> 传播同包错误」的写法编不过。
	// 与 isReadOnlyParam 同一套回查：当前包限定名 + 本文件私有哈希名。
	if a.currentPkg != "" && !strings.Contains(name, ".") {
		if t, ok := a.funcErrorTypes[a.currentPkg+"."+name]; ok {
			return t
		}
		if a.currentFile != "" && core.IsFilePrivateName(name) {
			if t, ok := a.funcErrorTypes[core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, name)]; ok {
				return t
			}
		}
	}
	if infix, ok := call.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			if recvType := InferExprType(infix.Left, a.st); recvType != nil && recvType.Name != "" {
				if t, ok := a.funcErrorTypes[methodKeyOf(recvType, right.Value)]; ok {
					return t
				}
			}
		}
	}
	return ""
}

// checkErrorTagReturn 校验 `r> 组名::标签`：必须单独返回，且当前函数
// 签名声明的错误组包含该组（规范 §2「错误值通过 r> 返回，类型与函数
// 声明的错误组一致」）。
func (a *Analyzer) checkErrorTagReturn(tag *parser.ErrorTagExpr, stmt *parser.ReturnStmt) {
	group, name := tag.GroupName.Value, tag.TagName.Value
	if len(stmt.Values) != 1 {
		a.diags.Error(tag.GetPos(),
			"错误值 '%s::%s' 只能单独作为 r> 的返回值（不能与其他值一起返回）", group, name)
	}
	if a.currentFnDeclaredErr[group] {
		return
	}
	if len(a.currentFnDeclaredErrList) == 0 {
		a.diags.Error(tag.GetPos(),
			"错误值 '%s::%s' 不能在这里返回：函数 '%s' 的签名未声明错误组 '!%s'",
			group, name, a.currentFunc, group)
		return
	}
	a.diags.Error(tag.GetPos(),
		"错误值 '%s::%s' 与函数 '%s' 声明的错误组不匹配（已声明 '!%s'）",
		group, name, a.currentFunc, strings.Join(a.currentFnDeclaredErrList, " !"))
}

// exprHasHandlerReturn 判断 !> 处理块中是否存在带值的 r>（含嵌套分支）。
// 只做「至少有一条回退路径」的检查；所有路径是否都返回由运行时语义保证
// （未产出的路径沿用结果槽的零值）。
func exprHasHandlerReturn(e parser.Expr) bool {
	be, ok := e.(*parser.BlockExpr)
	if !ok || be.Block == nil {
		return false
	}
	return blockHasHandlerReturn(be.Block)
}

// handlerResultExprOf 返回处理块中最靠后的带值 r> 的表达式（顶层扫描）。
// 只有 r> 才是回退值；块末尾的普通表达式不参与（规范 §4.1）。
func handlerResultExprOf(e parser.Expr) parser.Expr {
	be, ok := e.(*parser.BlockExpr)
	if !ok || be.Block == nil {
		return nil
	}
	var last parser.Expr
	for _, st := range be.Block.Stmts {
		if ret, ok := st.(*parser.ReturnStmt); ok && len(ret.Values) > 0 {
			last = ret.Values[0]
		}
	}
	return last
}

func blockHasHandlerReturn(b *parser.BlockStmt) bool {
	if b == nil {
		return false
	}
	for _, st := range b.Stmts {
		if stmtHasHandlerReturn(st) {
			return true
		}
	}
	return false
}

func stmtHasHandlerReturn(st parser.Stmt) bool {
	switch s := st.(type) {
	case *parser.ReturnStmt:
		return len(s.Values) > 0
	case *parser.BlockStmt:
		return blockHasHandlerReturn(s)
	case *parser.IfStmt:
		if blockHasHandlerReturn(s.Consequence) {
			return true
		}
		return s.Alternative != nil && stmtHasHandlerReturn(s.Alternative)
	case *parser.ForStmt:
		return blockHasHandlerReturn(s.Body)
	case *parser.SwitchStmt:
		for _, c := range s.Cases {
			if blockHasHandlerReturn(c.Body) {
				return true
			}
		}
		return s.Default != nil && blockHasHandlerReturn(s.Default)
	case *parser.MatchStmt:
		for _, c := range s.Cases {
			if blockHasHandlerReturn(c.Body) {
				return true
			}
		}
		return s.Wildcard != nil && blockHasHandlerReturn(s.Wildcard)
	}
	return false
}

// analyzeReturn 分析 return 语句
func (a *Analyzer) analyzeReturn(stmt *parser.ReturnStmt) {
	// 闭包体内的 r> 是闭包返回值：只做表达式分析。
	// 捕获变量由闭包持有（Captured → 不 drop），此处不按 move 处理，
	// 否则会把外层变量错误标记为已转移。
	if a.inClosureValue {
		for _, val := range stmt.Values {
			a.analyzeExpr(val)
			a.moveExprIfIdent(val)
		}
		// 多返回值闭包：r> 数量/类型必须与声明的返回类型列表一致。
		if n := len(a.closureMultiRetTypes); n > 0 {
			if types := a.closureMultiRetTypes[n-1]; len(types) > 0 {
				if len(stmt.Values) != len(types) {
					a.diags.Error(stmt.GetPos(),
						"闭包声明返回 %d 个值，但 return 提供了 %d 个",
						len(types), len(stmt.Values))
					return
				}
				for i, val := range stmt.Values {
					at := InferExprType(val, a.st)
					if at != nil && !at.Equals(types[i]) && !a.isTypeCompatible(at, types[i]) &&
						!a.literalCompatHandled(val, types[i], val.GetPos()) {
						a.diags.Error(val.GetPos(),
							"返回值 %d 类型不匹配: 期望 '%s', 得到 '%s'",
							i+1, types[i].String(), at.String())
					}
				}
			}
		}
		return
	}

	// !> { ... } 块内的 r> 是 handler 的值（不是函数返回）：
	// 只做表达式/所有权分析，不检查函数返回类型、不传播错误类型。
	// 多返回值 !> 的回退值必须逐个与成功值类型一致。
	if a.inHandlerValue {
		for _, val := range stmt.Values {
			a.analyzeExpr(val)
			a.moveExprIfIdent(val)
		}
		if len(a.handlerMultiTypes) > 0 {
			if len(stmt.Values) != len(a.handlerMultiTypes) {
				a.diags.Error(stmt.GetPos(),
					"处理块的 r> 需要返回 %d 个回退值，但提供了 %d 个",
					len(a.handlerMultiTypes), len(stmt.Values))
				return
			}
			for i, val := range stmt.Values {
				at := InferExprType(val, a.st)
				if at != nil && !at.Equals(a.handlerMultiTypes[i]) &&
					!a.isTypeCompatible(at, a.handlerMultiTypes[i]) &&
					!a.literalCompatHandled(val, a.handlerMultiTypes[i], val.GetPos()) {
					a.diags.Error(val.GetPos(),
						"处理块的回退值 %d 类型不匹配: 期望 '%s', 得到 '%s'",
						i+1, a.handlerMultiTypes[i].String(), at.String())
				}
			}
		}
		return
	}

	// 错误值 Name::Tag 只能由声明了对应错误组的函数单独用 r> 返回（规范 §2）。
	for _, val := range stmt.Values {
		tag, ok := val.(*parser.ErrorTagExpr)
		if !ok {
			continue
		}
		a.checkErrorTagReturn(tag, stmt)
		for _, other := range stmt.Values {
			if other != val {
				a.analyzeExpr(other)
			}
		}
		return
	}

	// 分析返回值期间抑制「循环内 move 登记」（D381）：`r>` 终止当前函数，
	// 循环不会再迭代，即使 move 了循环外声明的变量也不存在「第二轮读到已释放值」。
	// 典型：词法器 `for { if 结束 { r> New(..., pos, ...) } }`——pos 逃逸进
	// 返回值被 move，此前会被误报「不能在循环内转移」。`r>` 终止整个函数，
	// 后续循环不会进入下一轮，该 move 安全。
	savedSuppress := a.bc.suppressLoopMove
	a.bc.suppressLoopMove = true
	for _, val := range stmt.Values {
		a.analyzeExpr(val)
		// 返回变量本身 → 所有权转移给调用方（作用域结束时不再释放）
		a.moveExprIfIdent(val)
	}
	a.bc.suppressLoopMove = savedSuppress

	// 获取当前函数的返回类型
	funcName := a.st.CurrentFuncName()
	if funcName == "" {
		return
	}

	// 查找函数符号
	funcSym := a.st.Resolve(funcName)
	var expectedRetType *core.Type
	if funcSym != nil && funcSym.Type != nil && funcSym.Type.Kind == core.TypeFunc {
		// 多返回值函数：逐个检查数量与类型。
		// multiReturns 按**符号表里的全名**登记（包内函数是 `pkg.Name`，主程序是短名），
		// 而 CurrentFuncName 返回分析时用的名字——包体分析用的是非限定短名，
		// 因此这里必须按「当前包 + 短名」拼出登记键回查，否则包内/跨包的多返回值
		// 函数会被误判为 void 返回（D213）。
		multiKey := funcName
		if pkg := a.st.ActivePackage(); pkg != "" {
			if _, ok := a.multiReturns[pkg+"."+funcName]; ok {
				multiKey = pkg + "." + funcName
			}
		}
		if types, ok := a.multiReturns[multiKey]; ok && len(types) > 0 {
			if len(stmt.Values) != len(types) {
				a.diags.Error(stmt.GetPos(), "函数 '%s' 声明返回 %d 个值，但 return 提供了 %d 个",
					funcName, len(types), len(stmt.Values))
				return
			}
			for i, val := range stmt.Values {
				at := InferExprType(val, a.st)
				if at != nil && !at.Equals(types[i]) && !a.isTypeCompatible(at, types[i]) &&
					!a.literalCompatHandled(val, types[i], val.GetPos()) {
					a.diags.Error(val.GetPos(), "返回值 %d 类型不匹配: 期望 '%s', 得到 '%s'",
						i+1, types[i].String(), at.String())
				}
			}
			return
		}
		expectedRetType = funcSym.Type.ReturnType
	} else {
		// impl 方法在符号表中以 "Struct.method" 注册，按短名查不到函数符号；
		// 泛型特化函数也不在符号表 → 使用 analyzeFn 保存的声明返回类型
		//（07_struct.md §4）。
		if !a.currentRetTypesValid {
			return
		}
		if len(a.currentRetTypes) > 1 {
			// 多返回值：数量与逐位类型按声明检查
			if len(stmt.Values) != len(a.currentRetTypes) {
				a.diags.Error(stmt.GetPos(), "函数 '%s' 声明返回 %d 个值，但 return 提供了 %d 个",
					funcName, len(a.currentRetTypes), len(stmt.Values))
				return
			}
			for i, val := range stmt.Values {
				at := InferExprType(val, a.st)
				if at != nil && !at.Equals(a.currentRetTypes[i]) &&
					!a.isTypeCompatible(at, a.currentRetTypes[i]) &&
					!a.literalCompatHandled(val, a.currentRetTypes[i], val.GetPos()) {
					a.diags.Error(val.GetPos(), "返回值 %d 类型不匹配: 期望 '%s', 得到 '%s'",
						i+1, a.currentRetTypes[i].String(), at.String())
				}
			}
			return
		}
		if len(a.currentRetTypes) == 0 {
			expectedRetType = core.VoidType
		} else {
			expectedRetType = a.currentRetTypes[0]
		}
	}

	// 检查返回值数量
	if expectedRetType == nil || expectedRetType.Kind == core.TypeVoid {
		// 函数声明返回 void，但有返回值
		if len(stmt.Values) > 0 {
			a.diags.Error(stmt.GetPos(), "函数 '%s' 声明返回 void，但 return 语句有返回值", funcName)
		}
		return
	}

	// 函数有返回类型，但没有返回值
	if len(stmt.Values) == 0 {
		a.diags.Error(stmt.GetPos(), "函数 '%s' 声明返回 '%s'，但 return 语句没有返回值", funcName, expectedRetType.String())
		return
	}

	// 单返回类型函数却提供了多个值：`fn f() : i64 { r> 1, 2 }`。
	// 此前只检查第 0 个值的类型，多出来的值被**静默丢弃**（`r> 1, 2` 编过
	// 并返回 1）——这是「编译器放行非法程序」的典型形态：用户写错了却拿到
	// 看似正常的运行结果，问题被藏到最后才暴露。多返回值必须用
	// `: (T1, T2)` 声明并在调用点解包。
	if len(stmt.Values) > 1 {
		a.diags.Error(stmt.GetPos(),
			"函数 '%s' 只声明返回 1 个值，但 return 提供了 %d 个；多返回值请在签名写 ': (T1, T2)'",
			funcName, len(stmt.Values))
		return
	}

	// 检查返回值类型
	if len(stmt.Values) > 0 {
		actualType := InferExprType(stmt.Values[0], a.st)
		if !a.checkBigLiteralTarget(stmt.Values[0], expectedRetType, stmt.Values[0].GetPos()) &&
			actualType != nil && !actualType.Equals(expectedRetType) {
			if !a.isTypeCompatible(actualType, expectedRetType) &&
				!a.literalCompatHandled(stmt.Values[0], expectedRetType, stmt.Values[0].GetPos()) {
				a.diags.Error(stmt.Values[0].GetPos(), "返回值类型不匹配: 期望 '%s', 得到 '%s'",
					expectedRetType.String(), actualType.String())
			}
		}
	}
}

// analyzeBlock 分析代码块
func (a *Analyzer) analyzeBlock(block *parser.BlockStmt) {
	for _, stmt := range block.Stmts {
		a.analyzeStmt(stmt)
	}
}
