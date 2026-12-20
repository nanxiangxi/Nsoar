package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
	"sort"
	"strconv"
	"strings"
)

// isStringFreshExpr 判断表达式是否"产生新的字符串引用"
// 产生新引用的表达式：字面量、纯函数调用（非方法调用）、字符串拼接（+）
// 方法调用（obj.method()）可能是借用（string.toString 返回 self）→ 视为别名
// 非新引用：变量标识符、索引访问、字段访问、方法调用 → 别名引用（需要 retain）
func (t *Translator) isStringFreshExpr(e parser.Expr) bool {
	// 统一字符串返回 ABI（先于类型判断）：调用结果归调用方所有，唯一例外
	// 是 Map.get 的借用视图。类型推断失败时 callReturnsString 有接收者
	// 兜底，避免把拥有型调用误判为别名而多 retain 一次。
	if c, ok := e.(*parser.CallExpr); ok {
		return t.callReturnsString(c) && !t.isMapGetBorrow(c)
	}
	if t.inferTypeFromExprWithContext(e) != "string" {
		return false
	}
	// 显式 `.move()`：所有权原样转交，接收方拿到的就是源引用，不再 retain。
	if isExplicitMoveExpr(e) {
		return true
	}
	switch ex := e.(type) {
	case *parser.StringLit:
		return true
	case *parser.ScopeExpr:
		// try_scope 的字符串结果槽在求值完成时把引用**移交**给表达式消费者
		// （槽本身不再释放；见 translateScope 的 fnTryMoved）。消费者按
		// 新引用处理，不再 retain。
		return ex.IsTry
	case *parser.InfixExpr:
		op := e.(*parser.InfixExpr).Operator
		return op == "+" // 字符串拼接产生新字符串
	case *parser.YieldExpr:
		return t.isStringFreshExpr(e.(*parser.YieldExpr).Value)
	case *parser.SuspendExpr:
		// `f()!`：`!` 只是挂起标记，被包装的表达式决定新鲜度
		// （漏判会让挂起调用返回的字符串被多 retain 一次 → 泄漏）。
		return t.isStringFreshExpr(ex.Value)
	case *parser.IfStmt, *parser.SwitchStmt, *parser.MatchStmt:
		// if/switch/match 表达式的值经隐藏结果槽读出，槽拥有该引用
		return true
	case *parser.ErrorHandlerExpr:
		// `expr !> { ... }` 的字符串结果同样经隐藏结果槽读出：槽拥有一份
		// 引用（成功路径来自被调方移交，处理路径来自 r> 的 retain），
		// 求值完成时把这份引用移交给消费者。若按别名处理，消费者会再
		// retain 一次，而槽本身从不释放 → 每次 !> 泄漏一份字符串
		// （1M 轮 51MB）。消费者按新引用处理，drop/消费后平衡。
		return true
	case *parser.Identifier:
		// 全局字符串（常量/变量）读取是别名：局部赋值需要 retain。
		return false
	}
	return false // 其他 Identifier / IndexExpr / 字段 → 别名
}

// emitRetain 插入字符串保留指令（引用计数 +1）
func (t *Translator) emitRetain(block *nir.BasicBlock, val nir.Value) {
	block.AddInst(&nir.CallInst{
		Func:    "nsoar_string_retain",
		Args:    []nir.Value{val},
		RetType: "void",
	})
}

// emitRelease 插入字符串释放指令（引用计数 -1，归零时释放）
func (t *Translator) emitRelease(block *nir.BasicBlock, val nir.Value) {
	block.AddInst(&nir.CallInst{
		Func:    "nsoar_string_release",
		Args:    []nir.Value{val},
		RetType: "void",
	})
}

// emitReleaseVar 释放一个字符串**变量**当前持有的引用。
// 必须先 ValRef 装载变量值：直接把 VarRef 当字符串值传给 release，降低层
// 会传栈槽地址（i8**）→ 对栈地址 free（ASan bad-free）。
func (t *Translator) emitReleaseVar(block *nir.BasicBlock, name string) {
	if block == nil || name == "" {
		return
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ValRefInst{Result: vr, Name: name, Typ: "string"})
	t.emitRelease(block, vr)
}

// emitClosureRetain 插入函数值/闭包对象保留指令（ARC +1）
func (t *Translator) emitClosureRetain(block *nir.BasicBlock, val nir.Value) {
	block.AddInst(&nir.CallInst{
		Func:    "nsoar_closure_retain",
		Args:    []nir.Value{val},
		RetType: "void",
	})
}

// emitClosureRelease 插入函数值/闭包对象释放指令（ARC -1，归零回收本体）
func (t *Translator) emitClosureRelease(block *nir.BasicBlock, val nir.Value) {
	block.AddInst(&nir.CallInst{
		Func:    "nsoar_closure_release",
		Args:    []nir.Value{val},
		RetType: "void",
	})
}

// isFnNIRType 判断 NIR 类型串是否为函数值类型（fn_<n>_<ret>）
func isFnNIRType(typ string) bool { return strings.HasPrefix(typ, "fn_") }

// isFnFreshExpr 判断表达式是否产生「新拥有」的函数值对象（无需 retain）：
//   - 闭包字面量：新对象
//   - 调用表达式：被调方在 return 处已 retain/转移一个引用给调用方
//   - 具名函数/包限定函数/方法值：按需构造新对象
//   - if/switch/match/yield 表达式：结果槽拥有该引用
//
// 其余（局部变量别名、下标/字段读取）都是借用，绑定/存储/返回前必须 retain。
func (t *Translator) isFnFreshExpr(e parser.Expr) bool {
	// 显式 `.move()`：闭包对象所有权原样转交（不 retain）。
	if isExplicitMoveExpr(e) {
		return true
	}
	switch ex := e.(type) {
	case *parser.ClosureExpr, *parser.YieldExpr,
		*parser.IfStmt, *parser.SwitchStmt, *parser.MatchStmt:
		return true
	case *parser.SuspendExpr:
		// `f()!`：`!` 只是挂起标记，被包装的表达式决定新鲜度。
		return t.isFnFreshExpr(ex.Value)
	case *parser.CallExpr:
		// 方法调用（obj.method(...)）可能返回借用（如 map.get），保守按别名处理
		// （多 retain 泄漏安全，少 retain 会悬垂）；包限定与自由函数调用为新引用。
		if infix, ok := ex.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
			if lid, ok := infix.Left.(*parser.Identifier); ok {
				if _, isPkg := t.loadedPkgs[lid.Value]; isPkg {
					return true
				}
			}
			return false
		}
		return true
	case *parser.Identifier:
		// 局部 fn 变量 / 全局 fn 变量都是借用别名；其余标识符为具名函数值（新对象）
		if _, isLocal := t.varTypes[ex.Value]; isLocal {
			return false
		}
		if t.lookupGlobal(ex.Value) != nil {
			return false
		}
		return true
	case *parser.InfixExpr:
		if ex.Operator != "." {
			return false
		}
		if lid, ok := ex.Left.(*parser.Identifier); ok {
			if _, isLocal := t.varTypes[lid.Value]; !isLocal {
				return true // pkg.func / Type.method
			}
		}
		// obj.method → 绑定方法值（新对象）；obj.field（fn 字段）→ 借用别名
		recvType := strings.TrimPrefix(t.inferTypeFromExprWithContext(ex.Left), "shared_")
		if fields, ok := t.structFields[recvType]; ok {
			if rid, ok := ex.Right.(*parser.Identifier); ok {
				if _, isField := fields[rid.Value]; isField {
					return false
				}
			}
		}
		return true
	}
	return false
}

// retainAliasValue 按 ARC 规则为「别名值」增加一个引用（字符串/函数值）。
// 与字符串既有 ARC 完全同构：字符串 retain 字符串，函数值 retain 闭包对象。
// 返回是否发射了 retain（供调用方在需要时区分）。
func (t *Translator) retainAliasValue(block *nir.BasicBlock, expr parser.Expr, val nir.Value) bool {
	// 显式 `.move()` 是所有权转移点：源引用原样交给接收方，不再增加引用。
	// 宿主字段由语义层的「部分 move 屏蔽描述」跳过释放（不 double free），
	// 这里若再 retain 一份，接收方 release 只减掉新增引用 → 每次泄漏一份
	// 字符串/闭包引用（实测递归结构体 `val nm := n.name.move()`）。
	if isExplicitMoveExpr(expr) {
		return false
	}
	typ := t.inferTypeFromExprWithContext(expr)
	if typ == "string" {
		if !t.isStringFreshExpr(expr) {
			t.emitRetain(block, val)
			return true
		}
		return false
	}
	if isFnNIRType(typ) {
		if !t.isFnFreshExpr(expr) {
			t.emitClosureRetain(block, val)
			return true
		}
		return false
	}
	return false
}

// fnReturnType 从函数类型名提取返回类型
// 支持格式: fn_<paramCount>_<retType>（新）和 fn_<retType>（旧）
// 例: "fn_2_i64" → "i64", "fn_i64" → "i64", "fn_1_void" → "void"
func fnReturnType(typ string) string {
	rest := typ[3:] // 跳过 "fn_"
	// 参数类型段（`__p<types>`）不属于返回类型，先截掉。
	// 例：`fn_1_void__pptr` → 返回 `void`。
	if bi := strings.Index(rest, "__p"); bi >= 0 {
		rest = rest[:bi]
	}
	// 尝试解析 fn_<count>_<ret> 格式
	if idx := strings.Index(rest, "_"); idx > 0 {
		if _, err := strconv.Atoi(rest[:idx]); err == nil {
			return rest[idx+1:]
		}
	}
	return rest // 旧格式 fn_<ret>
}

// fnTypeName 构造函数类型的规范名：`fn_<paramCount>_<ret>[__p<paramTypes>]`。
// 参数类型段让 `fn(ptr)` 与 `fn(int)` 成为不同类型（相等性逐参数比较）。
// 所有构造点（parser 与 translator 各 8 处）都应走这里，避免编码不一致
// 导致「声明的类型」与「推断的类型」对不上而静默不调用。
func fnTypeName(paramTypes []string, ret string) string {
	if len(paramTypes) == 0 {
		return "fn_0_" + ret
	}
	return "fn_" + strconv.Itoa(len(paramTypes)) + "_" + ret + "__p" + strings.Join(paramTypes, "_")
}

// paramTypeNames 取 parser 形参表的参数类型名（用于构造函数类型名）。
// 无类型标注的形参按 int（与 nirTypeOfSource 的缺省一致）。
func paramTypeNames(params []parser.Param) []string {
	out := make([]string, 0, len(params))
	for _, p := range params {
		if p.Type != nil && p.Type.Value != "" {
			out = append(out, p.Type.Value)
		} else {
			out = append(out, "i64")
		}
	}
	return out
}

// nirParamTypeNames 同上，用于已翻译的 NIR 形参表（类型已是 NIR 名）。
func nirParamTypeNames(params []nir.Param) []string {
	out := make([]string, 0, len(params))
	for _, p := range params {
		if p.Type != "" {
			out = append(out, p.Type)
		} else {
			out = append(out, "i64")
		}
	}
	return out
}

// retainExprValue 翻译表达式并按 ARC 规则处理引用：
//   - 别名表达式（标识符/索引/字段）→ retain（调用方获得新引用）
//   - 新引用表达式（字面量/调用/拼接）→ 直接使用（引用已属于调用方）
//
// 返回表达式的 NIR 值
func (t *Translator) retainExprValue(fn *nir.Function, block *nir.BasicBlock, expr parser.Expr) nir.Value {
	val := t.translateExpr(fn, block, expr)
	t.retainAliasValue(block, expr, val)
	return val
}

// promoteArenaArg 所有权转移点的 arena 值自动晋升（编译期，用户无感）。
// 当 arena 值（OwnInCalleeRegion：继承函数返回的本体在 arena 帧中）被存入可能比它
// 长寿的宿主（容器/堆结构体/逃逸参数/闭包捕获）时，容器 drop 会对 arena
// 内存 free → 堆损坏。编译器在此自动插入 nsoar_clone_desc 深克隆到堆，
// 容器持有独立所有权——与字符串进容器自动 retain 完全同构，运行时无簿记。
//
// desc 复用语义层结构化 DropType（DAG；递归类型以指针共享正确展开）。
// 返回是否已晋升（调用方据此跳过后续 retain 等）。
func (t *Translator) promoteArenaArg(fn *nir.Function, block *nir.BasicBlock, expr parser.Expr, val nir.Value, kind nir.PromoteKind) (nir.Value, bool) {
	// 显式 `.clone()` 对**持久化存储**已产出独立所有权（§9.1 唯一显式复制
	// 入口），不再做 Store 自动晋升；跨边界（spawn/通道）仍可能需要把
	// clone 结果移到静态 region，不能跳过。
	if kind == nir.PromoteStore && (isExplicitCloneExpr(expr) || t.inExplicitClone) {
		return val, false
	}
	// 新建枚举值（`Ev.Variant(...)` / `Ev.Tag`）**不是借用视图**：标签本体
	// 刚由 struct.new 构造，所有权归表达式结果。语义层按位置把它标成
	// OwnInCalleeRegion/借用时，这里的晋升会再克隆一份，而克隆源是临时值、
	// 克隆结果被持有到调用结束 → 多出一个无人释放的副本（实测
	// `size(Node.Empty)` 每次调用泄漏一份标签本体）。
	if t.isFreshEnumValueExpr(expr) {
		return val, false
	}
	var d arenaDesc
	var exists bool
	switch e := expr.(type) {
	case *parser.Identifier:
		// 已声明的被调方帧值（OwnInCalleeRegion）
		d, exists = t.arenaDescs[e.Value]
	case *parser.IndexExpr:
		// 从容器取出的结构体元素：`arr[i]` 返回的是**借用指针**
		// （ArrGet 不复制），数组析构仍会 free 它。把它写进另一个可能
		// 更长寿的宿主（结构体字段/容器元素/传参）时，两边都会 free
		// → 双重释放（实测 `P { cur: arr[0] }` 段错误 / 释放 arena）。
		// 与 strings 的 ARC 同理：所有权要转移就必须深拷贝一份。
		typ := t.inferTypeFromExprWithContext(expr)
		if t.isFieldValueHeapType(typ) {
			if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
				return t.emitArenaClone(block, val, arenaDesc{Type: dt, Promote: true, Pos: expr.GetPos(),
					PromoteKind: kind, SrcRegion: t.srcRegionOfExpr(e.Left)}), true
			}
		}
	case *parser.InfixExpr:
		// 结构体字段读取 `s.xs` 同样是借用视图（语义层对非标识符实参
		// 不做 MoveVariable）；被调方/容器获得所有权前必须深拷贝。
		if e.Operator != "." {
			return val, false
		}
		if lid, ok := e.Left.(*parser.Identifier); ok && t.loadedPkgNames[lid.Value] {
			return val, false // pkg.Name 不是字段
		}
		// 枚举变体 `Node.Empty` 也是 InfixExpr，但左值不是变量（无类型）。
		// 只有接收者有值类型时才是真正的字段读取。
		if t.inferTypeFromExprWithContext(e.Left) == "" {
			return val, false
		}
		typ := t.inferTypeFromExprWithContext(expr)
		if t.isFieldValueHeapType(typ) && t.isMoveStructNIR(typ) {
			if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
				return t.emitArenaClone(block, val, arenaDesc{Type: dt, Promote: true, Pos: expr.GetPos(),
					PromoteKind: kind, SrcRegion: t.srcRegionOfExpr(e.Left)}), true
			}
		}
	case *parser.CallExpr:
		// 内联继承调用（如 a.push(build(12))）：返回值本体落在调用方帧，
		// 传给容器即需晋升。语义层已在调用节点上标好 OwnInCalleeRegion 并携带
		// 完整结构化描述（递归类型以 DAG 表达）。
		if m := t.markers.Get(e.GetID()); m != nil && m.InCalleeRegion() {
			// 内建 Option<T> 本体由运行时对象池分配（Pooled）：构造/recv 的结果
			// 已归调用方独占，不是借用外层的 arena 帧——再晋升只会多一份
			// 永不释放的副本（`arr.push(Option.Some(x))` 实测泄漏）。
			if m.DropType != nil && m.DropType.Pooled {
				return val, false
			}
			if !descIsLazy(m.DropType) {
				return t.emitArenaClone(block, val, arenaDesc{Type: m.DropType, Promote: true, PromoteKind: kind,
					Pos: expr.GetPos(), SrcRegion: t.topScopeRegionID()}), true
			}
		}
		// 兜底：标记缺失时按被调函数返回类型现场构建结构描述
		// （NIR 类型串上的递归引用退化为惰性，欠释放安全方向）。
		if id, ok := e.Func.(*parser.Identifier); ok && t.isFuncInherited != nil {
			callee := id.Value
			if t.fnIsInherited(callee) || (t.currentPkg != "" && t.fnIsInherited(t.currentPkg+"."+callee)) {
				retType := t.inferTypeFromExprWithContext(expr)
				if retType != "" {
					dt := t.nirTypeToDropType(retType)
					d = arenaDesc{Type: dt, SrcRegion: t.topScopeRegionID()}
					exists = !descIsLazy(dt)
				}
			}
		}
	default:
		return val, false
	}
	if !exists {
		return val, false // 非 arena 值（堆/标量/字符串）→ 原样
	}
	if descIsLazy(d.Type) {
		return val, true
	}
	d.Promote = true
	d.Pos = expr.GetPos()
	d.PromoteKind = kind
	return t.emitArenaClone(block, val, d), true
}

// isExplicitCloneExpr 表达式是否是用户显式 `.clone()`（任意接收者）。
func isExplicitCloneExpr(expr parser.Expr) bool {
	call, ok := expr.(*parser.CallExpr)
	if !ok {
		return false
	}
	if id, ok := call.Func.(*parser.Identifier); ok && id.Value == "clone" {
		return true
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	id, ok := infix.Right.(*parser.Identifier)
	return ok && id.Value == "clone"
}

// isExplicitMoveExpr 表达式是否为显式 `.move()`（所有权转移点）。
func isExplicitMoveExpr(expr parser.Expr) bool {
	call, ok := expr.(*parser.CallExpr)
	if !ok {
		return false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	id, ok := infix.Right.(*parser.Identifier)
	return ok && id.Value == "move"
}

// handlerMovesError 该表达式是否是 `error.move()`：把 !> 处理块注入的
// error 字符串所有权转走。这条路径不能再由清理块释放同一引用。
func handlerMovesError(expr parser.Expr) bool {
	call, ok := expr.(*parser.CallExpr)
	if !ok || !isExplicitMoveExpr(call) {
		return false
	}
	infix := call.Func.(*parser.InfixExpr)
	id, ok := infix.Left.(*parser.Identifier)
	return ok && id.Value == "error"
}

// handlerMovesErrorStmts r> 的任一值显式 move 走 error。
func handlerMovesErrorStmts(vals []parser.Expr) bool {
	for _, v := range vals {
		if handlerMovesError(v) {
			return true
		}
	}
	return false
}

// promoteArenaArgForMut 只给 `mut` 参数（D309）用：把**局部 arena 数组**晋升
// 成独立堆副本。
//
// 为什么单独一个函数而不是改 promoteArenaArg：后者是通用「所有权转移点」
// 判定，被容器存入、数组元素赋值等十来个地方共用；把 varRegion 分支塞进去
// 会让那些路径也克隆，语义与性能都变。这里只在「传给可变借用参数」时生效。
//
// 为什么必须晋升：arena 内存由作用域帧整体回滚回收，**不能 realloc**。被调方
// 对 mut 参数 push 时看不到调用方的 arena 标记（参数不是局部变量，varRegion
// 查不到），会走 nsoar_array_push 的 realloc 路径 → 堆损坏
// （实测 0xC0000374）。
//
// 不只数组：**结构体**返回值同样落在 arena 帧里。被调方把它 push 进自己的
// 容器后，容器析构会按堆描述 free 每个元素——arena 内存被 free → ASan
// "attempting free on address which was not malloc()-ed"（实测
// `fn make() : Entry` 的返回值经 `mut e` 存进 Registry.items）。
// 因此这里按「是否有可 drop 的堆语义」判定，数组/Map/结构体一律晋升。
func (t *Translator) promoteArenaArgForMut(block *nir.BasicBlock, expr parser.Expr, val nir.Value) (nir.Value, bool) {
	id, ok := expr.(*parser.Identifier)
	if !ok {
		return val, false
	}
	// `mut` 数组形参在函数体内已被标记为 arena 来源（translator_fn.go），
	// 以便 push 走 bump 路径。但那只是「本函数内 push 用哪个入口」的局部
	// 决定，**不代表实参是 arena 分配**——恰恰相反：调用方可能是任意来源
	// （堆数组、另一个 mut 形参、真正的局部 arena）。
	//
	// 若不排除，递归函数 `fn build(mut nodes []Node, d i64)` 的每次递归调用
	// 都会判定「arena 值传给 mut 参数 → 必须晋升」→ 每个递归层深克隆整个
	// 数组 → O(n²)。实测 depth=14（3.2 万节点）就要 44 秒（正常 <10ms）。
	//
	// 真正的局部 arena 变量走 varRegion 但**不是形参**，由下面两条来源判定
	// 覆盖；形参一律跳过（它的 arena 属性由调用点决定，调用点自己负责）。
	if t.isMutParam != nil && t.mutParamNames[id.Value] {
		return val, false
	}
	// arena 值有两个来源，必须都覆盖：
	//   1. 作用域 arena 分配的字面量（varRegion）——数组/Map 字面量；
	//   2. 区域继承函数的返回值（arenaDescs）——数组/Map/结构体都可能。
	// 只看 varRegion 会漏掉第 2 类：`val e := make()` 返回的结构体经
	// `mut` 参数存进容器后，容器按堆描述 free 它 → ASan bad-free
	// （实测 Registry.register(Entry)）。
	if !t.varRegion[id.Value] {
		if _, isArena := t.arenaDescs[id.Value]; !isArena {
			return val, false
		}
	}
	vt, ok := t.varTypes[id.Value]
	if !ok {
		return val, false
	}
	// **数组不再晋升**：mut 数组形参在函数体内走 push_arena（bump 路径），
	// 对 arena 内存是安全的。留在 arena 让整棵树随作用域一次性回收——
	// 这正是 trees 从 6991ms 降到 5278ms 的关键。
	//
	// 结构体/Map 仍必须晋升：被调方把它们存进容器后按**堆描述** free 本体，
	// 而 arena 本体不能 free（ASan bad-free，实测 Registry.register(Entry)）。
	if isArrayNIRType(vt) {
		return val, false
	}
	// 优先用语义层随标记带来的完整结构化描述；缺失时按 NIR 类型生成。
	if d, ok := t.arenaDescs[id.Value]; ok && !descIsLazy(d.Type) {
		d.Promote = true
		d.Pos = expr.GetPos()
		d.PromoteKind = nir.PromoteMutArg
		return t.emitArenaClone(block, val, d), true
	}
	dt := t.nirTypeToDropType(vt)
	if descIsLazy(dt) {
		return val, false
	}
	return t.emitArenaClone(block, val, arenaDesc{Type: dt, Promote: true, Pos: expr.GetPos(), PromoteKind: nir.PromoteMutArg}), true
}

// emitArenaClone 发射 nsoar_clone_desc 深克隆（arena 值 → 独立堆所有权）
func (t *Translator) emitArenaClone(block *nir.BasicBlock, val nir.Value, d arenaDesc) nir.Value {
	if d.Type == nil {
		return val
	}
	cloneVRID := t.builder.NewVR()
	cloneVR := &nir.VirtualRegister{ID: cloneVRID}
	// MAL 句柄编码：数组/Map 是句柄 i64，clone 走 _h 版（入参/返回都是句柄）；
	// 结构体仍 i8*。判据只看结构化描述种类（§8 D3）。
	cloneFunc := "nsoar_clone_desc"
	retType := "i8*"
	if descIsHandleDesc(d.Type, t.structHandles) {
		cloneFunc = "nsoar_clone_desc_h"
		retType = "i64"
	}
	srcRegion := 0
	if d.Promote && d.SrcRegion > 0 {
		srcRegion = d.SrcRegion
	}
	block.AddInst(&nir.CallInst{
		Result:           cloneVR,
		Func:             cloneFunc,
		Args:             []nir.Value{val, &nir.ConstDesc{Type: d.Type}, &nir.ConstCString{Val: ""}},
		RetType:          retType,
		AutoPromote:      d.Promote,
		PromotePos:       d.Pos,
		PromoteKind:      d.PromoteKind,
		PromoteSrcRegion: srcRegion,
	})
	return cloneVR
}

// returnNeedsRetain 返回位置是否需要额外 retain 一个字符串引用。
//
// 只有「借用」的返回表达式需要：形参、全局、结构体字段、下标读取——
// 这些引用的所有权在别处，交给调用方前必须 +1。
//
// **调用表达式（含方法调用）一律不需要**：被调方在自己的 return 处已经
// 保证交出一个拥有引用（形参/字段返回会 retain，新建对象直接把 rc=1 的
// 引用交出去）。此前方法调用被当成别名，返回路径再加一次 retain，于是
// `fn f() : string { r> x.toString() }` 每次调用都泄漏一个引用（实测
// 10 万次调用只剩 1 次真正的 free）。
//
// 注意：这里只收紧**返回路径**。`isStringFreshExpr` 同时服务于
// releaseFreshValue（消费位置），那里的判定保持原样，避免影响实参释放。
func (t *Translator) returnNeedsRetain(e parser.Expr) bool {
	if t.isFreshStringExpr(e) {
		return false
	}
	switch ex := e.(type) {
	case *parser.CallExpr:
		// 统一 ABI：拥有型调用直接转移；**借用型内建**（map.get /
		// string.toString）返回的是视图，不能当拥有引用交出 → 先 retain。
		return !t.stringCallArgOwned(ex)
	case *parser.SuspendExpr:
		// `f()!`：`!` 只是挂起标记，被包装的表达式决定新鲜度
		return t.returnNeedsRetain(ex.Value)
	case *parser.YieldExpr:
		return t.returnNeedsRetain(ex.Value)
	}
	return true
}

// releaseFreshValue 如果表达式产生新的临时字符串引用，释放它
// 用于调用参数、中缀运算等"消费"位置
//
// 字面量不释放：静态字面量的 rc 是 -1（哨兵），release 恒为 no-op——
// 但每条 `"a" + s` 都会发一次调用。实测 strings 基准每次迭代多一次
// 空调用；字面量没有引用计数需要维护，直接跳过。
func (t *Translator) releaseFreshValue(block *nir.BasicBlock, val nir.Value, expr parser.Expr) {
	if val == nil || expr == nil {
		return
	}
	if _, isLit := expr.(*parser.StringLit); isLit {
		return
	}
	if t.inferTypeFromExprWithContext(expr) == "string" {
		if t.isFreshStringExpr(expr) {
			t.emitRelease(block, val)
			return
		}
		// 方法返回字符串按 ARC ABI 归调用方所有（被调方返回别名时已在
		// return 前 retain）；翻译层 isFreshStringExpr 对方法一律按别名，
		// 只读消费位置（比较/丢弃）会漏释放（`r.ReadLine() == ""` 实测）。
		// 借用型内建方法由 stringCallArgOwned 排除（string.toString /
		// map.get）。
		if c, ok := expr.(*parser.CallExpr); ok && t.stringCallArgOwned(c) {
			t.emitRelease(block, val)
		}
		return
	}
	typ := t.inferTypeFromExprWithContext(expr)
	if typ == "" {
		return
	}
	if isFnNIRType(typ) {
		// 丢弃新建闭包值：释放一份引用（变量来源的闭包不在这里动）。
		if t.isFnFreshExpr(expr) {
			t.emitClosureRelease(block, val)
		}
		return
	}
	// 丢弃**拥有型临时值**（`a.pop()` 的弹出元素、返回数组/结构体的调用
	// 结果、容器/结构体/枚举字面量）：表达式结果无人接收 → 调用方负责释放。
	// 变量、借用视图、继承函数（arena）结果不在此列。
	if !t.paramTypeOwnsToken(typ) || !t.ownsTempExpr(expr) {
		return
	}
	if dt := t.tempDisposeDesc(block, val, typ); !descIsLazy(dt) {
		t.emitDropDesc(block, val, "", dt)
	}
}

// isFreshStringExpr 与 isStringFreshExpr 逻辑一致（用于代码可读性）
func (t *Translator) isFreshStringExpr(e parser.Expr) bool {
	return t.isStringFreshExpr(e)
}

// ============================================================================
// 返回结构体字段的自动值语义
//
// Nsoar 不想让用户思考内存：`r> b.items` 返回结构体字段里的容器时，
// 编译器按源的所有权自动选择搬移或深拷贝，用户无需写 clone：
//   - 源归本函数所有（本作用域声明的局部变量、拥有所有权的形参）→ 搬移：
//     返回值直接取字段指针，同时把源字段写零，函数收尾 drop 变成空操作；
//   - 源是借用（self 接收者、只读形参、全局、闭包捕获、未知）→ 深拷贝：
//     返回值拥有独立副本，源/调用方照常释放，绝不共享所有权。
// 字符串字段不在此列：既有 ARC retain 已保证安全。
// ============================================================================

// fieldMoveAction 待发射的「源字段置零」动作。
// 多返回值中先翻译全部值、再统一置零，避免同一字段的后续读取读到 null。
type fieldMoveAction struct {
	parent     parser.Expr // 父对象表达式（纯字段链，无副作用）
	fieldName  string
	fieldType  string
	fieldIndex int
	parentType string // 父对象 NIR 类型名（算真实字段偏移用，D378）
}

// structFieldChain 把纯字段访问链拆成根标识符与字段路径（a.b.c → "a", [b c]）。
// 方法调用、下标、字面量等一律返回 ok=false（不参与值语义调整）。
func structFieldChain(e parser.Expr) (root string, path []string, ok bool) {
	switch x := e.(type) {
	case *parser.Identifier:
		return x.Value, nil, true
	case *parser.InfixExpr:
		if x.Operator != "." {
			return "", nil, false
		}
		right, isID := x.Right.(*parser.Identifier)
		if !isID {
			return "", nil, false
		}
		r, p, isChain := structFieldChain(x.Left)
		if !isChain {
			return "", nil, false
		}
		return r, append(p, right.Value), true
	}
	return "", nil, false
}

// returnRootIsOwned 判断返回值的字段根标识符是否由本函数拥有：
// 本作用域局部声明 = 拥有；非只读形参 = 拥有（调用点已 move）；
// self / 只读形参 / 全局 / 闭包捕获 / 未知 = 借用（必须克隆）。
func (t *Translator) returnRootIsOwned(fn *nir.Function, root string) bool {
	// 闭包捕获：翻译闭包体时外层函数的作用域仍在栈上，捕获名会命中
	// 外层的局部声明——但捕获值归外层/闭包对象所有，必须按借用克隆。
	if alias, ok := t.varAliases[root]; ok && strings.HasPrefix(alias, "__cap_") {
		return false
	}
	for i := range t.declScopes {
		for _, name := range t.declScopes[i].names {
			if name == root {
				return true
			}
		}
	}
	// 闭包形参是**借用**（15_generics §8）：返回它时按值复制（clone），
	// 不能把调用方的对象搬出帧；字段搬出同样必须先复制。
	for i, name := range t.fnParamNames[fn.Name] {
		if name != root {
			continue
		}
		src := t.fnSourceNames[fn.Name]
		if src == "" || t.isReadOnlyParam == nil {
			return false // 效果未知：按借用处理（克隆安全）
		}
		return !t.isReadOnlyParam(src, i)
	}
	return false
}

// isFieldValueHeapType 判断类型是否需要值语义处理（容器/结构体/带载荷枚举；
// 字符串走 ARC、标量无所有权）。
//
// 带载荷枚举（`Xxx_tagged`）本体是堆上的「标签 + 载荷槽」结构，载荷里可能有
// 字符串/容器/嵌套枚举——赋值/存容器必须深拷贝，否则两边共用同一份载荷，
// 任一方析构都会把另一方悬垂。纯标签枚举在 NIR 里是 i64，按值复制即可。
func (t *Translator) isFieldValueHeapType(typ string) bool {
	if typ == "" || typ == "string" {
		return false
	}
	if isArrayNIRType(typ) || strings.HasPrefix(typ, "map[") {
		return true
	}
	if typ == "array" || typ == "map" {
		return true
	}
	if t.enumNameFromNIRType(typ) != "" {
		return true // 只有带载荷枚举会被 enumNameFromNIRType 认出来
	}
	_, isStruct := t.structFields[typ]
	return isStruct
}

// fieldZeroAction 生成置零动作；父对象类型未知（如 Shared<T>）时返回 nil。
func (t *Translator) fieldZeroAction(parent parser.Expr, fieldName string) *fieldMoveAction {
	parentType := t.inferTypeFromExprWithContext(parent)
	fields, ok := t.structFields[parentType]
	if !ok {
		return nil
	}
	fieldType, ok := fields[fieldName]
	if !ok || fieldType == "" {
		return nil
	}
	fieldIndex, ok := t.structFieldIndices[parentType][fieldName]
	if !ok {
		return nil
	}
	return &fieldMoveAction{parent: parent, fieldName: fieldName, fieldType: fieldType,
		fieldIndex: fieldIndex, parentType: parentType}
}

// emitFieldZero 把源字段写零：源对象随后的 drop 读到 null 即空操作
// （运行时 ndrop 对所有容器/结构体/字符串的 null 都安全）。
func (t *Translator) emitFieldZero(fn *nir.Function, block *nir.BasicBlock, act *fieldMoveAction) {
	obj := t.translateExpr(fn, block, act.parent)
	block.AddInst(&nir.StructSetInst{
		Obj:         obj,
		ObjType:     act.parentType,
		Field:       act.fieldName,
		Val:         &nir.ConstInt{Val: 0},
		FieldType:   act.fieldType,
		FieldDrop:   t.cloneTypeFor(act.fieldType),
		FieldIndex:  act.fieldIndex,
		FieldOffset: t.structFieldOffset(act.parentType, act.fieldName),
	})
}

// cloneTypeFor 把 NIR 类型编译成结构化 DropType（§8 D3：唯一克隆描述来源；
// FragID = 该类型在片段表中的下标）。
func (t *Translator) cloneTypeFor(nirType string) *core.DropType {
	frags := make([]*core.DropType, 0, 1)
	index := make(map[string]int)
	root := t.cloneTypeTableIn(nirType, &frags, index)
	for i, n := range frags {
		if n != nil && n.FragID < 0 {
			n.FragID = i
		}
	}
	return root
}

// cloneTypeTableIn 与 cloneDescTableIn 逐分支对应，只是产出结构节点。
// 递归类型返回同一指针（lower 的 coreDescNode 据此生成 'R' 片段引用）。
func (t *Translator) cloneTypeTableIn(nirType string, frags *[]*core.DropType, index map[string]int) *core.DropType {
	scalar := func() *core.DropType { return &core.DropType{Kind: core.DescScalar, FragID: -1} }
	switch {
	case nirType == "string":
		return &core.DropType{Kind: core.DescString, FragID: -1}
	case nirType == "i128" || nirType == "u128":
		return &core.DropType{Kind: core.DescWide, FragID: -1}
	case strings.HasPrefix(nirType, "fn_"):
		return &core.DropType{Kind: core.DescFunc, FragID: -1}
	case isArrayNIRType(nirType):
		elem := arrayElemNIRType(nirType)
		var el *core.DropType
		switch nir.ElemBytes(elem) {
		case 1:
			el = &core.DropType{Kind: core.DescScalar1, FragID: -1}
		case 2:
			el = &core.DropType{Kind: core.DescScalar2, FragID: -1}
		case 4:
			el = &core.DropType{Kind: core.DescScalar4, FragID: -1}
		default:
			el = t.cloneTypeTableIn(elem, frags, index)
		}
		return &core.DropType{Kind: core.DescArray, FragID: -1, Elem: el}
	case strings.HasPrefix(nirType, "map["):
		keyType, valType := splitMapNIRType(nirType)
		if keyType != "" {
			kc := mapKeyKindChar(keyType)
			return &core.DropType{Kind: core.DescMap, FragID: -1, KeyKind: kc[0],
				Val: t.cloneTypeTableIn(valType, frags, index)}
		}
		return &core.DropType{Kind: core.DescMap, FragID: -1, KeyKind: 'i', Val: scalar()}
	case nirType == "array":
		return &core.DropType{Kind: core.DescArray, FragID: -1, Elem: scalar()}
	case nirType == "map":
		return &core.DropType{Kind: core.DescMap, FragID: -1, KeyKind: 'i', Val: scalar()}
	}
	// 带载荷枚举：与 enumDesc 同结构（T<bodySlots>-<变体数>-<每变体字段...>）。
	if enumName := t.enumNameFromNIRType(nirType); enumName != "" {
		if _, isEnum := t.enumDecls[enumName]; isEnum {
			if id, seen := index[nirType]; seen {
				return (*frags)[id]
			}
			id := len(*frags)
			index[nirType] = id
			*frags = append(*frags, nil)
			bodySlots := t.enumBodySlots[enumName]
			if bodySlots <= 0 {
				bodySlots = 1
			}
			decls := t.enumDecls[enumName]
			dt := &core.DropType{Kind: core.DescEnum, FragID: id, Handle: true,
				SlotCount: bodySlots, VariantCount: len(decls)}
			(*frags)[id] = dt
			for _, d := range decls {
				if d == nil {
					dt.Variants = append(dt.Variants, nil)
					continue
				}
				fields := make([]*core.DropType, 0, len(d.Fields))
				for _, f := range d.Fields {
					ft := "i64"
					if f.Type != nil {
						ft = t.nirTypeOfSource(f.Type.Value)
					}
					fields = append(fields, t.cloneTypeTableIn(ft, frags, index))
				}
				dt.Variants = append(dt.Variants, fields)
			}
			return dt
		}
	}
	fields, ok := t.structFields[nirType]
	if !ok {
		return scalar()
	}
	if id, seen := index[nirType]; seen {
		return (*frags)[id]
	}
	id := len(*frags)
	index[nirType] = id
	*frags = append(*frags, nil)
	indices := t.structFieldIndices[nirType]
	ordered := make([]string, 0, len(fields))
	for name := range fields {
		ordered = append(ordered, name)
	}
	sort.Slice(ordered, func(i, j int) bool { return indices[ordered[i]] < indices[ordered[j]] })
	dt := &core.DropType{Kind: core.DescStruct, FragID: id, Handle: t.isHandleType(nirType)}
	if sz, ok := t.valueStructSize(nirType); ok {
		dt.Inline = true
		dt.Size = sz
	}
	(*frags)[id] = dt
	for _, name := range ordered {
		dt.Fields = append(dt.Fields, t.cloneTypeTableIn(fields[name], frags, index))
	}
	return dt
}

// mapKeyKindChar 把 NIR 键类型串映射成描述串里的单字符键种类。
//
// 与 semantic.mapKeyKindDigit 保持一致：
//
//	's' 字符串（需 release）  'i' 整数/枚举  'f' 浮点  'b' bool  'p' 指针
//
// 枚举与整数都是「不 release 的机器字」，统一归 'i'（与 semantic 的
// mapKeyKindDigit 严格一致）。
func mapKeyKindChar(nirKeyType string) string {
	switch {
	case nirKeyType == "string":
		return "s"
	case nirKeyType == "f32" || nirKeyType == "f64":
		return "f"
	case nirKeyType == "i1":
		return "b"
	case nirKeyType == "ptr" || strings.HasPrefix(nirKeyType, "ptr_"):
		return "p"
	}
	// 纯标签枚举在 NIR 里是 i64；带载荷枚举是 Xxx_tagged。
	// 两者都按 tag 比较，释放时同样不需要 release。
	return "i"
}

// isBorrowedElemExpr 判断右值表达式是否为「借用视图」：下标读取或结构体
// 字段读取。这类值不拥有堆对象；写入拥有所有权的宿主（数组槽/Map 值/
// 结构体字段）前必须深克隆，否则会与源视图共享同一对象（收尾双重释放）。
func (t *Translator) isBorrowedElemExpr(expr parser.Expr) bool {
	switch e := expr.(type) {
	case *parser.IndexExpr:
		return true
	case *parser.Identifier:
		// match 载荷绑定 / 闭包形参是借用视图：赋给局部变量/字段/容器、
		// 整体返回或交给拥有型形参前都必须深拷贝，否则两处持有同一块堆内存。
		return t.matchBindings[e.Value] || t.closureBorrowParams[e.Value]
	case *parser.InfixExpr:
		if e.Operator != "." {
			return false
		}
		// 左值根是**类型名/包名**时不是字段访问：`Node.Empty` / `Type.member`
		// 是值构造，没有宿主可借用。漏判会让 `val e := Node.Empty` 在声明点
		// 被当成借用视图而深克隆一份（克隆被 drop，源本体泄漏）。
		root := e.Left
		for {
			if lid, ok := root.(*parser.Identifier); ok {
				if _, isLocal := t.varTypes[lid.Value]; isLocal {
					return true
				}
				if t.loadedPkgNames[lid.Value] {
					return false
				}
				if t.isTypeNamespace(lid.Value) {
					return false
				}
				return true
			}
			if inf, ok := root.(*parser.InfixExpr); ok && inf.Operator == "." {
				root = inf.Left
				continue
			}
			return true
		}
	}
	return false
}

// adjustFieldReturnValue 对「结构体字段容器/结构体返回」做自动值语义处理。
// moved 记录本次 return 已搬移的字段路径（多返回值场景）：
// 第一次出现可搬移，之后重复出现改为克隆（避免双重所有权）。
// 返回调整后的值与可选的置零动作（动作延后到所有值翻译完毕再发射）。
func (t *Translator) adjustFieldReturnValue(fn *nir.Function, block *nir.BasicBlock,
	expr parser.Expr, val nir.Value, moved map[string]bool) (nir.Value, *fieldMoveAction) {
	// 枚举变体构造（`Ev.Quit` / `Ev.Click(x)`）在语法上是点号表达式，但翻译器
	// 为它**新建**标签结构体（所有权归返回值），不是借用视图——不能走下面的
	// 「返回字段借用视图必须深拷贝」路径（否则每次返回都多一份永不释放的克隆）。
	if t.isFreshEnumValueExpr(expr) {
		return val, nil
	}
	root, path, ok := structFieldChain(expr)
	if !ok || len(path) == 0 {
		// 容器下标读取（`r> a[0]` / `r> m[k]`）与字段一样是借用视图：
		// 宿主随后释放同一元素 → 返回前深拷贝，返回值拥有独立所有权。
		// （搬移出局部容器的单个槽位需要写零该槽，索引可能带副作用，统一克隆。）
		if _, isIndex := expr.(*parser.IndexExpr); isIndex {
			typ := t.inferTypeFromExprWithContext(expr)
			if t.isFieldValueHeapType(typ) {
				if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
					return t.emitArenaClone(block, val, arenaDesc{Type: dt}), nil
				}
			}
		}
		// 数组元素/嵌套链的字段访问（`arr[0].xs` / `m[k].field` / `arr[i].a.b`）：
		// structFieldChain 无法把「带下标/嵌套的基」解析成干净的拥有链，
		// 返回值是宿主元素字段的借用视图 → 宿主析构后悬垂（双重释放）。
		// 统一深拷贝出独立所有权（这些位置无法可靠「置零源字段搬移」）。
		if infix, isInfix := expr.(*parser.InfixExpr); isInfix && infix.Operator == "." {
			typ := t.inferTypeFromExprWithContext(expr)
			if t.isFieldValueHeapType(typ) {
				if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
					return t.emitArenaClone(block, val, arenaDesc{Type: dt}), nil
				}
			}
		}
		// `r> m.get(k)`：Map.get 返回宿主值槽的借用视图，必须深拷贝。
		if call, isCall := expr.(*parser.CallExpr); isCall && len(call.Args) == 1 {
			if infix, isInfix := call.Func.(*parser.InfixExpr); isInfix && infix.Operator == "." {
				if id, isID := infix.Right.(*parser.Identifier); isID && id.Value == "get" {
					typ := t.inferTypeFromExprWithContext(expr)
					if t.isFieldValueHeapType(typ) {
						if dt := t.cloneTypeFor(typ); !descIsLazy(dt) {
							return t.emitArenaClone(block, val, arenaDesc{Type: dt}), nil
						}
					}
				}
			}
		}
		return val, nil
	}
	typ := t.inferTypeFromExprWithContext(expr)
	if !t.isFieldValueHeapType(typ) {
		return val, nil
	}
	key := root + "." + strings.Join(path, ".")
	movable := t.returnRootIsOwned(fn, root) && (moved == nil || !moved[key])
	if movable {
		parent := expr
		if infix, isInfix := expr.(*parser.InfixExpr); isInfix {
			parent = infix.Left
		}
		if act := t.fieldZeroAction(parent, path[len(path)-1]); act != nil {
			if moved != nil {
				moved[key] = true // 仅成功登记搬移后去重
			}
			return val, act
		}
	}
	// 借用源 / 无法置零：深拷贝，返回值拥有独立所有权
	dt := t.cloneTypeFor(typ)
	if descIsLazy(dt) {
		return val, nil
	}
	return t.emitArenaClone(block, val, arenaDesc{Type: dt}), nil
}

func (t *Translator) setFnReturn(fn *nir.Function, block *nir.BasicBlock, ret *nir.ReturnInst) {
	// 循环独占资源（for-in 快照/临时迭代源）：return 提前退出不会经过
	// 循环 exitBlock，必须在这里逐层（内→外）补释放，否则每次循环内
	// `r>` 泄漏一份快照数组（http.hasHeaderCI 实测）。
	for i := len(t.loopReturnDrops) - 1; i >= 0; i-- {
		for _, emit := range t.loopReturnDrops[i] {
			emit(block)
		}
	}
	// 结构化收尾：先等待/取消本函数根 scope 内的所有子任务（子任务可能仍
	// 引用函数内对象），再执行 defer 与局部变量 drop。
	t.emitScopeEndTo(block)
	// defer 是块作用域：return 会离开所有打开的块，按「最内层先」执行。
	// 必须在局部变量 drop 之前（defer 可能读这些变量）。
	t.emitAllDefers(fn, block)
	// 拥有型按值字符串形参槽：出口释放槽内当前引用（入口已 retain 一份）。
	// 必须在 defer 之后（defer 可能读形参）、返回值 retain 之后（调用方
	// 拿到的副本独立于槽）。被 move 走的形参没有建立拥有型槽。
	for _, slot := range t.fnExitSlotReleases {
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ValRefInst{Result: vr, Name: slot, Typ: "string"})
		t.emitRelease(block, vr)
	}
	// try_scope 字符串结果槽：块内提前 return（含错误路径）时消费者还没
	// 取得结果引用 → 在这里释放；正常求值路径已在 translateScope 标记
	// moved，由消费者负责释放。
	for _, slot := range t.fnTrySlots {
		if t.fnTryMoved[slot] {
			continue
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ValRefInst{Result: vr, Name: slot, Typ: "string"})
		t.emitRelease(block, vr)
	}
	// 结构体字段的递归释放由注入阶段的 DropInst（nsoar_drop_desc）统一完成。
	// Pops 延迟回填：注册到 [floor..栈顶] 各层，每层 push 定型时 +1。
	inherited := len(t.fnInheritedStack) > 0 && t.fnInheritedStack[len(t.fnInheritedStack)-1]
	// 运行时内核没有隐式 fn mark，不能做尾段 transfer（marker 不存在）。
	if t.noRegionMark {
		inherited = false
	}
	ownMark := ""
	if len(t.fnMarkStack) > 0 {
		ownMark = t.fnMarkStack[len(t.fnMarkStack)-1]
	}
	// 闭包边界（inherited 但 ownMark==""）只登记闭包体内声明的变量；
	// 闭包在调用方词法栈上翻译，unionDeclNames() 会把外层变量也带进来，
	// 它们不归闭包析构（捕获值由闭包对象/外层负责）。
	vars := t.unionDeclNames()
	if inherited && ownMark == "" {
		floor := t.fnFloorStack[len(t.fnFloorStack)-1]
		vars = t.unionDeclNamesFrom(floor)
	}
	se := &nir.ScopeEndInst{Label: "fn_exit", Vars: vars}
	block.AddInst(se)
	if !inherited || ownMark == "" {
		// 非继承函数，或闭包边界（闭包没有自己的 fn mark，不能 transfer）：
		// 保持原语义——按 retArenaDepth 决定哪些作用域在返回路径回卷。
		if !inherited {
			floor := t.fnFloorStack[len(t.fnFloorStack)-1]
			t.registerEarlyExit(se, floor)
		} else if t.retArenaDepth == -1 {
			floor := t.fnFloorStack[len(t.fnFloorStack)-1]
			t.registerEarlyExit(se, floor)
		} else if t.retArenaDepth >= 0 {
			t.registerEarlyExit(se, t.retArenaDepth+1)
		}
	} else {
		// S4：继承函数把**整段尾区**移交给调用方（region.transfer），
		// 因此返回路径不发射 region.release（NoRelease），mark 栈由 transfer
		// 统一裁剪。drops 的注册范围保持原判定——所有权已随返回值转移的
		// 变量不在 drops 里（语义层已标 moved），其余临时变量照常析构。
		se.NoRelease = true
		// -1 = 返回值非 arena（任意层可回卷）；>=0 = 分配所在层，
		// 该层及其浅层必须保留（回卷会释放返回值本体）；
		// -2 = 形态未知 → 保守不回卷（泄漏安全，优先于悬垂）。
		if t.retArenaDepth == -1 {
			floor := t.fnFloorStack[len(t.fnFloorStack)-1]
			t.registerEarlyExit(se, floor)
		} else if t.retArenaDepth >= 0 {
			t.registerEarlyExit(se, t.retArenaDepth+1)
		}
		// fn marker 在 fn 作用域进入时存入具名变量；返回前移交尾段。
		m := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ValRefInst{Result: m, Name: ownMark, Typ: "i64"})
		block.AddInst(&nir.CallInst{Func: "nsoar_region_transfer",
			Args: []nir.Value{m}, RetType: "void"})
		t.stampLastCall(block)
	}
	t.retArenaDepth = -2
	block.SetTerminator(ret)
}

// arenaExprDepth 估算表达式结果所属 arena 块的作用域深度：
//
//	-1 = 确定非 arena（堆/栈/标量/字符串，任意内层作用域可回卷）
//	-2 = 形态未知（保守不回卷——泄漏安全，悬垂禁止）
//	>=0 = arena 分配所在作用域深度（只能回卷比它更深的作用域）
//
// 只用于继承函数的 return 值。字段/下标/切片沿根对象递归取深度：
// 子对象必然分配在根对象所在层或更浅层，取其层是安全上界。
func (t *Translator) arenaExprDepth(expr parser.Expr) int {
	switch e := expr.(type) {
	case *parser.Identifier:
		if d, ok := t.arenaValDepth[e.Value]; ok {
			return d
		}
		return -1
	case *parser.StructLit, *parser.ArrayLit, *parser.MapLit:
		// 继承函数的 return 字面量由 translateReturn 标记 pendingArena，
		// 分配在当前作用域顶部
		return len(t.declScopes) - 1
	case *parser.CallExpr:
		return t.callExprArenaDepth(e)
	case *parser.IndexExpr:
		return t.arenaExprDepth(e.Left)
	case *parser.SliceExpr:
		return t.arenaExprDepth(e.Left)
	case *parser.InfixExpr:
		if e.Operator == "." {
			return t.arenaExprDepth(e.Left) // 字段访问：根对象所在层
		}
		return -1 // 算术/比较等结果为标量或字符串
	case *parser.PrefixExpr:
		return t.arenaExprDepth(e.Right)
	case *parser.YieldExpr:
		return t.arenaExprDepth(e.Value)
	case *parser.AssignExpr:
		return t.arenaExprDepth(e.Right)
	case *parser.ErrorHandlerExpr:
		// 传播形态（无 handler）的结果来自内部表达式；带 handler 时
		// 失败路径的返回值可能来自 handler 块 → 形态未知
		if e.Handler == nil {
			return t.arenaExprDepth(e.Expr)
		}
		return -2
	case *parser.ClosureExpr:
		return -1 // 闭包对象由 nsoar_closure_new 堆分配
	case *parser.ErrorTagExpr:
		return -1 // 错误标签是标量
	case *parser.IntLit, *parser.FloatLit, *parser.StringLit, *parser.BoolLit,
		*parser.NilLit, *parser.CastExpr:
		return -1
	}
	return -2 // BlockExpr 等未知形态：由 return 处克隆晋升兜底
}

// inheritedReturnDesc 查找继承函数返回类型的结构化克隆描述。
// 支持后缀匹配：翻译器使用限定名（pkg.Func / pkg.Struct.method），
// 语义层的键可能是短名（Func / Struct.method）。
func (t *Translator) inheritedReturnDesc(funcName string) (arenaDesc, bool) {
	if len(t.inheritedReturnTypes) == 0 {
		return arenaDesc{}, false
	}
	if dt, ok := t.inheritedReturnTypes[funcName]; ok {
		return arenaDesc{Type: dt}, true
	}
	for name, dt := range t.inheritedReturnTypes {
		if strings.HasSuffix(funcName, "."+name) {
			return arenaDesc{Type: dt}, true
		}
	}
	return arenaDesc{}, false
}

// callStringFresh 调用结果是否是「新构造的字符串引用」（免 retain）。
// 语义层按函数返回摘要给出（Fresh = 新构造；Param = 别名；Static/未知
// = 保守按别名）。包限定调用传限定名，方法传短名（语义侧唯一后缀匹配）。
func (t *Translator) callStringFresh(e *parser.CallExpr) bool {
	if t.stringReturnFresh == nil || e == nil {
		return false
	}
	switch f := e.Func.(type) {
	case *parser.Identifier:
		return t.stringReturnFresh(f.Value)
	case *parser.InfixExpr:
		if f.Operator != "." {
			return false
		}
		rid, ok := f.Right.(*parser.Identifier)
		if !ok || rid == nil {
			return false
		}
		if lid, ok := f.Left.(*parser.Identifier); ok && t.loadedPkgNames[lid.Value] {
			return t.stringReturnFresh(lid.Value + "." + rid.Value)
		}
		return t.stringReturnFresh(rid.Value)
	}
	return false
}

// callExprArenaDepth 调用表达式的 arena 分配深度（语义同 arenaExprDepth）：
// 返回 Fresh/Unknown → 移交后落在调用方当前 region 顶；
// Static → 非 arena（-1）；Param(i) → 沿第 i 个实参的来源取深度。
//
// P5：来源来自语义层逐函数摘要，不再按函数名/接收者类型猜测。
func (t *Translator) callExprArenaDepth(e *parser.CallExpr) int {
	if kind, param, ok := t.callReturnOrigin(e); ok {
		switch kind {
		case semantic.ReturnStatic:
			return -1
		case semantic.ReturnFresh, semantic.ReturnUnknown:
			return len(t.declScopes) - 1
		case semantic.ReturnParamOrigin:
			args := t.callEffectiveArgs(e)
			if param >= 0 && param < len(args) {
				return t.arenaExprDepth(args[param])
			}
			return -2
		}
	}
	// 摘要不可用：外部函数/函数值调用。P5 起不再按名字后缀猜继承：
	// 直接函数名（含包限定）未知 → 视为非 arena；接收者/目标不可静态
	// 判定的方法调用 → 保守不回收。
	switch f := e.Func.(type) {
	case *parser.Identifier:
		if _, isVar := t.varTypes[f.Value]; isVar {
			return -2 // 函数指针/闭包调用
		}
		return -1
	case *parser.InfixExpr:
		if f.Operator != "." {
			return -2
		}
		if _, ok := f.Right.(*parser.Identifier); !ok {
			return -2
		}
		if left, ok := f.Left.(*parser.Identifier); ok {
			if t.module.GetFunction(left.Value+"."+f.Right.(*parser.Identifier).Value) != nil ||
				t.loadedPkgNames[left.Value] {
				return -1
			}
		}
		return -2
	}
	return -2
}

// callReturnOrigin 解析调用目标并查返回来源摘要（按候选名依次尝试）。
func (t *Translator) callReturnOrigin(e *parser.CallExpr) (semantic.ReturnKind, int, bool) {
	if t.returnOrigin == nil || e == nil {
		return semantic.ReturnStatic, -1, false
	}
	candidates := make([]string, 0, 4)
	switch f := e.Func.(type) {
	case *parser.Identifier:
		if _, isVar := t.varTypes[f.Value]; isVar {
			return semantic.ReturnStatic, -1, false
		}
		candidates = append(candidates, f.Value)
		if t.currentPkg != "" {
			candidates = append(candidates, t.currentPkg+"."+f.Value)
		}
	case *parser.InfixExpr:
		if f.Operator != "." {
			return semantic.ReturnStatic, -1, false
		}
		right, rok := f.Right.(*parser.Identifier)
		if !rok {
			return semantic.ReturnStatic, -1, false
		}
		if left, lok := f.Left.(*parser.Identifier); lok {
			if t.module.GetFunction(left.Value+"."+right.Value) != nil || t.loadedPkgNames[left.Value] {
				candidates = append(candidates, left.Value+"."+right.Value, right.Value)
			} else {
				if rt := t.inferTypeFromExprWithContext(f.Left); rt != "" {
					rt = strings.TrimPrefix(rt, "shared_")
					candidates = append(candidates, rt+"."+right.Value, right.Value)
				} else {
					candidates = append(candidates, right.Value)
				}
			}
		} else if rt := t.inferTypeFromExprWithContext(f.Left); rt != "" {
			rt = strings.TrimPrefix(rt, "shared_")
			candidates = append(candidates, rt+"."+right.Value, right.Value)
		}
	default:
		return semantic.ReturnStatic, -1, false
	}
	for _, name := range candidates {
		if kind, param, ok := t.returnOrigin(name); ok {
			return kind, param, true
		}
	}
	return semantic.ReturnStatic, -1, false
}

// callEffectiveArgs 方法调用把接收者算作第 0 个实参（与语义摘要一致）；
// 包限定函数/静态方法 `Type.method(...)` 不含接收者实参。
func (t *Translator) callEffectiveArgs(e *parser.CallExpr) []parser.Expr {
	if e == nil {
		return nil
	}
	inf, ok := e.Func.(*parser.InfixExpr)
	if !ok || inf.Operator != "." {
		return e.Args
	}
	if id, isID := inf.Left.(*parser.Identifier); isID {
		if _, isVar := t.varTypes[id.Value]; !isVar {
			if _, isStruct := t.structFields[id.Value]; isStruct {
				return e.Args
			}
			if t.loadedPkgNames[id.Value] || strings.Contains(id.Value, "<") {
				return e.Args
			}
		}
	}
	out := make([]parser.Expr, 0, len(e.Args)+1)
	out = append(out, inf.Left)
	return append(out, e.Args...)
}

// emitScopeEndTo 发射本函数/闭包根 scope 的结构化收尾调用
func (t *Translator) emitScopeEndTo(block *nir.BasicBlock) {
	if len(t.scopeTokens) == 0 {
		return
	}
	tokenName := t.scopeTokens[len(t.scopeTokens)-1]
	tokenID := t.builder.NewVR()
	tokenVR := &nir.VirtualRegister{ID: tokenID}
	block.AddInst(&nir.ValRefInst{Result: tokenVR, Name: tokenName, Typ: "i64"})
	block.AddInst(&nir.CallInst{Func: "nsoar_scope_end_to",
		Args: []nir.Value{tokenVR}, RetType: "void"})
	t.stampLastCall(block)
}

// emitScopeEndToErr 收尾根 scope 并取回首个未消费错误（i16）。
// 返回 nil 表示当前函数没有根 scope（无 spawn）。
func (t *Translator) emitScopeEndToErr(block *nir.BasicBlock) nir.Value {
	if len(t.scopeTokens) == 0 {
		return nil
	}
	tokenName := t.scopeTokens[len(t.scopeTokens)-1]
	tokenID := t.builder.NewVR()
	tokenVR := &nir.VirtualRegister{ID: tokenID}
	block.AddInst(&nir.ValRefInst{Result: tokenVR, Name: tokenName, Typ: "i64"})
	errVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.CallInst{Result: errVR, Func: "nsoar_scope_end_to_err",
		Args: []nir.Value{tokenVR}, RetType: "i16"})
	t.stampLastCall(block)
	return errVR
}

// translateReturn 翻译 return 语句
// applyContainerHints 为容器字面量按目标 NIR 类型设置元素/键值 hint（B）。
// 返回需要恢复的三个旧值。
func (t *Translator) applyContainerHints(expr parser.Expr, targetNIR string) (string, string, string) {
	sa, sv, sk := t.arrayElemHint, t.mapValueHint, t.mapKeyHint
	if _, isArr := expr.(*parser.ArrayLit); isArr && isArrayNIRType(targetNIR) {
		t.arrayElemHint = t.nirTypeOfSource(arrayElemNIRType(targetNIR))
	}
	if _, isMap := expr.(*parser.MapLit); isMap && strings.HasPrefix(targetNIR, "map[") {
		if k, v := splitMapNIRType(targetNIR); k != "" && v != "" {
			t.mapKeyHint = k
			t.mapValueHint = t.nirTypeOfSource(v)
		}
	}
	return sa, sv, sk
}

func (t *Translator) restoreContainerHints(sa, sv, sk string) {
	t.arrayElemHint = sa
	t.mapValueHint = sv
	t.mapKeyHint = sk
}

// translateReturn 翻译返回语句。
func (t *Translator) translateReturn(fn *nir.Function, block *nir.BasicBlock, stmt *parser.ReturnStmt) {
	// 返回位置是 Option.None 的元素类型来源之一（D303）。
	savedOptHint := t.optionElemHint
	t.optionElemHint = ""
	if strings.HasPrefix(fn.ReturnType, "Option_") {
		t.optionElemHint = optionElemNIRType(fn.ReturnType)
	}
	defer func() { t.optionElemHint = savedOptHint }()
	// 泛型枚举实例作返回类型（D380）：`r> Maybe.Some(x)` 无类型实参，
	// 靠函数返回类型注解 `Maybe<i64>` 推断 T。设 enumInstanceHint。
	// 带错误组时 fn.ReturnType 是元组名 `__tuple_Box<i64>_i16`——先取出成功值
	// 类型 `Box<i64>` 再判断，否则 base 截成 `__tuple_Box` 匹配不到模板（D381）。
	savedEnumHint := t.enumInstanceHint
	retTypeForHint := fn.ReturnType
	if strings.HasPrefix(retTypeForHint, "__tuple_") {
		retTypeForHint = tupleValueTypeName(retTypeForHint)
	}
	if strings.Contains(retTypeForHint, "<") {
		base := retTypeForHint
		if i := strings.Index(base, "<"); i >= 0 {
			base = base[:i]
		}
		if _, ok := t.genericEnums[base]; ok {
			t.enumInstanceHint = retTypeForHint
		}
	}
	defer func() { t.enumInstanceHint = savedEnumHint }()
	// 128 位返回类型：常量返回值按目标宽度计算（`r> maxi64 + 1`）。
	savedIntHint := t.intExprHint
	t.intExprHint = ""
	t.constExprTyp = ""
	if fn.ReturnType == "i128" || fn.ReturnType == "u128" {
		t.intExprHint = fn.ReturnType
	}
	defer func() { t.intExprHint = savedIntHint }()
	// 多返回值 !> { ... } 块内的 r>：逐个写入 sret 缓冲，再跳到汇合块。
	if t.errHandlerMultiBuf != nil {
		multiOffsets := t.multiRetOffsets(t.errHandlerMultiTypes)
		for i, val := range stmt.Values {
			if i >= len(t.errHandlerMultiTypes) {
				break
			}
			sa, sv, sk := t.applyContainerHints(val, t.errHandlerMultiTypes[i])
			v := t.translateExpr(fn, block, val)
			t.restoreContainerHints(sa, sv, sk)
			v = t.coerceReturnOrArg(block, v, val, t.errHandlerMultiTypes[i])
			// sret 缓冲由调用方持有：借用的字符串（尤其 `error`）必须 retain。
			// `error.move()` 也按副本处理（多 retain 一次，清理块释放）。
			if t.errHandlerMultiTypes[i] == "string" &&
				(!t.isStringFreshExpr(val) || handlerMovesError(val)) {
				t.emitRetain(block, v)
			}
			block.AddInst(&nir.TupleSetInst{
				Buffer: t.errHandlerMultiBuf,
				Index:  i,
				Offset: multiOffsets[i],
				Val:    v,
				Typ:    t.errHandlerMultiTypes[i],
			})
		}
		if t.errHandlerJoin != nil {
			block.SetTerminator(&nir.BranchInst{Target: t.errHandlerJoin})
		}
		return
	}
	// !> { ... } 块内的 r> 是处理块的值：写入结果槽后跳到汇合块，
	// 绝不能再按函数返回处理（否则会提前结束外层函数）。
	if t.errHandlerResult != "" {
		if len(stmt.Values) > 0 {
			sa, sv, sk := t.applyContainerHints(stmt.Values[0], t.errHandlerType)
			val := t.translateExpr(fn, block, stmt.Values[0])
			t.restoreContainerHints(sa, sv, sk)
			src := t.inferTypeFromExprWithContext(stmt.Values[0])
			if src == "" {
				src = t.errHandlerType
			}
			val = t.coerceNumeric(block, val, src, t.errHandlerType)
			// 结果槽持有独立引用：借用的字符串（尤其 `r> error`）必须 retain；
			// `error.move()` 也按副本处理（多 retain 一次，清理块释放），
			// 使处理块出口统一经过清理块。
			if t.errHandlerType == "string" &&
				(!t.isStringFreshExpr(stmt.Values[0]) || handlerMovesErrorStmts(stmt.Values)) {
				t.emitRetain(block, val)
			}
			block.AddInst(&nir.WriteInst{Name: t.errHandlerResult, Val: val})
		}
		if t.errHandlerJoin != nil {
			block.SetTerminator(&nir.BranchInst{Target: t.errHandlerJoin})
		}
		return
	}
	if len(stmt.Values) == 0 {
		t.retArenaDepth = -1 // 无返回值：不持有 arena 值，内层作用域可全部回卷
		if fn.ErrorType != "" {
			// 纯失败函数（fn f() !E）的裸 r> 表示成功：按 ABI 返回错误 0
			t.emitErrorReturn(fn, block, t.emitScopeEndToErr(block))
			return
		}
		t.setFnReturn(fn, block, &nir.ReturnInst{})
		return
	}

	// 多返回值：写入调用方提供的 sret 缓冲（__retptr）
	if len(fn.MultiRetTypes) > 0 {
		// 失败返回：`r> E::X` 只写错误索引（0 之外的值），成功值不写入。
		if len(stmt.Values) == 1 {
			if _, isErrorTag := stmt.Values[0].(*parser.ErrorTagExpr); isErrorTag {
				tag := t.translateErrorTag(fn, block, stmt.Values[0].(*parser.ErrorTagExpr))
				tag = t.coerceNumeric(block, tag, "i64", "i16")
				t.retArenaDepth = -1
				t.setFnReturn(fn, block, &nir.ReturnInst{Val: tag})
				return
			}
		}
		inherited := t.fnIsInherited(fn.Name)
		// 通过 ValRef 取 __retptr 的**值**：状态机函数里参数是帧槽，
		// 直接引用变量名会拿到槽地址而不是缓冲指针。
		retPtrVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ValRefInst{Result: retPtrVR, Name: "__retptr", Typ: "i8*"})
		retOffsets := t.multiRetOffsets(fn.MultiRetTypes)
		movedFields := make(map[string]bool)
		var fieldZeros []*fieldMoveAction
		for i, val := range stmt.Values {
			if i >= len(fn.MultiRetTypes) {
				break
			}
			if inherited {
				switch val.(type) {
				case *parser.StructLit, *parser.ArrayLit, *parser.MapLit:
					t.pendingArena = true
				}
			}
			// 容器字面量按该返回位置的声明类型提供元素/键值 hint（B）。
			sa, sv, sk := t.applyContainerHints(val, fn.MultiRetTypes[i])
			// 字符串别名按 ARC 规则 retain（与单返回值路径一致）；
			// 容器/结构体已由语义标记 move，作用域结束不再 drop。
			v := t.retainExprValue(fn, block, val)
			t.restoreContainerHints(sa, sv, sk)
			// 返回结构体字段容器：按源所有权自动搬移或深拷贝
			var zeroAct *fieldMoveAction
			v, zeroAct = t.adjustFieldReturnValue(fn, block, val, v, movedFields)
			if zeroAct != nil {
				fieldZeros = append(fieldZeros, zeroAct)
			}
			// 每个返回值按声明位置对齐类型（窄整数扩展、整数→浮点等
			// 规范允许的隐式拓宽），与单返回值路径一致。
			if _, fixed := fixedArrayNIRLen(fn.MultiRetTypes[i]); fixed && !t.isFreshFixedArrayExpr(val) {
				v = t.cloneFixedArrayValue(block, v, fn.MultiRetTypes[i])
			} else {
				v = t.coerceReturnOrArg(block, v, val, fn.MultiRetTypes[i])
			}
			block.AddInst(&nir.TupleSetInst{
				Buffer: retPtrVR,
				Index:  i,
				Offset: retOffsets[i],
				Val:    v,
				Typ:    fn.MultiRetTypes[i],
			})
		}
		// 所有返回值翻译完毕后再置零源字段（同一字段被重复返回时，
		// 其余出现已克隆，置零不会影响它们）
		for _, act := range fieldZeros {
			t.emitFieldZero(fn, block, act)
		}
		// 多返回值不做精确 arena 回卷（泄漏安全）
		t.retArenaDepth = -2
		if fn.ErrorType != "" {
			// 成功：返回错误索引 0；根 scope / 错误型任务等待的失败
			// 仍沿本函数 !E 传播（与单返回值路径一致）。
			var errVal nir.Value = &nir.ConstInt{Val: 0}
			if t.taskErrSlot != nil {
				loadID := t.builder.NewVR()
				loadVR := &nir.VirtualRegister{ID: loadID}
				block.AddInst(&nir.LoadInst{Result: loadVR, Typ: "i16", Ptr: t.taskErrSlot})
				errVal = loadVR
			} else if scopeErr := t.emitScopeEndToErr(block); scopeErr != nil {
				errVal = scopeErr
			}
			t.setFnReturn(fn, block, &nir.ReturnInst{Val: errVal})
			return
		}
		t.setFnReturn(fn, block, &nir.ReturnInst{})
		return
	}

	// 返回闭包：translateExpr(ClosureExpr) 直接产出闭包对象 [fnptr, captures...]
	if _, ok := stmt.Values[0].(*parser.ClosureExpr); ok {
		t.retArenaDepth = -1 // 闭包对象走堆分配，不持有 arena 本体
		val := t.translateExpr(fn, block, stmt.Values[0])
		t.setFnReturn(fn, block, &nir.ReturnInst{Val: val})
		return
	}

	// 区域继承：返回字面量且函数退出不回收帧 → 字面量分配进作用域 arena
	// （对象由调用方作用域回收——递归构建树/数组的前提）
	inheritedFn := t.fnIsInherited(fn.Name)
	if len(stmt.Values) > 0 && inheritedFn {
		// 带用户析构的结构体是**资源包装**（sync.*）：返回值会被调用方长期
		// 持有、跨任务传递，本体必须在静态 region（struct.new）而不是调用方
		// arena 帧里——arena 帧在调用方作用域结束即回滚，捕获到闭包/任务里的
		// 句柄会悬垂（实测 `spawn(wg.clone())` 运行期「同步原语：无效句柄」）。
		// 同理它的捕获释放会 free 本体，只有静态/堆本体才能 free。
		hasDropper := fn.ReturnType != "" && t.structDropper != nil &&
			t.structDropper(fn.ReturnType) != ""
		switch stmt.Values[0].(type) {
		case *parser.StructLit, *parser.ArrayLit, *parser.MapLit:
			if !hasDropper {
				t.pendingArena = true
			}
		}
	}
	// 记录返回值 arena 分配深度（提前 return 的安全回卷边界；非继承函数不用）
	if inheritedFn {
		t.retArenaDepth = t.arenaExprDepth(stmt.Values[0])
	} else {
		t.retArenaDepth = -1
	}
	// S4：返回值不再要求「浅层作用域不 push」——返回路径改为
	// region.transfer(fn_marker) 移交整段尾区，所有作用域都按正常规则 push/pop
	// （更深层作用域的正常退出还能按轮回收临时对象）。
	// 容器字面量返回按函数返回类型提供元素/键值提示（B）：否则
	// `fn f() : []i8 { r> [50 + 50, 2] }` 的字面量按首元素推断成 []i64，
	// 调用方按 []i8 读取时布局不匹配。
	savedArrayHint := t.arrayElemHint
	savedMapValueHint := t.mapValueHint
	savedMapKeyHint := t.mapKeyHint
	if _, isArr := stmt.Values[0].(*parser.ArrayLit); isArr && isArrayNIRType(retTypeForHint) {
		t.arrayElemHint = t.nirTypeOfSource(arrayElemNIRType(retTypeForHint))
	}
	if _, isMap := stmt.Values[0].(*parser.MapLit); isMap && strings.HasPrefix(retTypeForHint, "map[") {
		if k, v := splitMapNIRType(retTypeForHint); k != "" && v != "" {
			t.mapKeyHint = k
			t.mapValueHint = t.nirTypeOfSource(v)
		}
	}
	val := t.translateExpr(fn, block, stmt.Values[0])
	t.arrayElemHint = savedArrayHint
	t.mapValueHint = savedMapValueHint
	t.mapKeyHint = savedMapKeyHint
	// if/switch 表达式在合流块产值：后续 return 必须发射到合流块
	block = t.consumeMergeBlock(block)
	t.switchMergeBlock = nil
	// 线性核心：返回借用视图时物化独立副本（值语义，不把宿主借出帧）。
	// match 载荷绑定变量同属借用视图（viewNeedsCopyExpr 已覆盖）：返回时
	// 物化副本后，subject 保持完整所有权、正常作用域释放——语义层因此不再
	// 需要把 subject 整体判为已转移（那会漏掉枚举本体与其他载荷字段）。
	val = t.emitViewCopyIfNeeded(block, stmt.Values[0], val)

	// 函数值别名返回：早于任何 error 元组/作用域收尾路径 retain 一个引用
	// （本函数返回后局部变量会被释放，调用方必须持有独立引用）。
	if isFnNIRType(t.inferTypeFromExprWithContext(stmt.Values[0])) && !t.isFnFreshExpr(stmt.Values[0]) {
		t.emitClosureRetain(block, val)
	}

	// 定长数组返回值是值类型：复制给调用方，源变量保持可用
	// （数组字面量是新建对象，直接转移）。
	if _, fixed := fixedArrayNIRLen(fn.ReturnType); fixed && !t.isFreshFixedArrayExpr(stmt.Values[0]) {
		val = t.cloneFixedArrayValue(block, val, fn.ReturnType)
	}

	// **值类型结构体返回值：复制给调用方**（05_内存管理 §2.1）。
	//
	// `fn New() : H { val s := H{...}; r> s }` 里 H 是值类型（字段全标量），
	// `r> s` 是复制语义——s 的本体在栈上（translateStructLitStack），若只把
	// 栈指针交给调用方，函数返回后栈槽被复用，调用方读到垃圾（实测
	// H{id:42} 返回后 Get() 读到 0）。与定长数组同因同修：调用方需要独立副本。
	//
	// 字面量/调用结果是新建对象（isFreshStructExpr），本体已归返回体所有，
	// 直接转移。移动类型结构体走 move 语义（语义层已标 moved），不复制。
	//
	// **带错误类型的函数（!E）不适用**：`fn.ReturnType` 是 `__tuple_...` 元组，
	// 它的打包在下方 `fn.ErrorType != ""` 分支里单独处理；这里按结构体复制
	// 会把错误索引/成功值槽打乱（实测 esc/103 的 `%tmp.4` ptr vs i16）。
	if fn.ErrorType == "" {
		// **arena 局部值结构体（区域继承函数）**：本体已在 arena 帧里，
		// 随 region.transfer 移交调用方作用域回收 —— 再 clone 出一份静态堆
		// 本体就没人释放（`fn mk(): S { val mut s := S{...}; r> s }` 实测
		// 30 万轮 32MB；`ResolveStyle0` 的 `r> st` 命中同一条，st 来自
		// `DefaultStyle()`（区域继承调用，arenaDescs））。此处跳过
		// 「值结构体返回值复制」。
		//
		// **只在区域继承函数里生效**：非继承函数退出时作用域 arena 会
		// region_release 回滚，返回 arena 本体指针就是悬垂（soar 的
		// `ResolveStyle0` 每帧返回的 Style 被回滚 → 调用方读到复用内存，
		// 整窗样式错乱）。那种场合必须照旧克隆成静态堆本体。
		arenaLocal := false
		if inheritedFn {
			if id, ok := stmt.Values[0].(*parser.Identifier); ok {
				if t.varRegion[id.Value] {
					arenaLocal = true
				} else if _, isArena := t.arenaDescs[id.Value]; isArena {
					arenaLocal = true
				}
			}
		}
		if _, isStruct := t.structFields[fn.ReturnType]; isStruct && !t.isMoveStructNIR(fn.ReturnType) &&
			(t.structDropper == nil || t.structDropper(fn.ReturnType) == "") &&
			!arenaLocal &&
			!t.isFreshStructExpr(stmt.Values[0]) && !t.isFreshEnumValueExpr(stmt.Values[0]) &&
			// 字段/下标是借用视图：adjustFieldReturnValue 已经按源所有权
			// 「搬移（置零源字段）或深拷贝」处理，这里再克隆会多一份
			// 永不释放的内层副本（struct/44 实测）。
			!t.isBorrowedElemExpr(stmt.Values[0]) {
			if dt := t.cloneTypeFor(fn.ReturnType); !descIsLazy(dt) {
				val = t.emitArenaClone(block, val, arenaDesc{Type: dt})
			}
		}
	}

	// 返回形态无法静态定位 arena 分配点（BlockExpr / 带 handler 的错误处理等）：
	// 把返回值深克隆到堆，之后即可安全回卷全部内层作用域。
	// 若不克隆而留下无法配对的 mark，后续 LIFO pop 会错误回滚调用方的活对象
	// （不只是泄漏，而是悬垂）。desc 来自语义层结构化返回类型。
	if inheritedFn && t.retArenaDepth == -2 &&
		!isFreshContainerLitExpr(stmt.Values[0]) && !t.isFreshEnumValueExpr(stmt.Values[0]) {
		if d, ok := t.inheritedReturnDesc(fn.Name); ok && !descIsLazy(d.Type) {
			d.Promote = true
			d.PromoteKind = nir.PromoteReturn
			if len(stmt.Values) > 0 && stmt.Values[0] != nil {
				d.Pos = stmt.Values[0].GetPos()
			}
			val = t.emitArenaClone(block, val, d)
			t.retArenaDepth = -1
		}
	}

	// 返回结构体字段容器：按源所有权自动搬移（源字段置零）或深拷贝
	adjusted, zeroAct := t.adjustFieldReturnValue(fn, block, stmt.Values[0], val, nil)
	val = adjusted
	if zeroAct != nil {
		t.emitFieldZero(fn, block, zeroAct)
	}

	// 如果函数有错误类型，需要将返回值包装为元组 {value, error}
	if fn.ErrorType != "" {
		// 检查是否是错误返回（ErrorTagExpr）
		if _, isErrorTag := stmt.Values[0].(*parser.ErrorTagExpr); isErrorTag {
			// 错误返回：按 ABI 返回错误索引（多返回值 + !E 时为裸 i16）
			t.emitErrorReturn(fn, block, val)
		} else {
			// 普通返回：创建 {value, 0} 元组
			tupleVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
			valueTypeName := tupleValueTypeName(fn.ReturnType)
			// value 槽类型：**默认 i64**（所有非 128 位值都打包/ptrtoint 成
			// 8 字节存），只有 128 位成功类型用 i128（占两字槽，D378）。
			valueSlotType := "i64"
			if nir.IsWideSlot(valueTypeName) {
				valueSlotType = "i128"
			}
			block.AddInst(&nir.StructNewInst{Result: tupleVR, Name: fn.ReturnType,
				Fields: make([]nir.Value, 2), FieldTypes: []string{valueSlotType, "i16"}})
			// 字符串成功值：元组持有一份独立引用（与普通返回相同的
			// retain 语义）；局部变量随后由 scope_end 释放。缺这一条时
			// 调用方拿到的是函数退出即被释放的指针（ASan use-after-free）。
			if valueTypeName == "string" && t.returnNeedsRetain(stmt.Values[0]) {
				t.emitRetain(block, val)
			}
			// 错误元组的 value 槽：按声明的成功类型打包
			// （指针 ptrtoint、f64 位模式保留、窄整数扩展、128 位原样），取回时对称还原。
			val = t.coerceReturnOrArg(block, val, stmt.Values[0], valueTypeName)
			valueField := t.packErrorTupleValue(block, val, valueTypeName)
			block.AddInst(&nir.StructSetInst{Obj: tupleVR, ObjType: "__tuple_internal", Field: "value", Val: valueField,
				FieldType: valueSlotType, FieldIndex: 0,
				FieldOffset: t.structFieldOffset(fn.ReturnType, "value")})
			// 等待错误型任务时写入的错误槽随本次返回传播（默认 0）
			var errField nir.Value = &nir.ConstInt{Val: 0}
			if t.taskErrSlot != nil {
				loadID := t.builder.NewVR()
				loadVR := &nir.VirtualRegister{ID: loadID}
				block.AddInst(&nir.LoadInst{Result: loadVR, Typ: "i16", Ptr: t.taskErrSlot})
				errField = loadVR
			} else if scopeErr := t.emitScopeEndToErr(block); scopeErr != nil {
				// 根 scope 中未消费的子任务错误沿本函数 !E 传播。
				// 这里提前收尾根 scope（setFnReturn 中再次调用是空操作）。
				errField = scopeErr
			}
			block.AddInst(&nir.StructSetInst{Obj: tupleVR, ObjType: "__tuple_internal", Field: "error", Val: errField,
				FieldType: "i16", FieldIndex: 1,
				FieldOffset: t.structFieldOffset(fn.ReturnType, "error")})
			t.setFnReturn(fn, block, &nir.ReturnInst{Val: tupleVR})
		}
		return
	}

	// 字符串别名返回：保留引用（转移所有权给调用方）
	if t.inferTypeFromExprWithContext(stmt.Values[0]) == "string" && t.returnNeedsRetain(stmt.Values[0]) {
		t.emitRetain(block, val)
	}
	// 任务入口闭包的标量结果：按位模式/符号扩展打包进 i64 结果槽。
	// 必须在通用类型转换之前——f64→i64 的 coerceNumeric 是 fptosi，
	// 会丢失位型（等待侧按 bitcast 还原）。
	if packType, ok := t.closurePackResults[fn.Name]; ok {
		val = t.packErrorTupleValue(block, val, packType)
		t.setFnReturn(fn, block, &nir.ReturnInst{Val: val})
		return
	}
	// 任务入口闭包的 **128 位结果**：闭包 ABI 仍是 long long，装不下 16 字节。
	// 直接把值写进当前任务对象的结果槽（低半 result / 高半 result_hi），
	// 返回 0。等待侧用 nsoar_task_wait_wide 按 16 字节读回（D378）。
	// 不装箱、不额外堆分配——只多一次 8 字节 store。
	if t.closureWideResults[fn.Name] {
		lo := t.emitStoreWideTaskResult(block, val)
		t.setFnReturn(fn, block, &nir.ReturnInst{Val: lo})
		return
	}
	// 返回值按函数声明的返回类型对齐位宽（如 `: int8`、`: float32`）
	if fn.ReturnType != "" {
		val = t.coerceReturnOrArg(block, val, stmt.Values[0], fn.ReturnType)
	}
	t.setFnReturn(fn, block, &nir.ReturnInst{Val: val})
}

// borrowViewNoClone 该绑定是否**无需深克隆**：
//   - marker.BorrowView：§9.1 借用视图（对象句柄，直接绑定）；
//   - marker.ValueNoClone：内联值类型的只读副本省略（可观察等价）。
func (t *Translator) borrowViewNoClone(nodeID core.NodeID) bool {
	if t.markers == nil {
		return false
	}
	m := t.markers.Get(nodeID)
	return m != nil && (m.BorrowView || m.ValueNoClone)
}

// emitStoreWideTaskResult 处理 128 位任务结果（D378）。
//
// 任务闭包的 C ABI 是 `long long (*)(void*)`：低 64 位直接作为闭包返回值
// （运行时写进 t->result，与标量结果同一条路径、零额外开销），高 64 位
// 由这里写入任务对象的 result_hi 字段。等待侧用 nsoar_task_wait_wide
// 取回低半 + 高半并拼回 i128。不装箱、不额外堆分配。
//
// 返回低 64 位（供闭包 return）。
func (t *Translator) emitStoreWideTaskResult(block *nir.BasicBlock, val nir.Value) nir.Value {
	// 低 64 位：截断
	lo := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.TruncInst{Result: lo, Val: val, To: "i64"})
	// 高 64 位：128 位逻辑右移 64 位后截断
	taskVR := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.CallInst{Result: taskVR, Func: "nsoar_rt_cur_task", Args: nil, RetType: "i8*"})
	hi := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.ShrInst{Result: hi, LHS: val, RHS: &nir.ConstInt{Val: 64}, Typ: "i128"})
	hi64 := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.TruncInst{Result: hi64, Val: hi, To: "i64"})
	block.AddInst(&nir.CallInst{Func: "nsoar_task_store_result_hi",
		Args: []nir.Value{taskVR, hi64}, RetType: "void"})
	return lo
}

// coerceReturnOrArg 返回值/实参位置的数值对齐：常量已按 128 位目标
// 强制计算时（constExprTyp），值就是目标类型，不能再按源码推断的 i64
// 做二次 sext（会生成 `sext i128 to i128` 非法 IR）。
func (t *Translator) coerceReturnOrArg(block *nir.BasicBlock, v nir.Value, expr parser.Expr, target string) nir.Value {
	src := t.inferTypeFromExprWithContext(expr)
	if forced := t.constExprTyp; forced != "" {
		if forced == target {
			src = target
		}
		t.constExprTyp = ""
	}
	return t.coerceNumeric(block, v, src, target)
}
