package nirgen

import (
	"Nsoar/nir"
	"Nsoar/parser"
	"strings"
)

// ============================================================================
// 内建 Option<T> 构造器的翻译（D303）
//
// 语法（语义层已定）：Option.Some(v) / Option.None。
// 运行时表示：16 字节块 {ok @0, value @8}，由 `nsoar_option_alloc` 从
// Option 池分配（与 chan.recv 的池化释放配套，见 runtime/nsr/sched.nsr）。
//
// 元素类型来源：
//   - Option.Some(v)：实参 v 的类型；
//   - Option.None   ：上下文提示 t.optionElemHint（val 注解 / 函数返回类型 /
//     形参类型）。拿不到就退化成 i64——语义层已对 `val x := Option.None`
//     报过「无法推断」，这里只是兜底，不重复诊断。
// ============================================================================

// optionCtorName 若 expr 是 `Option.Some` / `Option.None` 形式，返回构造器名。
func optionCtorName(expr parser.Expr) (string, bool) {
	infix, ok := expr.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	left, ok := infix.Left.(*parser.Identifier)
	if !ok || left.Value != "Option" {
		return "", false
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok {
		return "", false
	}
	if right.Value != "Some" && right.Value != "None" {
		return "", false
	}
	return right.Value, true
}

// optionElemNIRType 把 `Option_xxx` 的元素后缀映射成 NIR 类型串。
//
// 注意返回的是 **NIR 类型名**（`i64` / `f64` / `i1` / `i8*`），不是 LLVM 名——
// 调用方会把它继续当作 NIR 类型串传给 coerceNumeric / StructSet。
// （与 builtinStructLayout 的「源码类型名」口径不同，别混用。）
func optionElemNIRType(optionTypeName string) string {
	elem := strings.TrimPrefix(optionTypeName, "Option_")
	switch elem {
	case "i64":
		return "i64"
	case "f64":
		return "f64"
	case "i1":
		return "i1"
	case "string":
		return "i8*"
	case "never":
		return "" // 占位：元素类型待定
	}
	// 结构体/枚举元素保留**规范 NIR 类型名**：其表示可能是指针（纯值
	// 结构体）或 64 位句柄（区域所有者，P2b）。压成 i8* 会让句柄值按
	// pointer 槽存储/读取。
	return elem
}

// translateOptionCtor 翻译 Option.Some(v) / Option.None。
// args 为实参列表（None 时为空）。
func (t *Translator) translateOptionCtor(fn *nir.Function, block *nir.BasicBlock,
	args []parser.Expr, ctor string) nir.Value {
	body := &nir.VirtualRegister{ID: t.builder.NewVR()}
	block.AddInst(&nir.CallInst{Result: body, Func: "nsoar_option_alloc", RetType: "i8*"})

	elemNir := t.optionElemHint
	if ctor == "Some" && len(args) == 1 {
		// Option.Some 实参位置的泛型枚举上下文推断（D381）：元素类型是泛型
		// 枚举（如 Option<Box<i64>>）时，实参 `Box.Wrap(9)` 需 hint 才能识别
		// 为构造而不是普通函数调用。用源码名 optionElemSrcHint（i8* 无实参信息）。
		// 无标注（如数组元素 `Option.Some(Box.Wrap(5))`）时，从变体载荷反解。
		srcHint := t.optionElemSrcHint
		if srcHint == "" {
			if ct, ok := t.enumCtorConcreteNIRType(args[0]); ok {
				srcHint = ct
			}
		}
		savedOptHint := t.enumInstanceHint
		if b, _, isGen := enumGenericHintFor(srcHint); isGen {
			if _, isTmpl := t.genericEnums[t.resolveGenericEnumBase(b)]; isTmpl {
				t.enumInstanceHint = srcHint
			}
		}
		val := t.translateExpr(fn, block, args[0])
		t.enumInstanceHint = savedOptHint
		block = t.consumeMergeBlock(block)
		from := t.inferTypeFromExprWithContext(args[0])
		// 构造类实参（枚举/泛型枚举）的源码推断可能只剩 `i8*`；用翻译期
		// 刚记录的 NIR 结果类型恢复真实表示（句柄/指针）。
		if (from == "" || from == "i8*") && t.lastValueNIRType != "" {
			from = t.lastValueNIRType
		}
		t.lastValueNIRType = ""
		if elemNir == "" {
			if from != "" && from != "void" {
				elemNir = from
			} else if srcHint != "" {
				elemNir = srcHint
			}
		}
		// Option<i128>/Option<u128>：Option 块固定 16 字节，装不下 128 位 →
		// 编译期拒绝（无注解时也得拦，否则生成 alloca void 等内部错误）。
		if nir.IsWideSlot(elemNir) {
			t.addError("Option元素类型不能是 128 位整数（Option 块固定 16 字节，装不下；直接 i128 运算或用错误元组）")
		}
		val = t.coerceNumeric(block, val, from, elemNir)
		// Option 块固定布局：[ok @0][value @8]（16 字节）。显式给 FieldOffset，
		// codegen 只认 FieldOffset（不再用 FieldIndex×8）。
		block.AddInst(&nir.StructSetInst{Obj: body, ObjType: "Option_internal", Field: "value", Val: val,
			FieldType: elemNir, FieldIndex: 1, FieldOffset: 8})
		block.AddInst(&nir.StructSetInst{Obj: body, ObjType: "Option_internal", Field: "ok",
			Val: &nir.ConstInt{Val: 1}, FieldType: "i1", FieldIndex: 0, FieldOffset: 0})
		return body
	}

	// Option.None：value 必须显式写 0（池块复用可能带着上一轮的残值）
	if elemNir == "" {
		elemNir = "i64"
	}
	block.AddInst(&nir.StructSetInst{Obj: body, ObjType: "Option_internal", Field: "value",
		Val: &nir.ConstInt{Val: 0}, FieldType: elemNir, FieldIndex: 1, FieldOffset: 8})
	block.AddInst(&nir.StructSetInst{Obj: body, ObjType: "Option_internal", Field: "ok",
		Val: &nir.ConstInt{Val: 0}, FieldType: "i1", FieldIndex: 0, FieldOffset: 0})
	return body
}
