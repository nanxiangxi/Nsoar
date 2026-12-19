package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"strings"
)

// ============================================================================
// extern fn 的语义检查（文档 01_语法/20_extern.md）
//
// extern 是面向用户的 C FFI 出口：只声明符号，不实现符号。它比 intrinsic
// 宽松（任何包都能写），但有两道锁：
//   1. 参数/返回类型必须在 ABI 白名单内（§2.1）——编译器管理的布局
//      （string 的 ARC 头、数组长度头、Map 桶、结构体析构描述串）一律不许
//      跨语言边界；
//   2. 调用点无需任何标记（声明式契约，见 §3 与 19_unsafe.md §8）。
// 名字豁免 Nsoar 命名规则：C 符号通常小写带下划线，那是外部世界的名字。
// ============================================================================

// externTypeAllowed 判断类型能否跨 extern 边界（文档 §2.1 白名单）。
func externTypeAllowed(t *core.Type) (bool, string) {
	if t == nil {
		return true, "" // 解析失败已另有诊断
	}
	switch t.Kind {
	case core.TypeVoid:
		return true, ""
	case core.TypePtr:
		return true, ""
	case core.TypeExtern:
		// 不透明外部句柄（`extern type NAME`）：值是一个机器字，C 侧定义的
		// 类型（FILE* / sqlite3* 等）。Nsoar 侧不解引用——正是为跨 FFI 边界
		// 设计的，无需再转裸指针。
		return true, ""
	case core.TypeCStr:
		// C 侧 char*（NUL 终止字节串）：FFI 回程类型（文档 20_extern.md §12）。
		// 只能与 nil 比较、.toString() 复制成 string、或传回 extern fn。
		return true, ""
	case core.TypeFunc:
		// 回调（文档 20_extern.md §14）：把**具名顶层函数**（不捕获）作为
		// C 函数指针传给 C。只允许标量签名（参数/返回都在 ABI 白名单内），
		// 且必须是不带错误组/多返回的普通函数类型。
		ok, why := externFuncTypeAllowed(t)
		return ok, why
	case core.TypeI8, core.TypeI16, core.TypeI32, core.TypeI64,
		core.TypeU8, core.TypeU16, core.TypeU32, core.TypeU64,
		core.TypeF32, core.TypeF64:
		return true, ""
	case core.TypeBool:
		// Nsoar 的 bool 是 i1，C 侧没有对应类型（C99 _Bool 与各 ABI 的
		// 扩展规则不一致）。用 int32 / uint8 表达布尔，避免 ABI 未定义行为。
		return false, "bool 不能跨 extern 边界（用 int32/uint8 表达布尔）"
	case core.TypeString:
		// MAL（19_unsafe.md §8）：string 可以跨 extern 边界——编译器在调用点
		// 自动插入 __region_pin + __ffi_call + __region_unpin，把字符串的字节段
		// 解析成 C 可用的 char*，返回后取消 pin。用户看不到裸地址。
		// Nsoar 字符串的 bytes 段本身 NUL 终止，正是 C 期望的形态。
		return true, ""
	case core.TypeArray:
		if t.IsFixedArray() {
			return false, "定长数组 [N]T 不能跨 extern 边界"
		}
		// `[]u8` 是**密集字节缓冲**（元素宽度 1 字节，与 C 的 char*/uint8_t*
		// 同构）→ 允许按数据段指针跨边界（编译器在调用点自动取 data 指针，
		// 文档 20_extern.md §13）。其它元素类型的 []T 是 8 字节槽/带析构，
		// 不能给 C。
		if t.ElemType != nil && t.ElemType.Kind == core.TypeU8 {
			return true, ""
		}
		return false, "数组 []T 由编译器管理（长度/容量头 + 元素析构），不能跨 extern 边界（只有 []u8 密集字节缓冲可以）"
	case core.TypeMap:
		return false, "Map 由编译器管理（桶链 + 析构描述），不能跨 extern 边界"
	case core.TypeStruct:
		// extern struct（C 布局结构体，文档 20_extern.md §16）：字段限 8 字节槽
		// 标量 / extern type / 嵌套 extern struct → 布局与 C 一致。按**指针**传
		// （C 的 `struct X*`，即 Nsoar 的结构体 blob 地址）。
		if t.CStruct {
			return true, ""
		}
		return false, "结构体布局由编译器管理，不能跨 extern 边界（请用 extern struct 声明 C 布局，或用 extern type 指针）"
	case core.TypeEnum:
		return false, "枚举不能跨 extern 边界"
	case core.TypeI128, core.TypeU128:
		// 128 位整数 C ABI 各平台不一致（x86-64 无原生 128 位参数寄存器约定）
		return false, "128 位整数不能跨 extern 边界（C ABI 不一致）"
	}
	return false, t.String() + " 不能跨 extern 边界"
}

// checkExternDecl 校验 extern 声明的类型白名单（文档 §2.1）。
func (a *Analyzer) checkExternDecl(stmt *parser.FnStmt) {
	for _, p := range stmt.Params {
		if p.Type == nil {
			continue
		}
		name := ""
		if p.Name != nil {
			name = p.Name.Value
		}
		t := a.resolveTypeNameAt(p.Type.Value, p.Type.GetPos())
		if ok, why := externTypeAllowed(t); !ok {
			a.diags.Error(p.Type.GetPos(),
				"extern 函数 '%s' 的参数 '%s' 类型不合法：%s", stmt.Name.Value, name, why)
		}
	}
	for _, rt := range stmt.ReturnTypes {
		t := a.resolveTypeNameAt(rt.Value, rt.GetPos())
		// 参数位置的 string 是合法的（借用 char*）；**返回值**不行：C 返回的
		// char* 不归 Nsoar ARC 管理，编译器若按 string 处理会读 rc 头 →
		// 未定义行为。规范 §2.1：C 的 char* 需在 Nsoar 侧转换。
		if t != nil && t.Kind == core.TypeString {
			a.diags.Error(rt.GetPos(),
				"extern 函数 '%s' 的返回类型不能是 string（C 的 char* 不归 Nsoar ARC 管理）；请返回 ptr 并在 Nsoar 侧构造字符串",
				stmt.Name.Value)
			continue
		}
		// []u8 只作**入参**（C 写缓冲区）；C 返回 uint8_t* 不归 Nsoar 数组头
		// 管理，按 []u8 处理会读越界 → 拒绝。C 的 uint8_t* 用 cstr/另配函数读。
		if t != nil && t.Kind == core.TypeArray && t.ElemType != nil && t.ElemType.Kind == core.TypeU8 {
			a.diags.Error(rt.GetPos(),
				"extern 函数 '%s' 的返回类型不能是 []u8（C 返回的 uint8_t* 不带 Nsoar 数组头）；[]u8 只能作入参",
				stmt.Name.Value)
			continue
		}
		// extern struct 作**返回类型**：C 按值返回结构体的 ABI 各平台不同
		// （x86-64 SysV 把 ≤16B 拆进寄存器、>16B 隐藏指针；Windows 一律隐藏
		// 指针）→ 编译器不做 ABI 分类，拒绝。要拿 C 结构体结果：用 `out` 出参
		// 让 C 往你准备的槽里写（文档 20_extern.md §16）。
		if t != nil && t.Kind == core.TypeStruct && t.CStruct {
			a.diags.Error(rt.GetPos(),
				"extern 函数 '%s' 的返回类型不能是 extern struct（按值返回 C 结构体 ABI 各平台不同）；请改用 `out s 类型` 让 C 写入",
				stmt.Name.Value)
			continue
		}
		// C 返回函数指针（`dlsym` / `signal` / 返回回调的库）：Nsoar 的函数值
		// 是**闭包对象**（[thunk][captures] 堆对象），不是代码地址；把裸函数
		// 指针当闭包用会去 load 槽 0 → 崩溃。返回类型写 `fn(...)` 一律拒绝，
		// 改用 i64 接裸指针（再 mem.call 调）。
		if t != nil && t.Kind == core.TypeFunc {
			a.diags.Error(rt.GetPos(),
				"extern 函数 '%s' 的返回类型不能是函数类型 fn(...)（C 返回的是裸函数指针，而 Nsoar 的函数值是闭包对象）；请用 i64 接受指针",
				stmt.Name.Value)
			continue
		}
		if ok, why := externTypeAllowed(t); !ok {
			a.diags.Error(rt.GetPos(),
				"extern 函数 '%s' 的返回类型不合法：%s", stmt.Name.Value, why)
		}
	}
}

// checkExternCall 校验 extern 函数调用（文档 §3）：必须在 unsafe 块内，
// 实参个数与声明一致；类型检查交给通用调用检查（声明在符号表里是函数类型）。
// 未声明的名字不在这里报错（普通「未定义函数」诊断更清楚）。
func (a *Analyzer) checkExternCall(expr *parser.CallExpr, funcName string) {
	if funcName == "" {
		return
	}
	// 只取最后一段（避免把 pkg.foo 的 pkg 当成 extern 名）
	name := funcName
	if idx := strings.LastIndex(funcName, "."); idx >= 0 {
		name = funcName[idx+1:]
	}
	// 包内声明在注册期被限定为 "pkg.name"，而调用点可能写短名（包体内部）
	// 也可能写限定名（跨包，虽然后者通常经导出封装）。两种都要能命中，
	// 否则包体内的 extern 调用会漏掉 unsafe 门禁检查。
	decl, ok := a.externFuncs[name]
	if !ok {
		decl, ok = a.externFuncs[funcName]
	}
	if !ok {
		for key, d := range a.externFuncs {
			if key == name || strings.HasSuffix(key, "."+name) {
				decl, ok = d, true
				break
			}
		}
	}
	if !ok {
		return
	}
	a.requireExternUnsafe(expr.GetPos(), name)
	if len(expr.Args) != len(decl.Params) {
		a.diags.Error(expr.GetPos(), "extern 函数 '%s' 需要 %d 个参数，得到 %d 个",
			name, len(decl.Params), len(expr.Args))
		return
	}
	// 回调实参（文档 §14）：必须是**不捕获的具名顶层函数**（C 调用时没有
	// Nsoar 的闭包上下文——闭包对象不是代码地址）。把闭包字面量/闭包变量
	// 交给 C 是错误：C 会直接 call 一个对象地址 → 崩溃。
	for i, p := range decl.Params {
		pt := ""
		if p.Type != nil {
			pt = p.Type.Value
		}
		if !strings.HasPrefix(pt, "fn_") {
			continue
		}
		switch arg := expr.Args[i].(type) {
		case *parser.Identifier:
			// 具名顶层函数（或包限定 pkg.Func）→ 合法；闭包变量 → 拒绝。
			if _, isFn := a.fnAsts[arg.Value]; !isFn {
				// 包限定函数名 pkg.Func 也能当回调（点链走下面分支），走到这里
				// 说明不是函数名 → 只能是闭包变量/局部变量，拒绝。
				a.diags.Error(arg.GetPos(),
					"extern 回调实参必须是具名的顶层函数（C 侧拿到的是代码地址，不是闭包对象）")
				continue
			}
			if a.fnMaySuspend(arg.Value) {
				a.diags.Error(arg.GetPos(),
					"函数 '%s' 可能挂起，不能作为 C 回调（C 调用时没有挂起上下文）", arg.Value)
			}
		case *parser.InfixExpr:
			// 包限定名 pkg.Func：允许（点链纯标识符）。
			if arg.Operator != "." {
				a.diags.Error(arg.GetPos(),
					"extern 回调实参必须是具名的顶层函数（C 侧拿到的是代码地址，不是闭包对象）")
			}
		default:
			a.diags.Error(expr.Args[i].GetPos(),
				"extern 回调实参必须是具名的顶层函数（闭包字面量/表达式不能作为 C 回调）")
		}
	}
}

// externParamEffect 判定 extern fn 第 index 个形参的所有权契约。
//   - 声明了 `take` → false（消耗：实参所有权交出去，调用后原变量不可用）；
//   - 否则 → true（借用/只读：调用后源变量仍可用）。
//
// 返回 ok=false 表示该名字不是 extern 声明（交给通用效果表判定）。
//
// 为什么不在 paramEffects 表里登记：extern 声明没有函数体，效果分析
// （computeParamEffects）只扫有体的函数；语义层的形状/调用点检查先于
// 「能否取到体」的判定，所以这里直接按声明判定。函数名解析与
// checkExternCall 同口径（裸名 / 限定名 / 后缀匹配）。
func (a *Analyzer) externParamEffect(funcName string, index int) (readOnly bool, ok bool) {
	if len(a.externFuncs) == 0 {
		return false, false
	}
	name := funcName
	if idx := strings.LastIndex(funcName, "."); idx >= 0 {
		name = funcName[idx+1:]
	}
	decl := a.externFuncs[name]
	if decl == nil {
		decl = a.externFuncs[funcName]
	}
	if decl == nil {
		for key, d := range a.externFuncs {
			if key == name || strings.HasSuffix(key, "."+name) {
				decl = d
				break
			}
		}
	}
	if decl == nil || index < 0 || index >= len(decl.Params) {
		return false, false
	}
	// out 出参（§15）：C 往实参变量的槽里写值 → 是「可变借用」，不是只读。
	if decl.Params[index].IsOut {
		return false, true
	}
	return !decl.Params[index].IsTake, true
}

// externTakeParam 判定 extern fn 第 index 个形参是否是 `take`（消耗性）。
// 用于「字段访问实参（`h.f`）传给 take 形参」时，认定宿主的 extern 句柄
// 已被消耗（文档 20_extern.md §11.3）。
func (a *Analyzer) externTakeParam(funcName string, index int) bool {
	decl := a.externDeclOf(funcName)
	if decl == nil || index < 0 || index >= len(decl.Params) {
		return false
	}
	return decl.Params[index].IsTake
}

// externWritesThroughParam 判定 extern fn 第 index 个形参是否属于「C 会写它」的
// 可变缓冲类型（`[]u8` 字节缓冲 / `extern struct` 结构体指针）。
//
// 这类形参给 C 的是**数据指针**（非 `mut` 的 `T**` ABI），C 会就地写它 →
// 调用点实参必须是**可写变量**（`val mut`），否则 `val`（不可变）会被 C 写穿、
// 违背 Nsoar 的不可变语义。这里只做语义检查，不改 ABI（仍按数据指针传）。
func (a *Analyzer) externWritesThroughParam(funcName string, index int) bool {
	decl := a.externDeclOf(funcName)
	if decl == nil || index < 0 || index >= len(decl.Params) {
		return false
	}
	pt := decl.Params[index].Type
	if pt == nil {
		return false
	}
	v := strings.TrimSpace(pt.Value)
	if v == "[]u8" || v == "[]byte" || v == "[]uint8" {
		return true
	}
	// extern struct 形参：C 拿到的是 `struct X*`（可写）。
	if sym := a.st.Resolve(v); sym != nil && sym.Type != nil && sym.Type.CStruct {
		return true
	}
	return false
}

// externOutParam 判定 extern fn 第 index 个形参是否用 `out` 标注（出参）。
// 出参在 C 侧是 `T**`（指向指针槽），调用点传实参变量的槽地址。
// 文档 20_extern.md §15。
func (a *Analyzer) externOutParam(funcName string, index int) bool {
	decl := a.externDeclOf(funcName)
	if decl == nil || index < 0 || index >= len(decl.Params) {
		return false
	}
	return decl.Params[index].IsOut
}

// externDeclOf 按调用点名字解析 extern 声明（裸名 / 限定名 / 后缀匹配），
// 与 checkExternCall 同口径。
func (a *Analyzer) externDeclOf(funcName string) *parser.FnStmt {
	if len(a.externFuncs) == 0 || funcName == "" {
		return nil
	}
	name := funcName
	if idx := strings.LastIndex(funcName, "."); idx >= 0 {
		name = funcName[idx+1:]
	}
	if d := a.externFuncs[name]; d != nil {
		return d
	}
	if d := a.externFuncs[funcName]; d != nil {
		return d
	}
	for key, d := range a.externFuncs {
		if key == name || strings.HasSuffix(key, "."+name) {
			return d
		}
	}
	return nil
}

// requireExternUnsafe 校验 extern 调用的权限。
//
// 新内存模型（19_unsafe.md §8）：FFI 是唯一无法由类型系统完全证明的边界，
// 处理方式从「unsafe 块」改为**声明式契约**——信任假设编码在 extern 声明里，
// 调用点不需要任何标记（编译器自动插入 region_pin / __ffi_call / unpin）。
//
// 因此这里对**所有**调用点放行：extern 声明本身就是「我已声明这个 C 契约」
// 的声明式签字，且声明者受 ABI 白名单约束（§2.1）。运行时侧由编译器自动
// pin 句柄，用户看不到裸地址。
func (a *Analyzer) requireExternUnsafe(pos core.SourcePos, name string) {
	// 声明式契约：无需调用点标记。
}

// sameExternSignature 判断两个 extern 声明是否描述同一个 C 签名。
// 链接符号是全局的，多个包声明同一个符号很自然；只要参数类型串与返回
// 类型串完全一致就视为同一份声明（否则 ABI 取决于声明顺序 → 未定义行为）。
func sameExternSignature(a, b *parser.FnStmt) bool {
	if a == nil || b == nil {
		return false
	}
	if len(a.Params) != len(b.Params) {
		return false
	}
	for i := range a.Params {
		ta, tb := "", ""
		if a.Params[i].Type != nil {
			ta = a.Params[i].Type.Value
		}
		if b.Params[i].Type != nil {
			tb = b.Params[i].Type.Value
		}
		if ta != tb {
			return false
		}
	}
	if len(a.ReturnTypes) != len(b.ReturnTypes) {
		return false
	}
	for i := range a.ReturnTypes {
		if a.ReturnTypes[i].Value != b.ReturnTypes[i].Value {
			return false
		}
	}
	return true
}

// requireExternVarRead 校验 extern 全局变量的读取权限。
//
// 与 extern fn 同理（19_unsafe.md §8）：声明即契约，调用点无需标记。
func (a *Analyzer) requireExternVarRead(pos core.SourcePos, name string) {
	// 声明式契约：无需调用点标记。
}

// requireExternVarWrite 校验 extern 全局变量的写入：必须是 extern mut。
// 读写性由声明（val/mut）静态决定，与调用点无关。
func (a *Analyzer) requireExternVarWrite(pos core.SourcePos, name string, isMut bool) {
	if !isMut {
		a.diags.Error(pos,
			"外部变量 '%s' 是只读的（extern val），不能写入；如需写入请声明为 extern mut", name)
	}
}

// externFuncTypeAllowed 判断一个函数类型能否作为 C 回调签名（文档 §14）。
//
// 只允许**全标量**签名（参数与返回都在 extern 白名单内、且不含 string/
// []u8/cstr —— 回调是 C 主动调用 Nsoar 函数，没有「调用点自动 pin」的
// 上下文，传字符串/缓冲区的生命周期无从保证）。也不允许错误组/多返回。
func externFuncTypeAllowed(t *core.Type) (bool, string) {
	if t == nil {
		return false, ""
	}
	if len(t.MultiReturns) > 0 {
		return false, "回调函数类型不支持多返回值（C 函数指针没有 sret 约定）"
	}
	if t.ReturnType != nil && t.ReturnType.Kind != core.TypeVoid {
		if ok, why := externScalarOnlyType(t.ReturnType); !ok {
			return false, "回调返回类型不合法：" + why
		}
	}
	for _, pt := range t.ParamTypes {
		if ok, why := externScalarOnlyType(pt); !ok {
			return false, "回调参数类型不合法：" + why
		}
	}
	return true, ""
}

// externScalarOnlyType 回调签名里允许的「纯标量」类型（比 extern 参数白名单
// 更窄：不含 string / []u8 / cstr —— 回调没有调用点的 pin 上下文）。
func externScalarOnlyType(t *core.Type) (bool, string) {
	if t == nil {
		return false, ""
	}
	switch t.Kind {
	case core.TypeI8, core.TypeI16, core.TypeI32, core.TypeI64,
		core.TypeU8, core.TypeU16, core.TypeU32, core.TypeU64,
		core.TypeF32, core.TypeF64:
		return true, ""
	case core.TypeExtern:
		return true, ""
	case core.TypePtr:
		return true, ""
	case core.TypeString, core.TypeCStr:
		return false, "回调签名不支持 string/cstr（回调由 C 主动调用，没有调用点的 pin 上下文）"
	case core.TypeArray:
		return false, "回调签名不支持数组（请用 extern type 句柄或标量）"
	}
	return false, t.String() + " 不能用于回调签名"
}
