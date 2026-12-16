package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strings"
)

// ============================================================================
// 枚举载荷与变体构造器（D331）
//
// 带载荷的枚举变体可以像构造器一样使用：
//
//	enum Shape
//	{
//	    Circle(radius int)
//	    Empty
//	}
//
//	val c := Shape.Circle(3)      // 构造
//	match c
//	{
//	    Shape.Circle(r) => { ... }   // 解构（绑定 r）
//	    Shape.Empty => { ... }
//	}
//
// 本文件负责：
//   1. 识别 `Enum.Variant(args)` 形式的变体构造器调用（不走普通函数解析）；
//   2. 校验实参数量与类型；
//   3. 提供把枚举类型/NIR 名规范化的辅助。
// ============================================================================

// enumVariantCtorOf 判断调用是否是「枚举变体构造器」。
//
//	Shape.Circle(3) / pkg.Shape.Circle(3)
//
// 返回枚举类型符号、变体名与是否命中。
func (a *Analyzer) enumVariantCtorOf(call *parser.CallExpr) (*Symbol, string, bool) {
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return nil, "", false
	}
	variant, ok := infix.Right.(*parser.Identifier)
	if !ok || variant == nil {
		return nil, "", false
	}
	// 取末尾变体名前面的「枚举名」：
	//   Shape.Circle       → Left = Identifier(Shape)
	//   pkg.Shape.Circle   → Left = InfixExpr(pkg.Shape)
	enumName := ""
	if id, ok := infix.Left.(*parser.Identifier); ok {
		enumName = id.Value
	} else if parts, ok := dottedParts(infix.Left); ok && len(parts) > 0 {
		enumName = parts[len(parts)-1]
	}
	if enumName == "" {
		return nil, "", false
	}
	// 泛型枚举实例（D380）：`Maybe<i64>.Some(x)` 的 Left 是泛型名，
	// Resolve 查不到——用 ResolveTypeName 触发单态化取具体枚举类型。
	if strings.Contains(enumName, "<") {
		if t := ResolveTypeName(enumName, a.st); t != nil && t.Kind == core.TypeEnum {
			return &Symbol{Name: t.Name, Kind: SymEnum, Type: t}, variant.Value, true
		}
	}
	sym := a.st.Resolve(enumName)
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeEnum {
		// 包限定：再用完整前缀试一次（pkg.Shape）
		if parts, ok := dottedParts(infix.Left); ok && len(parts) >= 2 {
			sym = a.st.Resolve(strings.Join(parts, "."))
		}
	}
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeEnum {
		return nil, "", false
	}
	v, found := sym.Type.EnumVariantByName(variant.Value)
	if !found || !v.HasPayload() {
		// 变体不存在 / 不带载荷：留给普通变体访问校验报错
		// （`Shape.Empty(...)` 会被当成对标签值的调用）。
		return nil, "", false
	}
	return sym, variant.Value, true
}

// checkEnumVariantCtorCall 分析枚举变体构造器调用。
// 返回 true 表示已按构造器处理完毕（调用方不再走普通函数解析）。
func (a *Analyzer) checkEnumVariantCtorCall(call *parser.CallExpr) bool {
	sym, variantName, ok := a.enumVariantCtorOf(call)
	if !ok {
		return false
	}
	variant, _ := sym.Type.EnumVariantByName(variantName)
	if len(call.Args) != len(variant.Fields) {
		a.diags.Error(call.GetPos(),
			"枚举选项 '%s.%s' 需要 %d 个载荷字段，构造时给了 %d 个",
			sym.Type.Name, variantName, len(variant.Fields), len(call.Args))
		// 仍然分析实参，暴露深层错误
		for _, arg := range call.Args {
			a.analyzeExpr(arg)
		}
		return true
	}
	for i, arg := range call.Args {
		a.analyzeExpr(arg)
		want := variant.Fields[i].Type
		got := InferExprType(arg, a.st)
		if want == nil || got == nil {
			continue
		}
		if !want.Equals(got) {
			// 无注解字面量 / 纯编译期常量表达式按载荷字段类型窄化（B）：
			// `E.A(40 + 2)` 与 `E.Big(big, 111)` 都应适配目标字段，而不是
			// 因默认 i64 报类型不匹配。越界由 literalCompatHandled 精确报告。
			if !a.literalCompatHandled(arg, want, arg.GetPos()) {
				a.diags.Error(arg.GetPos(),
					"枚举选项 '%s.%s' 的载荷字段 '%s' 期望 '%s'，得到 '%s'",
					sym.Type.Name, variantName, variant.Fields[i].Name,
					want.String(), got.String())
			}
		}
		// 载荷写进枚举值后归它所有：实参是移动类型（容器/结构体/枚举）时
		// 按「移动」处理，源变量此后不可再用（与结构体字面量字段一致）。
		// 漏掉会让源变量在作用域收尾时再释放一次 → 双重释放（ASan 实测）。
		if id, ok := arg.(*parser.Identifier); ok && a.isMoveType(want) {
			a.bc.MoveVariableWithReason(id.Value, id.GetID(), id.GetPos(),
				"作为枚举载荷转移所有权")
		}
	}
	return true
}

// enumCtorResultType 判断 `Enum.Variant(...)` 是否是变体构造，
// 是则返回该枚举类型（D331）。供 InferCallType 使用。
func enumCtorResultType(fnExpr parser.Expr, st *SymbolTable) *core.Type {
	infix, ok := fnExpr.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return nil
	}
	variant, ok := infix.Right.(*parser.Identifier)
	if !ok || variant == nil {
		return nil
	}
	// 泛型枚举（D380）：`Maybe<T>.Some(v)` 的 Left 是泛型名，直接 Resolve
	// 查不到——用 ResolveTypeName 触发（可能返回符号化/具体枚举类型）。
	if name, ok := dottedParts(infix.Left); ok && len(name) > 0 {
		joined := strings.Join(name, ".")
		if strings.Contains(joined, "<") {
			if t := ResolveTypeName(joined, st); t != nil && t.Kind == core.TypeEnum {
				if v, found := t.EnumVariantByName(variant.Value); found && v.HasPayload() {
					return t
				}
			}
		}
	}
	sym := lookupEnumSymIn(infix.Left, st)
	if sym == nil {
		return nil
	}
	v, found := sym.Type.EnumVariantByName(variant.Value)
	if !found || !v.HasPayload() {
		return nil // 纯标签变体不是构造器调用
	}
	return sym.Type
}

// lookupEnumSymIn 从 `Shape` / `pkg.Shape` 形式的左操作数解析枚举符号。
func lookupEnumSymIn(left parser.Expr, st *SymbolTable) *Symbol {
	name := ""
	if id, ok := left.(*parser.Identifier); ok {
		name = id.Value
	} else if parts, ok := dottedParts(left); ok && len(parts) > 0 {
		name = strings.Join(parts, ".")
	}
	if name == "" {
		return nil
	}
	sym := st.Resolve(name)
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeEnum {
		return nil
	}
	return sym
}

// analyzeDottedEnumPayloadValue 包限定形式（pkg.Shape.Circle）当值用时的拒绝。
// 返回 true 表示已报错（调用方不再继续）。
func (a *Analyzer) analyzeDottedEnumPayloadValue(expr *parser.InfixExpr) bool {
	parts, ok := dottedParts(expr.Left)
	if !ok || len(parts) < 2 {
		return false
	}
	right, ok := expr.Right.(*parser.Identifier)
	if !ok || right == nil {
		return false
	}
	sym := a.st.Resolve(strings.Join(parts, "."))
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeEnum {
		return false
	}
	v, found := sym.Type.EnumVariantByName(right.Value)
	if !found || !v.HasPayload() {
		return false
	}
	a.diags.Error(expr.GetPos(),
		"枚举选项 '%s.%s' 携带载荷，必须写成 '%s.%s(值, ...)'",
		sym.Type.Name, right.Value, sym.Type.Name, right.Value)
	return true
}

// analyzeEnumVariantCtorValue 分析**非调用**位置的带载荷变体写法。
//
// `Shape.Circle`（不带实参）不能当值用——载荷无处安放，必须写成
// `Shape.Circle(...)`。不带载荷的变体仍按原样作标签值。
func (a *Analyzer) analyzeEnumVariantCtorValue(expr *parser.InfixExpr) bool {
	right, ok := expr.Right.(*parser.Identifier)
	if !ok || right == nil {
		return false
	}
	enumName := ""
	if id, ok := expr.Left.(*parser.Identifier); ok {
		enumName = id.Value
	} else if parts, ok := dottedParts(expr.Left); ok && len(parts) > 0 {
		enumName = parts[len(parts)-1]
	}
	if enumName == "" {
		return false
	}
	sym := a.st.Resolve(enumName)
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeEnum {
		if parts, ok := dottedParts(expr.Left); ok && len(parts) >= 2 {
			sym = a.st.Resolve(strings.Join(parts, "."))
		}
	}
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeEnum {
		return false
	}
	v, found := sym.Type.EnumVariantByName(right.Value)
	if !found || !v.HasPayload() {
		return false // 普通标签变体或不存在：交给既有校验
	}
	a.diags.Error(expr.GetPos(),
		"枚举选项 '%s.%s' 携带载荷，必须写成 '%s.%s(值, ...)'",
		sym.Type.Name, right.Value, sym.Type.Name, right.Value)
	return true
}
