package nirgen

import (
	"Nsoar/nir"
	"Nsoar/parser"
	"strings"
)

// translateInfix 翻译中缀表达式
func (t *Translator) translateInfix(fn *nir.Function, block *nir.BasicBlock, expr *parser.InfixExpr) nir.Value {
	// 包限定全局值 pkg.Name（读取即拷贝/别名，按类型处理所有权）
	if expr.Operator == "." {
		if lid, ok := expr.Left.(*parser.Identifier); ok {
			if _, isLocal := t.varTypes[lid.Value]; !isLocal && t.loadedPkgNames[lid.Value] {
				if rid, ok := expr.Right.(*parser.Identifier); ok {
					if gi := t.lookupQualifiedGlobal(lid.Value, rid.Value); gi != nil {
						return t.loadGlobalValue(block, gi, t.noCloneGlobal == 0)
					}
				}
			}
		}
	}
	// 枚举成员访问：Color.Red / pkg.Color.Red → 整数索引。
	// 必须在翻译左操作数之前识别：类型名不是运行期变量（生成 val_ref 会引用
	// 未定义符号），包限定形式（pkg.Color）更不能当作字段访问翻译。
	if expr.Operator == "." {
		if enumType, ok := t.enumAccessType(expr.Left); ok {
			if rid, ok := expr.Right.(*parser.Identifier); ok {
				if indices, ok := t.structFieldIndices[enumType]; ok {
					if idx, ok := indices[rid.Value]; ok {
						// 带载荷枚举（D331）：连无载荷变体也要构造标签结构体，
						// 否则同一枚举出现「有的值是结构体、有的是 i64」两种表示。
						if t.isPayloadEnum(enumType) {
							return t.buildEnumVariantValue(fn, block, enumType, rid.Value, idx, nil, nil)
						}
						return &nir.ConstInt{Val: int64(idx)}
					}
				}
			}
		}
	}

	// 值位置的 &&/|| 也按短路语义翻译（此前只有 if/for 条件走 translateCond，
	// `val ok := false && (1/z == 0)` 会立即求值右侧并触发除零）。
	// 合流块交给调用方通过 consumeMergeBlock 接管。
	if expr.Operator == "&&" || expr.Operator == "||" {
		endBlock, val := t.translateCond(fn, block, expr)
		t.switchMergeBlock = endBlock
		return val
	}

	// 字段读取且结果是纯值/字符串：读取不需要容器本体，全局容器不克隆
	// （否则每个 `G.f` 都泄漏一份整容器的深拷贝；结构体本体/数组字段
	// 仍走普通路径，由消费点克隆）。
	readOnlyField := expr.Operator == "." && isReadOnlyScalarType(t.inferTypeFromExprWithContext(expr))
	var left nir.Value
	if readOnlyField {
		left = t.translateReadOnlyRoot(fn, block, expr.Left)
	} else {
		left = t.translateExpr(fn, block, expr.Left)
	}
	block = t.consumeMergeBlock(block)
	right := t.translateExpr(fn, block, expr.Right)
	block = t.consumeMergeBlock(block)

	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}

	// 推断操作数类型（带上下文：覆盖标识符/索引/字段/切片/调用等，避免索引表达式被误判为整数）
	leftType := t.inferTypeFromExprWithContext(expr.Left)
	rightType := t.inferTypeFromExprWithContext(expr.Right)

	// 128 位目标 + 纯常量整数表达式：按目标宽度计算。
	// `val x i128 = maxi64 + 1` 若沿用操作数推断的 i64，会先回绕再符号
	// 扩展成 -2^63；按 i128 计算得到正确的 2^63。无注解的普通表达式
	// （含变量/调用）不受影响——只认字面量/前缀/常量二元组合。
	// 注意只改**结果类型**，操作数仍按各自的推断类型 coerce（i64 → i128
	// 需要真正的 sext；直接把操作数类型声称成 i128 会漏掉转换，生成
	// `add i128` 带 i64 常量/值的非法 IR）。
	constForceTyp := ""
	if h := t.intExprHint; (h == "i128" || h == "u128") &&
		isConstIntExpr(expr.Left) && isConstIntExpr(expr.Right) {
		switch expr.Operator {
		case "+", "-", "*", "/", "%", "&", "|", "^", "&^", "<<", ">>":
			constForceTyp = h
		}
	}

	// 确定操作类型
	typ := leftType
	if typ == "" {
		typ = "i64"
	}

	// 浮点混合运算：整数操作数（字面量或变量）提升为 f64
	// （此前 `PI * 2` 生成 `fmul double %x, 2`，clang 拒绝整型常量作为浮点操作数）
	floatOp := false
	if isFloatNirType(leftType) || isFloatNirType(rightType) {
		switch expr.Operator {
		case "+", "-", "*", "/", "%", "==", "!=", "<", ">", "<=", ">=":
			floatOp = true
			typ = "f64"
			left = t.widenFloatOperand(block, left, leftType)
			right = t.widenFloatOperand(block, right, rightType)
		}
	}

	// 整数运算：确定公共类型并插入拓宽/截断（int8/int16/uint8... 不再按 i64 生成）
	narrowDiv := false  // 窄整数除法/取模：i64 运行时计算后截断
	divResultType := "" // 截断目标类型
	if !floatOp && isIntNirType(leftType) && isIntNirType(rightType) {
		switch expr.Operator {
		case "+", "-", "*":
			typ = t.commonIntNirType(leftType, rightType, expr.Left, expr.Right)
			if constForceTyp != "" {
				typ = constForceTyp
			}
			left = t.coerceNumeric(block, left, leftType, typ)
			right = t.coerceNumeric(block, right, rightType, typ)
		case "/", "%":
			typ = t.commonIntNirType(leftType, rightType, expr.Left, expr.Right)
			if constForceTyp != "" {
				typ = constForceTyp
			}
			if n, ok := parseNirNumeric(typ); ok && n.bits < 64 {
				// 运行时 nsoar_div_i64/mod_i64 按 i64 计算：先拓宽再截断
				left = t.coerceNumeric(block, left, leftType, "i64")
				right = t.coerceNumeric(block, right, rightType, "i64")
				narrowDiv = true
				divResultType = typ
				typ = "i64"
			} else {
				left = t.coerceNumeric(block, left, leftType, typ)
				right = t.coerceNumeric(block, right, rightType, typ)
			}
		case "==", "!=", "<", ">", "<=", ">=":
			typ = t.commonIntNirType(leftType, rightType, expr.Left, expr.Right)
			left = t.coerceNumeric(block, left, leftType, typ)
			right = t.coerceNumeric(block, right, rightType, typ)
		case "&", "|", "^", "&^":
			typ = t.commonIntNirType(leftType, rightType, expr.Left, expr.Right)
			if constForceTyp != "" {
				typ = constForceTyp
			}
			left = t.coerceNumeric(block, left, leftType, typ)
			right = t.coerceNumeric(block, right, rightType, typ)
		case "<<", ">>":
			// 移位结果类型 = 左操作数类型。
			//
			// 窄于 64 位的类型按 i64 计算（NIR 里窄整数以 i64 存储），
			// 结果由 codegen 截断回声明位宽；**i128 必须保持 i128**，
			// 否则左操作数被 trunc 到 i64，codegen 再按 i128 发射移位
			// → LLVM 报类型不匹配（D377）。
			typ = leftType
			calc := "i64"
			if leftType == "i128" || leftType == "u128" {
				calc = leftType
			}
			// 128 位目标 + 常量：按目标宽度计算（`val x i128 = 1 << 64`）。
			if constForceTyp != "" {
				typ = constForceTyp
				calc = constForceTyp
			}
			left = t.coerceNumeric(block, left, leftType, calc)
			right = t.coerceNumeric(block, right, rightType, "i64")
		}
	}
	if constForceTyp != "" {
		t.constExprTyp = typ
	}

	switch expr.Operator {
	case "+":
		// 检查是否是字符串拼接
		if leftType == "string" || rightType == "string" {
			block.AddInst(&nir.StrConcatInst{Result: vr, LHS: left, RHS: right})
		} else {
			block.AddInst(&nir.AddInst{Result: vr, LHS: left, RHS: right, Typ: typ})
		}
	case "-":
		block.AddInst(&nir.SubInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	case "*":
		block.AddInst(&nir.MulInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	case "/":
		if narrowDiv {
			wideID := t.builder.NewVR()
			wide := &nir.VirtualRegister{ID: wideID}
			block.AddInst(&nir.DivInst{Result: wide, LHS: left, RHS: right, Typ: typ})
			block.AddInst(&nir.TruncInst{Result: vr, Val: wide, To: divResultType})
		} else {
			block.AddInst(&nir.DivInst{Result: vr, LHS: left, RHS: right, Typ: typ})
		}
	case "%":
		if narrowDiv {
			wideID := t.builder.NewVR()
			wide := &nir.VirtualRegister{ID: wideID}
			block.AddInst(&nir.ModInst{Result: wide, LHS: left, RHS: right, Typ: typ})
			block.AddInst(&nir.TruncInst{Result: vr, Val: wide, To: divResultType})
		} else {
			block.AddInst(&nir.ModInst{Result: vr, LHS: left, RHS: right, Typ: typ})
		}
	case "==", "!=", "<", ">", "<=", ">=":
		// 字符串比较走运行时（icmp 比较的是指针地址 → "abc"=="abc" 恒为 false）
		// nsoar_string_eq → 0/1；nsoar_string_cmp → -1/0/1；归一化为 i1
		if leftType == "string" || rightType == "string" {
			cmpVRID := t.builder.NewVR()
			cmpVR := &nir.VirtualRegister{ID: cmpVRID}
			if expr.Operator == "==" || expr.Operator == "!=" {
				block.AddInst(&nir.CallInst{Result: cmpVR, Func: "nsoar_string_eq", Args: []nir.Value{left, right}, RetType: "i64"})
				cond := "ne" // eq 结果非 0 → true
				if expr.Operator == "!=" {
					cond = "eq"
				}
				block.AddInst(&nir.ICmpInst{Result: vr, Cond: cond, LHS: cmpVR, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
			} else {
				block.AddInst(&nir.CallInst{Result: cmpVR, Func: "nsoar_string_cmp", Args: []nir.Value{left, right}, RetType: "i64"})
				cond := map[string]string{"<": "slt", ">": "sgt", "<=": "sle", ">=": "sge"}[expr.Operator]
				block.AddInst(&nir.ICmpInst{Result: vr, Cond: cond, LHS: cmpVR, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
			}
		} else if isFloatNirType(leftType) || isFloatNirType(rightType) {
			// 浮点比较用**有序**谓词（o*），只有 `!=` 例外：C 语义里
			// NaN != x 必须为 true，而有序谓词 one（ordered-not-equal）
			// 对 NaN 返回 false。正确谓词是 une（unordered-or-not-equal，D307）。
			fcond := map[string]string{
				"==": "oeq", "!=": "une",
				"<": "olt", ">": "ogt",
				"<=": "ole", ">=": "oge",
			}[expr.Operator]
			block.AddInst(&nir.FCmpInst{Result: vr, Cond: fcond, LHS: left, RHS: right, Typ: typ})
		} else {
			// 无符号类型使用 ult/ugt/ule/uge（此前一律按有符号比较，uint 高位值结果错误）
			icmpCond := map[string]string{
				"==": "eq", "!=": "ne",
				"<": "slt", ">": "sgt",
				"<=": "sle", ">=": "sge",
			}[expr.Operator]
			if _, unsigned, ok := nirIntInfo(typ); ok && unsigned {
				icmpCond = map[string]string{
					"==": "eq", "!=": "ne",
					"<": "ult", ">": "ugt",
					"<=": "ule", ">=": "uge",
				}[expr.Operator]
			}
			block.AddInst(&nir.ICmpInst{Result: vr, Cond: icmpCond, LHS: left, RHS: right, Typ: typ})
		}
	case "&":
		block.AddInst(&nir.BitAndInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	case "|":
		block.AddInst(&nir.BitOrInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	case "^":
		block.AddInst(&nir.BitXorInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	case "&^":
		// 清除位：a &^ b == a & ~b（Go 语义）
		notVRID := t.builder.NewVR()
		notVR := &nir.VirtualRegister{ID: notVRID}
		block.AddInst(&nir.BitNotInst{Result: notVR, Val: right, Typ: typ})
		block.AddInst(&nir.BitAndInst{Result: vr, LHS: left, RHS: notVR, Typ: typ})
	case "<<":
		block.AddInst(&nir.ShlInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	case ">>":
		block.AddInst(&nir.ShrInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	case "&&":
		block.AddInst(&nir.AndInst{Result: vr, LHS: left, RHS: right})
	case "||":
		block.AddInst(&nir.OrInst{Result: vr, LHS: left, RHS: right})
	case ".":
		// 枚举成员访问：Color.Red → 整数索引（带载荷枚举则构造标签结构体）
		if leftID, ok := expr.Left.(*parser.Identifier); ok {
			if _, isType := t.typeNames[leftID.Value]; isType {
				if rightID, ok := expr.Right.(*parser.Identifier); ok {
					// 检查是否是枚举变体
					if indices, ok := t.structFieldIndices[leftID.Value]; ok {
						if idx, ok := indices[rightID.Value]; ok {
							// D331：同一枚举必须保持单一表示——带载荷枚举的
							// 无载荷变体也构造标签结构体
							if t.isPayloadEnum(leftID.Value) {
								return t.buildEnumVariantValue(fn, block,
									leftID.Value, rightID.Value, idx, nil, nil)
							}
							return &nir.ConstInt{Val: int64(idx)}
						}
					}
				}
			}
		}

		// 结构体字段访问：obj.field（receiver 可以是标识符/索引/链式点，如 arr[i].x）
		fieldName := ""
		if id, ok := expr.Right.(*parser.Identifier); ok {
			fieldName = id.Value
		}
		// 从 receiver 类型推断字段类型与索引（标识符经 varTypes；索引/链式经上下文推断）
		fieldType := "i64"
		fieldIndex := 0
		fieldOffset := int64(0)
		obj := left
		objType := ""
		if fieldName != "" {
			structType := t.inferTypeFromExprWithContext(expr.Left)
			// Shared<T>：自动解引用到 T（只读共享值）
			if strings.HasPrefix(structType, "shared_") {
				base := strings.TrimPrefix(structType, "shared_")
				getID := t.builder.NewVR()
				getVR := &nir.VirtualRegister{ID: getID}
				block.AddInst(&nir.CallInst{Result: getVR, Func: "nsoar_shared_get",
					Args: []nir.Value{obj}, RetType: "i8*"})
				obj = getVR
				structType = base
			}
			objType = structType
			// 字段类型与索引：泛型实例的类型串有两种写法（推断得到
			// `Box<lib.Circle>`、特化登记 `lib.Box<Circle>`），直接查表会
			// 落空 → 字段类型退化成默认 i64 → 生成 `load i64` 再当指针用
			// （D377）。统一走 resolveStructFieldType 做名字归一。
			if ft, ok := t.resolveStructFieldType(structType, fieldName); ok {
				fieldType = ft
			} else if f, idxs, ok := builtinStructLayout(structType); ok {
				// 内建泛型结构体（Option<T>）没有源码声明，不在字段表里（D298）
				t.structFields[structType] = f
				t.structFieldIndices[structType] = idxs
				if ft, ok := f[fieldName]; ok {
					fieldType = ft
				}
			}
			if idx, ok := t.resolveStructFieldIndex(structType, fieldName); ok {
				fieldIndex = idx
			}
			// 字段字节偏移（D378）：含 128 位字段的结构体，其后字段偏移不是 index*8。
			fieldOffset = t.structFieldOffset(structType, fieldName)
			// 字段类型必须精确确定（D378）：它决定 load 宽度与槽宽。
			// 查不到说明接收者类型推断失败或字段不存在——静默按 i64
			// 读会让含 128 位字段的结构体偏移错位、描述串错乱。
			// 此时保留 fieldType 的零值（""），由下面统一报错。
			if _, ok := t.resolveStructFieldType(structType, fieldName); !ok {
				if _, _, isBuiltin := builtinStructLayout(structType); !isBuiltin {
					t.addError("无法确定字段 '" + fieldName + "' 的类型：接收者类型为 '" +
						structType + "'")
					fieldType = "i64" // 报错后占位，避免 nil 崩溃
				}
			}
		}
		block.AddInst(&nir.StructGetInst{Result: vr, Obj: obj, Field: fieldName, FieldType: fieldType,
			ObjType: objType, FieldIndex: fieldIndex, FieldOffset: fieldOffset})
		return vr
	default:
		// 未知操作符，生成 add
		block.AddInst(&nir.AddInst{Result: vr, LHS: left, RHS: right, Typ: typ})
	}

	// 释放操作数中产生的临时字符串引用（操作已消费完毕）
	t.releaseFreshValue(block, left, expr.Left)
	t.releaseFreshValue(block, right, expr.Right)

	return vr
}

// translatePrefix 翻译前缀表达式
func (t *Translator) translatePrefix(fn *nir.Function, block *nir.BasicBlock, expr *parser.PrefixExpr) nir.Value {
	right := t.translateExpr(fn, block, expr.Right)
	// 右操作数可能是短路 &&/|| 链（值定义在合流块中）：后续 `!`/取负必须
	// 发在合流块上，否则引用未支配的值（`if !(a && b) { ... }` 生成非法 IR）。
	block = t.consumeMergeBlock(block)

	vrID := t.builder.NewVR()
	vr := &nir.VirtualRegister{ID: vrID}

	switch expr.Operator {
	case "!":
		block.AddInst(&nir.NotInst{Result: vr, Val: right})
	case "-":
		// 按操作数类型取负：整数 0-x / 浮点 0.0-x
		opType := t.inferTypeFromExprWithContext(expr.Right)
		if isFloatNirType(opType) {
			zero := &nir.ConstFloat{Val: 0}
			right = t.widenFloatOperand(block, right, opType)
			block.AddInst(&nir.SubInst{Result: vr, LHS: zero, RHS: right, Typ: "f64"})
		} else {
			if !isIntNirType(opType) {
				opType = "i64"
			}
			zero := &nir.ConstInt{Val: 0}
			block.AddInst(&nir.SubInst{Result: vr, LHS: zero, RHS: right, Typ: opType})
		}
	default:
		return right
	}

	return vr
}

// nirIntInfo 返回 NIR 类型串的整数位宽与符号性
func nirIntInfo(t string) (bits int, unsigned bool, ok bool) {
	n, valid := parseNirNumeric(t)
	if !valid || n.isFloat {
		return 0, false, false
	}
	return n.bits, n.unsigned, true
}

func isIntNirType(t string) bool {
	_, _, ok := nirIntInfo(t)
	return ok
}

// isIntLiteralExpr 判断表达式是否为整数字面量（含带符号字面量），
// 字面量参与运算时按另一侧类型确定公共类型（与语义层一致）。
//
// **128 位字面量（BigValue）不算**：它无法收窄到另一侧类型（i64 装不下），
// 把它当「随上下文适配的字面量」会让 `170141...727 - 100` 按 i64 计算，
// 结果静默截断（D378）。这种字面量必须把整个运算抬到 128 位。
func isIntLiteralExpr(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.IntLit:
		return x.BigValue == ""
	case *parser.PrefixExpr:
		if x.Operator == "-" || x.Operator == "+" {
			return isIntLiteralExpr(x.Right)
		}
	}
	return false
}

// isConstIntExpr 判断表达式是否纯由整数字面量/符号/整数二元运算组成
// （可在 128 位目标下安全地按目标宽度求值）。
func isConstIntExpr(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.IntLit:
		return true
	case *parser.PrefixExpr:
		if x.Operator == "-" || x.Operator == "+" {
			return isConstIntExpr(x.Right)
		}
	case *parser.InfixExpr:
		switch x.Operator {
		case "+", "-", "*", "/", "%", "<<", ">>", "&", "|", "^", "&^":
			return isConstIntExpr(x.Left) && isConstIntExpr(x.Right)
		}
	}
	return false
}

// commonIntNirType 确定整数二元运算的公共类型：
// 同类型取自身；一侧是字面量取另一侧；同符号取位宽较大者；
// 跨符号（已被语义层拒绝）保持左侧，避免生成非法 IR。
func (t *Translator) commonIntNirType(leftType, rightType string, leftExpr, rightExpr parser.Expr) string {
	if leftType == rightType {
		return leftType
	}
	lb, lu, lok := nirIntInfo(leftType)
	rb, ru, rok := nirIntInfo(rightType)
	if !lok {
		return rightType
	}
	if !rok {
		return leftType
	}
	if isIntLiteralExpr(leftExpr) {
		return rightType
	}
	if isIntLiteralExpr(rightExpr) {
		return leftType
	}
	if lu != ru {
		return leftType
	}
	if lb >= rb {
		return leftType
	}
	return rightType
}

// dottedPureName 把纯点号链（a.b.c）解析为完整名；含非标识符段时返回 false。
func dottedPureName(expr parser.Expr) (string, bool) {
	switch e := expr.(type) {
	case *parser.Identifier:
		return e.Value, true
	case *parser.InfixExpr:
		if e.Operator != "." {
			return "", false
		}
		left, ok := dottedPureName(e.Left)
		if !ok {
			return "", false
		}
		right, ok := e.Right.(*parser.Identifier)
		if !ok {
			return "", false
		}
		return left + "." + right.Value, true
	}
	return "", false
}

// enumAccessType 判断 expr 是否为已注册的枚举类型名（Color / pkg.Color）。
// 结构体名即使有字段索引映射也排除，避免把字段访问误判成枚举变体。
func (t *Translator) enumAccessType(expr parser.Expr) (string, bool) {
	name, ok := dottedPureName(expr)
	if !ok || name == "" {
		return "", false
	}
	candidates := []string{name}
	if idx := strings.LastIndex(name, "."); idx >= 0 {
		candidates = append(candidates, name[idx+1:])
	}
	for _, c := range candidates {
		typ := c
		if mapped, ok := t.typeNames[typ]; ok {
			typ = mapped
		}
		if _, isStruct := t.structFields[typ]; isStruct {
			continue
		}
		if _, isEnum := t.structFieldIndices[typ]; isEnum {
			return typ, true
		}
		// 泛型枚举模板名（`Maybe.None` 的 `Maybe`）+ 上下文实例 hint：
		// 用 hint 归一化名（`Maybe<i64>`）识别变体（D380）。
		if _, isTemplate := t.genericEnums[typ]; isTemplate && t.enumInstanceHint != "" {
			base := t.enumInstanceHint
			if i := strings.Index(base, "<"); i >= 0 {
				base = base[:i]
			}
			if base == typ || strings.HasSuffix(base, "."+typ) {
				if _, isEnum := t.structFieldIndices[t.enumInstanceHint]; isEnum {
					return t.enumInstanceHint, true
				}
			}
		}
	}
	return "", false
}

// resolveInfixName 解析 InfixExpr 的完整名称（如 geometry.Point.new）
func resolveInfixName(expr *parser.InfixExpr) string {
	left := ""
	if id, ok := expr.Left.(*parser.Identifier); ok {
		left = id.Value
	} else if infix, ok := expr.Left.(*parser.InfixExpr); ok && infix.Operator == "." {
		left = resolveInfixName(infix)
	}
	right := ""
	if id, ok := expr.Right.(*parser.Identifier); ok {
		right = id.Value
	}
	if left == "" {
		return right
	}
	return left + "." + right
}

// builtinStructLayout 返回**内建泛型结构体**的字段布局。
//
// 内建 `Option<T>` 由 `core.NewOptionType` 合成（`{ ok bool, value T }`），
// 没有源码声明，因此不在 `structFields` 字段表里。缺了它，字段访问会退化成
// 「偏移 0 / i64」并生成非法 IR（`br i1 %ptr`）——这正是
// 「Option<T> 作函数参数」编译失败的根因（D298）。
//
// 只识别 `Option_<后缀>` 形式（与 `core.OptionTypeName` 的命名一致）。
func builtinStructLayout(typeName string) (map[string]string, map[string]int, bool) {
	if !strings.HasPrefix(typeName, "Option_") {
		return nil, nil, false
	}
	// 字段类型必须用**源码类型名**，与用户结构体登记字段表的口径一致
	// （translator.go 里 `fieldType = f.Type.Value`）。返回 NIR 名虽然也能过
	// mapTypeToLLVM，但下游按源码类型判定的地方会看错——例如
	// `fmt.Println(o.value)` 的 Display 约束检查会把 'i8*' 当成类型实参而报
	// 「类型 'i8*' 未实现约束接口 'Display'」（D303 修）。
	valueType := "i64"
	switch strings.TrimPrefix(typeName, "Option_") {
	case "i64":
		valueType = "i64"
	case "f64":
		valueType = "f64"
	case "i1":
		valueType = "bool"
	case "string":
		valueType = "string"
	default:
		valueType = strings.TrimPrefix(typeName, "Option_") // 结构体元素
	}
	return map[string]string{"ok": "bool", "value": valueType},
		map[string]int{"ok": 0, "value": 1}, true
}
