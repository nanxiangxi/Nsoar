package semantic

import (
	"Nsoar/constexpr"
	"Nsoar/core"
	"Nsoar/parser"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// isTypeCompatible 检查类型是否兼容（支持隐式转换）
//
// 规范 docs/语言文档/02_类型系统/README.md §5、§6：
//   - 整数可以拓宽为浮点数（任意整数 → float32/float64）
//   - 整数的拓宽只沿同符号族的路径：int8→int16→int32→int64→int128、
//     uint8→uint16→uint32→uint64→uint128；收窄与跨符号族都禁止
//   - 浮点只能 float32→float64 拓宽；浮点 → 整数禁止
func (a *Analyzer) isTypeCompatible(from, to *core.Type) bool {
	if from == nil || to == nil {
		return false
	}
	if from.Equals(to) {
		return true
	}

	// 函数类型：`fn(...)` 注解只保留参数个数与返回类型（参数类型在语法层
	// 被擦除为占位符），因此按「参数个数 + 返回类型」判定兼容。
	// 具名函数赋给函数值变量/实参时，实际签名与注解的参数类型无法逐位比较。
	if from.Kind == core.TypeFunc && to.Kind == core.TypeFunc {
		if len(from.ParamTypes) != len(to.ParamTypes) ||
			len(from.MultiReturns) != len(to.MultiReturns) {
			return false
		}
		if len(from.MultiReturns) > 0 {
			for i := range from.MultiReturns {
				if !from.MultiReturns[i].Equals(to.MultiReturns[i]) {
					return false
				}
			}
			return true
		}
		return from.ReturnType != nil && to.ReturnType != nil &&
			from.ReturnType.Equals(to.ReturnType)
	}

	// Option.None 的占位类型（D303）：元素类型待定，匹配任意 Option<X>。
	// 方向是单向的——真实 Option<X> 赋给 Option.None 占位变量不会出现
	// （占位只作为「来源」出现）。
	if isOptionPlaceholderType(from) && isOptionType(to) {
		return true
	}

	// 容器按元素/值类型递归判定：字面量数组/Map 的元素里可能出现
	// Option.None 这类「占位元素」（`[Option.Some(1), Option.None]`），
	// 整体类型于是被推断成 `[]Option_never`/`map[K]Option_never`。
	// 只要目标容器的元素/值类型按同一规则兼容，容器初始化就成立。
	if from.Kind == core.TypeArray && to.Kind == core.TypeArray {
		if from.FixedLen != to.FixedLen {
			return false
		}
		return a.isTypeCompatible(from.ElemType, to.ElemType)
	}
	if from.Kind == core.TypeMap && to.Kind == core.TypeMap {
		if from.KeyType == nil || to.KeyType == nil || !from.KeyType.Equals(to.KeyType) {
			return false
		}
		return a.isTypeCompatible(from.ValueType, to.ValueType)
	}

	if from.IsInteger() && to.IsFloat() {
		return true
	}
	if from.IsInteger() && to.IsInteger() {
		if from.IsSigned() != to.IsSigned() {
			return false
		}
		// TypeKind 中 I8<I16<I32<I64<I128、U8<U16<U32<U64<U128，
		// 序号更大即为更宽的类型。
		return from.Kind < to.Kind
	}
	if from.Kind == core.TypeF32 && to.Kind == core.TypeF64 {
		return true
	}

	return false
}

// literalIntValue 解析未定型整数字面量（含一元正负号）的编译期值。
func literalIntValue(expr parser.Expr) (int64, bool) {
	switch x := expr.(type) {
	case *parser.IntLit:
		return x.Value, true
	case *parser.PrefixExpr:
		if x.Operator == "+" {
			return literalIntValue(x.Right)
		}
		if x.Operator == "-" {
			if v, ok := literalIntValue(x.Right); ok {
				return -v, true
			}
		}
	}
	return 0, false
}

// intLiteralFits 判断整数字面量是否落在目标整数类型的可表示范围内。
// 无符号类型拒绝负值；超出 64/128 位正范围的检查由 parser 的字面量解析负责。
func intLiteralFits(v int64, target *core.Type) bool {
	switch target.Kind {
	case core.TypeI8:
		return v >= -128 && v <= 127
	case core.TypeI16:
		return v >= -32768 && v <= 32767
	case core.TypeI32:
		return v >= -2147483648 && v <= 2147483647
	case core.TypeI64, core.TypeI128:
		return true
	case core.TypeU8:
		return v >= 0 && v <= 255
	case core.TypeU16:
		return v >= 0 && v <= 65535
	case core.TypeU32:
		return v >= 0 && v <= 4294967295
	case core.TypeU64, core.TypeU128:
		return v >= 0
	}
	return false
}

// literalCompatible 判断表达式是否为可窄化到目标类型的未定型字面量。
// 返回值：isLiteral 表示表达式是字面量（可能带符号/嵌套容器）；ok 表示
// 所有字面量都在目标类型可表示范围内；超范围时返回首个违规值与目标类型。
// 数组/Map 字面量递归检查元素/值；空字面量视为全部可表示。
func literalCompatible(expr parser.Expr, target *core.Type) (isLiteral, ok bool, value int64, badTarget *core.Type) {
	if expr == nil || target == nil {
		return false, false, 0, nil
	}
	switch x := expr.(type) {
	case *parser.IntLit:
		if target.IsInteger() {
			return true, intLiteralFits(x.Value, target), x.Value, target
		}
		if target.IsFloat() {
			return true, true, x.Value, nil
		}
	case *parser.FloatLit:
		if target.IsFloat() {
			// 字面量按目标类型解释：f64 字面量给 f32 时超出 f32 范围是
			// 编译错误（显式 f32(...) 仍按 IEEE 舍入为 inf）。
			if !constexpr.FloatFits(x.Value, target) {
				return true, false, 0, target
			}
			return true, true, 0, nil
		}
	case *parser.PrefixExpr:
		if x.Operator == "-" || x.Operator == "+" {
			if v, isInt := literalIntValue(x); isInt {
				if target.IsInteger() {
					return true, intLiteralFits(v, target), v, target
				}
				if target.IsFloat() {
					return true, true, v, nil
				}
			}
			if fl, isFloat := x.Right.(*parser.FloatLit); isFloat && target.IsFloat() {
				val := fl.Value
				if x.Operator == "-" {
					val = -val
				}
				if !constexpr.FloatFits(val, target) {
					return true, false, 0, target
				}
				return true, true, 0, nil
			}
		}
	case *parser.ArrayLit:
		if target.Kind == core.TypeArray && target.ElemType != nil {
			if target.FixedLen > 0 && len(x.Elems) != target.FixedLen {
				return false, false, 0, nil
			}
			for _, elem := range x.Elems {
				eLit, eOK, eV, eBad := literalCompatible(elem, target.ElemType)
				if !eLit {
					return false, false, 0, nil
				}
				if !eOK {
					return true, false, eV, eBad
				}
			}
			return true, true, 0, nil
		}
	case *parser.MapLit:
		if target.Kind == core.TypeMap && target.ValueType != nil {
			for _, val := range x.Vals {
				vLit, vOK, vV, vBad := literalCompatible(val, target.ValueType)
				if !vLit {
					return false, false, 0, nil
				}
				if !vOK {
					return true, false, vV, vBad
				}
			}
			return true, true, 0, nil
		}
	}
	return false, false, 0, nil
}

// checkBigLiteralTarget 在**目标类型已知**的位置校验 Big 常量能否由
// target 表示。Big 常量的推断类型是 i128；当声明/目标类型也是 i128 时，
// 常规「类型不相等才检查」的分支会直接跳过（`val a := [2^127]`、
// `S { x: 2^127 }`），超宽常量会一路生成被 LLVM 截断的 IR。
// 返回 true 表示「这是 Big 常量且已按目标类型处理」，调用方跳过常规检查。
func (a *Analyzer) checkBigLiteralTarget(expr parser.Expr, target *core.Type, pos core.SourcePos) bool {
	if expr == nil || target == nil || !target.IsInteger() {
		return false
	}
	v, err := constexpr.Eval(expr, &globalConstEnv{a: a})
	if err != nil || v.Kind != constexpr.KindInt || v.Big == "" {
		return false
	}
	before := a.diags.Count()
	if _, err := constexpr.Convert(v, target, pos); err != nil && a.diags.Count() == before {
		var ce *constexpr.Error
		if errors.As(err, &ce) {
			a.diags.Error(ce.Pos, "%s", ce.Msg)
		} else {
			a.diags.Error(pos, "%v", err)
		}
	}
	return true
}

// literalCompatHandled 处理字面量的目标类型窄化：
// 是字面量且可表示 → 返回 true（调用方不再报类型不兼容）；
// 是字面量但越界 → 报错并返回 true（避免再报重复的泛化错误）；
// 不是字面量 → 返回 false（调用方按常规类型兼容诊断）。
func (a *Analyzer) literalCompatHandled(expr parser.Expr, target *core.Type, pos core.SourcePos) bool {
	// 定长数组 [N]T 的值构造：数组字面量必须恰好 N 个元素，
	// 且每个元素与元素类型兼容（元素字面量仍按元素类型窄化）。
	// 这一层单独处理是为了给出长度/元素位置的明确诊断。
	if target != nil && target.IsFixedArray() {
		al, isArr := expr.(*parser.ArrayLit)
		if !isArr {
			return false
		}
		if len(al.Elems) != target.FixedLen {
			a.diags.Error(pos,
				"定长数组 '%s' 需要 %d 个元素，字面量提供了 %d 个",
				target.String(), target.FixedLen, len(al.Elems))
			return true
		}
		for _, elem := range al.Elems {
			et := InferExprType(elem, a.st)
			if et != nil && !et.Equals(target.ElemType) &&
				!a.isTypeCompatible(et, target.ElemType) &&
				!a.literalCompatHandled(elem, target.ElemType, elem.GetPos()) {
				a.diags.Error(elem.GetPos(),
					"定长数组元素类型不匹配: 期望 '%s'，得到 '%s'",
					target.ElemType.String(), et.String())
			}
		}
		return true
	}
	isLit, ok, value, badTarget := literalCompatible(expr, target)
	if !isLit {
		// 数组/Map 字面量的元素/值可以是常量表达式（B）：
		// `val xs []i8 = [10 + 5, 20 * 2]`、`{"a": 7 + 8}`。
		// 递归按目标元素/值类型检查；任一元素不是常量表达式则整体退回常规
		// 类型兼容诊断。
		if a.constantCompositeHandled(expr, target) {
			return true
		}
		// B（常量表达式窄化）：目标类型是数值时，纯编译期常量表达式也按
		// 目标类型检查可表示性。字面量路径保持上面的精确诊断；这里覆盖
		// `val x i8 = 50 + 50`、结构体字段、实参、返回值等。
		//
		// 只接受 constexpr.Eval 能求值的表达式：含局部变量/函数调用/运行时
		// 值时会返回错误，继续走常规类型兼容诊断，不误判。
		if target != nil && target.IsNumeric() {
			if v, err := constexpr.Eval(expr, &globalConstEnv{a: a}); err == nil &&
				(v.Kind == constexpr.KindInt || v.Kind == constexpr.KindFloat) {
				// 移位位数按**目标类型位宽**再检查：`val x i8 = 1 << 8`
				// 的左操作数推断为 i64（8 < 64 不触发常规检查），但在 i8
				// 上下文中 8 已越界。n >= 左操作数位宽的情况已由常规检查报过。
				if v.Kind == constexpr.KindInt && v.Big == "" && target.IsInteger() {
					if inf, ok := expr.(*parser.InfixExpr); ok && (inf.Operator == "<<" || inf.Operator == ">>") {
						if n, ok := integerLiteralValue(inf.Right); ok {
							tw := int64(integerTypeBits(target))
							lw := int64(integerTypeBits(InferExprType(inf.Left, a.st)))
							if tw > 0 && (n < 0 || n >= tw) && (n < 0 || lw == 0 || n < lw) {
								if n < 0 {
									a.diags.Error(inf.Right.GetPos(), "移位位数为负")
								} else {
									a.diags.Error(inf.Right.GetPos(), "移位位数越界（'%s' 位宽 %d）",
										target.String(), tw)
								}
								return true
							}
						}
					}
					// 规范 11_operators.md：位运算与移位按**声明位宽**回绕，
					// 不是常量溢出。`val x i8 = 1 << 7` 应得到 -128，
					// `val y i8 = 0x7F | 0x80` 应得到 -1。
					if constexpr.IsBitwiseOrShiftExpr(expr) {
						v = constexpr.WrapToType(v, target)
					}
				}
				if _, err := constexpr.Convert(v, target, expr.GetPos()); err != nil {
					var ce *constexpr.Error
					if errors.As(err, &ce) {
						a.diags.Error(ce.Pos, "%s", ce.Msg)
					} else {
						a.diags.Error(expr.GetPos(), "%v", err)
					}
				}
				return true
			}
		}
		return false
	}
	if ok {
		return true
	}
	if badTarget == nil {
		badTarget = target
	}
	if badTarget != nil && badTarget.IsFloat() {
		a.diags.Error(pos, "浮点字面量超出 '%s' 的可表示范围", badTarget.String())
		return true
	}
	a.diags.Error(pos, "字面量 %d 超出 '%s' 的可表示范围", value, badTarget.String())
	return true
}

// constantCompositeHandled 处理数组/Map 字面量元素为目标类型的常量表达式（B）。
// 返回 true 表示整体已处理（可能已报错）；false 表示存在非编译期元素，
// 调用方应继续常规类型兼容诊断。
func (a *Analyzer) constantCompositeHandled(expr parser.Expr, target *core.Type) bool {
	if expr == nil || target == nil {
		return false
	}
	switch target.Kind {
	case core.TypeArray:
		al, ok := expr.(*parser.ArrayLit)
		if !ok || target.ElemType == nil {
			return false
		}
		if target.FixedLen > 0 && len(al.Elems) != target.FixedLen {
			return false // 长度错误由调用方/定长数组路径报告
		}
		for _, elem := range al.Elems {
			if !a.literalCompatHandled(elem, target.ElemType, elem.GetPos()) {
				return false
			}
		}
		return true
	case core.TypeMap:
		ml, ok := expr.(*parser.MapLit)
		if !ok || target.ValueType == nil {
			return false
		}
		if target.KeyType != nil && target.KeyType.IsNumeric() {
			for _, key := range ml.Keys {
				if !a.literalCompatHandled(key, target.KeyType, key.GetPos()) {
					return false
				}
			}
		}
		for _, val := range ml.Vals {
			if !a.literalCompatHandled(val, target.ValueType, val.GetPos()) {
				return false
			}
		}
		return true
	}
	return false
}

// mapKeyKindDigit 键种类的单字符编码（写进 Map 释放描述串）。
//
// 与 nir/gen 的 mapKeyKindChar 必须严格一致（同一个键在语义层与翻译层生成的
// 描述串编码必须相同，否则克隆/释放路径错位）。运行时 ndrop 只在 's'（字符串
// 键持有引用）时 release 键本体，其余编码一律当「值」不 release。
//
//	's' 字符串（需 release）  'i' 整数/枚举  'f' 浮点  'b' bool  'p' 指针
//
// 枚举按值语义处理（与整数同为不 release 的机器字），故归入 'i'——与
// nir/gen 的 mapKeyKindChar 保持一致（它把枚举/整数都映射为 'i'）。
func mapKeyKindDigit(t *core.Type) string {
	if t == nil {
		return "s"
	}
	switch {
	case t.Kind == core.TypeString:
		return "s"
	case t.IsFloat():
		return "f"
	case t.IsInteger():
		return "i"
	case t.Kind == core.TypeBool:
		return "b"
	case t.Kind == core.TypeEnum:
		return "i" // 枚举按值语义（与 nir/gen 的 mapKeyKindChar 一致：枚举→i）
	case t.Kind == core.TypePtr:
		return "p"
	}
	return "s"
}

// isMapKeyType 判断某类型能否作为 Map 的键（09_map.md §1）。
//
// 键必须「值语义可比较」——运行时要能用一个稳定的值算哈希、用一次
// 值比较判等：
//   - 所有标量（整数 / 浮点 / bool / char）；
//   - string（走专用 DJB2 字节哈希路径）；
//   - 枚举（按 tag 比较，不比较载荷）；
//   - 裸指针（按地址比较）。
//
// 结构体 / 数组 / Map / 函数值 / Task / Chan / Shared 都不行：它们没有
// 单一的「值」可比，需要逐字段递归哈希，留待后续版本。
func isMapKeyType(t *core.Type) bool {
	if t == nil {
		return false
	}
	if t.Kind == core.TypeString {
		return true
	}
	// 128 位整数不能作 Map 键：键统一按一个机器字（i64）哈希/存储，
	// 16 字节装不下 → 会生成非法 IR。编译期拒绝（其它整数/浮点/bool 均一字）。
	if t.Kind == core.TypeI128 || t.Kind == core.TypeU128 {
		return false
	}
	if t.IsNumeric() || t.Kind == core.TypeBool {
		return true
	}
	if t.Kind == core.TypeEnum {
		return true
	}
	if t.Kind == core.TypePtr {
		return true
	}
	return false
}

// isNilExpr 判断表达式是否为 nil 字面量（`p == nil` 的空指针比较用）。
func isNilExpr(e parser.Expr) bool {
	_, ok := e.(*parser.NilLit)
	return ok
}

// isMutArgLValue 判断表达式是否有稳定的存储位置，可作为 `mut` 参数实参。
//
// `mut` 参数按引用传递（D309），调用点必须交出实参自身的槽地址。
// 只有这几种形态有槽：
//   - 标识符（局部变量 / 形参 / 全局变量）；
//   - `obj.field`，且 obj 本身也是左值（递归）；
//   - `arr[i]`，且 arr 是**数组**（Map 元素在哈希表内部，没有独立地址）。
//
// 其余（字面量、调用结果、类型转换、二元运算…）都没有槽。
func (a *Analyzer) isMutArgLValue(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.Identifier:
		return true
	case *parser.InfixExpr:
		if x.Operator != "." {
			return false
		}
		return a.isMutArgLValue(x.Left)
	case *parser.IndexExpr:
		// 数组元素有槽；Map 元素没有（Map 是哈希表，元素没有独立地址）。
		if lt := InferExprType(x.Left, a.st); lt != nil && lt.Kind == core.TypeMap {
			return false
		}
		return a.isMutArgLValue(x.Left)
	}
	return false
}

// isParamDropKind 参数所有权释放适用的类型：数组/Map/结构体（值语义容器）。
// 通道/Shared/Task 句柄与字符串不走参数自动释放——句柄的克隆/共享由
// 并发规范显式管理，字符串是 ARC 别名（泄漏优先于悬垂）。
func isParamDropKind(kind string) bool {
	return kind == core.DropArray || kind == core.DropMap || kind == core.DropStruct
}

// dropKindOfType 根据类型确定自动释放方式（空串 = 不自动释放）
// 字符串不参与自动释放（别名模式过多，泄漏优先于悬垂）；函数/指针/枚举同理
func dropKindOfType(t *core.Type) string {
	if t == nil {
		return ""
	}
	switch t.Kind {
	case core.TypeArray:
		return core.DropArray
	case core.TypeMap:
		return core.DropMap
	case core.TypeStruct:
		return core.DropStruct
	case core.TypeString:
		return core.DropString
	case core.TypeChan:
		return core.DropChan // 句柄引用计数释放（nsoar_chan_drop）
	case core.TypeShared:
		return core.DropShared // Shared<T> 原子引用计数释放
	case core.TypeFunc:
		return core.DropFunc // 函数值/闭包对象：ARC 引用计数释放（捕获为借用，不递归）
	case core.TypeEnum:
		// 带载荷枚举（D331）本体在堆：按结构体规则释放。纯标签枚举无负载。
		if t.EnumHasPayload() {
			return core.DropStruct
		}
	}
	return ""
}

// DropperID 计算析构/克隆函数在运行时登记表中的标识（FNV-1a 64，16 位十六进制）。
// 语义层写进释放描述串、代码生成登记函数指针，两处必须使用同一算法与同一
// 函数名（NIR 名，如 `Res.drop` / `sync.Mutex.drop` / `Res_i64.drop`）。
func DropperID(name string) string {
	const offset64 = uint64(14695981039346656037)
	const prime64 = uint64(1099511628211)
	h := offset64
	for i := 0; i < len(name); i++ {
		h ^= uint64(name[i])
		h *= prime64
	}
	return fmt.Sprintf("%016x", h)
}

// clonerID 无用户 clone 时用全零表示「按结构描述回退克隆」。
func clonerID(name string) string {
	if name == "" {
		return "0000000000000000"
	}
	return DropperID(name)
}

// moveExprIfIdent 右侧（或任意位置）表达式为移动类型标识符时转移所有权
// 用于字面量捕获、返回值等场景
func (a *Analyzer) moveExprIfIdent(e parser.Expr) {
	if e == nil {
		return
	}
	if id, ok := e.(*parser.Identifier); ok {
		if t := InferExprType(e, a.st); t != nil && a.isMoveType(t) {
			a.bc.MoveVariable(id.Value, id.GetID(), id.GetPos())
		}
	}
}

// isContainerAccess 判断表达式是否为「从容器/结构体中取出一个值」：
// 下标 `arr[i]`、`m[k]` 与字段访问 `obj.field`。这些结果是借用视图，
// 所有权仍在宿主（数组元素/Map 值/结构体字段）手里。
func (a *Analyzer) isContainerAccess(e parser.Expr) bool {
	switch v := e.(type) {
	case *parser.IndexExpr:
		return true
	case *parser.InfixExpr:
		if v.Operator != "." {
			return false
		}
		// 左值根是**类型名/包名**时不是字段/容器访问：`Node.Empty` 是枚举
		// 变体构造、`pkg.Name` 是包成员，都没有宿主可借用。此前一律返回
		// true，`val e := Node.Empty` 被登记成借用视图（View=1）→ 不拥有、
		// 不释放，枚举本体每次构造都泄漏（实测 100 万次循环耗尽 region）。
		root := v.Left
		for {
			if _, ok := root.(*parser.Identifier); ok {
				if a.staticTypeRoot(v) != "" {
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
	case *parser.CallExpr:
		// m.get(k) 与 m[k] 同语义：返回 Map 持有的借用视图，不是独立所有权。
		// 漏判会让声明变量按所有者释放（Map 与变量双释放，实测进程退出 127）。
		// 只认接收者为 Map 的 get：用户结构体的同名方法返回值归调用方。
		infix, ok := v.Func.(*parser.InfixExpr)
		if !ok || infix.Operator != "." {
			return false
		}
		id, ok := infix.Right.(*parser.Identifier)
		if !ok || id.Value != "get" {
			return false
		}
		recv := InferExprType(infix.Left, a.st)
		return recv != nil && recv.Kind == core.TypeMap
	}
	return false
}

// isMoveType 判断类型是否是移动类型（赋值/传参时转移所有权）。
//
// 规范定义（05_内存管理/README.md §2.1）：**移动类型是持有堆资源的类型**——
// 数组、Map、以及含这类字段的结构体、`Task<T>`、`Chan<T>`、`Shared<T>`、
// 带载荷枚举。标量、定长数组、纯标量结构体都是**值类型**：赋值即复制，
// 不转移源所有权。
//
// 因此结构体要**递归看字段**，不能一律当移动类型：
//
//	struct Point { x i64, y i64 }        → 值类型（16 字节，与 i128 同构）
//	struct Box   { xs []i64 }            → 移动类型（含堆容器）
//	struct Wrap  { p Point }             → 值类型（字段都是值类型）
//
// 这样用户不需要思考「这个结构体要不要 clone」——没有堆资源就没有
// 所有权可转移，编译器直接推导。
func (a *Analyzer) isMoveType(t *core.Type) bool {
	if t == nil {
		return false
	}
	// **带用户自定义析构的结构体按移动类型处理**（05_内存管理 §3.3：
	// 「移动后只由最终持有者调用一次 drop」）。
	//
	// 仅按字段递归会把 `struct P { x i64 } + impl P { fn drop }` 判成值类型
	// （字段全标量），于是 `val q := p` / `bump(p)` 走「复制」路径。但复制
	// 出两个名字共享一个本体，作用域结束时对同一本体调用两次 drop
	// （实测 memory/16 输出两次 drop a）；`bump(p)` 后 p 照常可用，违背
	// struct/32 期望的「函数体内修改的参数视为移动」。
	//
	// 析构是「资源必须唯一释放」的信号——它与字符串 ARC、容器所有权一样，
	// 都让类型进入 move 世界。
	if t.Kind == core.TypeStruct && a.structDropper(descKeyOf(t)) != "" {

		return true
	}
	// 不透明外部句柄（`extern type NAME`）按**移动类型**处理：它代表 C 侧的
	// 资源所有权（FILE* / sqlite3* …）。一次移交后原变量不可再用——这就是
	// 「ffi 安全」在 Nsoar 侧的落点：`fclose(f)` 之后再 `fgetc(f)` 是编译
	// 错误（与 `val x := arr` 后 x 不能用同理）。要在同一调用里复用句柄，
	// 绑定作者在声明里把该形参标注为 `borrow`（见 extern.go）。
	if t.Kind == core.TypeExtern {
		return true
	}
	return core.IsRegionOwner(t, nil)
}

// isPrimitiveType 判断是否是基本类型（不需要借用检查）
func (a *Analyzer) isPrimitiveType(t *core.Type) bool {
	if t == nil {
		return false
	}
	// 基本类型不需要借用检查
	switch t.Kind {
	case core.TypeI8, core.TypeI16, core.TypeI32, core.TypeI64, core.TypeI128,
		core.TypeU8, core.TypeU16, core.TypeU32, core.TypeU64, core.TypeU128,
		core.TypeF32, core.TypeF64,
		core.TypeBool, core.TypeString, core.TypeVoid, core.TypeNever:
		return true
	}
	return false
}

// analyzeDotAccess 分析点访问（方法调用/字段访问）
func (a *Analyzer) analyzeDotAccess(expr *parser.InfixExpr) {
	left, ok := expr.Left.(*parser.Identifier)
	if !ok {
		// 包限定枚举变体：pkg.Color.Red（左侧 pkg.Color 是点号链，不是变量）
		a.analyzeDottedTypeVariant(expr)
		// 包限定 + 带载荷变体当值用同样要拒绝（D331）
		if !a.analyzeDottedEnumPayloadValue(expr) {
			return
		}
		return
	}
	right, ok := expr.Right.(*parser.Identifier)
	if !ok {
		return
	}

	// 检查是否是变量的字段访问（Shared<T> 自动解引用）
	if sym := a.st.Resolve(left.Value); sym != nil {
		if sym.Type != nil && sym.Type.Kind == core.TypeShared && sym.Type.ElemType != nil &&
			sym.Type.ElemType.Kind == core.TypeStruct {
			found := false
			for _, field := range sym.Type.ElemType.Fields {
				if field.Name == right.Value {
					found = true
					break
				}
			}
			if !found {
				a.diags.Error(expr.GetPos(), "结构体 '%s' 没有字段 '%s'", sym.Type.ElemType.Name, right.Value)
			}
			return
		}
		if sym.Type != nil && sym.Type.Kind == core.TypeStruct {
			// 验证字段存在
			found := false
			for _, field := range sym.Type.Fields {
				if field.Name == right.Value {
					found = true
					break
				}
			}
			if !found {
				// 方法作为一等值：
				//   变量接收者 obj.method → 绑定接收者的方法值；
				//   类型名 Type.method → 仅静态方法（Receiver == nil）。
				methodName := methodKeyOf(sym.Type, right.Value)
				if entry := a.fnAsts[methodName]; entry != nil && entry.stmt != nil {
					if sym.Kind == SymStruct {
						if entry.stmt.Receiver == nil {
							a.checkFunctionValueUsable(methodName, expr.GetPos())
							return
						}
						a.diags.Error(expr.GetPos(),
							"实例方法 '%s' 需要接收者（请写 obj.%s）", sym.Type.Name+"."+right.Value, right.Value)
						return
					}
					if entry.stmt.Receiver != nil {
						a.checkFunctionValueUsable(methodName, expr.GetPos())
						if entry.stmt.Receiver.IsMut {
							a.checkMutReceiver(expr.Left, right.Value, expr.GetPos())
						}
						return
					}
					a.diags.Error(expr.GetPos(),
						"静态方法 '%s' 需要通过类型名取值（%s.%s）",
						sym.Type.Name+"."+right.Value, sym.Type.Name, right.Value)
					return
				}
				a.diags.Error(expr.GetPos(), "结构体 '%s' 没有字段 '%s'", sym.Type.Name, right.Value)
				return
			}
			// 字段存在：检查它是否已被 .move()/.share() 移走（D362 字段级追踪）。
			// `val x := s.a.move()` 之后 s.a 不可再读，但 s.b 仍可用。
			a.bc.UseField(left.Value, right.Value, expr.GetPos())
			return
		}
	}

	// 枚举变体访问：Color.Red（校验变体存在）
	if sym := a.st.Resolve(left.Value); sym != nil && sym.Kind == SymEnum &&
		sym.Type != nil && sym.Type.Kind == core.TypeEnum {
		// 带载荷的变体不能当值用（D331）：必须写成 `Enum.Variant(...)`
		if a.analyzeEnumVariantCtorValue(expr) {
			return
		}
		for _, v := range sym.Type.Variants {
			if v.Name == right.Value {
				return
			}
		}
		a.diags.Error(expr.GetPos(), "枚举 '%s' 没有变体 '%s'", sym.Type.Name, right.Value)
		return
	}

	// 检查是否是包名.符号
	if sym := a.st.Resolve(left.Value); sym != nil && sym.Kind == SymPackage {
		// 包限定全局值：pkg.Name（校验存在性与导出可见性）
		if vsym := a.st.Resolve(left.Value + "." + right.Value); vsym != nil && vsym.Global != nil {
			a.checkValueAccess(vsym, expr.GetPos())
		} else {
			for _, gi := range a.globalList {
				if gi.Pkg == left.Value && gi.Name == right.Value {
					a.diags.Error(expr.GetPos(), "不能访问包 '%s' 的非导出值 '%s'",
						left.Value, right.Value)
					break
				}
			}
		}
		return
	}

	// 检查是否是静态方法调用 StructName.method()
	fullName := left.Value + "." + right.Value
	if sym := a.st.Resolve(fullName); sym != nil && sym.Kind == SymFunction {
		return
	}
}

// analyzeDottedTypeVariant 校验包限定枚举变体访问 pkg.Enum.Variant。
// 结构体字段链（obj.field.sub）不会解析成类型符号，直接跳过。
func (a *Analyzer) analyzeDottedTypeVariant(expr *parser.InfixExpr) {
	parts, ok := dottedParts(expr.Left)
	if !ok || len(parts) < 2 {
		return
	}
	right, ok := expr.Right.(*parser.Identifier)
	if !ok {
		return
	}
	full := strings.Join(parts, ".")
	sym := a.st.Resolve(full)
	if sym == nil || sym.Kind != SymEnum || sym.Type == nil || sym.Type.Kind != core.TypeEnum {
		return
	}
	a.checkTypeAccess(full, expr.GetPos())
	for _, v := range sym.Type.Variants {
		if v.Name == right.Value {
			return
		}
	}
	a.diags.Error(expr.GetPos(), "枚举 '%s' 没有变体 '%s'", sym.Type.Name, right.Value)
}

// checkValueAccess 全局值的跨包可见性检查（对齐 checkTypeAccess）。
func (a *Analyzer) checkValueAccess(sym *Symbol, pos core.SourcePos) {
	if sym == nil || sym.Global == nil {
		return
	}
	if sym.Pkg == "" || sym.Pkg == a.currentPkg {
		return
	}
	if sym.ExportLevel != core.ExportAll {
		a.diags.Error(pos, "不能访问包 '%s' 的非导出值 '%s'", sym.Pkg, sym.Name)
	}
}

// isComparisonOperator 是否为比较运算符
func isComparisonOperator(op string) bool {
	switch op {
	case "==", "!=", "<", ">", "<=", ">=":
		return true
	}
	return false
}

// isComparisonExpr 表达式本身是否为比较运算（用于拒绝链式比较）
func isComparisonExpr(e parser.Expr) bool {
	if infix, ok := e.(*parser.InfixExpr); ok {
		return isComparisonOperator(infix.Operator)
	}
	return false
}

// checkInfixOperatorTypes 检查中缀运算符的操作数类型
func (a *Analyzer) checkInfixOperatorTypes(op string, leftType, rightType *core.Type,
	leftExpr, rightExpr parser.Expr, pos core.SourcePos) {
	if leftType == nil || rightType == nil {
		return
	}

	// 整数运算两侧符号必须一致（无符号 → 有符号不允许隐式转换，类型系统 §5）。
	// 字面量随上下文适配，不算跨符号。
	if leftType.IsInteger() && rightType.IsInteger() &&
		leftType.IsSigned() != rightType.IsSigned() &&
		!isIntegerLiteralExpr(leftExpr) && !isIntegerLiteralExpr(rightExpr) &&
		op != "<<" && op != ">>" {
		a.diags.Error(pos, "运算 '%s' 两侧符号不同（'%s' 与 '%s'），请显式转换",
			op, leftType.String(), rightType.String())
		return
	}

	switch op {
	case "+", "-", "*", "/", "%":
		// 算术运算：两侧必须是数值类型，或字符串拼接
		if op == "+" {
			if leftType.Kind == core.TypeString && rightType.Kind == core.TypeString {
				return // 字符串拼接
			}
		}
		if op == "%" && (leftType.IsFloat() || rightType.IsFloat()) {
			a.diags.Error(pos, "取模运算 '%%' 要求整数类型，得到 '%s' 和 '%s'",
				leftType.String(), rightType.String())
			return
		}
		if !leftType.IsNumeric() || !rightType.IsNumeric() {
			a.diags.Error(pos, "算术运算 '%s' 要求数值类型，得到 '%s' 和 '%s'",
				op, leftType.String(), rightType.String())
		}
	case "==", "!=", "<", ">", "<=", ">=":
		// bool 只支持 ==/!=（没有大小序）
		if op != "==" && op != "!=" &&
			(leftType.Kind == core.TypeBool || rightType.Kind == core.TypeBool) {
			a.diags.Error(pos, "bool 只支持 '==' 和 '!='，不支持大小比较")
			return
		}
		// 结构体不支持内置比较（字段级/身份语义都不明确，请实现 equals 方法）
		if (op == "==" || op == "!=") &&
			(leftType.Kind == core.TypeStruct || rightType.Kind == core.TypeStruct) {
			a.diags.Error(pos, "结构体不支持直接比较（请实现 equals 方法）")
			return
		}
		// 数组同理：指针比较没有语义意义，逐元素相等由用户显式表达
		if (op == "==" || op == "!=") &&
			(leftType.Kind == core.TypeArray || rightType.Kind == core.TypeArray) {
			a.diags.Error(pos, "数组不支持直接比较（请逐元素比较）")
			return
		}
		// Map 同理：内容相等需要逐键比较，指针相等没有语义意义
		if (op == "==" || op == "!=") &&
			(leftType.Kind == core.TypeMap || rightType.Kind == core.TypeMap) {
			a.diags.Error(pos, "Map 不支持直接比较（请逐键比较）")
			return
		}
		// 带载荷枚举：本体是堆结构体，`==` 会退化成指针比较（语义完全错误：
		// 两个内容相同的值判为不等）。纯标签枚举是 i64，按值比较是对的。
		if (op == "==" || op == "!=") &&
			(leftType.Kind == core.TypeEnum && leftType.EnumHasPayload() ||
				rightType.Kind == core.TypeEnum && rightType.EnumHasPayload()) {
			a.diags.Error(pos, "带载荷枚举不支持直接比较（请用 match 逐变体判定）")
			return
		}
		// 比较运算：两侧类型必须一致；数值类型允许拓宽比较（int 与 float）
		// 例外一：裸指针与 nil 比较（`p == nil` / `p != nil`）——nil 是
		// 「任意指针的空值」，不需要与 ptr<T> 的元素类型精确匹配。
		// 例外二：不透明外部句柄（extern type）与 cstr 也允许与 nil 比较——
		// C 的 `fopen(...) == NULL` / `getenv(...) == NULL` 是标准写法。
		ptrNilCompare := (op == "==" || op == "!=") &&
			((leftType.Kind == core.TypePtr && isNilExpr(rightExpr)) ||
				(rightType.Kind == core.TypePtr && isNilExpr(leftExpr)) ||
				(leftType.Kind == core.TypeExtern && isNilExpr(rightExpr)) ||
				(rightType.Kind == core.TypeExtern && isNilExpr(leftExpr)) ||
				(leftType.Kind == core.TypeCStr && isNilExpr(rightExpr)) ||
				(rightType.Kind == core.TypeCStr && isNilExpr(leftExpr)))
		if !ptrNilCompare && !leftType.Equals(rightType) && !(leftType.IsNumeric() && rightType.IsNumeric()) {
			a.diags.Error(pos, "比较运算 '%s' 要求相同类型，得到 '%s' 和 '%s'",
				op, leftType.String(), rightType.String())
		}
	case "&&", "||":
		// 逻辑运算：两侧必须是 bool
		if leftType.Kind != core.TypeBool || rightType.Kind != core.TypeBool {
			a.diags.Error(pos, "逻辑运算 '%s' 要求 bool 类型，得到 '%s' 和 '%s'",
				op, leftType.String(), rightType.String())
		}
	case "&", "|", "^", "&^", "<<", ">>":
		// 位运算：两侧必须是整数
		if !leftType.IsInteger() || !rightType.IsInteger() {
			a.diags.Error(pos, "位运算 '%s' 要求整数类型，得到 '%s' 和 '%s'",
				op, leftType.String(), rightType.String())
			return
		}
		// 移位位数必须是编译期可判定的合法范围（运行期同样有检查）
		if op == "<<" || op == ">>" {
			if n, ok := integerLiteralValue(rightExpr); ok {
				width := int64(integerTypeBits(leftType))
				if width == 0 {
					width = 64
				}
				// 显式 i128/u128 目标 + 常量左操作数：按 128 位宽度判界
				// （`val x i128 = 1 << 64` 合法；未定型表达式仍按 i64 拒绝）。
				if a.intExprTypeHint != nil &&
					(a.intExprTypeHint.Kind == core.TypeI128 || a.intExprTypeHint.Kind == core.TypeU128) {
					if _, isConstLeft := integerLiteralValue(leftExpr); isConstLeft {
						width = 128
					}
				}
				if n < 0 {
					a.diags.Error(pos, "移位位数为负")
				} else if n >= width {
					a.diags.Error(pos, "移位位数越界（'%s' 位宽 %d）",
						leftType.String(), width)
				}
			}
		}
	}
}

// analyzeAssignTarget 分析赋值目标的结构（不把目标本身当作「使用」）：
// 标识符只检查已定义；下标/字段目标分析其子表达式。
func (a *Analyzer) analyzeAssignTarget(expr parser.Expr) {
	// 下标赋值由容器变更入口检查；其余左值在此检查。
	if _, indexed := expr.(*parser.IndexExpr); !indexed {
		a.checkClosureCaptureMutation(expr, expr.GetPos())
	}
	switch e := expr.(type) {
	case *parser.Identifier:
		if sym := a.st.Resolve(e.Value); sym == nil {
			a.diags.Error(e.GetPos(), "未定义的标识符 '%s'", e.Value)
		} else if (sym.Kind == SymVariable || sym.Kind == SymConstant) &&
			sym.Name != "" && sym.Name != e.Value {
			e.Value = sym.Name
		}
	case *parser.IndexExpr:
		// 下标赋值目标 arr[i]：arr 是借用视图的合法读取基对象。
		a.analyzeExpr(e.Left)
		a.analyzeExpr(e.Index)
		// Map 键类型必须与声明一致（09_map.md §1）。**写入**位置此前只做了
		// 「分析左右子表达式」，没有键类型检查——读取位置（`m[1]` 取值）
		// 有检查，写入位置（`m[1] = v`）没有，于是 `map[string]i64` 里用整数
		// 键赋值编译通过，运行时把整数当字符串指针解引用 → 段错误。
		// 键类型检查必须与读取位置用同一判据，否则「非法程序编译通过、
		// 产物崩溃」——这正是「编译器必须完全安全」要杜绝的形态。
		if lt := InferExprType(e.Left, a.st); lt != nil && lt.Kind == core.TypeMap {
			if it := InferExprType(e.Index, a.st); it != nil &&
				!it.Equals(lt.KeyType) && !a.isTypeCompatible(it, lt.KeyType) &&
				!a.literalCompatHandled(e.Index, lt.KeyType, e.Index.GetPos()) {
				a.diags.Error(e.Index.GetPos(),
					"Map 键类型不匹配: 期望 '%s', 得到 '%s'", lt.KeyType.String(), it.String())
			}
		}
	case *parser.InfixExpr:
		if e.Operator == "." {
			// 字段赋值目标 obj.f：obj 是借用视图的合法读取基对象。
			a.analyzeExpr(e.Left)
		} else {
			a.analyzeExpr(expr)
		}
	default:
		if expr != nil {
			a.analyzeExpr(expr)
		}
	}
}

// viewWriteAllowed 借用视图是否可以写穿透宿主（§9.1 V3）。
//
// 条件：视图是 val mut；宿主可变（val mut 局部 / mut 形参 / fn self mut /
// 可变全局）。跨 region 只读由后续区间证明收紧；当前宿主在词法上可见，
// 同一执行上下文内按可变性判定。
func (a *Analyzer) viewWriteAllowed(viewName string) bool {
	st := a.bc.GetVariableState(viewName)
	if st == nil || !st.BorrowView {
		return false
	}
	vsym := a.st.Resolve(viewName)
	if vsym == nil || !vsym.IsMut {
		return false
	}
	host := st.ViewHost
	if host == "" {
		return false
	}
	if a.receiverName != "" && host == a.receiverName {
		return a.receiverMut
	}
	hsym := a.st.Resolve(host)
	if hsym == nil {
		return false
	}
	if hsym.IsParam {
		if a.currentFnStmt == nil || a.currentFnStmt.Name == nil {
			return false
		}
		for i, p := range a.currentFnStmt.Params {
			if p.Name != nil && p.Name.Value == host {
				return a.IsMutParam(a.currentFnStmt.Name.Value, i)
			}
		}
		return false
	}
	return hsym.IsMut
}

// analyzeAssignOwnership 分析赋值时的所有权转移
func (a *Analyzer) analyzeAssignOwnership(expr *parser.AssignExpr) {
	// Shared<T> 只读：禁止对共享值字段/元素赋值
	if infix, ok := expr.Left.(*parser.InfixExpr); ok && infix.Operator == "." {
		if recv := InferExprType(infix.Left, a.st); recv != nil && recv.Kind == core.TypeShared {
			a.diags.Error(expr.GetPos(), "共享只读值不能被修改")
		}
	}
	// §9.1 借用视图：写穿透需要
	//   · 视图本身是 val mut；
	//   · 宿主可变（val mut 局部 / mut 形参 / fn self mut / 可变全局）；
	// 否则编译错误。跨 region 只读由后续区间证明收紧（V3 当前按词法宿主判定）。
	if root := rootIdentifier(expr.Left); root != nil {
		if st := a.bc.GetVariableState(root.Value); st != nil && st.BorrowView {
			if !a.viewWriteAllowed(root.Value) {
				a.diags.Error(expr.GetPos(),
					"借用视图 '%s' 不能写入宿主对象（需要 val mut 视图 + 可变宿主）；请使用 .clone() 获得独立副本",
					root.Value)
			}
		}
	}

	// 字段赋值：只读方法不能改 self；不可变绑定的字段也不能改
	if expr.Operator == "=" {
		if infix, ok := expr.Left.(*parser.InfixExpr); ok && infix.Operator == "." {
			if root := rootIdentifier(infix.Left); root != nil {
				if a.receiverName != "" && root.Value == a.receiverName {
					if !a.receiverMut {
						a.diags.Error(expr.GetPos(),
							"只读方法不能修改 self 的字段（请使用 'fn self mut' 声明可变方法）")
					}
				} else if sym := a.st.Resolve(root.Value); sym != nil {
					// 函数参数视为函数内可变局部绑定（与数组/Map 一致）
					if !sym.IsParam &&
						(sym.Kind == SymConstant ||
							(sym.Kind == SymVariable && !sym.IsMut)) {
						a.diags.Error(expr.GetPos(),
							"不能修改不可变变量 '%s' 的字段（请声明为 val mut）", root.Value)
					}
				}
			}
		}
	}

	// 数组元素赋值：要求可变的数组绑定（val mut）；val 绑定的数组元素只读。
	// 与字段赋值同一规则（D20）：val 绑定不可修改，参数视为函数内可变局部绑定。
	if expr.Operator == "=" {
		if idx, ok := expr.Left.(*parser.IndexExpr); ok {
			if arrType := InferExprType(idx.Left, a.st); arrType != nil {
				switch arrType.Kind {
				case core.TypeArray:
					a.checkMutCollectionReceiver(idx.Left, "元素赋值", expr.GetPos())
				case core.TypeMap:
					a.checkMutCollectionReceiver(idx.Left, "Map 值赋值", expr.GetPos())
				case core.TypeString:
					a.diags.Error(expr.GetPos(), "字符串不可修改（不支持下标赋值）")
				}
			}
		}
	}

	// §9.1 V4：赋值右侧是区域所有者的借用视图时，不允许隐式复制——
	// 借用不能作为拥有值保存；需要独立副本时显式 .clone()。
	if rt := InferExprType(expr.Right, a.st); rt != nil && a.isMoveType(rt) &&
		a.isContainerAccess(expr.Right) && crossModifierOf(expr.Right) == "" {
		a.diags.Error(expr.Right.GetPos(),
			"赋值借用视图需要显式 .clone()（借用不能隐式复制为拥有值）")
	}
	// 检查赋值类型兼容性
	leftType := InferExprType(expr.Left, a.st)
	rightType := InferExprType(expr.Right, a.st)
	if leftType != nil && rightType != nil &&
		!a.checkBigLiteralTarget(expr.Right, leftType, expr.Right.GetPos()) {
		// nil 字面量（`InferExprType(NilLit) = ptr`）可以赋给不透明外部句柄
		// 与 cstr（`f = nil` 清空空句柄——幂等 Close 的惯用法，文档 §15）。
		nilToExtern := isNilExpr(expr.Right) &&
			(leftType.Kind == core.TypeExtern || leftType.Kind == core.TypeCStr)
		if !nilToExtern && !leftType.Equals(rightType) && !a.isTypeCompatible(rightType, leftType) &&
			!a.literalCompatHandled(expr.Right, leftType, expr.GetPos()) {
			a.diags.Error(expr.GetPos(), "赋值类型不兼容: 不能将 '%s' 赋值给 '%s'",
				rightType.String(), leftType.String())
		}
	}

	// 只有 `=` 赋值才检查不可变变量，`:=` 是新变量声明
	if expr.Operator == "=" {
		if leftID, ok := expr.Left.(*parser.Identifier); ok {
			if sym := a.st.Resolve(leftID.Value); sym != nil {
				if sym.IsIterVar {
					a.diags.Error(expr.GetPos(),
						"遍历变量 '%s' 是不可变绑定，不能赋值（请另声明 mut 变量）", leftID.Value)
				} else if sym.Kind == SymConstant && !sym.IsParam {
					a.diags.Error(expr.GetPos(), "不能对不可变变量 '%s' 赋值", leftID.Value)
				}
			}
			// 被闭包捕获的变量是函数期借用：重新赋值会让闭包持有旧缓冲区
			// （旧值可能已被释放/替换）→ 编译错误。
			if a.bc.HasClosureBorrow(leftID.Value) {
				a.diags.Error(expr.GetPos(),
					"不能对已被闭包捕获的变量 '%s' 赋值（闭包持有旧值，重新赋值会造成悬垂）",
					leftID.Value)
			}
		}
	}

	// 使用借用检查器检查赋值操作
	if leftID, ok := expr.Left.(*parser.Identifier); ok {
		rightName := ""
		if rightID, ok := expr.Right.(*parser.Identifier); ok {
			rightName = rightID.Value
		}
		a.bc.CheckAssignment(leftID.Value, rightName, expr.GetPos())
		// 旧值覆盖检查必须在 ResetVariable 之前：此刻变量状态仍是赋值前的
		// 真实状态。仍被本作用域拥有的旧值（含 mut 形参指向的调用方旧值）
		// 会随写入丢失 → 标记 DropOld，翻译器在写入前释放。
		if expr.Operator == "=" && rightName != leftID.Value {
			if st := a.bc.GetVariableState(leftID.Value); st != nil &&
				st.Info.canDrop() && st.DropKind != "" && !st.BorrowView &&
				!st.BorrowedFromClosure && !st.FrameBody {
				if m := a.markers.GetOrCreate(expr.GetID()); m != nil {
					m.DropOld = true
				}
			}
		}
		// `=` 重新初始化左侧变量：恢复 valid（此前 move 后重新赋值仍报错/不释放）
		if expr.Operator == "=" {
			a.bc.ResetVariable(leftID.Value)
			// 赋 `nil` 给外部句柄/cstr：这是「清空空句柄」（幂等 Close 的
			// 惯用法，文档 §15），不是「又拿了一个新句柄」→ 清掉 ExternHandle
			// 泄漏义务，别让 ResetVariable 复活出一个未消耗的义务。
			if isNilExpr(expr.Right) {
				if st := a.bc.GetVariableState(leftID.Value); st != nil && st.AllocNodeID != core.InvalidNodeID {
					if m := a.markers.Get(st.AllocNodeID); m != nil {
						m.ExternHandle = false
					}
				}
			}
			// 右侧是 arena 值（被调方帧变量或内联继承调用）→ 左侧也不 drop
			ref := a.sourceIsCalleeRegion(expr.Right)
			if !ref {
				if m := a.markers.Get(expr.Right.GetID()); m != nil && m.InCalleeRegion() {
					ref = true
				}
			}
			if ref {
				if st := a.bc.GetVariableState(leftID.Value); st != nil && st.AllocNodeID != core.InvalidNodeID {
					if m := a.markers.Get(st.AllocNodeID); m != nil {
						m.Ownership = OwnInCalleeRegion
						m.OwnershipSet = true
					}
				}
			}
			// 右侧是内建 Option：本体位置随赋值来源重新登记
			// （ResetVariable 已清掉声明时的 HeapBody/FrameBody）。
			if rightType != nil && rightType.Kind == core.TypeStruct && rightType.HeapBody {
				if isChanRecvExpr(expr.Right) {
					a.bc.MarkFrameBody(leftID.Value)
				} else {
					a.bc.MarkHeapBody(leftID.Value)
				}
			}
		}
	}

	// 右侧为移动类型变量 → 转移所有权（与左侧形态无关：
	// x = y / p.field = y / arr[i] = y 都会把指针存入目标）
	// 自赋值 x = x 不转移（否则变量在被重新初始化后立刻又变成 moved）
	leftName := ""
	if leftID, ok := expr.Left.(*parser.Identifier); ok {
		leftName = leftID.Value
	}
	if rightID, ok := expr.Right.(*parser.Identifier); ok && rightID.Value != leftName {
		if rightType != nil && a.isMoveType(rightType) {
			a.bc.MoveVariable(rightID.Value, rightID.GetID(), rightID.GetPos())
		}
	}
}

// getExportLevel 根据名称判断导出级别
// classifyName 按 05_naming.md 判定导出级别与命名是否合法：
//   - 首字母大写、不含下划线 → 全局导出
//   - 首字母小写且后续含大写、不含下划线 → 本包共享
//   - 全小写（可含下划线/数字）→ 本文件私有
//
// 违反（导出/包共享名含下划线）返回 ok=false；编译器生成名（__ 前缀）豁免。
func classifyName(name string) (core.ExportLevel, bool) {
	if name == "" {
		return core.ExportNone, false
	}
	if strings.HasPrefix(name, "__") {
		return core.ExportNone, true // 编译器生成名，豁免
	}
	hasUpper := false
	for i := 1; i < len(name); i++ {
		if name[i] >= 'A' && name[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	hasUnderscore := strings.Contains(name, "_")
	first := name[0]
	if first >= 'A' && first <= 'Z' {
		if hasUnderscore {
			return core.ExportAll, false
		}
		return core.ExportAll, true
	}
	if first >= 'a' && first <= 'z' {
		if hasUpper {
			if hasUnderscore {
				return core.ExportPackage, false
			}
			return core.ExportPackage, true
		}
		return core.ExportNone, true
	}
	// 非 ASCII 开头：暂按文件私有处理，不做命名判定
	return core.ExportNone, true
}

func getExportLevel(name string) core.ExportLevel {
	// 包限定符号（pkg.Func）按最后一段判定可见性
	if i := strings.LastIndex(name, "."); i >= 0 {
		name = name[i+1:]
	}
	level, _ := classifyName(name)
	return level
}

// checkTypeAccess 检查类型引用的可见性（类型级 D6）。
// name 可能是复合类型串：[]T / map[K]V / Chan<T> / Task<T> / Shared<T> / Option<T>。
func (a *Analyzer) checkTypeAccess(name string, pos core.SourcePos) {
	if name == "" || strings.HasPrefix(name, "__") {
		return
	}
	if _, elem, ok := core.ParseFixedArrayType(name); ok {
		a.checkTypeAccess(elem, pos)
		return
	}
	if strings.HasPrefix(name, "[]") {
		a.checkTypeAccess(name[2:], pos)
		return
	}
	if strings.HasPrefix(name, "map[") {
		if i := strings.Index(name, "]"); i > 0 {
			a.checkTypeAccess(name[4:i], pos)
			a.checkTypeAccess(name[i+1:], pos)
		}
		return
	}
	for _, kw := range []string{"Chan", "Task", "Shared", "Option"} {
		p := kw + "<"
		if strings.HasPrefix(name, p) && strings.HasSuffix(name, ">") {
			inner := name[len(p) : len(name)-1]
			// Chan / Option / Shared 的元素统一「单字槽」承载不了 128 位，
			// 编译期统一拒绝（Task 用双字槽支持，不受此限）。收敛为一处规则，
			// 避免各容器各写一份、口径漂移。
			if kw != "Task" {
				a.rejectWideSlotElement(kw, inner, pos)
			}
			a.checkTypeAccess(inner, pos)
			return
		}
	}

	sym := a.st.Resolve(name)
	if sym == nil || (sym.Kind != SymStruct && sym.Kind != SymEnum) {
		return
	}
	if sym.Pkg == "" {
		return // 主程序类型
	}
	qualified := strings.Contains(name, ".")
	if a.currentPkg == sym.Pkg {
		// 同包：文件私有类型只能由声明文件使用
		if sym.ExportLevel == core.ExportNone && sym.File != "" && a.currentFile != sym.File {
			a.diags.Error(pos, "类型 '%s' 是文件私有（声明于 %s），不能在其他文件使用",
				name, filepath.Base(sym.File))
		}
		return
	}
	if qualified {
		if sym.ExportLevel != core.ExportAll {
			a.diags.Error(pos, "不能访问包 '%s' 的非导出类型 '%s'（只允许 PascalCase 全局导出）",
				sym.Pkg, name)
		}
		return
	}
	// 跨包使用短名：必须写包限定名
	a.diags.Error(pos, "类型 '%s' 属于包 '%s'，必须使用包限定名 '%s.%s'",
		name, sym.Pkg, sym.Pkg, name)
}

// rootIdentifier 取点号/下标/切片链的根标识符（obj.a.b / arr[i].x → obj / arr）
// staticTypeRoot 返回 `T.Member` / `pkg.Name` 形式表达式的根标识符，
// 仅当根解析为类型名或包名（静态构造，没有可借用的宿主对象）。
func (a *Analyzer) staticTypeRoot(e parser.Expr) string {
	root := rootIdentifier(e)
	if root == nil {
		return ""
	}
	if sym := a.st.Resolve(root.Value); sym != nil &&
		(sym.Kind == SymPackage || sym.Kind == SymStruct || sym.Kind == SymEnum) {
		return root.Value
	}
	return ""
}

func rootIdentifier(expr parser.Expr) *parser.Identifier {
	switch e := expr.(type) {
	case *parser.Identifier:
		return e
	case *parser.InfixExpr:
		if e.Operator == "." {
			return rootIdentifier(e.Left)
		}
	case *parser.IndexExpr:
		return rootIdentifier(e.Left)
	case *parser.SliceExpr:
		return rootIdentifier(e.Left)
	}
	return nil
}

// closureCapture 按词法符号身份判定：最近闭包参数作用域之外的局部值才是捕获。
// 不预扫描声明名；遮蔽、声明顺序、嵌套块由现有符号表负责。
func (a *Analyzer) closureCapture(expr parser.Expr) *Symbol {
	if len(a.closureScopes) == 0 {
		return nil
	}
	root := rootIdentifier(expr)
	if root == nil {
		return nil
	}
	sym := a.st.Resolve(root.Value)
	if sym == nil || sym.Global != nil || (sym.Kind != SymVariable && sym.Kind != SymConstant) {
		return nil
	}
	boundary := a.closureScopes[len(a.closureScopes)-1]
	outside := false
	for scope := a.st.current; scope != nil; scope = scope.parent {
		for _, candidate := range scope.symbols {
			if candidate == sym {
				if outside && scope != a.st.global {
					return sym
				}
				return nil
			}
		}
		if scope == boundary {
			outside = true
		}
	}
	return nil
}

// checkClosureCaptureMutation 复用正常语义遍历的写操作入口，不再次遍历 AST。
func (a *Analyzer) checkClosureCaptureMutation(target parser.Expr, pos core.SourcePos) bool {
	if sym := a.closureCapture(target); sym != nil {
		a.diags.Error(pos, "闭包内不能修改捕获变量 %s：捕获是函数期不可变借用", sym.Name)
		return true
	}
	return false
}

// checkMutCollectionReceiver 数组/Map 的变更操作（元素赋值、push/pop/remove、
// set/del）需要可变的变量接收者：
//   - `val mut a`（SymVariable + IsMut）→ 允许
//   - 函数参数 → 允许（参数是函数内的可变局部绑定）
//   - 可变方法（fn self mut）中的 self → 允许；只读方法 → 拒绝
//   - `val a` / 常量 / 临时值 → 编译错误
func (a *Analyzer) checkMutCollectionReceiver(recv parser.Expr, what string, pos core.SourcePos) {
	if a.checkClosureCaptureMutation(recv, pos) {
		return
	}
	root := rootIdentifier(recv)
	if root == nil {
		a.diags.Error(pos, "%s需要可变的变量接收者（不能对临时值操作）", what)
		return
	}
	// 被闭包捕获的容器是函数期借用：就地突变可能 realloc 缓冲区，
	// 闭包对象里保存的仍是旧指针 → 悬垂（实测 push 后读到 128 而非 3）。
	if a.bc.HasClosureBorrow(root.Value) {
		a.diags.Error(pos,
			"%s不能作用于被闭包捕获的变量 '%s'（闭包持有旧指针，突变可能造成悬垂）",
			what, root.Value)
		return
	}
	if a.receiverName != "" && root.Value == a.receiverName {
		if !a.receiverMut {
			a.diags.Error(pos, "只读方法不能修改 self 的%s（请使用 'fn self mut' 声明可变方法）", what)
		}
		return
	}
	sym := a.st.Resolve(root.Value)
	if sym == nil {
		return // 未定义由其他检查负责
	}
	if sym.IsParam {
		return
	}
	if sym.Kind == SymConstant || (sym.Kind == SymVariable && !sym.IsMut) {
		a.diags.Error(pos, "不能修改不可变变量 '%s' 的%s（请声明为 val mut）", root.Value, what)
	}
}

// checkMutReceiver 可变方法（fn self mut）调用需要可变的变量接收者。
func (a *Analyzer) checkMutReceiver(recv parser.Expr, method string, pos core.SourcePos) {
	if a.checkClosureCaptureMutation(recv, pos) {
		return
	}
	root := rootIdentifier(recv)
	if root == nil {
		a.diags.Error(pos, "可变方法 '%s' 需要可变的变量接收者（不能对临时值调用）", method)
		return
	}
	if a.receiverName != "" && root.Value == a.receiverName {
		if !a.receiverMut {
			a.diags.Error(pos, "可变方法 '%s' 需要 'fn self mut' 接收者", method)
		}
		return
	}
	sym := a.st.Resolve(root.Value)
	if sym == nil {
		return // 未定义由其他检查负责
	}
	if sym.IsParam {
		return // 参数视为函数内可变局部绑定（与数组/Map 一致）
	}
	if sym.Kind == SymConstant || (sym.Kind == SymVariable && !sym.IsMut) {
		a.diags.Error(pos,
			"可变方法 '%s' 需要可变的变量接收者（请把 '%s' 声明为 val mut）", method, root.Value)
	}
}

// checkPackageDeclName 校验包级声明名（方法/参数/局部不调用）。
// 限定名/生成名（含 '.'）不判定，来源声明处各自校验。
func (a *Analyzer) checkPackageDeclName(name *parser.Identifier, kind string) {
	if name == nil || name.Value == "" || strings.Contains(name.Value, ".") {
		return
	}
	pos := name.GetPos()
	key := fmt.Sprintf("%s:%d:%d:%s", pos.File, pos.Line, pos.Column, name.Value)
	if a.namingChecked[key] {
		return
	}
	a.namingChecked[key] = true
	if _, ok := classifyName(name.Value); !ok {
		a.diags.Error(name.GetPos(),
			"%s名 '%s' 不符合命名规则：全局导出/本包共享的名字不得包含下划线（见 05_naming.md）",
			kind, name.Value)
	}
}

// checkEnumVariantNames 校验枚举选项的命名级别与所属枚举一致（05_naming.md §3）：
// 选项没有自己的包级可见性（只能经 Enum.Variant 访问，随枚举类型），
// 但命名风格必须和枚举名同级：
//   - 全局导出枚举（PascalCase）→ 选项 PascalCase、不含下划线
//   - 本包共享枚举（camelCase）→ 选项 camelCase、不含下划线
//   - 本文件私有枚举（全小写）→ 选项全小写，可含下划线
func (a *Analyzer) checkEnumVariantNames(stmt *parser.EnumStmt, enumName string) {
	enumLevel := getExportLevel(enumName)
	for _, v := range stmt.Variants {
		if v == nil || v.Value == "" {
			continue
		}
		pos := v.GetPos()
		key := fmt.Sprintf("enumvar:%s:%d:%d:%s", pos.File, pos.Line, pos.Column, v.Value)
		if a.namingChecked[key] {
			continue
		}
		a.namingChecked[key] = true
		level, ok := classifyName(v.Value)
		if !ok {
			a.diags.Error(v.GetPos(),
				"枚举选项 '%s' 不符合命名规则：全局导出/本包共享的名字不得包含下划线（见 05_naming.md）",
				v.Value)
			continue
		}
		if level != enumLevel {
			a.diags.Error(v.GetPos(),
				"枚举选项 '%s' 的命名级别与枚举 '%s' 不一致：%s（见 05_naming.md）",
				v.Value, enumName, enumVariantNamingHint(enumLevel))
		}
	}
}

// enumVariantNamingHint 返回某级别枚举对选项名的命名要求说明。
func enumVariantNamingHint(level core.ExportLevel) string {
	switch level {
	case core.ExportAll:
		return "全局导出的枚举，选项必须 PascalCase、不含下划线"
	case core.ExportPackage:
		return "本包共享的枚举，选项必须 camelCase、不含下划线"
	default:
		return "本文件私有的枚举，选项必须全小写（可含下划线）"
	}
}

// extractPackageName 从导入路径中提取包名
func extractPackageName(path string) string {
	// "fmt" -> "fmt"
	// "utils/helper" -> "helper"
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[i+1:]
		}
	}
	return path
}

// extractFuncName 从函数调用表达式中提取函数名
func (a *Analyzer) extractFuncName(expr *parser.CallExpr) string {
	if id, ok := expr.Func.(*parser.Identifier); ok {
		return id.Value
	}
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		// 多段限定名（sync.Mutex.From 这类三段以上）也要能取全名：
		// 否则区域继承判定（IsFuncInherited）会因取不到被调名而漏判，
		// arena 值被当堆值释放 → free 非 malloc 内存。
		if parts, ok := dottedParts(infix); ok {
			return strings.Join(parts, ".")
		}
	}
	return ""
}

// isExternalCallSite 判断调用点是否可能命中 extern 函数：裸标识符调用，
// 或点号根是**包**（pkg.fn）的限定调用。方法调用 `obj.method()` 的点号根是
// 实例/值，不属 extern 范畴（即便方法名与某包 extern 同名，如 `exit`）。
func isExternalCallSite(a *Analyzer, expr *parser.CallExpr) bool {
	if _, ok := expr.Func.(*parser.Identifier); ok {
		return true
	}
	infix, ok := expr.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	root := rootIdentifier(infix.Left)
	if root == nil {
		return false
	}
	// 点号根若是包名 → 包限定调用（可能在调包内 extern）。
	if sym := a.st.Resolve(root.Value); sym != nil && sym.Kind == SymPackage {
		return true
	}
	return false
}

// checkCallTargetDefined 检查调用目标是否已定义
// 把链接期的 undefined symbol 错误提前到语义分析阶段
func (a *Analyzer) checkCallTargetDefined(expr *parser.CallExpr, funcName string) {
	pos := expr.GetPos()

	// 普通调用: foo(...) 或闭包变量调用 add5(...)
	if id, ok := expr.Func.(*parser.Identifier); ok {
		if sym := a.st.Resolve(id.Value); sym != nil {
			if sym.Kind == SymPackage {
				a.diags.Error(pos, "'%s' 是包名，不能作为函数调用", id.Value)
				return
			}
			if sym.Kind == SymStruct && sym.Type != nil && sym.Type.Kind != core.TypeStruct &&
				sym.Type.Kind != core.TypeEnum {
				// 数值别名转换：Small(x)（多参数/非数值在 analyzeCallExpr 已诊断）
				if len(expr.Args) != 1 {
					a.diags.Error(pos, "类型 '%s' 的转换需要 1 个参数，得到 %d 个",
						id.Value, len(expr.Args))
				}
				return
			}
			if sym.Kind == SymStruct || sym.Kind == SymEnum {
				if sym.Type != nil && sym.Type.Kind == core.TypeStruct {
					a.diags.Error(pos, "类型 '%s' 不能作为函数调用（结构体请使用字面量）", id.Value)
				} else {
					a.diags.Error(pos, "类型 '%s' 不能作为函数调用", id.Value)
				}
				return
			}
			// 其他符号（变量/常量/函数）视为可调用目标
			return
		}
		if _, ok := a.fnAsts[funcName]; ok {
			return // 本地泛型函数等（未注册到符号表）
		}
		// 包内短名调用（包文件体内的调用 / 标准库预编译模式 / 泛型特化体——
		// 特化体节点的源文件属于包文件，即使当前分析的是主程序也按包窗口豁免）
		if (a.program != nil && a.program.PackageName != "main") || pos.File != a.filePath {
			matched := false
			for name := range a.fnAsts {
				if strings.HasSuffix(name, "."+funcName) {
					matched = true
					break
				}
			}
			// **本文件私有函数**（小写开头的包级函数，05_naming.md §4）：
			// fnAsts 的登记键是带文件哈希的内部唯一名 `pkg._f<hash>_name`
			// （registerPackageFileDecls），后缀匹配 `.<name>` 永远落空。
			// 未导出**泛型**函数走的就是这条路：它的特化体在
			// AnalyzeSpecializedFunc 窗口里重新分析，裸短名调用同一文件里的
			// 私有泛型辅助函数 → 误报「未定义的函数」。
			// 实测：`sort.nsr` 里 `sortBy` 调用同文件私有 `partition3By` 等
			// 泛型辅助函数，整个 sort 标准库无法编译。
			if !matched && a.currentPkg != "" && a.currentFile != "" &&
				!strings.Contains(funcName, ".") {
				if _, ok := a.fnAsts[core.FilePrivateQualifiedName(a.currentPkg, a.currentFile, funcName)]; ok {
					matched = true
				}
			}
			if matched {
				// 包内文件私有函数只能由声明文件调用（05_naming.md）
				if a.pkgVisibleFns != nil && !a.pkgVisibleFns[funcName] {
					if file, ok := a.pkgPrivateFns[funcName]; ok {
						a.diags.Error(pos,
							"函数 '%s' 是文件私有（声明于 %s），不能跨文件调用",
							funcName, filepath.Base(file))
					} else {
						a.diags.Error(pos, "未定义的函数 '%s'", funcName)
					}
					return
				}
				return
			}
		}
		// intrinsic 短名调用：泛型特化分析窗口中 __print 等限定名不可见，
		// AllowIntrinsic 时放行（访问控制已在 checkIntrinsicAccess 处理）
		if a.AllowIntrinsic && strings.HasPrefix(funcName, "__") {
			return
		}
		a.diags.Error(pos, "未定义的函数 '%s'", funcName)
		return
	}

	// 包限定/方法调用: pkg.Func(...) 或 obj.method(...)
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if left, ok := infix.Left.(*parser.Identifier); ok {
			if right, ok := infix.Right.(*parser.Identifier); ok {
				leftSym := a.st.Resolve(left.Value)
				if leftSym == nil {
					return // 左侧未定义由其他检查负责
				}
				if leftSym.Kind == SymPackage {
					// 包限定调用：fnAsts 覆盖泛型/非泛型，符号表覆盖 intrinsic 等
					if _, ok := a.fnAsts[funcName]; ok {
						return
					}
					if sym := a.st.Resolve(funcName); sym != nil {
						return
					}
					// 包限定 + 显式类型实参 `lib.Wrap<i64>(...)`：funcName 为
					// `lib.Wrap<i64>`，登记名是 `lib.Wrap`。剥掉 `<...>` 再查。
					if bi := strings.IndexByte(funcName, '<'); bi >= 0 {
						base := funcName[:bi]
						if _, ok := a.fnAsts[base]; ok {
							return
						}
						if sym := a.st.Resolve(base); sym != nil {
							return
						}
					}
					a.diags.Error(pos, "包 '%s' 中未定义函数 '%s'", left.Value, right.Value)
					return
				}
				// 方法调用：仅当接收者类型已知为结构体时检查方法存在
				if leftSym.Type != nil && leftSym.Type.Kind == core.TypeStruct {
					typeName := leftSym.Type.Name
					if a.methodDefined(typeName, right.Value) {
						return
					}
					// 泛型类型名（Result<int> → Result）
					if idx := strings.IndexByte(typeName, '<'); idx > 0 {
						if a.methodDefined(typeName[:idx], right.Value) {
							return
						}
					}
					a.diags.Error(pos, "类型 '%s' 没有方法 '%s'", typeName, right.Value)
				}
			}
		}
	}
}

// methodDefined 检查类型方法是否已定义（符号表或 fnAsts）
func (a *Analyzer) methodDefined(typeName, method string) bool {
	full := typeName + "." + method
	if _, ok := a.fnAsts[full]; ok {
		return true
	}
	if sym := a.st.Resolve(full); sym != nil {
		return true
	}
	return false
}

// isKnownIdentifier 检查标识符是否是已知的类型名/包名/关键字
// 用于避免对已知类型名、包名等误报"未定义标识符"
func (a *Analyzer) isKnownIdentifier(name string) bool {
	// 内置类型名
	switch name {
	case "i64", "f64", "bool", "string", "void", "ptr", "nil",
		"i8", "i16", "i32", "i128",
		"u8", "u16", "u32", "u64", "u128",
		"f32", "true", "false",
		"chan",   // 通道构造命名空间：chan.new(...)
		"mem",    // 内存原语命名空间：mem.alloc(...)（仅 unsafe 块内可用）
		"Option": // 内建 Option 构造命名空间：Option.Some(v) / Option.None（D303）
		return true
	}
	// 已注册的结构体/枚举类型名
	if sym := a.st.Resolve(name); sym != nil {
		if sym.Kind == SymStruct || sym.Kind == SymEnum {
			return true
		}
	}
	// 已注册的包名
	for _, imp := range a.program.Imports {
		pkgName := extractPackageName(imp.Path)
		if imp.Alias != nil {
			pkgName = imp.Alias.Value
		}
		if pkgName == name {
			return true
		}
	}
	// fnAsts 中的函数名（可能被用作值/前向引用）
	if _, ok := a.fnAsts[name]; ok {
		return true
	}
	// 调试
	// fmt.Printf("[DEBUG] isKnownIdentifier(%s) -> false\n", name)
	return false
}

// checkIntrinsicAccess 检查 __ 前缀函数的访问权限
// 规则：__ 前缀的函数只能在标准库包内调用，用户代码禁止直接调用
func (a *Analyzer) checkIntrinsicAccess(funcName string, pos core.SourcePos) {
	// 如果允许内部函数调用（标准库预编译），直接跳过
	if a.AllowIntrinsic {
		return
	}

	// 提取非限定名部分
	name := funcName
	if idx := strings.LastIndex(funcName, "."); idx >= 0 {
		name = funcName[idx+1:]
	}

	// 检查是否是 __ 前缀
	if !strings.HasPrefix(name, "__") {
		return
	}

	// 用户代码禁止调用内部函数
	a.diags.Error(pos, "禁止直接调用内部函数 '%s'，请使用标准库公开 API", funcName)
}

// ---- 跨边界所有权修饰符（并发规范 ESC语法与语义.md §2.4）----

// crossModifierOf 返回表达式最外层的跨边界修饰符（move/clone/share）。
// 形如 `<expr>.move()` / `<expr>.clone()` / `<expr>.share()`；否则返回 ""。
func crossModifierOf(arg parser.Expr) string {
	call, ok := arg.(*parser.CallExpr)
	if !ok || len(call.Args) != 0 {
		return ""
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return ""
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok {
		return ""
	}
	switch right.Value {
	case "move", "clone", "share":
		return right.Value
	}
	return ""
}

// isCrossValueType 跨任务/通道边界必须显式选择所有权策略的值类型：
// string、数组、Map、结构体、闭包（规范 §2.4）。标量按值复制，句柄
// （Chan/Shared）按句柄共享，不在此列。
func isCrossValueType(t *core.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case core.TypeString, core.TypeArray, core.TypeMap, core.TypeStruct, core.TypeFunc:
		return true
	}
	return false
}

// needsCrossModifier 判断实参是否为「裸变量跨边界」：只有变量才代表
// 已经存在的所有权需要显式转移；字面量/新建值（`Msg{...}`、`"a"+"b"`）
// 本身没有别的持有者，无需修饰。
func (a *Analyzer) needsCrossModifier(arg parser.Expr) bool {
	id, ok := arg.(*parser.Identifier)
	if !ok {
		return false
	}
	return isCrossValueType(InferExprType(id, a.st))
}

// exprName 诊断用的表达式名（裸变量取变量名）。
func exprName(e parser.Expr) string {
	if id, ok := e.(*parser.Identifier); ok {
		return id.Value
	}
	return "值"
}

// descKeyOf 释放描述表的类型 key。
//
// **必须带包名**：`parser.Case` 与用户程序里的 `Case` 是两个不同类型，
// 若共用裸名做 key，后者的 @N 索引会指向前者的描述片段 → 释放错描述
// （实测跨包同名结构体时 ndrop 释放了全局字符串字面量，ASan bad-free）。
func descKeyOf(t *core.Type) string {
	if t == nil {
		return ""
	}
	if t.Pkg != "" {
		return t.Pkg + "." + t.Name
	}
	return t.Name
}

// methodKeyOf 方法在符号表/效果表/释放表中的唯一 key。
//
// 与 descKeyOf 同因：不同包可以有同名结构体（`net.Conn` / `tls.Conn`），
// 裸 `Conn.Write` 会让后加载包的方法覆盖先加载包的方法——实测用户自定义
// `Conn.Write` 被解析成 `net.Conn.Write`（参数数量诊断、运行期执行 net 的
// 实现）。方法 key 必须携带类型所属包名。
func methodKeyOf(t *core.Type, method string) string {
	if t == nil {
		return method
	}
	return descKeyOf(t) + "." + method
}

// methodKeyForName 按「类型名 + 当前包」构造方法 key（注册路径没有 *core.Type）。
func methodKeyForName(pkg, typeName, method string) string {
	if pkg != "" {
		return pkg + "." + typeName + "." + method
	}
	return typeName + "." + method
}

// rejectWideSlotElement 拒绝「单字槽容器」承载 128 位元素（D378）。
//
// Chan / Option / Shared 的元素槽都固定一个机器字（8 字节），装不下 16 字节
// 的 i128/u128 → 会静默截断成垃圾或越界。编译期统一报错（内存语义缺陷必须
// 编译期暴露，绝不放行）；Task<T> 用双字槽支持 128 位，不在本函数覆盖范围。
func (a *Analyzer) rejectWideSlotElement(kw, inner string, pos core.SourcePos) {
	et := ResolveTypeName(inner, a.st)
	if et == nil || !et.IsInteger() || (et.Kind != core.TypeI128 && et.Kind != core.TypeU128) {
		return
	}
	var why string
	switch kw {
	case "Chan":
		why = "通道消息槽固定 8 字节，无法无损搬运；用 Task<T> 或改传其它类型"
	case "Option":
		why = "Option 块固定 16 字节装不下；直接 i128 运算或用错误元组"
	case "Shared":
		why = "Shared 负载按单字存取，装不下 128 位"
	default:
		why = "单字槽装不下 128 位"
	}
	label := map[string]string{"Chan": "通道", "Option": "Option", "Shared": "Shared"}[kw]
	a.diags.Error(pos, "%s元素类型不能是 128 位整数 '%s'（%s）", label, inner, why)
}
