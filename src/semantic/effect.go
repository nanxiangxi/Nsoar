package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strings"
)

// ============================================================================
// 参数效果分析 — 判断函数参数是"只读"还是"变更/逃逸"
//
// 目的：只读参数在调用点不需要转移所有权
//   例如 collections.MapInt(arr, f) 只读取 arr，调用后 arr 仍可使用
//
// 方法：固定点迭代
//   1. 初始所有参数为 EffectReadOnly（乐观）
//   2. 扫描函数体，发现变更/逃逸用法则升级为 EffectEscape
//   3. 调用点传播 callee 的参数效果（传递闭包）
//   4. 重复直到不再变化（单调递增 → 有限步终止）
//
// 保守原则：未知函数、未知方法一律按 EffectEscape 处理（保持移动语义）
// ============================================================================

// ParamEffect 参数效果
type ParamEffect uint8

const (
	EffectReadOnly ParamEffect = iota // 只读：调用点不转移所有权
	EffectEscape                      // 变更或逃逸：调用点必须转移所有权
)

// fnEntry 函数 AST 条目（供效果分析）
type fnEntry struct {
	stmt *parser.FnStmt
	pkg  string // 所属包名（"" = 主程序）
}

// computeParamEffects 计算所有已知函数的参数效果（固定点迭代）
func (a *Analyzer) computeParamEffects() {
	if len(a.fnAsts) == 0 {
		return
	}
	a.mutParams = make(map[string][]bool, len(a.fnAsts))
	a.paramEffects = make(map[string][]ParamEffect, len(a.fnAsts))
	a.methodRecvEffect = make(map[string]ParamEffect)
	for name, entry := range a.fnAsts {
		// 方法接收者（self）不进入形参表，单独登记效果（初始只读）。
		if entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil && entry.stmt.Body != nil {
			a.methodRecvEffect[name] = EffectReadOnly
		}
		// `mut` 参数（D309）：显式可变借用。效果**永远是 ReadOnly**（调用点
		// 不转移所有权），哪怕函数体里改了它——这正是 mut 的意义。
		//
		// 方法：接收者是调用点的第 0 个实参，翻译器按「含接收者」的下标查表。
		// 这里给 flags 前置一个 false（self 不是 mut 形参），使两侧下标基准
		// 一致。此前只按 Params 登记，方法调用查到的是 self 的位置 → 越界，
		// `mut` 形参被当成普通形参传值，而被调方签名是 T*，ABI 不匹配。
		if len(entry.stmt.Params) > 0 {
			hasMut := false
			for _, p := range entry.stmt.Params {
				if p.IsMut {
					hasMut = true
					break
				}
			}
			if hasMut {
				hasRecv := entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil
				offset := 0
				if hasRecv {
					offset = 1
				}
				flags := make([]bool, offset+len(entry.stmt.Params))
				for i, p := range entry.stmt.Params {
					flags[offset+i] = p.IsMut
				}
				a.mutParams[name] = flags
			}
		}
		bodyNil := entry.stmt.Body == nil
		numParams := len(entry.stmt.Params)
		if bodyNil || numParams == 0 {
			continue
		}
		// 同 mutParams：方法为接收者前置一格，与调用点下标基准一致。
		if entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil {
			a.paramEffects[name] = make([]ParamEffect, numParams+1) // [self] + 形参，初始全只读
		} else {
			a.paramEffects[name] = make([]ParamEffect, numParams) // 初始全只读
		}
	}

	for iter := 0; iter < 64; iter++ {
		changed := false
		for name, entry := range a.fnAsts {
			effects, ok := a.paramEffects[name]
			if !ok {
				continue
			}
			// 方法为接收者前置一格（见登记处），形参效果写到 offset+i。
			off := 0
			if entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil {
				off = 1
			}
			for i, p := range entry.stmt.Params {
				ei := off + i
				if ei >= len(effects) || effects[ei] == EffectEscape {
					continue // 已是最高级
				}
				// `mut` 参数是显式可变借用（D309）：无论函数体怎么改，
				// 调用点都不转移所有权 → 不参与升级。
				if p.IsMut {
					continue
				}
				w := &effectWalker{a: a, entry: entry, param: p.Name.Value}
				w.walkBlock(entry.stmt.Body)
				if w.effect > effects[ei] {
					effects[ei] = w.effect
					changed = true
				}
			}
		}
		// 方法接收者效果：接收者作为 self 参与变更/逃逸判定，
		// 供调用点判断「在只读参数上调用该方法是否需要转移所有权」。
		for name, entry := range a.fnAsts {
			if entry.stmt.Receiver == nil || entry.stmt.Receiver.Name == nil || entry.stmt.Body == nil {
				continue
			}
			if a.methodRecvEffect[name] == EffectEscape {
				continue
			}
			w := &effectWalker{a: a, entry: entry, param: entry.stmt.Receiver.Name.Value}
			w.walkBlock(entry.stmt.Body)
			if w.effect > a.methodRecvEffect[name] {
				a.methodRecvEffect[name] = w.effect
				changed = true
			}
		}
		if !changed {
			break
		}
	}
}

// methodReceiverEffect 判断在只读变量上调用 method 是否转移该变量的所有权。
// 返回 (效果, 是否已知)；未知时调用方按保守规则处理。
func (w *effectWalker) methodReceiverEffect(recv parser.Expr, method string) (ParamEffect, bool) {
	// 具体结构体/枚举类型：按「类型.方法」查已算出的接收者效果。
	recvT := InferExprType(recv, w.a.st)
	if recvT == nil {
		if id, ok := recv.(*parser.Identifier); ok {
			recvT = paramDeclType(w.a, w.entry, id.Value)
		}
	}
	if t := recvT; t != nil && (t.Kind == core.TypeStruct || t.Kind == core.TypeEnum) && t.Name != "" {
		base := splitTypeArgsForEffect(t.Name)
		if e, ok := w.a.methodRecvEffect[methodKeyOf(t, method)]; ok {
			return e, true
		}
		if e, ok := w.a.methodRecvEffect[methodKeyForName(t.Pkg, splitTypeArgsForEffect(t.Name), method)]; ok {
			return e, true
		}
		// 泛型 impl（`impl<T> Box<T> { fn show }`）的登记键可能带类型实参
		// （`Box<T>.show`）——按「去实参的类型名 + 方法名」后缀兜底匹配。
		want := base + "." + method
		for key, e := range w.a.methodRecvEffect {
			if key == want || strings.HasSuffix(key, "."+want) {
				return e, true
			}
		}
	}
	// 泛型类型参数：约束接口中声明的方法按只读处理——接口方法在实例化后
	// 仍只借用接收者（接口规范定稿后若引入可变接收者语义，此处需重新评估）。
	if tp := genericParamTypeOf(w.entry.stmt, recv); tp != nil && tp.Constraint != nil {
		for _, key := range interfaceKeyAliases(tp.Constraint.Value) {
			methods, ok := w.a.interfaceDefs[key]
			if !ok {
				continue
			}
			for _, m := range methods {
				if m.Name != nil && m.Name.Value == method {
					return EffectReadOnly, true
				}
			}
		}
	}
	return EffectEscape, false
}

// genericParamTypeOf 返回变量声明类型对应的泛型类型参数（非泛型参数返回 nil）。
func genericParamTypeOf(fn *parser.FnStmt, recv parser.Expr) *parser.TypeParam {
	id, ok := recv.(*parser.Identifier)
	if !ok || fn == nil || len(fn.TypeParams) == 0 {
		return nil
	}
	declared := ""
	for _, p := range fn.Params {
		if p.Name != nil && p.Name.Value == id.Value && p.Type != nil {
			declared = p.Type.Value
			break
		}
	}
	if declared == "" {
		return nil
	}
	for _, tp := range fn.TypeParams {
		if tp.Name != nil && tp.Name.Value == declared {
			return tp
		}
	}
	return nil
}

// isFnParamCallee 判断被调方是否为当前函数的函数值形参（如
// `fn Map<T,U>(arr []T, f fn(T) : U)` 里的 f）。
// 函数值形参本身只读，经它传参不转移实参所有权（闭包/函数值按值接收）。
func (a *Analyzer) isFnParamCallee(name string) bool {
	if name == "" || a.currentFnStmt == nil {
		return false
	}
	// 去掉包限定前缀（包内调用可能带前缀）
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	for _, p := range a.currentFnStmt.Params {
		if p.Name != nil && p.Name.Value == name && p.Type != nil &&
			strings.HasPrefix(p.Type.Value, "fn_") {
			return true
		}
	}
	return false
}

// isReadOnlyParam 判断调用的第 index 个参数是否为只读参数
// 未知函数或索引越界 → false（保守：保持移动语义）
func (a *Analyzer) isReadOnlyParam(funcName string, index int) bool {
	if funcName == "" {
		return false
	}
	// 带类型实参的调用名（`soar.Frame<Msg>`）：登记键不带 `<...>`。
	if i := strings.IndexByte(funcName, '<'); i > 0 {
		funcName = funcName[:i]
	}
	// extern fn 的形参所有权契约：**默认借用（只读），`take` 才消耗**
	// （文档 20_extern.md §11.2）。extern 声明没有函数体、不进 paramEffects
	// 表，所以在这里按声明直接判定——否则 `extern fn fgetc(f FILE)` 的实参
	// 会被当成「移动」，同一句柄无法连续传给两次 C 调用。
	if eff, ok := a.externParamEffect(funcName, index); ok {
		return eff
	}
	effects, ok := a.paramEffects[funcName]
	if !ok {
		// 导入别名落空时的反向归一：`paramEffects` 的键是**可见名**（`impt ccss
		// "soar/css"` → `ccss.CssMatchSel`），而 NIR 翻译器在调用点用**规范包名**
		// （`css.CssMatchSel`）查 → 落空 → 只读形参被当成拥有型（S8-A 报
		// L4/L2/L3，真实悬垂风险方向）。
		//
		// 只在原键查不到时做（正常包名直接命中，不受影响）。
		if i := strings.IndexByte(funcName, '.'); i > 0 {
			prefix := funcName[:i]
			for alias, canon := range a.pkgAliasCanon {
				if canon != prefix {
					continue
				}
				if effs, has := a.paramEffects[alias+funcName[i:]]; has {
					effects, ok = effs, true
					break
				}
			}
		}
	}
	if !ok && a.currentPkg != "" {
		// 包内以未限定名调用同包函数（`NextId(xs)`）：效果表以限定名
		// （`store.NextId`）登记，这里补一次前限定名查找，否则同包调用会被
		// 保守当成移动，把只读参数误报成所有权转移。
		effects, ok = a.paramEffects[a.currentPkg+"."+funcName]
	}
	if !ok && a.currentPkg != "" && strings.HasPrefix(funcName, a.currentPkg+".") {
		// 反向归一：`nsoar std` 把包源当主程序编译时，AST 函数名被改写为
		// `collections.ContainsInt`，而**根包**的效果表按源码裸名
		// （`ContainsInt` / `Type.method`）登记 → 去包前缀再查。漏掉会让
		// std 的所有数组/Map 形参被保守判成拥有型，被调方又不释放
		// （nsoar std 实测 L4；用户调用这些函数时实参所有权被交出去而无人
		// 释放 = 真实泄漏）。
		effects, ok = a.paramEffects[strings.TrimPrefix(funcName, a.currentPkg+".")]
	}
	if !ok && a.currentPkg != "" && a.currentFile != "" && !strings.Contains(funcName, ".") {
		// 本文件私有函数（小写名）按 `pkg._f<hash>_name` 登记，同 mutParamFlags。
		effects, ok = a.paramEffects[core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, funcName)]
	}
	if !ok {
		if bySuffix, found := lookupQualified(a.paramEffects, funcName); found {
			effects, ok = bySuffix, true
		}
	}
	if !ok || index >= len(effects) {
		return false
	}
	return effects[index] == EffectReadOnly
}

// IsReadOnlyParam 导出的只读参数判定（翻译器在传参克隆决策时使用；
// funcName 需为限定名，与效果分析的注册键一致，如 "sort.Strings"）
func (a *Analyzer) IsReadOnlyParam(funcName string, index int) bool {
	return a.isReadOnlyParam(funcName, index)
}

// IsMutParam 判断第 index 个形参是否声明为 `mut` 可变借用（D309）。
// 与只读参数的区别：mut 参数**允许被修改**，但仍然不转移所有权。
//
// 下标基准与调用点一致：方法的 flags 已为接收者前置一个 false，
// 因此 `self` 占 0、显式形参从 1 开始，与翻译器的实参下标相同。
func (a *Analyzer) IsMutParam(funcName string, index int) bool {
	// extern 的 out 出参（文档 20_extern.md §15）：C 往实参变量的槽里写值，
	// 与 mut 可变借用同形（要求可写左值、调用后看到修改、所有权仍在调用方）。
	if a.externOutParam(funcName, index) {
		return true
	}
	flags, ok := a.mutParamFlags(funcName)
	if !ok || index < 0 || index >= len(flags) {
		return false
	}
	return flags[index]
}

// mutParamFlags 按限定名查 mut 形参标记表（含包前缀/后缀兜底）。
func (a *Analyzer) mutParamFlags(funcName string) ([]bool, bool) {
	// 调用点给的 effectName 可能是带类型实参的形态（`soar.Frame<Msg>`）——
	// 登记键是 `Frame` / `soar.Frame`。不剥 `<...>` 就落空（IsMutParam 返 false）。
	if i := strings.IndexByte(funcName, '<'); i > 0 {
		funcName = funcName[:i]
	}
	if flags, ok := a.mutParams[funcName]; ok {
		return flags, true
	}
	if a.currentPkg != "" {
		if flags, ok := a.mutParams[a.currentPkg+"."+funcName]; ok {
			return flags, true
		}
		if strings.HasPrefix(funcName, a.currentPkg+".") {
			if flags, ok := a.mutParams[strings.TrimPrefix(funcName, a.currentPkg+".")]; ok {
				return flags, true
			}
		}
		// **本文件私有函数**（小写开头的包级函数，05_naming.md §4）：登记键是
		// 带文件哈希的内部唯一名 `pkg._f<hash>_name`（packageload 的
		// registerPackageFileDecls 用它登记 fnAsts → 效果表也用这个键）。
		// 调用点在**同一文件内**写的是裸短名 `name`，上面三种查法全部落空 →
		// `mut` 形参被当成普通形参，实参被判为「转移所有权」。
		//
		// 后果实测：`sort.nsr` 的 `sortInts` 在循环里调本文件私有的
		// `partition3(arr, ...)`，`arr` 每轮被 move 一次 → 语义层报
		// 「不能在循环内转移循环外声明的变量 'arr'」，整个 sort 标准库
		// 无法编译。同一份代码放在 package main 里却正常（那时裸名就是
		// fnAsts 的键），这也是这个缺陷长期没被发现的原因。
		if a.currentFile != "" && !strings.Contains(funcName, ".") {
			if flags, ok := a.mutParams[core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, funcName)]; ok {
				return flags, true
			}
		}
	}
	if flags, ok := lookupQualified(a.mutParams, funcName); ok {
		return flags, true
	}
	// 导入别名反向归一（与 isReadOnlyParam 同因）：`mutParams` 的键用**可见名**
	// （`impt cl "sottest/lib"` → `cl.Fill`），而 NIR 调用点传规范包名
	// （`lib.Fill`）→ 落空 → `mut` 形参被当普通形参（按值传）→ 被调方签名
	// 多一个 `__cell` 伴生参数 → ABI 不匹配 → 段错误（实测 mut []string 形参
	// 被跨包 wrapper 间接调用时崩溃）。
	if i := strings.IndexByte(funcName, '.'); i > 0 {
		prefix := funcName[:i]
		for alias, canon := range a.pkgAliasCanon {
			if canon != prefix {
				continue
			}
			if f, ok := a.mutParams[alias+funcName[i:]]; ok {
				return f, true
			}
		}
	}
	return nil, false
}

// lookupQualified 按「包/类型限定名」后缀查表。
//
// 只匹配 `<任意前缀>.<登记名>` 这一种形态（登记名本身必须含 '.'，
// 即它是方法或包限定函数）。裸名（`Compare`）不参与后缀匹配——
// 否则 `strlib.Compare` 会被误配到同名的 mut 参数表项，把普通参数
// 当成 `mut` 按引用传递，生成非法 IR（`call @f(* %a)`）。
func lookupQualified[T any](table map[string]T, name string) (T, bool) {
	var zero T
	if name == "" {
		return zero, false
	}
	best := ""
	var found T
	has := false
	for key, v := range table {
		if !strings.Contains(key, ".") {
			continue // 裸名不参与
		}
		if name == key || strings.HasSuffix(name, "."+key) {
			if len(key) > len(best) {
				best = key
				found = v
				has = true
			}
		}
	}
	if !has {
		return zero, false
	}
	return found, true
}

// effectWalker 遍历一个函数体，判定某个形参的效果（只读 / 逃逸）。
//
// 单调升级：ReadOnly → Escape。一旦判定为逃逸就立刻停止遍历
// （调用点必须按移动处理，多走没有意义）。
type effectWalker struct {
	a      *Analyzer
	entry  *fnEntry
	param  string
	effect ParamEffect // 单调升级：ReadOnly → Escape
	// localTypes 记录函数体内局部变量 → 类型名（D381）。
	// 效果分析早于第二遍语义分析，符号表里还没有函数体局部变量；
	// `val w := Walker { ... }` 之后 `w.method(arg)` 的接收者类型解析不到 →
	// 方法调用退化成「未知函数，参数保守逃逸」→ 只读参数被误判为移动。
	// 这里按 `val x := 结构体字面量` / `val x T = ...` 收集类型，供
	// resolveMethodName 兜底。
	localTypes map[string]string
}

// paramIsValueStruct 判断被追踪的形参是否是**值类型结构体**。
//
// 值类型结构体（字段全为标量，或仅含 string 这类 ARC 值）的赋值/传参/入
// 容器都是**复制**（05_内存管理 §2.1），不转移所有权。因此效果分析里
// 「参数整体存入结构体/数组/Map」对值类型结构体**不构成逃逸**——
// 否则 `fn f(t Target) { val p := P { t: t } }` 会被判成 Escape，调用点
// 于是 move 掉实参（实测 module/filter.nsr 的 FileMatchesTarget 循环里
// target 被误报「不能在循环内转移所有权」）。
//
// 类型查 entry.stmt.Params 的声明（形参类型在效果分析时已注册；局部变量
// 类型可能还没进符号表，查不到就保守按移动类型处理）。
func (w *effectWalker) paramIsValueStruct() bool {
	if w.entry == nil || w.entry.stmt == nil {
		return false
	}
	for _, p := range w.entry.stmt.Params {
		if p.Name == nil || p.Name.Value != w.param || p.Type == nil {
			continue
		}
		// 这里只做「是不是值结构体」的**查询**，不是类型检查点：不能用带诊断的
		// resolveTypeNameAt —— computeParamEffects 在主程序窗口（inStdlib=false）
		// 会再次遍历**所有包**（含 std）的 fnAsts，于是标准库里的 `ptr` 形参
		// 会被误报「裸指针类型…用户代码不可使用」（实测在 std 里加一个
		// `fn f(p ptr)` 就炸，虽然 std 是特权源）。用无语义的 ResolveTypeName。
		t := ResolveTypeName(p.Type.Value, w.a.st)
		if t == nil {
			return false
		}
		if t.Kind != core.TypeStruct {
			return false
		}
		// 带用户析构的结构体是移动类型（isMoveType 已修）。效果分析早于
		// impl 收集完成时析构表可能还是空的，再按 AST 登记名兜底探测
		// `Type.drop`（否则带析构的 string 字段结构体被误判为值类型）。
		if w.a.structDropper(descKeyOf(t)) != "" {
			return false
		}
		for key := range w.a.fnAsts {
			if key == t.Name+".drop" || strings.HasSuffix(key, "."+t.Name+".drop") {
				return false
			}
		}
		return !core.IsRegionOwner(t, nil)
	}
	return false
}

func (w *effectWalker) escape() {
	w.effect = EffectEscape
}

// splitTypeArgsForEffect 从类型名取基名（去 `<...>` 实参与最后一段点号包前缀），
// 与 fnAsts 里「短类型名.方法」登记口径一致（D381）。
func splitTypeArgsForEffect(tn string) string {
	tn = strings.TrimSpace(tn)
	if i := strings.IndexByte(tn, '<'); i >= 0 {
		tn = tn[:i]
	}
	if i := strings.LastIndexByte(tn, '.'); i >= 0 {
		tn = tn[i+1:]
	}
	return tn
}

// recordLocalTypes 记录 `val x := T { ... }` / `val x T = ...` 的局部变量类型（D381）。
func (w *effectWalker) recordLocalTypes(x *parser.ValStmt) {
	if w.localTypes == nil {
		w.localTypes = make(map[string]string)
	}
	for i, name := range x.Names {
		if name == nil || name.Value == "_" {
			continue
		}
		// 显式类型标注优先
		if i < len(x.Types) && x.Types[i] != nil && x.Types[i].Value != "" {
			w.localTypes[name.Value] = x.Types[i].Value
			continue
		}
		// 从初始化表达式推断（结构体字面量的类型名）
		if i < len(x.Values) && x.Values[i] != nil {
			if sl, ok := x.Values[i].(*parser.StructLit); ok && sl.Name != nil {
				w.localTypes[name.Value] = sl.Name.Value
			}
		}
	}
}

// isIdent 判断表达式是否为指定参数本身
func isIdent(e parser.Expr, name string) bool {
	id, ok := e.(*parser.Identifier)
	return ok && id.Value == name
}

// isReadOnlyMethod 内置只读方法白名单
func isReadOnlyMethod(m string) bool {
	switch m {
	case "len", "get", "has", "keys", "values", "contains":
		return true
	}
	return false
}

// isMutatingBuiltinMethod 内建容器的**变更方法**：接收者被改动（push 可能
// 扩容、set 覆盖槽位），语言层按「实参所有权转移」建模（08_array §8），
// 效果分析必须升级为逃逸；其余未知方法按借用处理（方法接收者恒为借用）。
func isMutatingBuiltinMethod(m string) bool {
	switch m {
	case "push", "pop", "remove", "clear", "set", "del", "append", "reserve":
		return true
	}
	return false
}

// callFuncName 提取调用的函数名（"foo" 或 "pkg.fn" 或 "recv.method"）
func callFuncName(fn parser.Expr) string {
	switch x := fn.(type) {
	case *parser.Identifier:
		return x.Value
	case *parser.InfixExpr:
		if x.Operator == "." {
			l, lok := x.Left.(*parser.Identifier)
			r, rok := x.Right.(*parser.Identifier)
			if lok && rok {
				return l.Value + "." + r.Value
			}
		}
	}
	return ""
}

// resolveCallee 解析被调用函数的限定名（支持包内短名调用）
func (w *effectWalker) resolveCallee(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	// 泛型调用名（`total<M>` / `pkg.F<T>`）按**定义名**查表：paramEffects
	// 以声明处的裸名/限定名登记，带类型实参的名字查不到 → 只读形参被保守
	// 判成逃逸（调用点 move 掉实参，语义层还会报「循环内转移」）。
	if base, _, has := splitGenericTypeName(name); has {
		name = base
	}
	if _, ok := w.a.fnAsts[name]; ok {
		return name, true
	}
	if w.entry.pkg != "" {
		qualified := w.entry.pkg + "." + name
		if _, ok := w.a.fnAsts[qualified]; ok {
			return qualified, true
		}
	}
	return "", false
}

// lookupParamEffect 查询已知函数的参数效果；未知 → Escape（保守）
func (w *effectWalker) lookupParamEffect(funcName string, index int) ParamEffect {
	effects, ok := w.a.paramEffects[funcName]
	if !ok || index >= len(effects) {
		return EffectEscape
	}
	return effects[index]
}

// resolveMethodName 把方法调用还原成符号表里的登记名（「类型.方法」）。
//
// 为什么不能直接用 callFuncName：它对 `obj.method()` 返回的是
// 「接收者**表达式名** + 方法名」（变量名，甚至 `self`），而方法在
// fnAsts / paramEffects 里按「类型.方法」登记。用错名字查不到效果，
// 保守规则会把只读形参当成移动。
//
// 接收者类型的来源按顺序尝试：
//  1. 推断——常规情况（变量、字段链、调用结果）；
//  2. 当前函数声明的接收者类型——效果分析阶段函数体还没分析，
//     `self` 尚未进符号表，推断取不到；但函数声明里就写着类型。
func (w *effectWalker) resolveMethodName(fnExpr parser.Expr) (string, bool) {
	infix, ok := fnExpr.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok {
		return "", false
	}
	// 1) 按推断类型
	recvT := InferExprType(infix.Left, w.a.st)
	if recvT == nil {
		if id, ok := infix.Left.(*parser.Identifier); ok {
			recvT = paramDeclType(w.a, w.entry, id.Value)
		}
	}
	if recvT != nil &&
		(recvT.Kind == core.TypeStruct || recvT.Kind == core.TypeEnum) && recvT.Name != "" {
		base := splitTypeArgsForEffect(recvT.Name)
		if _, ok := w.a.fnAsts[base+"."+right.Value]; ok {
			return base + "." + right.Value, true
		}
		return recvT.Name + "." + right.Value, true
	}
	// 1b) 局部变量接收者（D381）：效果分析早于第二遍语义分析，InferExprType
	// 拿不到函数体局部变量类型；用 recordLocalTypes 收集的类型兜底。
	if id, ok := infix.Left.(*parser.Identifier); ok && w.localTypes != nil {
		if tn, ok := w.localTypes[id.Value]; ok {
			if b := splitTypeArgsForEffect(tn); b != "" {
				return b + "." + right.Value, true
			}
		}
	}
	// 2) 接收者是当前函数的 self：用声明的接收者类型
	if id, ok := infix.Left.(*parser.Identifier); ok &&
		w.entry != nil && w.entry.stmt != nil && w.entry.stmt.Receiver != nil &&
		w.entry.stmt.Receiver.Name != nil && id.Value == w.entry.stmt.Receiver.Name.Value {
		if tn := w.entry.stmt.Receiver.TypeName; tn != nil && tn.Value != "" && tn.Value != "self" {
			return tn.Value + "." + right.Value, true
		}
		// impl 块里的接收者类型在收集阶段仍是源码写的 `self`
		// （补全要到第二遍 analyzeImpl 才做，效果分析早于它）。
		//
		// 反推方式：本方法的登记名就是「类型.方法」（收集阶段把方法名
		// 改写成了全名，见 collectStmt）。所以登记名去掉最后一段就是类型。
		if gid := w.entry.stmt.Name; gid != nil {
			full := gid.Value
			if i := strings.LastIndex(full, "."); i > 0 {
				owner := full[:i]
				// 排除包前缀：`pkg.Type.method` → `Type`
				if j := strings.LastIndex(owner, "."); j >= 0 {
					owner = owner[j+1:]
				}
				if owner != "" && owner != "self" {
					return owner + "." + right.Value, true
				}
			}
		}
	}
	return "", false
}

// --- 语句遍历 ---

func (w *effectWalker) walkBlock(b *parser.BlockStmt) {
	if b == nil {
		return
	}
	for _, s := range b.Stmts {
		w.walkStmt(s)
		if w.effect == EffectEscape {
			return
		}
	}
}

func (w *effectWalker) walkStmt(s parser.Stmt) {
	if w.effect == EffectEscape || s == nil {
		return
	}
	switch x := s.(type) {
	case *parser.ValStmt:
		// 收集局部变量类型（D381）：`val w := Walker { ... }` / `val w T = ...`
		w.recordLocalTypes(x)
		for _, v := range x.Values {
			if v == nil {
				continue
			}
			if isIdent(v, w.param) {
				w.escape() // 整体别名：val y := arr
				return
			}
			w.walkExpr(v)
			if w.effect == EffectEscape {
				return
			}
		}
	case *parser.ReturnStmt:
		for _, v := range x.Values {
			if isIdent(v, w.param) {
				// 返回**值类型**形参（标量 / string ARC / 纯值结构体）是复制
				// 或 retain，所有权仍归调用方，不构成逃逸。把它误判为逃逸会让
				// 调用方把实参 move 掉、不再释放源本体，而被调方按值复制后
				// 也不释放 → 每次调用泄漏一份本体（`fn ident(p P):P { r> p }`）。
				if t := paramDeclType(w.a, w.entry, w.param); t != nil && !w.a.isMoveType(t) {
					continue
				}
				w.escape() // 整体返回（移动类型）：r> arr
				return
			}
			w.walkExpr(v)
			if w.effect == EffectEscape {
				return
			}
		}
	case *parser.ExprStmt:
		w.walkExpr(x.Expr)
	case *parser.DeferStmt:
		// defer 参数在语句处求值：逃逸/只读效果与普通调用一致
		w.walkExpr(x.Expr)
	case *parser.IfStmt:
		w.walkExpr(x.Condition)
		w.walkBlock(x.Consequence)
		if x.Alternative != nil {
			w.walkStmt(x.Alternative)
		}
	case *parser.ForStmt:
		if x.Init != nil {
			w.walkStmt(x.Init)
		}
		w.walkExpr(x.Condition)
		if x.IterExpr != nil {
			w.walkExpr(x.IterExpr) // for-in 遍历是只读的
		}
		if x.Update != nil {
			w.walkStmt(x.Update)
		}
		w.walkBlock(x.Body)
	case *parser.SwitchStmt:
		w.walkExpr(x.Subject)
		for _, c := range x.Cases {
			for _, v := range c.Values {
				w.walkExpr(v)
			}
			w.walkBlock(c.Body)
		}
		w.walkBlock(x.Default)
	case *parser.SelectStmt:
		for _, arm := range x.Arms {
			w.walkExpr(arm.Chan)
			w.walkBlock(arm.Body)
		}
		w.walkBlock(x.Default)
	case *parser.MatchStmt:
		// match 绑定变量绑定的是 subject 的**真实载荷**（不是副本）。绑定本身
		// 只是「只读局部变量」（16_enum.md §2.2），不消费 subject；但若绑定
		// 变量在分支体内被**移出**（返回 / 整体别名 / 存入容器），subject 的
		// 该载荷就被转走了 —— 此时参数必须判为 Escape，否则调用点不转移所有权，
		// 同一变量能再被移出一次同一份内存 → 双重释放（D379）。
		// 只读使用（如 `fmt.ToString(x)`、`n.describe()`）不触发。
		if exprRefs(x.Subject, w.param) && matchBindingEscapes(x, x.Subject, w) {
			w.escape()
			return
		}
		w.walkExpr(x.Subject)
		for _, c := range x.Cases {
			w.walkExpr(c.Pattern)
			w.walkBlock(c.Body)
		}
		w.walkBlock(x.Wildcard)
	case *parser.BlockStmt:
		w.walkBlock(x)
	case *parser.UnsafeStmt:
		// unsafe 是词法块（不是新的所有权域）：块内语句对逃逸/只读效果
		// 的影响与普通块完全相同，必须继续遍历。
		w.walkBlock(x.Body)
	case *parser.BreakStmt, *parser.ContinueStmt:
		// 无表达式
	}
}

// --- 表达式遍历 ---

func (w *effectWalker) walkExpr(e parser.Expr) {
	if w.effect == EffectEscape || e == nil {
		return
	}
	switch x := e.(type) {
	case *parser.Identifier:
		// 纯引用不升级（逃逸由所在位置的父节点判定）
	case *parser.InfixExpr:
		w.walkExpr(x.Left)
		w.walkExpr(x.Right)
	case *parser.PrefixExpr:
		w.walkExpr(x.Right)
	case *parser.CallExpr:
		w.walkCall(x)
	case *parser.IndexExpr:
		w.walkExpr(x.Left)
		w.walkExpr(x.Index)
	case *parser.SliceExpr:
		w.walkExpr(x.Left)
		w.walkExpr(x.Low)
		w.walkExpr(x.High)
	case *parser.ArrayLit:
		for _, el := range x.Elems {
			if isIdent(el, w.param) {
				if !w.paramIsValueStruct() {
					w.escape() // 参数整体存入新数组（值类型结构体是复制）
					return
				}
			}
			w.walkExpr(el)
		}
	case *parser.MapLit:
		for _, k := range x.Keys {
			if isIdent(k, w.param) {
				if !w.paramIsValueStruct() {
					w.escape()
					return
				}
			}
			w.walkExpr(k)
		}
		for _, v := range x.Vals {
			if isIdent(v, w.param) {
				if !w.paramIsValueStruct() {
					w.escape() // 参数整体存入 Map（值类型结构体是复制）
					return
				}
			}
			w.walkExpr(v)
		}
	case *parser.StructLit:
		for _, v := range x.Fields {
			if isIdent(v, w.param) {
				if !w.paramIsValueStruct() {
					w.escape() // 参数整体存入结构体（值类型结构体是复制）
					return
				}
			}
			w.walkExpr(v)
		}
	case *parser.YieldExpr:
		w.walkExpr(x.Value)
	case *parser.AssignExpr:
		w.walkAssign(x)
	case *parser.ClosureExpr:
		if exprRefsBlock(x.Body, w.param) {
			w.escape() // 被闭包捕获 → 可能逃逸
		}
	case *parser.IfStmt: // if 表达式
		w.walkExpr(x.Condition)
		w.walkBlock(x.Consequence)
		if x.Alternative != nil {
			w.walkStmt(x.Alternative)
		}
	case *parser.MatchStmt: // match 表达式
		w.walkExpr(x.Subject)
		for _, c := range x.Cases {
			w.walkExpr(c.Pattern)
			w.walkBlock(c.Body)
		}
		w.walkBlock(x.Wildcard)
	case *parser.BlockExpr:
		w.walkBlock(x.Block)
	case *parser.ErrorHandlerExpr:
		w.walkExpr(x.Expr)
		w.walkExpr(x.Handler)
	}
}

// walkAssign 赋值：左侧被写入 → 逃逸；右侧整体别名 → 逃逸
func (w *effectWalker) walkAssign(x *parser.AssignExpr) {
	// 写操作触及参数（arr[i] = v, obj.field = v, arr = ...）→ 变更/逃逸
	if exprRefs(x.Left, w.param) {
		w.escape()
		return
	}
	if isIdent(x.Right, w.param) {
		w.escape() // 整体别名：y = arr
		return
	}
	w.walkExpr(x.Right)
}

// walkCall 函数/方法调用
func (w *effectWalker) walkCall(x *parser.CallExpr) {
	name := callFuncName(x.Func)

	// `.clone()` / `.move()` / `.share()`：显式所有权操作。
	//
	// clone 的语义是「深拷贝出一份新所有权」——接收者只是被读取，
	// 不会被转移，结果是一块全新的内存。效果分析必须在这里就切断传播：
	// 否则 `r> fallback.clone()` 会被当成「形参整体返回」判为逃逸，
	// 调用点于是把实参当成已移动（实测：`a.elemOr(x)` 之后 x 不可再用，
	// 而 elemOr 只该读出兜底值）。
	// move / share 相反：它们**消费**接收者，属于逃逸。
	if infix, ok := x.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(x.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			switch right.Value {
			case "clone":
				w.walkExpr(infix.Left)
				return
			case "move", "share":
				// 消费接收者 → 逃逸。**接收者可以是形参的字段/元素**
				// （`c.name.move()` / `arr[i].move()`）：字段级部分移动同样
				// 把所有权从形参里抽走，调用方的实参已不再完整。
				// 之前只判 `isIdent(infix.Left, w.param)`（裸标识符）→
				// `c.name.move()` 落进 `walkExpr(infix.Left)` 只当「读」，
				// 形参被判只读 → 调用点照常 drop 实参，同时被调方也释放了
				// 被 move 走的字段 → **双重释放**（实测循环里 SEGV）。
				if exprRefs(infix.Left, w.param) {
					w.escape()
					return
				}
				w.walkExpr(infix.Left)
				return
			}
		}
	}

	// 已知函数（本地或包函数）：按参数位置传播效果
	if qualified, ok := w.resolveCallee(name); ok {
		for i, arg := range x.Args {
			if isIdent(arg, w.param) {
				if w.lookupParamEffect(qualified, i) == EffectEscape {
					// 值类型结构体实参是复制（05_内存管理 §2.1）：
					// 被调方拿到的副本 escape，源变量所有权不变。
					if !w.paramIsValueStruct() {
						w.escape()
						return
					}
				}
			} else {
				w.walkExpr(arg)
				if w.effect == EffectEscape {
					return
				}
			}
		}
		return
	}

	// 方法调用：`callFuncName` 拼出来的是「接收者表达式名.方法名」
	// （如 `self.equalsArray`、`m.eq`），而形参效果表按「类型.方法」登记
	// （`DataType.equalsArray`）。不改这里就查不到效果 → 一律按逃逸处理，
	// 于是**只读形参也被当成移动**（实测：`self.equalsArray(other)` 之后
	// 再用 other 报「所有权已转移」）。
	// 按接收者的推断类型还原登记名后重试。
	if methodName, ok := w.resolveMethodName(x.Func); ok {
		if entry, known := w.a.fnAsts[methodName]; known {
			// 方法的形参效果表按「[self]+形参」登记（self 在下标 0），
			// 而调用实参 x.Args 不含 self → 实参下标 i 对应表下标 i+off。
			// 漏掉 offset 会查错参数：`self.effectOfParam(pn, body)` 的
			// body(arg#1) 会去查 pn(param#1) 的效果 → 只读形参被误判逃逸
			// （D381 实测：递归遍历里 body 被当移动、误释放借用视图）。
			off := 0
			if entry != nil && entry.stmt != nil && entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil {
				off = 1
			}
			for i, arg := range x.Args {
				if isIdent(arg, w.param) {
					if w.lookupParamEffect(methodName, i+off) == EffectEscape {
						w.escape()
						return
					}
				} else {
					w.walkExpr(arg)
					if w.effect == EffectEscape {
						return
					}
				}
			}
			return
		}
	}

	// 方法调用或未知函数
	if infix, ok := x.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if exprRefs(infix.Left, w.param) {
			method := ""
			if r, ok := infix.Right.(*parser.Identifier); ok {
				method = r.Value
			}
			if isIdent(infix.Left, w.param) {
				// 参数作为方法接收者：已声明方法按接收者效果判定（只读方法
				// 不转移所有权）。**未知方法不升级为逃逸**：翻译层的方法
				// 接收者恒为借用（self 从不按拥有型传递），把「未知方法」
				// 当成移动会让调用方 move 掉实参、被调方却只读不释放 →
				// 实参本体无人释放（实测泛型 impl 方法 `b.show()` 的形参）。
				// 借用安全（self 被存进长寿命宿主）由借用检查负责，不靠这里。
				if e, known := w.methodReceiverEffect(infix.Left, method); known {
					if e == EffectEscape {
						w.escape()
						return
					}
				} else if isMutatingBuiltinMethod(method) {
					w.escape()
					return
				}
			} else {
				// 复合接收者（如 sub().method()）：递归检查
				w.walkExpr(infix.Left)
				if w.effect == EffectEscape {
					return
				}
			}
		} else {
			w.walkExpr(infix.Left)
			if w.effect == EffectEscape {
				return
			}
		}
	}

	// 参数整体作为未知函数的参数 → 保守逃逸
	// 值类型结构体例外：传参是复制（05_内存管理 §2.1），不转移所有权。
	for _, arg := range x.Args {
		if isIdent(arg, w.param) {
			if !w.paramIsValueStruct() {
				w.escape()
				return
			}
		}
		w.walkExpr(arg)
		if w.effect == EffectEscape {
			return
		}
	}
}

// --- 引用检查（保守：任意深度出现即认为引用） ---

// exprRefs 检查表达式是否引用指定名称
func exprRefs(e parser.Expr, name string) bool {
	if e == nil {
		return false
	}
	switch x := e.(type) {
	case *parser.Identifier:
		return x.Value == name
	case *parser.InfixExpr:
		return exprRefs(x.Left, name) || exprRefs(x.Right, name)
	case *parser.PrefixExpr:
		return exprRefs(x.Right, name)
	case *parser.CallExpr:
		if exprRefs(x.Func, name) {
			return true
		}
		for _, a := range x.Args {
			if exprRefs(a, name) {
				return true
			}
		}
		return false
	case *parser.IndexExpr:
		return exprRefs(x.Left, name) || exprRefs(x.Index, name)
	case *parser.SliceExpr:
		return exprRefs(x.Left, name) || exprRefs(x.Low, name) || exprRefs(x.High, name)
	case *parser.ArrayLit:
		for _, el := range x.Elems {
			if exprRefs(el, name) {
				return true
			}
		}
		return false
	case *parser.MapLit:
		for _, k := range x.Keys {
			if exprRefs(k, name) {
				return true
			}
		}
		for _, v := range x.Vals {
			if exprRefs(v, name) {
				return true
			}
		}
		return false
	case *parser.StructLit:
		for _, v := range x.Fields {
			if exprRefs(v, name) {
				return true
			}
		}
		return false
	case *parser.YieldExpr:
		return exprRefs(x.Value, name)
	case *parser.AssignExpr:
		return exprRefs(x.Left, name) || exprRefs(x.Right, name)
	case *parser.ClosureExpr:
		return exprRefsBlock(x.Body, name)
	case *parser.IfStmt:
		return exprRefs(x.Condition, name) || exprRefsBlock(x.Consequence, name)
	case *parser.MatchStmt:
		if exprRefs(x.Subject, name) {
			return true
		}
		for _, c := range x.Cases {
			if exprRefs(c.Pattern, name) || exprRefsBlock(c.Body, name) {
				return true
			}
		}
		return exprRefsBlock(x.Wildcard, name)
	case *parser.BlockExpr:
		return exprRefsBlock(x.Block, name)
	case *parser.ErrorHandlerExpr:
		return exprRefs(x.Expr, name) || exprRefs(x.Handler, name)
	}
	return false
}

// exprRefsBlock 检查语句块是否引用指定名称
func exprRefsBlock(b *parser.BlockStmt, name string) bool {
	if b == nil {
		return false
	}
	for _, s := range b.Stmts {
		if stmtRefs(s, name) {
			return true
		}
	}
	return false
}

// stmtRefs 检查语句是否引用指定名称
func stmtRefs(s parser.Stmt, name string) bool {
	if s == nil {
		return false
	}
	switch x := s.(type) {
	case *parser.ValStmt:
		for _, v := range x.Values {
			if exprRefs(v, name) {
				return true
			}
		}
	case *parser.ReturnStmt:
		for _, v := range x.Values {
			if exprRefs(v, name) {
				return true
			}
		}
	case *parser.ExprStmt:
		return exprRefs(x.Expr, name)
	case *parser.IfStmt:
		return exprRefs(x.Condition, name) || exprRefsBlock(x.Consequence, name) || stmtRefs(x.Alternative, name)
	case *parser.ForStmt:
		return exprRefs(x.Condition, name) || exprRefs(x.IterExpr, name) || exprRefsBlock(x.Body, name)
	case *parser.SwitchStmt:
		if exprRefs(x.Subject, name) {
			return true
		}
		for _, c := range x.Cases {
			for _, v := range c.Values {
				if exprRefs(v, name) {
					return true
				}
			}
			if exprRefsBlock(c.Body, name) {
				return true
			}
		}
		return exprRefsBlock(x.Default, name)
	case *parser.SelectStmt:
		for _, arm := range x.Arms {
			if exprRefs(arm.Chan, name) || exprRefsBlock(arm.Body, name) {
				return true
			}
		}
		return exprRefsBlock(x.Default, name)
	case *parser.MatchStmt:
		if exprRefs(x.Subject, name) {
			return true
		}
		for _, c := range x.Cases {
			if exprRefs(c.Pattern, name) || exprRefsBlock(c.Body, name) {
				return true
			}
		}
		return exprRefsBlock(x.Wildcard, name)
	case *parser.BlockStmt:
		return exprRefsBlock(x, name)
	case *parser.UnsafeStmt:
		return exprRefsBlock(x.Body, name)
	}
	return false
}

// matchBindingEscapes 该 match 的某个绑定载荷变量是否被**移出**。
//
// 绑定变量默认是只读局部变量；只有「返回 / 整体别名到新变量 / 存入容器 /
// 传给会修改参数的函数」才算移出（此时 subject 的载荷被转走）。
// 实现：用子遍历把绑定变量当作被追踪的 param 跑一遍分支体，
// 若判为 Escape 即说明它逃逸了。
func matchBindingEscapes(m *parser.MatchStmt, subject parser.Expr, outer *effectWalker) bool {
	// 解析 subject 的枚举类型，用于取各变体的载荷字段类型。
	// effect 分析早于语义分析，符号表里可能还没有局部变量；对「subject 就是
	// 当前参数本身」的常见情形，直接从函数签名的形参类型解析（可靠）。
	subjType := InferExprType(subject, outer.a.st)
	if subjType == nil || subjType.Kind != core.TypeEnum {
		subjType = paramDeclType(outer.a, outer.entry, outer.param)
	}
	for _, c := range m.Cases {
		// 只有「移动类型」的载荷被移出才会真正转移所有权；标量载荷
		// （i64/bool 等）是复制语义，`out = x` 不消费 subject。
		if !matchPayloadHasMoveType(c, subjType) {
			continue
		}
		for _, b := range c.Bindings {
			if b == nil || b.Value == "_" {
				continue
			}
			// 只有**返回**（`r>` / `y>`）才算真正把载荷移出：
			// 返回值所有权交给调用方，而 subject 仍持有同一块 → 双持。
			// 赋给局部变量（`out = left`）是借用视图的深拷贝（翻译器
			// isMatchBindingViewExpr 负责），不消费 subject。
			if bindingReturned(c.Body, b.Value) {
				return true
			}
		}
	}
	return false
}
func bindingReturned(body *parser.BlockStmt, name string) bool {
	found := false
	var walk func(parser.Stmt)
	walk = func(s parser.Stmt) {
		if s == nil || found {
			return
		}
		switch x := s.(type) {
		case *parser.ReturnStmt:
			for _, v := range x.Values {
				if isNameRoot(v, name) {
					found = true
				}
			}
		case *parser.ExprStmt:
			if y, ok := x.Expr.(*parser.YieldExpr); ok && isNameRoot(y.Value, name) {
				found = true
			}
		case *parser.BlockStmt:
			for _, ss := range x.Stmts {
				walk(ss)
			}
		case *parser.IfStmt:
			walk(x.Consequence)
			walk(x.Alternative)
		case *parser.MatchStmt:
			for _, cc := range x.Cases {
				walk(cc.Body)
			}
			walk(x.Wildcard)
		case *parser.SwitchStmt:
			for _, cc := range x.Cases {
				walk(cc.Body)
			}
			walk(x.Default)
		case *parser.ForStmt:
			walk(x.Body)
		}
	}
	for _, s := range body.Stmts {
		walk(s)
	}
	return found
}

// isNameRoot 表达式是否以指定名字为根（`x`、`x.f`、`x[i]`）。
func isNameRoot(e parser.Expr, name string) bool {
	for {
		switch x := e.(type) {
		case *parser.Identifier:
			return x.Value == name
		case *parser.InfixExpr:
			if x.Operator != "." {
				return false
			}
			e = x.Left
		case *parser.IndexExpr:
			e = x.Left
		default:
			return false
		}
	}
}

// matchPayloadHasMoveType 该分支绑定的载荷里是否有移动类型（含堆）的字段。
//
// 只有移动类型的载荷被移出才转移所有权；标量载荷是拷贝语义，移出无副作用。
// 解析不到类型时保守返回 true（宁可多判消费，也不放过真正的悬垂）。
func matchPayloadHasMoveType(c parser.MatchCase, subjType *core.Type) bool {
	if subjType == nil || subjType.Kind != core.TypeEnum {
		return true
	}
	name, ok := matchPatternVariant(c.Pattern)
	if !ok {
		return true
	}
	variant, found := subjType.EnumVariantByName(name)
	if !found {
		return true
	}
	for _, f := range variant.Fields {
		if f.Type == nil {
			return true
		}
		switch f.Type.Kind {
		case core.TypeStruct, core.TypeArray, core.TypeMap, core.TypeTask,
			core.TypeChan, core.TypeShared:
			return true
		case core.TypeEnum:
			if f.Type.EnumHasPayload() {
				return true
			}
		}
	}
	return false
}

// paramDeclType 从函数签名的形参声明里解析指定名字的类型（effect 阶段用：
// 此时符号表还没有函数体局部变量，InferExprType 可能解析不到）。
func paramDeclType(a *Analyzer, entry *fnEntry, param string) *core.Type {
	if entry == nil || entry.stmt == nil {
		return nil
	}
	for _, p := range entry.stmt.Params {
		if p.Name != nil && p.Name.Value == param && p.Type != nil {
			tv := p.Type.Value
			if t := ResolveTypeName(tv, a.st); t != nil {
				return t
			}
			// 泛型应用类型（`Box<T>`）：按模板基名解析（方法效果按基名登记）。
			if base, _, has := splitGenericTypeName(tv); has {
				return ResolveTypeName(base, a.st)
			}
			return nil
		}
	}
	return nil
}
