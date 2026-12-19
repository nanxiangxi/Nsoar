package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strconv"
	"strings"
)

// ============================================================================
// 类型解析 — 字符串 → Type 对象
// Semantic 是唯一的"类型翻译官"
// ============================================================================

// ResolveTypeName 将类型名字符串解析为 Type
// 内置类型直接返回预定义单例，结构体类型从符号表查找
// typeNameUsesVoid 判断源码类型写法是否出现 void（直接、数组元素、Map 键/值、
// 泛型实参）。void 只允许作为编译器内部类型，源码禁止使用。
func typeNameUsesVoid(name string) bool {
	name = strings.TrimSpace(name)
	if name == "void" {
		return true
	}
	if _, elem, ok := core.ParseFixedArrayType(name); ok {
		return typeNameUsesVoid(elem)
	}
	if strings.HasPrefix(name, "[]") {
		return typeNameUsesVoid(name[2:])
	}
	if strings.HasPrefix(name, "map[") {
		inner := name[4:]
		if closeIdx := strings.Index(inner, "]"); closeIdx >= 0 {
			return typeNameUsesVoid(inner[:closeIdx]) || typeNameUsesVoid(inner[closeIdx+1:])
		}
	}
	// 裸指针 ptr<T>：元素类型同样不得为 void
	if strings.HasPrefix(name, "ptr<") && strings.HasSuffix(name, ">") {
		return typeNameUsesVoid(name[len("ptr<") : len(name)-1])
	}
	if open := strings.Index(name, "<"); open >= 0 && strings.HasSuffix(name, ">") {
		args := name[open+1 : len(name)-1]
		for _, arg := range strings.Split(args, ",") {
			if typeNameUsesVoid(arg) {
				return true
			}
		}
	}
	return false
}

func ResolveTypeName(name string, st *SymbolTable) *core.Type {
	// 泛型特化上下文中的类型参数（T → 具体类型名，规范 generics.md §3）
	if concrete, ok := st.ResolveTypeParam(name); ok && concrete != name {
		return ResolveTypeName(concrete, st)
	}

	// 先查内置类型
	if t := core.ResolveTypeName(name); t != nil {
		return t
	}

	// 泛型结构体实例化：Base<args>（规范 §3.2/§3.4）
	if st.onGenericInstantiate != nil {
		if base, args, ok := splitGenericTypeName(name); ok {
			if sym := st.Resolve(base); sym != nil && sym.GenericStruct != nil {
				if len(args) != len(sym.GenericStruct.TypeParams) {
					return nil // 数量错误由 validateGenericTypeName 报告
				}
				if inst := st.onGenericInstantiate(sym.GenericStruct, args); inst != nil {
					return inst.Type
				}
				return nil
			}
		}
	}

	// 泛型枚举实例化：Base<args> 且 Base 是泛型枚举模板（D380）
	if st.onGenericEnumInstantiate != nil {
		if base, args, ok := splitGenericTypeName(name); ok {
			if sym := st.Resolve(base); sym != nil && sym.GenericEnum != nil {
				if len(args) == len(sym.GenericEnum.TypeParams) {
					if inst := st.onGenericEnumInstantiate(sym.GenericEnum, args); inst != nil {
						return inst.Type
					}
				}
				return nil
			}
		}
	}

	// 定长数组类型: [N]<elemType>
	if n, elemName, ok := core.ParseFixedArrayType(name); ok {
		elemType := ResolveTypeName(elemName, st)
		if elemType == nil {
			elemType = core.I64Type
		}
		return core.NewFixedArrayType(n, elemType)
	}

	// 处理数组类型: []<elemType>
	if len(name) > 2 && name[:2] == "[]" {
		elemTypeName := name[2:]
		elemType := ResolveTypeName(elemTypeName, st)
		if elemType == nil {
			elemType = core.I64Type
		}
		return core.NewArrayType(elemType)
	}

	// 处理 Map 类型: map[<key>]<value>（parser 产出的完整名，如 map[string]int）
	if len(name) > 5 && strings.HasPrefix(name, "map[") {
		inner := name[4:]
		closeIdx := strings.Index(inner, "]")
		if closeIdx > 0 {
			keyType := ResolveTypeName(inner[:closeIdx], st)
			if keyType == nil {
				// 键类型无法解析时的兜底（D350 后键可以是任意合法键类型，
				// 不再假定字符串）。真正的「键类型非法」由 isMapKeyType 报错。
				keyType = core.I64Type
			}
			valType := ResolveTypeName(inner[closeIdx+1:], st)
			if valType == nil {
				valType = core.I64Type
			}
			return core.NewMapType(keyType, valType)
		}
	}

	// 裸指针类型：ptr / ptr<T>（文档 01_语法/19_unsafe.md §2）。
	// 裸 `ptr` 不带元素类型（按字节），ptr<T> 携带解引用元素类型。
	if name == "ptr" {
		return core.PtrType
	}
	if strings.HasPrefix(name, "ptr<") && strings.HasSuffix(name, ">") {
		inner := strings.TrimSpace(name[len("ptr<") : len(name)-1])
		elem := ResolveTypeName(inner, st)
		if elem == nil {
			// 元素类型未定义：按字节指针容错，诊断由 resolveTypeNameAt 报出
			return core.PtrType
		}
		return core.NewPtrType(elem)
	}

	// 并发内建泛型：Task<T> / Chan<T> / Shared<T> / Option<T>
	for _, kw := range []string{"Task", "Chan", "Shared", "Option"} {
		prefix := kw + "<"
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ">") {
			inner := name[len(prefix) : len(name)-1]
			elem := ResolveTypeName(inner, st)
			if elem == nil {
				elem = core.I64Type
			}
			switch kw {
			case "Task":
				return core.NewTaskType(elem)
			case "Chan":
				return core.NewChanType(elem)
			case "Option":
				return core.NewOptionType(elem)
			default:
				return core.NewSharedType(elem)
			}
		}
	}

	// 处理函数类型: fn_<paramCount>_<retType>[__p<paramType>_<paramType>...]
	// 例: fn_2_int → fn(int,int):int, fn_1_void → fn(int):void,
	//     fn_1_void__pptr → fn(ptr):void（`__p` 段是参数类型）
	if len(name) > 3 && name[:3] == "fn_" {
		rest := name[3:]
		// 多返回段 `__m<K>_<t1>_<t2>...`（函数值类型）：先取出，
		// 剩下的仍是 `fn_<N>_void` 骨架，后续解析不变。
		var multiRetTypes []*core.Type
		if mi := strings.Index(rest, "__m"); mi >= 0 {
			mrest := rest[mi+3:]
			rest = rest[:mi]
			if ci := strings.Index(mrest, "_"); ci > 0 {
				if n, err := strconv.Atoi(mrest[:ci]); err == nil && n >= 2 {
					mrest = mrest[ci+1:]
					for _, mt := range strings.Split(mrest, "_") {
						// 用语义层的 ResolveTypeName（认类型参数绑定），
						// 不能用 core.ResolveTypeName（见下方 `__p` 段同一说明）。
						if t := ResolveTypeName(mt, st); t != nil {
							multiRetTypes = append(multiRetTypes, t)
						}
					}
				}
			}
		}
		// 参数类型段（可选）：`__p` 之后下划线分隔
		var paramTypeNames []string
		if bi := strings.Index(rest, "__p"); bi >= 0 {
			for _, pt := range strings.Split(rest[bi+3:], "_") {
				if pt != "" {
					paramTypeNames = append(paramTypeNames, pt)
				}
			}
			rest = rest[:bi]
		}
		// 解析参数数量
		paramCount := 1
		underscoreIdx := -1
		for i := 0; i < len(rest); i++ {
			if rest[i] == '_' {
				underscoreIdx = i
				break
			}
		}
		retTypeName := rest
		if underscoreIdx > 0 {
			countStr := rest[:underscoreIdx]
			n := 0
			valid := len(countStr) > 0
			for _, c := range countStr {
				if c < '0' || c > '9' {
					valid = false
					break
				}
				n = n*10 + int(c-'0')
			}
			// 参数个数可以为 0（fn_0_int = fn() : int）；只有非数字前缀
			// （旧的 fn_<retType> 兼容格式）才保留默认值 1。
			if valid {
				paramCount = n
				retTypeName = rest[underscoreIdx+1:]
			}
		}
		retType := core.I64Type
		if retTypeName == "void" {
			// `fn(int)` 没有返回类型标注 → 返回 void。
			// 此前这里把 retType 初始成 I64 且只在非 void 时覆盖，导致
			// 无返回类型的函数值类型被当成 `fn(int64): int64`，与真正
			// `fn(int): void` 的函数值不兼容（结构体字段/Map 值放不进去）。
			retType = core.VoidType
		} else if rt := ResolveTypeName(retTypeName, st); rt != nil {
			retType = rt
		}
		// 创建函数类型：有 `__p` 段就按声明解析每个参数类型，
		// 否则退回「数量对、类型全 i64」的旧行为（无类型信息的调用点）。
		//
		// **必须**用语义层的 ResolveTypeName 而不是 core.ResolveTypeName：
		// 泛型声明 `fn(T, T) : bool` 的类型串里 `T` 是**类型参数**，只有语义
		// 层知道它当前绑定到哪个具体类型（st.ResolveTypeParam）。用 core 版
		// 解析 T 会返回 nil，随后被下面 `paramTypes[i] = core.I64Type` 的兜底
		// 静默当成 i64 —— 泛型体里把 `less fn(T, T) : bool` 往同包/别处的
		// 泛型 `hlp<T2>(..., less fn(T2,T2):bool)` 转发时，T2 从 less 推成
		// i64，与从 `arr[0]` 推成的 `Score` 冲突 →
		// 「类型参数 'T' 的推断冲突: 先前推断为 'Score'，此处为 'i64'」
		// （实测 sort 标准库 sortBy/heapSortBy/siftDownBy 整条链）。
		paramTypes := make([]*core.Type, paramCount)
		for i := range paramTypes {
			if i < len(paramTypeNames) {
				if pt := ResolveTypeName(paramTypeNames[i], st); pt != nil {
					paramTypes[i] = pt
					continue
				}
			}
			paramTypes[i] = core.I64Type
		}
		funcType := core.NewFuncType(paramTypes, retType)
		if len(multiRetTypes) > 0 {
			funcType.MultiReturns = multiRetTypes
			funcType.ReturnType = core.VoidType
		}
		return funcType
	}

	// 再查符号表中的结构体或枚举类型
	if sym := st.Resolve(name); sym != nil && (sym.Kind == SymStruct || sym.Kind == SymEnum) {
		return sym.Type
	}

	return nil
}

// InferExprType 从表达式推断类型
// 在语义分析阶段使用，结合符号表信息
func InferExprType(expr parser.Expr, st *SymbolTable) *core.Type {
	switch e := expr.(type) {
	case *parser.IntLit:
		// 超出 int64 的整数字面量（BigValue）是 128 位常量（D377/D378）：
		// 按 i128 推断，否则传 i128 形参/枚举载荷/数组元素时被当 i64 截断。
		if e.BigValue != "" {
			return core.I128Type
		}
		return core.I64Type
	case *parser.FloatLit:
		return core.F64Type
	case *parser.StringLit:
		return core.StringType
	case *parser.BoolLit:
		return core.BoolType
	case *parser.NilLit:
		return core.PtrType
	case *parser.Identifier:
		if sym := st.Resolve(e.Value); sym != nil {
			return sym.Type
		}
		return nil
	case *parser.InfixExpr:
		return InferInfixType(e, st)
	case *parser.PrefixExpr:
		return InferExprType(e.Right, st)
	case *parser.CallExpr:
		return InferCallType(e, st)
	case *parser.IndexExpr:
		return InferIndexType(e, st)
	case *parser.SliceExpr:
		// 切片结果总是动态切片：定长数组 [N]T 切片后为 []T。
		if lt := InferExprType(e.Left, st); lt != nil && lt.Kind == core.TypeArray && lt.FixedLen > 0 {
			return core.NewArrayType(lt.ElemType)
		}
		return InferExprType(e.Left, st)
	case *parser.ClosureExpr:
		// 闭包字面量类型：fn(参数类型) : 返回类型
		var params []*core.Type
		for _, p := range e.Params {
			pt := core.I64Type
			if p.Type != nil {
				if rt := ResolveTypeName(p.Type.Value, st); rt != nil {
					pt = rt
				}
			}
			params = append(params, pt)
		}
		if len(e.ReturnTypes) > 1 {
			// 多返回值闭包：函数类型记录各返回值类型，ReturnType 为 void
			multi := make([]*core.Type, len(e.ReturnTypes))
			for i, name := range e.ReturnTypes {
				t := core.I64Type
				if rt := ResolveTypeName(name.Value, st); rt != nil {
					t = rt
				}
				multi[i] = t
			}
			ft := core.NewFuncType(params, core.VoidType)
			ft.MultiReturns = multi
			return ft
		}
		ret := core.VoidType
		if len(e.ReturnTypes) > 0 {
			if rt := ResolveTypeName(e.ReturnTypes[0].Value, st); rt != nil {
				ret = rt
			}
		}
		return core.NewFuncType(params, ret)
	case *parser.CastExpr:
		// 类型转换: float(x) → float；无法解析时退化为 int
		if t := ResolveTypeName(e.Target.Value, st); t != nil {
			return t
		}
		return core.I64Type
	case *parser.ArrayLit:
		if len(e.Elems) > 0 {
			elemType := InferExprType(e.Elems[0], st)
			// 数组字面量元素是泛型枚举构造（D381）：`[Box.Wrap(1), Box.Empty]`
			// 的 `Box.Wrap(1)` 脱离 hint 无类型 → 需从变体载荷反解实例类型。
			if elemType == nil || elemType.Kind == core.TypeVoid {
				if ct, ok := enumCtorInstanceType(st, e.Elems[0]); ok {
					if t := ResolveTypeName(ct, st); t != nil {
						elemType = t
					}
				}
			}
			return core.NewArrayType(elemType)
		}
		// 空数组的类型提示: []int{} / []string{}
		if e.TypeHint != nil {
			if elem := ResolveTypeName(e.TypeHint.Value, st); elem != nil {
				return core.NewArrayType(elem)
			}
		}
		return core.NewArrayType(core.I64Type)
	case *parser.MapLit:
		if len(e.Keys) > 0 {
			keyType := InferExprType(e.Keys[0], st)
			valType := InferExprType(e.Vals[0], st)
			// Map 字面量值是泛型枚举构造（D381）：`{"a": Box.Wrap(1)}`
			if valType == nil || valType.Kind == core.TypeVoid {
				if ct, ok := enumCtorInstanceType(st, e.Vals[0]); ok {
					if t := ResolveTypeName(ct, st); t != nil {
						valType = t
					}
				}
			}
			return core.NewMapType(keyType, valType)
		}
		return core.NewMapType(core.StringType, core.I64Type)
	case *parser.StructLit:
		// 旁路记录的单态化实例名优先（AST 保持源码原样，避免跨实例污染）
		litName := ""
		if n, ok := st.StructLitType(e); ok {
			litName = n
		} else if e.Name != nil {
			litName = e.Name.Value
		}
		if litName != "" {
			if sym := st.Resolve(litName); sym != nil && sym.Kind == SymStruct {
				return sym.Type
			}
		}
		return nil
	case *parser.SpawnExpr:
		if call, ok := e.Call.(*parser.CallExpr); ok {
			// 多返回值 spawn：Task<T> 的 T 是语义层合成的隐藏结果结构体，
			// wait() 侧按字段解包（见 analyzer_control.go analyzeSpawnExpr）。
			if st1 := st.spawnResultStructs[e.ID]; st1 != nil {
				return core.NewTaskType(st1)
			}
			ret := InferCallType(call, st)
			if ret == nil {
				ret = core.I64Type
			}
			return core.NewTaskType(ret)
		}
		return core.NewTaskType(core.I64Type)
	case *parser.SuspendExpr:
		return InferExprType(e.Value, st)
	case *parser.ErrorHandlerExpr:
		// !> 的结果类型是被调用函数的成功值类型（纯失败函数为 void）
		return InferExprType(e.Expr, st)
	case *parser.ScopeExpr:
		// try_scope 是表达式：块值由 `y>` 或最后一条表达式语句产出
		// （并发规范 §2.6）；错误沿函数 !E 传播，不占用块值类型。
		// 普通 scope 只作语句，无值。
		if e.IsTry {
			if e.ValueType != "" {
				if t := ResolveTypeName(e.ValueType, st); t != nil {
					return t
				}
			}
			return core.VoidType
		}
		return core.VoidType
	case *parser.YieldExpr:
		return InferExprType(e.Value, st)
	case *parser.AssignExpr:
		return InferExprType(e.Right, st)
	case *parser.IfStmt:
		// if 表达式类型：取 then 分支的类型（假设两个分支类型一致）
		return inferIfExprType(e, st)
	case *parser.SwitchStmt:
		return inferSwitchExprType(e, st)
	case *parser.MatchStmt:
		return inferMatchExprType(e, st)
	default:
		return nil
	}
}

// inferMatchExprType 推断 match 表达式的类型：取第一个分支（含通配）
// 中顶层 y> 的值类型（分支类型一致性由规范约束）。
func inferMatchExprType(stmt *parser.MatchStmt, st *SymbolTable) *core.Type {
	// 语义分析已回填分支产出类型时优先用它（D333）。
	// 分支体里的绑定变量（`Shape.Circle(r) => ...` 的 r）只存在于分支
	// 作用域内，离开分支就查不到——重新推断 `f + ":"` 这类表达式会拿到
	// 未知标识符 → 退回 I64Type，把字符串误判成整数。
	if stmt.ValueType != nil && stmt.ValueType.Kind != core.TypeVoid {
		return stmt.ValueType
	}
	for _, c := range stmt.Cases {
		if t := inferBlockYieldType(c.Body, st); t != nil {
			return t
		}
	}
	if t := inferBlockYieldType(stmt.Wildcard, st); t != nil {
		return t
	}
	return core.I64Type
}

// inferSwitchExprType 推断 switch 表达式的类型：
// 取第一个 case/default 中顶层 y> 的值类型（分支类型一致性由规范约束）。
func inferSwitchExprType(stmt *parser.SwitchStmt, st *SymbolTable) *core.Type {
	for _, c := range stmt.Cases {
		if t := inferBlockYieldType(c.Body, st); t != nil {
			return t
		}
	}
	if t := inferBlockYieldType(stmt.Default, st); t != nil {
		return t
	}
	return core.I64Type
}

func inferBlockYieldType(block *parser.BlockStmt, st *SymbolTable) *core.Type {
	if block == nil {
		return nil
	}
	for _, s := range block.Stmts {
		es, ok := s.(*parser.ExprStmt)
		if !ok {
			continue
		}
		if y, ok := es.Expr.(*parser.YieldExpr); ok {
			return InferExprType(y.Value, st)
		}
	}
	return nil
}

// inferBlockValueType 块值类型：优先取 `y>`，其次取最后一条表达式语句
// （并发规范 §2.6「块值通过最后表达式 / y> 产出」）。
func inferBlockValueType(block *parser.BlockStmt, st *SymbolTable) *core.Type {
	if block == nil {
		return nil
	}
	if t := inferBlockYieldType(block, st); t != nil {
		return t
	}
	if n := len(block.Stmts); n > 0 {
		if es, ok := block.Stmts[n-1].(*parser.ExprStmt); ok {
			if _, isYield := es.Expr.(*parser.YieldExpr); !isYield {
				if t := InferExprType(es.Expr, st); t != nil && t.Kind != core.TypeVoid {
					return t
				}
			}
		}
	}
	return nil
}

// inferIfExprType 推断 if 表达式的类型：语义分析已回填分支统一类型时优先用它
//（D333 同款回填，match 也是这么做的）——分支内声明的局部变量离开分支
// 作用域就查不到，重新推断会退回 nil。否则取第一个分支中顶层 y> 的值类型，
// else-if / else 链递归查找（语义层随后校验所有分支类型一致）。
func inferIfExprType(stmt *parser.IfStmt, st *SymbolTable) *core.Type {
	if stmt.ValueType != nil && stmt.ValueType.Kind != core.TypeVoid {
		return stmt.ValueType
	}
	if ys := directBlockYields(stmt.Consequence); len(ys) > 0 {
		return InferExprType(ys[0].Value, st)
	}
	switch alt := stmt.Alternative.(type) {
	case *parser.IfStmt:
		return inferIfExprType(alt, st)
	case *parser.BlockStmt:
		if ys := directBlockYields(alt); len(ys) > 0 {
			return InferExprType(ys[0].Value, st)
		}
	}
	return nil
}

// InferInfixType 推断中缀表达式的类型
// fieldTypeOf 返回结构体（或指针指向的结构体）中某字段的类型。
// 找不到字段返回 nil。与字段访问的分析逻辑保持一致的查找规则：
// 按名字精确匹配，不做大小写/别名匹配。
func fieldTypeOf(t *core.Type, name string) *core.Type {
	if t == nil {
		return nil
	}
	if t.Kind == core.TypePtr && t.ElemType != nil {
		t = t.ElemType
	}
	if t.Kind != core.TypeStruct {
		return nil
	}
	for i := range t.Fields {
		if t.Fields[i].Name == name {
			return t.Fields[i].Type
		}
	}
	return nil
}

// InferInfixType 推导中缀表达式的类型。
func InferInfixType(expr *parser.InfixExpr, st *SymbolTable) *core.Type {
	// 内建 Option 构造器的值形态（D303）：Option.None 的类型是占位
	// Option<Never>，由上下文（标注 / 返回类型 / 形参类型）在 nir/gen 侧定型。
	if ctor, ok := optionCtorOf(expr); ok && ctor == "None" {
		return optionNoneType()
	}
	// 包限定全局值 pkg.Name / 包限定类型 pkg.Type
	if expr.Operator == "." {
		if lid, ok := expr.Left.(*parser.Identifier); ok {
			if sym := st.Resolve(lid.Value); sym != nil && sym.Kind == SymPackage {
				if rid, ok := expr.Right.(*parser.Identifier); ok {
					if vsym := st.Resolve(lid.Value + "." + rid.Value); vsym != nil &&
						(vsym.Global != nil || vsym.Kind == SymStruct || vsym.Kind == SymEnum ||
							vsym.Kind == SymFunction) {
						// SymFunc：包限定函数作为一等值（`val f := pkg.Fn`）。
						// 漏掉会让 f 的类型退化为 nil → 不登记函数值释放 →
						// 每个限定函数值泄漏一个闭包对象（function/46 实测）。
						return vsym.Type
					}
				}
			}
		}
		// 实例字段访问 a.b（含 self.field）：取左侧表达式的类型再查字段。
		//
		// 之前这里缺失，导致跨包调用 `fmt.ToString(self.n)` 时推断不出实参类型
		// → 泛型参数无法推断 → 编译失败。同包之所以"看起来正常"，是因为
		// 那条路径走的是普通调用检查而非泛型推断，掩盖了缺口。
		if rid, ok := expr.Right.(*parser.Identifier); ok {
			if lt := InferExprType(expr.Left, st); lt != nil {
				if ft := fieldTypeOf(lt, rid.Value); ft != nil {
					return ft
				}
			}
		}
	}

	leftType := InferExprType(expr.Left, st)
	rightType := InferExprType(expr.Right, st)

	switch expr.Operator {
	case "+", "-", "*", "/", "%":
		// 数值运算：任一侧为浮点时提升为 f64；整数按公共类型
		if leftType != nil && rightType != nil && leftType.IsNumeric() && rightType.IsNumeric() {
			if leftType.IsFloat() || rightType.IsFloat() {
				return core.F64Type
			}
			return commonIntegerType(leftType, rightType, expr.Left, expr.Right)
		}
		if leftType != nil && leftType.IsNumeric() {
			return leftType
		}
		// 字符串拼接
		if leftType != nil && leftType.Kind == core.TypeString {
			return core.StringType
		}
		return core.I64Type
	case "==", "!=", "<", ">", "<=", ">=":
		// 比较运算：返回 bool
		return core.BoolType
	case "&&", "||":
		return core.BoolType
	case "&", "|", "^", "&^":
		// 位运算：整数按公共类型
		if leftType != nil && rightType != nil &&
			leftType.IsInteger() && rightType.IsInteger() {
			return commonIntegerType(leftType, rightType, expr.Left, expr.Right)
		}
		if leftType != nil && leftType.IsInteger() {
			return leftType
		}
		return core.I64Type
	case "<<", ">>":
		// 移位：结果类型为左操作数类型（字面量为 int64）
		if leftType != nil && leftType.IsInteger() {
			return leftType
		}
		return core.I64Type
	case ".":
		// 成员访问：需要从结构体类型中查找字段
		return InferDotAccess(expr, st)
	default:
		return leftType
	}
}

// isIntegerLiteralExpr 判断表达式是否是无类型整数/字符字面量。
// 字面量的类型由上下文决定（类型系统 §5），参与公共类型计算时不参与拓宽。
func isIntegerLiteralExpr(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.IntLit:
		return true
	case *parser.PrefixExpr:
		if x.Operator == "-" || x.Operator == "+" {
			return isIntegerLiteralExpr(x.Right)
		}
	}
	return false
}

// integerLiteralValue 取整数字面量的常量值（含一元正负号）
func integerLiteralValue(e parser.Expr) (int64, bool) {
	switch x := e.(type) {
	case *parser.IntLit:
		return x.Value, true
	case *parser.PrefixExpr:
		if v, ok := integerLiteralValue(x.Right); ok {
			switch x.Operator {
			case "-":
				return -v, true
			case "+":
				return v, true
			}
		}
	}
	return 0, false
}

// integerTypeBits 返回整数类型的位宽（非整数返回 0）
func integerTypeBits(t *core.Type) int {
	if t == nil {
		return 0
	}
	switch t.Kind {
	case core.TypeI8, core.TypeU8:
		return 8
	case core.TypeI16, core.TypeU16:
		return 16
	case core.TypeI32, core.TypeU32:
		return 32
	case core.TypeI64, core.TypeU64:
		return 64
	case core.TypeI128, core.TypeU128:
		return 128
	}
	return 0
}

// commonIntegerType 计算二元整数运算的公共类型（类型系统 §2/§6）：
//   - 同一类型 → 该类型
//   - 一侧为字面量 → 采用另一侧类型（字面量随上下文适配）
//   - 否则沿拓宽路径取较宽类型
//
// 跨符号组合由语义检查拒绝（无符号 → 有符号不允许隐式转换）；
// 这里仅作为兜底返回左类型。
func commonIntegerType(left, right *core.Type, leftExpr, rightExpr parser.Expr) *core.Type {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	if left.Equals(right) {
		return left
	}
	if isIntegerLiteralExpr(leftExpr) {
		return right
	}
	if isIntegerLiteralExpr(rightExpr) {
		return left
	}
	if left.IsSigned() != right.IsSigned() {
		return left // 已由 checkInfixOperatorTypes 报错
	}
	if integerTypeBits(left) >= integerTypeBits(right) {
		return left
	}
	return right
}

// InferDotAccess 推断点访问表达式的类型
func InferDotAccess(expr *parser.InfixExpr, st *SymbolTable) *core.Type {
	leftType := InferExprType(expr.Left, st)

	// 如果左侧类型为 nil，尝试从符号表查找类型名（如枚举类型名 Color）
	if leftType == nil {
		if leftID, ok := expr.Left.(*parser.Identifier); ok {
			if sym := st.Resolve(leftID.Value); sym != nil && sym.Type != nil {
				leftType = sym.Type
			}
		}
	}

	if leftType == nil {
		return nil
	}

	// Shared<T> 只读字段访问：自动解引用到 T
	if leftType.Kind == core.TypeShared {
		elem := leftType.ElemType
		right, ok := expr.Right.(*parser.Identifier)
		if !ok || elem == nil {
			return nil
		}
		if elem.Kind == core.TypeStruct {
			for _, field := range elem.Fields {
				if field.Name == right.Value {
					return field.Type
				}
			}
		}
		if elem.Kind == core.TypeString && right.Value == "len" {
			return core.I64Type
		}
		return nil
	}

	// 结构体字段访问
	if leftType.Kind == core.TypeStruct {
		right, ok := expr.Right.(*parser.Identifier)
		if !ok {
			return nil
		}
		for _, field := range leftType.Fields {
			if field.Name == right.Value {
				return field.Type
			}
		}
		// 方法作为一等值：obj.method → 绑定接收者后的函数类型。
		// 符号表里方法的函数类型不含 self（接收者是调用点隐式实参）。
		if sym := st.Resolve(methodKeyOf(leftType, right.Value)); sym != nil &&
			sym.Kind == SymFunction && sym.Type != nil && sym.Type.Kind == core.TypeFunc {
			return sym.Type
		}
	}

	// 枚举成员访问：Color.Red → Color 类型
	if leftType.Kind == core.TypeEnum {
		right, ok := expr.Right.(*parser.Identifier)
		if !ok {
			return nil
		}
		for _, variant := range leftType.Variants {
			if variant.Name == right.Value {
				return leftType
			}
		}
	}

	// 包名.符号 访问
	left, ok := expr.Left.(*parser.Identifier)
	if !ok {
		return nil
	}
	right, ok := expr.Right.(*parser.Identifier)
	if !ok {
		return nil
	}
	fullName := left.Value + "." + right.Value
	if sym := st.Resolve(fullName); sym != nil {
		return sym.Type
	}

	return nil
}

// InferCallType 推断函数调用的返回类型
// dottedParts 把点号访问链拆成路径段（sync.Mutex.From → [sync, Mutex, From]）
func dottedParts(e parser.Expr) ([]string, bool) {
	switch x := e.(type) {
	case *parser.Identifier:
		return []string{x.Value}, true
	case *parser.InfixExpr:
		if x.Operator != "." {
			return nil, false
		}
		left, ok := dottedParts(x.Left)
		if !ok {
			return nil, false
		}
		right, ok := x.Right.(*parser.Identifier)
		if !ok {
			return nil, false
		}
		return append(left, right.Value), true
	}
	return nil, false
}

// inferGenericCallReturn 推断泛型函数调用的**具体**返回类型。
//
// 背景：符号表里泛型函数的签名是模板——返回类型就是类型参数名 `T`。
// 直接取 `sym.Type.ReturnType` 会得到字面量 `T`，外层再拿它做泛型推断
// （如 `fmt.ToString(lib.Unwrap(b))`）就推断失败。
//
// 做法：按形参模式把实参类型绑定到类型参数，再用绑定结果替换返回类型。
func inferGenericCallReturn(st *SymbolTable, fullName, shortName string, expr *parser.CallExpr) *core.Type {
	if st == nil {
		return nil
	}
	def := st.GenericFunc(fullName)
	if def == nil {
		def = st.GenericFunc(shortName)
	}
	if def == nil || len(def.TypeParams) == 0 || len(def.ReturnTypes) == 0 {
		return nil
	}
	retName := def.ReturnTypes[0].Value
	binding := ""
	for _, tp := range def.TypeParams {
		if tp.Name != nil && tp.Name.Value == retName {
			binding = tp.Name.Value
			break
		}
	}
	if binding == "" {
		return nil
	}
	// 形参类型直接就是该类型参数
	for i, p := range def.Params {
		if p.Type == nil || i >= len(expr.Args) || p.Type.Value != binding {
			continue
		}
		at := InferExprType(expr.Args[i], st)
		if at == nil || at.Kind == core.TypeVoid {
			continue
		}
		if at.Kind == core.TypeStruct && at.ElemType != nil {
			return at.ElemType
		}
		return at
	}
	// 形参是 Box<T> 形态：从实参的结构体实例化名里取具体类型
	for i, p := range def.Params {
		if p.Type == nil || i >= len(expr.Args) {
			continue
		}
		base, targs, _ := splitGenericTypeName(p.Type.Value)
		if base == "" || len(targs) == 0 {
			continue
		}
		at := InferExprType(expr.Args[i], st)
		if at == nil || at.Kind != core.TypeStruct {
			continue
		}
		if b, args, ok2 := splitGenericTypeName(at.Name); ok2 && b != "" && len(args) > 0 {
			for j, ta := range targs {
				if ta == binding && j < len(args) {
					if t := ResolveTypeName(args[j], st); t != nil {
						return t
					}
				}
			}
		}
	}
	return nil
}

func InferCallType(expr *parser.CallExpr, st *SymbolTable) *core.Type {
	// 内建 Option 构造器（D303）：Option.Some(v) → Option<typeof v>
	if ctor, ok := optionCtorOf(expr.Func); ok && ctor == "Some" && len(expr.Args) == 1 {
		if vt := InferExprType(expr.Args[0], st); vt != nil && vt.Kind != core.TypeVoid {
			return core.NewOptionType(vt)
		}
		// 载荷是泛型枚举构造（D381）：`Option.Some(Box.Wrap(5))` 的载荷脱离
		// hint 无类型 → 从变体载荷反解实例类型。
		if ct, ok := enumCtorInstanceType(st, expr.Args[0]); ok {
			if t := ResolveTypeName(ct, st); t != nil {
				return core.NewOptionType(t)
			}
		}
		return optionNoneType()
	}
	// 枚举变体构造器（D331）：Shape.Circle(3) → 枚举类型 Shape
	if t := enumCtorResultType(expr.Func, st); t != nil {
		return t
	}
	// 类型别名 / byte、char 转换：结果类型是目标类型（类型系统 §6/§8）
	if len(expr.Args) == 1 {
		switch f := expr.Func.(type) {
		case *parser.Identifier:
			if sym := st.Resolve(f.Value); sym != nil && sym.Kind == SymStruct &&
				sym.Type != nil && sym.Type.Kind != core.TypeStruct {
				return sym.Type
			}
			if st.Resolve(f.Value) == nil {
				if bt := core.ResolveTypeName(f.Value); bt != nil && bt.Kind != core.TypeVoid {
					return bt
				}
			}
		case *parser.InfixExpr:
			if parts, ok := dottedParts(f); ok && len(parts) >= 2 {
				if sym := st.Resolve(strings.Join(parts, ".")); sym != nil &&
					sym.Kind == SymStruct && sym.Type != nil && sym.Type.Kind != core.TypeStruct {
					return sym.Type
				}
			}
		}
	}
	// 通道构造：chan.new(cap) / chan.new_spsc(cap)。
	// 元素类型由 val 注解提供；无注解时默认 int64（与翻译器一致）。
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if left, lok := infix.Left.(*parser.Identifier); lok && left.Value == "chan" {
			if right, rok := infix.Right.(*parser.Identifier); rok &&
				(right.Value == "new" || right.Value == "new_spsc" || right.Value == "new_unbounded") {
				return core.NewChanType(core.I64Type)
			}
		}
	}

	// mem.* 内存原语（文档 01_语法/19_unsafe.md §5）。
	// alloc/zeroed/realloc 返回裸 ptr<T>；copy/move/zero/free 为 void；
	// sizeOf 为 int；addressOf 返回实参变量类型的指针。
	if prim, ok := memNamespaceCall(expr); ok {
		switch prim {
		case "alloc", "zeroed":
			return core.PtrType
		case "realloc":
			// 保持入参的 ptr<T>（T 不变）
			if len(expr.Args) == 1 {
				if at := InferExprType(expr.Args[0], st); at != nil && at.Kind == core.TypePtr {
					return at
				}
			}
			return core.PtrType
		case "sizeOf":
			return core.I64Type
		case "addressOf":
			if len(expr.Args) == 1 {
				if at := InferExprType(expr.Args[0], st); at != nil {
					return core.NewPtrType(at)
				}
			}
			return core.PtrType
		case "dataOf":
			// 字符串字节指针：ptr<byte>
			return core.PtrType
		case "stringFrom":
			// 从字节缓冲构造新字符串
			return core.StringType
		case "allocString":
			// 分配定长未初始化字符串（返回可写数据段）
			return core.StringType
		case "loadPtr":
			// 读机器字指针
			return core.PtrType
		case "loadPtrInvariant":
			return core.PtrType
		case "loadI64Invariant":
			return core.I64Type
		case "intToPtr":
			return core.PtrType
		case "ptrToInt":
			return core.I64Type
		case "atomicLoad", "atomicLoadAcquire", "atomicAdd", "atomicSub", "atomicCas":
			// 原子读改写返回 int64（add/sub 是新值，cas 是读到的旧值）
			return core.I64Type
		case "atomicStore", "atomicStoreRelease", "atomicFence":
			return core.VoidType
		case "call":
			// mem.call<R>(...)：返回类型就是显式类型实参 R（文档 §5.6）
			if len(expr.TypeArgs) == 1 {
				if rt := core.ResolveTypeName(expr.TypeArgs[0]); rt != nil {
					return rt
				}
			}
			return core.VoidType
		default: // free / copy / move / zero
			return core.VoidType
		}
	}

	// Task<T> 内建方法：wait() -> T；cancel() -> void
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok && len(expr.Args) == 0 {
			if recv := InferExprType(infix.Left, st); recv != nil {
				switch recv.Kind {
				case core.TypeTask:
					if right.Value == "wait" {
						elem := recv.ElemType
						// 错误元组 Task：wait 的值类型是 value 字段（错误另行传播）
						if elem != nil && elem.Kind == core.TypeStruct &&
							strings.HasPrefix(elem.Name, "__tuple_") && len(elem.Fields) > 0 {
							return elem.Fields[0].Type
						}
						return elem
					}
					if right.Value == "cancel" {
						return core.VoidType
					}
				case core.TypeChan:
					switch right.Value {
					case "clone":
						return recv
					case "close", "send":
						return core.VoidType
					case "recv":
						return core.NewOptionType(recv.ElemType)
					}
				}
			}
		}
	}

	// 内置数组/Map/字符串方法：任意表达式接收者（`"abc".len()`、`arr.clone()`）
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			if recv := InferExprType(infix.Left, st); recv != nil {
				// ptr.cast<T>()：目标元素类型来自显式类型实参（解析器把
				// `<T>` 并入方法名，语义层也可能已拆到 expr.TypeArgs）。
				if recv.Kind == core.TypePtr {
					base, targs := right.Value, expr.TypeArgs
					if b, ta, has := splitGenericTypeName(right.Value); has && b == "cast" {
						base, targs = b, ta
					}
					if base == "cast" && len(targs) == 1 {
						if target := ResolveTypeName(targs[0], st); target != nil {
							return core.NewPtrType(target)
						}
						return core.PtrType
					}
				}
				if t := builtinMethodType(recv, right.Value); t != nil {
					return t
				}
			}
		}
	}

	// 泛型函数调用：按实参/显式类型实参推断类型参数后代入返回类型（规范 §4）。
	// 泛型函数不进入普通符号表，必须在普通函数解析之前处理。
	if def := genericDefForCall(st, expr); def != nil {
		if ret := inferGenericCallReturnType(def, expr, st); ret != nil {
			return ret
		}
	}

	// 包限定函数 / 结构体方法调用：pkg.Func(...) 与 pkg.Struct.Method(...)
	// 标准库自定义并发类型（sync.Mutex/Semaphore/Atomic…）的返回类型由此打通：
	// 没有它，`val m := sync.Mutex.New()` 的 m 类型未知 → 后续 `m.Lock()!` 的
	// 挂起效果判定会退化（用户被迫写类型标注，而包限定类型名当前还不可写）。
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if parts, ok := dottedParts(infix); ok {
			for i := 0; i+1 < len(parts); i++ {
				name := strings.Join(parts[i:], ".")
				if sym := st.Resolve(name); sym != nil && sym.Type != nil &&
					sym.Type.Kind == core.TypeFunc {
					return sym.Type.ReturnType
				}
			}
		}
	}

	// 跨边界修饰符：move/clone 保持类型；share → Shared<T>
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." && len(expr.Args) == 0 {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			if recv := InferExprType(infix.Left, st); recv != nil {
				switch right.Value {
				case "move", "clone":
					return recv
				case "share":
					if recv.Kind == core.TypeShared {
						return recv
					}
					return core.NewSharedType(recv)
				}
			}
		}
	}

	// 一等函数值调用：arr[i](...) / obj.field(...) / m.get("f")(...)
	switch expr.Func.(type) {
	case *parser.IndexExpr, *parser.InfixExpr:
		if ft := InferExprType(expr.Func, st); ft != nil && ft.Kind == core.TypeFunc {
			return ft.ReturnType
		}
	case *parser.CallExpr:
		if ft := InferExprType(expr.Func, st); ft != nil && ft.Kind == core.TypeFunc {
			return ft.ReturnType
		}
	}

	// 普通函数调用
	if id, ok := expr.Func.(*parser.Identifier); ok {
		if sym := st.Resolve(id.Value); sym != nil && sym.Type != nil {
			if sym.Type.Kind == core.TypeFunc {
				return sym.Type.ReturnType
			}
		}
	}

	// 方法调用：instance.method() / 任意接收者表达式.method() / 包限定调用 pkg.func()
	if infix, ok := expr.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
		if right, ok := infix.Right.(*parser.Identifier); ok {
			// 接收者不是标识符（链式调用 `Shape.Circle(3).area()`）时，
			// 按接收者的**推断类型**查方法（枚举/结构体同路）。
			if _, isIdent := infix.Left.(*parser.Identifier); !isIdent {
				if recvType := InferExprType(infix.Left, st); recvType != nil &&
					(recvType.Kind == core.TypeStruct || recvType.Kind == core.TypeEnum) {
					if sym := st.Resolve(methodKeyOf(recvType, right.Value)); sym != nil &&
						sym.Type != nil && sym.Type.Kind == core.TypeFunc {
						expr.ResolvedFunc = methodKeyOf(recvType, right.Value)
						return sym.Type.ReturnType
					}
				}
			}
		}
		if left, ok := infix.Left.(*parser.Identifier); ok {
			if right, ok := infix.Right.(*parser.Identifier); ok {
				// 先检查是否是包限定调用
				leftSym := st.Resolve(left.Value)
				if leftSym != nil && leftSym.Kind == SymPackage {
					fullName := left.Value + "." + right.Value
					// 泛型函数：符号表里的签名是模板（返回类型为类型参数 T），
					// 直接用会得到 `T` 而不是具体类型，导致外层泛型推断失败。
					// 这里按实参做一次类型参数绑定，替换返回类型中的 T。
					if gt := inferGenericCallReturn(st, fullName, right.Value, expr); gt != nil {
						return gt
					}
					if sym := st.Resolve(fullName); sym != nil && sym.Type != nil {
						if sym.Type.Kind == core.TypeFunc {
							return sym.Type.ReturnType
						}
					}
				}

				// 内置数组/Map/字符串方法
				if t := InferExprType(infix.Left, st); t != nil {
					if builtin := builtinMethodType(t, right.Value); builtin != nil {
						return builtin
					}
				}

				// 再检查是否是方法调用。枚举也支持 impl 方法（`impl Dir { fn self isUp() }`），
				// 与结构体同样按「类型名.方法名」查符号；漏掉枚举会让返回类型退化成
				// void（调用点拿不到值，生成非法 IR）。
				if leftSym != nil && leftSym.Type != nil &&
					(leftSym.Type.Kind == core.TypeStruct || leftSym.Type.Kind == core.TypeEnum) {
					methodName := methodKeyOf(leftSym.Type, right.Value)
					if sym := st.Resolve(methodName); sym != nil && sym.Type != nil {
						if sym.Type.Kind == core.TypeFunc {
							expr.ResolvedFunc = methodName
							return sym.Type.ReturnType
						}
					}
				}
				// 兜底：接收者的**推断类型**是枚举/结构体时同样按类型查方法。
				// （枚举构造调用 `Shape.Circle(3)` 的接收者不是类型符号，
				// 上面的 leftSym 分支覆盖不到。）
				if recvType := InferExprType(infix.Left, st); recvType != nil &&
					(recvType.Kind == core.TypeStruct || recvType.Kind == core.TypeEnum) {
					if sym := st.Resolve(methodKeyOf(recvType, right.Value)); sym != nil &&
						sym.Type != nil && sym.Type.Kind == core.TypeFunc {
						expr.ResolvedFunc = methodKeyOf(recvType, right.Value)
						return sym.Type.ReturnType
					}
				}
			}
		}
	}

	return nil
}

// builtinMethodType 内置方法的返回类型（arr.len/m.has/m.keys/arr.pop...）
func builtinMethodType(recv *core.Type, method string) *core.Type {
	switch method {
	case "len":
		// 数组/Map/字符串长度均为 int。Shared<T> 没有 .len（句柄不是容器），
		// 只有 Shared<string> 的 .len 是字符串长度。
		if recv.Kind == core.TypeShared {
			if recv.ElemType != nil && recv.ElemType.Kind == core.TypeString {
				return core.I64Type
			}
			return nil
		}
		return core.I64Type
	}
	switch recv.Kind {
	case core.TypeCStr:
		// C 的 char*：`.toString()` 复制成 Nsoar string（strlen + 复制一次）；
		// `.isNull()` 判空（也可写 `c == nil`）。
		switch method {
		case "toString":
			return core.StringType
		case "isNull":
			return core.BoolType
		}
	case core.TypeExtern:
		// 不透明外部句柄：只能判空（也可写 `h == nil`）。
		if method == "isNull" {
			return core.BoolType
		}
	case core.TypePtr:
		// 裸指针方法（文档 01_语法/19_unsafe.md §4）。
		// load/store/offset/cast 只能在 unsafe 块内调用（analyzer 检查），
		// 这里只负责返回类型。
		switch method {
		case "load":
			return recv.PtrElem()
		case "store":
			return core.VoidType
		case "offset":
			return recv // 指针算术保持同一 ptr<T>
		case "cast":
			// 目标元素类型由调用处的显式类型实参决定（`p.cast<int64>()`），
			// 返回类型在 InferCallType 中按 expr.TypeArgs 解析。
			return nil
		case "isNull":
			return core.BoolType
		}
	case core.TypeShared:
		// Shared<T> 标量读取：.get() 返回只读的 T 值（标量按值复制，
		// 字符串按 ARC 引用传给调用点）。结构体字段仍走自动解引用。
		if method == "get" && recv.ElemType != nil && isSharedScalar(recv.ElemType) {
			return recv.ElemType
		}
	case core.TypeArray:
		switch method {
		case "pop":
			return recv.ElemType
		case "cap":
			return core.I64Type
		case "push", "remove", "reserve":
			return core.VoidType
		}
	case core.TypeMap:
		switch method {
		case "has":
			return core.BoolType
		case "keys":
			// keys() 的快照数组元素就是**键类型**。历史上这里硬编码
			// []string：map[i64]... 的 `.keys()` 被静态推断成 []string，
			// 索引得到 string（i64(ks[i]) 直接报类型错），而运行时的
			// 整数键快照其实是整数数组。按 KeyType 返回即可。
			if recv.KeyType == nil {
				return core.NewArrayType(core.StringType)
			}
			return core.NewArrayType(recv.KeyType)
		case "values":
			return core.NewArrayType(recv.ValueType)
		case "get":
			return recv.ValueType
		case "set", "del":
			return core.VoidType // 语句型内建方法（无返回值）
		}
	}
	return nil
}

// isSharedScalar 判断类型能否通过 Shared<T>.get() 读取：
// 标量（整数/浮点/布尔）按值复制，字符串返回 ARC 引用。
// 容器/结构体不提供 .get（结构体字段走自动解引用）。
func isSharedScalar(t *core.Type) bool {
	if t == nil {
		return false
	}
	if t.IsNumeric() {
		return true
	}
	return t.Kind == core.TypeBool || t.Kind == core.TypeString
}

// InferIndexType 推断索引表达式的类型
func InferIndexType(expr *parser.IndexExpr, st *SymbolTable) *core.Type {
	leftType := InferExprType(expr.Left, st)
	if leftType == nil {
		return nil
	}

	switch leftType.Kind {
	case core.TypeArray:
		return leftType.ElemType
	case core.TypeMap:
		return leftType.ValueType
	default:
		return nil
	}
}

// isBuiltinContainerKind 判断是否为「有内建方法」的类型种类。
func isBuiltinContainerKind(k core.TypeKind) bool {
	switch k {
	case core.TypeArray, core.TypeMap, core.TypePtr, core.TypeShared,
		core.TypeStruct, core.TypeEnum, core.TypeString:
		return true
	}
	return false
}

// builtinMethodList 返回某类型可用的内建方法名（用于「没有方法 X」的诊断）。
func builtinMethodList(t *core.Type) string {
	if t == nil {
		return ""
	}
	switch t.Kind {
	case core.TypeArray:
		if t.IsFixedArray() {
			return "len, cap"
		}
		return "len, cap, push, pop, remove, reserve"
	case core.TypeMap:
		return "len, has, get, set, del, keys, values"
	case core.TypePtr:
		return "load, store, offset, cast, isNull"
	case core.TypeCStr:
		return "toString, isNull"
	case core.TypeExtern:
		return "isNull"
	case core.TypeShared:
		return "get, len"
	case core.TypeString:
		return "len"
	}
	return ""
}
