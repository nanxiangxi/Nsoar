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
// 宽松（任何包都能写），但有三道锁：
//   1. 参数/返回类型必须在 ABI 白名单内（§2.1）——编译器管理的布局
//      （string 的 ARC 头、数组长度头、Map 桶、结构体析构描述串）一律不许
//      跨语言边界；
//   2. 调用必须在 unsafe 块内（§3）；
//   3. --deny-unsafe 下禁止声明与调用（§5）。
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
		return false, "数组 []T 由编译器管理（长度/容量头 + 元素析构），不能跨 extern 边界"
	case core.TypeMap:
		return false, "Map 由编译器管理（桶链 + 析构描述），不能跨 extern 边界"
	case core.TypeStruct:
		return false, "结构体布局由编译器管理，不能跨 extern 边界（请用 ptr<byte> + 偏移）"
	case core.TypeEnum:
		return false, "枚举不能跨 extern 边界"
	case core.TypeI128, core.TypeU128:
		// 128 位整数 C ABI 各平台不一致（x86-64 无原生 128 位参数寄存器约定）
		return false, "128 位整数不能跨 extern 边界（C ABI 不一致）"
	}
	return false, t.String() + " 不能跨 extern 边界"
}

// checkExternDecl 校验 extern 声明的类型白名单（文档 §2.1）与构建门禁（§5）。
func (a *Analyzer) checkExternDecl(stmt *parser.FnStmt) {
	// --deny-unsafe：整份程序不含任何不安全面，extern 声明同样属于不安全面。
	// 标准库是受信任运行时，豁免（同 requireUnsafe）。
	if a.DenyUnsafe && !a.inStdlib {
		a.diags.Error(stmt.Name.GetPos(),
			"extern 函数 '%s' 的声明被构建选项 --deny-unsafe 禁止（该构建不允许任何不安全操作）", stmt.Name.Value)
		return
	}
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
	}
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
