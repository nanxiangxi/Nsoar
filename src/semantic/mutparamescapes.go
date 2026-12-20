// mutParamEscapes.go —— mut 形参「整体逃出」分析（编译器内存安全：消除无谓的晋升克隆）
//
// 背景：`soar.Frame(app, view())` 里 app 是 `mut App`（可变借用）。mut 语义是
// 借用——被调方只在本函数内原地读写，不转移所有权。但此前翻译层对所有
// 「arena 值 → mut 形参」无条件插入晋升克隆（promoteArenaArgForMut），
// 于是循环里每帧深拷贝整个 App（含 Canvas 像素 480*320*4 = 614KB）→
// 每帧泄漏 614KB（2000 帧 1.2GB）。多出来的克隆没有对象释放它，
// 是编译器缺陷，必须在编译期判定「根本不需要克隆」。
//
// 判据（保守，宁可多克隆也不漏克隆）：
//   mut 形参 p 视为**逃出**，只要函数体里出现下列任一「整体存出」形态：
//     · val y := p            （整体别名）
//     · y = p / 容器元素 = p / 结构体字段 = p   （赋值右值整体）
//     · [p] / {k: p} / S{ f: p }              （入容器/结构体字面量）
//     · r> p                                  （整体返回）
//     · 闭包捕获 p                            （可能逃出调用帧）
//     · 作为实参传给**又一个会逃出的 mut 形参**（传递闭包）
//     · 传给普通（非 mut）形参的调用：由既有参数效果表另判（见下），
//       这里只覆盖「显式整体存出」；其余（字段读写 `p.x = 1`、方法调用
//       `p.foo()`、读字段 `p.x`）都算原地操作 → 不逃出 → 调用点不克隆。
//   `mut` 形参自身被传往另一个 mut 形参时，取那个被调方 mut 形参的逃出结果
//   （不动点迭代直到稳定）。

package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strings"
)

// mutParamEscapes 表：函数名 → 每个形参位（含 self 前置）是否逃出。
// 由 computeMutParamEscapes 在 computeParamEffects 之后计算。
func (a *Analyzer) computeMutParamEscapes() {
	a.mutParamEscapes = make(map[string][]bool, len(a.mutParams))
	if len(a.mutParams) == 0 {
		return
	}
	// 先按「只做一次直读」算出初始表（不含传递闭包），再迭代传播
	// 「p 传给另一个会逃出的 mut 形参」。
	for name, flags := range a.mutParams {
		entry := a.fnAsts[name]
		if entry == nil || entry.stmt == nil || entry.stmt.Body == nil {
			continue
		}
		esc := make([]bool, len(flags))
		hasRecv := entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil
		for i, p := range entry.stmt.Params {
			if p.Name == nil {
				continue
			}
			idx := i
			if hasRecv {
				idx = i + 1
			}
			if idx >= len(flags) || !flags[idx] {
				continue
			}
			esc[idx] = a.mutParamStoredOut(entry.stmt.Body, p.Name.Value)
		}
		a.mutParamEscapes[name] = esc
	}
	// 传递闭包：`fn outer(mut s S) { inner(s) }`，inner 会把 mut 参数存出
	// → outer 的 mut s 也算逃出。最多迭代 8 轮（不动点）。
	for iter := 0; iter < 8; iter++ {
		changed := false
		for name, esc := range a.mutParamEscapes {
			entry := a.fnAsts[name]
			if entry == nil || entry.stmt == nil || entry.stmt.Body == nil {
				continue
			}
			hasRecv := entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil
			for i, p := range entry.stmt.Params {
				if p.Name == nil {
					continue
				}
				idx := i
				if hasRecv {
					idx = i + 1
				}
				if idx >= len(esc) || esc[idx] {
					continue
				}
				if mutParamPassedToEscapingMut(entry.stmt.Body, p.Name.Value, a) {
					esc[idx] = true
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
}

// MutParamEscapes 判断第 index 个 mut 形参是否会逃出被调方。
// 未知函数/未登记 → true（保守：保留原来的晋升克隆）。
func (a *Analyzer) MutParamEscapes(funcName string, index int) bool {
	// 调用点给的可能是**带类型实参的名字**（`soar.Frame<Msg>`，显式写
	// `soar.Frame<Msg>(app, view())` 时 effectName 就是它），而登记键是
	// `Frame` / `soar.Frame`。剥掉 `<...>` 再查，否则落空 → 保守判逃逸 →
	// 又插回 `Frame(app, view())` 每帧深克隆 App 的克隆（S8 报 token 未闭合）。
	if i := strings.IndexByte(funcName, '<'); i > 0 {
		funcName = funcName[:i]
	}
	if esc, ok := a.mutParamEscapes[funcName]; ok {
		if index >= 0 && index < len(esc) {
			return esc[index]
		}
		return true
	}
	if a.currentPkg != "" {
		if esc, ok := a.mutParamEscapes[a.currentPkg+"."+funcName]; ok {
			if index >= 0 && index < len(esc) {
				return esc[index]
			}
			return true
		}
		// 调用点给的可能是**包限定名**（`soar.Frame<Msg>(…)` 的 effectName 是
		// `soar.Frame`），而登记键是裸名 `Frame`。不去前缀就会落空 →
		// 保守判「逃逸」→ 调用点重新开始插入晋升克隆：`Frame(app, view())`
		// 每帧深克隆 App(614KB) 的那个泄漏又回来了（S8 也报 token 未闭合）。
		if strings.HasPrefix(funcName, a.currentPkg+".") {
			if esc, ok := a.mutParamEscapes[strings.TrimPrefix(funcName, a.currentPkg+".")]; ok {
				if index >= 0 && index < len(esc) {
					return esc[index]
				}
				return true
			}
		}
	}
	for key, esc := range a.mutParamEscapes {
		if key == funcName || len(key) > len(funcName) && key[len(key)-len(funcName)-1] == '.' &&
			key[len(key)-len(funcName):] == funcName {
			if index >= 0 && index < len(esc) {
				return esc[index]
			}
			return true
		}
	}
	// 调用点给的是**包限定名**（`soar.Frame`），登记键是裸名（`Frame`）：
	// 按最后一段再查一次（与 effect.go 的 mutParamFlags 对包限定名的处理一致）。
	if i := strings.LastIndexByte(funcName, '.'); i >= 0 && i+1 < len(funcName) {
		if esc, ok := a.mutParamEscapes[funcName[i+1:]]; ok {
			if index >= 0 && index < len(esc) {
				return esc[index]
			}
			return true
		}
	}
	// **本文件私有函数**（小写开头的包级函数，05_naming.md §4）：登记键是
	// 带文件哈希的内部唯一名 `pkg._f<hash>_name`（见 core.FilePrivateQualifiedName）。
	// 调用点在同文件内写的是裸短名（`CssApplyDecl(...)`）——上面四种查法
	// 全部落空 → 返回保守值 true → 每次调用都判「逃出」→ 调用点插晋升
	// 克隆（soar Frame 循环实测每帧深克隆整份 CssSheet：8MB→32MB/20k 帧）。
	// 与 mutParamFlags 的同款兜底（那里是同一缺陷在效果表上的表现）。
	if a.currentFile != "" {
		if esc, ok := a.mutParamEscapes[core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, funcName)]; ok {
			if index >= 0 && index < len(esc) {
				return esc[index]
			}
			return true
		}
	}
	return true
}

// mutParamStoredOut 扫描函数体，判断 named 这个 mut 形参是否被**整体存出**：
// 整体别名、赋值右值整体、入容器/结构体字面量、整体返回、闭包捕获。
// 只做字段读写/方法调用/读字段 → 不算存出（原地借用）。
//
// 例外：把 named 整体当作实参传给**被调方的 mut 形参**（可变借用）不算
// 存出——借用语义双向一致，被调方也不接管所有权；真正的逃出由传递闭包
// 取被调方的结论。
func (a *Analyzer) mutParamStoredOut(body *parser.BlockStmt, named string) bool {
	found := false
	var walk func(e parser.Expr)
	var walkStmt func(s parser.Stmt)
	var walkBlock func(b *parser.BlockStmt)

	walkBlock = func(b *parser.BlockStmt) {
		if b == nil || found {
			return
		}
		for _, s := range b.Stmts {
			walkStmt(s)
			if found {
				return
			}
		}
	}

	// 整体出现（isWhole）判断：只有裸标识符本身算「整体」，`p.x` / `p[i]`
	// 都是字段/元素操作（原地）。
	isNamed := func(e parser.Expr) bool {
		id, ok := e.(*parser.Identifier)
		return ok && id.Value == named
	}

	walk = func(e parser.Expr) {
		if e == nil || found {
			return
		}
		switch x := e.(type) {
		case *parser.ArrayLit:
			for _, el := range x.Elems {
				if isNamed(el) {
					found = true
					return
				}
				walk(el)
			}
		case *parser.MapLit:
			for i := range x.Keys {
				if isNamed(x.Keys[i]) {
					found = true
					return
				}
				if i < len(x.Vals) && isNamed(x.Vals[i]) {
					found = true
					return
				}
				walk(x.Keys[i])
				if i < len(x.Vals) {
					walk(x.Vals[i])
				}
			}
		case *parser.StructLit:
			for fname, v := range x.Fields {
				_ = fname
				if isNamed(v) {
					found = true
					return
				}
				walk(v)
			}
		case *parser.CallExpr:
			for ai, arg := range x.Args {
				if isNamed(arg) {
					// 传给**被调方的 mut 形参**（可变借用）时不算逃出：
					// 借用语义下被调方同样不接管所有权。是否真的逃出由
					// 传递闭包（mutParamPassedToEscapingMut）取被调方的结论。
					// 一律判逃出会让整条 mut 调用链（css.nsr 的
					// CssResolveVar → CssApplyDecl → ResolveStyle0 → ResolveStyle
					// 的 `mut sheet CssSheet`）全部判逃出 → 每帧深克隆整份
					// CssSheet（soar Frame 循环实测每帧 +1~4KB，20k 帧 8MB→32MB）。
					if a != nil && a.argIsMutParam(x.Func, ai) {
						continue
					}
					found = true
					return
				}
				walk(arg)
			}
			// 接收者/被调方表达式（p.method()）递归看：p.method() 不算逃出
			// （方法接收者恒为借用），只看参数是否整体传了 p。
			if inf, ok := x.Func.(*parser.InfixExpr); ok && inf.Operator == "." {
				walk(inf.Left)
			} else {
				walk(x.Func)
			}
		case *parser.AssignExpr:
			if isNamed(x.Right) {
				found = true
				return
			}
			walk(x.Right)
			walk(x.Left)
		case *parser.ClosureExpr:
			if exprRefsBlock(x.Body, named) {
				found = true
				return
			}
		case *parser.InfixExpr:
			// p.field / p.field = ... ：左侧是 p 本身不算逃出；
			// 右值是 p 整体已在 AssignExpr 判过。
			if isNamed(x.Right) {
				// e.g. x + p：整体参与运算 → 也可能是用其值，不构成存出。
				// （标量运算不存引用；保守不升级，保持原 mut 借用语义）
				walk(x.Left)
				return
			}
			walk(x.Left)
			walk(x.Right)
		case *parser.IndexExpr:
			walk(x.Left)
			walk(x.Index)
		case *parser.SliceExpr:
			walk(x.Left)
			walk(x.Low)
			walk(x.High)
		case *parser.PrefixExpr:
			walk(x.Right)
		case *parser.YieldExpr:
			if isNamed(x.Value) {
				found = true
				return
			}
			walk(x.Value)
		case *parser.ErrorHandlerExpr:
			walk(x.Expr)
			walk(x.Handler)
		case *parser.IfStmt:
			walk(x.Condition)
			walkBlock(x.Consequence)
			if x.Alternative != nil {
				walkStmt(x.Alternative)
			}
		case *parser.MatchStmt:
			walk(x.Subject)
			for _, c := range x.Cases {
				walk(c.Pattern)
				walkBlock(c.Body)
			}
			walkBlock(x.Wildcard)
		case *parser.BlockExpr:
			walkBlock(x.Block)
		}
	}

	walkStmt = func(s parser.Stmt) {
		if s == nil || found {
			return
		}
		switch x := s.(type) {
		case *parser.ValStmt:
			for _, v := range x.Values {
				if isNamed(v) {
					found = true // val y := p（整体别名）
					return
				}
				walk(v)
			}
		case *parser.ReturnStmt:
			for _, v := range x.Values {
				if isNamed(v) {
					found = true // 整体返回
					return
				}
				walk(v)
			}
		case *parser.ExprStmt:
			walk(x.Expr)
		case *parser.DeferStmt:
			walk(x.Expr)
		case *parser.IfStmt:
			walk(x.Condition)
			walkBlock(x.Consequence)
			if x.Alternative != nil {
				walkStmt(x.Alternative)
			}
		case *parser.ForStmt:
			if x.Init != nil {
				walkStmt(x.Init)
			}
			walk(x.Condition)
			if x.IterExpr != nil {
				walk(x.IterExpr)
			}
			if x.Update != nil {
				walkStmt(x.Update)
			}
			walkBlock(x.Body)
		case *parser.SwitchStmt:
			walk(x.Subject)
			for _, c := range x.Cases {
				for _, v := range c.Values {
					walk(v)
				}
				walkBlock(c.Body)
			}
			walkBlock(x.Default)
		case *parser.SelectStmt:
			for _, arm := range x.Arms {
				walk(arm.Chan)
				walkBlock(arm.Body)
			}
			walkBlock(x.Default)
		case *parser.MatchStmt:
			walk(x.Subject)
			for _, c := range x.Cases {
				walk(c.Pattern)
				walkBlock(c.Body)
			}
			walkBlock(x.Wildcard)
		case *parser.BlockStmt:
			walkBlock(x)
		case *parser.UnsafeStmt:
			walkBlock(x.Body)
		}
	}

	walkBlock(body)
	return found
}

// mutParamPassedToEscapingMut 扫描函数体：named 是否作为实参传给
// 「某个会逃出的 mut 形参」（传递闭包的一步）。
func mutParamPassedToEscapingMut(body *parser.BlockStmt, named string, a *Analyzer) bool {
	found := false
	var walkExpr func(e parser.Expr)
	var walkStmt func(s parser.Stmt)
	var walkBlock func(b *parser.BlockStmt)

	walkBlock = func(b *parser.BlockStmt) {
		if b == nil || found {
			return
		}
		for _, s := range b.Stmts {
			walkStmt(s)
			if found {
				return
			}
		}
	}
	walkExpr = func(e parser.Expr) {
		if e == nil || found {
			return
		}
		switch x := e.(type) {
		case *parser.CallExpr:
			for i, arg := range x.Args {
				if id, ok := arg.(*parser.Identifier); ok && id.Value == named {
					if a.callMutParamEscapes(x.Func, i) {
						found = true
						return
					}
				}
				walkExpr(arg)
				if found {
					return
				}
			}
			walkExpr(x.Func)
		case *parser.InfixExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *parser.ArrayLit:
			for _, el := range x.Elems {
				walkExpr(el)
			}
		case *parser.StructLit:
			for _, v := range x.Fields {
				walkExpr(v)
			}
		case *parser.MapLit:
			for i := range x.Keys {
				walkExpr(x.Keys[i])
				if i < len(x.Vals) {
					walkExpr(x.Vals[i])
				}
			}
		case *parser.AssignExpr:
			walkExpr(x.Right)
			walkExpr(x.Left)
		case *parser.ClosureExpr:
			walkBlock(x.Body)
		case *parser.IndexExpr:
			walkExpr(x.Left)
			walkExpr(x.Index)
		case *parser.PrefixExpr:
			walkExpr(x.Right)
		case *parser.YieldExpr:
			walkExpr(x.Value)
		case *parser.ErrorHandlerExpr:
			walkExpr(x.Expr)
			walkExpr(x.Handler)
		case *parser.BlockExpr:
			walkBlock(x.Block)
		case *parser.IfStmt:
			walkExpr(x.Condition)
			walkBlock(x.Consequence)
			if x.Alternative != nil {
				walkStmt(x.Alternative)
			}
		case *parser.MatchStmt:
			walkExpr(x.Subject)
			for _, c := range x.Cases {
				walkExpr(c.Pattern)
				walkBlock(c.Body)
			}
			walkBlock(x.Wildcard)
		}
	}
	walkStmt = func(s parser.Stmt) {
		if s == nil || found {
			return
		}
		switch x := s.(type) {
		case *parser.ValStmt:
			for _, v := range x.Values {
				walkExpr(v)
			}
		case *parser.ReturnStmt:
			for _, v := range x.Values {
				walkExpr(v)
			}
		case *parser.ExprStmt:
			walkExpr(x.Expr)
		case *parser.DeferStmt:
			walkExpr(x.Expr)
		case *parser.IfStmt:
			walkExpr(x.Condition)
			walkBlock(x.Consequence)
			if x.Alternative != nil {
				walkStmt(x.Alternative)
			}
		case *parser.ForStmt:
			if x.Init != nil {
				walkStmt(x.Init)
			}
			walkExpr(x.Condition)
			if x.IterExpr != nil {
				walkExpr(x.IterExpr)
			}
			if x.Update != nil {
				walkStmt(x.Update)
			}
			walkBlock(x.Body)
		case *parser.SwitchStmt:
			walkExpr(x.Subject)
			for _, c := range x.Cases {
				for _, v := range c.Values {
					walkExpr(v)
				}
				walkBlock(c.Body)
			}
			walkBlock(x.Default)
		case *parser.SelectStmt:
			for _, arm := range x.Arms {
				walkExpr(arm.Chan)
				walkBlock(arm.Body)
			}
			walkBlock(x.Default)
		case *parser.MatchStmt:
			walkExpr(x.Subject)
			for _, c := range x.Cases {
				walkExpr(c.Pattern)
				walkBlock(c.Body)
			}
			walkBlock(x.Wildcard)
		case *parser.BlockStmt:
			walkBlock(x)
		case *parser.UnsafeStmt:
			walkBlock(x.Body)
		}
	}
	walkBlock(body)
	return found
}

// callMutParamEscapes 取被调函数第 i 个实参位是否对应「会逃出的 mut 形参」。
func (a *Analyzer) callMutParamEscapes(fnExpr parser.Expr, argIndex int) bool {
	switch f := fnExpr.(type) {
	case *parser.Identifier:
		if a.IsMutParam(f.Value, argIndex) {
			return a.MutParamEscapes(f.Value, argIndex)
		}
	case *parser.InfixExpr:
		if f.Operator != "." {
			return false
		}
		right, ok := f.Right.(*parser.Identifier)
		if !ok {
			return false
		}
		// 方法：实参下标含 self 偏移（形参表含 self 在 0）
		if lid, ok := f.Left.(*parser.Identifier); ok {
			if tn, ok2 := a.localTypeOf(lid.Value); ok2 && tn != "" {
				name := tn + "." + right.Value
				if a.IsMutParam(name, argIndex+1) {
					return a.MutParamEscapes(name, argIndex+1)
				}
			}
			// 包限定函数 pkg.f(...)
			qual := lid.Value + "." + right.Value
			if a.IsMutParam(qual, argIndex) {
				return a.MutParamEscapes(qual, argIndex)
			}
		}
	}
	return false
}

// argIsMutParam 判断调用 `fnExpr(argIndex)` 的这一位实参是否对应
// **被调方的 mut 形参**（可变借用）。used by mutParamStoredOut：
// 传给 mut 形参不算「整体存出」。
//
// 名字匹配走 mutParamFlags 的后缀兜底（表键是 `soar.CssApplyDecl` 这类
// 包限定名，调用点写的是裸名 `CssApplyDecl`；直接 IsMutParam(裸名) 会
// 落空 → 仍被判逃出 → 整条链每帧克隆整份 CssSheet）。
func (a *Analyzer) argIsMutParam(fnExpr parser.Expr, argIndex int) bool {
	switch f := fnExpr.(type) {
	case *parser.Identifier:
		name := f.Value
		// 泛型调用带显式类型实参（`StBuild<M>(...)`）→ 表键无 `<...>`。
		if i := strings.IndexByte(name, '<'); i > 0 {
			name = name[:i]
		}
		if a.IsMutParam(name, argIndex) {
			return true
		}
		// 包限定表键兜底（裸名 ↔ `pkg.name`）
		return a.isMutParamBySuffix(name, argIndex)
	case *parser.InfixExpr:
		if f.Operator != "." {
			return false
		}
		right, ok := f.Right.(*parser.Identifier)
		if !ok {
			return false
		}
		lid, ok := f.Left.(*parser.Identifier)
		if !ok {
			return false
		}
		// 方法：实参下标含 self 偏移
		if tn, ok2 := a.localTypeOf(lid.Value); ok2 && tn != "" {
			if a.IsMutParam(tn+"."+right.Value, argIndex+1) {
				return true
			}
		}
		// 包限定函数 pkg.f(...)
		return a.IsMutParam(lid.Value+"."+right.Value, argIndex)
	}
	return false
}

// isMutParamBySuffix 按「表键以 `.name` 结尾」查 mut 形参表（裸名调用点
// 对包限定表键的兜底；与 MutParamEscapes 的后缀扫描同规则）。
func (a *Analyzer) isMutParamBySuffix(name string, argIndex int) bool {
	for key, flags := range a.mutParams {
		if len(key) > len(name) && key[len(key)-len(name)-1] == '.' &&
			key[len(key)-len(name):] == name {
			if argIndex >= 0 && argIndex < len(flags) {
				return flags[argIndex]
			}
		}
	}
	return false
}

// localTypeOf 简易查当前函数形参/局部变量的类型名（仅覆盖 identifier 形态）。
func (a *Analyzer) localTypeOf(name string) (string, bool) {
	if a.currentFnStmt == nil || a.currentFnStmt.Name == nil {
		return "", false
	}
	entry := a.fnAsts[a.currentFnStmt.Name.Value]
	if entry == nil || entry.stmt == nil {
		return "", false
	}
	if entry.stmt.Receiver != nil && entry.stmt.Receiver.Name != nil &&
		entry.stmt.Receiver.Name.Value == name && entry.stmt.Receiver.TypeName != nil {
		return entry.stmt.Receiver.TypeName.Value, true
	}
	for _, p := range entry.stmt.Params {
		if p.Name != nil && p.Name.Value == name && p.Type != nil {
			return p.Type.Value, true
		}
	}
	return "", false
}
