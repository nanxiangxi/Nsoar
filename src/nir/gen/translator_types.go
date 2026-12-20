package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"sort"
	"strconv"
	"strings"
)

// isFloatNirType 判断 NIR 类型字符串是否是浮点类型
// nirCallArgType 间接调用实参的 LLVM 类型（与 codegen mapTypeToLLVM 一致）
func nirCallArgType(t string) string {
	switch {
	case t == "string" || isArrayNIRType(t) || strings.HasPrefix(t, "map"):
		// MAL 句柄编码：数组/Map 是句柄 i64；string 仍是 ARC 指针 i8*。
		if t == "string" {
			return "i8*"
		}
		return "i64"
	case t == "f64" || t == "f32":
		return "double"
	case t == "i1" || t == "bool":
		return "i1"
	}
	// 未知（结构体名/ptr 等）与 codegen mapTypeToLLVM 默认一致
	return "i8*"
}

// isFloatNirType 判断 NIR 类型串是否为浮点。
// 单一来源：数值类型的全部别名表在 parseNirNumeric，这里只读它的 isFloat 位，
// 避免「加了个浮点别名却漏改这里」的分叉。
func isFloatNirType(t string) bool {
	n, ok := parseNirNumeric(t)
	return ok && n.isFloat
}

// isPtrNIRType 判断 NIR 类型串是否为裸指针（"ptr" 或 "ptr_<elem>"）。
func isPtrNIRType(t string) bool {
	return t == "ptr" || strings.HasPrefix(t, "ptr_")
}

// isReadOnlyScalarType 该 NIR 类型的值**读取不需要拥有副本**：
// 数值/bool/裸指针是纯值；string 是 ARC（使用时 retain、不转移容器本体）。
// 读全局容器的这类字段/元素时不必克隆整个容器（克隆只会得到永不释放的
// 临时深拷贝 → 泄漏）。
func isReadOnlyScalarType(t string) bool {
	if t == "" {
		return false
	}
	if t == "string" || t == "bool" || t == "cstr" {
		return true
	}
	if _, ok := parseNirNumeric(t); ok {
		return true
	}
	return isPtrNIRType(t)
}

// ptrNIRElem 返回裸指针 NIR 类型串的元素类型（裸 "ptr" 按字节 i8）。
func ptrNIRElem(t string) string {
	if t == "ptr" {
		return "i8"
	}
	if strings.HasPrefix(t, "ptr_") {
		return strings.TrimPrefix(t, "ptr_")
	}
	return "i8"
}

// widenFloatOperand 浮点混合运算中的整数操作数提升：
// 常数字面量直接转浮点常量；整数变量插入 sitofp。
func (t *Translator) widenFloatOperand(block *nir.BasicBlock, v nir.Value, typ string) nir.Value {
	if typ == "" {
		return v
	}
	if isFloatNirType(typ) {
		// 单精度操作数提升到 f64（混合运算统一按 double 计算，规范 §6 允许拓宽）
		if typ == "f32" {
			vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
			block.AddInst(&nir.FPExtInst{Result: vr, Val: v, To: "f64"})
			return vr
		}
		return v
	}
	switch typ {
	case "i8", "i16", "i32", "i64",
		"u8", "u16", "u32", "u64":
	default:
		return v // 字符串/布尔等不参与浮点提升
	}
	if ci, ok := v.(*nir.ConstInt); ok {
		return &nir.ConstFloat{Val: float64(ci.Val)}
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.SitToFpInst{Result: vr, Val: v})
	return vr
}

// nirNumeric 描述 NIR 类型串对应的数值类别（用于隐式拓宽/显式转换）。
type nirNumeric struct {
	isFloat  bool
	bits     int
	unsigned bool
}

// parseNirNumeric 解析 NIR 类型串中的数值类型。
// NIR 类型串归一化（D358 起只有 i8…i128 / u8…u128 / f32 / f64 一种写法），
// 这里只做位宽与符号性解析。
func parseNirNumeric(t string) (nirNumeric, bool) {
	switch t {
	case "i8":
		return nirNumeric{bits: 8}, true
	case "u8":
		return nirNumeric{bits: 8, unsigned: true}, true
	case "i16":
		return nirNumeric{bits: 16}, true
	case "u16":
		return nirNumeric{bits: 16, unsigned: true}, true
	case "i32":
		return nirNumeric{bits: 32}, true
	case "u32":
		return nirNumeric{bits: 32, unsigned: true}, true
	case "i64":
		return nirNumeric{bits: 64}, true
	case "u64":
		return nirNumeric{bits: 64, unsigned: true}, true
	case "i128":
		return nirNumeric{bits: 128}, true
	case "u128":
		return nirNumeric{bits: 128, unsigned: true}, true
	case "f32":
		return nirNumeric{bits: 32, isFloat: true}, true
	case "f64":
		return nirNumeric{bits: 64, isFloat: true}, true
	}
	return nirNumeric{}, false
}

// coerceNumeric 在 src 与 dst 数值类型不同时插入显式转换指令。
// 规范允许的隐式转换只有拓宽（整数同符号族内、整数→浮点、float32→float64）；
// 语义层已拒绝其他隐式转换，这里的收窄分支只服务于显式转换/字面量声明。
func (t *Translator) coerceNumeric(block *nir.BasicBlock, val nir.Value, src, dst string) nir.Value {
	if val == nil || src == "" || dst == "" || src == dst {
		return val
	}
	// 128 位大字面量（D377）：常量本身就是目标宽度的十进制文本，
	// 不需要任何位宽转换。此前它被当作 i64 做 sext → 高 64 位全填符号位，
	// 值被截断成 -1。
	if ci, ok := val.(*nir.ConstInt); ok && ci.BigVal != "" {
		return val
	}
	sk, ok1 := parseNirNumeric(src)
	dk, ok2 := parseNirNumeric(dst)
	if !ok1 || !ok2 || sk == dk {
		return val
	}
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	switch {
	case !sk.isFloat && !dk.isFloat:
		if sk.bits == dk.bits {
			// 同宽不同符号（如 uint64 → int）：位模式不变，无需指令
			return val
		}
		if sk.bits < dk.bits {
			if sk.unsigned {
				block.AddInst(&nir.ZExtInst{Result: vr, Val: val, To: dst})
			} else {
				block.AddInst(&nir.SExtInst{Result: vr, Val: val, To: dst})
			}
		} else {
			block.AddInst(&nir.TruncInst{Result: vr, Val: val, To: dst})
		}
	case !sk.isFloat && dk.isFloat:
		block.AddInst(&nir.SitToFpInst{Result: vr, Val: val, From: src, To: dst})
	case sk.isFloat && !dk.isFloat:
		block.AddInst(&nir.FPToSiInst{Result: vr, Val: val, From: src, To: dst})
	default:
		if sk.bits < dk.bits {
			block.AddInst(&nir.FPExtInst{Result: vr, Val: val, To: dst})
		} else {
			// 收窄只出现在「f64 表达式初始化 float32 变量」或显式 float32(...)：
			// 变量之间的隐式收窄已被语义层拒绝（§6）
			block.AddInst(&nir.FPTruncInst{Result: vr, Val: val, To: dst})
		}
	}
	return vr
}

// inferTypeFromExpr 从表达式推断类型
func inferTypeFromExpr(expr parser.Expr) string {
	switch e := expr.(type) {
	case *parser.IntLit:
		// 超出 int64 的整数字面量（BigValue）是 128 位常量（D378）
		if e.BigValue != "" {
			return "i128"
		}
		return "i64"
	case *parser.FloatLit:
		return "f64"
	case *parser.StringLit:
		return "string"
	case *parser.BoolLit:
		return "i1"
	case *parser.NilLit:
		return "ptr"
	case *parser.ClosureExpr:
		ret := "i64"
		if len(e.ReturnTypes) > 0 {
			ret = e.ReturnTypes[0].Value
		}
		return fnTypeName(paramTypeNames(e.Params), ret)
	case *parser.ArrayLit:
		return "array"
	case *parser.MapLit:
		return "map"
	case *parser.StructLit:
		if e.Name != nil {
			return e.Name.Value
		}
		return "struct"
	case *parser.SpawnExpr:
		return "task_i64"
	case *parser.SuspendExpr:
		return inferTypeFromExpr(e.Value)
	case *parser.ScopeExpr:
		if e.IsTry {
			// try_scope 的块值由 y> 或最后一条表达式语句产出（规范 §2.6）
			if e.Body != nil {
				for _, s := range e.Body.Stmts {
					if es, ok := s.(*parser.ExprStmt); ok {
						if y, ok := es.Expr.(*parser.YieldExpr); ok {
							return inferTypeFromExpr(y.Value)
						}
					}
				}
				if n := len(e.Body.Stmts); n > 0 {
					if es, ok := e.Body.Stmts[n-1].(*parser.ExprStmt); ok {
						if _, isYield := es.Expr.(*parser.YieldExpr); !isYield {
							return inferTypeFromExpr(es.Expr)
						}
					}
				}
			}
			return "void"
		}
		return "void"
	case *parser.Identifier:
		// 标识符的类型需要从符号表查找，这里返回空
		return ""
	case *parser.InfixExpr:
		// 字符串拼接返回 string 类型
		if e.Operator == "+" {
			leftType := inferTypeFromExpr(e.Left)
			rightType := inferTypeFromExpr(e.Right)
			if leftType == "string" || rightType == "string" {
				return "string"
			}
		}
		// 算术表达式：浮点优先（整数与浮点混合按 f64 计算）
		leftType := inferTypeFromExpr(e.Left)
		rightType := inferTypeFromExpr(e.Right)
		if isFloatNirType(leftType) || isFloatNirType(rightType) {
			return "f64"
		}
		return leftType
	case *parser.CallExpr:
		return "" // 需要 Translator 上下文才能查找函数签名
	case *parser.IndexExpr:
		return "" // 需要从数组/Map类型推断
	case *parser.CastExpr:
		// 数值转换: float*/f* → 浮点，其余数值 → i64
		switch e.Target.Value {
		case "f32", "f64":
			return "f64"
		}
		return "i64"
	case *parser.YieldExpr:
		return inferTypeFromExpr(e.Value)
	case *parser.IfStmt:
		// if 表达式：取第一个 y> 的值的类型
		if value := firstYieldValue(e); value != nil {
			return inferTypeFromExpr(value)
		}
		return "i64"
	case *parser.SwitchStmt:
		if value := firstYieldValueInSwitch(e); value != nil {
			return inferTypeFromExpr(value)
		}
		return "i64"
	case *parser.MatchStmt:
		if value := firstYieldValueInMatch(e); value != nil {
			return inferTypeFromExpr(value)
		}
		return "i64"
	case *parser.AssignExpr:
		return inferTypeFromExpr(e.Right)
	default:
		return ""
	}
}

// firstYieldValue 返回 if 表达式中第一个顶层 y> 的值表达式（else-if 递归）
func firstYieldValue(stmt *parser.IfStmt) parser.Expr {
	if v := firstYieldValueInBlock(stmt.Consequence); v != nil {
		return v
	}
	switch alt := stmt.Alternative.(type) {
	case *parser.IfStmt:
		return firstYieldValue(alt)
	case *parser.BlockStmt:
		return firstYieldValueInBlock(alt)
	}
	return nil
}

func firstYieldValueInBlock(block *parser.BlockStmt) parser.Expr {
	if block == nil {
		return nil
	}
	for _, s := range block.Stmts {
		es, ok := s.(*parser.ExprStmt)
		if !ok {
			continue
		}
		if y, ok := es.Expr.(*parser.YieldExpr); ok {
			return y.Value
		}
	}
	return nil
}

// firstYieldValueInSwitch 返回 switch 表达式第一个 case/default 中 y> 的值
func firstYieldValueInSwitch(stmt *parser.SwitchStmt) parser.Expr {
	for _, c := range stmt.Cases {
		if v := firstYieldValueInBlock(c.Body); v != nil {
			return v
		}
	}
	return firstYieldValueInBlock(stmt.Default)
}

// firstYieldValueInMatch 返回 match 表达式第一个分支（含通配）中 y> 的值
func firstYieldValueInMatch(stmt *parser.MatchStmt) parser.Expr {
	for _, c := range stmt.Cases {
		if v := firstYieldValueInBlock(c.Body); v != nil {
			return v
		}
	}
	return firstYieldValueInBlock(stmt.Wildcard)
}

// splitTopLevelComma 按顶层逗号切分（忽略 <> / [] / () 内的逗号）。
// 用于拆泛型实参列表：`Box<int, []string>` → ["int", "[]string"]。
func splitTopLevelComma(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '[', '(':
			depth++
		case '>', ']', ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	out = append(out, strings.TrimSpace(s[start:]))
	return out
}

// resolveStructFieldType 查结构体字段的 NIR 类型，容忍泛型实例名的写法差异。
//
// 存在的两种写法（D377）：
//   - 推断得到的 `Box<lib.Circle>`（实参带包限定）
//   - 特化登记的 `lib.Box<Circle>`（基础名带包前缀、实参用短名）
//
// 直接 map 查询会落空，导致字段类型推断失败。
func (t *Translator) resolveStructFieldType(typeName, field string) (string, bool) {
	if k := t.resolveStructKey(typeName); k != "" {
		if ft, ok := t.structFields[k][field]; ok {
			return ft, true
		}
	}
	return "", false
}

// resolveStructFieldIndex 同 resolveStructFieldType，返回字段下标。
func (t *Translator) resolveStructFieldIndex(typeName, field string) (int, bool) {
	if k := t.resolveStructKey(typeName); k != "" {
		if idx, ok := t.structFieldIndices[k][field]; ok {
			return idx, true
		}
	}
	return 0, false
}

// structFieldOffset 返回结构体字段的**字节偏移**（D378）。
//
// 偏移 = 前面各字段的槽宽之和（按声明顺序），槽宽由 nir.SlotBytes 决定
// （一字 8 字节 / 128 位两字 16 字节）。历史实现一律用 `FieldIndex * 8`，
// 含 128 位字段的结构体里，该字段之后的字段偏移全错 → 写坏相邻字段。
//
// 返回 -1 表示无法确定（类型未登记/字段不存在），调用方回退旧行为。
func (t *Translator) structFieldOffset(typeName, field string) int64 {
	// 枚举（含 tagged 名）：查预计算的字节偏移表（按变体内槽宽累加）——
	// 枚举的 indices 是「槽号」不是「声明序号」，不能走下面的前缀和逻辑。
	if offs, ok := t.enumFieldOffsets[typeName]; ok {
		if off, ok := offs[field]; ok {
			return off
		}
	}
	key := t.resolveStructKey(typeName)
	if key == "" {
		return -1
	}
	if offs, ok := t.enumFieldOffsets[key]; ok {
		if off, ok := offs[field]; ok {
			return off
		}
	}
	if offs, ok := t.enumFieldOffsets[enumTaggedTypeName(key)]; ok {
		if off, ok := offs[field]; ok {
			return off
		}
	}
	fields, ok := t.structFields[key]
	if !ok {
		return -1
	}
	indices, ok := t.structFieldIndices[key]
	if !ok {
		return -1
	}
	target, ok := indices[field]
	if !ok {
		return -1
	}
	// 按声明顺序遍历前面的字段，累加槽宽
	ordered := make([]string, 0, len(fields))
	for name, idx := range indices {
		if idx < target {
			ordered = append(ordered, name)
		}
	}
	sort.Slice(ordered, func(i, j int) bool {
		return indices[ordered[i]] < indices[ordered[j]]
	})
	var off int64
	for _, name := range ordered {
		off += t.fieldStorageSize(fields[name])
	}
	return off
}

// resolveStructKey 把结构体类型串归一成 structFields 里实际登记的 key。
//
// 泛型实例存在两种写法（D377）：
//   - 推断得到的 `Box<lib.Circle>`（实参带包限定）
//   - 特化登记的 `lib.Box<Circle>`（基础名带包前缀、实参用短名）
//
// 直接 map 查询会落空，导致字段类型/下标取不到。
func (t *Translator) resolveStructKey(typeName string) string {
	if typeName == "" {
		return ""
	}
	if _, ok := t.structFields[typeName]; ok {
		return typeName
	}
	if _, ok := t.structFieldIndices[typeName]; ok {
		return typeName
	}
	// 包内短名优先解析到 currentPkg（多包同名类型时裸名键会被覆盖）。
	if t.currentPkg != "" && !strings.Contains(typeName, ".") {
		q := t.currentPkg + "." + typeName
		if _, ok := t.structFields[q]; ok {
			return q
		}
		if _, ok := t.structFieldIndices[q]; ok {
			return q
		}
	}
	// 短名 → 包限定 NIR 类型名（结构体按 pkg.Type 登记）。
	if mapped, ok := t.typeNames[typeName]; ok && mapped != typeName {
		if _, ok := t.structFields[mapped]; ok {
			return mapped
		}
		if _, ok := t.structFieldIndices[mapped]; ok {
			return mapped
		}
	}
	// 包限定类型名（`nir.Function`、`lib.Box`）：structFields/structFieldIndices
	// 按短名登记（`Function`/`Box`）。推断得到的类型串可能保留包前缀，
	// 直接查落空 → 字段类型退化为 i64 → 链式访问（`f.blocks[0].instrs`）崩溃。
	// 回退：去包前缀后用短名再查（仅非泛型名；泛型名走下方 <...> 逻辑）。
	if strings.Index(typeName, "<") < 0 {
		if j := strings.LastIndex(typeName, "."); j >= 0 {
			shortName := typeName[j+1:]
			if _, ok := t.structFields[shortName]; ok {
				return shortName
			}
			if _, ok := t.structFieldIndices[shortName]; ok {
				return shortName
			}
		}
	}
	i := strings.Index(typeName, "<")
	if i < 0 {
		return ""
	}
	base := typeName[:i]
	inner := strings.TrimSuffix(typeName[i+1:], ">")
	args := splitTopLevelComma(inner)
	baseShort := base
	if j := strings.LastIndex(base, "."); j >= 0 {
		baseShort = base[j+1:]
	}
	short := make([]string, len(args))
	for k, a := range args {
		if j := strings.LastIndex(a, "."); j >= 0 {
			short[k] = a[j+1:]
		} else {
			short[k] = a
		}
	}
	// 基础名的包限定形式：推断得到 `Box<lib.Circle>` 的 base 是短名 `Box`，
	// 而特化登记键可能是 `lib.Box<Circle>`（基础名带包前缀）。用
	// resolveGenericBase 把 base 归一到「包名.短名」，补上该候选。
	pkgBase := t.resolveGenericBase(base)
	candidates := []string{
		base + "<" + strings.Join(short, ",") + ">",
		baseShort + "<" + strings.Join(short, ",") + ">",
		base + "<" + strings.Join(args, ",") + ">",
		baseShort + "<" + strings.Join(args, ",") + ">",
	}
	if pkgBase != base && pkgBase != baseShort {
		candidates = append(candidates,
			pkgBase+"<"+strings.Join(short, ",")+">",
			pkgBase+"<"+strings.Join(args, ",")+">")
	}
	for _, c := range candidates {
		if _, ok := t.structFields[c]; ok {
			return c
		}
		if _, ok := t.structFieldIndices[c]; ok {
			return c
		}
	}
	// 兜底：按短基础名匹配。但**跳过含裸类型参数**的候选（如 `lib.Box<T>`）——
	// 那是泛型函数体内 `Box<T>{...}` 触发的「未解析特化」，其字段类型仍是 T，
	// 命中它会让字段类型推断停在 T 而非真实类型（跨包泛型 D378）。
	var found string
	n := 0
	for k := range t.structFields {
		ki := strings.Index(k, "<")
		if ki < 0 {
			continue
		}
		kb := k[:ki]
		if j := strings.LastIndex(kb, "."); j >= 0 {
			kb = kb[j+1:]
		}
		if kb != baseShort {
			continue
		}
		// 跳过实参里有裸类型参数（单大写字母 T/U/V/K…）的键
		if rawArgs := k[ki+1 : len(k)-1]; containsBareTypeParam(rawArgs) {
			continue
		}
		found = k
		n++
	}
	if n == 1 {
		return found
	}
	// 非泛型的跨包短名（D377）：字段类型推断出 `Circle`，而登记键是
	// `lib.Circle`。按「短名相同」匹配唯一候选。
	if !strings.Contains(typeName, "<") && !strings.Contains(typeName, ".") {
		var found2 string
		n2 := 0
		for k := range t.structFields {
			short2 := k
			if j := strings.LastIndex(short2, "."); j >= 0 {
				short2 = short2[j+1:]
			}
			if short2 == typeName {
				found2 = k
				n2++
			}
		}
		if n2 == 1 {
			return found2
		}
	}
	return ""
}

// containsBareTypeParam 判断逗号分隔的类型实参串里是否有裸类型参数
// （单个大写字母，如 T / U / V / K）。
func containsBareTypeParam(argsCSV string) bool {
	for _, a := range splitTopLevelComma(argsCSV) {
		a = strings.TrimSpace(a)
		if len(a) == 1 && a[0] >= 'A' && a[0] <= 'Z' {
			return true
		}
	}
	return false
}

func (t *Translator) arrayElemTypeOf(recv parser.Expr) string {
	recvType := t.inferTypeFromExprWithContext(recv)
	return arrayElemNIRType(recvType)
}

// containerLitNIRType 推断数组/Map 字面量的完整 NIR 类型：
// 元素/值类型递归展开，嵌套容器保留层级（[][]i64、map[string][]i64）。
// 只返回 "array"/"map" 会让链式下标按 i8* 读取 → IR 类型错误。
func (t *Translator) containerLitNIRType(expr parser.Expr) string {
	switch e := expr.(type) {
	case *parser.ArrayLit:
		elem := "i64"
		if len(e.Elems) > 0 {
			if inner := t.inferTypeFromExprWithContext(e.Elems[0]); inner != "" {
				elem = inner
			}
		} else if e.TypeHint != nil {
			// 空数组类型提示: []int{} → "[]i64"。
			// 泛型体里的 `[]U{}`：U 是当前特化的类型参数，必须先按
			// currentTypeParams 换具体类型，否则 typeNames 查不到 → 退化成
			// i64，`out.push(f(x))` 与元素类型 string 冲突（D229）。
			elem = e.TypeHint.Value
			if t.currentTypeParams != nil {
				if concrete, ok := t.currentTypeParams[elem]; ok {
					elem = concrete
				}
			}
			if mapped, ok := t.typeNames[elem]; ok {
				elem = mapped
			}
		}
		return "[]" + elem
	case *parser.MapLit:
		val := "i64"
		if len(e.Vals) > 0 {
			if inner := t.inferTypeFromExprWithContext(e.Vals[0]); inner != "" {
				val = inner
			}
		}
		return "map[string]" + val
	}
	return ""
}

func (t *Translator) inferTypeFromExprWithContext(expr parser.Expr) string {
	switch e := expr.(type) {
	case *parser.IntLit:
		// 超出 int64 的整数字面量（BigValue）是 128 位常量（D378）
		if e.BigValue != "" {
			return "i128"
		}
		return "i64"
	case *parser.FloatLit:
		return "f64"
	case *parser.StringLit:
		return "string"
	case *parser.BoolLit:
		return "i1"
	case *parser.NilLit:
		return "ptr"
	case *parser.ClosureExpr:
		ret := "i64"
		if len(e.ReturnTypes) > 0 {
			ret = e.ReturnTypes[0].Value
		}
		return fnTypeName(paramTypeNames(e.Params), ret)
	case *parser.ArrayLit:
		return t.containerLitNIRType(e)
	case *parser.MapLit:
		return t.containerLitNIRType(e)
	case *parser.StructLit:
		// 翻译期已确定的泛型实例名（AST 保持源码原样，避免跨单态化污染）
		if name, ok := t.structLitTypeNames[e]; ok {
			return name
		}
		if e.Name != nil {
			return e.Name.Value
		}
		return "struct"
	case *parser.SpawnExpr:
		if call, ok := e.Call.(*parser.CallExpr); ok {
			// 多返回 spawn：翻译层合成隐藏结果结构体，Task<T> 的 T 是该结构体。
			if def := t.multiReturnCallee(call); def != nil && len(def.MultiRetTypes) > 0 {
				return "task___TaskResult_" + strconv.Itoa(int(e.ID))
			}
			return "task_" + t.inferCallReturnType(call)
		}
		return "task_i64"
	case *parser.SuspendExpr:
		return t.inferTypeFromExprWithContext(e.Value)
	case *parser.ScopeExpr:
		if e.IsTry {
			// 语义层已在块作用域内回填块值类型（块内变量退出后不可见）
			if e.ValueType != "" {
				if typ := t.nirTypeOfSource(e.ValueType); typ != "" {
					return typ
				}
			}
			if typ := t.inferScopeValueType(e.Body); typ != "" {
				return typ
			}
			return "void"
		}
		return "void"
	case *parser.Identifier:
		// 从变量类型表查找。内部别名（__error_N / captured_xxx 等）在
		// varTypes 中存的是真实变量名，类型需查 varActualTypes
		// （否则 handler 内的 error 会被推断成 "__error_N"）。
		if vt, ok := t.varTypes[e.Value]; ok {
			if strings.HasPrefix(vt, "__") && !strings.Contains(vt, ".") {
				if at, ok := t.varActualTypes[e.Value]; ok {
					return at
				}
			}
			return vt
		}
		// 全局常量/变量
		if gi := t.lookupGlobal(e.Value); gi != nil {
			return t.globalTypeString(gi)
		}
		// 顶层标量常量（旧路径）
		if gt, ok := t.globalConstTypes[e.Value]; ok {
			return gt
		}
		// 具名函数作为一等值：返回函数类型串（fn_<参数个数>_<返回类型>）。
		if _, def := t.namedFunctionValue(e.Value); def != nil {
			return fnTypeName(nirParamTypeNames(def.Params), def.ReturnType)
		}
		return ""
	case *parser.PrefixExpr:
		// 逻辑非返回 bool 类型
		if e.Operator == "!" {
			return "i1"
		}
		// 取负返回操作数类型
		return t.inferTypeFromExprWithContext(e.Right)
	case *parser.InfixExpr:
		// 包限定具名函数 / 静态方法作为一等值：pkg.Func、Type.static
		if name, ok := dottedFunctionName(e); ok &&
			(t.isPackageFunctionValue(name) || t.isStaticMethodValueName(name)) {
			if _, def := t.namedFunctionValue(name); def != nil {
				return fnTypeName(nirParamTypeNames(def.Params), def.ReturnType)
			}
		}
		// 实例方法值：绑定接收者后参数表不含 self
		if _, def, bound, ok := t.methodValueTarget(e); ok && bound {
			return fnTypeName(nirParamTypeNames(def.Params[1:]), def.ReturnType)
		}
		// 包限定全局值 pkg.Name
		if e.Operator == "." {
			if lid, ok := e.Left.(*parser.Identifier); ok && t.loadedPkgNames[lid.Value] {
				if rid, ok := e.Right.(*parser.Identifier); ok {
					if gi := t.lookupQualifiedGlobal(lid.Value, rid.Value); gi != nil {
						return t.globalTypeString(gi)
					}
				}
			}
		}
		// 枚举成员访问：Color.Red / pkg.Color.Red → "i64"
		if e.Operator == "." {
			if enumName, ok := t.enumAccessType(e.Left); ok {
				// 带载荷枚举（D331）：无载荷变体也是标签结构体
				if t.isPayloadEnum(enumName) {
					return enumTaggedTypeName(enumName)
				}
				return "i64"
			}
			// 结构体字段访问：receiver 可以是标识符/索引/链式点（p.x、arr[i].x、a.b.c）
			// → 按 receiver 类型查字段类型（避免误推断为结构体本身）
			if rightID, ok := e.Right.(*parser.Identifier); ok {
				leftType := t.inferTypeFromExprWithContext(e.Left)
				if strings.HasPrefix(leftType, "shared_") {
					leftType = strings.TrimPrefix(leftType, "shared_")
				}
				// 泛型结构体的字段类型：receiver 类型串可能是
				// `Box<lib.Circle>`（带包限定实参），而 structFields 登记的是
				// 特化后的规范名（`lib.Box<Circle>`）。直接查会落空 →
				// 字段类型推断失败 → 后续方法调用返回 void（D377）。
				// 统一走 resolveStructFieldType 做名字归一。
				if ft, ok := t.resolveStructFieldType(leftType, rightID.Value); ok {
					return ft
				}
				// 内建泛型结构体（Option<T>）没有源码声明，structFields 里
				// 查不到；字段访问的翻译路径有 builtinStructLayout 兜底，
				// 但泛型实参/方法返回类型推断也必须走同一布局，否则
				// `fmt.ToString(o.ok)` 会把 o.ok 推断成整个 Option_i64
				// →「Option_i64 未实现 Display」。
				if fields, _, ok := builtinStructLayout(leftType); ok {
					if ft, ok := fields[rightID.Value]; ok {
						return ft
					}
				}
			}
		}
		// 比较运算返回 bool 类型
		switch e.Operator {
		case "==", "!=", "<", ">", "<=", ">=":
			return "i1"
		}
		// 逻辑运算返回 bool 类型
		if e.Operator == "&&" || e.Operator == "||" {
			return "i1"
		}
		// 子表达式类型只推断一次。
		//
		// 此前 `+` 分支与算术分支各推一遍 left/right，链式 `a+b+c+...`
		// 的推断次数按 2^深度 爆炸（28 个 `+` 要 180 秒，实测）。
		leftType := t.inferTypeFromExprWithContext(e.Left)
		rightType := t.inferTypeFromExprWithContext(e.Right)
		// 字符串拼接返回 string 类型
		if e.Operator == "+" {
			if leftType == "string" || rightType == "string" {
				return "string"
			}
		}
		// 算术表达式：浮点优先（整数与浮点混合按 f64 计算）
		if isFloatNirType(leftType) || isFloatNirType(rightType) {
			return "f64"
		}
		// 整数二元运算按公共类型（与语义层 commonIntegerType 一致），
		// 否则窄类型与 int 运算会推断成窄类型，插入非法转换。
		switch e.Operator {
		case "+", "-", "*", "/", "%", "&", "|", "^", "&^":
			return t.commonIntNirType(leftType, rightType, e.Left, e.Right)
		}
		return leftType
	case *parser.CallExpr:
		// 从函数调用推断返回类型
		return t.inferCallReturnType(e)
	case *parser.ErrorHandlerExpr:
		// !> 的结果是被调用函数的成功值（元组 {value, error} 的 value）。
		// 传播形态与处理形态类型相同。
		inner := t.inferTypeFromExprWithContext(e.Expr)
		return tupleValueTypeName(inner)
	case *parser.IndexExpr:
		// 从数组/Map 的有效类型推断元素/值类型。
		// 左侧不一定是标识符：a[1][0]、m["k"][0] 等链式下标需要递归推断。
		vt := ""
		if id, ok := e.Left.(*parser.Identifier); ok {
			vt = t.varTypes[id.Value]
		}
		if vt == "" {
			vt = t.inferTypeFromExprWithContext(e.Left)
		}
		// Map 下标：任意键类型都返回值类型 V（不能只认 map[string]——
		// D350 泛型键后 map[i64]string / map[Color]i128 等的取值类型此前
		// 退化成 i64，导致 m[k] 被当整数用，字符串值按指针数值打印、i128
		// 值被截断）。数组元素类型在下方处理。
		if strings.HasPrefix(vt, "map[") {
			if _, valType := splitMapNIRType(vt); valType != "" {
				return valType
			}
			return "i64"
		}
		// []T / [N]T → 元素类型 T
		if elem := arrayElemNIRType(vt); elem != "" {
			return elem
		}
		if vt == "string" {
			return "string"
		}
		return "i64"
	case *parser.SliceExpr:
		// 切片结果总是动态切片 []T（定长数组切片后长度不再固定）。
		if elem := arrayElemNIRType(t.inferTypeFromExprWithContext(e.Left)); elem != "" {
			return "[]" + elem
		}
		return t.inferTypeFromExprWithContext(e.Left)
	case *parser.CastExpr:
		// 类型转换: float(x) → f64 / int(f) → i64（经 typeNames 映射）
		if mapped, ok := t.typeNames[e.Target.Value]; ok {
			return mapped
		}
		return e.Target.Value
	case *parser.YieldExpr:
		return t.inferTypeFromExprWithContext(e.Value)
	case *parser.IfStmt:
		// if 表达式：取第一个 y> 的值类型
		return t.inferIfExprValueType(e)
	case *parser.SwitchStmt:
		return t.inferSwitchExprValueType(e)
	case *parser.MatchStmt:
		return t.inferMatchExprValueType(e)
	case *parser.AssignExpr:
		return t.inferTypeFromExprWithContext(e.Right)
	default:
		return ""
	}
}

// isExported 检查是否导出
func isExported(name string) bool {
	if len(name) == 0 {
		return false
	}
	return name[0] >= 'A' && name[0] <= 'Z'
}

// emitMapSetDesc 发射「带值描述的 Map 写入」。
//
// 运行时入口 nsoar_map_set_desc_<key> 的签名是
//
//	(map, key, vptr, valDesc, valSize)
//
// 值先落到栈临时槽再传地址（D378）：128 位值能整块拷进节点值槽，
// 运行期不关心值有多宽。窄整数按 i64 落槽（与既有约定一致）。
func (t *Translator) emitMapSetDesc(block *nir.BasicBlock, m, key, val nir.Value,
	keyType, valType string, dropSrc bool) {
	// P2b-2b：内联值结构体 → 先按字段复制到栈临时槽（ARC 感知：string /
	// 函数值字段 retain，嵌套值结构体递归），再把槽按 valSize 拷入节点值槽。
	// 直接按字节传源本体会共享 ARC 引用，源变量析构后 Map 成悬垂（实测）。
	if sz, ok := t.valueStructSize(valType); ok {
		slot := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.StackAllocInst{Result: slot, Size: sz})
		block.AddInst(&nir.InlineCopyInst{Result: slot, Src: val, Type: valType})
		// 源是**新建临时对象**（字面量/调用结果）：inline_copy 已按 ARC 复制
		// 出容器需要的那份引用，源自身的引用必须在这里释放，否则每个
		// `m[k] = T{...}` 都泄漏一份结构体（S7-R4 实测）。
		if dropSrc {
			block.AddInst(&nir.CallInst{Func: "nsoar_drop_desc",
				Args:    []nir.Value{val, t.descArg(valType), &nir.ConstCString{Val: ""}},
				RetType: "void"})
		}
		block.AddInst(&nir.CallInst{Func: "nsoar_map_set_desc" + nir.MapEntrySuffix(keyType),
			Args: []nir.Value{m, key, slot, t.descArg(valType),
				&nir.ConstInt{Val: sz}},
			RetType: "void"})
		return
	}
	slotBytes := nir.SlotBytes(valType)
	if slotBytes < 8 {
		slotBytes = 8
	}
	// 槽是一字宽（8 字节），值却可能是窄整数/bool。若直接
	// `store i1/i8 ...` 只写低字节，Map 节点值槽的高字节是未初始化垃圾；
	// 读回按 i64 载入再截断，false 会被高垃圾位读成 true（实测
	// `m["k"]=false` 读 true）。用 StoreInst.Typ 声明目标宽度为 i64，
	// codegen 会按需 zext 后写满整个槽（值本身已是 i64 时零额外指令）。
	storeTyp := ""
	switch nir.MapTypeToLLVM(valType) {
	case "i1", "i8", "i16", "i32":
		storeTyp = "i64"
	}
	// 大整数字面量（BigVal）在 codegen 里被标成 i128；若值类型只占一字
	// （u64 等），必须按 i64 落槽，否则 `store i128` 会越界写相邻栈槽
	// （arm64 实测覆盖保存的 x30，main 返回跳到 0）。
	if ci, ok := val.(*nir.ConstInt); ok && ci.BigVal != "" && slotBytes == 8 {
		storeTyp = "i64"
	}
	valPtr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.AllocaInst{Result: valPtr, Typ: slotIntTypeNIR(slotBytes)})
	block.AddInst(&nir.StoreInst{Val: val, Ptr: valPtr, Typ: storeTyp})
	// 运行时形参是 i8*：把类型化指针 bitcast 过去（LLVM 不允许 i64* 直传 i8*）
	bytePtr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.BitcastInst{Result: bytePtr, Val: valPtr,
		From: "", To: "i8*"})
	block.AddInst(&nir.CallInst{Func: "nsoar_map_set_desc" + nir.MapEntrySuffix(keyType),
		Args: []nir.Value{m, key, bytePtr, t.descArg(valType),
			&nir.ConstInt{Val: nir.SlotBytes(valType)}},
		RetType: "void"})
}

// slotIntTypeNIR 返回与槽字节数等宽的 NIR 整型名（nir/gen 侧，
// 与 nir/lower 的 slotIntType、codegen 的 bitcastIntOf 对应）。
func slotIntTypeNIR(bytes int64) string {
	switch bytes {
	case 1:
		return "i8"
	case 2:
		return "i16"
	case 4:
		return "i32"
	case 16:
		return "i128"
	}
	return "i64"
}

// paramTypeOwnsToken S8-A：形参类型是否让被调方承担「消费/释放」义务
// （拥有型形参）。必须与被调方的 drop 决策同源（declareMutParam）：
//
//   - 数组（非定长）/Map/区域所有者（带载荷枚举、泛型实例、含容器结构体）/
//     Option：本体独立分配 → 拥有；
//   - 结构体：纯值结构体（全标量，栈/内联）不拥有；含 string/容器/用户析构
//     的按值复制后由被调方拥有（declareMutParam 会生成 drop）；
//   - string：ARC 引用，不进入独占令牌集合（R1–R4 的 retain/release 覆盖）；
//   - Task/Chan/Shared：各自有专用的 drop 语义，第一阶段不纳入。
func (t *Translator) paramTypeOwnsToken(nirType string) bool {
	if nirType == "" || nirType == "string" || strings.HasPrefix(nirType, "__tuple_") {
		return false
	}
	if strings.HasPrefix(nirType, "Option_") {
		return true
	}
	if strings.HasPrefix(nirType, "fn_") ||
		strings.HasPrefix(nirType, "task_") ||
		strings.HasPrefix(nirType, "chan_") ||
		strings.HasPrefix(nirType, "shared_") {
		return false
	}
	if isArrayNIRType(nirType) {
		// 定长数组在**语言层**是值类型（传参复制），但在 NIR 里副本同样是
		// 数组句柄（调用方 clone / 字面量转移），被调方持有独立副本并负责
		// 释放（declareMutParam 对 fixed array 的 dropKind 是 array）。
		// 因此非只读的定长数组形参与普通数组一样是拥有型。
		return true
	}
	if strings.HasPrefix(nirType, "map[") {
		return true
	}
	if t.isHandleType(nirType) {
		return true
	}
	if _, isStruct := t.structFields[nirType]; isStruct {
		if _, inlineOK := t.valueStructSize(nirType); inlineOK {
			return false // 纯值结构体：栈/内联，被调方不释放
		}
		return true
	}
	return false
}

// emitValueStructCopy 纯值结构体的**按值复制**：栈槽 + InlineCopy（ARC 感知）。
// 返回 nil 表示该类型不可内联复制（调用方回退到深克隆）。
//
// 为什么不能用 emitArenaClone：深克隆会 nsoar_struct_new 出一份**堆本体**，
// 而值结构体没有 drop 标记（栈/槽值），堆副本无人释放 → 每次复制泄漏一份
// 本体（实测 `val q := p` 100 万次循环 OOM）。栈槽由 codegen 提升到函数
// 入口、跨迭代复用，递归帧各自独立。
func (t *Translator) emitValueStructCopy(block *nir.BasicBlock, val nir.Value, typ string) nir.Value {
	if val == nil || typ == "" {
		return nil
	}
	sz, ok := t.valueStructSize(typ)
	if !ok || sz <= 0 || sz > 512 {
		return nil
	}
	slot := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.StackAllocInst{Result: slot, Size: sz})
	block.AddInst(&nir.InlineCopyInst{Result: slot, Src: val, Type: typ})
	return slot
}

// heapDropTypeFor 供「堆表示的纯值结构体」使用的析构描述：cloneTypeFor 对
// 值结构体会标记 Inline（槽内字节），而这里释放的是独立堆本体 → 必须去掉
// Inline，否则降低层生成空析构。
func (t *Translator) heapDropTypeFor(typ string) *core.DropType {
	dt := t.cloneTypeFor(typ)
	if dt == nil || !dt.Inline {
		return dt
	}
	cp := *dt
	cp.Inline = false
	cp.Size = 0
	return &cp
}

// fnIsInherited 判断一个 **NIR 函数名**（可能是泛型特化名 `Frame_Msg` /
// `mk_i64`、`_dyn` 变体等）是否对应区域继承函数。
//
// 语义层 `IsFuncInherited` 只登记**源码名**（`Frame` / `mk`）：特化名直接
// 查必然落空 → 特化体被当成普通函数（`arr.new` 静态分配、不 region.transfer），
// 而调用点按语义标记 `Own=callee-region` 不释放 → 每帧泄漏一个数组
// （soar 的 `Frame<M>` 实测 20k 帧 8MB→20MB）。
//
// 归一化顺序：fnSourceNames 映射 → 去 `_dyn` → 去包前缀 → 源码名。
func (t *Translator) fnIsInherited(name string) bool {
	if t.isFuncInherited == nil || name == "" {
		return false
	}
	if t.isFuncInherited(name) {
		return true
	}
	if src := t.fnSourceNames[name]; src != "" && t.isFuncInherited(src) {
		return true
	}
	if strings.HasSuffix(name, "_dyn") {
		if t.isFuncInherited(strings.TrimSuffix(name, "_dyn")) {
			return true
		}
	}
	// 带类型实参的调用名（`Frame<Msg>`）
	if i := strings.IndexByte(name, '<'); i > 0 {
		if t.isFuncInherited(name[:i]) {
			return true
		}
	}
	// 包限定名：试最后一段
	if i := strings.LastIndex(name, "."); i >= 0 && t.isFuncInherited(name[i+1:]) {
		return true
	}
	return false
}

// calleeInherited 该调用表达式的被调方是否是**区域继承函数**（返回值本体在
// 调用方 arena 帧里，随 region 回收，调用方不得单独释放）。无法解析函数名时
// 返回 false（按独立堆值对待）——S8 会在证不出归宿时报错，不会静默泄漏。
func (t *Translator) calleeInherited(call *parser.CallExpr) bool {
	if call == nil || t.isFuncInherited == nil {
		return false
	}
	name := t.spawnCalleeEffectName(call)
	if name == "" {
		return false
	}
	return t.fnIsInherited(name)
}

// tempDisposeDesc 临时拥有型值（堆/静态表示）的析构描述：dropTypeOfTemp 按
// 实际分配指令取类型；值结构体的堆副本要把 Inline 去掉（本体是独立分配）。
func (t *Translator) tempDisposeDesc(block *nir.BasicBlock, val nir.Value, typ string) *core.DropType {
	dt := t.dropTypeOfTemp(block, val, typ)
	if dt != nil && dt.Inline {
		cp := *dt
		cp.Inline = false
		cp.Size = 0
		dt = &cp
	}
	return dt
}

// isPlainOrPkgCall 普通函数调用或包限定调用（**排除方法调用**：接收者可能
// 返回字段借用视图，不能按独立堆值处置）。
// isOwnedTempValue 表达式是否产出「调用方拥有的独立临时值」（调用结果）。
// 用于 match 主语这类只借用、不消费的上下文：表达式结束后临时本体必须释放。
func (t *Translator) isOwnedTempValue(expr parser.Expr) bool {
	call, ok := expr.(*parser.CallExpr)
	if !ok || t.calleeInherited(call) || t.isMapGetCall(call) {
		return false
	}
	typ := t.inferTypeFromExprWithContext(expr)
	if typ == "" || typ == "string" || isFnNIRType(typ) {
		return false
	}
	return t.isFieldValueHeapType(typ)
}

// isMapGetCall 该调用是否是 `m.get(k)`（Map 值槽的借用视图）。
// 视图归宿主所有，调用方不得按拥有型临时值释放。只认接收者是 Map 的
// get：用户结构体/泛型结构体的同名方法返回值归调用方（`Box<T>.get()`）。
func (t *Translator) isMapGetCall(call *parser.CallExpr) bool {
	if call == nil {
		return false
	}
	inf, ok := call.Func.(*parser.InfixExpr)
	if !ok || inf.Operator != "." {
		return false
	}
	id, ok := inf.Right.(*parser.Identifier)
	if !ok || id == nil || id.Value != "get" {
		return false
	}
	recv := t.inferTypeFromExprWithContext(inf.Left)
	return strings.HasPrefix(recv, "map[") || strings.HasPrefix(recv, "map<")
}

func (t *Translator) isPlainOrPkgCall(call *parser.CallExpr) bool {
	if call == nil {
		return false
	}
	if _, ok := call.Func.(*parser.Identifier); ok {
		return true
	}
	if inf, ok := call.Func.(*parser.InfixExpr); ok && inf.Operator == "." {
		if id, ok := inf.Left.(*parser.Identifier); ok && t.loadedPkgNames[id.Value] {
			return true
		}
	}
	return false
}
