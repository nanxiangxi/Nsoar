package nirgen

import (
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// ============================================================================
// 带载荷枚举的 NIR 表示（D331）
//
// 不带载荷的枚举仍是纯标签 i64（零成本，行为不变）。
// 带载荷的枚举整体改用「标签 + 载荷槽」堆结构体：
//
//	{ tag: i64, v0f0: T, v0f1: T, v1f0: T, ... }
//	  偏移 0     8        16       24
//
// 槽按「变体序号 + 载荷字段序号」展开（v0f0 = 变体 0 的第 0 个载荷字段）。
// 这样每个变体的字段类型互不干扰——变体之间字段同名、类型不同都合法
// （与 Rust enum 的各变体独立字段一致），不需要做类型并集计算。
//
// 未被当前变体使用的槽保持零值；释放/克隆按结构体 desc 逐槽处理，
// 零值的字符串/容器槽天然安全（运行时对空指针是幂等的）。
// ============================================================================

// enumTaggedTypeName 带载荷枚举的 NIR 结构体类型名。
//
// 用后缀而不是同名：同名会让 `structFieldIndices[EnumName]` 同时承载
// 「变体名→标签序号」与「载荷槽名→槽序号」两套含义，容易串味。
func enumTaggedTypeName(enumName string) string {
	return enumName + "_tagged"
}

// enumPayloadSlotName 载荷字段在枚举本体里的槽名（D337）。
//
// 槽名含变体号（v<变体>f<字段>）——类型表按变体区分，因为不同变体在
// 同一偏移上的类型可能不同；槽的**索引**由调用方按字段序号算（共用偏移）。
func enumPayloadSlotName(variantIdx, fieldIdx int) string {
	return fmt.Sprintf("v%df%d", variantIdx, fieldIdx)
}

// registerEnumPayloadLayout 为带载荷枚举登记标签结构体布局。
//
// 只登记 structFields / structFieldIndices（不做别名的 typeNames 登记，
// 避免 `Shape` 这个名字被映射成结构体而破坏既有 `Shape.Up` 的标签路径）。
func (t *Translator) registerEnumPayloadLayout(s *parser.EnumStmt) {
	t.registerEnumPayloadLayoutAs(s, "")
}

// registerEnumPayloadLayoutAs 以指定名字登记带载荷枚举布局。
//
// nameOverride 为空时用声明的枚举名；跨包时用规范包名前缀（`lib.Ev`），
// 使 `lib.Ev.Click(...)` 与 `Ev.Click(...)` 都能查到同一份槽表。
func (t *Translator) registerEnumPayloadLayoutAs(s *parser.EnumStmt, nameOverride string) {
	if s == nil || s.Name == nil {
		return
	}
	enumName := s.Name.Value
	registeredName := enumName
	if nameOverride != "" {
		registeredName = nameOverride
	}
	hasPayload := false
	for _, d := range s.Decls {
		if d != nil && d.HasPayload() {
			hasPayload = true
			break
		}
	}
	if !hasPayload {
		return
	}
	// 布局：内联 + 按最大变体（D337）。
	//
	// 槽位**偏移**按「变体内的字段序号」计算（第 i 个字段恒在偏移 (1+i)*8），
	// 因此本体只需 1 + 最大变体字段数 个槽；但**类型表按变体区分**：
	// 不同变体在同一偏移上的类型可能完全不同（`Tree.N(l Tree)` 的 v0 是
	// 枚举指针，`Tree.L(v int)` 的 v0 是 i64），共用一个名字会让前者的
	// 类型被后者覆盖 → 生成 `store i64 <ptr>` 的非法 IR。
	// 故槽名保留变体号（v<变体>f<字段>），索引共用同一偏移。
	fields := map[string]string{"tag": "i64"}
	indices := map[string]int{"tag": 0}
	// 字节偏移表（D378）：tag 在 0；变体内第 fi 个字段偏移 = 8 + 前序 fi 个
	// 字段的槽宽和。这是 codegen 唯一的字段寻址来源。
	offsets := map[string]int64{"tag": 0}
	// 槽位编号按**真实槽宽**累加（D378）：128 位载荷占 2 个 8 字节槽，
	// 其后字段的槽号要跳过它。槽号 × 8 即字节偏移，与其余结构体一致。
	//
	// **每个变体的槽号都从 1 重新开始**：各变体共用同一段本体空间
	// （按最大变体分配），不同变体的第 0 个载荷都在槽 1。
	// 跨变体累加会让后一个变体的字段整体后移，本体越界写。
	for vi, d := range s.Decls {
		if d == nil || !d.HasPayload() {
			continue
		}
		nextSlot := 1
		var byteOff int64 = 8 // tag 占一槽
		for fi, f := range d.Fields {
			name := enumPayloadSlotName(vi, fi)
			ft := "i64"
			if f.Type != nil {
				ft = t.qualifyTolerant(f.Type.Value)
			}
			fields[name] = ft
			indices[name] = nextSlot
			offsets[name] = byteOff
			nextSlot += int(nir.SlotBytes(ft) / 8)
			byteOff += nir.SlotBytes(ft)
		}
	}
	// 变体之间共用槽位起点：取所有变体的最大槽数（含 128 位占两槽）。
	maxSlots := 0
	for _, d := range s.Decls {
		if d == nil || !d.HasPayload() {
			continue
		}
		slots := 1
		for _, f := range d.Fields {
			ft := "i64"
			if f.Type != nil {
				ft = t.qualifyTolerant(f.Type.Value)
			}
			slots += int(nir.SlotBytes(ft) / 8)
		}
		if slots > maxSlots {
			maxSlots = slots
		}
	}
	name := enumTaggedTypeName(registeredName)
	t.structFields[name] = fields
	t.structFieldIndices[name] = indices
	if t.enumFieldOffsets == nil {
		t.enumFieldOffsets = map[string]map[string]int64{}
	}
	t.enumFieldOffsets[registeredName] = offsets
	t.enumFieldOffsets[name] = offsets // tagged 类型名（__xxx_tagged）也登记，供 structFieldOffset 统一查
	// 记录每个变体的载荷槽名，构造/解构时按序取用。
	slots := make(map[string][]string, len(s.Decls))
	for vi, d := range s.Decls {
		if d == nil {
			continue
		}
		if !d.HasPayload() {
			slots[d.Name.Value] = nil
			continue
		}
		names := make([]string, len(d.Fields))
		for fi := range d.Fields {
			names[fi] = enumPayloadSlotName(vi, fi)
		}
		slots[d.Name.Value] = names
	}
	if t.enumPayloadSlots == nil {
		t.enumPayloadSlots = map[string]map[string][]string{}
	}
	t.enumPayloadSlots[registeredName] = slots
	// 变体序号表（构造时写 tag）
	order := make(map[string]int, len(s.Decls))
	for vi, d := range s.Decls {
		if d != nil && d.Name != nil {
			order[d.Name.Value] = vi
		}
	}
	if t.enumVariantOrder == nil {
		t.enumVariantOrder = map[string]map[string]int{}
	}
	t.enumVariantOrder[registeredName] = order
	// 本体槽数 = 最大变体的**槽数**（含 tag 槽，D378）：128 位载荷占两槽，
	// 因此按槽宽累加而不是按字段个数。各变体共用这段空间，分配时按它算。
	if t.enumBodySlots == nil {
		t.enumBodySlots = map[string]int{}
	}
	t.enumBodySlots[registeredName] = maxSlots
	if t.enumDecls == nil {
		t.enumDecls = map[string][]*parser.EnumVariantDecl{}
	}
	t.enumDecls[registeredName] = s.Decls
	// 变体名→序号表登记到「枚举本名」（非 tagged）：enumAccessType 查
	// structFieldIndices[枚举名] 判断变体访问；泛型实例（registeredName=
	// `Maybe<i64>`）此前只在 collectDeclarations 里对非泛型枚举登记，实例
	// 需在此补上，否则 `Maybe<i64>.None` 值形式识别失败（D380）。
	if _, exists := t.structFieldIndices[registeredName]; !exists {
		variantIndices := make(map[string]int)
		for i, v := range s.Variants {
			variantIndices[v.Value] = i
		}
		t.structFieldIndices[registeredName] = variantIndices
	}
	if _, exists := t.typeNames[registeredName]; !exists {
		t.typeNames[registeredName] = registeredName
	}
}

// isPayloadEnum 该枚举是否带载荷（决定用标签结构体还是 i64）。
func (t *Translator) isPayloadEnum(enumName string) bool {
	if t.enumPayloadSlots == nil {
		return false
	}
	_, ok := t.enumPayloadSlots[enumName]
	return ok
}

// payloadEnumOfVariant 按「变体名」反查所属的带载荷枚举名。
//
// 构造 `Shape.Circle(3)` 与解构 `Shape.Circle(r)` 都已经知道枚举名，
// 只有少数路径（match 的模式求值）需要按变体名回溯。
func (t *Translator) payloadEnumOfVariant(enumName, variant string) (string, bool) {
	if t.enumPayloadSlots == nil {
		return "", false
	}
	if slots, ok := t.enumPayloadSlots[enumName]; ok {
		if _, ok := slots[variant]; ok {
			return enumName, true
		}
	}
	return "", false
}

// enumCtorOf 判断调用是否在构造带载荷枚举变体：
//
//	Shape.Circle(3) / pkg.Shape.Circle(3)
func (t *Translator) enumCtorOf(call *parser.CallExpr) (string, string, bool) {
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", "", false
	}
	variant, ok := infix.Right.(*parser.Identifier)
	if !ok || variant == nil {
		return "", "", false
	}
	// 枚举名：Left 可能是 Identifier(Shape) 或点号链(pkg.Shape)。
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
		return "", "", false
	}
	// 泛型枚举实例（D380）：`Maybe<i64>.Some(x)` 的 enumName 含 `<`——先单态化
	// 得归一化名，再查变体。
	if strings.Contains(enumName, "<") {
		if base, args := parseGenericName(enumName); len(args) > 0 {
			if b := t.resolveGenericEnumBase(base); t.genericEnums[b] != nil {
				if canon := t.specializeEnum(b, args); canon != "" {
					if _, ok := t.payloadEnumOfVariant(canon, variant.Value); ok {
						return canon, variant.Value, true
					}
				}
			}
		}
		return "", "", false
	}
	if _, ok := t.payloadEnumOfVariant(enumName, variant.Value); !ok {
		// 泛型枚举模板名（无实参，如 `Maybe.Some(x)`）+ 上下文实例 hint：
		// 用 hint 归一化名查变体（D380）。hint 实例可能尚未登记（嵌套构造
		// `Wrap(Box.Wrap(42))` 里内层 `Box<i64>` 首次出现，D381），先 specialize。
		// 跨包（D381）：枚举名可能是短名 `Maybe`，模板登记为 `lib.Maybe`——
		// 用 resolveGenericEnumBase 归一后再查模板。
		base := t.resolveGenericEnumBase(enumName)
		if _, isTemplate := t.genericEnums[base]; isTemplate && t.enumInstanceHint != "" {
			if hb, hargs := parseGenericName(t.enumInstanceHint); len(hargs) > 0 {
				if t.resolveGenericEnumBase(hb) == base {
					if canon := t.specializeEnum(base, hargs); canon != "" {
						if _, ok := t.payloadEnumOfVariant(canon, variant.Value); ok {
							return canon, variant.Value, true
						}
					}
				}
			}
			if _, ok := t.payloadEnumOfVariant(t.enumInstanceHint, variant.Value); ok {
				return t.enumInstanceHint, variant.Value, true
			}
		}
		return "", "", false
	}
	return enumName, variant.Value, true
}

// enumNameOfExpr 判断表达式的源码枚举类型名（用于变量类型追踪）。
//
//	Shape.Circle(3) → "Shape"
//	Dir.Up          → "Dir"
func (t *Translator) enumNameOfExpr(expr parser.Expr) string {
	switch e := expr.(type) {
	case *parser.CallExpr:
		if enumName, _, ok := t.enumCtorOf(e); ok {
			return enumName
		}
		// 普通函数返回枚举：`val e := Make(9)` 之后 `e.method()` 要靠
		// fnEnumReturns 把 e 识别为枚举（纯标签是 i64、带载荷是 xxx_tagged，
		// 都无法从 NIR 类型反查方法登记名）。
		if id, ok := e.Func.(*parser.Identifier); ok {
			if en := t.fnEnumReturns[t.qualifySourceFuncName(id.Value)]; en != "" {
				return en
			}
			if en := t.fnEnumReturns[id.Value]; en != "" {
				return en
			}
		}
		if infix, ok := e.Func.(*parser.InfixExpr); ok && infix.Operator == "." {
			if right, ok := infix.Right.(*parser.Identifier); ok {
				// 包限定函数 pkg.Make(...)
				if name, ok := dottedPureName(infix); ok {
					if en := t.fnEnumReturns[name]; en != "" {
						return en
					}
					if en := t.fnEnumReturns[t.resolveQualifiedFunc(name)]; en != "" {
						return en
					}
				}
				// 方法调用返回枚举（`fn self flip() : Dir`）
				if recvEnum := t.enumNameOfReceiver(infix.Left); recvEnum != "" {
					if en := t.fnEnumReturns[recvEnum+"."+right.Value]; en != "" {
						return en
					}
				}
				if leftID, ok := infix.Left.(*parser.Identifier); ok {
					if vt, ok := t.varTypes[leftID.Value]; ok {
						if en := t.fnEnumReturns[vt+"."+right.Value]; en != "" {
							return en
						}
					}
				}
			}
		}
	case *parser.InfixExpr:
		if e.Operator != "." {
			return ""
		}
		if enumType, ok := t.enumAccessType(e.Left); ok {
			return enumType
		}
		// `d.flip` 方法值不是枚举；但 `x.y` 字段访问的枚举类型由字段表给
	case *parser.Identifier:
		return t.enumNameOfVar(e.Value)
	case *parser.IndexExpr:
		// `ds[i]`：元素是枚举时按数组的 NIR 元素类型还原。
		if elem := arrayElemNIRType(t.inferTypeFromExprWithContext(e.Left)); elem != "" {
			return t.enumNameFromNIRType(elem)
		}
	case *parser.SuspendExpr:
		return t.enumNameOfExpr(e.Value)
	}
	return ""
}

// enumNameOfReceiver 接收者表达式的源码枚举名（变量或变体访问）。
func (t *Translator) enumNameOfReceiver(recv parser.Expr) string {
	switch r := recv.(type) {
	case *parser.Identifier:
		return t.enumNameOfVar(r.Value)
	case *parser.InfixExpr:
		if r.Operator == "." {
			if enumType, ok := t.enumAccessType(r.Left); ok {
				return enumType
			}
		}
	case *parser.CallExpr:
		return t.enumNameOfExpr(r)
	}
	return ""
}

// enumNameFromNIRType 把 NIR 类型串还原成源码枚举名（空表示不是枚举）。
func (t *Translator) enumNameFromNIRType(nirType string) string {
	if nirType == "" {
		return ""
	}
	full := nirType
	short := nirType
	if i := strings.LastIndexByte(short, '.'); i >= 0 {
		short = short[i+1:]
	}
	// 带载荷枚举：`Xxx_tagged` / `lib.Xxx_tagged`。
	// 跨包时方法登记在规范包名上（`lib2.Ev.describe`），必须保留全名；
	// 同包时用短名。两者都试，命中即返回可用的对象方法名。
	if strings.HasSuffix(short, "_tagged") {
		shortEnum := strings.TrimSuffix(short, "_tagged")
		fullEnum := strings.TrimSuffix(full, "_tagged")
		if t.isPayloadEnum(fullEnum) {
			return fullEnum
		}
		if t.isPayloadEnum(shortEnum) {
			return shortEnum
		}
		return ""
	}
	// 纯标签枚举：变体表里有、字段表里没有
	for _, cand := range []string{full, short} {
		if _, isEnum := t.structFieldIndices[cand]; isEnum {
			if _, isStruct := t.structFields[cand]; !isStruct {
				return cand
			}
		}
	}
	return ""
}

// enumNameOfVar 变量的源码枚举名（空表示不是枚举变量）。
func (t *Translator) enumNameOfVar(name string) string {
	if len(t.varEnumNames) == 0 {
		return ""
	}
	return t.varEnumNames[name]
}

// isPayloadEnumTagged 判断 NIR 类型名是否是带载荷枚举的标签结构体名。
func (t *Translator) isPayloadEnumTagged(nirType string) bool {
	if !strings.HasSuffix(nirType, "_tagged") {
		return false
	}
	return t.isPayloadEnum(strings.TrimSuffix(nirType, "_tagged"))
}

// matchSubjectPayloadEnum 判断 match 的 subject 是否为带载荷枚举，
// 返回枚举名（否返回 ""）。subject 的静态类型按表达式上下文推断。
func (t *Translator) matchSubjectPayloadEnum(subject parser.Expr) string {
	nirType := t.inferTypeFromExprWithContext(subject)
	if nirType == "" {
		return ""
	}
	// 泛型枚举实例（D380）：canonical 名本身含 `<...>`（如 `Maybe<i64>`），
	// 必须先按原样查——不能截掉 `<`，否则退化成模板名 `Maybe`（未登记布局）。
	tagStripped := nirType
	if strings.HasSuffix(tagStripped, "_tagged") {
		tagStripped = strings.TrimSuffix(tagStripped, "_tagged")
	}
	// 时序补登（D381）：函数体可能先于构造点翻译。`match inner`（inner 的
	// 类型是另一个泛型枚举实例，如 `Box<i64>`）时该实例尚未被 specializeEnum
	// 登记 → isPayloadEnum 落空 → 模式退化成字段访问 → 报「无法确定字段」。
	// 这里按含 `<` 的类型名主动单态化，保证布局已登记。
	if strings.Contains(tagStripped, "<") && !t.isPayloadEnum(tagStripped) {
		if b, args := parseGenericName(tagStripped); len(args) > 0 {
			if rb := t.resolveGenericEnumBase(b); t.genericEnums[rb] != nil {
				t.specializeEnum(rb, args)
			}
		}
	}
	if t.isPayloadEnum(tagStripped) {
		return tagStripped
	}
	// 去掉可能的包前缀与 <...> 实参（非泛型枚举的稳健处理）
	if i := strings.IndexByte(tagStripped, '<'); i >= 0 {
		tagStripped = tagStripped[:i]
	}
	if i := strings.LastIndexByte(tagStripped, '.'); i >= 0 {
		tagStripped = tagStripped[i+1:]
	}
	if !t.isPayloadEnum(tagStripped) {
		return ""
	}
	return tagStripped
}

// bindMatchCasePayload 把 subject 的载荷槽读进分支绑定变量（D331）。
//
// 生成：StructGet(subject, slot) → ValDecl(绑定名)
// 绑定变量进入当前词法作用域，由 popLexScope 负责收尾释放。
func (t *Translator) bindMatchCasePayload(fn *nir.Function, block *nir.BasicBlock,
	subject nir.Value, enumName string, c parser.MatchCase) {
	variantName, ok := enumVariantNameOfPattern(c.Pattern)
	if !ok || len(c.Bindings) == 0 {
		return
	}
	slots := t.enumPayloadSlots[enumName][variantName]
	if len(slots) == 0 {
		return
	}
	taggedName := enumTaggedTypeName(enumName)
	indices := t.structFieldIndices[taggedName]
	fields := t.structFields[taggedName]
	for i, b := range c.Bindings {
		if i >= len(slots) || b == nil || b.Value == "_" {
			continue
		}
		slotName := slots[i]
		idx, ok := indices[slotName]
		if !ok {
			continue
		}
		ft := fields[slotName]
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.StructGetInst{
			Result: vr, Obj: subject, ObjType: "__enum_tagged", Field: slotName,
			FieldType: ft, FieldIndex: idx,
			FieldOffset: t.structFieldOffset(taggedName, slotName),
		})
		// 绑定变量用**唯一内部名**：分支绑定的源码名可能与该函数参数或外层
		// 变量同名（如 `fn eval(e Expr)` 里 `Expr.Neg(e) => ...`）——LLVM 同
		// 一函数内局部名必须唯一，两个 `%e`（参数 alloca + ValDecl alloca）
		// 会报「multiple definition of local value」。生成 `__pat_<vrID>`
		// 作为实际变量名，varAliases 把源码名映射过去，分支体正常引用。
		localName := fmt.Sprintf("__pat_%d", t.builder.NewVR())
		block.AddInst(&nir.ValDeclInst{Name: localName, Typ: ft, Init: vr})
		t.varTypes[b.Value] = ft
		t.varAliases[b.Value] = localName
		t.varTypes[localName] = ft
		// 载荷本身是枚举时，记下源码枚举名：分支体里 `x.method()` 要靠它
		// 解析方法名（NIR 类型是 `Xxx_tagged` 或 i64，查不到方法符号）。
		if en := t.enumNameFromNIRType(ft); en != "" {
			t.varEnumNames[b.Value] = en
		}
		// 绑定变量归当前分支词法作用域所有：popDeclScope 会按类型释放
		// 字符串/容器/结构体载荷（与普通 val 声明同一条路径）。
		t.recordDecl(localName)
		// 标记为「match 载荷借用视图」（D381）：装进新枚举/容器前必须深拷贝。
		t.matchBindings[localName] = true
		t.matchBindings[b.Value] = true
		// 标记为「match 载荷借用视图」（D381）：装进新枚举/容器前必须深拷贝。
		t.matchBindings[localName] = true
		t.matchBindings[b.Value] = true
	}
}

// enumVariantNameOfPattern 从模式里取变体名（`Shape.Circle(r)` → Circle）。
func enumVariantNameOfPattern(pattern parser.Expr) (string, bool) {
	if call, ok := pattern.(*parser.CallExpr); ok {
		pattern = call.Func
	}
	infix, ok := pattern.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	v, ok := infix.Right.(*parser.Identifier)
	if !ok || v == nil {
		return "", false
	}
	return v.Value, true
}

// buildEnumVariantValue 构造一个枚举值（标签结构体）。
//
// args 为 nil 时表示无载荷变体（只写 tag，其余槽保持零值）。
func (t *Translator) buildEnumVariantValue(fn *nir.Function, block *nir.BasicBlock,
	enumName, variant string, tagIdx int, argExprs []parser.Expr, argVals []nir.Value) nir.Value {
	taggedName := enumTaggedTypeName(enumName)
	indices := t.structFieldIndices[taggedName]
	fields := t.structFields[taggedName]
	if fields == nil {
		return &nir.ConstInt{Val: int64(tagIdx)}
	}
	bodySlots := len(indices)
	if n := t.enumBodySlots[enumName]; n > 0 {
		bodySlots = n
	}
	nilFields := make([]nir.Value, bodySlots)
	vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
	// 区域继承函数里的枚举本体同样进本函数 arena（与 StructLit/ArrayLit
	// 一致）：否则递归构造 `Tree.Node(name, build(...), build(...))` 的载荷
	// 落静态 region，而递归返回的是 arena 值 → 每处都要自动晋升克隆，
	// strict 持久化门禁把合法程序拒绝掉（memory/89）。
	//
	// freshEnumRegion：push 实参等「本体要随容器存活」的场合强制指定
	// region（0 = 堆），避免本体落进当前内层作用域 arena，块退出后
	// 容器里的句柄悬垂（循环内 push 枚举实测读回上一轮的值）。
	enumRegion := t.arenaRegionID(t.curFnInherited)
	if t.freshEnumRegion >= 0 {
		enumRegion = t.freshEnumRegion
	}
	block.AddInst(&nir.StructNewInst{Result: vr, Name: taggedName, Fields: nilFields,
		RegionID: enumRegion})
	block.AddInst(&nir.StructSetInst{
		Obj: vr, ObjType: "__enum_tagged", Field: "tag", Val: &nir.ConstInt{Val: int64(tagIdx)},
		FieldType: "i64", FieldIndex: indices["tag"],
		FieldOffset: t.structFieldOffset(taggedName, "tag"),
	})
	slots := t.enumPayloadSlots[enumName][variant]
	for i, val := range argVals {
		if i >= len(slots) {
			break
		}
		slotName := slots[i]
		ft := fields[slotName]
		// 载荷写进堆结构体的槽位后归枚举值所有（析构会按 desc 释放）。
		// 若实参本体在调用方 arena 帧（如 `[]Node` 数组字面量、区域继承
		// 函数返回值），必须晋升成堆副本——否则析构会 free 非 malloc 内存
		// （ASan: attempting free on address which was not malloc()-ed）。
		if i < len(argExprs) && argExprs[i] != nil {
			// 字符串 ARC：写进枚举槽位后归枚举值所有，析构会 release。
			// 与数组元素/结构体字段/Map 值**同一规则**（retainAliasValue）：
			// 借用值（字段读取/形参/全局/方法调用）→ retain；新建值（字面量/
			// 拼接/返回新引用的调用）→ 直接转移引用。
			// 此前无条件 retain，每个「拼接/调用结果」作载荷都多一个引用永不
			// 释放（实测 `Node.Ident("a" + "b")` 每次构造泄漏一个字符串）。
			if ft == "string" {
				t.retainAliasValue(block, argExprs[i], val)
			}
			// 局部 arena 数组（`val mut args []Node = []`）本体在调用方帧，
			// 不能被枚举值的析构 free——晋升成独立堆副本（与 mut 参数同路）。
			if promoted, ok := t.promoteArenaArgForMut(block, argExprs[i], val); ok {
				val = promoted
			} else if promoted, ok := t.promoteArenaArg(nil, block, argExprs[i], val, nir.PromoteStore); ok {
				val = promoted
			}
			// match 载荷绑定变量是 subject 载荷的借用视图（D381）：把它装进
			// 新枚举时，新枚举会持有该载荷并负责析构，而 subject 析构时也会释放
			// 同一块 → 双重释放（ASan double-free）。必须深拷贝出独立副本。
			// 典型：`match n { Node.Inner(kids) => Node.Inner(kids) }`。
			if id, ok := argExprs[i].(*parser.Identifier); ok && t.matchBindings[id.Value] &&
				t.isFieldValueHeapType(ft) {
				if dt := t.cloneTypeFor(ft); !descIsLazy(dt) {
					val = t.emitArenaClone(block, val, arenaDesc{Type: dt})
				}
			}
			val = t.cloneBoolBodyForContainer(block, val, ft, !t.isFreshStructExpr(argExprs[i]))
		}
		block.AddInst(&nir.StructSetInst{
			Obj: vr, ObjType: "__enum_tagged", Field: slotName, Val: val,
			FieldType: ft, FieldIndex: indices[slotName],
			FieldOffset: t.structFieldOffset(taggedName, slotName),
		})
	}
	return vr
}

// translateEnumCtor 翻译枚举变体构造 `Shape.Circle(3)`。
//
// 生成：StructNew(标签结构体) + StructSet(tag) + 逐个 StructSet(载荷槽)。
func (t *Translator) translateEnumCtor(fn *nir.Function, block *nir.BasicBlock, call *parser.CallExpr, enumName, variant string) nir.Value {
	// 本体进堆：枚举值可能逃逸（存容器/返回/跨任务），与 Option<T> 同路。
	savedArena := t.pendingArena
	t.pendingArena = false
	tagIdx := t.enumVariantOrder[enumName][variant]
	// 载荷实参若本身就是泛型枚举类型（嵌套构造，如 `Wrap(Box.Wrap(42))`
	// 里的 `Box.Wrap(42)`），翻译前要把 enumInstanceHint 设成该槽的具体
	// 字段类型（`Box<i64>`），否则内层 `Box.Wrap` 拿不到目标实例，退化出
	// 非法 IR（D381）。enumDecls[enumName] 存的是已替换类型参数的变体声明。
	slotTypes := t.enumVariantSlotTypes(enumName, variant)
	args := make([]nir.Value, 0, len(call.Args))
	for i, argExpr := range call.Args {
		savedEnumHint := t.enumInstanceHint
		if i < len(slotTypes) {
			if b, _, ok := enumGenericHintFor(slotTypes[i]); ok {
				if _, isTemplate := t.genericEnums[b]; isTemplate {
					t.enumInstanceHint = slotTypes[i]
				}
			}
		}
		val := t.translateExpr(fn, block, argExpr)
		t.enumInstanceHint = savedEnumHint
		block = t.consumeMergeBlock(block)
		args = append(args, val)
	}
	t.pendingArena = savedArena
	t.lastValueNIRType = enumTaggedTypeName(enumName)
	return t.buildEnumVariantValue(fn, block, enumName, variant, tagIdx, call.Args, args)
}

// enumVariantSlotTypes 返回某带载荷枚举变体各载荷字段的源码类型名（已替换
// 类型参数，如 `Box<i64>`）。enumDecls 里存的是 specializeEnum 生成的具体
// 变体声明，字段类型已是规范实例名（D381）。
func (t *Translator) enumVariantSlotTypes(enumName, variant string) []string {
	decls, ok := t.enumDecls[enumName]
	if !ok {
		return nil
	}
	for _, d := range decls {
		if d == nil || d.Name == nil || d.Name.Value != variant {
			continue
		}
		types := make([]string, len(d.Fields))
		for i, f := range d.Fields {
			if f.Type != nil {
				types[i] = f.Type.Value
			}
		}
		return types
	}
	return nil
}

// enumGenericHintFor 判断源码类型名是否是泛型枚举实例（如 `Box<i64>`），
// 返回基础名与实参。用于嵌套泛型枚举构造时的上下文 hint（D381）。
func enumGenericHintFor(typ string) (base string, args []string, ok bool) {
	if !strings.Contains(typ, "<") {
		return "", nil, false
	}
	b, a := parseGenericName(typ)
	if len(a) == 0 {
		return "", nil, false
	}
	return b, a, true
}


// specializeEnum 单态化泛型枚举实例 `Maybe<int>`（D380）。
//
// 生成具体枚举布局：把变体声明里的类型参数 T 替换为实参，用一个唯一
// 归一化名（如 `Maybe<int>`，即 canonical）登记 enumDecls / enumPayloadSlots /
// enumBodySlots / enumFieldOffsets。此后变体构造 `Maybe<i64>.Some(x)`、
// 解构、match 都用这个名字查布局。返回归一化名（失败返回 ""）。
func (t *Translator) specializeEnum(baseName string, typeArgs []string) string {
	genDef, ok := t.genericEnums[baseName]
	if !ok {
		return ""
	}
	if len(typeArgs) != len(genDef.TypeParams) {
		return ""
	}
	// 归一化实参（源码规范名，与语义层一致）
	canonArgs := make([]string, len(typeArgs))
	for i, a := range typeArgs {
		canonArgs[i] = t.genericSourceArg(a)
	}
	canonical := baseName + "<" + strings.Join(canonArgs, ",") + ">"
	if _, done := t.enumPayloadSlots[canonical]; done {
		return canonical
	}
	// 类型参数映射（源码名）
	tpMap := make(map[string]string, len(genDef.TypeParams))
	for i, tp := range genDef.TypeParams {
		if tp.Name != nil && i < len(canonArgs) {
			tpMap[tp.Name.Value] = canonArgs[i]
		}
	}
	// 构造退化 EnumStmt：变体字段类型中的 T 替换为具体源码名。
	decl := &parser.EnumStmt{Name: &parser.Identifier{Value: canonical}}
	for _, d := range genDef.Decls {
		if d == nil {
			continue
		}
		nd := &parser.EnumVariantDecl{Name: d.Name}
		for _, f := range d.Fields {
			nf := f
			if f.Type != nil {
				nf.Type = &parser.Identifier{Value: substituteTypeParams(f.Type.Value, tpMap)}
			}
			nd.Fields = append(nd.Fields, nf)
		}
		decl.Decls = append(decl.Decls, nd)
		decl.Variants = append(decl.Variants, d.Name)
	}
	t.registerEnumPayloadLayoutAs(decl, canonical)
	return canonical
}

// resolveGenericEnumBase 把源码里的泛型枚举基础名归一化为 genericEnums 的键。
func (t *Translator) resolveGenericEnumBase(base string) string {
	if _, ok := t.genericEnums[base]; ok {
		return base
	}
	if mapped, ok := t.typeNames[base]; ok {
		if _, ok := t.genericEnums[mapped]; ok {
			return mapped
		}
	}
	if t.currentPkg != "" {
		if _, ok := t.genericEnums[t.currentPkg+"."+base]; ok {
			return t.currentPkg + "." + base
		}
	}
	// 跨包（D380）：main 里引用 `lib.Maybe`，但 inferCallReturnType 用短名
	// `Maybe<i64>` 替换返回类型——遍历已加载包，匹配 `pkg.<base>`。
	for importPath := range t.loadedPkgs {
		pkg := packageNameFromPath(importPath)
		if _, ok := t.genericEnums[pkg+"."+base]; ok {
			return pkg + "." + base
		}
	}
	return base
}
