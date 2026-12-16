package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
)

// ============================================================================
// 内建 Option<T> 的构造器（D303）
//
// 语法（按语言既有风格选定）：
//
//	Option.Some(v)   产出 Option<typeof v>
//	Option.None      产出 Option<T>，T 由上下文（标注 / 返回类型 / 形参类型）决定
//
// 为什么是「命名空间 + 成员」而不是别处：
//   - `chan.new(cap)` 已经确立了「内建命名空间 . 成员 → 大写内建类型」的写法
//     （`chan.new` → `Chan<T>`）。Option 是同一族内建泛型，`Option.Some` 与之对齐。
//   - 与枚举选项 `Direction.Up` 同形（限定名访问），不需要新造语法类别。
//   - 比 `Option<int>.Some(v)` 少一层类型实参：元素类型本来就该由上下文/实参
//     推断，写两遍没有信息量。
//
// 运行时表示：16 字节块 {ok bool @0, value T @8}，本体恒在堆
// （core.NewOptionType 置 HeapBody），由运行时 Option 池分配/回收。
//
// `Option.None` 的类型：语义层先给 Option<Never> 这个**占位**类型（表示
// 「元素类型待定」），由 isTypeCompatible 允许它匹配任意 Option<X>；
// 真正的元素类型在 nir/gen 侧按上下文（val 注解 / 函数返回类型 / 形参类型）
// 解析——那里本来就有「字面量按声明类型解释」的机制。
// ============================================================================

// optionNamespaceName 内建 Option 构造命名空间的名字。
const optionNamespaceName = "Option"

// optionCtorOf 若 expr 是 `Option.Some` / `Option.None` 形式，返回构造器名。
func optionCtorOf(expr parser.Expr) (string, bool) {
	infix, ok := expr.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	left, ok := infix.Left.(*parser.Identifier)
	if !ok || left.Value != optionNamespaceName {
		return "", false
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok {
		return "", false
	}
	switch right.Value {
	case "Some", "None":
		return right.Value, true
	}
	return "", false
}

// optionNoneType 返回 Option.None 的占位类型 Option<Never>。
func optionNoneType() *core.Type {
	return core.NewOptionType(core.NeverType)
}

// isOptionPlaceholderType 判断是否为 Option.None 的占位类型（元素类型待定）。
func isOptionPlaceholderType(t *core.Type) bool {
	return t != nil && t.Kind == core.TypeStruct && t.Name == "Option_never"
}

// isOptionType 判断是否为任意 Option<T>（含占位）。
func isOptionType(t *core.Type) bool {
	return t != nil && t.Kind == core.TypeStruct && len(t.Name) > 7 &&
		t.Name[:7] == "Option_"
}

// checkOptionCtorCall 分析一次 `Option.Some(...)` / `Option.None` 调用。
// 返回 true 表示已按内建构造器处理完毕（调用方不再走普通函数解析）。
func (a *Analyzer) checkOptionCtorCall(call *parser.CallExpr) bool {
	ctor, ok := optionCtorOf(call.Func)
	if !ok {
		return false
	}
	switch ctor {
	case "Some":
		if len(call.Args) != 1 {
			a.diags.Error(call.GetPos(), "Option.Some 需要 1 个值参数")
			return true
		}
		a.analyzeExpr(call.Args[0])
		// Option 本体持有载荷所有权（与枚举载荷一致）：移动类型实参按
		// 「移动」处理，源变量作用域结束不再释放。漏掉时源与 Option 两侧
		// 都持有同一句柄 → Option 进入容器后源先释放，容器读到悬垂值。
		if id, ok := call.Args[0].(*parser.Identifier); ok {
			if t := InferExprType(call.Args[0], a.st); t != nil && a.isMoveType(t) {
				a.bc.MoveVariableWithReason(id.Value, id.GetID(), id.GetPos(),
					"作为 Option 载荷转移所有权")
			}
		}
	case "None":
		if len(call.Args) != 0 {
			a.diags.Error(call.GetPos(), "Option.None 不带参数（直接写 Option.None）")
			return true
		}
	}
	return true
}

// analyzeOptionCtorValue 分析**非调用**位置的内建构造器写法。
// 只有 `Option.None` 是值；`Option.Some` 必须被调用。
func (a *Analyzer) analyzeOptionCtorValue(expr *parser.InfixExpr) bool {
	ctor, ok := optionCtorOf(expr)
	if !ok {
		return false
	}
	if ctor == "Some" {
		a.diags.Error(expr.GetPos(), "Option.Some 是构造器，必须调用（Option.Some(v)）")
	}
	return true
}
