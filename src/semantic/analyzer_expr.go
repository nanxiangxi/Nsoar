package semantic

import (
	"Nsoar/constexpr"
	"Nsoar/core"
	"Nsoar/parser"
	"math/big"
	"strings"
)

// checkFunctionValueUsable 校验具名函数能否作为一等值使用。
// 参数类型在 `fn(...)` 注解中已被擦除为占位类型，调用通过函数指针的
// 转发 thunk 完成；泛型/错误返回需要不同的 ABI，V1 明确拒绝。
// 多返回值函数可以作为值：thunk 按 MultiRetTypes 生成 __retptr 首参，
// 调用点用 sret 缓冲解包（与闭包字面量多返回同一路径）。
func (a *Analyzer) checkFunctionValueUsable(name string, pos core.SourcePos) {
	var stmt *parser.FnStmt
	if entry := a.fnAstForName(name); entry != nil {
		stmt = entry.stmt
	}
	if stmt == nil {
		return // 外部/无法定位声明：翻译器按 NIR 签名处理
	}
	if stmt.Name != nil && stmt.Name.Value == "main" {
		a.diags.Error(pos, "'main' 不能作为值使用")
		return
	}
	// 接收函数参数的函数（高阶函数）现在可以是一等值：转发 thunk 会把
	// 函数值参数原样转交给原函数（闭包对象 ABI 与具名函数共用）。
	switch {
	case len(stmt.TypeParams) > 0:
		a.diags.Error(pos, "泛型函数 '%s' 暂不能作为值使用（请先显式实例化）", name)
	case stmt.ErrorType != nil:
		a.diags.Error(pos, "带错误返回的函数 '%s' 暂不能作为值使用", name)
	}
}

// analyzeExpr 分析表达式（类型检查 + 所有权分析）
// checkBigIntLit 校验超出 int64 的整数字面量上限（u128 可表示的最大值）。
// 具体目标类型（i8/i64/i128/u128…）的范围由使用位置按目标类型再校验
// （checkBigLiteralTarget / constexpr.Convert）；这里只拦明显超出所有
// 128 位整数类型的字面量。underMinus 允许 2^127（i128 最小值）。
func (a *Analyzer) checkBigIntLit(lit *parser.IntLit, underMinus bool) {
	if lit == nil || lit.BigValue == "" {
		return
	}
	n, ok := new(big.Int).SetString(lit.BigValue, 10)
	if !ok {
		a.diags.Error(lit.GetPos(), "无效的整数字面量: %s", lit.BigValue)
		return
	}
	// u128 上限 2^128-1；underMinus 时额外允许 2^128（用于 -2^128？不，
	// 负数最小只到 -2^127，i128）。保守取 2^128-1 为硬上限。
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	if n.Cmp(max) <= 0 {
		return
	}
	a.diags.Error(lit.GetPos(), "整数字面量 %s 超出 128 位整数的表示范围", lit.BigValue)
}

// checkConstDivZero 对整数常量除数为 0 的 `/`、`%` 报编译错误。
// 浮点除法不在此列（IEEE 754 得到 inf/nan，规范明确允许）。
func (a *Analyzer) checkConstDivZero(e *parser.InfixExpr) {
	lt := InferExprType(e.Left, a.st)
	rt := InferExprType(e.Right, a.st)
	if lt == nil || rt == nil || !lt.IsInteger() || !rt.IsInteger() {
		return
	}
	v, err := constexpr.Eval(e.Right, &globalConstEnv{a: a})
	if err != nil || v.Kind != constexpr.KindInt || v.Big != "" || v.Int != 0 {
		return
	}
	msg := "常量表达式除以零"
	if e.Operator == "%" {
		msg = "常量表达式对零取模"
	}
	a.diags.Error(e.Right.GetPos(), "%s", msg)
}

func (a *Analyzer) analyzeExpr(expr parser.Expr) {
	if expr == nil {
		return
	}
	if a.RecordTypes {
		if a.exprTypes == nil {
			a.exprTypes = make(map[core.SourcePos]string)
		}
		if t := InferExprType(expr, a.st); t != nil {
			a.exprTypes[expr.GetPos()] = t.String()
		}
	}

	switch e := expr.(type) {
	case *parser.IntLit:
		a.checkBigIntLit(e, false)
	case *parser.Identifier:
		// 检查标识符是否已定义
		if sym := a.st.Resolve(e.Value); sym != nil {
			// extern 全局变量的读取：必须在 unsafe 块内（文档 §9.3）。
			if _, isExtern := a.externVars[e.Value]; isExtern {
				a.requireExternVarRead(e.GetPos(), e.Value)
			}
			// 具名函数作为一等值：类型即函数签名（fn(int):int）。
			// 翻译器会生成无捕获闭包对象（函数指针 + 转发 thunk）。
			// V1 仅支持可直接转发调用的函数；泛型/多返回值/错误返回
			// 需要额外 ABI，明确拒绝而不是生成不可链接代码。
			if sym.Kind == SymFunction {
				a.checkFunctionValueUsable(e.Value, e.GetPos())
				return
			}
			// 遮蔽内部名重写：源码名解析到 Symbol.Name 不同的唯一名
			if (sym.Kind == SymVariable || sym.Kind == SymConstant) &&
				sym.Name != "" && sym.Name != e.Value {
				e.Value = sym.Name
			}
			if a.closureCapture(e) != nil {
				if state := a.bc.GetVariableState(sym.Name); state != nil && state.DropKind != "" {
					a.bc.MarkCapturedByClosure(sym.Name, e.GetPos())
				}
			}
			// 使用借用检查器检查变量状态
			a.bc.UseVariable(e.Value, e.GetPos())
			// §9.1 借用视图的整体值使用：真正发生所有权转移时由
			// MoveVariable 置 ForceCopy，翻译器在转移点物化副本；
			// 只读整体使用是合法借用，不在语义层拒绝。
		} else {
			// 泛型类型名（Pair<int,string>.new(...) 的左侧）：实例化后按类型名处理
			if base, _, ok := splitGenericTypeName(e.Value); ok {
				if tmplSym := a.st.Resolve(base); tmplSym != nil {
					if tmplSym.GenericStruct != nil {
						if t := a.validateGenericTypeName(e.Value, e.GetPos()); t != nil {
							e.Value = t.Name
						}
						return
					}
					// 泛型枚举（D380）：`Maybe<T>.Some` / `Maybe<i64>.None` 的
					// 左侧是泛型枚举名（T 可能是类型参数或具体类型）。T 是类型
					// 参数时实例化返回符号化枚举类型，够 shape/变体检查；不报
					// 「未定义标识符」。
					if tmplSym.GenericEnum != nil {
						if t := a.validateGenericEnumTypeName(e.Value, e.GetPos()); t != nil {
							e.Value = t.Name
						}
						return
					}
				}
			}
			// 未定义的标识符：可能是变量拼写错误、包名、类型名、或前向引用
			// 排除：关键字开头（类型转换等）、已知类型名
			if !a.isKnownIdentifier(e.Value) {
				a.diags.Error(e.GetPos(), "未定义的标识符 '%s'", e.Value)
			}
		}
	case *parser.InfixExpr:
		// 内建 Option 构造器的**值**形态（D303）：只有 Option.None 是值，
		// Option.Some 必须被调用。左侧 Option 是命名空间不是变量，
		// 必须在分析左操作数之前拦下（否则误报「未定义的标识符 'Option'」）。
		if a.analyzeOptionCtorValue(e) {
			break
		}
		// 字段/方法接收者是借用视图的合法读取位置。
		if e.Operator == "." {
		}
		a.analyzeExpr(e.Left)
		if e.Operator == "." {
		}

		// 点操作符：方法调用和字段访问
		// 右侧是字段名/方法名（成员符号），不能按普通标识符分析，否则误报"未定义"
		if e.Operator == "." {
			// 包限定具名函数作为一等值：pkg.Func（与裸函数同一套限制）。
			if parts, ok := dottedParts(e); ok && len(parts) >= 2 {
				full := strings.Join(parts, ".")
				if sym := a.st.Resolve(full); sym != nil && sym.Kind == SymFunction {
					leftSym := a.st.Resolve(parts[0])
					if leftSym != nil && leftSym.Kind == SymPackage {
						if entry := a.fnAsts[full]; entry != nil && entry.stmt != nil &&
							entry.stmt.Receiver != nil {
							a.diags.Error(e.GetPos(),
								"实例方法 '%s' 需要接收者（请写 obj.%s）", full, parts[len(parts)-1])
						} else {
							a.checkFunctionValueUsable(full, e.GetPos())
						}
					}
					// 非包限定的 Type.method / obj.method 由 analyzeDotAccess
					// 区分静态方法与绑定接收者的方法值（避免重复诊断）。
				}
			}
			a.analyzeDotAccess(e)
		} else {
			a.analyzeExpr(e.Right)
			// 规范 01_val.md §6 / 11_operators.md §5：**整数常量**除零/对零取模
			// 是编译错误（运行时除零才 panic）。常量折叠已经能发现，但此前
			// 只在带类型标注的窄化路径里被消费；`val x := 10 / 0` 会一路
			// 生成非法 IR。这里在所有二元位置统一检查。
			if e.Operator == "/" || e.Operator == "%" {
				a.checkConstDivZero(e)
			}
			// 比较运算不可链式（1<2<3、true==false==false、1<2==true）
			if isComparisonOperator(e.Operator) &&
				(isComparisonExpr(e.Left) || isComparisonExpr(e.Right)) {
				a.diags.Error(e.GetPos(),
					"比较运算不能链式使用（请先把中间结果赋给变量）")
			}
			// 检查算术/比较运算的类型
			leftType := InferExprType(e.Left, a.st)
			rightType := InferExprType(e.Right, a.st)
			a.checkInfixOperatorTypes(e.Operator, leftType, rightType,
				e.Left, e.Right, e.GetPos())
		}
	case *parser.PrefixExpr:
		if e.Operator == "-" && e.Right != nil {
			if lit, ok := e.Right.(*parser.IntLit); ok && lit.BigValue != "" {
				// `-2^127` 是 i128 的最小值（可表示）；其余超 i128 上限
				// 的字面量直接拒绝，避免 LLVM 在 i128 常量上静默截断。
				a.checkBigIntLit(lit, true)
			} else {
				a.analyzeExpr(e.Right)
			}
		} else {
			a.analyzeExpr(e.Right)
		}
		// 一元运算符类型约束（此前 `!1` 编译通过并产出无意义的 false）
		if t := InferExprType(e.Right, a.st); t != nil {
			switch e.Operator {
			case "!":
				if t.Kind != core.TypeBool {
					a.diags.Error(e.GetPos(), "逻辑非 '!' 要求 bool 类型，得到 '%s'", t.String())
				}
			case "-", "+":
				if !t.IsNumeric() {
					a.diags.Error(e.GetPos(), "一元运算 '%s' 要求数值类型，得到 '%s'", e.Operator, t.String())
				}
			}
		}
	case *parser.CallExpr:
		a.analyzeCallExpr(e)
	case *parser.ErrorHandlerExpr:
		// !> 操作符：消费错误，不传播
		a.checkErrorHandlerTarget(e)
		if e.Handler == nil {
			// 传播形态：错误交给调用者，当前函数必须声明该错误类型（规范 §3.3/§4.3）
			a.checkPropagationDecl(e)
		}
		a.inErrorHandler = true
		a.analyzeExpr(e.Expr)
		a.inErrorHandler = false
		// 多返回值调用的 !>：成功值有多个，处理块的 r> 也必须逐个提供。
		var multiSuccess []*core.Type
		if call := unwrapSuspendCall(e.Expr); call != nil {
			if ts, _, ok := a.multiReturnTypes(call); ok && len(ts) > 1 {
				multiSuccess = ts
			}
		}
		if e.Handler != nil {
			// handler 块是独立作用域，error 为可读字符串变量。
			// 块内 r> 是 handler 的返回值（不是函数返回）→ inHandlerValue。
			a.st.EnterScope("")
			a.st.Define(&Symbol{Name: "error", Kind: SymVariable, Type: core.StringType})
			prevHandler := a.inHandlerValue
			prevMulti := a.handlerMultiTypes
			a.inHandlerValue = true
			a.handlerMultiTypes = multiSuccess
			if be, ok := e.Handler.(*parser.BlockExpr); ok {
				if be.Block != nil {
					a.analyzeBlock(be.Block)
				}
			} else {
				a.analyzeExpr(e.Handler)
			}
			a.inHandlerValue = prevHandler
			a.handlerMultiTypes = prevMulti
			a.st.ExitScope()

			// 结果被使用时，handler 必须用 r> 提供回退值（规范 §4.1）。
			// 结果被丢弃（独立表达式语句）时允许只打印错误、不写回退值。
			if len(multiSuccess) > 0 {
				// 每个 r> 的数量/类型已在 inHandlerValue 分支逐项校验。
				if a.discardRoot != e && !exprHasHandlerReturn(e.Handler) {
					a.diags.Error(e.GetPos(),
						"处理形态 '!> { ... }' 的结果被使用，但处理块没有用 'r>' 提供 %d 个回退值",
						len(multiSuccess))
				}
			} else {
				success := InferExprType(e.Expr, a.st)
				hv := handlerResultExprOf(e.Handler)
				if a.discardRoot != e {
					if success != nil && success.Kind != core.TypeVoid && !exprHasHandlerReturn(e.Handler) {
						a.diags.Error(e.GetPos(),
							"处理形态 '!> { ... }' 的结果被使用，但处理块没有用 'r>' 提供回退值")
					}
				}
				// 回退值类型必须与成功类型一致（语义层拒绝后，翻译层只做无损失转换）。
				if hv != nil {
					if success != nil && success.Kind == core.TypeVoid {
						a.diags.Error(hv.GetPos(),
							"纯失败函数没有成功值，处理块不能用 'r>' 提供回退值（可用裸 'r>' 结束处理块）")
					} else if success != nil {
						if ht := InferExprType(hv, a.st); ht != nil &&
							!ht.Equals(success) && !a.isTypeCompatible(ht, success) {
							// 容器/定长数组目标下的字面量按目标类型推断
							//（`r> [0, 0]` 回退到 '[2]int'），与普通返回一致。
							if !a.literalCompatHandled(hv, success, hv.GetPos()) {
								a.diags.Error(hv.GetPos(),
									"处理块的 r> 回退值类型不匹配: 期望 '%s', 得到 '%s'",
									success.String(), ht.String())
							}
						}
					}
				}
			}
		}
	case *parser.ErrorTagExpr:
		a.diags.Error(e.GetPos(),
			"错误值 '%s::%s' 不能作为普通表达式使用；只能由声明了 '!%s' 的函数用 'r>' 返回",
			e.GroupName.Value, e.TagName.Value, e.GroupName.Value)
	case *parser.BlockExpr:
		// 块表达式（通用）：独立作用域
		if e.Block != nil {
			a.st.EnterScope("")
			a.analyzeBlock(e.Block)
			a.st.ExitScope()
		}
	case *parser.IndexExpr:
		a.analyzeExpr(e.Left)
		a.analyzeExpr(e.Index)
		// 字符串不支持下标访问（曾生成非法取址 → 运行时崩溃）
		if lt := InferExprType(e.Left, a.st); lt != nil {
			switch lt.Kind {
			case core.TypeString:
				a.diags.Error(e.GetPos(), "字符串不支持下标访问（请使用 strlib.At 或 strlib.SubStr）")
			case core.TypeArray, core.TypeMap:
				// 下方继续做元素/键类型检查
			default:
				a.diags.Error(e.GetPos(), "类型 '%s' 不支持下标访问", lt.String())
			}
		}
		// 数组下标必须是整数
		if lt := InferExprType(e.Left, a.st); lt != nil && lt.Kind == core.TypeArray {
			if it := InferExprType(e.Index, a.st); it != nil && !it.IsInteger() {
				a.diags.Error(e.Index.GetPos(),
					"数组下标必须是整数类型，得到 '%s'", it.String())
			}
		}
		// Map 键必须与键类型一致（09_map.md §1）
		if lt := InferExprType(e.Left, a.st); lt != nil && lt.Kind == core.TypeMap {
			if it := InferExprType(e.Index, a.st); it != nil &&
				!it.Equals(lt.KeyType) && !a.isTypeCompatible(it, lt.KeyType) &&
				!a.literalCompatHandled(e.Index, lt.KeyType, e.Index.GetPos()) {
				a.diags.Error(e.Index.GetPos(),
					"Map 键类型不匹配: 期望 '%s', 得到 '%s'", lt.KeyType.String(), it.String())
			}
		}
	case *parser.CastExpr:
		a.analyzeExpr(e.Value)
		// 数值类型之间的转换
		if e.Value != nil {
			a.checkTypeAccess(e.Target.Value, e.Target.GetPos())
			src := InferExprType(e.Value, a.st)
			dst := ResolveTypeName(e.Target.Value, a.st)
			if src != nil && dst != nil && !(src.IsNumeric() && dst.IsNumeric()) {
				a.diags.Error(e.GetPos(), "类型转换要求数值类型: 得到 '%s'，目标 '%s'",
					src.String(), dst.String())
			}
		}
	case *parser.SliceExpr:
		a.analyzeExpr(e.Left)
		if e.Low != nil {
			a.analyzeExpr(e.Low)
		}
		if e.High != nil {
			a.analyzeExpr(e.High)
		}
		// 字符串不支持切片语法（曾被当作数组切片 → 越界 panic）
		if lt := InferExprType(e.Left, a.st); lt != nil {
			if lt.Kind == core.TypeString {
				a.diags.Error(e.GetPos(), "字符串不支持切片（请使用 strlib.SubStr）")
			} else if lt.Kind != core.TypeArray {
				a.diags.Error(e.GetPos(), "只能对数组切片，得到 '%s'", lt.String())
			}
		}
		// 切片边界必须是整数
		if e.Low != nil {
			if t := InferExprType(e.Low, a.st); t != nil && !t.IsInteger() {
				a.diags.Error(e.Low.GetPos(), "切片起始下标必须是整数，得到 '%s'", t.String())
			}
		}
		if e.High != nil {
			if t := InferExprType(e.High, a.st); t != nil && !t.IsInteger() {
				a.diags.Error(e.High.GetPos(), "切片结束下标必须是整数，得到 '%s'", t.String())
			}
		}
		// 切片一律产出独立快照（元素深克隆/retain）：标记结构化元素描述，
		// 翻译器据此克隆每个元素（递归元素类型以 DAG 正确展开）。
		if st := InferExprType(e, a.st); st != nil && st.Kind == core.TypeArray {
			m := a.markers.GetOrCreate(e.GetID())
			m.DropType = a.dropTypeOf(st)
		}
	case *parser.ArrayLit:
		for _, elem := range e.Elems {
			a.analyzeExpr(elem)
			// 元素为变量 → 指针被存入新数组，转移所有权
			a.moveExprIfIdent(elem)
		}
		// 检查数组元素类型一致性
		if len(e.Elems) > 0 {
			// 显式注解优先（val xs []i128 = [...]）：Big 常量按声明元素类型
			// 校验，避免 `[]i128 = [maxi64 + 1]` 先按推断的 i64 报越界。
			// 注意：一致性检查仍按元素自身推断类型进行——嵌套数组/结构体
			// 字面量的推断类型本来就不等于声明元素类型（它们由名字/形状表示）。
			elemHint := a.arrayElemTypeHint
			if elemHint != nil {
				for _, el := range e.Elems {
					a.checkBigLiteralTarget(el, elemHint, el.GetPos())
				}
			} else if elemType := InferExprType(e.Elems[0], a.st); elemType != nil {
				// 元素类型以首元素推断值为准：Big 字面量（2^127 等）推断为 i128，
				// 逐元素按该类型校验，避免越过 i128 上限的值被 LLVM 截断。
				for _, el := range e.Elems {
					a.checkBigLiteralTarget(el, elemType, el.GetPos())
				}
			}
		}
		if len(e.Elems) > 1 {
			firstType := InferExprType(e.Elems[0], a.st)
			for i := 1; i < len(e.Elems); i++ {
				elemType := InferExprType(e.Elems[i], a.st)
				if firstType != nil && elemType != nil && !firstType.Equals(elemType) {
					// 声明了元素类型时，两个元素都按声明类型可表示（字面量
					// 窄化/拓宽）就不算不一致：`[]i128 = [1, maxi64 + 1]`。
					if hint := a.arrayElemTypeHint; hint != nil && hint.IsInteger() &&
						firstType.IsInteger() && elemType.IsInteger() &&
						a.literalCompatHandled(e.Elems[i], hint, e.Elems[i].GetPos()) {
						continue
					}
					// Option.None 的占位类型（Option_never）元素类型待定，可与任何
					// Option<T> 共存（D381）：`[Option.Some(Box.Wrap(5)), Option.None]`。
					if isOptionPlaceholderType(elemType) || isOptionPlaceholderType(firstType) {
						if !isOptionPlaceholderType(elemType) || !isOptionPlaceholderType(firstType) {
							continue
						}
					}
					a.diags.Error(e.Elems[i].GetPos(), "数组元素类型不一致: 期望 '%s'，得到 '%s'",
						firstType.String(), elemType.String())
				}
			}
		}
	case *parser.MapLit:
		for i := range e.Keys {
			a.analyzeExpr(e.Keys[i])
			// 键必须「值语义可比较」（09_map.md §1）——结构体/数组等作键
			// 在运行期没有稳定的哈希/相等语义，必须编译期拒绝。
			if kt := InferExprType(e.Keys[i], a.st); kt != nil && !isMapKeyType(kt) {
				a.diags.Error(e.Keys[i].GetPos(),
					"类型 '%s' 不能作为 Map 的键（标量/string/bool/枚举/裸指针按一字槽存储；i128 超出机器字）", kt.String())
			}
			a.analyzeExpr(e.Vals[i])
			// 值为变量 → 指针被存入 Map，转移所有权
			a.moveExprIfIdent(e.Vals[i])
		}
		// 检查 Map 键类型一致性
		if len(e.Vals) > 0 {
			if valType := InferExprType(e.Vals[0], a.st); valType != nil {
				for i := range e.Vals {
					a.checkBigLiteralTarget(e.Vals[i], valType, e.Vals[i].GetPos())
				}
			}
		}
		if len(e.Keys) > 1 {
			firstKeyType := InferExprType(e.Keys[0], a.st)
			for i := 1; i < len(e.Keys); i++ {
				keyType := InferExprType(e.Keys[i], a.st)
				if firstKeyType != nil && keyType != nil && !firstKeyType.Equals(keyType) {
					a.diags.Error(e.Keys[i].GetPos(), "Map 键类型不一致: 期望 '%s'，得到 '%s'",
						firstKeyType.String(), keyType.String())
				}
			}
			// 检查 Map 值类型一致性
			// 只对 Option.None 的占位类型放宽（双向，占位可能出现在任一侧）；
			// 其它类型仍要求相等——否则 i64/f64 混写会被 isTypeCompatible
			// 的数值拓宽规则错误放行。
			firstValType := InferExprType(e.Vals[0], a.st)
			for i := 1; i < len(e.Vals); i++ {
				valType := InferExprType(e.Vals[i], a.st)
				if firstValType == nil || valType == nil || firstValType.Equals(valType) {
					continue
				}
				if (isOptionPlaceholderType(firstValType) && isOptionType(valType)) ||
					(isOptionPlaceholderType(valType) && isOptionType(firstValType)) {
					continue
				}
				a.diags.Error(e.Vals[i].GetPos(), "Map 值类型不一致: 期望 '%s'，得到 '%s'",
					firstValType.String(), valType.String())
			}
		}
	case *parser.StructLit:
		if e.Name != nil {
			// 内建 Option<T> 没有源码声明，本体由运行时 Option 池分配（D303）：
			// 结构体字面量走的是 StructNew + desc 释放，与池化回收不配套，
			// 且字段表缺失会让 value 被静默丢掉（实测 ok=true / value=0）。
			// 统一从构造器进：Option.Some(v) / Option.None。
			if base, _, hasArgs := splitGenericTypeName(e.Name.Value); hasArgs && base == "Option" {
				a.diags.Error(e.GetPos(),
					"Option<T> 是内建类型，不能写结构体字面量；请用 Option.Some(v) 或 Option.None")
				return
			}
			a.checkTypeAccess(e.Name.Value, e.Name.GetPos())
			// 字面量类型必须是已声明的结构体（D24）。
			// 实例名记在符号表旁路表里，不改写 e.Name：泛型函数的 Body AST
			// 被所有单态化版本共享，改写会让 Box<int> 泄漏到 Box<string>。
			litName := e.Name.Value
			sym := a.st.Resolve(litName)
			base, args, hasArgs := splitGenericTypeName(litName)
			if !hasArgs {
				if tmplSym := a.st.Resolve(litName); tmplSym != nil &&
					tmplSym.GenericStruct != nil {
					// 推断实例化：`Box { value: 42 }`（规范 §4.2）
					if inferred, ok := a.genericStructLiteralArgs(tmplSym.GenericStruct, e); ok {
						if t := a.validateGenericTypeName(
							tmplSym.GenericStruct.Name+"<"+strings.Join(inferred, ",")+">",
							e.Name.GetPos()); t != nil {
							litName = t.Name
							a.st.SetStructLitType(e, litName)
							sym = a.st.Resolve(litName)
							base, args, hasArgs = tmplSym.GenericStruct.Name, inferred, true
						}
					} else {
						a.diags.Error(e.Name.GetPos(),
							"无法推断泛型结构体 '%s' 的类型参数，请显式指定（如 '%s<int> { ... }'）",
							tmplSym.GenericStruct.Name, tmplSym.GenericStruct.Name)
					}
				}
			}
			if hasArgs && sym == nil {
				if tmplSym := a.st.Resolve(base); tmplSym != nil && tmplSym.GenericStruct != nil {
					if t := a.validateGenericTypeName(litName, e.Name.GetPos()); t != nil {
						litName = t.Name
						a.st.SetStructLitType(e, litName)
						sym = a.st.Resolve(litName)
					}
				}
			}
			_ = args
			if sym == nil {
				if !strings.ContainsAny(litName, "<>") {
					a.diags.Error(e.Name.GetPos(), "未定义的结构体 '%s'", litName)
				}
			} else if sym.Kind != SymStruct ||
				sym.Type == nil || sym.Type.Kind != core.TypeStruct {
				if sym.GenericStruct == nil {
					a.diags.Error(e.Name.GetPos(), "'%s' 不是结构体类型", e.Name.Value)
				}
			} else {
				// 字段必须存在（未知字段不能静默忽略；重复字段由解析器报错），
				// 且字段值的类型必须与声明字段兼容（07_struct.md §3）。
				for name, val := range e.Fields {
					var fieldType *core.Type
					for _, f := range sym.Type.Fields {
						if f.Name == name {
							fieldType = f.Type
							break
						}
					}
					if fieldType == nil {
						a.diags.Error(e.GetPos(), "结构体 '%s' 没有字段 '%s'",
							sym.Type.Name, name)
						continue
					}
					// Big 字面量的推断类型与字段类型同为 i128 时下面的
					// 「类型不相等才检查」不会触发，必须按目标类型单独校验。
					if a.checkBigLiteralTarget(val, fieldType, val.GetPos()) {
						continue
					}
					if at := InferExprType(val, a.st); at != nil &&
						!at.Equals(fieldType) &&
						!a.isTypeCompatible(at, fieldType) &&
						!a.literalCompatHandled(val, fieldType, val.GetPos()) {
						a.diags.Error(val.GetPos(),
							"结构体 '%s' 字段 '%s' 类型不兼容: 期望 '%s'，得到 '%s'",
							sym.Type.Name, name, fieldType.String(), at.String())
					}
				}
			}
		}
		for _, val := range e.Fields {
			a.analyzeExpr(val)
			// 字段为变量 → 指针被存入结构体，转移所有权
			a.moveExprIfIdent(val)
		}
	case *parser.ClosureExpr:
		a.st.EnterScope("")
		a.closureScopes = append(a.closureScopes, a.st.current)
		// 借用/所有权状态在副本上分析：闭包局部变量（含同名遮蔽）不污染外层，
		// 捕获变量仍可见并可登记捕获借用。结束时由 EndClosure 定型局部变量。
		savedBCStates := a.bc.BeginClosure()
		for _, p := range e.Params {
			pt := core.I64Type
			if p.Type != nil {
				if t := ResolveTypeName(p.Type.Value, a.st); t != nil {
					pt = t
				}
			}
			a.st.Define(&Symbol{
				Name:    p.Name.Value,
				Kind:    SymVariable,
				Type:    pt,
				IsParam: true,
				Pos:     p.Name.GetPos(),
			})
			a.bc.RegisterVariable(p.Name.Value, p.Name.GetID(), p.Name.GetPos())
			if st := a.bc.GetVariableState(p.Name.Value); st != nil {
				// 闭包形参 = 调用方值的借用（15_generics §8：函数值调用
				// 不转移实参所有权）。不拥有/不释放；把它交给拥有型位置
				// 时翻译器按借用视图物化副本。
				st.BorrowedFromClosure = true
			}
		}
		// 闭包体内的形参按「借用视图变量」参与效果分析：内建写入/拥有型
		// 实参位置不把形参判成 move（翻译器在转移点复制）。
		savedBorrowedElem := a.borrowedElemVars
		a.borrowedElemVars = make(map[string]bool, len(savedBorrowedElem)+len(e.Params))
		for k, v := range savedBorrowedElem {
			a.borrowedElemVars[k] = v
		}
		for _, p := range e.Params {
			a.borrowedElemVars[p.Name.Value] = true
		}
		savedClosure := a.inClosureValue
		savedClosureLoop := a.loopDepth
		savedClosureScope := a.scopeDepth
		var closureMulti []*core.Type
		if len(e.ReturnTypes) > 1 {
			closureMulti = make([]*core.Type, len(e.ReturnTypes))
			for i, rt := range e.ReturnTypes {
				t := core.I64Type
				if resolved := ResolveTypeName(rt.Value, a.st); resolved != nil {
					t = resolved
				}
				closureMulti[i] = t
			}
		}
		a.closureMultiRetTypes = append(a.closureMultiRetTypes, closureMulti)
		a.inClosureValue = true
		a.loopDepth = 0
		a.scopeDepth = 1 // 闭包体也是隐式根 scope
		if e.Body != nil {
			a.analyzeBlock(e.Body)
		}
		a.borrowedElemVars = savedBorrowedElem
		a.closureMultiRetTypes = a.closureMultiRetTypes[:len(a.closureMultiRetTypes)-1]
		a.scopeDepth = savedClosureScope
		a.inClosureValue = savedClosure
		a.loopDepth = savedClosureLoop
		// 定型闭包局部变量并把捕获状态传播回外层。
		a.bc.EndClosure(savedBCStates, e.GetID(), e.GetPos())
		a.closureScopes = a.closureScopes[:len(a.closureScopes)-1]
		a.st.ExitScope()
	case *parser.SpawnExpr:
		a.analyzeSpawnExpr(e)
	case *parser.SuspendExpr:
		// expr!：挂起标记；被标记的调用必须是可能挂起的调用
		call, isCall := e.Value.(*parser.CallExpr)
		if !isCall {
			a.diags.Error(e.GetPos(), "挂起标记 '!' 只能用于调用表达式")
			a.analyzeExpr(e.Value)
			break
		}
		prevMarked := a.markedCall
		a.markedCall = call
		a.analyzeExpr(call)
		a.markedCall = prevMarked
		if !a.callMaySuspend(call) {
			a.diags.Error(e.GetPos(), "调用不会挂起，不能使用挂起标记 '!'")
		}
		// 持锁跨挂起点检测（08_并发生命周期模型 §6.2）
		a.checkHeldLocksAtSuspend(e.GetPos(), callName(call))
	case *parser.ScopeExpr:
		a.analyzeScopeExpr(e)
	case *parser.YieldExpr:
		a.analyzeExpr(e.Value)
		// y> 把值的所有权交给块值：标识符本身不再由块内作用域释放
		// （否则数组元素/字符串会在调用方继续使用前被释放）。
		a.moveExprIfIdent(e.Value)
	case *parser.AssignExpr:
		// 赋值是语句，不是表达式（运算符规范 §8）：值位置/链式赋值报错
		if !a.allowAssignExpr {
			a.diags.Error(e.GetPos(), "赋值只能作为独立语句使用（不能出现在表达式中）")
		}
		savedAllow := a.allowAssignExpr
		a.allowAssignExpr = false // 右侧/嵌套赋值不再允许
		// 赋值目标不算「使用」：已 move 的变量允许通过赋值重新初始化
		a.analyzeAssignTarget(e.Left)
		a.analyzeExpr(e.Right)
		// extern 全局变量赋值：只允许 extern mut（extern val 只读），
		// 且必须在 unsafe 块内（文档 §9.3）。
		if id, ok := e.Left.(*parser.Identifier); ok {
			if gi, isExtern := a.externVars[id.Value]; isExtern {
				a.requireExternVarWrite(e.GetPos(), id.Value, gi.IsMut)
			}
		}
		// 所有权分析：赋值可能触发 move
		a.analyzeAssignOwnership(e)
		a.allowAssignExpr = savedAllow
	case *parser.IfStmt:
		// if 表达式：与语句形式共用分支协议（Snapshot/Restore/Merge）。
		a.analyzeIfExprChain(e)
		a.checkIfExprHasElse(e)
	case *parser.SwitchStmt:
		// switch 表达式：与语句形式相同的分析（subject/case/分支作用域）
		a.analyzeSwitch(e, true)
	case *parser.MatchStmt:
		// match 表达式：分支用 y> 产出值；穷尽/模式检查与语句形式一致
		a.analyzeMatch(e, true)
	}
}

// checkPlatformProcessAPI 在移动端拒绝 os 的进程 API。
// 这些 API 在桌面映射 fork/exec/CreateProcess；iOS/HarmonyOS 没有等价
// 进程模型，Android 也受沙箱限制。不能让源码编译通过后再在运行期失败。
func (a *Analyzer) checkPlatformProcessAPI(e *parser.CallExpr) {
	if a.TargetOS != "ios" && a.TargetOS != "android" && a.TargetOS != "harmonyos" {
		return
	}
	alias := "os"
	if a.program != nil {
		for _, imp := range a.program.Imports {
			if imp.Path == "os" && imp.Alias != nil && imp.Alias.Value != "" {
				alias = imp.Alias.Value
			}
		}
	}
	parts, ok := dottedParts(e.Func)
	if !ok || len(parts) < 2 || parts[0] != alias {
		return
	}
	switch parts[len(parts)-1] {
	case "Exec", "ExecTimeout", "ExecCapture", "StartProcess", "StartProcessArgv":
		a.diags.Error(e.GetPos(),
			"目标平台 %s 不提供 os.%s（进程模型不可用；请改为应用内任务/服务或平台原生 API）",
			a.TargetOS, parts[len(parts)-1])
	}
}

// analyzeCallExpr 分析函数调用（参数数量和类型检查 + 借用追踪）
func (a *Analyzer) analyzeCallExpr(expr *parser.CallExpr) {
	a.checkPlatformProcessAPI(expr)
	// `Group::Tag(...)`：`::` 是**错误标签**语法，只能由声明了 `!Group` 的
	// 函数用 `r>` 返回，不接受参数。写成调用形式（带载荷枚举的误用，
	// 例如把 `Shape.Circle(3)` 写成 `Shape::Circle(3)`）时，解析器产出的是
	// `CallExpr{Func: ErrorTagExpr}`，此前没有任何检查拦住它 → 翻译器按
	// 「调用一个没有名字的函数」发射 `call void @(...)`，生成非法 LLVM IR
	// （用户看到的是「生成的 LLVM IR 无效（编译器缺陷）」，而不是自己的
	// 语法错误）。这里提前给出准确的诊断。
	//
	// 跨包形态 `pkg.Group::Tag(...)` 的被调方是 `InfixExpr{pkg, ., ErrorTagExpr}`
	// ——同一条误用，两种 AST 形态都必须拦住（只修一种会留下同样的非法 IR）。
	if group, tagName, ok := errorTagCallee(expr.Func); ok {
		a.diags.Error(expr.GetPos(),
			"'%s::%s' 是错误标签，不能当作函数调用；带载荷的枚举变体请用 '%s.%s(...)' 构造",
			group, tagName, group, tagName)
		for _, arg := range expr.Args {
			a.analyzeExpr(arg)
		}
		return
	}
	// 编译期契约 assume(cond)（08_array.md §3.1）：未声明同名函数时按内建处理。
	if a.checkAssumeCall(expr) {
		return
	}
	// 内建 Option 构造器：Option.Some(v) / Option.None（D303）
	if a.checkOptionCtorCall(expr) {
		return
	}
	// 枚举变体构造器：Shape.Circle(3)（D331）
	if a.checkEnumVariantCtorCall(expr) {
		return
	}
	// 多返回值函数只能出现在解包声明 `val a, b := f()` 中
	if expr != a.multiRetAllowed {
		if _, _, ok := a.multiReturnTypes(expr); ok {
			name := a.extractFuncName(expr)
			if name == "" {
				name = "f"
			}
			a.diags.Error(expr.GetPos(),
				"多返回值函数必须解包：val a, b := %s(...)", name)
		}
	}
	// 挂起效果强制：可能挂起的调用必须被 ! 标记（仅允许被标记的那一层调用）
	if a.callMaySuspend(expr) && a.markedCall != expr {
		a.diags.Error(expr.GetPos(), "调用可能挂起，请添加挂起标记 '!'")
	}

	// 一等函数值调用：arr[i](...) / obj.field(...)（元素/字段类型为函数）
	// 不做方法存在性检查；被调方签名未知，参数不转移所有权（安全方向）。
	if fnType := a.calleeFnValueType(expr.Func); fnType != nil {
		switch fe := expr.Func.(type) {
		case *parser.IndexExpr:
			a.analyzeExpr(fe.Left)
			a.analyzeExpr(fe.Index)
		case *parser.InfixExpr:
			a.analyzeExpr(fe.Left)
		case *parser.CallExpr:
			a.analyzeExpr(fe)
		}
		for _, arg := range expr.Args {
			a.analyzeExpr(arg)
		}
		if len(fnType.ParamTypes) != len(expr.Args) {
			a.diags.Error(expr.GetPos(), "函数值调用参数数量不匹配: 期望 %d 个参数, 得到 %d 个",
				len(fnType.ParamTypes), len(expr.Args))
		}
		return
	}

	// 被调标识符解析到遮蔽内部名（闭包变量/函数指针）时同步重写
	if id, ok := expr.Func.(*parser.Identifier); ok {
		if sym := a.st.Resolve(id.Value); sym != nil &&
			(sym.Kind == SymVariable || sym.Kind == SymConstant) &&
			sym.Name != "" && sym.Name != id.Value {
			id.Value = sym.Name
		}
	}

	// 类型别名 / 非关键字内建类型（byte、char）的转换：
	// Small(x) 与其底层类型转换等价（类型系统 §8）。别名按结构体符号登记。
	if id, ok := expr.Func.(*parser.Identifier); ok {
		dst := (*core.Type)(nil)
		if sym := a.st.Resolve(id.Value); sym != nil && sym.Kind == SymStruct &&
			sym.Type != nil && sym.Type.Kind != core.TypeStruct {
			dst = sym.Type
			a.checkTypeAccess(id.Value, id.GetPos())
		} else if sym == nil {
			if bt := core.ResolveTypeName(id.Value); bt != nil && bt.Kind != core.TypeVoid {
				dst = bt
			}
		}
		if dst != nil {
			if len(expr.Args) != 1 {
				a.diags.Error(expr.GetPos(), "类型 '%s' 的转换需要 1 个参数，得到 %d 个",
					id.Value, len(expr.Args))
				return
			}
			a.analyzeExpr(expr.Args[0])
			src := InferExprType(expr.Args[0], a.st)
			if src != nil && !(src.IsNumeric() && dst.IsNumeric()) {
				a.diags.Error(expr.GetPos(), "类型转换要求数值类型: 得到 '%s'，目标 '%s'",
					src.String(), dst.String())
			}
			return
		}
	}
	// 包限定别名转换：pkg.Small(x)
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if parts, ok := dottedParts(infix); ok && len(parts) >= 2 {
			name := strings.Join(parts, ".")
			if sym := a.st.Resolve(name); sym != nil && sym.Kind == SymStruct &&
				sym.Type != nil && sym.Type.Kind != core.TypeStruct {
				a.checkTypeAccess(name, infix.GetPos())
				if len(expr.Args) != 1 {
					a.diags.Error(expr.GetPos(), "类型 '%s' 的转换需要 1 个参数，得到 %d 个",
						name, len(expr.Args))
					return
				}
				a.analyzeExpr(expr.Args[0])
				src := InferExprType(expr.Args[0], a.st)
				if src != nil && !(src.IsNumeric() && sym.Type.IsNumeric()) {
					a.diags.Error(expr.GetPos(), "类型转换要求数值类型: 得到 '%s'，目标 '%s'",
						src.String(), sym.Type.String())
				}
				return
			}
		}
	}

	// 通道构造：chan.new(cap) / chan.new_spsc(cap)（元素类型来自 val 的 Chan<T> 注解）
	// new_spsc 声明「单发送者 + 单接收者」契约，运行时强制（违约 panic），
	// 换取位置推进免原子 RMW（见 docs/语言设计/并发/架构设计.md 与 rt_chan.inc）
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if left, lok := infix.Left.(*parser.Identifier); lok && left.Value == "chan" {
			if right, rok := infix.Right.(*parser.Identifier); rok &&
				(right.Value == "new" || right.Value == "new_spsc" || right.Value == "new_unbounded") {
				if len(expr.Args) != 1 {
					a.diags.Error(expr.GetPos(), "chan.%s 需要 1 个容量参数", right.Value)
					return
				}
				a.analyzeExpr(expr.Args[0])
				// 只有有界通道：容量必须 > 0（并发规范 §2.5）
				if lit, ok := expr.Args[0].(*parser.IntLit); ok && lit.Value <= 0 {
					a.diags.Error(expr.Args[0].GetPos(), "通道容量必须大于 0（有界通道）")
				}
				return
			}
		}
	}

	// mem.* 内存原语（文档 01_语法/19_unsafe.md §5）：全部只能在 unsafe 块内用。
	if prim, ok := memNamespaceCall(expr); ok {
		if a.analyzeMemPrimitive(expr, prim) {
			return
		}
	}

	// Task<T> / Chan<T> 内建方法（不走普通方法解析）
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			if recv := InferExprType(infix.Left, a.st); recv != nil {
				switch recv.Kind {
				case core.TypeTask:
					if len(expr.Args) == 0 && (right.Value == "wait" || right.Value == "cancel") {
						// Task 句柄 move-only：wait() 消耗句柄，之后再用（重复
						// wait/cancel、跨界传递）都是编译错误。运行时等待后任务
						// 对象即被释放，继续使用是 use-after-free。
						// 先分析接收者，再标记 move（避免把本次消耗误报为已移动）。
						a.analyzeExpr(infix.Left)
						if right.Value == "wait" {
							// 错误型任务的 wait()! 把错误交给当前函数：
							// 函数签名必须声明对应错误组（并发规范 §2.2/§3.5）；
							// 否则运行时会静默丢弃或 panic，必须编译期拒绝。
							a.checkTaskWaitError(infix.Left, expr.GetPos())
							if id, ok := infix.Left.(*parser.Identifier); ok {
								if st := a.bc.GetVariableState(id.Value); st == nil || st.Info.canMove() {
									a.bc.MoveVariableWithReason(id.Value, id.GetID(), id.GetPos(),
										"任务句柄已被 wait() 消费")
								}
							}
						}
						return
					}
				case core.TypeChan:
					switch right.Value {
					case "recv", "close", "clone":
						if len(expr.Args) == 0 {
							a.analyzeExpr(infix.Left)
							// recv/clone 需要元素类型（close 不需要）：无注解且
							// 尚未由 send 推断出来时，明确要求写 Chan<T>。
							if right.Value != "close" {
								a.requireChanElem(infix.Left, infix.Left.GetPos())
							}
							return
						}
					case "send":
						if len(expr.Args) == 1 {
							a.analyzeExpr(infix.Left)
							a.crossModifierAllowed++ // 通道发送是合法跨界位置
							a.analyzeExpr(expr.Args[0])
							a.crossModifierAllowed--
							// 裸移动类型实参：MAL §9.4 透明拷贝——翻译器先深拷贝
							// 再发送，源变量保持可用。显式 .move() 仍走零拷贝移交。
							if a.needsCrossModifier(expr.Args[0]) && crossModifierOf(expr.Args[0]) == "" {
								if a.markers != nil {
									a.markers.MarkImplicitChanCopy(expr.Args[0].GetID())
								}
							}
							// 无注解通道：以首个 send 的实参类型推断元素类型
							// （并发规范 §2.5），随后选择正确的元素描述符。
							if sym := a.pendingChanOf(infix.Left); sym != nil {
								if at := InferExprType(expr.Args[0], a.st); at != nil &&
									at.Kind != core.TypeVoid {
									a.resolveChanElem(sym, at)
									recv = sym.Type
								}
							}
							// 裸实参按「透明拷贝」处理：源变量不 move，仍可继续使用。
							// 显式 .move() 的所有权转移在跨界修饰符分析处处理。
							// 元素类型检查
							if recv.ElemType != nil {
								if !a.checkBigLiteralTarget(expr.Args[0], recv.ElemType, expr.Args[0].GetPos()) {
									if at := InferExprType(expr.Args[0], a.st); at != nil && !at.Equals(recv.ElemType) &&
										!a.isTypeCompatible(at, recv.ElemType) {
										// 未定型字面量按元素类型窄化（与数组 push/Map set 一致）：
										// Chan<int8> 发送 127 不应因字面量默认 int 而报错。
										if !a.literalCompatHandled(expr.Args[0], recv.ElemType, expr.Args[0].GetPos()) {
											a.diags.Error(expr.Args[0].GetPos(), "通道元素类型不匹配: 期望 '%s', 得到 '%s'",
												recv.ElemType.String(), at.String())
										}
									}
								}
							}
							return
						}
					}
				case core.TypeShared:
					// Shared<T>.get()：只读读取标量（结构体字段走自动解引用，
					// 容器不提供读取形式）。
					if right.Value == "get" && len(expr.Args) == 0 {
						a.analyzeExpr(infix.Left)
						if recv.ElemType != nil && !isSharedScalar(recv.ElemType) {
							a.diags.Error(expr.GetPos(),
								"Shared<%s> 不能使用 .get()（只支持标量读取；结构体字段可直接访问）",
								recv.ElemType.String())
						}
						return
					}
				case core.TypePtr:
					// 裸指针方法（文档 01_语法/19_unsafe.md §4）。
					// 除 isNull 外全部是危险操作：必须写在 unsafe 块内。
					// `p.cast<int64>()` 的显式类型实参被解析器并入方法名，
					// 这里拆回基础名 + expr.TypeArgs（翻译器据此决定读写宽度）。
					if base, targs, has := splitGenericTypeName(right.Value); has && base == "cast" {
						right.Value = base
						expr.TypeArgs = targs
					}
					if handled := a.analyzePtrMethod(expr, infix, right.Value, recv); handled {
						return
					}
				}
			}
		}
	}

	// 跨边界修饰符：.move() / .clone() / .share()
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			switch right.Value {
			case "move", "clone", "share":
				recvType := InferExprType(infix.Left, a.st)
				a.analyzeExpr(infix.Left)
				// 修饰符只能出现在跨界实参或显式赋值转移点（规范 §2.4）；
				// Chan 的 .clone() 是句柄共享操作，不受此限。
				isChanHandleOp := recvType != nil && recvType.Kind == core.TypeChan
				// 用户 `fn clone(self)` 是类型自己的克隆方法（规范 §4.5），
				// 不是跨界修饰符，位置不受限。
				isUserClone := right.Value == "clone" && recvType != nil &&
					recvType.Kind == core.TypeStruct && a.structCloner(descKeyOf(recvType)) != ""
				// recvType 为 nil：类型尚未解析（如包内 impl 早于字段类型回填），
				// 无法区分用户 clone 与内置修饰符，不做位置判定。
				if recvType != nil && !isChanHandleOp && !isUserClone && a.crossModifierAllowed == 0 &&
					right.Value != "clone" {
					a.diags.Error(expr.GetPos(),
						"跨界修饰符 .%s() 只能用于 spawn 实参、通道发送实参或显式赋值转移点", right.Value)
				}
				// 带用户析构的类型上的 .clone()（用户 fn clone）：返回值本体是
				// 调用方 arena 帧中的结构体 → 给调用节点打 OwnInCalleeRegion 标记，
				// 跨边界（spawn/通道）时翻译器据此克隆到堆，任务侧再按析构释放。
				if right.Value == "clone" && recvType != nil && recvType.Kind == core.TypeStruct &&
					a.structDropper(descKeyOf(recvType)) != "" && a.structCloner(descKeyOf(recvType)) != "" {
					m := a.markers.GetOrCreate(expr.GetID())
					m.Ownership = OwnInCalleeRegion
					m.OwnershipSet = true
					m.DropType = a.dropTypeOf(recvType)
					m.FuncName = a.currentFunc
				}
				if recvType != nil && recvType.Kind == core.TypeTask && right.Value == "clone" {
					a.diags.Error(expr.GetPos(), "Task 句柄是 move-only，不能 clone")
				}
				if right.Value == "share" && recvType != nil && recvType.Kind == core.TypeChan {
					a.diags.Error(expr.GetPos(), "Chan 句柄不能 share（请使用 clone）")
				}
				// .share() 包装成 Shared<T>：Shared 负载按单字存取，128 位装不下。
				if right.Value == "share" && recvType != nil && recvType.IsInteger() &&
					(recvType.Kind == core.TypeI128 || recvType.Kind == core.TypeU128) {
					a.diags.Error(expr.GetPos(),
						"Shared元素类型不能是 128 位整数（Shared 负载按单字存取，装不下 128 位）")
				}
				if right.Value != "clone" {
					if id, ok := infix.Left.(*parser.Identifier); ok {
						// .move()/.share() 都消费源值：字符串虽然是 ARC 引用
						// （普通赋值/传参只是增加引用），但跨任务/通道转移或
						// 包装为 Shared<T> 后源变量不再持有所有权，必须标记
						// moved 让作用域结束跳过释放（否则与任务/Shared 双释放）。
						if recvType != nil && (isCrossValueType(recvType) || a.isMoveType(recvType)) {
							if st := a.bc.GetVariableState(id.Value); st == nil || st.Info.canMove() {
								a.bc.MoveVariable(id.Value, id.GetID(), id.GetPos())
							}
						}
					} else if field, owner, ok := fieldOfReceiver(infix.Left); ok {
						// `s.a.move()` / `s.a.share()`：只移动**字段**，宿主仍可用。
						// 这是 InitPartiallyMoved 的唯一合法来源——Nsoar 的
						// `obj.field` 默认是借用视图（05_内存管理 §5），
						// 只有显式 .move()/.share() 才真正把字段所有权交出去。
						// 登记后 `s.a` 不可再读，`s.b` 仍然可用；全部字段移走时
						// 整体退化为 OwnMoved。
						a.bc.MoveField(owner.Value, field, infix.Left.GetPos())
					}
				}
				return
			}
		}
	}

	// 方法/内置方法调用的接收者表达式（此前未分析：遮蔽重写与未定义检查会漏）
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		// 包限定调用（fmt.X）与类型静态方法（Type.m）的左侧不是变量
		skip := false
		if id, ok := infix.Left.(*parser.Identifier); ok {
			if sym := a.st.Resolve(id.Value); sym != nil &&
				(sym.Kind == SymPackage || sym.Kind == SymStruct || sym.Kind == SymEnum) {
				skip = true
			}
		}
		if !skip {
			// 方法接收者是借用视图的合法读取位置；但已知的变更方法
			// 仍不能在 V2 阶段写穿宿主。
			if id, ok := infix.Left.(*parser.Identifier); ok {
				if st := a.bc.GetVariableState(id.Value); st != nil && st.BorrowView {
					if right, ok := infix.Right.(*parser.Identifier); ok {
						switch right.Value {
						case "push", "pop", "remove", "clear", "set", "del", "append":
							a.diags.Error(expr.GetPos(),
								"借用视图 '%s' 不能调用变更方法 '%s'；请使用 .clone() 获得独立副本",
								id.Value, right.Value)
						default:
							// 用户方法的接收者可变（self mut）同样会写穿宿主。
							if rt := InferExprType(infix.Left, a.st); rt != nil {
								if entry := a.fnAsts[methodKeyOf(rt, right.Value)]; entry != nil &&
									entry.stmt != nil && entry.stmt.Receiver != nil && entry.stmt.Receiver.IsMut {
									a.diags.Error(expr.GetPos(),
										"借用视图 '%s' 不能调用可变方法 '%s'；请使用 .clone() 获得独立副本",
										id.Value, right.Value)
								}
							}
						}
					}
				}
			}
			a.analyzeExpr(infix.Left)
		}
	}

	// 提取函数名并检查 __ 函数访问控制
	funcName := a.extractFuncName(expr)
	if funcName != "" {
		a.checkIntrinsicAccess(funcName, expr.GetPos())
	}
	// 运行期实参的效果查询名（只读 / mut 参数）。
	//
	// extractFuncName 对 `obj.method(args)` 返回的是**接收者表达式名 + 方法名**
	// （变量名拼方法名，如 `m.eq`），而形参效果表按「类型.方法」（`Point.eq`）
	// 登记。用错名字查不到效果 → 只读形参被当成移动、`mut` 形参被当成移动，
	// 表现为「同一个结构体传两次就报所有权已转移」「方法里的 mut 参数不写回」。
	// 这里按接收者的推断类型还原成登记名（链式接收者也能取到具体类型）。
	effectName := funcName
	if effectName != "" {
		if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
			if right, ok := infix.Right.(*parser.Identifier); ok {
				if recv := InferExprType(infix.Left, a.st); recv != nil &&
					(recv.Kind == core.TypeStruct || recv.Kind == core.TypeEnum) && recv.Name != "" {
					effectName = methodKeyOf(recv, right.Value)
				}
			}
		}
	}
	// 显式类型实参的泛型调用 `idm<i64>(a)`：extractFuncName 拿到的是带
	// `<i64>` 的名字，而形参效果表按**泛型定义名**（`idm`）登记。不归一化
	// 会让效果查询落空 → 只读形参被当成移动（调用方 move 掉实参、被调方却
	// 按借用处理 → 实参本体无人释放，S8-A 实测 combo/24 泄漏枚举本体）。
	if base, _, has := splitGenericTypeName(effectName); has {
		if a.callGenericAst(base) != nil {
			effectName = base
		}
	}
	// 函数值/间接调用（`f(x)` 的 f 是变量/形参/字段，`(fn(){...})(x)`）：
	// 目标不可静态确定 → 翻译器按**借用**传实参（15_generics §8），
	// 调用方保持所有权、作用域结束照常 drop。语义层若按「会修改参数」把
	// 实参 move 掉，调用方就不再 drop，而被调方按借用也不释放 → 实参本体
	// 泄漏（S8-A 实测闭包形参用例 struct.new 令牌无归宿）。这里让实参走
	// 只读借用分支，与翻译器的间接调用约定对齐。
	indirectCallee := a.isIndirectFnCall(expr)
	// extern 函数调用（文档 01_语法/20_extern.md §3）：调用点无需标记，
	// 实参个数/类型按声明校验（声明即唯一签名来源）。
	// 仅对**普通调用/包限定调用**生效：方法调用 `obj.method()`（点号根是实例
	// 而非包）不在此列——否则实例方法名恰好与某包 extern（如 `exit`）同名时，
	// 会被误判为 extern 调用（实测 `self.st.exit()` 撞 os 的 extern exit）。
	if isExternalCallSite(a, expr) {
		a.checkExternCall(expr, funcName)
	}

	// 显式类型实参：`identity<int>(...)`（规范 §3.4/§4.1）。
	// 归一化为基础函数名 + CallExpr.TypeArgs，供参数检查/翻译器单态化使用。
	if id, ok := expr.Func.(*parser.Identifier); ok {
		if base, typeArgs, has := splitGenericTypeName(id.Value); has {
			if a.callGenericAst(base) != nil {
				id.Value = base
				expr.TypeArgs = typeArgs
				funcName = base
			}
		}
	}
	// 泛型调用的类型实参推断与一致性检查（规范 §4/§9）。
	// 按**调用点短名**解析泛型声明：包内调用点的登记键是限定名（见 callAstForName）。
	if entry := a.callGenericAst(funcName); entry != nil {
		if !a.genericCallChecked[expr.GetID()] {
			a.genericCallChecked[expr.GetID()] = true
			a.checkGenericCallInference(expr, entry)
		}
	}

	// 分析参数并追踪借用
	// 调用点借用的变量（调用结束后释放，防止作用域结束误报）。
	// 必须记录**借用种类**：mut 参数登记的是 BorrowMutable，若释放时硬编码
	// BorrowImmutable，UnborrowVariable 找不到匹配项 → 借用永不释放 →
	// 第二次调用同一个变量会误报「已经被借用」（实测）。
	type pendingBorrow struct {
		name string
		kind BorrowKind
	}
	var borrowed []pendingBorrow
	// 效果表下标基准：方法的 flags 为接收者前置一格（与翻译器调用点一致），
	// 而 expr.Args 不含接收者 → 方法调用整体右移一位。
	// 此前两侧都用「不含接收者」的下标，与翻译器不一致，导致方法里的
	// `mut` 形参在调用点被当作普通形参传值（被调方签名是 T*）→ 段错误。
	argOffset := 0
	if effectName != funcName {
		argOffset = 1 // effectName 被还原成「类型.方法」→ 是方法调用
	}
	for i, arg := range expr.Args {
		pi := i + argOffset
		// 只读形参接收借用视图是安全的：被调方不写、不转移、不逃逸
		// （§9.1 借用读取）。其它形参位置仍按逃逸处理。
		viewArgAllowed := a.isReadOnlyParam(effectName, pi)
		if viewArgAllowed {
		}
		a.analyzeExpr(arg)
		if viewArgAllowed {
		}
		// 函数值实参不承载挂起效果（`fn()` 类型没有 `!`）：把**可能挂起**的
		// 具名函数作为 `fn(...)` 形参的实参传入，后续间接调用时挂起无法被
		// 编译器追踪（D378：states 后端会生成未定义 `_dyn` 符号）。赋值点
		// 拒绝，给出明确诊断。与 val 初始化处的检查一致。
		if fnParam := a.fnParamTypeAt(funcName, pi); fnParam != "" && strings.HasPrefix(fnParam, "fn") {
			if fname, ok := a.suspendFuncValueCallee(arg); ok && a.fnMaySuspend(fname) {
				a.diags.Error(arg.GetPos(),
					"函数 '%s' 可能挂起，不能作为函数值实参传入（函数值类型没有挂起效果，间接调用无法追踪挂起；请改为直接调用或 spawn）",
					fname)
			}
		}
		// mut 参数（D309）实参必须是**可写左值**：变量、结构体字段、数组元素、
		// 全局变量。字面量 / 调用结果 / Map 元素没有稳定存储位置，编译器无法
		// 交出槽地址——不发这条诊断，翻译器只能退回「传值」，被调方会把值当
		// 指针写（段错误）或静默丢弃修改。规范明确禁止（05_内存管理 §2.4）。
		// arg 可能是 typed-nil（接口非 nil、底层指针为 nil，例如 builder 里
		// 条件性构造的 Identifier）。先按具体类型取非 nil 值再调用——
		// 直接 arg.GetPos() 会解引用 nil 指针 panic（实测编译 src-nsoar
		// 自身时崩溃在这一点）。
		if a.IsMutParam(effectName, pi) {
			if id, ok := arg.(*parser.Identifier); ok && id != nil {
				a.checkClosureCaptureMutation(arg, id.GetPos())
			}
		}
		if a.IsMutParam(effectName, pi) && !a.isMutArgLValue(arg) {
			pos := expr.GetPos()
			// 尽量用实参自身的位置（更精确）；typed-nil 或取不到时退回调用的位置。
			if arg != nil {
				if p := safeExprPos(arg); p.File != "" || p.Line > 0 {
					pos = p
				}
			}
			a.diags.Error(pos,
				"可变借用参数需要可写左值实参（变量、结构体字段、数组元素或全局变量），"+
					"字面量/调用结果/Map 元素没有存储位置")
		}
		// 字段访问实参传给 extern 的 take 形参（`fclose(h.f)`）：该字段的
		// extern 句柄已被消耗 → 清掉宿主变量的 ExternHandle 泄漏义务
		// （宿主 struct 本身的 desc 释放不了句柄，见 20_extern.md §11.3）。
		if a.externTakeParam(funcName, pi) {
			if field, owner, ok := fieldOfReceiver(arg); ok && owner != nil {
				_ = field
				if st := a.bc.GetVariableState(owner.Value); st != nil && st.AllocNodeID != core.InvalidNodeID {
					if m := a.markers.Get(st.AllocNodeID); m != nil {
						m.ExternHandle = false
					}
				}
			}
		}
		// extern 的「C 会写它」形参（`[]u8` 字节缓冲 / `extern struct` 结构体）：
		// 实参必须是**可写变量**（`val mut`）——C 拿到的是数据指针、会就地写；
		// 让不可变的 `val` 被写穿会违背 Nsoar 的不可变语义（文档 20_extern.md
		// §13/§16）。只做语义检查，不改 ABI。
		if a.externWritesThroughParam(funcName, pi) {
			if id, ok := arg.(*parser.Identifier); ok {
				if sym := a.st.Resolve(id.Value); sym != nil && !sym.IsParam &&
					(sym.Kind == SymConstant || (sym.Kind == SymVariable && !sym.IsMut)) {
					a.diags.Error(id.GetPos(),
						"C 会通过指针写这个实参（%s 形参给的是数据指针）；请把它声明为可写变量（val mut）", "extern")
				}
			}
		}
		// 如果参数是变量，检查是否需要借用
		if id, ok := arg.(*parser.Identifier); ok {
			if sym := a.st.Resolve(id.Value); sym != nil {
				argType := InferExprType(arg, a.st)
				// mut 参数（D309）：按引用传递，实参必须是**可写变量**
				// （`val mut x` 或可变参数）。`val x` 是常量，不能借出去改。
				if a.IsMutParam(effectName, pi) && !sym.IsParam &&
					(sym.Kind == SymConstant || (sym.Kind == SymVariable && !sym.IsMut)) {
					a.diags.Error(id.GetPos(),
						"可变借用参数需要可写变量实参（请把 '%s' 声明为 val mut）", id.Value)
				}
				if argType != nil && a.isMoveType(argType) {
					if a.IsMutParam(effectName, pi) {
						// mut 参数是**可变借用**（D309）：按引用传递，所有权仍在
						// 调用方，调用后源变量照常可用（且能看到修改）。
						// 必须登记为可变借用——否则闭包捕获/嵌套调用期间的
						// 并发修改会绕过借用规则。
						a.bc.BorrowVariable(id.Value, BorrowMutable, id.GetID(), id.GetPos(), funcName)
						borrowed = append(borrowed, pendingBorrow{id.Value, BorrowMutable})
						// **可变借用实参必须离开 arena**：被调方可能 push/set
						// 扩容，新数据段会分配到被调方自己的 region（它有独立
						// 的 region_mark），返回时 `region_release` 回滚 →
						// 调用方数组悬垂（实测自举 semdiff 17-32 个元素跨扩容
						// 点崩溃）。线性所有权要求数据段唯一归属：要么 region
						// 回收、要么 drop 释放，跨归属边界必然出问题。
						//
						// 这里只改**分配位置**（堆/静态），不影响所有权与释放。
						a.bc.MarkEscapesToContainer(id.Value, id.GetPos())
					} else if a.isReadOnlyParam(effectName, pi) || a.isFnParamCallee(funcName) || indirectCallee {
						// 只读参数：调用不转移所有权，调用后变量仍可使用
						// （后续可升级为带生命周期的精确借用）
					} else if a.borrowedElemVars[id.Value] {
						// 借用视图（keys()/切片）传入变更函数：翻译器会深克隆后传入
						// （被调方就地修改/释放的是克隆副本），原视图所有权不变 → 不 move
					} else {
						// 非原始类型参数：转移所有权
						a.bc.MoveVariable(id.Value, id.GetID(), id.GetPos())
					}
				} else if argType == nil || !a.isPrimitiveType(argType) {
					// 非原始类型。
					//
					// 定长数组 [N]T 是值类型（赋值/传参复制，源保持可用），
					// 函数值/指针等也按值处理——它们都走借用分支。
					//
					// **结构体**（07_struct.md §5）：会修改的传参视为移动，
					// 即使纯标量结构体（Point { x i64 }）也不例外（struct/32）。
					// 所以只有结构体走「修改即 move」路径。
					if argType.Kind == core.TypeStruct && !a.IsMutParam(effectName, pi) &&
						!a.isReadOnlyParam(effectName, pi) && !a.isFnParamCallee(funcName) &&
						!indirectCallee &&
						!a.borrowedElemVars[id.Value] {
						// 内建容器写入（数组 push / Map set）的值实参：纯值结构体
						// 是**按值复制进容器**（08_array §8：实参不转移所有权，
						// `xs.push(p)` 后 p 仍可读写）。翻译器用 InlineCopy 复制，
						// 源保持所有权 → 这里不能 move（否则源的本体无人释放）。
						if a.isBuiltinContainerWriteValue(expr) && !a.isMoveType(argType) {
							// 保持所有权；下面的 MarkEscapesToContainer 仍生效
						} else {
							// 会修改参数：转移所有权
							a.bc.MoveVariable(id.Value, id.GetID(), id.GetPos())
						}
					} else {
						// 借用（含 mut 借用、只读参数、定长数组等值类型）
						if a.IsMutParam(effectName, pi) {
							a.bc.BorrowVariable(id.Value, BorrowMutable, id.GetID(), id.GetPos(), funcName)
							borrowed = append(borrowed, pendingBorrow{id.Value, BorrowMutable})
						} else if !a.borrowedElemVars[id.Value] {
							a.bc.BorrowVariable(id.Value, BorrowImmutable, id.GetID(), id.GetPos(), funcName)
							borrowed = append(borrowed, pendingBorrow{id.Value, BorrowImmutable})
						}
					}
					// **值类型结构体实参必须堆分配**（逃逸到被调方）。
					//
					// 值类型结构体（字段全为标量）在 `finalizeOwned` 里被判成
					// `AllocStack`：本体落在当前帧的 alloca 上，作用域结束时
					// 不 free（`NeedDrop=false`）。局部使用完全正确。
					//
					// 但传参会把**栈地址**交出去：被调方若把它 push 进容器
					// （`arr.push(inst)`）或写进自己的字段，容器/字段就持有了
					// 一个随本帧返回而失效的栈指针。实测
					// `regexp.insertPlus` 里 `val mut sp := Inst{...}` 传给
					// `insertInstAt(..., inst Inst)`，后者 `p.prog.push(inst)`
					// → `prog` 数组里存的是 insertPlus 的栈槽地址，返回后
					// `prog[1]` 读到的是复用的栈内容（`op=0 cls=4` 之类的垃圾），
					// NFA 解释器随之失效。
					//
					// 这里按「实参逃逸」保守处理：本体改堆分配。值语义不变
					// （本体位置是编译器的推导细节，用户不可见），只是不再
					// 依赖当前帧的生存期。
					a.bc.MarkEscapesToContainer(id.Value, id.GetPos())
				}
			}
		}
	}
	// 调用结束 → 释放调用点借用（借用生命周期 = 调用本身）
	for _, b := range borrowed {
		a.bc.UnborrowVariable(b.name, b.kind, expr.GetPos())
	}

	// 获取函数类型信息
	var funcType *core.Type
	isFuncPtrVar := false     // 函数指针变量（fn 类型的参数/变量），参数检查不可靠
	implicitReceiver := false // 结构体方法调用：接收者作为隐式首实参
	if id, ok := expr.Func.(*parser.Identifier); ok {
		// 变量（函数指针/闭包）或普通函数
		if sym := a.st.Resolve(id.Value); sym != nil && sym.Type != nil {
			funcType = sym.Type
			isFuncPtrVar = sym.Kind == SymVariable
		}
	} else if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if left, ok := infix.Left.(*parser.Identifier); ok {
			if right, ok := infix.Right.(*parser.Identifier); ok {
				leftSym := a.st.Resolve(left.Value)
				if leftSym != nil && leftSym.Kind == SymPackage {
					// 包限定调用: pkg.Func()
					fullName := left.Value + "." + right.Value
					if sym := a.st.Resolve(fullName); sym != nil {
						// 跨包只能访问全局导出（PascalCase）符号
						if sym.ExportLevel != core.ExportAll {
							a.diags.Error(expr.GetPos(),
								"不能访问包 '%s' 的非导出符号 '%s'（只允许 PascalCase 全局导出）",
								left.Value, right.Value)
						}
						if sym.Type != nil {
							funcType = sym.Type
						}
					}
				} else if leftSym != nil && leftSym.Type != nil &&
					(leftSym.Type.Kind == core.TypeStruct || leftSym.Type.Kind == core.TypeEnum) {
					// 方法调用: instance.method() 或静态调用: Type.method()
					methodName := methodKeyOf(leftSym.Type, right.Value)
					if sym := a.st.Resolve(methodName); sym != nil && sym.Type != nil {
						expr.ResolvedFunc = methodName
						funcType = sym.Type
						// 左侧是「值」（变量/常量）时，接收者由 translator 作为隐式首实参
						// 传入；左侧是类型名（Point.new()）则为静态调用，实参全显式。
						// 形参表是否已含接收者取决于方法约定：
						//   fn self.Lock()（Receiver 风格）→ 形参表不含 self
						//   fn Lock(self)  （self 作首参）→ 形参表含 self
						// 只有后者需要在实参计数上补 1，否则 m.Lock() 会被误判缺参。
						if leftSym.Kind != SymStruct && leftSym.Kind != SymEnum &&
							leftSym.Kind != SymPackage {
							if entry, ok := a.fnAsts[methodName]; ok && entry.stmt != nil &&
								entry.stmt.Receiver == nil {
								implicitReceiver = true
							}
						}
					}
				}
			}
		}
	}

	// 可变方法接收者检查：obj.mutMethod() 要求 obj 可变（val mut）
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			// 持锁状态追踪（08_并发生命周期模型 §6.2）
			a.trackLockCall(infix.Left, right.Value)
			if recvType := InferExprType(infix.Left, a.st); recvType != nil &&
				recvType.Kind == core.TypeStruct {
				methodName := methodKeyOf(recvType, right.Value)
				if entry, ok := a.fnAsts[methodName]; ok && entry.stmt != nil &&
					entry.stmt.Receiver != nil && entry.stmt.Receiver.IsMut {
					a.checkMutReceiver(infix.Left, right.Value, expr.GetPos())
				}
			}
		}
	}

	// 数组变更方法（push/pop/remove）要求可变接收者：
	// `val a := [1]; a.push(2)` 是编译错误（数组元素默认不可变）。
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			if recvType := InferExprType(infix.Left, a.st); recvType != nil &&
				recvType.Kind == core.TypeMap {
				// Map 键类型须与声明一致（set/get/has/del 的键都是第 1 个实参）
				keyArg := -1
				switch right.Value {
				case "set":
					keyArg = 0
				case "get", "has", "del":
					keyArg = 0
				}
				if keyArg >= 0 && keyArg < len(expr.Args) {
					if kt := InferExprType(expr.Args[keyArg], a.st); kt != nil &&
						recvType.KeyType != nil &&
						!kt.Equals(recvType.KeyType) && !a.isTypeCompatible(kt, recvType.KeyType) &&
						!a.literalCompatHandled(expr.Args[keyArg], recvType.KeyType, expr.Args[keyArg].GetPos()) {
						a.diags.Error(expr.Args[keyArg].GetPos(),
							"Map 键类型不匹配: 期望 '%s', 得到 '%s'",
							recvType.KeyType.String(), kt.String())
					}
				}
				// Map 变更方法（set/del）同样要求可变的变量接收者
				switch right.Value {
				case "set", "del":
					a.checkMutCollectionReceiver(infix.Left, "Map "+right.Value+"()", expr.GetPos())
				}
				// set 的值类型必须与 Map 值类型一致
				if right.Value == "set" && len(expr.Args) == 2 && recvType.ValueType != nil {
					if !a.checkBigLiteralTarget(expr.Args[1], recvType.ValueType, expr.Args[1].GetPos()) {
						if at := InferExprType(expr.Args[1], a.st); at != nil &&
							!at.Equals(recvType.ValueType) && !a.isTypeCompatible(at, recvType.ValueType) &&
							!a.literalCompatHandled(expr.Args[1], recvType.ValueType, expr.Args[1].GetPos()) {
							a.diags.Error(expr.Args[1].GetPos(), "Map 值类型不匹配: 期望 '%s'，得到 '%s'",
								recvType.ValueType.String(), at.String())
						}
					}
				}
			}
			if recvType := InferExprType(infix.Left, a.st); recvType != nil &&
				recvType.Kind == core.TypeArray {
				switch right.Value {
				case "push", "pop", "remove", "reserve":
					if recvType.IsFixedArray() {
						a.diags.Error(expr.GetPos(),
							"定长数组 '%s' 不支持 %s()（长度固定）", recvType.String(), right.Value)
					} else {
						a.checkMutCollectionReceiver(infix.Left, "数组 "+right.Value+"()", expr.GetPos())
					}
				}
				// 元素类型检查：push 的值必须与元素类型一致
				if right.Value == "push" && len(expr.Args) == 1 && recvType.ElemType != nil {
					a.checkBigLiteralTarget(expr.Args[0], recvType.ElemType, expr.Args[0].GetPos())
					if at := InferExprType(expr.Args[0], a.st); at != nil &&
						!at.Equals(recvType.ElemType) && !a.isTypeCompatible(at, recvType.ElemType) &&
						!a.literalCompatHandled(expr.Args[0], recvType.ElemType, expr.Args[0].GetPos()) {
						a.diags.Error(expr.Args[0].GetPos(), "数组元素类型不匹配: 期望 '%s'，得到 '%s'",
							recvType.ElemType.String(), at.String())
					}
					// **逃逸标记**：被 push 的值若来自局部变量，该变量的本体
					// 会随容器一起活过当前栈帧 → 必须堆分配。
					// 缺这条时 `val mut sp := S{...}; xs.push(sp)` 会把 sp 的
					// **栈地址**存进容器：函数返回后栈槽复用，容器里读到的
					// 是别的值（实测两个元素都读到 50），或直接悬垂读。
					// 只标记裸标识符实参：`push(S{...})` 字面量本就走堆分配，
					// `push(f())` 的返回值由被调方决定。
					if id, ok := expr.Args[0].(*parser.Identifier); ok {
						a.bc.MarkEscapesToContainer(id.Value, expr.Args[0].GetPos())
					}
				}
			}
		}
	}

	// 内建类型上的未知方法（D311）：`s.length()` / `xs.size()` 这类写错的方法名
	// 此前会一路走到 codegen，生成 `alloca void` → 链接期报
	// 「void type only allowed for function results」，用户完全看不出是
	// 方法名拼错了。这里在语义层直接拒绝。
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			// 只处理「确定是内建方法调用」的情形：接收者是内建容器/字符串，
			// 且该名字既不是泛型函数（`x.toString()` 会解析到泛型 fmt.ToString）、
			// 也不是用户方法。任一命中就交给既有路径处理。
			//
			// **标量接收者**（i64/f64/bool/u8…）没有任何内建方法，也没有
			// 用户方法可言（用户方法只挂在结构体/枚举上）。`f().noSuchMethod()`
			// 此前因 isBuiltinContainerKind 不含标量而跳过检查，一路走到
			// codegen 生成非法 IR（「生成的 LLVM IR 无效」）。这里把标量也纳入。
			rt := InferExprType(infix.Left, a.st)
			isScalarRecv := rt != nil && (rt.IsNumeric() || rt.Kind == core.TypeBool)
			if rt != nil && (isBuiltinContainerKind(rt.Kind) || isScalarRecv) &&
				rt.Kind != core.TypeStruct && rt.Kind != core.TypeEnum {
				name := right.Value
				// 泛型函数（fmt.ToString 等）也以 `x.name()` 形态出现，必须放过。
				// fnAsts 的键是**大小写敏感**的规范名（`fmt.ToString`），而这里
				// 拿到的是调用点写的小写方法名 → 必须按后缀做大小写不敏感匹配。
				isGeneric := false
				lower := strings.ToLower(name)
				for k, e := range a.fnAsts {
					if e.stmt == nil || len(e.stmt.TypeParams) == 0 {
						continue
					}
					if i := strings.LastIndexByte(k, '.'); i >= 0 {
						if strings.ToLower(k[i+1:]) == lower {
							isGeneric = true
							break
						}
					}
				}
				_, isUserMethod := a.fnAsts[rt.String()+"."+name]
				if !isGeneric && !isUserMethod && builtinMethodType(rt, name) == nil {
					a.diags.Error(expr.GetPos(),
						"类型 '%s' 没有方法 '%s'（可用：%s）",
						rt.String(), name, builtinMethodList(rt))
				}
			}
		}
	}

	// 调用目标存在性检查（把链接期的 undefined symbol 提前到编译期）。
	// 类型名虽在符号表中有 Type，但不是可调用目标：类型别名转换已在上面
	// 单独处理，其余（结构体/枚举/非数值别名）必须在此拒绝。
	// mem.* 原语已由 analyzeMemPrimitive 校验，不是普通调用目标。
	if _, isMem := memNamespaceCall(expr); !isMem &&
		funcName != "" && (funcType == nil || funcType.Kind != core.TypeFunc) {
		a.checkCallTargetDefined(expr, funcName)
	}

	// 检查参数数量（函数指针变量的参数检查不可靠，跳过）
	if funcType != nil && funcType.Kind == core.TypeFunc && !isFuncPtrVar {
		// 泛型函数跳过参数检查（形参类型在单态化时确定）
		isGenericCall := a.callGenericAst(funcName) != nil
		if !isGenericCall {
			expectedParams := len(funcType.ParamTypes)
			actualArgs := len(expr.Args)
			if implicitReceiver {
				actualArgs++ // 方法调用：接收者是隐式首实参（见 translator 方法调用）
			}
			if expectedParams != actualArgs {
				a.diags.Error(expr.GetPos(), "函数调用参数数量不匹配: 期望 %d 个参数, 得到 %d 个", expectedParams, actualArgs)
			}

			// 检查参数类型（仅对已知类型的参数进行检查）
			// 方法调用：形参表首位是接收者，实参从形参第 1 位开始对应
			typeBase := 0
			if implicitReceiver {
				typeBase = 1
			}
			for i := 0; i < len(expr.Args) && typeBase+i < len(funcType.ParamTypes); i++ {
				argType := InferExprType(expr.Args[i], a.st)
				paramType := funcType.ParamTypes[typeBase+i]
				// 跨实参通道元素推断：`val ch := chan.new(4)` 的元素类型
				// 待定时，若作为实参传给声明了 `Chan<T>` 的形参，按形参
				// 确定元素类型（并发规范 §5.1 的第三种来源）。
				if paramType != nil && paramType.Kind == core.TypeChan &&
					paramType.ElemType != nil {
					if id, ok := expr.Args[i].(*parser.Identifier); ok {
						if sym := a.pendingChanOf(id); sym != nil {
							a.resolveChanElem(sym, paramType.ElemType)
							argType = sym.Type
						}
					}
				}
				if !a.checkBigLiteralTarget(expr.Args[i], paramType, expr.Args[i].GetPos()) &&
					argType != nil && !argType.Equals(paramType) {
					// 允许规范定义的隐式拓宽；字面量按形参类型解释
					if !a.isTypeCompatible(argType, paramType) &&
						!a.literalCompatHandled(expr.Args[i], paramType, expr.Args[i].GetPos()) {
						a.diags.Error(expr.Args[i].GetPos(), "参数 %d 类型不匹配: 期望 '%s', 得到 '%s'",
							i+1, paramType.String(), argType.String())
					}
				}
			}
		}
	}

	// 规范 §3.1/§4.2：所有返回 !XXX 的调用后面必须有 !>；
	// 未被 !> 消费时按 §4.3（0 信任原则）推导并与签名比对，直接报错。
	if !a.inErrorHandler && funcName != "" {
		if errType := a.calleeErrorType(funcName, expr); errType != "" {
			a.reportUnconsumedError(expr, errType)
		}
	}

	// keys()/values() 快照：结果数组拥有元素（键 retain / 值按结构描述深克隆）。
	// 标记调用节点的结构化数组描述，翻译器据此克隆每个值。
	// 此前为借用视图——Map 修改/释放后视图元素悬垂（违反铁律三）。
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok && (right.Value == "keys" || right.Value == "values") {
			if recvType := InferExprType(infix.Left, a.st); recvType != nil && recvType.Kind == core.TypeMap {
				// keys：[]K 的快照数组描述按**键类型**（整数键是值，
				// 不能按字符串 release）；values：[]V 同理。
				var elemT *core.Type
				if right.Value == "keys" && recvType.KeyType != nil {
					elemT = recvType.KeyType
				} else if right.Value == "values" && recvType.ValueType != nil {
					elemT = recvType.ValueType
				}
				m := a.markers.GetOrCreate(expr.GetID())
				if elemT != nil {
					m.DropType = &core.DropType{Kind: core.DescArray, FragID: -1,
						Elem: a.arrayElemDropType(elemT)}
				} else {
					m.DropType = &core.DropType{Kind: core.DescArray, FragID: -1,
						Elem: &core.DropType{Kind: core.DescString, FragID: -1}}
				}
			}
		}
	}

	// 区域继承调用的返回值：本体落在调用方 arena 帧（OwnInCalleeRegion）。
	// 给该 CallExpr 节点本身打标记（含完整 desc+@N 类型表）——
	// 内联使用（如 a.push(build(12))，无变量承载）时，translator 据此
	// 在所有权转移点自动晋升（深克隆到堆），容器持有独立所有权。
	// 用户代码零改动，运行时只是静态决定的函数调用。
	if funcName != "" && a.IsFuncInherited(funcName) {
		// 导入包的静态方法调用可能取不到 funcType（符号解析只到包级），
		// 退回按调用表达式推断返回类型——否则 OwnInCalleeRegion 标记缺失，
		// 把 arena 返回值写入容器/结构体字段时会 free arena 内存。
		retType := (*core.Type)(nil)
		if funcType != nil && funcType.Kind == core.TypeFunc {
			retType = funcType.ReturnType
		}
		if retType == nil {
			retType = InferExprType(expr, a.st)
		}
		if retType != nil {
			if m := a.markers.GetOrCreate(expr.GetID()); m != nil {
				if retType.Kind == core.TypeMap {
					// Map 一律分配在进程级静态 region（mapNew/mapNewRaw），
					// 不存在“调用方 arena 帧里的 Map 本体”，返回即把静态
					// 对象的所有权交给调用方。若标成 OwnInCalleeRegion，
					// 调用方会跳过 drop → 每次返回 Map 都永久泄漏。
					m.Ownership = OwnOnHeap
					m.OwnershipSet = true
					m.LocalAlloc = false
				} else {
					m.Ownership = OwnInCalleeRegion
					m.OwnershipSet = true
				}
				m.DropType = a.dropTypeOf(retType)
				m.VarName = "" // 非变量承载（内联调用结果）
			}
		}
	}
}

// taskDeclErrorType 回溯 `val t := spawn f()` 中 f 声明的错误类型。
// 任务来自参数/返回值/重新赋值时无法静态确定，返回 ""（运行时兜底）。
func (a *Analyzer) taskDeclErrorType(recv parser.Expr) string {
	id, ok := recv.(*parser.Identifier)
	if !ok || id.Value == "_" {
		return ""
	}
	sym := a.st.Resolve(id.Value)
	if sym == nil || sym.DeclVal == nil || sym.DeclIndex < 0 ||
		sym.DeclIndex >= len(sym.DeclVal.Values) {
		return ""
	}
	spawn, ok := sym.DeclVal.Values[sym.DeclIndex].(*parser.SpawnExpr)
	if !ok {
		return ""
	}
	call, ok := spawn.Call.(*parser.CallExpr)
	if !ok {
		return ""
	}
	name := a.extractFuncName(call)
	if name == "" {
		return ""
	}
	return a.calleeErrorType(name, call)
}

// checkTaskWaitError 校验错误型任务的 wait()! 由当前函数签名承接。
// 设计规范 §2.2：当前函数未声明对应 !E 时是编译错误。
func (a *Analyzer) checkTaskWaitError(recv parser.Expr, pos core.SourcePos) {
	// wait()! !> { ... } 已在本地消费错误，不要求函数签名声明该错误组。
	if a.inErrorHandler {
		return
	}
	errType := a.taskDeclErrorType(recv)
	if errType == "" || a.currentFunc == "" {
		return
	}
	var missing []string
	for _, one := range strings.Split(errType, "|") {
		if one != "" && !a.currentFnDeclaredErr[one] {
			missing = append(missing, one)
		}
	}
	if len(missing) == 0 {
		return
	}
	missingText := strings.Join(missing, " !")
	a.diags.Error(pos,
		"等待错误型任务需要当前函数声明错误类型：'!%s' 未在函数 '%s' 的签名中声明；请在签名中添加 '!%s'",
		missingText, a.currentFunc, missingText)
}

// pendingChanOf 返回接收者若为「元素类型待定」的通道变量。
// 无 Chan<T> 注解的 `val ch := chan.new(cap)` 在首个 send 之前处于待定状态
// （并发规范 ESC语法与语义.md §2.5：元素类型从使用处推断）。
func (a *Analyzer) pendingChanOf(expr parser.Expr) *Symbol {
	id, ok := expr.(*parser.Identifier)
	if !ok {
		return nil
	}
	sym := a.st.Resolve(id.Value)
	if sym == nil || sym.Type == nil || sym.Type.Kind != core.TypeChan || !sym.ChanPending {
		return nil
	}
	return sym
}

// resolveChanElem 用首个 send 的实参类型确定通道元素类型，并回填声明注解，
// 使翻译器在翻译该 val 声明时拿到 Chan<T>（进而选择正确的元素描述符）。
func (a *Analyzer) resolveChanElem(sym *Symbol, elem *core.Type) {
	if sym == nil || elem == nil {
		return
	}
	// 从首个 send 推断出的元素类型若是 128 位：通道消息槽装不下（8 字节），
	// 编译期拒绝（与注解路径一致，避免无注解时静默产出垃圾）。
	if elem.IsInteger() && (elem.Kind == core.TypeI128 || elem.Kind == core.TypeU128) {
		a.diags.Error(sym.Pos,
			"通道元素类型不能是 128 位整数（通道消息槽固定 8 字节，无法无损搬运；用 Task<T> 或改传其它类型）")
	}
	sym.Type = core.NewChanType(elem)
	sym.ChanPending = false
	if sym.DeclVal == nil || sym.DeclIndex < 0 || sym.DeclIndex >= len(sym.DeclVal.Names) {
		return
	}
	for len(sym.DeclVal.Types) <= sym.DeclIndex {
		sym.DeclVal.Types = append(sym.DeclVal.Types, nil)
	}
	sym.DeclVal.Types[sym.DeclIndex] = &parser.Identifier{
		Value: coreTypeCanonicalName(sym.Type),
	}
}

// requireChanElem 对「元素类型待定」的通道在使用处报错：无法从使用推断时
// 必须写 Chan<T> 注解（规范 §2.5 的有界通道构造）。
func (a *Analyzer) requireChanElem(expr parser.Expr, pos core.SourcePos) {
	if a.pendingChanOf(expr) != nil {
		a.diags.Error(pos,
			"无法推断通道元素类型，请在声明处写 'Chan<T>' 注解（或先 send 一个已确定类型的值）")
	}
}

// fnParamTypeAt 返回函数 funcName 第 pi 个形参的类型串（源码标签）；
// 找不到返回 ""。用于判定该形参是否为函数值类型（fn(...)）。
func (a *Analyzer) fnParamTypeAt(funcName string, pi int) string {
	if funcName == "" {
		return ""
	}
	entry := a.callAstForName(funcName)
	if entry == nil {
		for n, e := range a.fnAsts {
			if strings.HasSuffix(n, "."+funcName) {
				entry = e
				break
			}
		}
	}
	if entry == nil || entry.stmt == nil || pi < 0 || pi >= len(entry.stmt.Params) {
		return ""
	}
	p := entry.stmt.Params[pi]
	if p.Type == nil {
		return ""
	}
	return p.Type.Value
}

// safeExprPos 安全取任意表达式的位置。
//
// 直接调用 arg.GetPos() 在 typed-nil（接口非 nil、底层指针为 nil）上会
// 解引用空指针 panic——这类值出现在「构造 AST 时条件性留空」的场景
// （实测编译 src-nsoar 自身时崩溃）。这里按具体类型逐个判 nil。
func safeExprPos(e parser.Expr) core.SourcePos {
	switch x := e.(type) {
	case *parser.Identifier:
		if x != nil {
			return x.GetPos()
		}
	case *parser.IntLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.FloatLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.StringLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.BoolLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.NilLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.InfixExpr:
		if x != nil {
			return x.GetPos()
		}
	case *parser.PrefixExpr:
		if x != nil {
			return x.GetPos()
		}
	case *parser.CallExpr:
		if x != nil {
			return x.GetPos()
		}
	case *parser.IndexExpr:
		if x != nil {
			return x.GetPos()
		}
	case *parser.SliceExpr:
		if x != nil {
			return x.GetPos()
		}
	case *parser.ArrayLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.MapLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.StructLit:
		if x != nil {
			return x.GetPos()
		}
	case *parser.ClosureExpr:
		if x != nil {
			return x.GetPos()
		}
	case *parser.CastExpr:
		if x != nil {
			return x.GetPos()
		}
	case *parser.AssignExpr:
		if x != nil {
			return x.GetPos()
		}
	}
	return core.SourcePos{}
}

// isBuiltinContainerWriteValue 该调用是否是内建容器的**值写入方法**
// （数组 push / Map set / append）：其值实参按值复制进容器，源变量保持
// 所有权（08_array.md §8）。用于避免把纯值结构体的值实参错误地判为 move。
func (a *Analyzer) isBuiltinContainerWriteValue(call *parser.CallExpr) bool {
	if call == nil {
		return false
	}
	inf, ok := call.Func.(*parser.InfixExpr)
	if !ok || inf.Operator != "." {
		return false
	}
	id, ok := inf.Right.(*parser.Identifier)
	if !ok || id == nil {
		return false
	}
	switch id.Value {
	case "push", "set", "append":
	default:
		return false
	}
	rt := InferExprType(inf.Left, a.st)
	return rt != nil && (rt.Kind == core.TypeArray || rt.Kind == core.TypeMap)
}

// isIndirectFnCall 调用目标是否是**函数值**（间接调用：闭包变量/函数值
// 形参/闭包字面量），而不是可静态解析的直接函数/方法。
//
// 间接调用的实参按借用传递（15_generics §8，翻译器 disposeIndirectCallArgs
// 同口径）：调用不转移实参所有权，调用方作用域结束照常 drop。语义层若把
// 实参按「会修改参数」move 掉，调用方就不再 drop，而被调方按借用也不释放
// → 实参本体泄漏（S8-A 闭包形参用例 struct.new 令牌无归宿）。
func (a *Analyzer) isIndirectFnCall(call *parser.CallExpr) bool {
	if call == nil {
		return false
	}
	switch f := call.Func.(type) {
	case *parser.ClosureExpr:
		return true
	case *parser.Identifier:
		sym := a.st.Resolve(f.Value)
		if sym == nil {
			return false
		}
		if sym.Kind == SymFunction || sym.Kind == SymPackage {
			return false
		}
		if sym.IsParam {
			return sym.Type != nil && sym.Type.Kind == core.TypeFunc
		}
		if sym.Kind == SymVariable || sym.Kind == SymConstant {
			if t := InferExprType(f, a.st); t != nil && t.Kind == core.TypeFunc {
				return true
			}
		}
		return false
	}
	return false
}

// errorTagCallee 判断被调方是否是「错误标签」形态，返回组名与标签名。
//
// 两种 AST 形态都要覆盖：
//   - `Group::Tag(...)`        → Func 是 *parser.ErrorTagExpr；
//   - `pkg.Group::Tag(...)`    → Func 是 InfixExpr{pkg, ".", ErrorTagExpr}。
//
// 只认这两种：`Group::Tag` 本身是错误标签语法（不接受参数），写进调用形式
// 一定是用户把带载荷枚举的 `.` 写成了 `::`。
func errorTagCallee(fn parser.Expr) (group, tag string, ok bool) {
	switch f := fn.(type) {
	case *parser.ErrorTagExpr:
		if f.GroupName == nil || f.TagName == nil {
			return "", "", false
		}
		return f.GroupName.Value, f.TagName.Value, true
	case *parser.InfixExpr:
		if f.Operator != "." {
			return "", "", false
		}
		tagExpr, isTag := f.Right.(*parser.ErrorTagExpr)
		if !isTag || tagExpr.GroupName == nil || tagExpr.TagName == nil {
			return "", "", false
		}
		// 组名带上包前缀，诊断文本里直接显示用户写的完整形态。
		if left, isId := f.Left.(*parser.Identifier); isId {
			return left.Value + "." + tagExpr.GroupName.Value, tagExpr.TagName.Value, true
		}
		return tagExpr.GroupName.Value, tagExpr.TagName.Value, true
	}
	return "", "", false
}
