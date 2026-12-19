package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
	"fmt"
	"sort"
	"strings"
)

// inferTypeArgs 从函数调用推断泛型类型参数。
// 同一类型参数在不同位置推断结果必须一致（规范 generics.md §4.4.3/§9）。
func (t *Translator) inferTypeArgs(genericDef *parser.FnStmt, callExpr *parser.CallExpr) []string {
	typeArgs := make([]string, len(genericDef.TypeParams))
	index := make(map[string]int, len(genericDef.TypeParams))
	for j, tp := range genericDef.TypeParams {
		if tp.Name != nil {
			index[tp.Name.Value] = j
		}
	}

	// 从参数类型推断（支持 T / []T / Base<A,B>）
	for i, param := range genericDef.Params {
		if i >= len(callExpr.Args) || param.Type == nil {
			continue
		}
		// 泛型枚举构造实参（D381）：`show<T>(Box.Wrap(x))` 里 `Box.Wrap(x)`
		// 自身无法脱离 hint 报出 `Box<i64>`（循环依赖）。改为把形参模式
		// `Box<T>` 与该变体各载荷字段类型逐一 unify，从载荷实参（`x`=i64）
		// 反解 T。仅当形参是泛型枚举实例、实参是同枚举的变体构造时启用。
		if t.tryUnifyEnumCtorArg(param.Type.Value, callExpr.Args[i], index, typeArgs) {
			continue
		}
		argType := t.inferTypeFromExprWithContext(callExpr.Args[i])
		if argType == "" || argType == "array" || argType == "map" || argType == "struct" {
			continue
		}
		t.unifyGenericPattern(param.Type.Value, argType, index, typeArgs, callExpr.Args[i])
	}

	// 无法推断的类型参数回退为 i64（语义层已在此前报告"无法推断"错误）
	for i, arg := range typeArgs {
		if arg == "" {
			typeArgs[i] = "i64"
		}
	}

	return typeArgs
}

// tryUnifyEnumCtorArg 从「泛型枚举变体构造」实参反解类型参数（D381）。
//
// 场景：`fn show<T>(b Box<T>)` 调用 `show(Box.Wrap(123))`——实参自身
// 脱离 hint 报不出 `Box<i64>`。这里把形参模式 `Box<T>` 与该变体载荷字段
// 类型逐一 unify：字段类型 `T`（枚举模板的参数名）matched 载荷实参类型
// `i64`，得到枚举类型参数=具体类型；再把它绑回函数类型参数（模式实参位）。
// 返回 true 表示已处理（调用方跳过普通推断）。
func (t *Translator) tryUnifyEnumCtorArg(pattern string, argExpr parser.Expr,
	index map[string]int, out []string) bool {
	base, patternArgs := parseGenericName(pattern)
	if len(patternArgs) == 0 {
		return false
	}
	call, ok := argExpr.(*parser.CallExpr)
	if !ok {
		return false
	}
	// 结构化识别 `Base.Variant(payload...)`（不能用 enumCtorOf：它依赖
	// enumInstanceHint，正是此处待求之物——会循环失败）。
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	variant, ok := infix.Right.(*parser.Identifier)
	if !ok || variant == nil {
		return false
	}
	// 枚举基名：Left 可能是 Identifier 或点号链 pkg.Base
	enumName := ""
	switch left := infix.Left.(type) {
	case *parser.Identifier:
		enumName = left.Value
	case *parser.InfixExpr:
		if name, ok := dottedPureName(left); ok {
			if i := strings.LastIndexByte(name, '.'); i >= 0 {
				enumName = name[i+1:]
			}
		}
	}
	if enumName == "" {
		return false
	}
	// enumName 可能是已特化实例名（`Box<i64>`）或模板名（`Box`）。
	enumBase, _ := parseGenericName(enumName)
	tmpl := t.genericEnums[t.resolveGenericEnumBase(enumBase)]
	if tmpl == nil || t.resolveGenericEnumBase(enumBase) != t.resolveGenericEnumBase(base) {
		return false
	}
	// 枚举模板的类型参数名（Box<T> 的 T）
	enumTP := make([]string, 0, len(tmpl.TypeParams))
	for _, tp := range tmpl.TypeParams {
		if tp.Name != nil {
			enumTP = append(enumTP, tp.Name.Value)
		}
	}
	// 找到变体声明，逐字段用「字段类型（含枚举类型参数）」matched 载荷实参类型
	var fields []string
	for _, d := range tmpl.Decls {
		if d != nil && d.Name != nil && d.Name.Value == variant.Value {
			for _, f := range d.Fields {
				if f.Type != nil {
					fields = append(fields, f.Type.Value)
				} else {
					fields = append(fields, "")
				}
			}
			break
		}
	}
	if len(fields) == 0 || len(fields) != len(call.Args) {
		return false
	}
	// 枚举类型参数 → 具体类型（源码名）绑定表
	enumIndex := make(map[string]int, len(enumTP))
	for i, n := range enumTP {
		enumIndex[n] = i
	}
	enumOut := make([]string, len(enumTP))
	for i, ft := range fields {
		if ft == "" {
			continue
		}
		at := t.inferTypeFromExprWithContext(call.Args[i])
		if at == "" || at == "void" {
			// 载荷是嵌套泛型枚举构造（`Wrap(Wrap(42))`）：递归求其完整实例类型
			if ct, ok := t.enumCtorConcreteNIRType(call.Args[i]); ok {
				t.unifyGenericPattern(ft, ct, enumIndex, enumOut, call.Args[i])
			} else {
				t.tryUnifyEnumCtorArg(ft, call.Args[i], enumIndex, enumOut)
			}
			continue
		}
		t.unifyGenericPattern(ft, at, enumIndex, enumOut, call.Args[i])
	}
	// 枚举类型参数位置 i ↔ 函数形参模式实参位 i：把枚举类型参数的具体类型
	// 绑回函数类型参数。enumOut 与 out 同为 NIR 名字域，直接 unify。
	for i, arg := range patternArgs {
		if i >= len(enumTP) {
			break
		}
		if enumOut[i] == "" {
			continue
		}
		t.unifyGenericPattern(arg, enumOut[i], index, out, call)
	}
	return true
}

// enumCtorConcreteNIRType 计算泛型枚举变体构造的完整实例类型（D381），
// 返回 NIR 名（如 `Box<i64>`）。载荷递归反解；无法确定返回 ok=false。
func (t *Translator) enumCtorConcreteNIRType(argExpr parser.Expr) (string, bool) {
	call, ok := argExpr.(*parser.CallExpr)
	if !ok {
		return "", false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	variant, ok := infix.Right.(*parser.Identifier)
	if !ok || variant == nil {
		return "", false
	}
	enumName := ""
	switch left := infix.Left.(type) {
	case *parser.Identifier:
		enumName = left.Value
	case *parser.InfixExpr:
		if name, ok := dottedPureName(left); ok {
			if i := strings.LastIndexByte(name, '.'); i >= 0 {
				enumName = name[i+1:]
			}
		}
	}
	if enumName == "" {
		return "", false
	}
	enumBase, explicitArgs := parseGenericName(enumName)
	tmpl := t.genericEnums[t.resolveGenericEnumBase(enumBase)]
	if tmpl == nil {
		return "", false
	}
	var fields []string
	for _, d := range tmpl.Decls {
		if d != nil && d.Name != nil && d.Name.Value == variant.Value {
			for _, f := range d.Fields {
				if f.Type != nil {
					fields = append(fields, f.Type.Value)
				} else {
					fields = append(fields, "")
				}
			}
			break
		}
	}
	if len(fields) != len(call.Args) {
		return "", false
	}
	concrete := make(map[string]string, len(tmpl.TypeParams))
	if len(explicitArgs) == len(tmpl.TypeParams) && len(explicitArgs) > 0 {
		for i, tp := range tmpl.TypeParams {
			concrete[tp.Name.Value] = explicitArgs[i]
		}
	} else {
		enumIndex := make(map[string]int, len(tmpl.TypeParams))
		enumTP := make([]string, 0, len(tmpl.TypeParams))
		for i, tp := range tmpl.TypeParams {
			if tp.Name != nil {
				enumIndex[tp.Name.Value] = i
				enumTP = append(enumTP, tp.Name.Value)
			}
		}
		enumOut := make([]string, len(enumTP))
		enumBound := make([]bool, len(enumTP))
		for i, ft := range fields {
			if ft == "" {
				continue
			}
			at := t.inferTypeFromExprWithContext(call.Args[i])
			if at == "" || at == "void" {
				if ct, ok := t.enumCtorConcreteNIRType(call.Args[i]); ok {
					t.unifyGenericPattern(ft, ct, enumIndex, enumOut, call.Args[i])
					for j := range enumTP {
						if enumOut[j] != "" {
							enumBound[j] = true
						}
					}
				}
				continue
			}
			t.unifyGenericPattern(ft, at, enumIndex, enumOut, call.Args[i])
			for j := range enumTP {
				if enumOut[j] != "" {
					enumBound[j] = true
				}
			}
		}
		for i, n := range enumTP {
			if !enumBound[i] {
				return "", false
			}
			concrete[n] = enumOut[i]
		}
	}
	parts := make([]string, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		parts[i] = concrete[tp.Name.Value]
	}
	return enumBase + "<" + strings.Join(parts, ",") + ">", true
}

func (t *Translator) unifyGenericPattern(pattern, argType string, index map[string]int,
	out []string, argExpr parser.Expr) {
	pattern = strings.TrimSpace(pattern)
	argType = strings.TrimSpace(argType)
	// 函数类型模式 fn_<参数个数>_<返回类型>：按返回类型继续推断，
	// 支持 `fn Map<T, U>(arr []T, f fn(T) : U) : []U` 这类高阶函数。
	if strings.HasPrefix(pattern, "fn_") && strings.HasPrefix(argType, "fn_") {
		// 参数类型段（`__p<types>`）也要参与推断：`fn(T) : U` 的 T 只出现在
		// 参数里，不匹配它就只能靠返回类型推 U，T 会推断失败。
		if pP, aP := fnTypeParamSegs(pattern), fnTypeParamSegs(argType); len(pP) == len(aP) {
			for i := range pP {
				// 已绑定的类型参数跳过：参数段给的是源码名（int），数组实参
				// 给的是 NIR 名（i64），两者同一类型但字符串不同，重复绑定
				// 会把 canonical 比较搅乱（历史缺陷：`[]T` 先定 T=i64，
				// 参数段再报 T=int 冲突）。参数段只在其他位置没推出时补位。
				if j, ok := index[pP[i]]; ok && out[j] != "" {
					continue
				}
				t.unifyGenericPattern(pP[i], aP[i], index, out, argExpr)
			}
		}
		pRest, aRest := pattern[len("fn_"):], argType[len("fn_"):]
		if bi := strings.Index(pRest, "__p"); bi >= 0 {
			pRest = pRest[:bi]
		}
		if bi := strings.Index(aRest, "__p"); bi >= 0 {
			aRest = aRest[:bi]
		}
		pUS, aUS := strings.IndexByte(pRest, '_'), strings.IndexByte(aRest, '_')
		if pUS <= 0 || aUS <= 0 || pRest[:pUS] != aRest[:aUS] {
			return
		}
		t.unifyGenericPattern(pRest[pUS+1:], aRest[aUS+1:], index, out, argExpr)
		return
	}
	if j, ok := index[pattern]; ok {
		// 类型名来源可能是源码名（结构体字段表：int）或 NIR 名
		// （字面量：i64）——比较前统一规范，避免把同一类型误报为冲突。
		if out[j] != "" && t.canonicalGenericTypeName(out[j]) != t.canonicalGenericTypeName(argType) {
			t.addError(fmt.Sprintf("类型参数 '%s' 的推断冲突: 先前推断为 '%s'，此处为 '%s'",
				pattern, out[j], argType))
			return
		}
		out[j] = argType
		return
	}
	if pn, pe, pok := core.ParseFixedArrayType(pattern); pok {
		if an, ae, aok := core.ParseFixedArrayType(argType); aok && pn == an {
			t.unifyGenericPattern(pe, ae, index, out, argExpr)
		}
		return
	}
	if strings.HasPrefix(pattern, "[]") {
		if strings.HasPrefix(argType, "[]") {
			t.unifyGenericPattern(pattern[2:], argType[2:], index, out, argExpr)
		}
		return
	}
	if patternBase, patternArgs := parseGenericName(pattern); len(patternArgs) > 0 {
		argBase, argArgs := parseGenericName(argType)
		// 跨包时实参类型带包前缀（`lib.Box<string>`），而形参模式是短名
		// （`Box<T>`）。只比最后一段，否则匹配失败 → 类型参数推断不出来
		// → 回退 i64 → 调用错误的特化版本（实测返回字符串时拿到垃圾指针）。
		if lastDot := strings.LastIndexByte(argBase, '.'); lastDot >= 0 {
			argBase = argBase[lastDot+1:]
		}
		if argBase != patternBase || len(argArgs) != len(patternArgs) {
			return
		}
		for k := range patternArgs {
			t.unifyGenericPattern(patternArgs[k], argArgs[k], index, out, argExpr)
		}
	}
}

// specializeFunction 创建泛型函数的特化版本
func (t *Translator) specializeFunction(genericDef *parser.FnStmt, typeArgs []string) string {
	// 构建特化函数名：identity_int, identity_string。
	// 类型实参是 **NIR 类型名**，其中 `[]`、`*`、`<`、`,` 在 LLVM 标识符里
	// 非法（实测 `@identity_[]i64` 报 "expected '(' in call"），因此统一过
	// mangleSymbol（D305）。typeParamMap 仍用**未修饰**的类型名做替换。
	specializedName := genericDef.Name.Value
	for _, arg := range typeArgs {
		specializedName += "_" + mangleSymbol(arg)
	}

	// 检查是否已经特化过
	if t.specializedFuncs[specializedName] {
		return specializedName
	}
	t.specializedFuncs[specializedName] = true

	// 特化体按泛型定义所属包的窗口翻译：包内未限定调用（如 fmt.Sprintf 体内的 ToString）
	// 需要包前缀才能命中 "fmt.ToString" 的泛型注册与函数签名；主程序泛型名无点 → 保持原状
	prevPkg := t.currentPkg
	if idx := strings.LastIndex(genericDef.Name.Value, "."); idx > 0 {
		t.currentPkg = genericDef.Name.Value[:idx]
	}
	defer func() { t.currentPkg = prevPkg }()
	// **同时还原声明文件**：特化体体内以短名调用同文件的私有辅助函数
	// （`sortBy` 里的 `partition3By`），限定短名要靠 currentFile 才能映射到
	// `pkg._f<hash>_name`。特化发生在调用点，currentFile 是**调用方**文件；
	// 不还原就拼出从未注册过的 `pkg.name` → IR 里只剩 declare，链接期
	// undefined symbol（实测 sort 标准库的 `@sortBy` 未定义）。
	prevFile := t.currentFile
	if declFile := t.fnFiles[genericDef.Name.Value]; declFile != "" {
		t.currentFile = declFile
	}
	defer func() { t.currentFile = prevFile }()

	// 创建类型参数映射并检查约束
	typeParamMap := make(map[string]string)
	for i, tp := range genericDef.TypeParams {
		if i < len(typeArgs) {
			typeParamMap[tp.Name.Value] = typeArgs[i]

			// 检查泛型约束
			if tp.Constraint != nil {
				ifaceName := tp.Constraint.Value
				concreteType := typeArgs[i]
				// 同上：实参仍是类型参数时跳过（由外层实例化检查）。
				if t.isTypeParamName(concreteType) {
					continue
				}
				if !t.ImplementsInterface(concreteType, ifaceName) {
					// 约束不满足，报错
					t.addError(fmt.Sprintf("类型 '%s' 未实现约束接口 '%s'（类型参数 %s）",
						concreteType, ifaceName, tp.Name.Value))
				}
			}
		}
	}

	// 创建特化函数的 AST 副本（深拷贝 Params 和 ReturnTypes）
	specializedFn := *genericDef
	specializedFn.Name = &parser.Identifier{Value: specializedName}
	specializedFn.TypeParams = nil // 移除类型参数

	// 深拷贝 Params 切片
	if len(genericDef.Params) > 0 {
		specializedFn.Params = make([]parser.Param, len(genericDef.Params))
		copy(specializedFn.Params, genericDef.Params)
	}

	// 深拷贝 ReturnTypes 切片
	if len(genericDef.ReturnTypes) > 0 {
		specializedFn.ReturnTypes = make([]*parser.Identifier, len(genericDef.ReturnTypes))
		copy(specializedFn.ReturnTypes, genericDef.ReturnTypes)
	}

	// 替换参数/返回类型中的类型参数。使用源码类型名（int/string/…）而不是
	// NIR 名（i64/…）：单态化后的函数体会再做一次语义分析，声明类型必须能被
	// ResolveTypeName 解析。递归替换覆盖 `[]T`、`map[string]T`、`Base<T>` 等
	// 嵌套位置——只替换裸 `T` 会让返回类型停留在 `[]T`，调用方据此推断出
	// 元素类型 `T` 并传给泛型函数（如 fmt.ToString），触发错误的约束检查。
	sourceTypeMap := t.sourceTypeParams(typeParamMap)
	for i, param := range specializedFn.Params {
		if param.Type != nil {
			if sub := substituteTypeParams(param.Type.Value, sourceTypeMap); sub != param.Type.Value {
				specializedFn.Params[i].Type = &parser.Identifier{Value: sub}
			}
		}
	}
	for i, retType := range specializedFn.ReturnTypes {
		if sub := substituteTypeParams(retType.Value, sourceTypeMap); sub != retType.Value {
			specializedFn.ReturnTypes[i] = &parser.Identifier{Value: sub}
		}
	}

	// 设置当前类型参数映射（用于函数体内的结构体字面量）。
	// 嵌套单态化（泛型体内调用另一个泛型）必须恢复外层的映射，
	// 否则外层后续的类型推断拿不到 T → 具体类型（变量槽被推断成错误类型）。
	prevTypeParams := t.currentTypeParams
	t.currentTypeParams = typeParamMap
	defer func() { t.currentTypeParams = prevTypeParams }()

	// 单态化回调：通知外部补语义分析（类型检查/drop 标记）
	if t.onSpecialize != nil {
		t.onSpecialize(&specializedFn, t.sourceTypeParams(typeParamMap), genericDef.Name.Value)
	}

	// 只读参数效果表以泛型定义（源码名）为键：特化名翻译期间仍按基名查询
	t.fnSourceNames[specializedName] = genericDef.Name.Value

	// 注册并翻译特化函数
	t.registerFunction(&specializedFn)
	t.translateFunction(&specializedFn)

	return specializedName
}

// sourceTypeParams 将 NIR 风格类型名反查为语义层类型名（D358 起两者同名）
// 供语义侧 ResolveTypeName 解析特化的具体类型
func (t *Translator) sourceTypeParams(typeParamMap map[string]string) map[string]string {
	out := make(map[string]string, len(typeParamMap))
	for name, nirType := range typeParamMap {
		out[name] = t.sourceTypeName(nirType)
	}
	return out
}

// sourceTypeName 反查单个 NIR 类型名对应的源码类型名。
// 必须确定性：typeNames 同时登记了源码别名（int/int64 → i64），
// map 迭代顺序随机会让同一 NIR 类型时而得到 int、时而得到 int64，
// 泛型类型参数的推断冲突检查按字符串比较 → 误报。
func (t *Translator) sourceTypeName(nirType string) string {
	switch nirType {
	case "i64":
		return "i64"
	case "f64":
		return "f64"
	case "i1":
		return "bool"
	case "i8":
		return "i8"
	case "i16":
		return "i16"
	case "i32":
		return "i32"
	case "u8":
		return "u8"
	case "u16":
		return "u16"
	case "u32":
		return "u32"
	case "u64":
		return "u64"
	case "f32":
		return "f32"
	}
	// 带载荷枚举的 NIR 类型名是 `<Enum>_tagged`，而源码里写的是 `<Enum>`
	// （`Enum` 带载荷时译者把类型名加 `_tagged` 后缀，见 enumTaggedTypeName）。
	// 反查源码名必须剥掉这个后缀：否则泛型特化时 `M` 被填成 `Msg_tagged`，
	// 语义层 `ResolveTypeName("Msg_tagged")` 查不到 → 回退 i64 →
	// 「类型参数 'M' 的推断冲突: 先前推断为 'Msg_tagged'，此处为 'i64'」
	// （递归/嵌套泛型里传一个带载荷的 Msg 就会炸）。
	if strings.HasSuffix(nirType, "_tagged") {
		base := strings.TrimSuffix(nirType, "_tagged")
		if t.enumVariantOrder[base] != nil {
			return base
		}
	}
	return nirType // string/结构体/枚举/别名目标等原样传递
}

// canonicalGenericTypeName 把类型名规范到同一命名空间（源码名），
// 供泛型推断比较使用：源码名（int）与 NIR 名（i64）指同一类型。
// 数组/Map/泛型实参递归规范化。
func (t *Translator) canonicalGenericTypeName(name string) string {
	name = strings.TrimSpace(name)
	if n, elem, ok := core.ParseFixedArrayType(name); ok {
		return fixedArrayNIRType(n, t.canonicalGenericTypeName(elem))
	}
	if strings.HasPrefix(name, "[]") {
		return "[]" + t.canonicalGenericTypeName(name[2:])
	}
	if strings.HasPrefix(name, "map[") {
		inner := name[4:]
		if idx := strings.Index(inner, "]"); idx >= 0 {
			return "map[" + t.canonicalGenericTypeName(inner[:idx]) + "]" +
				t.canonicalGenericTypeName(inner[idx+1:])
		}
	}
	if base, args := parseGenericName(name); len(args) > 0 {
		for i := range args {
			args[i] = t.canonicalGenericTypeName(args[i])
		}
		return base + "<" + strings.Join(args, ",") + ">"
	}
	return t.sourceTypeName(name)
}

// descIsLazy 结构化描述是否为惰性标量（无需释放/克隆）。
func descIsLazy(dt *core.DropType) bool {
	return dt == nil || dt.Kind == core.DescScalar
}

// descNoRelease 标量或 128 位 POD：无堆内容需要释放。
func descNoRelease(dt *core.DropType) bool {
	return descIsLazy(dt) || dt.Kind == core.DescWide
}

// descIsHandleDesc 运行时值是 64 位句柄：数组/Map，以及 P2b 句柄模式下
// 的区域所有者结构体/枚举（DropType.Handle 只在表示开启时生效）。
func descIsHandleDesc(dt *core.DropType, structHandles bool) bool {
	if dt == nil {
		return false
	}
	switch dt.Kind {
	case core.DescArray, core.DescMap:
		return true
	case core.DescStruct, core.DescEnum, core.DescUser:
		return structHandles && dt.Handle
	}
	return false
}

// descArg 返回描述实参（§8 D2）：结构化 ConstDesc。
//
// 与语义层 dropDescOf 同语义（用户析构 D 包装、数组元素宽度），递归类型
// 在 NIR 类型串上仍退化为惰性（欠释放保守）；完整递归表只来自语义层标记。
func (t *Translator) descArg(nirType string) nir.Value {
	return &nir.ConstDesc{Type: t.nirTypeToDropType(nirType)}
}

// nirTypeToDropType 结构化版 nirTypeToDropDesc。
func (t *Translator) nirTypeToDropType(nirType string) *core.DropType {
	return t.nirDropTypeIn(nirType, true, nil)
}

func (t *Translator) nirDropTypeIn(nirType string, useDroppers bool, visiting map[string]bool) *core.DropType {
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
			el = t.nirDropTypeIn(elem, useDroppers, visiting)
		}
		return &core.DropType{Kind: core.DescArray, FragID: -1, Elem: el}
	case strings.HasPrefix(nirType, "map["):
		keyType, valType := splitMapNIRType(nirType)
		if keyType != "" {
			kc := mapKeyKindChar(keyType)
			return &core.DropType{Kind: core.DescMap, FragID: -1, KeyKind: kc[0],
				Val: t.nirDropTypeIn(valType, useDroppers, visiting)}
		}
		return &core.DropType{Kind: core.DescMap, FragID: -1, KeyKind: 'i', Val: scalar()}
	case nirType == "array":
		return &core.DropType{Kind: core.DescArray, FragID: -1, Elem: scalar()}
	case nirType == "map":
		return &core.DropType{Kind: core.DescMap, FragID: -1, KeyKind: 'i', Val: scalar()}
	case nirType == "struct":
		return &core.DropType{Kind: core.DescStruct, FragID: -1}
	}
	if enumName := t.enumNameFromNIRType(nirType); enumName != "" {
		if _, ok := t.enumDecls[enumName]; ok {
			if visiting == nil {
				visiting = make(map[string]bool)
			}
			if visiting[enumName] {
				return scalar()
			}
			visiting[enumName] = true
			defer delete(visiting, enumName)
			decls := t.enumDecls[enumName]
			bodySlots := t.enumBodySlots[enumName]
			if bodySlots <= 0 {
				bodySlots = 1
			}
			dt := &core.DropType{Kind: core.DescEnum, FragID: -1, Handle: true,
				SlotCount: bodySlots, VariantCount: len(decls)}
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
					fields = append(fields, t.nirDropTypeIn(ft, useDroppers, visiting))
				}
				dt.Variants = append(dt.Variants, fields)
			}
			return dt
		}
	}
	if _, ok := t.structFields[nirType]; ok {
		if visiting == nil {
			visiting = make(map[string]bool)
		}
		if visiting[nirType] {
			return scalar()
		}
		visiting[nirType] = true
		defer delete(visiting, nirType)
		dt := t.nirStructDropType(nirType, useDroppers, visiting)
		if useDroppers && t.structDropper != nil {
			if drop := t.structDropper(nirType); drop != "" {
				clone := ""
				if t.structCloner != nil {
					clone = t.structCloner(nirType)
				}
				cl := "0000000000000000"
				if clone != "" {
					cl = semantic.DropperID(clone)
				}
				return &core.DropType{Kind: core.DescUser, FragID: -1, Handle: t.isHandleType(nirType),
					DropperID: semantic.DropperID(drop), ClonerID: cl, Inner: dt}
			}
		}
		return dt
	}
	return scalar()
}

// nirStructDropType 结构体字段按索引排序后的 S 节点。
func (t *Translator) nirStructDropType(nirType string, useDroppers bool, visiting map[string]bool) *core.DropType {
	fields := t.structFields[nirType]
	type fieldEnt struct {
		idx int
		typ string
	}
	list := make([]fieldEnt, 0, len(fields))
	for name, ft := range fields {
		idx := 0
		if indices, ok := t.structFieldIndices[nirType]; ok {
			if v, ok := indices[name]; ok {
				idx = v
			}
		}
		list = append(list, fieldEnt{idx, ft})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].idx < list[j].idx })
	dt := &core.DropType{Kind: core.DescStruct, FragID: -1, Handle: t.isHandleType(nirType)}
	if sz, ok := t.valueStructSize(nirType); ok {
		dt.Inline = true
		dt.Size = sz
	}
	for _, f := range list {
		dt.Fields = append(dt.Fields, t.nirDropTypeIn(f.typ, true, visiting))
	}
	return dt
}

// emitDropDesc 发射释放调用（覆盖写入前释放被替换的堆值）。
// dt 非 nil 时 desc 实参用结构化描述（§8 D2）；desc 串仍用于入口选择。
func (t *Translator) emitDropDesc(block *nir.BasicBlock, val nir.Value, desc string, dt *core.DropType) {
	if dt != nil {
		if descIsLazy(dt) {
			return // 惰性值无需释放
		}
	} else if desc == "" || desc == "i" {
		return // 惰性值无需释放
	}
	// MAL 句柄编码：数组（'a'/'A'）/Map（'m'）是句柄 i64 → drop 走 _h 版；
	// 结构体/枚举/字符串仍 i8*。
	isHandle := strings.HasPrefix(desc, "a") || strings.HasPrefix(desc, "A") ||
		strings.HasPrefix(desc, "m")
	if dt != nil {
		isHandle = descIsHandleDesc(dt, t.structHandles)
	}
	dropFunc := "nsoar_drop_desc"
	if isHandle {
		dropFunc = "nsoar_drop_desc_h"
	}
	var descArg nir.Value = &nir.ConstCString{Val: desc}
	if dt != nil {
		descArg = &nir.ConstDesc{Type: dt}
	}
	block.AddInst(&nir.CallInst{
		Func:    dropFunc,
		Args:    []nir.Value{val, descArg, &nir.ConstCString{Val: ""}},
		RetType: "void",
	})
}

// emitReleaseDesc 释放值的**堆内容但保留本体**（nsoar_release_desc）。
//
// 用于本体不由 malloc 分配、却持有堆字段的场景：栈本体结构体、arena 数组的
// 元素（元素本体与数组同在一个 arena，只能释放其中的字符串/嵌套容器）。
func (t *Translator) emitReleaseDesc(block *nir.BasicBlock, val nir.Value, desc string, dt *core.DropType) {
	if dt != nil {
		if descIsLazy(dt) {
			return // 惰性值无需释放
		}
	} else if desc == "" || desc == "i" {
		return // 惰性值无需释放
	}
	// MAL 句柄编码：数组/Map 是句柄 i64 → release 走 _h 版。
	isHandle := strings.HasPrefix(desc, "a") || strings.HasPrefix(desc, "A") ||
		strings.HasPrefix(desc, "m")
	if dt != nil {
		isHandle = descIsHandleDesc(dt, t.structHandles)
	}
	releaseFunc := "nsoar_release_desc"
	if isHandle {
		releaseFunc = "nsoar_release_desc_h"
	}
	var descArg nir.Value = &nir.ConstCString{Val: desc}
	if dt != nil {
		descArg = &nir.ConstDesc{Type: dt}
	}
	block.AddInst(&nir.CallInst{
		Func:    releaseFunc,
		Args:    []nir.Value{val, descArg, &nir.ConstCString{Val: ""}},
		RetType: "void",
	})
}

// ImplementsInterface 检查类型是否实现了接口
func (t *Translator) ImplementsInterface(typeName, ifaceName string) bool {
	// 类型名同样要试短名（D377）：跨包实例化时实参是 `lib.Circle`，
	// 而 impl 登记的是短名 `Circle`。此前只对接口名做别名，类型名直接
	// 查表 → 明明实现了接口也报「未实现约束」。
	for _, tkey := range interfaceNameAliases(typeName) {
		ifaces, ok := t.typeImplements[tkey]
		if !ok {
			continue
		}
		for _, ikey := range interfaceNameAliases(ifaceName) {
			if ifaces[ikey] {
				return true
			}
		}
	}
	return false
}

// isTypeParamName 判断名字是否是「尚未特化的类型参数」。
//
// 泛型体内 `Box<T>` 这类写法在特化外层函数时会先以 T 为实参实例化内层，
// 此时无法判断 T 是否满足约束——应由外层特化后再次检查。
func (t *Translator) isTypeParamName(name string) bool {
	// 类型参数的命名约定：短名全大写（T/U/V/K/E，允许 T2 这类带数字的）。
	// 用户类型通常更长（Circle/Bad），不会误判。
	if name == "" || len(name) > 3 {
		return false
	}
	if name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// interfaceNameAliases 接口名查找键：写出的名字（可为 pkg.Interface）与短名。
func interfaceNameAliases(name string) []string {
	keys := []string{name}
	if i := strings.LastIndex(name, "."); i >= 0 && i+1 < len(name) {
		keys = append(keys, name[i+1:])
	}
	return keys
}

// tpBinding 形参模式匹配得到的类型参数候选绑定（值保持 NIR 类型名，
// 由 genericSourceArg 统一为源码规范名）。
type tpBinding struct {
	name  string
	value string
}

// matchTranslatorTypePattern 用字段声明类型模式匹配字段值类型：
// T / []T / map[string]T / Base<A,B>。返回模式中出现的类型参数绑定。
func matchTranslatorTypePattern(pattern, actual string, wanted map[string]bool) []tpBinding {
	pattern = strings.TrimSpace(pattern)
	actual = strings.TrimSpace(actual)
	if pattern == "" || actual == "" {
		return nil
	}
	if wanted[pattern] {
		return []tpBinding{{name: pattern, value: actual}}
	}
	if pn, pe, pok := core.ParseFixedArrayType(pattern); pok {
		if an, ae, aok := core.ParseFixedArrayType(actual); aok && pn == an {
			return matchTranslatorTypePattern(pe, ae, wanted)
		}
		return nil
	}
	if strings.HasPrefix(pattern, "[]") && strings.HasPrefix(actual, "[]") {
		return matchTranslatorTypePattern(pattern[2:], actual[2:], wanted)
	}
	if strings.HasPrefix(pattern, "map[") && strings.HasPrefix(actual, "map[") {
		pIdx := strings.IndexByte(pattern, ']')
		aIdx := strings.IndexByte(actual, ']')
		if pIdx > 4 && aIdx > 4 {
			out := matchTranslatorTypePattern(pattern[4:pIdx], actual[4:aIdx], wanted)
			return append(out, matchTranslatorTypePattern(pattern[pIdx+1:], actual[aIdx+1:], wanted)...)
		}
		return nil
	}
	base, args := parseGenericName(pattern)
	if len(args) == 0 {
		return nil
	}
	aBase, aArgs := parseGenericName(actual)
	if len(aArgs) != len(args) || shortTypeBase(base) != shortTypeBase(aBase) {
		return nil
	}
	var out []tpBinding
	for i, p := range args {
		out = append(out, matchTranslatorTypePattern(p, aArgs[i], wanted)...)
	}
	return out
}

// shortTypeBase 去掉包限定前缀后比较类型基名。
func shortTypeBase(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i+1:]
	}
	return name
}

// inferStructLiteralTypeArgs 从字面量字段值推断泛型结构体的类型实参（§4.2）。
// 字段模式可嵌套（`values []T`、`inner Box<T>`），与函数调用的参数推断一致。
func (t *Translator) inferStructLiteralTypeArgs(genericDef *parser.StructStmt, expr *parser.StructLit) ([]string, bool) {
	wanted := make(map[string]bool, len(genericDef.TypeParams))
	for _, tp := range genericDef.TypeParams {
		wanted[tp.Name.Value] = true
	}
	bound := make(map[string]string)
	for _, f := range genericDef.Fields {
		if f.Name == nil || f.Type == nil {
			continue
		}
		valExpr, ok := expr.Fields[f.Name.Value]
		if !ok || valExpr == nil {
			continue
		}
		at := t.inferTypeFromExprWithContext(valExpr)
		if at == "" || at == "array" || at == "map" || at == "struct" {
			continue
		}
		for _, b := range matchTranslatorTypePattern(f.Type.Value, at, wanted) {
			if prev, ok := bound[b.name]; ok {
				if t.canonicalGenericTypeName(prev) != t.canonicalGenericTypeName(b.value) {
					t.addError(fmt.Sprintf("类型参数 '%s' 的推断冲突: 先前推断为 '%s'，此处为 '%s'",
						b.name, prev, b.value))
					return nil, false
				}
				continue
			}
			bound[b.name] = b.value
		}
	}
	args := make([]string, len(genericDef.TypeParams))
	for i, tp := range genericDef.TypeParams {
		v, ok := bound[tp.Name.Value]
		if !ok {
			return nil, false
		}
		args[i] = v
	}
	return args, true
}

// parseGenericName 解析泛型名称（如 Result<i64> → "Result", ["i64"]）。
//
// 类型实参本身可以是泛型实例（`Box<Box<int>>`、`Pair<Box<int>,int>`，D304），
// 因此按**顶层**逗号切分：尖括号深度为 0 的 `,` 才是实参分隔符。
func parseGenericName(name string) (string, []string) {
	idx := strings.Index(name, "<")
	if idx <= 0 || !strings.HasSuffix(name, ">") {
		return name, nil
	}
	baseName := name[:idx]
	inner := name[idx+1 : len(name)-1] // 去掉外层 < 和 >
	args := make([]string, 0, 2)
	depth := 0
	start := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '<':
			depth++
		case '>':
			if depth == 0 {
				return name, nil
			}
			depth--
		case ',':
			if depth == 0 {
				args = append(args, strings.TrimSpace(inner[start:i]))
				start = i + 1
			}
		}
	}
	if depth != 0 {
		return name, nil
	}
	args = append(args, strings.TrimSpace(inner[start:]))
	return baseName, args
}

// genericSourceArg 把类型实参统一为源码规范名（用于泛型实例命名）。
// 必须是确定性的：sourceTypeName 反查表在多个源码名映射到同一 NIR 类型时
// 顺序不稳定（int/int64 都映射 i64），因此这里显式列表。
func (t *Translator) genericSourceArg(arg string) string {
	arg = strings.TrimSpace(arg)
	// 特化上下文中的类型参数：先替换为具体类型
	if t.currentTypeParams != nil {
		if concrete, ok := t.currentTypeParams[arg]; ok {
			arg = concrete
		}
	}
	switch arg {
	case "i64":
		return "i64"
	case "f64":
		return "f64"
	case "i1":
		return "bool"
	case "i8":
		return "i8"
	case "i16":
		return "i16"
	case "i32":
		return "i32"
	case "i128":
		return "i128"
	case "u8":
		return "u8"
	case "u16":
		return "u16"
	case "u32":
		return "u32"
	case "u64":
		return "u64"
	case "u128":
		return "u128"
	case "f32":
		return "f32"
	case "string", "void", "ptr":
		return arg
	}
	if base, args := parseGenericName(arg); len(args) > 0 {
		normalized := make([]string, len(args))
		for i, a := range args {
			normalized[i] = t.genericSourceArg(a)
		}
		return base + "<" + strings.Join(normalized, ",") + ">"
	}
	// 跨包结构体/枚举作类型实参时归一化为短名（与语义 coreTypeCanonicalName 一致，
	// 保证 canonical 与 drop/clone marker 在多包下不分裂）
	return t.qualifyTolerant(arg)
}

// genericCanonicalName 生成源码规范实例名：Base<int,string>
func (t *Translator) genericCanonicalName(base string, args []string) string {
	normalized := make([]string, len(args))
	for i, a := range args {
		normalized[i] = t.genericSourceArg(a)
	}
	return base + "<" + strings.Join(normalized, ",") + ">"
}

// resolveGenericBase 把源码中的泛型基础名（短名 / 别名限定 / 规范限定）归一化为
// genericStructs 的规范键（跨包为「规范包名.短名」，主程序为短名）。
func (t *Translator) resolveGenericBase(base string) string {
	if _, ok := t.genericStructs[base]; ok {
		return base
	}
	if mapped, ok := t.typeNames[base]; ok {
		if _, ok := t.genericStructs[mapped]; ok {
			return mapped
		}
	}
	if t.currentPkg != "" {
		if q := t.currentPkg + "." + base; t.genericStructs[q] != nil {
			return q
		}
	}
	return base
}

// genericInstanceSuffix 生成特化函数名后缀（与 registerFunction 的 NIR 类型一致）。
//
// 后缀会拼进 LLVM 符号名（`identity_<suffix>`），因此必须是符号安全的形式：
// NIR 类型名里合法的 `[]`、`i8*`、`map[...]`、`Base<...>` 在 LLVM 标识符里
// 都不合法（实测 `@identity_[]i64` 直接报 "expected '(' in call"）。
// 统一过一遍 mangleSymbol（D305）。
func (t *Translator) genericInstanceSuffix(args []string) string {
	parts := make([]string, len(args))
	for i, a := range args {
		src := t.genericSourceArg(a)
		parts[i] = t.nirTypeOfSource(src)
	}
	return mangleSymbol(strings.Join(parts, "_"))
}

// mangleSymbol 把 NIR 类型名转成 LLVM 符号安全的字符串。
//
// 只保留 [A-Za-z0-9_]；容器/泛型/指针的标点替换成可读的标记，其余字符
// 落到 _X_ 兜底（保证不会产生非法标识符，也不会与常见名字撞车）。
func mangleSymbol(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		case r == '[':
			b.WriteString("_LB_")
		case r == ']':
			b.WriteString("_RB_")
		case r == '<':
			b.WriteString("_LT_")
		case r == '>':
			b.WriteString("_GT_")
		case r == ',':
			b.WriteString("_C_")
		case r == '*':
			b.WriteString("_P_")
		case r == '.':
			b.WriteString("_D_")
		default:
			b.WriteString("_X_")
		}
	}
	return b.String()
}

// substituteTypeParams 替换类型名中的类型参数：T / []T / map[K]V / Base<T>。
func substituteTypeParams(typeName string, typeParamMap map[string]string) string {
	if concrete, ok := typeParamMap[typeName]; ok {
		return concrete
	}
	if n, elem, ok := core.ParseFixedArrayType(typeName); ok {
		return fixedArrayNIRType(n, substituteTypeParams(elem, typeParamMap))
	}
	if strings.HasPrefix(typeName, "[]") {
		return "[]" + substituteTypeParams(typeName[2:], typeParamMap)
	}
	// 函数类型编码 fn_<参数个数>_<返回类型>：替换返回类型中的类型参数
	// （`f fn(T) : U` → fn_1_U → fn_1_string）。
	if strings.HasPrefix(typeName, "fn_") {
		rest := typeName[len("fn_"):]
		// 参数类型段（`__p<types>`）也要替换：`fn(T) : U` 特化后必须变成
		// `fn(string) : string`，否则 f(arr[i]) 的返回类型仍按 T=未绑定推断
		// 成 i64（D229：Map<string,string> 特化体里 push 报元素类型不匹配）。
		pSuffix := ""
		if bi := strings.Index(rest, "__p"); bi >= 0 {
			parts := strings.Split(rest[bi+3:], "_")
			for i := range parts {
				parts[i] = substituteTypeParams(parts[i], typeParamMap)
			}
			pSuffix = "__p" + strings.Join(parts, "_")
			rest = rest[:bi]
		}
		if us := strings.IndexByte(rest, '_'); us > 0 {
			return typeName[:len("fn_")+us+1] + substituteTypeParams(rest[us+1:], typeParamMap) + pSuffix
		}
		return typeName + pSuffix
	}
	if strings.HasPrefix(typeName, "map[") {
		if idx := strings.IndexByte(typeName, ']'); idx > 4 {
			return "map[" + substituteTypeParams(typeName[4:idx], typeParamMap) + "]" +
				substituteTypeParams(typeName[idx+1:], typeParamMap)
		}
	}
	if base, args := parseGenericName(typeName); len(args) > 0 {
		for i, a := range args {
			args[i] = substituteTypeParams(a, typeParamMap)
		}
		return base + "<" + strings.Join(args, ",") + ">"
	}
	return typeName
}

// specializeStruct 特化泛型结构体。
// 同时注册源码规范名（Pair<int,string>）与下划线实例名（Pair_int_string），
// 前者用于值类型推断，后者兼容既有的方法特化命名。
func (t *Translator) specializeStruct(baseName string, typeArgs []string) {
	baseName = t.resolveGenericBase(baseName)
	// 查找泛型结构体定义
	genericDef, ok := t.genericStructs[baseName]
	if !ok {
		return
	}
	// 跨包：字段类型里的短名（Box<T>、Color）须按结构体所属包解析。
	prevPkg := t.currentPkg
	if i := strings.LastIndex(baseName, "."); i >= 0 {
		t.currentPkg = baseName[:i]
	}
	defer func() { t.currentPkg = prevPkg }()
	// 统一为源码规范实参（含特化上下文替换）
	normalized := make([]string, len(typeArgs))
	for i, a := range typeArgs {
		normalized[i] = t.genericSourceArg(a)
	}
	typeArgs = normalized

	// 泛型结构体的类型参数约束：实参类型必须实现约束接口（与函数约束同一机制）。
	for i, tp := range genericDef.TypeParams {
		if tp.Constraint == nil || i >= len(typeArgs) {
			continue
		}
		concrete := typeArgs[i]
		// 实参仍是**类型参数**（如泛型函数体内的 `Box<T>`）：约束由外层
		// 实例化时检查，此处无法判定具体类型。误报「T 未实现 Shape」会让
		// 每个合法的嵌套泛型都编译失败（D377）。
		if t.isTypeParamName(concrete) {
			continue
		}
		if !t.ImplementsInterface(concrete, tp.Constraint.Value) {
			t.addError(fmt.Sprintf("类型 '%s' 未实现约束接口 '%s'（类型参数 %s）",
				concrete, tp.Constraint.Value, tp.Name.Value))
		}
	}

	// 构建类型参数映射（NIR 类型名，供后续翻译使用）
	typeParamMap := make(map[string]string)
	for i, tp := range genericDef.TypeParams {
		if i < len(typeArgs) {
			typeParamMap[tp.Name.Value] = typeArgs[i]
		}
	}

	canonical := t.genericCanonicalName(baseName, typeArgs)
	specializedName := baseName + "_" + t.genericInstanceSuffix(typeArgs)

	// 检查是否已经特化过
	if _, exists := t.structFields[canonical]; exists {
		return
	}

	// 递归泛型结构体防护（如 Node<M> 的 children []Node<M>）：字段类型解析
	// 会再次进入 specializeStruct → 必须先登记占位表，否则无限递归栈溢出。
	t.structFields[canonical] = map[string]string{}
	t.structFieldIndices[canonical] = map[string]int{}
	t.typeNames[canonical] = canonical
	t.structFields[specializedName] = map[string]string{}
	t.structFieldIndices[specializedName] = map[string]int{}
	t.typeNames[specializedName] = canonical

	// 替换字段类型中的类型参数
	fields := make(map[string]string)
	fieldIndices := make(map[string]int)
	for i, f := range genericDef.Fields {
		fieldType := "i64"
		if f.Type != nil {
			substituted := substituteTypeParams(f.Type.Value, typeParamMap)
			fieldType = t.nirTypeOfSource(substituted)
		}
		// 跨包特化：字段类型若是本包的结构体短名（如 `Circle`），
		// 补成限定名（`lib.Circle`）。使用侧在别的包里查字段类型时
		// 只有限定名能命中 structFields（D377）。
		if t.currentPkg != "" && fieldType != "" && !strings.Contains(fieldType, ".") &&
			!strings.Contains(fieldType, "<") {
			// 只查限定名（本包结构体登记为 `pkg.Name`，短名不一定存在）
			if t.structFields[fieldType] == nil && t.structFieldIndices[fieldType] == nil {
				// 短名本身未登记时才补包前缀（多数包内类型就以短名登记）
				if q := t.currentPkg + "." + fieldType; t.structFields[q] != nil {
					fieldType = q
				}
			}
		}
		fields[f.Name.Value] = fieldType
		fieldIndices[f.Name.Value] = i
	}
	t.structFields[canonical] = fields
	t.structFieldIndices[canonical] = fieldIndices
	t.typeNames[canonical] = canonical
	// 下划线实例名：同一字段表（方法特化名使用）
	t.structFields[specializedName] = fields
	t.structFieldIndices[specializedName] = fieldIndices
	t.typeNames[specializedName] = canonical

	// 用户析构不是源码调用，不会触发按需特化：实例化类型时主动生成
	// 泛型 impl 中的 drop 方法（否则作用域收尾的析构调用链接不到实现）。
	for _, impl := range t.genericImplBlocks[baseName] {
		// 泛型 impl 的接口实现：为具体实例登记 typeImplements，
		// 供泛型约束（如 fmt.Println<T: Display> 的 T = Box<int>）判定。
		if impl.Interface != nil {
			if t.typeImplements[canonical] == nil {
				t.typeImplements[canonical] = make(map[string]bool)
			}
			for _, key := range interfaceNameAliases(impl.Interface.Value) {
				t.typeImplements[canonical][key] = true
			}
		}
		for _, method := range impl.Methods {
			if method == nil || method.Name == nil {
				continue
			}
			// drop/clone 都由编译器在作用域收尾或跨界时调用，不会出现在
			// 源码调用点，必须在这里主动特化，否则生成未定义符号。
			if method.Name.Value == "drop" || method.Name.Value == "clone" {
				t.specializeImplMethod(impl, baseName, typeArgs, method.Name.Value)
			}
		}
	}
}

// specializeImplMethod 特化泛型 impl 块的方法
// specializeGenericImplMethod 在全部泛型 impl 块中查找并特化指定方法。
// 同一泛型结构体可拆成多个 impl 块；不能只查最后一块，否则前面的方法会
// 随 map 覆盖而静默丢失。方法名重复已由语义层拒绝。
func (t *Translator) specializeGenericImplMethod(baseName string, typeArgs []string, methodName string) {
	baseName = t.resolveGenericBase(baseName)
	blocks := t.genericImplBlocks[baseName]
	if len(blocks) == 0 {
		if impl, ok := t.genericImpls[baseName]; ok {
			blocks = []*parser.ImplStmt{impl}
		}
	}
	for _, impl := range blocks {
		for _, method := range impl.Methods {
			if method != nil && method.Name != nil && method.Name.Value == methodName {
				t.specializeImplMethod(impl, baseName, typeArgs, methodName)
				return
			}
		}
	}
}

func (t *Translator) specializeImplMethod(genericImpl *parser.ImplStmt, baseName string, typeArgs []string, methodName string) {
	// 构建特化名称：Result_int.ok（baseName 已归一化为规范键，跨包为 lib.Box）
	if baseName == "" {
		baseName, _ = parseGenericName(genericImpl.StructName.Value)
	}
	// 跨包泛型 impl：特化体按结构体所属包的上下文翻译（包内短名 Box<T>、Color 等
	// 需按当前包解析），否则结构体字面量会落到未登记的短名实例上。
	prevPkg := t.currentPkg
	if i := strings.LastIndex(baseName, "."); i >= 0 {
		t.currentPkg = baseName[:i]
	}
	defer func() { t.currentPkg = prevPkg }()
	canonicalArgs := make([]string, len(typeArgs))
	for i, a := range typeArgs {
		canonicalArgs[i] = t.genericSourceArg(a)
	}
	specializedName := baseName + "_" + t.genericInstanceSuffix(typeArgs)
	methodFullName := specializedName + "." + methodName

	// 检查是否已经特化过
	if t.specializedFuncs[methodFullName] {
		return
	}

	// 查找方法定义
	var methodDef *parser.FnStmt
	for _, method := range genericImpl.Methods {
		if method.Name.Value == methodName {
			methodDef = method
			break
		}
	}
	if methodDef == nil {
		return
	}

	// 构建类型参数映射（源码类型名，供语义分析与类型替换使用）
	typeParamMap := make(map[string]string)
	for i, tp := range genericImpl.TypeParams {
		if i < len(canonicalArgs) {
			typeParamMap[tp.Name.Value] = canonicalArgs[i]
		}
	}

	// 确保结构体字段已实例化（字段查找/类型推断依赖）
	t.specializeStruct(baseName, canonicalArgs)

	// 创建特化方法的 AST 副本（切片必须深拷贝：模板会被多个实例共享）
	specializedMethod := *methodDef
	specializedMethod.Name = &parser.Identifier{Value: methodFullName}
	specializedMethod.TypeParams = nil
	if len(methodDef.Params) > 0 {
		specializedMethod.Params = make([]parser.Param, len(methodDef.Params))
		copy(specializedMethod.Params, methodDef.Params)
	}
	if len(methodDef.ReturnTypes) > 0 {
		specializedMethod.ReturnTypes = make([]*parser.Identifier, len(methodDef.ReturnTypes))
		copy(specializedMethod.ReturnTypes, methodDef.ReturnTypes)
	}
	if methodDef.Receiver != nil {
		receiverCopy := *methodDef.Receiver
		specializedMethod.Receiver = &receiverCopy
	}

	// 更新接收者类型为源码规范实例名（语义层据此解析具体类型）
	receiverTypeName := t.genericCanonicalName(baseName, canonicalArgs)
	if specializedMethod.Receiver != nil {
		specializedMethod.Receiver.TypeName = &parser.Identifier{Value: receiverTypeName}
	}

	// 替换参数/返回类型中的类型参数
	for i := range specializedMethod.Params {
		if specializedMethod.Params[i].Type != nil {
			specializedMethod.Params[i].Type = &parser.Identifier{
				Value: substituteTypeParams(specializedMethod.Params[i].Type.Value, typeParamMap),
			}
		}
	}
	for i := range specializedMethod.ReturnTypes {
		if specializedMethod.ReturnTypes[i] != nil {
			specializedMethod.ReturnTypes[i] = &parser.Identifier{
				Value: substituteTypeParams(specializedMethod.ReturnTypes[i].Value, typeParamMap),
			}
		}
	}

	// 设置当前类型参数映射（用于方法体内的结构体字面量）
	t.currentTypeParams = typeParamMap
	defer func() { t.currentTypeParams = nil }()

	// 单态化回调：通知外部补语义分析（类型检查/drop 标记）
	if t.onSpecialize != nil {
		t.onSpecialize(&specializedMethod, t.sourceTypeParams(typeParamMap), methodFullName)
	}

	// 注册并翻译特化方法
	t.registerFunction(&specializedMethod)
	t.translateFunction(&specializedMethod)
	t.specializedFuncs[methodFullName] = true
}

// fnTypeParamSegs 取函数类型编码的参数类型段（`__p` 之后）。无该段返回 nil。
func fnTypeParamSegs(typ string) []string {
	bi := strings.Index(typ, "__p")
	if bi < 0 {
		return nil
	}
	return strings.Split(typ[bi+3:], "_")
}
