package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
)

// ============================================================================
// unsafe / 裸指针的语义检查（文档 01_语法/19_unsafe.md）
//
// 设计：ptr<T> 类型本身不受限（可作变量/参数/返回值/字段/容器元素）；
// 只有**危险操作**必须在 unsafe 块内：
//   - p.load() / p.store(v) / p.offset(n) / p.cast<U>()
//   - mem.* 全部原语
// isNull() 是安全的（不访问内存），不需要 unsafe。
//
// unsafeDepth 是词法作用域计数：进入 unsafe 块 +1、离开 -1，不允许「块内
// 声明、块外调用」。这正是「词法 unsafe 块 + 宽松类型流」的落地方式。
// ============================================================================

// ptrUnsafeMethods 需要 unsafe 的指针方法（isNull 是安全的）
var ptrUnsafeMethods = map[string]bool{
	"load":   true,
	"store":  true,
	"offset": true,
	"cast":   true,
}

// memPrimitives mem.* 原语的元信息：参数个数与诊断签名（全部需要 unsafe）。
type memPrimitive struct {
	args int    // 参数个数（-1 = 可变参数）
	sig  string // 诊断用的完整签名（含返回类型）
}

var memPrimitives = map[string]memPrimitive{
	"alloc":      {args: 1, sig: "mem.alloc(n int) : ptr"},
	"zeroed":     {args: 1, sig: "mem.zeroed(n int) : ptr"},
	"free":       {args: 1, sig: "mem.free(p ptr)"},
	"copy":       {args: 3, sig: "mem.copy(dst, src ptr, n int)"},
	"move":       {args: 3, sig: "mem.move(dst, src ptr, n int)"},
	"zero":       {args: 2, sig: "mem.zero(dst ptr, n int)"},
	"realloc":    {args: 2, sig: "mem.realloc(p ptr, n int) : ptr"},
	"sizeOf":     {args: 1, sig: "mem.sizeOf(x) : int"},
	"addressOf":  {args: 1, sig: "mem.addressOf(x) : ptr"},
	"dataOf":     {args: 1, sig: "mem.dataOf(s) : ptr<byte>"},
	"stringFrom": {args: 2, sig: "mem.stringFrom(p, n) : string"},
	"allocString": {args: 1, sig: "mem.allocString(n) : string"},
	"loadPtr":    {args: 1, sig: "mem.loadPtr(p) : ptr"},
	"loadPtrInvariant": {args: 1, sig: "mem.loadPtrInvariant(p) : ptr"},
	"loadI64Invariant": {args: 1, sig: "mem.loadI64Invariant(p) : i64"},
	"intToPtr":   {args: 1, sig: "mem.intToPtr(n int) : ptr"},
	"ptrToInt":   {args: 1, sig: "mem.ptrToInt(p) : int"},
	"storePtr":   {args: 2, sig: "mem.storePtr(p, v)"},
	// 原子原语（文档 19_unsafe.md §5.4）：无锁数据结构的地基。
	// atomicLoad/Store 为 seq_cst；Acquire/Release 版本用于弱序架构
	// （aarch64）的环形发布/消费协议，x86 上退化为普通 mov。
	"atomicLoad":  {args: 1, sig: "mem.atomicLoad(p) : int"},
	"atomicStore": {args: 2, sig: "mem.atomicStore(p, v)"},
	"atomicLoadAcquire":  {args: 1, sig: "mem.atomicLoadAcquire(p) : int"},
	"atomicStoreRelease": {args: 2, sig: "mem.atomicStoreRelease(p, v)"},
	"atomicAdd":   {args: 2, sig: "mem.atomicAdd(p, v) : int"},
	"atomicSub":   {args: 2, sig: "mem.atomicSub(p, v) : int"},
	"atomicCas":   {args: 3, sig: "mem.atomicCas(p, old, new) : int"},
	"atomicFence": {args: 0, sig: "mem.atomicFence()"},
	// 裸代码地址调用（文档 19_unsafe.md §5.6）：args = -1 表示可变个数
	// （0..16 个平坦参数），返回类型由显式类型实参 <R> 决定，见 analyzeMemCall。
	"call": {args: -1, sig: "mem.call<R>(fnptr int, ...) : R"},
}

// analyzePtrMethod 校验裸指针方法调用。返回 true 表示已处理（调用方不再走
// 通用方法解析）。
func (a *Analyzer) analyzePtrMethod(expr *parser.CallExpr, infix *parser.InfixExpr,
	method string, recv *core.Type) bool {

	if _, known := memPrimitives[method]; known {
		return false // 显式冲突由 checkCallTargetDefined 处理
	}

	switch method {
	case "isNull":
		if len(expr.Args) != 0 {
			a.diags.Error(expr.GetPos(), "ptr.isNull() 不带参数")
			return true
		}
		a.analyzeExpr(infix.Left)
		return true

	case "load":
		if len(expr.Args) != 0 {
			a.diags.Error(expr.GetPos(), "ptr.load() 不带参数")
			return true
		}
		a.requireUnsafe(expr.GetPos(), "指针解引用 p.load()")
		a.analyzeExpr(infix.Left)
		return true

	case "store":
		if len(expr.Args) != 1 {
			a.diags.Error(expr.GetPos(), "ptr.store(v) 需要 1 个参数（写入值）")
			return true
		}
		a.requireUnsafe(expr.GetPos(), "指针写入 p.store()")
		a.analyzeExpr(infix.Left)
		a.analyzeExpr(expr.Args[0])
		// 写入值必须与元素类型兼容（未定型字面量按元素类型窄化）
		elem := recv.PtrElem()
		if at := InferExprType(expr.Args[0], a.st); at != nil && elem != nil &&
			!at.Equals(elem) && !a.isTypeCompatible(at, elem) {
			if !a.literalCompatHandled(expr.Args[0], elem, expr.Args[0].GetPos()) {
				a.diags.Error(expr.Args[0].GetPos(), "ptr.store() 值类型不匹配: 期望 '%s', 得到 '%s'",
					elem.String(), at.String())
			}
		}
		return true

	case "offset":
		if len(expr.Args) != 1 {
			a.diags.Error(expr.GetPos(), "ptr.offset(n) 需要 1 个参数（字节偏移）")
			return true
		}
		a.requireUnsafe(expr.GetPos(), "指针算术 p.offset()")
		a.analyzeExpr(infix.Left)
		a.analyzeExpr(expr.Args[0])
		if at := InferExprType(expr.Args[0], a.st); at != nil && !at.IsInteger() {
			a.diags.Error(expr.Args[0].GetPos(),
				"ptr.offset() 的偏移必须是整数，得到 '%s'", at.String())
		}
		return true

	case "cast":
		if len(expr.Args) != 0 || len(expr.TypeArgs) != 1 {
			a.diags.Error(expr.GetPos(),
				"ptr.cast 需要 1 个显式类型实参（如 p.cast<int64>()）")
			return true
		}
		a.requireUnsafe(expr.GetPos(), "指针重解释 p.cast()")
		a.analyzeExpr(infix.Left)
		return true
	}
	return false
}

// requireUnsafe 危险操作必须在 unsafe 块内（文档 §3）。
//
// 注意：**不能**因 AllowIntrinsic 而放行。AllowIntrinsic 表示「允许调用 `__`
// 前缀内部函数」，它是「标准库预编译 / 导入包体分析」共用的宽松标志；若把它
// 当 unsafe 的豁免，就会让任意**导入包**在函数体里直接写 p.store() 而不写
// unsafe 块（实测确实能绕过），门禁形同虚设。unsafe 只认词法作用域。
func (a *Analyzer) requireUnsafe(pos core.SourcePos, what string) {
	// 新内存模型（19_unsafe.md §6）：unsafe 已从**用户语法**移除。
	// 底层原语（ptr<T> / mem.*）只在**编译器特权源**（运行时内核与标准库，
	// 由 AllowIntrinsic / inStdlib 标识）内可用——它们就是标准库内部实现层。
	//
	// 用户语法中不存在 unsafe 块，也不存在任何绕过手段：
	//   - 用户代码写 `unsafe { }` → 解析期即报「unsafe 已移除」
	//   - 用户代码用 ptr<T> / mem.* → 这里报「仅编译器内部可用」
	//
	// 对特权源：直接放行（不需要 unsafe 块包裹），因为特权本身即授权。
	if a.isPrivilegedSource() {
		return
	}
	a.diags.Error(pos,
		"%s 属于编译器内部原语，用户代码不可使用（unsafe 已从用户语法移除，见 19_unsafe.md §1）", what)
}

// isPrivilegedSource 当前分析的源是否属于**编译器特权源**：
// 运行时内核（AllowIntrinsic）或标准库（inStdlib）。
//
// 这是 MAL「标准库特权模式」的判定点（19_unsafe.md §6.2 路径白名单）：
// 只有随编译器发布、经审计的源码才有资格触碰底层原语；第三方与用户代码
// 一律拒绝，且**没有任何语法开关**可以改变这一点。
func (a *Analyzer) isPrivilegedSource() bool {
	return a.AllowIntrinsic || a.inStdlib
}

// checkUnsafeBlockAllowed 校验 unsafe 块本身是否被构建选项禁止。
// 放在进入块前调用，位置指向 `unsafe` 关键字，便于定位。
func (a *Analyzer) checkUnsafeBlockAllowed(pos core.SourcePos) {
	// 新内存模型（19_unsafe.md §1）：用户语法中**不存在** unsafe 关键字。
	// 用户代码写 `unsafe { }` 直接报错——底层能力已下沉为编译器 IR 原语，
	// 由类型系统与 region 依赖树自动生成，用户无需也无法显式放弃安全。
	//
	// 特权源（运行时内核 / 标准库）的源码里也不再有 unsafe 块：特权函数
	// 直接使用底层原语（见 requireUnsafe 的 isPrivilegedSource 判定）。
	if a.isPrivilegedSource() {
		return
	}
	a.diags.Error(pos,
		"unsafe 已从 Nsoar 用户语法移除（底层能力由编译器自动生成，见 19_unsafe.md §1）")
}

// analyzeMemPrimitive 校验 mem.* 原语调用。返回 true 表示已处理。
func (a *Analyzer) analyzeMemPrimitive(expr *parser.CallExpr, prim string) bool {
	// mem.call 的参数个数可变（0..16 个平坦参数），且返回类型由显式类型
	// 实参决定，形状与其余原语不同，单独处理。
	if prim == "call" {
		return a.analyzeMemCall(expr)
	}
	spec, known := memPrimitives[prim]
	// 未知的内存原语
	if !known {
		a.diags.Error(expr.GetPos(),
			"未知的内存原语 'mem.%s'（支持 alloc/zeroed/free/copy/move/zero/realloc/sizeOf/addressOf/dataOf/stringFrom/loadPtr/storePtr/intToPtr/ptrToInt/atomicLoad/atomicStore/atomicLoadAcquire/atomicStoreRelease/atomicAdd/atomicSub/atomicCas/atomicFence/call）", prim)
		for _, arg := range expr.Args {
			a.analyzeExpr(arg)
		}
		return true
	}

	// sizeOf 是纯编译期类型查询，不需要 unsafe（不访问内存）。
	if prim != "sizeOf" {
		a.requireUnsafe(expr.GetPos(), "内存原语 mem."+prim+"()")
	}

	// sizeOf / addressOf 是编译期操作，参数只需是合法表达式（addressOf 额外
	// 要求是变量，因为字面量/临时值没有稳定存储位置）。
	switch prim {
	case "sizeOf":
		// 纯编译期类型查询（不访问内存）→ 不需要 unsafe。
		if len(expr.Args) != 1 {
			a.diags.Error(expr.GetPos(), "mem.sizeOf(x) 需要 1 个参数")
			return true
		}
		a.analyzeExpr(expr.Args[0])
		return true
	case "addressOf":
		if len(expr.Args) != 1 {
			a.diags.Error(expr.GetPos(), "mem.addressOf(x) 需要 1 个参数")
			return true
		}
		a.analyzeExpr(expr.Args[0])
		if !isAddressableExpr(expr.Args[0]) {
			a.diags.Error(expr.Args[0].GetPos(),
				"mem.addressOf() 只能作用于变量、结构体字段与数组元素，不能取字面量或临时值的地址")
			return true
		}
		// Map 元素内部是桶链，没有稳定地址（文档 §8「不支持」表）。
		if idx, ok := expr.Args[0].(*parser.IndexExpr); ok {
			if rt := InferExprType(idx.Left, a.st); rt != nil && rt.Kind == core.TypeMap {
				a.diags.Error(expr.Args[0].GetPos(),
					"mem.addressOf() 不能作用于 Map 元素（Map 内部是桶链，没有稳定地址）")
			}
		}
		return true
	case "dataOf":
		// 字符串的字节数据指针（文档 §5.1）：借用，不转移所有权。
		// 只接受 string 实参——其它类型的「数据指针」语义各不相同（数组有
		// len/cap 头、结构体字段挪移规则不同），故意不在本版本放开。
		if len(expr.Args) != 1 {
			a.diags.Error(expr.GetPos(), "mem.dataOf(s) 需要 1 个字符串参数")
			return true
		}
		a.analyzeExpr(expr.Args[0])
		if at := InferExprType(expr.Args[0], a.st); at != nil && at.Kind != core.TypeString {
			a.diags.Error(expr.Args[0].GetPos(),
				"mem.dataOf() 只接受字符串，得到 '%s'（数组/结构体请用 mem.addressOf）", at.String())
		}
		return true
	case "stringFrom":
		// 从字节缓冲构造新字符串（文档 §5.2）：复制 n 个字节，返回 rc=1 的新对象。
		// 与 dataOf 互为反向；接受任意 ptr<T>（按字节读取），长度按字节计。
		if len(expr.Args) != 2 {
			a.diags.Error(expr.GetPos(), "mem.stringFrom(p, n) 需要 2 个参数")
			return true
		}
		a.analyzeExpr(expr.Args[0])
		a.analyzeExpr(expr.Args[1])
		if at := InferExprType(expr.Args[1], a.st); at != nil && !at.IsInteger() {
			a.diags.Error(expr.Args[1].GetPos(),
				"mem.stringFrom() 的长度参数必须是整数，得到 '%s'", at.String())
		}
		return true
	}

	if len(expr.Args) != spec.args {
		a.diags.Error(expr.GetPos(), "mem.%s 需要 %d 个参数（%s）", prim, spec.args, spec.sig)
		for _, arg := range expr.Args {
			a.analyzeExpr(arg)
		}
		return true
	}
	for _, arg := range expr.Args {
		a.analyzeExpr(arg)
	}
	return true
}

// analyzeMemCall 校验 `mem.call<R>(fnptr, a1, ..., an)`（文档 §5.6）。
//
// 契约：fnptr 是裸代码地址（int），参数最多 16 个且必须是标量或指针，
// 返回类型 R 由显式类型实参给出、必须是标量或 void。不做任何签名检查——
// 地址与签名的匹配是使用者的责任（这正是 unsafe 的代价）。
func (a *Analyzer) analyzeMemCall(expr *parser.CallExpr) bool {
	const what = "裸代码地址调用 mem.call()"
	a.requireUnsafe(expr.GetPos(), what)

	// 1) 必须有 1 个显式类型实参 <R>
	if len(expr.TypeArgs) != 1 {
		a.diags.Error(expr.GetPos(),
			"mem.call 需要 1 个显式类型实参作为返回类型（如 mem.call<int>(fn, ...)）")
		return true
	}
	retName := expr.TypeArgs[0]
	retType := core.ResolveTypeName(retName)
	if retType == nil {
		a.diags.Error(expr.GetPos(), "mem.call 的返回类型 '%s' 未知", retName)
		return true
	}
	if !isMemCallScalarOrVoid(retType) && retType.Kind != core.TypePtr {
		a.diags.Error(expr.GetPos(),
			"mem.call 的返回类型必须是标量、裸指针或 void，得到 '%s'（字符串/容器/结构体/枚举/闭包无单字 ABI）",
			retType.String())
	}

	// 2) 至少 1 个实参：fnptr
	if len(expr.Args) < 1 {
		a.diags.Error(expr.GetPos(), "mem.call 至少需要 1 个参数（裸代码地址）")
		return true
	}
	// 参数上限 16（Xlib 最大 12 个：XCreateWindow）：原先是 6，不够用。
	// 这不是安全边界（mem.call 本身已是特权源原语），只是防手滑的上限。
	if len(expr.Args) > 17 {
		a.diags.Error(expr.GetPos(),
			"mem.call 最多 16 个调用参数，得到 %d 个", len(expr.Args)-1)
	}
	for i, arg := range expr.Args {
		a.analyzeExpr(arg)
		at := InferExprType(arg, a.st)
		if at == nil {
			continue
		}
		if i == 0 {
			// fnptr 必须是整数形态的裸地址
			if !at.IsInteger() {
				a.diags.Error(arg.GetPos(),
					"mem.call 的第一个参数必须是裸代码地址（int），得到 '%s'", at.String())
			}
			continue
		}
		// 其余参数必须是标量或指针（平坦按一个字传）
		if !isMemCallScalarOrVoid(at) && at.Kind != core.TypePtr {
			a.diags.Error(arg.GetPos(),
				"mem.call 的参数必须是标量或指针，得到 '%s'", at.String())
		}
	}
	return true
}

// isMemCallScalarOrVoid 判断类型能否作为 mem.call 的返回值/参数：
// 各宽度整数、浮点、bool、void。其余类型（string/容器/结构体/枚举/闭包/
// 函数值）没有「单字平坦 ABI」，一律拒绝。
func isMemCallScalarOrVoid(t *core.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case core.TypeVoid, core.TypeBool:
		return true
	}
	return t.IsNumeric()
}

// isAddressableExpr 判断表达式是否有稳定存储位置（可取其地址）。// 变量、结构体字段、数组/Map 元素、定长数组下标均可；字面量与调用结果不行。
func isAddressableExpr(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.Identifier:
		return true
	case *parser.IndexExpr:
		return isAddressableExpr(x.Left)
	case *parser.InfixExpr:
		// obj.field 形式：左边可寻址即可（pkg.name 不在字段位置，另由语义层判错）
		return x.Operator == "." && isAddressableExpr(x.Left)
	}
	return false
}

// memNamespaceCall 判断表达式是否为 mem.* 命名空间调用，返回原语名与是否为该命名空间。
func memNamespaceCall(expr *parser.CallExpr) (string, bool) {
	infix, ok := expr.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	left, ok := infix.Left.(*parser.Identifier)
	if !ok || left.Value != "mem" {
		return "", false
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok {
		return "", false
	}
	// `mem.call<int>(...)` 的显式类型实参被解析器并入标识符名，
	// 这里拆回基础原语名 + expr.TypeArgs（与 p.cast<T>() 同款处理）。
	name := right.Value
	if base, targs, has := splitGenericTypeName(name); has {
		if len(expr.TypeArgs) == 0 {
			expr.TypeArgs = targs
		}
		name = base
		right.Value = base
	}
	return name, true
}
