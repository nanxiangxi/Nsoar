package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strconv"
	"strings"
)

// ============================================================================
// 泛型（generics.md）
//
// V1 采用纯单态化 + 惰性实例化：
//   - 泛型声明在收集阶段只登记模板，不解析字段/参数类型；
//   - 类型名 `Base<args>` 首次出现时实例化出规范名 `Base<arg1,arg2>`
//     的结构体类型与成员符号；
//   - 函数体内的类型检查在翻译器单态化回调 AnalyzeSpecializedFunc 中补做。
// ============================================================================

// splitGenericTypeName 拆分 `Base<A,B>` → ("Base", ["A","B"], true)。
// 不是泛型名的返回 ok=false。
//
// 类型实参本身可以是泛型实例（`Box<Box<int>>`、`Pair<Box<int>,int>`，D304）：
// 按**顶层**逗号切分（尖括号深度为 0 的 `,` 才是分隔符），所以内层的
// `Box<int>` 会作为一个完整实参保留下来。
func splitGenericTypeName(name string) (string, []string, bool) {
	if !strings.HasSuffix(name, ">") {
		return name, nil, false
	}
	idx := strings.IndexByte(name, '<')
	if idx <= 0 {
		return name, nil, false
	}
	inner := name[idx+1 : len(name)-1]
	args := make([]string, 0, 2)
	depth := 0
	start := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '<':
			depth++
		case '>':
			if depth == 0 {
				return name, nil, false // 尖括号不配对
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
		return name, nil, false
	}
	args = append(args, strings.TrimSpace(inner[start:]))
	for _, a := range args {
		if a == "" {
			return name, nil, false
		}
	}
	return name[:idx], args, true
}

// canonicalGenericArg 把类型实参规范化为源码类型名（类型参数绑定 → 具体类型）。
func (a *Analyzer) canonicalGenericArg(arg string) string {
	arg = strings.TrimSpace(arg)
	if concrete, ok := a.st.ResolveTypeParam(arg); ok && concrete != arg {
		return a.canonicalGenericArg(concrete)
	}
	if t := ResolveTypeName(arg, a.st); t != nil {
		return coreTypeCanonicalName(t)
	}
	return arg
}

// coreTypeCanonicalName 核心类型 → 源码规范名（用于泛型实例名）。
func coreTypeCanonicalName(t *core.Type) string {
	if t == nil {
		return ""
	}
	switch t.Kind {
	case core.TypeI8:
		return "i8"
	case core.TypeI16:
		return "i16"
	case core.TypeI32:
		return "i32"
	case core.TypeI64:
		return "i64"
	case core.TypeI128:
		return "i128"
	case core.TypeU8:
		return "u8"
	case core.TypeU16:
		return "u16"
	case core.TypeU32:
		return "u32"
	case core.TypeU64:
		return "u64"
	case core.TypeU128:
		return "u128"
	case core.TypeF32:
		return "f32"
	case core.TypeF64:
		return "f64"
	case core.TypeBool:
		return "bool"
	case core.TypeString:
		return "string"
	case core.TypeVoid:
		return "void"
	case core.TypePtr:
		// 裸 `ptr` 无元素类型；ptr<T> 带元素类型（解引用语义由 T 决定）。
		if t.ElemType == nil {
			return "ptr"
		}
		return "ptr<" + coreTypeCanonicalName(t.ElemType) + ">"
	case core.TypeStruct, core.TypeEnum:
		return t.Name
	case core.TypeArray:
		if t.FixedLen > 0 {
			return "[" + strconv.Itoa(t.FixedLen) + "]" + coreTypeCanonicalName(t.ElemType)
		}
		return "[]" + coreTypeCanonicalName(t.ElemType)
	case core.TypeMap:
		return "map[" + coreTypeCanonicalName(t.KeyType) + "]" + coreTypeCanonicalName(t.ValueType)
	case core.TypeTask:
		return "Task<" + coreTypeCanonicalName(t.ElemType) + ">"
	case core.TypeChan:
		return "Chan<" + coreTypeCanonicalName(t.ElemType) + ">"
	case core.TypeShared:
		return "Shared<" + coreTypeCanonicalName(t.ElemType) + ">"
	case core.TypeFunc:
		// 与解析器的函数类型编码一致（fn_<参数个数>_<返回类型>），
		// 使 `f fn(T) : U` 这类形参模式可以推断返回类型参数。
		ret := "void"
		if len(t.MultiReturns) > 0 {
			parts := make([]string, len(t.MultiReturns))
			for i, r := range t.MultiReturns {
				parts[i] = coreTypeCanonicalName(r)
			}
			ret = "(" + strings.Join(parts, ",") + ")"
		} else if t.ReturnType != nil {
			ret = coreTypeCanonicalName(t.ReturnType)
		}
		// 参数类型段（与 parser 的编码一致）：`fn(T)` 与 `fn(ptr)` 不同型。
		name := "fn_" + strconv.Itoa(len(t.ParamTypes)) + "_" + ret
		if len(t.ParamTypes) > 0 {
			parts := make([]string, len(t.ParamTypes))
			for i, p := range t.ParamTypes {
				parts[i] = coreTypeCanonicalName(p)
			}
			name += "__p" + strings.Join(parts, "_")
		}
		return name
	}
	return t.String()
}

// instantiateGenericStruct 实例化泛型结构体模板，返回具体类型符号。
// 同一 canonical 名只实例化一次。
func (a *Analyzer) instantiateGenericStruct(tmpl *GenericStructTemplate, args []string) *Symbol {
	if tmpl == nil {
		return nil
	}
	if len(args) != len(tmpl.TypeParams) {
		return nil // 数量校验由 validateGenericTypeName 报告
	}
	// 类型实参仍是模板自身的类型参数占位（未绑定到具体类型）：这是声明期/模板
	// 形状校验（如分析 `impl<T> Box<T>` 的方法签名 `Box<T>`），此时不应实例化出
	// 形如 `Box<T>` 的伪实例——真正使用处会把类型参数替换为具体类型再实例化。
	for _, arg := range args {
		for _, tp := range tmpl.TypeParams {
			if arg != tp {
				continue
			}
			if c, bound := a.st.ResolveTypeParam(arg); !bound || c == arg {
				return nil
			}
		}
	}
	// 跨包实例化：字段/方法签名里的短类型名（Box<T>、Color）须按模板所属包解析。
	savedActive := a.st.ActivePackage()
	if tmpl.Pkg != "" {
		a.st.SetActivePackage(tmpl.Pkg)
	}
	defer a.st.SetActivePackage(savedActive)
	canonArgs := make([]string, len(args))
	for i, arg := range args {
		canonArgs[i] = a.canonicalGenericArg(arg)
	}
	canonical := tmpl.Name + "<" + strings.Join(canonArgs, ",") + ">"

	if sym := a.st.Resolve(canonical); sym != nil && sym.Type != nil &&
		sym.Type.Kind == core.TypeStruct && len(sym.Type.Fields) > 0 {
		return sym
	}
	if tmpl.Instances == nil {
		tmpl.Instances = make(map[string]*Symbol)
	}
	if sym, ok := tmpl.Instances[canonical]; ok {
		return sym
	}

	// 先注册空壳：字段类型可能自引用/互相引用
	structType := core.NewStructType(canonical, nil)
	sym := &Symbol{
		Name:        canonical,
		Kind:        SymStruct,
		Type:        structType,
		ExportLevel: getExportLevel(tmpl.Name),
		Pkg:         tmpl.Pkg,
		File:        tmpl.File,
		Pos:         tmpl.Pos,
	}
	tmpl.Instances[canonical] = sym
	if existing := a.st.Resolve(canonical); existing != nil {
		// 已有同名符号（重复实例化壳）：复用
		if existing.Type != nil && existing.Type.Kind == core.TypeStruct && len(existing.Type.Fields) > 0 {
			return existing
		}
	}
	a.st.DefineGlobal(canonical, sym)

	// 绑定类型参数 → 解析字段类型
	bindings := make(map[string]string, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		bindings[tp] = canonArgs[i]
	}
	a.st.BindTypeParams(bindings)
	defer a.st.UnbindTypeParams()

	fields := make([]core.StructField, 0, len(tmpl.Decl.Fields))
	for i, f := range tmpl.Decl.Fields {
		var fieldType *core.Type
		if f.Type != nil {
			fieldType = ResolveTypeName(f.Type.Value, a.st)
		}
		if fieldType == nil {
			fieldType = core.I64Type
		}
		fields = append(fields, core.StructField{
			Name:        f.Name.Value,
			Type:        fieldType,
			ExportLevel: getExportLevel(f.Name.Value),
			Index:       i,
		})
	}
	structType.Fields = fields
	if a.RecordTypes {
		a.declFacts.recordGenericStruct(canonical, fields, tmpl.Decl.Fields, tmpl.Pos, tmpl.Pkg)
	}

	// 泛型 impl 块的方法：为具体类型注册签名符号。
	// 允许同一结构体拆分为多个 impl 块（方法名重复已在声明阶段拒绝），
	// 因此必须遍历全部块，不能只看最后一块。
	for _, impl := range a.genericImplBlocks[tmpl.Name] {
		// 接口实现：按签名校验（参数个数/类型/返回类型）
		if impl.Interface != nil {
			a.verifyGenericInterfaceImpl(impl, canonical, bindings)
		}
		for _, method := range impl.Methods {
			a.registerGenericMethodSymbol(impl, method, canonical, bindings)
		}
	}

	return sym
}

// substituteTypeParamBindings 用类型参数绑定替换类型名中的类型参数（T / []T / map[K]V / Base<T>）。
func substituteTypeParamBindings(name string, bindings map[string]string) string {
	name = strings.TrimSpace(name)
	if v, ok := bindings[name]; ok {
		return v
	}
	if strings.HasPrefix(name, "[]") {
		return "[]" + substituteTypeParamBindings(name[2:], bindings)
	}
	if strings.HasPrefix(name, "map[") {
		if idx := strings.IndexByte(name, ']'); idx > 4 {
			return "map[" + substituteTypeParamBindings(name[4:idx], bindings) + "]" +
				substituteTypeParamBindings(name[idx+1:], bindings)
		}
	}
	if base, args, ok := splitGenericTypeName(name); ok && len(args) > 0 {
		out := make([]string, len(args))
		for i, a := range args {
			out[i] = substituteTypeParamBindings(a, bindings)
		}
		return base + "<" + strings.Join(out, ",") + ">"
	}
	return name
}

// verifyGenericInterfaceImpl 在泛型 impl 实例化时按签名校验接口实现。
// 接口未登记（尚未收集）时跳过，避免收集顺序导致的误报。
func (a *Analyzer) verifyGenericInterfaceImpl(impl *parser.ImplStmt, canonical string, bindings map[string]string) {
	ifaceName := impl.Interface.Value
	var ifaceMethods []parser.MethodSig
	found := false
	for _, key := range interfaceKeyAliases(ifaceName) {
		if m, ok := a.interfaceDefs[key]; ok {
			ifaceMethods, found = m, true
			break
		}
	}
	if !found {
		return
	}
	implMethods := make(map[string]*parser.FnStmt)
	for _, m := range impl.Methods {
		if m != nil && m.Name != nil {
			implMethods[m.Name.Value] = m
		}
	}
	for _, im := range ifaceMethods {
		if im.Name == nil {
			continue
		}
		name := im.Name.Value
		m, ok := implMethods[name]
		if !ok {
			a.diags.Error(impl.GetPos(), "类型 '%s' 未实现接口 '%s' 的方法 '%s'", canonical, ifaceName, name)
			continue
		}
		// 接口侧前导 self 参数剥离（impl 的接收者独立存放）
		wantParams := im.Params
		if len(wantParams) > 0 && wantParams[0].Name != nil && wantParams[0].Name.Value == "self" {
			wantParams = wantParams[1:]
		}
		if len(m.Params) != len(wantParams) {
			a.diags.Error(m.GetPos(),
				"类型 '%s' 的方法 '%s' 参数数量与接口 '%s' 不一致: 期望 %d 个，得到 %d 个",
				canonical, name, ifaceName, len(wantParams), len(m.Params))
			continue
		}
		for i := range wantParams {
			if wantParams[i].Type == nil || m.Params[i].Type == nil {
				continue
			}
			want := ResolveTypeName(substituteTypeParamBindings(wantParams[i].Type.Value, bindings), a.st)
			got := ResolveTypeName(substituteTypeParamBindings(m.Params[i].Type.Value, bindings), a.st)
			if want != nil && got != nil && !want.Equals(got) {
				a.diags.Error(m.Params[i].Type.GetPos(),
					"类型 '%s' 的方法 '%s' 第 %d 个参数类型与接口 '%s' 不一致: 期望 '%s'，得到 '%s'",
					canonical, name, i+1, ifaceName, want.String(), got.String())
			}
		}
		if im.ReturnType != nil {
			if len(m.ReturnTypes) != 1 {
				a.diags.Error(m.GetPos(),
					"类型 '%s' 的方法 '%s' 返回类型与接口 '%s' 不一致: 期望 1 个返回类型 '%s'，得到 %d 个",
					canonical, name, ifaceName, im.ReturnType.Value, len(m.ReturnTypes))
				continue
			}
			want := ResolveTypeName(substituteTypeParamBindings(im.ReturnType.Value, bindings), a.st)
			got := ResolveTypeName(substituteTypeParamBindings(m.ReturnTypes[0].Value, bindings), a.st)
			if want != nil && got != nil && !want.Equals(got) {
				a.diags.Error(m.ReturnTypes[0].GetPos(),
					"类型 '%s' 的方法 '%s' 返回类型与接口 '%s' 不一致: 期望 '%s'，得到 '%s'",
					canonical, name, ifaceName, want.String(), got.String())
			}
		} else if len(m.ReturnTypes) > 0 {
			a.diags.Error(m.ReturnTypes[0].GetPos(),
				"类型 '%s' 的方法 '%s' 返回类型与接口 '%s' 不一致: 接口无返回值，实现却返回 '%s'",
				canonical, name, ifaceName, m.ReturnTypes[0].Value)
		}
	}
}

// genericSpecializedMethodName 计算泛型实例方法的特化名（NIR 命名）：
// "Res<int>" + "drop" → "Res_i64.drop"。必须与翻译器
// `specializedName + "." + method` 完全一致（genericInstanceSuffix 按
// nirTypeOfSource 映射内置类型），否则析构调用链接不到实现。
func genericSpecializedMethodName(canonical, method string) string {
	lt := strings.IndexByte(canonical, '<')
	if lt < 0 || !strings.HasSuffix(canonical, ">") {
		return ""
	}
	base := canonical[:lt]
	// 保留包前缀（跨包：lib.Box<int> → lib.Box_i64.drop），与翻译器特化名一致；
	// 主程序无前缀，行为不变。
	argStr := canonical[lt+1 : len(canonical)-1]
	rawArgs := strings.Split(argStr, ",")
	parts := make([]string, len(rawArgs))
	for i, a := range rawArgs {
		a = strings.TrimSpace(a)
		switch a {
		case "bool":
			a = "i1"
		}
		parts[i] = a
	}
	return base + "_" + strings.Join(parts, "_") + "." + method
}

// genericBaseOf 取泛型实例名的基名：pkg.Box<int> → Box。
func genericBaseOf(canonical string) string {
	if i := strings.IndexByte(canonical, '<'); i >= 0 {
		canonical = canonical[:i]
	}
	// 保留包前缀（跨包 lib.Box<int> → lib.Box，用于查 genericImplBlocks）；
	// 主程序无前缀，行为不变。
	return canonical
}

// genericImplHasMethod 判断泛型结构体的任一 impl 块是否声明了指定方法。
func (a *Analyzer) genericImplHasMethod(base, method string) bool {
	for _, impl := range a.genericImplBlocks[base] {
		for _, m := range impl.Methods {
			if m != nil && m.Name != nil && m.Name.Value == method {
				return true
			}
		}
	}
	return false
}

// registerGenericMethodSymbol 为实例化类型注册方法签名符号（不分析函数体）。
func (a *Analyzer) registerGenericMethodSymbol(impl *parser.ImplStmt, method *parser.FnStmt, canonical string, bindings map[string]string) {
	if method == nil || method.Name == nil {
		return
	}
	fullName := canonical + "." + method.Name.Value
	// 实例化类型的用户析构/克隆约定：登记到 canonical 名下，声明点
	// structDropper("Res<int>") 才能找到；生成的调用名 Res<int>.drop
	// 经 codegen mapFuncName 映射为 Res_int_drop，与特化函数一致。
	if method.Name.Value == "drop" {
		a.registerStructDropper(canonical, "", "drop")
		// 特化方法名使用 NIR 类型后缀（Res<i64>.drop），与调用点
		// `specializedName + "." + method` 一致；marker 中的 DropperFn
		// 必须写同一个名字，否则作用域收尾的析构调用链接不到实现。
		if specialized := genericSpecializedMethodName(canonical, "drop"); specialized != "" {
			a.structDroppers[canonical] = specialized
		}
		if blocksSuspend(a, method) {
			a.diags.Error(method.GetPos(), "析构函数 'drop' 不得包含挂起点（作用域收尾是同步路径）")
		}
	}
	if method.Name.Value == "clone" && len(method.Params) == 0 && method.Receiver != nil {
		// 与普通结构体同一约定：只有带自定义析构的类型可以定义 clone。
		base := genericBaseOf(canonical)
		if !a.genericImplHasMethod(base, "drop") {
			a.diags.Error(method.GetPos(),
				"普通结构体的 '.clone()' 由编译器内置深拷贝，不能定义 'fn self clone()'")
		} else {
			a.registerStructCloner(canonical, "", "clone")
			if specialized := genericSpecializedMethodName(canonical, "clone"); specialized != "" {
				a.structCloners[canonical] = specialized
			}
		}
	}
	if sym := a.st.Resolve(fullName); sym != nil && !a.RecordTypes {
		return
	}
	var paramTypes []*core.Type
	var factParams []DeclFactParam
	for _, p := range method.Params {
		t := core.I64Type
		if p.Type != nil {
			if resolved := ResolveTypeName(p.Type.Value, a.st); resolved != nil {
				t = resolved
			}
		}
		paramTypes = append(paramTypes, t)
		pn := ""
		if p.Name != nil {
			pn = p.Name.Value
		}
		factParams = append(factParams, DeclFactParam{Name: pn, Type: t.String()})
	}
	retType := core.VoidType
	if len(method.ReturnTypes) == 1 {
		if t := ResolveTypeName(method.ReturnTypes[0].Value, a.st); t != nil {
			retType = t
		}
	}
	if a.RecordTypes {
		ret := ""
		if retType != core.VoidType {
			ret = retType.String()
		}
		a.declFacts.recordGenericMethod(canonical, method.Name.Value, factParams, ret, method.GetPos(), "")
	}
	if sym := a.st.Resolve(fullName); sym != nil {
		return
	}
	if len(method.ReturnTypes) > 1 {
		var multi []*core.Type
		for _, rt := range method.ReturnTypes {
			t := core.I64Type
			if resolved := ResolveTypeName(rt.Value, a.st); resolved != nil {
				t = resolved
			}
			multi = append(multi, t)
		}
		a.multiReturns[fullName] = multi
	}
	a.st.DefineGlobal(fullName, &Symbol{
		Name:        fullName,
		Kind:        SymFunction,
		Type:        core.NewFuncType(paramTypes, retType),
		ExportLevel: getExportLevel(method.Name.Value),
	})
	if _, exists := a.fnAsts[fullName]; !exists {
		a.fnAsts[fullName] = &fnEntry{stmt: method}
	}
	if method.ErrorType != nil {
		if types := declaredErrorTypes(method.ErrorType); len(types) > 0 {
			a.funcErrorTypes[fullName] = strings.Join(types, "|")
		}
	}
}

// validateGenericTypeName 校验泛型类型名的类型参数数量并触发实例化。
// 非泛型名直接返回 nil。
func (a *Analyzer) validateGenericTypeName(name string, pos core.SourcePos) *core.Type {
	base, args, ok := splitGenericTypeName(name)
	if !ok {
		// 泛型结构体裸名（缺少 `<...>`）不是具体类型：
		// 实例化必须写 `Box<int>`（规范 generics.md §3）。
		if sym := a.st.Resolve(name); sym != nil && sym.GenericStruct != nil {
			a.diags.Error(pos,
				"泛型类型 '%s' 需要类型实参（如 '%s<int>'）",
				name, name)
		}
		return nil
	}
	if concrete, found := a.st.ResolveTypeParam(name); found {
		return ResolveTypeName(concrete, a.st)
	}
	sym := a.st.Resolve(base)
	if sym == nil || sym.GenericStruct == nil {
		return nil
	}
	tmpl := sym.GenericStruct
	if len(args) != len(tmpl.TypeParams) {
		a.diags.Error(pos,
			"泛型类型 '%s' 的类型参数数量不匹配: 期望 %d 个，得到 %d 个",
			tmpl.Name, len(tmpl.TypeParams), len(args))
		return nil
	}
	// D358：类型实参里的旧别名（Chan<int>）也要明确拒绝——
	// 否则 `int` 被当成未定义类型，报错指向「未实现约束接口」而非根因。
	for _, arg := range args {
		if repl, ok := core.LegacyTypeAlias(strings.TrimSpace(arg)); ok {
			a.diags.Error(pos, "类型 '%s' 已移除（D358）：请改用 '%s'", strings.TrimSpace(arg), repl)
			return nil
		}
	}
	inst := a.instantiateGenericStruct(tmpl, args)
	if inst == nil {
		return nil
	}
	return inst.Type
}

// resolveTypeNameAt 解析类型名并附带泛型实例化校验。
func (a *Analyzer) resolveTypeNameAt(name string, pos core.SourcePos) *core.Type {
	// D358：旧类型别名（int/int64/uint8/float64/byte/char…）已移除。
	// 必须在这里明确拒绝，否则它们会被当成用户自定义类型继续处理，
	// 最终报出「未实现约束接口 Display」这类指错方向的错误。
	if repl, ok := core.LegacyTypeAlias(strings.TrimSpace(name)); ok {
		a.diags.Error(pos, "类型 '%s' 已移除（D358）：请改用 '%s'", strings.TrimSpace(name), repl)
		return nil
	}
	// 新内存模型（19_unsafe.md §1）：ptr<T> 是**编译器内部原语**，只在特权源
	// （运行时内核 / 标准库）可用。用户代码写 ptr<T> 直接拒绝——用户层的
	// 引用一律是句柄 Handle<T>，由编译器自动推导，没有指针语法。
	trimmed := strings.TrimSpace(name)
	if (trimmed == "ptr" || strings.HasPrefix(trimmed, "ptr<")) && !a.isPrivilegedSource() {
		a.diags.Error(pos,
			"裸指针类型 '%s' 属于编译器内部原语，用户代码不可使用（unsafe 已从用户语法移除，见 19_unsafe.md §1）", trimmed)
		return nil
	}
	// 接口不是值类型：V1 无虚表/动态派发，禁止把接口名用作类型标注。
	// （接口仅可用于 `impl T : I` 与泛型约束 `<T: I>`。）
	if a.interfaceNames[name] {
		// 若本作用域另有同名结构体/枚举则以其为准（接口短名不抢占）。
		if sym := a.st.Resolve(name); sym == nil || (sym.Kind != SymStruct && sym.Kind != SymEnum) {
			a.diags.Error(pos, "接口 '%s' 不能作为值类型（当前不支持动态派发）", name)
			return nil
		}
	}
	// 复合类型里的元素类型同样不能是接口：`[]Shape` / `map[string]Shape` /
	// `ptr<Shape>`。漏掉时 `[]Shape` 的元素解析失败会被静默降级成 int，
	// 用户看到的是「元素类型不匹配」这种指错方向的诊断。
	a.checkNestedInterfaceType(name, pos)
	t := a.validateGenericTypeName(name, pos)
	// 泛型枚举实例类型名（`lib.Maybe<i64>` / `Box<i64>`）：validateGenericTypeName
	// 只处理泛型**结构体**，泛型枚举会返回 nil。此前依赖 ResolveTypeName 的弱分支，
	// 跨包时 `a.st.Resolve(base)` 拿不到 GenericEnum 就整体失败 → 类型标注被静默
	// 兜底成 i64（D381）。这里显式走枚举校验/实例化路径。
	if t == nil {
		if _, _, isGen := splitGenericTypeName(name); isGen {
			if et := a.validateGenericEnumTypeName(name, pos); et != nil {
				t = et
			}
		}
	}
	if t == nil && strings.HasPrefix(name, "map[") {
		// 非泛型类型（含 Map）走常规解析，但要顺带校验 Map 的键类型：
		// 键必须「值语义可比较」（09_map.md §1）。结构体/数组/Map/函数值
		// 作键在运行期没有稳定的哈希与相等语义，必须在这里拒绝——否则
		// 生成的代码会按机器字比较指针，两个内容相同的结构体被当成不同的键。
		t = ResolveTypeName(name, a.st)
	}
	if t != nil {
		if t.Kind == core.TypeMap && t.KeyType != nil && !isMapKeyType(t.KeyType) {
			a.diags.Error(pos,
				"类型 '%s' 不能作为 Map 的键（标量/string/bool/枚举/裸指针按一字槽存储；i128 超出机器字）",
				t.KeyType.String())
		}
		return t
	}
	// ptr<T> 的元素类型必须已定义（否则静默退化成按字节指针，用户看到
	// 的是「存取宽度不对」而不是「类型名打错了」，非常难查）。
	if strings.HasPrefix(name, "ptr<") && strings.HasSuffix(name, ">") {
		inner := strings.TrimSpace(name[len("ptr<") : len(name)-1])
		if inner != "" && ResolveTypeName(inner, a.st) == nil {
			if sym := a.st.Resolve(inner); sym == nil {
				a.diags.Error(pos, "指针元素类型 '%s' 未定义", inner)
			}
		}
	}
	return ResolveTypeName(name, a.st)
}

// checkNestedInterfaceType 检查复合类型实参里的接口名（递归到最内层）。
//
//	[]Shape → 检查 Shape；map[string]Shape → 检查 Shape；[3]Shape 同理；
//	ptr<Shape> / Box<Shape> 也递归。
func (a *Analyzer) checkNestedInterfaceType(name string, pos core.SourcePos) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return
	case strings.HasPrefix(name, "[]"):
		a.checkNestedInterfaceType(name[2:], pos)
		return
	case strings.HasPrefix(name, "ptr<") && strings.HasSuffix(name, ">"):
		a.checkNestedInterfaceType(name[len("ptr<"):len(name)-1], pos)
		return
	case strings.HasPrefix(name, "map["):
		inner := name[4:]
		if i := strings.Index(inner, "]"); i >= 0 {
			a.checkNestedInterfaceType(inner[:i], pos)
			a.checkNestedInterfaceType(inner[i+1:], pos)
		}
		return
	}
	if n, elem, ok := core.ParseFixedArrayType(name); ok {
		_ = n
		a.checkNestedInterfaceType(elem, pos)
		return
	}
	// 最内层：是接口名且没有同名结构体/枚举顶替 → 拒绝
	if !a.interfaceNames[name] {
		return
	}
	if sym := a.st.Resolve(name); sym != nil && (sym.Kind == SymStruct || sym.Kind == SymEnum) {
		return
	}
	a.diags.Error(pos, "接口 '%s' 不能作为元素类型（当前不支持动态派发）", name)
}

// genericStructLiteralArgs 从字面量字段值推断泛型结构体的类型实参（§4.2）。
// 返回 (args, true) 表示全部推断成功。
func (a *Analyzer) genericStructLiteralArgs(tmpl *GenericStructTemplate, lit *parser.StructLit) ([]string, bool) {
	args := make([]string, len(tmpl.TypeParams))
	wanted := make(map[string]bool, len(tmpl.TypeParams))
	paramIdx := make(map[string]int, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		wanted[tp] = true
		paramIdx[tp] = i
	}
	bound := make([]bool, len(tmpl.TypeParams))
	// 按字段声明顺序遍历（结果确定）；字段模式可为 T / []T / map[K]V /
	// Base<A,B>——与函数调用的参数推断使用同一套模式匹配。
	for _, f := range tmpl.Decl.Fields {
		if f.Name == nil || f.Type == nil {
			continue
		}
		valExpr, ok := lit.Fields[f.Name.Value]
		if !ok || valExpr == nil {
			continue
		}
		at := InferExprType(valExpr, a.st)
		if at == nil {
			continue
		}
		for _, b := range matchTypePattern(f.Type.Value, coreTypeCanonicalName(at), wanted) {
			idx := paramIdx[b.Name]
			if !bound[idx] {
				args[idx] = b.Value
				bound[idx] = true
				continue
			}
			if args[idx] != b.Value {
				a.diags.Error(valExpr.GetPos(),
					"类型参数 '%s' 的推断冲突: 先前推断为 '%s'，此处为 '%s'",
					b.Name, args[idx], b.Value)
				return nil, false
			}
		}
	}
	for i := range bound {
		if !bound[i] {
			return nil, false
		}
	}
	return args, true
}

// typeBinding 一次模式匹配得到的类型参数候选绑定。
type typeBinding struct {
	Name  string
	Value string
}

// matchTypePattern 用形参类型模式（T / []T / map[K]V / Base<A,B>）
// 匹配实参的规范类型名，返回模式中出现的类型参数候选绑定。
// 纯文本递归：实参已由 coreTypeCanonicalName 规范化（数组/Map/泛型实例
// 都保留结构），因此无需再次解析核心类型。
func matchTypePattern(pattern, actual string, wanted map[string]bool) []typeBinding {
	pattern = strings.TrimSpace(pattern)
	actual = strings.TrimSpace(actual)
	if pattern == "" || actual == "" {
		return nil
	}
	if wanted[pattern] {
		return []typeBinding{{Name: pattern, Value: actual}}
	}
	// 函数类型模式（解析器编码 fn_<参数个数>_<返回类型>）：按返回类型
	// 绑定类型参数，如 `f fn(T) : U` 的 U。参数类型不参与推断（编码只保留个数）。
	if strings.HasPrefix(pattern, "fn_") {
		return matchFuncEncodingPattern(pattern, actual, wanted)
	}
	if pn, pe, pok := core.ParseFixedArrayType(pattern); pok {
		if an, ae, aok := core.ParseFixedArrayType(actual); aok && pn == an {
			return matchTypePattern(pe, ae, wanted)
		}
		return nil
	}
	if strings.HasPrefix(pattern, "[]") {
		if strings.HasPrefix(actual, "[]") {
			return matchTypePattern(pattern[2:], actual[2:], wanted)
		}
		return nil
	}
	// 裸指针 ptr<T>：元素类型参与推断（generic fn f(p ptr<T>) 可推断 T）
	if strings.HasPrefix(pattern, "ptr<") && strings.HasSuffix(pattern, ">") {
		if strings.HasPrefix(actual, "ptr<") && strings.HasSuffix(actual, ">") {
			return matchTypePattern(pattern[4:len(pattern)-1], actual[4:len(actual)-1], wanted)
		}
		return nil
	}
	if strings.HasPrefix(pattern, "map[") {
		pIdx := strings.IndexByte(pattern, ']')
		aIdx := strings.IndexByte(actual, ']')
		if pIdx > 4 && aIdx > 4 && strings.HasPrefix(actual, "map[") {
			var out []typeBinding
			out = append(out, matchTypePattern(pattern[4:pIdx], actual[4:aIdx], wanted)...)
			out = append(out, matchTypePattern(pattern[pIdx+1:], actual[aIdx+1:], wanted)...)
			return out
		}
		return nil
	}
	base, args, ok := splitGenericTypeName(pattern)
	if !ok || len(args) == 0 {
		return nil
	}
	aBase, aArgs, aOK := splitGenericTypeName(actual)
	if !aOK || len(aArgs) != len(args) || !sameTypeBase(base, aBase) {
		return nil
	}
	var out []typeBinding
	for i, p := range args {
		out = append(out, matchTypePattern(p, aArgs[i], wanted)...)
	}
	return out
}

// matchFuncEncodingPattern 匹配函数类型编码 fn_<参数个数>_<返回类型>。
// 参数个数必须一致；返回类型参与递归匹配（可继续绑定类型参数）。
func matchFuncEncodingPattern(pattern, actual string, wanted map[string]bool) []typeBinding {
	if !strings.HasPrefix(actual, "fn_") {
		return nil
	}
	pRest, aRest := pattern[len("fn_"):], actual[len("fn_"):]
	// 参数类型段（`__p<types>`）不是返回类型的一部分，先截掉；
	// 否则 `fn_1_void__pint` 的返回类型会被当成 `void__pint`。
	if bi := strings.Index(pRest, "__p"); bi >= 0 {
		pRest = pRest[:bi]
	}
	if bi := strings.Index(aRest, "__p"); bi >= 0 {
		aRest = aRest[:bi]
	}
	pUS, aUS := strings.IndexByte(pRest, '_'), strings.IndexByte(aRest, '_')
	if pUS <= 0 || aUS <= 0 || pRest[:pUS] != aRest[:aUS] {
		return nil
	}
	// 参数类型段也参与推断（`fn(T) : U` 的 T 只出现在参数里）。
	// 个数不同（旧编码无 `__p` 段）时跳过参数匹配，只按返回类型推断。
	var out []typeBinding
	pP, aP := fnParamSegs(pattern), fnParamSegs(actual)
	if len(pP) == len(aP) {
		for i := range pP {
			out = append(out, matchTypePattern(canonicalFnSeg(pP[i]), canonicalFnSeg(aP[i]), wanted)...)
		}
	}
	out = append(out, matchTypePattern(pRest[pUS+1:], aRest[aUS+1:], wanted)...)
	return out
}

// canonicalFnSeg 把参数段的类型名归一到源码规范名（int/int64 → int）。
// 语义层的类型比较一律用源码名（coreTypeCanonicalName），而 `__p` 段可能
// 来自 NIR 侧（i64）也可能来自源码侧（int），不归一会误报推断冲突。
func canonicalFnSeg(name string) string {
	switch name {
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
	return name
}

// fnParamSegs 取函数类型编码里的参数类型段（`__p` 之后，下划线分隔）。
// 无该段时返回 nil（旧编码，只保留参数个数）。
func fnParamSegs(typ string) []string {
	bi := strings.Index(typ, "__p")
	if bi < 0 {
		return nil
	}
	return strings.Split(typ[bi+3:], "_")
}

// sameTypeBase 比较泛型基名（容忍包限定前缀）。
func sameTypeBase(a, b string) bool {
	if a == b {
		return true
	}
	short := func(s string) string {
		if i := strings.LastIndexByte(s, '.'); i >= 0 {
			return s[i+1:]
		}
		return s
	}
	return short(a) == short(b)
}

// checkGenericCallInference 校验泛型函数调用的类型实参：
// 显式指定优先（§4.1），否则从实参推断；冲突/无法推断时编译报错（§9）。
func (a *Analyzer) checkGenericCallInference(expr *parser.CallExpr, entry *fnEntry) {
	if entry == nil || entry.stmt == nil || len(entry.stmt.TypeParams) == 0 {
		return
	}
	def := entry.stmt
	// 参数个数在定义处即可确定（与形参类型/单态化无关），多传/少传在此拒绝。
	// 泛型调用曾整段跳过参数检查，`fmt.Sprintf("x={} y={}", 7, 9)`（只收 1 个值参）
	// 被静默接受、多余实参丢弃（D179）。
	if len(expr.Args) != len(def.Params) {
		a.diags.Error(expr.GetPos(), "函数调用参数数量不匹配: 期望 %d 个参数, 得到 %d 个",
			len(def.Params), len(expr.Args))
		return
	}
	paramIndex := make(map[string]int, len(def.TypeParams))
	for i, tp := range def.TypeParams {
		paramIndex[tp.Name.Value] = i
	}
	bindings := make([]string, len(def.TypeParams))
	bound := make([]bool, len(def.TypeParams))

	// 显式类型实参（规范 §3.4/§4.1：显式指定优先于推断）
	if len(expr.TypeArgs) > 0 {
		if len(expr.TypeArgs) != len(def.TypeParams) {
			a.diags.Error(expr.GetPos(),
				"泛型函数 '%s' 的类型参数数量不匹配: 期望 %d 个，得到 %d 个",
				def.Name.Value, len(def.TypeParams), len(expr.TypeArgs))
			return
		}
		for i, arg := range expr.TypeArgs {
			// 单态化后的函数体会再次分析：显式类型实参可能仍是外层类型参数
			// 名（如泛型体内的 `identity<T>(…)`），按当前绑定解析为具体类型，
			// 否则会与实参推断结果（如 'int'）误报不一致。
			bindings[i] = a.canonicalGenericArg(arg)
			bound[i] = true
		}
	}

	// 从实参推断：按形参模式（T / []T / map[K]V / Base<A,B>）匹配实参类型。
	// 显式指定优先（§5.3）：已绑定的类型参数只做一致性检查。
	explicit := len(expr.TypeArgs) > 0
	wanted := make(map[string]bool, len(paramIndex))
	for name := range paramIndex {
		wanted[name] = true
	}
	for i, p := range def.Params {
		if i >= len(expr.Args) || p.Type == nil {
			continue
		}
		// 泛型枚举构造实参（D381）：`show<T>(Box.Wrap(x))` 里 `Box.Wrap(x)`
		// 脱离 hint 无类型（InferExprType 返回 nil）。改为把形参模式
		// `Box<T>` 与该变体载荷字段类型逐一匹配，从载荷实参反解类型参数。
		if a.tryInferFromEnumCtorArg(p.Type.Value, expr.Args[i], paramIndex, bindings, bound, explicit) {
			continue
		}
		at := InferExprType(expr.Args[i], a.st)
		if at == nil {
			continue
		}
		for _, b := range matchTypePattern(p.Type.Value, coreTypeCanonicalName(at), wanted) {
			idx := paramIndex[b.Name]
			if !bound[idx] {
				bindings[idx] = b.Value
				bound[idx] = true
				continue
			}
			if b.Value == bindings[idx] {
				continue
			}
			if explicit {
				// 未定型字面量按形参类型窄化（与普通函数实参一致）：
				// `id<int8>(127)` 合法；越界字面量由 literalCompatHandled
				// 报「超出可表示范围」，而不是泛化为类型不一致。
				if bt := core.ResolveTypeName(bindings[idx]); bt != nil {
					if a.literalCompatHandled(expr.Args[i], bt, expr.Args[i].GetPos()) {
						continue
					}
				}
				a.diags.Error(expr.Args[i].GetPos(),
					"实参类型 '%s' 与显式指定的类型参数 '%s' = '%s' 不一致",
					b.Value, b.Name, bindings[idx])
			} else {
				a.diags.Error(expr.Args[i].GetPos(),
					"类型参数 '%s' 的推断冲突: 先前推断为 '%s'，此处为 '%s'",
					b.Name, bindings[idx], b.Value)
			}
		}
	}

	// 推断失败：必须手动指定（§4.4.4）
	for i, tp := range def.TypeParams {
		if !bound[i] {
			a.diags.Error(expr.GetPos(),
				"无法推断类型参数 '%s'，请显式指定（如 '%s<%s>(...)'）",
				tp.Name.Value, def.Name.Value, tp.Name.Value)
			continue
		}
	}
}

// tryInferFromEnumCtorArg 从「泛型枚举变体构造」实参反解函数类型参数（D381）。
//
// `show<T>(b Box<T>)` 调用 `show(Box.Wrap(x))`：实参 `Box.Wrap(x)` 脱离
// hint 无类型。把形参模式 `Box<T>` 与该变体载荷字段类型逐一匹配，从载荷
// 实参反解枚举类型参数，再绑回函数类型参数。返回 true 表示已处理。
func (a *Analyzer) tryInferFromEnumCtorArg(paramPattern string, argExpr parser.Expr,
	paramIndex map[string]int, bindings []string, bound []bool, explicit bool) bool {
	base, patternArgs, ok := splitGenericTypeName(paramPattern)
	if !ok || len(patternArgs) == 0 {
		return false
	}
	call, ok := argExpr.(*parser.CallExpr)
	if !ok {
		return false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	variant, ok := infix.Right.(*parser.Identifier)
	if !ok || variant == nil {
		return false
	}
	enumName := ""
	switch left := infix.Left.(type) {
	case *parser.Identifier:
		enumName = left.Value
	case *parser.InfixExpr:
		if parts, ok := dottedParts(left); ok && len(parts) > 0 {
			enumName = parts[len(parts)-1]
		}
	}
	if enumName == "" {
		return false
	}
	enumBase, _, _ := splitGenericTypeName(enumName)
	sym := a.st.Resolve(enumBase)
	if sym == nil || sym.GenericEnum == nil {
		if parts, ok := dottedParts(infix.Left); ok && len(parts) >= 2 {
			if s := a.st.Resolve(strings.Join(parts[:len(parts)-1], ".") + "." + enumBase); s != nil {
				sym = s
			}
		}
	}
	if sym == nil || sym.GenericEnum == nil || !sameTypeBase(sym.GenericEnum.Name, base) {
		return false
	}
	tmpl := sym.GenericEnum
	// 该变体的载荷字段类型
	var fields []string
	for _, d := range tmpl.Decl.Decls {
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
	// 枚举类型参数索引
	enumIndex := make(map[string]int, len(tmpl.TypeParams))
	for i, n := range tmpl.TypeParams {
		enumIndex[n] = i
	}
	enumOut := make([]string, len(tmpl.TypeParams))
	enumBound := make([]bool, len(tmpl.TypeParams))
	for i, ft := range fields {
		if ft == "" {
			continue
		}
		if a.tryInferFromEnumCtorArg(ft, call.Args[i], enumIndex, enumOut, enumBound, false) {
			continue
		}
		at := InferExprType(call.Args[i], a.st)
		if at == nil {
			// 载荷是嵌套泛型枚举构造（`Wrap(Wrap(42))`）：递归求其完整实例类型
			if ct, ok := enumCtorInstanceType(a.st, call.Args[i]); ok {
				for _, b := range matchTypePattern(ft, ct, funcMapKeys(enumIndex)) {
					idx := enumIndex[b.Name]
					if !enumBound[idx] {
						enumOut[idx] = b.Value
						enumBound[idx] = true
					}
				}
			}
			continue
		}
		for _, b := range matchTypePattern(ft, coreTypeCanonicalName(at), funcMapKeys(enumIndex)) {
			idx := enumIndex[b.Name]
			if !enumBound[idx] {
				enumOut[idx] = b.Value
				enumBound[idx] = true
			}
		}
	}
	// 绑回函数类型参数：patternArgs[i] ↔ 枚举类型参数 i 的具体类型
	for i, arg := range patternArgs {
		if i >= len(tmpl.TypeParams) || !enumBound[i] {
			continue
		}
		idx, ok := paramIndex[arg]
		if !ok {
			continue
		}
		if !bound[idx] {
			bindings[idx] = enumOut[i]
			bound[idx] = true
		}
	}
	return true
}

// funcMapKeys 返回字符串键集合（matchTypePattern 的 wanted 参数用）。
func funcMapKeys(m map[string]int) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

// enumCtorConcreteType 计算泛型枚举变体构造的完整实例类型字符串（D381）。
// 例：`Box.Wrap(42)` → "Box<i64>"；`Box.Wrap(Box.Wrap(42))` → "Box<Box<i64>>"。
// 用载荷实参（递归）反解；无法确定（含无法求类型的载荷）时返回 ok=false。
func enumCtorInstanceType(st *SymbolTable, argExpr parser.Expr) (string, bool) {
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
		if parts, ok := dottedParts(left); ok && len(parts) > 0 {
			enumName = parts[len(parts)-1]
		}
	}
	if enumName == "" {
		return "", false
	}
	enumBase, explicitArgs, isGen := splitGenericTypeName(enumName)
	sym := st.Resolve(enumBase)
	if sym == nil || sym.GenericEnum == nil {
		return "", false
	}
	tmpl := sym.GenericEnum
	var fields []string
	for _, d := range tmpl.Decl.Decls {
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
	// 计算每个枚举类型参数的具体类型
	concrete := make(map[string]string, len(tmpl.TypeParams))
	if isGen && len(explicitArgs) == len(tmpl.TypeParams) {
		for i, tp := range tmpl.TypeParams {
			concrete[tp] = explicitArgs[i]
		}
	} else {
		enumIndex := make(map[string]int, len(tmpl.TypeParams))
		for i, n := range tmpl.TypeParams {
			enumIndex[n] = i
		}
		enumOut := make([]string, len(tmpl.TypeParams))
		enumBound := make([]bool, len(tmpl.TypeParams))
		for i, ft := range fields {
			if ft == "" {
				continue
			}
			at := InferExprType(call.Args[i], st)
			if at == nil {
				if ct, ok := enumCtorInstanceType(st, call.Args[i]); ok {
					for _, b := range matchTypePattern(ft, ct, funcMapKeys(enumIndex)) {
						idx := enumIndex[b.Name]
						if !enumBound[idx] {
							enumOut[idx] = b.Value
							enumBound[idx] = true
						}
					}
				}
				continue
			}
			for _, b := range matchTypePattern(ft, coreTypeCanonicalName(at), funcMapKeys(enumIndex)) {
				idx := enumIndex[b.Name]
				if !enumBound[idx] {
					enumOut[idx] = b.Value
					enumBound[idx] = true
				}
			}
		}
		for i, n := range tmpl.TypeParams {
			if !enumBound[i] {
				return "", false
			}
			concrete[n] = enumOut[i]
		}
	}
	parts := make([]string, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		parts[i] = concrete[tp]
	}
	return enumBase + "<" + strings.Join(parts, ",") + ">", true
}

// typeParamInParamType 判断形参类型是否直接使用某个类型参数（T 或 []T）。
func typeParamInParamType(paramType string, paramIndex map[string]int) (string, bool) {
	if _, ok := paramIndex[paramType]; ok {
		return paramType, true
	}
	if _, elem, ok := core.ParseFixedArrayType(paramType); ok {
		if _, ok := paramIndex[elem]; ok {
			return elem, true
		}
	}
	if strings.HasPrefix(paramType, "[]") {
		inner := paramType[2:]
		if _, ok := paramIndex[inner]; ok {
			return inner, true
		}
	}
	return "", false
}

// inferredArgName 由实参类型得到某个类型参数的推断名。
func (a *Analyzer) inferredArgName(paramType string, argType *core.Type) string {
	if _, _, fixed := core.ParseFixedArrayType(paramType); fixed {
		if argType.Kind == core.TypeArray && argType.ElemType != nil {
			return coreTypeCanonicalName(argType.ElemType)
		}
		return ""
	}
	if strings.HasPrefix(paramType, "[]") {
		if argType.Kind == core.TypeArray && argType.ElemType != nil {
			return coreTypeCanonicalName(argType.ElemType)
		}
		return ""
	}
	return coreTypeCanonicalName(argType)
}

// checkGenericDeclarations 校验泛型声明的类型参数规则（§8.1/§8.3）。
// 重复定义在解析器阶段已报告；这里检查未使用。
func (a *Analyzer) checkGenericDeclarations(stmt *parser.FnStmt) {
	if stmt == nil || len(stmt.TypeParams) == 0 {
		return
	}
	used := make(map[string]bool)
	for _, p := range stmt.Params {
		if p.Type != nil {
			markTypeParamsUsed(p.Type.Value, used)
		}
	}
	for _, rt := range stmt.ReturnTypes {
		markTypeParamsUsed(rt.Value, used)
	}
	a.reportUnusedTypeParams(stmt.TypeParams, used)
}

// checkGenericStructDeclarations 校验泛型结构体的类型参数规则（§6）：
// 声明后必须出现在字段类型中（泛型 impl 另见 checkGenericImplDeclarations）。
func (a *Analyzer) checkGenericStructDeclarations(stmt *parser.StructStmt) {
	if stmt == nil || len(stmt.TypeParams) == 0 {
		return
	}
	used := make(map[string]bool)
	for _, f := range stmt.Fields {
		if f.Type != nil {
			markTypeParamsUsed(f.Type.Value, used)
		}
	}
	a.reportUnusedTypeParams(stmt.TypeParams, used)
}

// validateGenericImplShape 校验 V1 泛型 impl 形态（用户 2026-10-27 决定）：
// 只允许与结构体模板一一对应的全参数 impl：
//   - `impl<A, B> Pair<A, B>`（类型参数可重命名，数量与位置必须对应）
//   - 禁止部分特化 `impl<A> Pair<A, int>` / `impl<A> Pair<A, A>`
//   - 禁止具体化 impl `impl Pair<int, string>`
//
// 返回 false 表示声明非法，调用方不得登记该模板。
func (a *Analyzer) validateGenericImplShape(stmt *parser.ImplStmt) bool {
	if stmt == nil || stmt.StructName == nil {
		return true
	}
	raw := stmt.StructName.Value
	base, args, isGeneric := splitGenericTypeName(raw)
	if !isGeneric {
		// `impl<T> Box` 这类目标缺少 <...>；若目标是泛型结构体则拒绝
		if sym := a.st.Resolve(raw); sym != nil && sym.GenericStruct != nil {
			a.diags.Error(stmt.StructName.GetPos(),
				"泛型 impl 的目标必须写类型参数（如 'impl<T> %s<T>'）", raw)
			return false
		}
		return true
	}
	sym := a.st.Resolve(base)
	if sym == nil || sym.GenericStruct == nil {
		return true // 未知结构体由既有诊断处理
	}
	tmpl := sym.GenericStruct
	params := make([]string, 0, len(tmpl.TypeParams))
	params = append(params, tmpl.TypeParams...)
	expected := base + "<" + strings.Join(params, ", ") + ">"

	if len(stmt.TypeParams) == 0 {
		a.diags.Error(stmt.StructName.GetPos(),
			"V1 不支持具体化泛型 impl：必须写全参数形式（如 'impl<%s> %s'）",
			strings.Join(params, ", "), expected)
		return false
	}
	if len(stmt.TypeParams) != len(tmpl.TypeParams) || len(args) != len(tmpl.TypeParams) {
		a.diags.Error(stmt.StructName.GetPos(),
			"泛型 impl 的类型参数数量必须与结构体模板一致（'%s' 需要 %d 个）",
			base, len(tmpl.TypeParams))
		return false
	}
	mismatch := false
	for i, arg := range args {
		tpName := ""
		if i < len(stmt.TypeParams) && stmt.TypeParams[i].Name != nil {
			tpName = stmt.TypeParams[i].Name.Value
		}
		if arg != tpName {
			mismatch = true
			break
		}
	}
	if mismatch {
		a.diags.Error(stmt.StructName.GetPos(),
			"V1 不支持泛型 impl 部分特化：目标必须按位置写成 '%s'", expected)
		return false
	}
	return true
}

// checkGenericImplMethodDuplicates 泛型 impl 方法名重复检查（含跨多个 impl 块）。
// 不能依赖解析顺序（用户 2026-10-27 决定）。
func (a *Analyzer) checkGenericImplMethodDuplicates(stmt *parser.ImplStmt, base string) {
	if stmt == nil {
		return
	}
	for _, method := range stmt.Methods {
		if method == nil || method.Name == nil {
			continue
		}
		key := a.currentPkg + "." + base + "." + method.Name.Value
		if prev, exists := a.methodDecls[key]; exists {
			a.diags.Error(method.GetPos(), "方法 '%s.%s' 重复定义（首次定义于 %s）",
				base, method.Name.Value, prev.String())
			continue
		}
		a.methodDecls[key] = method.GetPos()
	}
}

// checkGenericImplDeclarations 校验泛型 impl 的类型参数必须被使用：
// 使用位置包括 `impl<A,B> Pair<A,B>` 的类型名与方法签名。
func (a *Analyzer) checkGenericImplDeclarations(stmt *parser.ImplStmt) {
	if stmt == nil || len(stmt.TypeParams) == 0 {
		return
	}
	used := make(map[string]bool)
	declared := make(map[string]bool, len(stmt.TypeParams))
	for _, tp := range stmt.TypeParams {
		if tp.Name != nil {
			declared[tp.Name.Value] = true
		}
	}
	if stmt.StructName != nil {
		markTypeParamsUsed(stmt.StructName.Value, used)
		// impl 必须重复声明它引用的结构体类型参数（规范 §4）：
		// `impl<A> Pair<A, B>` 中的 B 未声明，特化时无法解析。
		if base, args, ok := splitGenericTypeName(stmt.StructName.Value); ok {
			if sym := a.st.Resolve(base); sym != nil && sym.GenericStruct != nil {
				for _, arg := range args {
					if !declared[arg] && genericTemplateHasParam(sym.GenericStruct, arg) {
						a.diags.Error(stmt.StructName.GetPos(),
							"类型参数 '%s' 未在 impl 中声明", arg)
					}
				}
			}
		}
	}
	for _, method := range stmt.Methods {
		for _, p := range method.Params {
			if p.Type != nil {
				markTypeParamsUsed(p.Type.Value, used)
			}
		}
		for _, rt := range method.ReturnTypes {
			markTypeParamsUsed(rt.Value, used)
		}
	}
	a.reportUnusedTypeParams(stmt.TypeParams, used)
}

// staticCallName 提取调用表达式的静态函数名（不含接收者求值）。
func staticCallName(e *parser.CallExpr) string {
	if e == nil {
		return ""
	}
	if id, ok := e.Func.(*parser.Identifier); ok {
		name := id.Value
		if base, _, isGeneric := splitGenericTypeName(name); isGeneric {
			name = base
		}
		return name
	}
	if infix, ok := e.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if parts, ok := dottedParts(infix); ok {
			return strings.Join(parts, ".")
		}
	}
	return ""
}

// genericTemplateHasParam 判断类型参数名是否属于泛型结构体模板。
func genericTemplateHasParam(tmpl *GenericStructTemplate, name string) bool {
	if tmpl == nil {
		return false
	}
	for _, p := range tmpl.TypeParams {
		if p == name {
			return true
		}
	}
	return false
}

// reportUnusedTypeParams 报告声明后从未使用的类型参数（诊断统一）。
func (a *Analyzer) reportUnusedTypeParams(params []*parser.TypeParam, used map[string]bool) {
	for _, tp := range params {
		if tp.Name != nil && !used[tp.Name.Value] {
			a.diags.Error(tp.Name.GetPos(), "类型参数 '%s' 未被使用", tp.Name.Value)
		}
	}
}

// genericDefForCall 查找调用的泛型函数声明（支持包限定名与短名）。
func genericDefForCall(st *SymbolTable, expr *parser.CallExpr) *parser.FnStmt {
	name := ""
	explicitArgs := expr.TypeArgs
	if id, ok := expr.Func.(*parser.Identifier); ok {
		name = id.Value
	} else if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if parts, ok := dottedParts(infix); ok {
			name = strings.Join(parts, ".")
		}
	}
	if name == "" {
		return nil
	}
	if base, args, ok := splitGenericTypeName(name); ok {
		name = base
		if len(explicitArgs) == 0 {
			explicitArgs = args
		}
	}
	if st == nil {
		return nil
	}
	if def := st.GenericFunc(name); def != nil {
		return def
	}
	// 包内短名调用：按后缀匹配（与 checkCallTargetDefined 的宽松规则一致）
	if idx := strings.LastIndex(name, "."); idx < 0 {
		for key, def := range st.genericFuncs {
			if strings.HasSuffix(key, "."+name) && def != nil {
				return def
			}
		}
	}
	return nil
}

// inferGenericCallReturnType 推断泛型函数调用的返回类型（规范 §4）。
func inferGenericCallReturnType(def *parser.FnStmt, expr *parser.CallExpr, st *SymbolTable) *core.Type {
	if def == nil || len(def.ReturnTypes) == 0 {
		return nil
	}
	bindings := inferGenericBindings(def, expr, st)
	retName := def.ReturnTypes[0].Value
	substituted := substituteTypeNameWithBindings(retName, bindings)
	if substituted == retName {
		return ResolveTypeName(retName, st)
	}
	return ResolveTypeName(substituted, st)
}

// inferGenericBindings 由显式类型实参或调用实参推断类型参数绑定。
func inferGenericBindings(def *parser.FnStmt, expr *parser.CallExpr, st *SymbolTable) map[string]string {
	bindings := make(map[string]string, len(def.TypeParams))
	typeParams := make(map[string]bool, len(def.TypeParams))
	for _, tp := range def.TypeParams {
		if tp.Name != nil {
			typeParams[tp.Name.Value] = true
		}
	}
	if len(expr.TypeArgs) > 0 {
		for i, tp := range def.TypeParams {
			if i < len(expr.TypeArgs) && tp.Name != nil {
				bindings[tp.Name.Value] = expr.TypeArgs[i]
			}
		}
		return bindings
	}
	for i, p := range def.Params {
		if i >= len(expr.Args) || p.Type == nil {
			continue
		}
		at := InferExprType(expr.Args[i], st)
		if at == nil {
			continue
		}
		bindGenericPattern(p.Type.Value, coreTypeCanonicalName(at), typeParams, bindings)
	}
	return bindings
}

// bindGenericPattern 用实参类型名匹配形参类型模式（T / []T / Base<A,B>）。
func bindGenericPattern(pattern, argName string, typeParams map[string]bool, bindings map[string]string) {
	pattern = strings.TrimSpace(pattern)
	argName = strings.TrimSpace(argName)
	if argName == "" || argName == "void" {
		return
	}
	if typeParams[pattern] {
		if _, exists := bindings[pattern]; !exists {
			bindings[pattern] = argName
		}
		return
	}
	if pn, pe, pok := core.ParseFixedArrayType(pattern); pok {
		if an, ae, aok := core.ParseFixedArrayType(argName); aok && pn == an {
			bindGenericPattern(pe, ae, typeParams, bindings)
		}
		return
	}
	if strings.HasPrefix(pattern, "[]") {
		if strings.HasPrefix(argName, "[]") {
			bindGenericPattern(pattern[2:], argName[2:], typeParams, bindings)
		}
		return
	}
	// 函数类型编码 fn_<参数个数>_<返回类型>：按返回类型绑定（fn(T) : U 的 U）
	if strings.HasPrefix(pattern, "fn_") && strings.HasPrefix(argName, "fn_") {
		pRest, aRest := pattern[len("fn_"):], argName[len("fn_"):]
		// 参数类型段（`__p<types>`）不属于返回类型，先截掉。
		if bi := strings.Index(pRest, "__p"); bi >= 0 {
			pRest = pRest[:bi]
		}
		if bi := strings.Index(aRest, "__p"); bi >= 0 {
			aRest = aRest[:bi]
		}
		pUS, aUS := strings.IndexByte(pRest, '_'), strings.IndexByte(aRest, '_')
		if pUS > 0 && aUS > 0 && pRest[:pUS] == aRest[:aUS] {
			bindGenericPattern(pRest[pUS+1:], aRest[aUS+1:], typeParams, bindings)
		}
		return
	}
	if strings.HasPrefix(pattern, "map[") && strings.HasPrefix(argName, "map[") {
		pIdx := strings.IndexByte(pattern, ']')
		aIdx := strings.IndexByte(argName, ']')
		if pIdx > 4 && aIdx > 4 {
			bindGenericPattern(pattern[4:pIdx], argName[4:aIdx], typeParams, bindings)
			bindGenericPattern(pattern[pIdx+1:], argName[aIdx+1:], typeParams, bindings)
		}
		return
	}
	if pbase, pargs, ok := splitGenericTypeName(pattern); ok {
		abase, aargs, ok2 := splitGenericTypeName(argName)
		if !ok2 || len(pargs) != len(aargs) {
			return
		}
		if pbase != abase {
			// 包内定义的泛型函数形参写短名（View<M>），实参类型规范名带包前缀
			// （soar.View<Msg>）→ 按末尾段比较（否则跨包泛型调用绑不上 M）。
			pb, ab := pbase, abase
			if i := strings.LastIndex(pb, "."); i >= 0 {
				pb = pb[i+1:]
			}
			if i := strings.LastIndex(ab, "."); i >= 0 {
				ab = ab[i+1:]
			}
			if pb != ab {
				return
			}
		}
		for i := range pargs {
			bindGenericPattern(pargs[i], aargs[i], typeParams, bindings)
		}
	}
}

// substituteTypeNameWithBindings 替换类型名中的类型参数（源码名）。
func substituteTypeNameWithBindings(typeName string, bindings map[string]string) string {
	if concrete, ok := bindings[typeName]; ok {
		return concrete
	}
	if n, elem, ok := core.ParseFixedArrayType(typeName); ok {
		return "[" + strconv.Itoa(n) + "]" + substituteTypeNameWithBindings(elem, bindings)
	}
	if strings.HasPrefix(typeName, "[]") {
		return "[]" + substituteTypeNameWithBindings(typeName[2:], bindings)
	}
	if strings.HasPrefix(typeName, "fn_") {
		rest := typeName[len("fn_"):]
		// 参数类型段（`__p<types>`）单独替换后再拼回。
		pSuffix := ""
		if bi := strings.Index(rest, "__p"); bi >= 0 {
			parts := strings.Split(rest[bi+3:], "_")
			for i := range parts {
				parts[i] = substituteTypeNameWithBindings(parts[i], bindings)
			}
			pSuffix = "__p" + strings.Join(parts, "_")
			rest = rest[:bi]
		}
		if us := strings.IndexByte(rest, '_'); us > 0 {
			return typeName[:len("fn_")+us+1] + substituteTypeNameWithBindings(rest[us+1:], bindings) + pSuffix
		}
		return typeName + pSuffix
	}
	if strings.HasPrefix(typeName, "map[") {
		if idx := strings.IndexByte(typeName, ']'); idx > 4 {
			return "map[" + substituteTypeNameWithBindings(typeName[4:idx], bindings) + "]" +
				substituteTypeNameWithBindings(typeName[idx+1:], bindings)
		}
	}
	if base, args, ok := splitGenericTypeName(typeName); ok {
		for i, a := range args {
			args[i] = substituteTypeNameWithBindings(a, bindings)
		}
		return base + "<" + strings.Join(args, ",") + ">"
	}
	return typeName
}

// markTypeParamsUsed 标记类型名（含 []T、map[K]V、Base<T>）中出现的类型参数。
func markTypeParamsUsed(typeName string, used map[string]bool) {
	name := strings.TrimSpace(typeName)
	if name == "" {
		return
	}
	if _, elem, ok := core.ParseFixedArrayType(name); ok {
		markTypeParamsUsed(elem, used)
		return
	}
	if strings.HasPrefix(name, "[]") {
		markTypeParamsUsed(name[2:], used)
		return
	}
	if strings.HasPrefix(name, "map[") {
		if idx := strings.IndexByte(name, ']'); idx > 4 {
			markTypeParamsUsed(name[4:idx], used)
			markTypeParamsUsed(name[idx+1:], used)
		}
		return
	}
	if base, args, ok := splitGenericTypeName(name); ok {
		_ = base
		for _, arg := range args {
			markTypeParamsUsed(arg, used)
		}
		return
	}
	used[name] = true
}

// instantiateGenericEnum 实例化泛型枚举模板（D380），返回具体枚举类型符号。
// 同一 canonical 名只实例化一次。
func (a *Analyzer) instantiateGenericEnum(tmpl *GenericEnumTemplate, args []string) *Symbol {
	if tmpl == nil || len(args) != len(tmpl.TypeParams) {
		return nil
	}
	// 实参仍是模板自身类型参数（声明期形状校验，如 `impl<T> Maybe<T>` 的
	// self 类型 `Maybe<T>`）：不实例化伪实例，但返回一个「符号化枚举类型」
	// （Variants 按模板构建、字段类型保留 T），供模板期 match/构造的形状
	// 检查使用（否则 `match self {...}` 报「不是枚举类型」，D380）。
	for _, arg := range args {
		for _, tp := range tmpl.TypeParams {
			if arg != tp {
				continue
			}
			if c, bound := a.st.ResolveTypeParam(arg); !bound || c == arg {
				return a.symbolicGenericEnum(tmpl, args)
			}
		}
	}
	savedActive := a.st.ActivePackage()
	if tmpl.Pkg != "" {
		a.st.SetActivePackage(tmpl.Pkg)
	}
	defer a.st.SetActivePackage(savedActive)
	canonArgs := make([]string, len(args))
	for i, arg := range args {
		canonArgs[i] = a.canonicalGenericArg(arg)
	}
	canonical := tmpl.Name + "<" + strings.Join(canonArgs, ",") + ">"

	if sym := a.st.Resolve(canonical); sym != nil && sym.Type != nil &&
		sym.Type.Kind == core.TypeEnum && len(sym.Type.Variants) > 0 {
		return sym
	}
	if tmpl.Instances == nil {
		tmpl.Instances = map[string]*Symbol{}
	}
	if sym, ok := tmpl.Instances[canonical]; ok {
		return sym
	}

	// 先注册空壳（变体字段可自引用树形 enum Tree<T> { Node(l Tree<T>, ...) }）
	enumType := core.NewEnumType(canonical, nil)
	sym := &Symbol{
		Name: canonical, Kind: SymEnum, Type: enumType,
		ExportLevel: getExportLevel(tmpl.Name), Pkg: tmpl.Pkg, File: tmpl.File, Pos: tmpl.Pos,
	}
	tmpl.Instances[canonical] = sym
	if existing := a.st.Resolve(canonical); existing != nil &&
		existing.Type != nil && existing.Type.Kind == core.TypeEnum && len(existing.Type.Variants) > 0 {
		return existing
	}
	a.st.DefineGlobal(canonical, sym)

	// 绑定类型参数 → 解析变体字段类型
	bindings := make(map[string]string, len(tmpl.TypeParams))
	for i, tp := range tmpl.TypeParams {
		bindings[tp] = canonArgs[i]
	}
	a.st.BindTypeParams(bindings)
	defer a.st.UnbindTypeParams()

	var variants []core.EnumVariant
	for i, d := range tmpl.Decl.Decls {
		if d == nil {
			continue
		}
		ev := core.EnumVariant{Name: d.Name.Value, Index: i}
		for fi, f := range d.Fields {
			var ft *core.Type
			if f.Type != nil {
				ft = ResolveTypeName(f.Type.Value, a.st)
			}
			if ft == nil {
				ft = core.I64Type
			}
			ev.Fields = append(ev.Fields, core.StructField{
				Name: f.Name.Value, Type: ft, Index: fi,
				ExportLevel: getExportLevel(f.Name.Value),
			})
		}
		variants = append(variants, ev)
	}
	enumType.Variants = variants

	// 泛型 impl 块的方法（D380）：为具体枚举实例注册方法签名符号，
	// 使 `m.isSome()` 等调用能解析到具体实例（与泛型结构体 impl 同机制）。
	// 键用 tmpl.Name（主包=短名、跨包=规范包名.短名），与 collectStmt 登记一致。
	for _, impl := range a.genericImplBlocks[tmpl.Name] {
		if impl.Interface != nil {
			a.verifyGenericInterfaceImpl(impl, canonical, bindings)
		}
		for _, method := range impl.Methods {
			a.registerGenericMethodSymbol(impl, method, canonical, bindings)
		}
	}
	return sym
}

// symbolicGenericEnum 为「实参仍为类型参数」的泛型枚举构建一个**符号化**
// 枚举类型：Variants 按模板构建、字段类型保留原样（含 T）。仅供模板期
// （声明形状检查）使用，不缓存到 Instances、不作为具体类型参与代码生成。
func (a *Analyzer) symbolicGenericEnum(tmpl *GenericEnumTemplate, args []string) *Symbol {
	name := tmpl.Name + "<" + strings.Join(args, ",") + ">"
	enumType := core.NewEnumType(name, nil)
	var variants []core.EnumVariant
	for i, d := range tmpl.Decl.Decls {
		if d == nil {
			continue
		}
		ev := core.EnumVariant{Name: d.Name.Value, Index: i}
		for fi, f := range d.Fields {
			ft := core.I64Type
			if f.Type != nil {
				// 保留源码类型名解析（T 在模板期解析为占位/自身，够 shape 检查）
				if t := ResolveTypeName(f.Type.Value, a.st); t != nil {
					ft = t
				}
			}
			ev.Fields = append(ev.Fields, core.StructField{Name: f.Name.Value, Type: ft, Index: fi})
		}
		variants = append(variants, ev)
	}
	enumType.Variants = variants
	return &Symbol{Name: name, Kind: SymEnum, Type: enumType, Pkg: tmpl.Pkg, File: tmpl.File, Pos: tmpl.Pos}
}

// validateGenericEnumTypeName 校验 `Base<args>` 泛型枚举类型名并实例化（D380）。
// args 里可以是具体类型或当前绑定内的类型参数（后者返回符号化枚举类型）。
func (a *Analyzer) validateGenericEnumTypeName(name string, pos core.SourcePos) *core.Type {
	base, args, ok := splitGenericTypeName(name)
	if !ok {
		return nil
	}
	if concrete, found := a.st.ResolveTypeParam(name); found {
		return ResolveTypeName(concrete, a.st)
	}
	sym := a.st.Resolve(base)
	if sym == nil || sym.GenericEnum == nil {
		return nil
	}
	tmpl := sym.GenericEnum
	if len(args) != len(tmpl.TypeParams) {
		a.diags.Error(pos,
			"泛型枚举 '%s' 的类型参数数量不匹配: 期望 %d 个，得到 %d 个",
			tmpl.Name, len(tmpl.TypeParams), len(args))
		return nil
	}
	for _, arg := range args {
		if repl, ok := core.LegacyTypeAlias(strings.TrimSpace(arg)); ok {
			a.diags.Error(pos, "类型 '%s' 已移除（D358）：请改用 '%s'", strings.TrimSpace(arg), repl)
			return nil
		}
	}
	inst := a.instantiateGenericEnum(tmpl, args)
	if inst == nil {
		return nil
	}
	return inst.Type
}
