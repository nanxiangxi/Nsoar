package nirgen

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// ============================================================================
// 裸指针与 unsafe（文档 01_语法/19_unsafe.md）
//
// ptr<T> 在 NIR 里恒为一个机器字：裸 `ptr` → "ptr"，ptr<T> → "ptr_<elem>"。
// 元素类型只决定 load/store 的读写宽度，指针本身不参与单态化。
//
// unsafe 块在翻译期**不产生任何运行时机制**：它是纯检查层（语义层校验危险
// 操作是否在块内），翻译时与普通词法块完全一致（pushLexScope / popLexScope）。
// 因此 unsafe 在运行期是零成本的。
// ============================================================================

// ptrElemLLVM 返回裸指针元素类型的 LLVM 读写类型。
// 容器/结构体/字符串/指针元素一律按 8 字节机器字处理（Nsoar 内部表示）。
func ptrElemLLVM(elem string) string {
	switch elem {
	case "i8", "u8":
		return "i8"
	case "i16", "u16":
		return "i16"
	case "i32", "u32":
		return "i32"
	case "f32":
		return "float"
	case "f64":
		return "double"
	case "i128", "u128":
		return "i128"
	case "i1", "bool":
		// bool 在 Nsoar 内部按 1 字节存储（与结构体字段/数组元素一致）
		return "i8"
	}
	// i64 / string / 容器 / 结构体 / 枚举 / 指针：一律 8 字节
	return "i64"
}

// memNamespaceCallNIR 判断是否为 mem.* 命名空间调用（与语义层同名函数对应）。
func memNamespaceCallNIR(expr *parser.CallExpr) (string, bool) {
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
	// `mem.call<int>(...)`：显式类型实参被解析器并入标识符名，
	// 拆回基础原语名（expr.TypeArgs 已由语义层归一化）。
	name := right.Value
	if base, targs := parseGenericName(name); len(targs) > 0 {
		if len(expr.TypeArgs) == 0 {
			expr.TypeArgs = targs
		}
		name = base
	}
	return name, true
}

// translateMemPrimitive 翻译 mem.* 原语。
// sizeOf/addressOf 是编译期操作；其余映射到运行时 C 原语。
func (t *Translator) translateMemPrimitive(fn *nir.Function, block *nir.BasicBlock,
	expr *parser.CallExpr, prim string) (nir.Value, bool) {

	switch prim {
	case "sizeOf":
		// 编译期常量：按实参的静态类型返回字节数。实参求值结果被丢弃
		//（只做类型查询），因此这里完全不翻译它——避免副作用与临时对象。
		if len(expr.Args) != 1 {
			return nil, false
		}
		src := ""
		if id, ok := expr.Args[0].(*parser.Identifier); ok {
			src = t.varTypes[id.Value]
			if at, ok := t.varActualTypes[id.Value]; ok {
				src = at
			}
		}
		if src == "" {
			src = t.inferTypeFromExprWithContext(expr.Args[0])
		}
		return &nir.ConstInt{Val: t.memSizeOfNIR(src, 0)}, true

	case "addressOf":
		// 编译期：取变量的存储地址（alloca 指针）。
		// 参数已在语义层校验为可寻址表达式；这里支持变量与（简化的）字段/元素
		// 取值——后者通过与普通左值翻译相同的路径得到指针。
		if len(expr.Args) != 1 {
			return nil, false
		}
		return t.translateAddressOf(fn, block, expr.Args[0])

	case "dataOf":
		// 字符串的字节数据指针（文档 19_unsafe.md §5.1）。
		// Nsoar 字符串在运行期的**值就是数据段指针**（nsoar_string_new 返回
		// mem+HEADER，而非对象头），且数据段以 \0 结尾，正是 C 的 char*。
		// 因此这里是一次恒等：翻译实参、原样返回，不产生任何指令；
		// 借用语义（不 retain、不 move）由语义层保证。
		if len(expr.Args) != 1 {
			return nil, false
		}
		v := t.translateExpr(fn, block, expr.Args[0])
		if v == nil {
			return &nir.ConstInt{Val: 0}, true
		}
		return v, true

	case "intToPtr":
		// 整数 → 指针（位模式）
		if len(expr.Args) != 1 {
			return nil, false
		}
		n := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.IntToPtrInst{Result: vr, IntVal: n, Typ: "i8*"})
		return vr, true

	case "ptrToInt":
		// 指针 → 整数（位模式）
		if len(expr.Args) != 1 {
			return nil, false
		}
		// mem.addressOf(具名函数) 已经产出 i64 代码地址（见 translateAddressOf），
		// 再套 ptrtoint 会生成非法 IR（`ptrtoint i64 ... to i64`）——直接透传。
		if callee, ok := expr.Args[0].(*parser.CallExpr); ok {
			if prim, isMem := memNamespaceCallNIR(callee); isMem && prim == "addressOf" &&
				len(callee.Args) == 1 {
				if id, ok := callee.Args[0].(*parser.Identifier); ok {
					if _, isVar := t.varTypes[id.Value]; !isVar {
						if sym := t.resolveFuncCodeSymbol(id.Value); sym != "" {
							return t.translateExpr(fn, block, expr.Args[0]), true
						}
					}
				}
			}
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.PtrToIntInst{Result: vr, Ptr: p, Typ: "i64"})
		return vr, true

	// 原子原语（文档 01_语法/19_unsafe.md §5.4）：后端发射硬件原子指令。
	// add/sub 的返回语义是「更新后的新值」，cas 是「读到的旧值」——
	// 与 C 的 __atomic_*_fetch / __sync_val_compare_and_swap 一致。
	case "atomicLoad":
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.AtomicInst{Op: "load", Result: vr, Ptr: p})
		return vr, true

	case "atomicLoadAcquire":
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.AtomicInst{Op: "loadAcquire", Result: vr, Ptr: p})
		return vr, true

	case "atomicStoreRelease":
		if len(expr.Args) != 2 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		v := t.translateExpr(fn, block, expr.Args[1])
		block.AddInst(&nir.AtomicInst{Op: "storeRelease", Ptr: p, A: v})
		return &nir.ConstInt{Val: 0}, true

	case "atomicStore":
		if len(expr.Args) != 2 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		v := t.translateExpr(fn, block, expr.Args[1])
		block.AddInst(&nir.AtomicInst{Op: "store", Ptr: p, A: v})
		return &nir.ConstInt{Val: 0}, true

	case "atomicAdd", "atomicSub":
		if len(expr.Args) != 2 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		v := t.translateExpr(fn, block, expr.Args[1])
		op := "add"
		if len(expr.Args) == 2 && prim == "atomicSub" {
			op = "sub"
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.AtomicInst{Op: op, Result: vr, Ptr: p, A: v})
		return vr, true

	case "atomicCas":
		if len(expr.Args) != 3 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		oldV := t.translateExpr(fn, block, expr.Args[1])
		newV := t.translateExpr(fn, block, expr.Args[2])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.AtomicInst{Op: "cas", Result: vr, Ptr: p, A: oldV, B: newV})
		return vr, true

	case "atomicFence":
		if len(expr.Args) != 0 {
			return nil, false
		}
		// fence 不需要地址；Ptr 传 nil 表示无操作数。
		block.AddInst(&nir.AtomicInst{Op: "fence"})
		return &nir.ConstInt{Val: 0}, true

	case "call":
		// mem.call<R>(fnptr, a1, ..., an)（文档 19_unsafe.md §5.6）
		// fnptr 是裸代码地址（int）；参数按各自的平坦 LLVM 类型传递；
		// 返回类型由显式类型实参 R 给出。地址不匹配签名是未定义行为。
		if len(expr.Args) < 1 || len(expr.TypeArgs) != 1 {
			return nil, false
		}
		retType := t.nirTypeOfSource(expr.TypeArgs[0])
		if isPtrNIRType(retType) {
			// 裸指针返回值：按一个机器字（i8*）传回
			retType = "i8*"
		}
		// 地址：int → 函数指针 i8*（与 CallIndirectInst 的 FnPtr 形态一致）
		addr := t.translateExpr(fn, block, expr.Args[0])
		fnPtr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.IntToPtrInst{Result: fnPtr, IntVal: addr, Typ: "i8*"})
		var args []nir.Value
		var argTypes []string
		for _, argExpr := range expr.Args[1:] {
			av := t.translateExpr(fn, block, argExpr)
			args = append(args, av)
			// 指针实参按 i8* 传（一个机器字），其余按各自的标量类型。
			at := t.inferTypeFromExprWithContext(argExpr)
			ll := nirCallArgType(at)
			if strings.HasPrefix(ll, "ptr") || at == "ptr" || strings.HasPrefix(at, "ptr_") {
				ll = "i8*"
			}
			argTypes = append(argTypes, ll)
		}
		var retVR *nir.VirtualRegister
		if retType != "void" {
			retVR = &nir.VirtualRegister{ID: t.builder.NewVR()}
		}
		block.AddInst(&nir.CallIndirectInst{
			Result:   retVR,
			FnPtr:    fnPtr,
			Args:     args,
			RetType:  retType,
			ArgTypes: argTypes,
		})
		if retVR == nil {
			return &nir.ConstInt{Val: 0}, true
		}
		return retVR, true

	case "loadPtr":
		// 按机器字读指针（槽里存的是 i8*）：load i8*, ptr
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.LoadInst{Result: vr, Typ: "i8*", Ptr: p})
		return vr, true

	case "loadPtrInvariant":
		// 同 loadPtr，但声明「该地址在函数生命周期内内容不变」（区间静止，
		// MAL §3.7.4）。codegen 据此发 `!invariant.load`，LLVM 可把它提出
		// 热循环。**只能由知道物理语义的一方（运行时）使用**——编译器不猜。
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.LoadInst{Result: vr, Typ: "i8*", Ptr: p, Invariant: true})
		return vr, true

	case "loadI64Invariant":
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.LoadInst{Result: vr, Typ: "i64", Ptr: p, Invariant: true})
		return vr, true

	case "storePtr":
		// 按机器字写指针：store i8*, ptr
		if len(expr.Args) != 2 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		v := t.translateExpr(fn, block, expr.Args[1])
		block.AddInst(&nir.StoreInst{Val: v, Ptr: p})
		return &nir.ConstInt{Val: 0}, true

	case "stringFrom":
		// 从字节缓冲构造新字符串（文档 19_unsafe.md §5.2）。
		// 运行时 nsoar_string_from(p, n) 复制 n 字节并返回 rc=1 的新字符串；
		// 调用后缓冲可立即释放（已复制），因此这里不需要额外所有权处理。
		if len(expr.Args) != 2 {
			return nil, false
		}
		ptrVal := t.translateExpr(fn, block, expr.Args[0])
		lenVal := t.translateExpr(fn, block, expr.Args[1])
		if ptrVal == nil || lenVal == nil {
			return &nir.ConstInt{Val: 0}, true
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{
			Result:      vr,
			Func:        "nsoar_string_from",
			Args:        []nir.Value{ptrVal, lenVal},
			RetType:     "string",
			StringFresh: true,
		})
		t.stampLastCall(block)
		return vr, true

	case "allocString":
		// 分配一个长度为 n 的**未初始化**字符串，返回数据段指针（string 类型）。
		// 调用方知道最终长度、要直接写字节时用它，避免 stringFrom 的二次复制。
		if len(expr.Args) != 1 {
			return nil, false
		}
		n := t.translateExpr(fn, block, expr.Args[0])
		if n == nil {
			return &nir.ConstInt{Val: 0}, true
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{
			Result:  vr,
			Func:    "nsoar_string_alloc",
			Args:    []nir.Value{n},
			RetType: "string",
			// 分配的新字符串（拥有引用归调用方）。
			StringFresh: true,
		})
		t.stampLastCall(block)
		return vr, true

	case "alloc", "zeroed":
		if len(expr.Args) != 1 {
			return nil, false
		}
		n := t.translateExpr(fn, block, expr.Args[0])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{
			Result:  vr,
			Func:    "nsoar_mem_" + prim,
			Args:    []nir.Value{n},
			RetType: "i8*",
		})
		return vr, true

	case "free":
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		block.AddInst(&nir.CallInst{
			Func:    "nsoar_mem_free",
			Args:    []nir.Value{p},
			RetType: "void",
		})
		return &nir.ConstInt{Val: 0}, true

	case "realloc":
		if len(expr.Args) != 2 {
			return nil, false
		}
		p := t.translateExpr(fn, block, expr.Args[0])
		n := t.translateExpr(fn, block, expr.Args[1])
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{
			Result:  vr,
			Func:    "nsoar_mem_realloc",
			Args:    []nir.Value{p, n},
			RetType: "i8*",
		})
		return vr, true

	case "copy", "move":
		if len(expr.Args) != 3 {
			return nil, false
		}
		dst := t.translateExpr(fn, block, expr.Args[0])
		src := t.translateExpr(fn, block, expr.Args[1])
		n := t.translateExpr(fn, block, expr.Args[2])
		// 小常量长度内联成 load + store：mem.copy 是真实函数调用（约 29ns/次），
		// 在逐字节拼接的热循环（strlib.Join / Sprintf 形态，每元素一次 copy）
		// 里是主要开销。内联后既省调用又让 LLVM 合并相邻访问。
		// move 不内联：重叠语义只有 memmove 能保证（copy 是 memcpy，不重叠）。
		if prim == "copy" {
			if c, ok := n.(*nir.ConstInt); ok && c.Val >= 1 && c.Val <= 8 {
				t.emitSmallCopy(block, dst, src, int(c.Val))
				return &nir.ConstInt{Val: 0}, true
			}
		}
		block.AddInst(&nir.CallInst{
			Func:    "nsoar_mem_" + prim,
			Args:    []nir.Value{dst, src, n},
			RetType: "void",
		})
		return &nir.ConstInt{Val: 0}, true

	case "zero":
		if len(expr.Args) != 2 {
			return nil, false
		}
		dst := t.translateExpr(fn, block, expr.Args[0])
		n := t.translateExpr(fn, block, expr.Args[1])
		block.AddInst(&nir.CallInst{
			Func:    "nsoar_mem_zero",
			Args:    []nir.Value{dst, n},
			RetType: "void",
		})
		return &nir.ConstInt{Val: 0}, true
	}
	return nil, false
}

// memSizeOfNIR 按 NIR 类型串返回字节大小（mem.sizeOf 的编译期常量）。
// 布局约定与运行时/代码生成一致：
//   - 标量按位宽（bool 在 Nsoar 内部按 1 字节存）
//   - string / 数组 / Map / 指针 / 任务与通道句柄一律是 8 字节句柄
//   - 结构体：字段数 × 8（与 struct.new 分配 sizeof(字段数*8)、
//     StructGet/StructSet 的 i*8 偏移一致）
func (t *Translator) memSizeOfNIR(nirType string, depth int) int64 {
	switch nirType {
	case "i1", "i8", "u8":
		return 1
	case "i16", "u16":
		return 2
	case "i32", "u32", "f32":
		return 4
	case "i128", "u128":
		return 16
	}
	// 带载荷枚举（D337）：本体 = (1 + 最大变体字段数) × 8，
	// 不能按 structFields 的槽名总数算（那是所有变体槽名的并集）。
	if enumName := t.enumNameFromNIRType(nirType); enumName != "" {
		if n := t.enumBodySlots[enumName]; n > 0 {
			return int64(n) * 8
		}
	}
	// 结构体：字段数 × 8（递归深度保护，防未知类型反复查找）
	if depth < 4 {
		name := strings.TrimPrefix(nirType, "shared_")
		if fields, ok := t.structFields[name]; ok {
			n := len(fields)
			if n == 0 {
				return 8
			}
			return int64(n) * 8
		}
	}
	// i64/f64/string/数组/Map/指针/句柄：8 字节
	return 8
}

// resolveFuncCodeSymbol 把源码里的函数名解析成「有代码体的符号」，
// 供 mem.addressOf(函数) 取裸代码地址。返回 "" 表示不是（可链接的）函数。
//
// 与 resolveQualifiedFunc 的差别：这里**必须**拿到真实定义/声明的符号，
// 且不接受「退化成原名的猜测」——否则会把普通变量名当成函数、
// 生成未定义符号引用。
func (t *Translator) resolveFuncCodeSymbol(name string) string {
	if name == "" {
		return ""
	}
	try := func(cand string) string {
		if cand == "" {
			return ""
		}
		if fn := t.module.GetFunction(cand); fn != nil {
			return fn.Name
		}
		return ""
	}
	if s := try(name); s != "" {
		return s
	}
	if mapped := t.mapPackageAlias(name); mapped != name {
		if s := try(mapped); s != "" {
			return s
		}
	}
	if t.currentPkg != "" {
		if t.currentFile != "" && core.IsFilePrivateName(name) {
			if s := try(core.FilePrivateQualifiedName(t.currentPkg, t.currentFile, name)); s != "" {
				return s
			}
		}
		if s := try(t.currentPkg + "." + name); s != "" {
			return s
		}
	}
	for importPath := range t.loadedPkgs {
		if s := try(packageNameFromPath(importPath) + "." + name); s != "" {
			return s
		}
	}
	return ""
}

// translateAddressOf 生成「存储地址」（mem.addressOf）。
//
// 支持的左值形态（文档 01_语法/19_unsafe.md §5）：
//   - 变量           → ValAddrInst（该变量 alloca 的地址）
//   - obj.field      → 结构体字段：对象指针 + fieldIndex*8（结构体字段恒 8 字节）
//   - arr[i]         → 数组元素：nsoar_array_get(arr, i, 8)（复用边界检查与 panic）
//
// 其它形态（字面量、临时值、Map 元素）在编译期报错，不生成错误代码。
func (t *Translator) translateAddressOf(fn *nir.Function, block *nir.BasicBlock, arg parser.Expr) (nir.Value, bool) {
	switch a := arg.(type) {
	case *parser.Identifier:
		name := a.Value
		// 具名函数 / extern 声明优先判：取**代码地址**（不是闭包对象、不是栈槽）。
		// 这是 mem.call 的配套能力：`mem.call<int>(mem.ptrToInt(
		// mem.addressOf(f)), ...)` 直接把函数当裸代码地址用（文档 §5.6）。
		// 必须排在变量判定**之前**：`mem.addressOf(f)` 里的 f 不在 varTypes，
		// 若走到末尾的 ValAddrInst 分支会引用一个不存在的局部槽（实测会
		// 报 invalid cast i64→i64 / 静默给 0）。
		// 注意与「函数值」严格区分：`val g := f` 得到闭包对象，其地址是
		// 对象地址而非代码地址，不能喂给 mem.call。
		if _, isVar := t.varTypes[name]; !isVar {
			if resolved := t.resolveFuncCodeSymbol(name); resolved != "" {
				vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.PtrToIntInst{Result: vr,
					Ptr: &nir.FunctionRef{Name: resolved}, Typ: "i64"})
				return vr, true
			}
		}
		if alias, ok := t.varAliases[name]; ok {
			name = alias
		}
		if vt, ok := t.varTypes[name]; ok && strings.HasPrefix(vt, "__") && !strings.Contains(vt, ".") {
			if at, ok := t.varActualTypes[name]; ok {
				_ = at
			}
			name = vt
		}
		// 全局变量优先：包级 `val mut` 也会登记进 varTypes，但它没有 alloca
		// 槽（模块级符号本身就是地址）。必须先于「局部变量」判断，否则会退
		// 化成 ValAddrInst → codegen 找不到局部槽 → 取到值而非地址。
		if gi := t.lookupGlobal(name); gi != nil {
			if bin, ok := t.globalNIR[gi]; ok && bin != "" {
				vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
				block.AddInst(&nir.GlobalAddrInst{Result: vr, Name: bin, Typ: t.nirTypeOfCore(gi.Type)})
				return vr, true
			}
		}
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ValAddrInst{Result: vr, Name: name})
		return vr, true

	case *parser.InfixExpr:
		// obj.field：对象指针（结构体元素在 Nsoar 内部是一段 8 字节字段数组）
		// 加上字段偏移即可。`Type.Variant`（枚举成员）不是左值，明确拒绝。
		if a.Operator == "." {
			if leftID, ok := a.Left.(*parser.Identifier); ok {
				if _, isType := t.typeNames[leftID.Value]; isType {
					t.addError("mem.addressOf() 不能作用于枚举成员或类型名（需要左值）")
					return &nir.ConstInt{Val: 0}, true
				}
			}
			rightID, ok := a.Right.(*parser.Identifier)
			if !ok {
				t.addError("mem.addressOf() 目前只支持变量、结构体字段与数组元素")
				return &nir.ConstInt{Val: 0}, true
			}
			objType := t.inferTypeFromExprWithContext(a.Left)
			objType = strings.TrimPrefix(objType, "shared_")
			idx, ok := t.structFieldIndices[objType][rightID.Value]
			if !ok {
				t.addError(fmt.Sprintf("mem.addressOf() 无法定位字段 '%s'（'%s' 不是已知结构体）",
					rightID.Value, objType))
				return &nir.ConstInt{Val: 0}, true
			}
			base := t.translateExpr(fn, block, a.Left)
			return t.emitPtrOffsetInline(block, base, &nir.ConstInt{Val: int64(idx) * 8}), true
		}

	case *parser.IndexExpr:
		// arr[i]：数组/切片元素恒为 8 字节槽；复用 nsoar_array_get 的边界检查。
		recvType := t.inferTypeFromExprWithContext(a.Left)
		if !isArrayNIRType(recvType) {
			t.addError("mem.addressOf() 只支持数组元素取址（Map 元素与其它下标形态尚未支持）")
			return &nir.ConstInt{Val: 0}, true
		}
		arr := t.translateExpr(fn, block, a.Left)
		idx := t.translateExpr(fn, block, a.Index)
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.CallInst{
			Result:  vr,
			Func:    "nsoar_array_get_h",
			Args:    []nir.Value{arr, idx, &nir.ConstInt{Val: 8}},
			RetType: "i8*",
		})
		return vr, true
	}
	// 字面量 / 临时值 / 调用结果：没有稳定存储位置。
	t.addError("mem.addressOf() 目前只支持变量、结构体字段与数组元素")
	return &nir.ConstInt{Val: 0}, true
}

// ptrElemOf 解析指针方法接收者的元素类型（NIR 类型串）。
// `infix.Left` 可能本身就是 `cast<T>()` 调用——此时从该表达式推出来的类型是
// ptr_T，必须用它而不是外层传入的 recvNIR（那是 cast 之前的 ptr）。
func (t *Translator) ptrElemOf(left parser.Expr, fallback string) string {
	if left == nil {
		return fallback
	}
	if typ := t.inferTypeFromExprWithContext(left); isPtrNIRType(typ) {
		return typ
	}
	return fallback
}

// splitCastName 处理解析器把泛型类型实参并入方法名的形态（`cast<int8>`）。
// 语义层通常会先拆回基础名 + expr.TypeArgs，但**包体另行解析**的 AST 可能
// 仍是合并形态；不兜底就会被当成自由函数 `cast_int8()` 调用（D217）。
func splitCastName(name string, typeArgs []string) (string, []string) {
	if b, ta := parseGenericName(name); len(ta) > 0 {
		return b, ta
	}
	return name, typeArgs
}

// isMemNamespaceCall 由语义层定义同名函数；这里不复用（包不同）。

// 返回 (值, true) 表示已处理；false 表示不是指针方法（交回通用路径）。
func (t *Translator) translatePtrMethod(fn *nir.Function, block *nir.BasicBlock,
	expr *parser.CallExpr, rightName string, recvNIR string) (nir.Value, bool) {

	infix, ok := expr.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return nil, false
	}

	switch rightName {
	case "isNull":
		if len(expr.Args) != 0 {
			return nil, false
		}
		p := t.translateExpr(fn, block, infix.Left)
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.ICmpInst{
			Result: vr, Cond: "eq", LHS: p, RHS: &nir.ConstInt{Val: 0}, Typ: "ptr",
		})
		return vr, true

	case "offset":
		// 指针算术：按**字节**前进 n（可为负）。运行期就是一次整数加法。
		//
		// 必须内联成 ptrtoint + add + inttoptr（LLVM 会合并为单条 gep），
		// **不能**调用 nsoar_ptr_offset：那是一次真实函数调用，在逐字节
		// 拷贝/拼接的热循环里（strlib.Join / Sprintf 形态）实测慢 30%+。
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, infix.Left)
		n := t.translateExpr(fn, block, expr.Args[0])
		return t.emitPtrOffsetInline(block, p, n), true

	case "load":
		if len(expr.Args) != 0 {
			return nil, false
		}
		p := t.translateExpr(fn, block, infix.Left)
		// 读取宽度看**接收者表达式**的类型（`p.cast<uint8>()` 的接收者类型是
		// ptr_uint8，而 translatePtrMethod 拿到的 recvNIR 是 cast 之前的 ptr）。
		llType := ptrElemLLVM(ptrNIRElem(t.ptrElemOf(infix.Left, recvNIR)))
		vr := &nir.VirtualRegister{ID: t.builder.NewVR()}
		block.AddInst(&nir.LoadInst{Result: vr, Typ: llType, Ptr: p})
		return vr, true

	case "store":
		if len(expr.Args) != 1 {
			return nil, false
		}
		p := t.translateExpr(fn, block, infix.Left)
		v := t.translateExpr(fn, block, expr.Args[0])
		// 写入宽度由**指针的元素类型**决定（与 load 对称），不是由值的类型。
		// `ptr<byte>`/裸 `ptr` 是 1 字节宽：`p.store(0x48)` 只写 1 字节。
		// 此前直接用值类型 → 裸 ptr 上 store 整数写成 8 字节，越界覆盖缓冲区
		// 之后的堆内容（mem.alloc(5) 后 store 8 字节 → 堆损坏 0xc0000374）。
		// 值比元素类型宽时按低 sizeOf(elem) 字节截断（与 C 的指针写入一致）。
		elemLLVM := ptrElemLLVM(ptrNIRElem(t.ptrElemOf(infix.Left, recvNIR)))
		block.AddInst(&nir.StoreInst{Val: v, Ptr: p, Typ: elemLLVM})
		return &nir.ConstInt{Val: 0}, true // store 无值；调用处按语句丢弃

	case "cast":
		// 目标元素类型来自显式类型实参：p.cast<int64>()
		// 运行期指针是同一机器字，无需任何指令——元素类型只影响后续 load/store。
		if len(expr.Args) != 0 || len(expr.TypeArgs) != 1 {
			return nil, false
		}
		return t.translateExpr(fn, block, infix.Left), true
	}
	return nil, false
}

// emitPtrOffsetInline 生成「指针按字节前进 n」的纯指令序列（ptrtoint → add →
// inttoptr）。语义与运行时 nsoar_ptr_offset 完全相同，但 LLVM 能把它折叠成
// 单条 getelementptr（零调用开销）。指针算术在逐字节热循环里极常见。
func (t *Translator) emitPtrOffsetInline(block *nir.BasicBlock, p nir.Value, n nir.Value) nir.Value {
	if p == nil {
		return &nir.ConstInt{Val: 0}
	}
	base := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.PtrToIntInst{Result: base, Ptr: p, Typ: "i64"})
	sum := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.AddInst{Result: sum, LHS: base, RHS: n, Typ: "i64"})
	out := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.IntToPtrInst{Result: out, IntVal: sum, Typ: "i8*"})
	return out
}

// emitSmallCopy 把 mem.copy(dst, src, N)（N 为 1..8 的编译期常量）内联成
// 一次按 N 字节位宽的 load + store。不支持 N 之外的形态（含 0 与负）——
// 调用方只在常量 1..8 时使用。
func (t *Translator) emitSmallCopy(block *nir.BasicBlock, dst nir.Value, src nir.Value, n int) {
	typ := map[int]string{1: "i8", 2: "i16", 4: "i32", 8: "i64"}[n]
	if typ == "" {
		// 3/5/6/7 字节：拆成 1+2+4 的组合（最常见的 3 字节也无所谓：
		// 直接退回调用更快写，这里走组合）
		remain := n
		off := 0
		for _, sz := range []int{4, 2, 1} {
			for remain >= sz {
				t.emitSmallCopy(block, offsetOf(t, block, dst, off), offsetOf(t, block, src, off), sz)
				off += sz
				remain -= sz
			}
		}
		return
	}
	v := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.LoadInst{Result: v, Typ: typ, Ptr: src})
	block.AddInst(&nir.StoreInst{Val: v, Ptr: dst})
}

// offsetOf 生成基址 + off 的指针（off == 0 时原样返回，避免多余的 gep）。
func offsetOf(t *Translator, block *nir.BasicBlock, base nir.Value, off int) nir.Value {
	if off == 0 {
		return base
	}
	return t.emitPtrOffsetInline(block, base, &nir.ConstInt{Val: int64(off)})
}
