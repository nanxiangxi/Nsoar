package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
)

// checkAssumeCall 识别并校验编译期契约 assume(cond)（08_array.md §3.1）。
//
// 未声明同名函数时按内建语句处理：一个 bool 表达式参数、无返回值；
// 语义层打 Assume 标记，翻译器只发射 AssumeInst（不生成运行期检查），
// 供边界/句柄的静态证明使用。条件为假是程序错误（行为未定义）。
func (a *Analyzer) checkAssumeCall(call *parser.CallExpr) bool {
	id, ok := call.Func.(*parser.Identifier)
	if !ok || id.Value != "assume" {
		return false
	}
	if a.st.Resolve("assume") != nil {
		return false // 用户同名函数优先
	}
	if len(call.Args) != 1 {
		a.diags.Error(call.GetPos(), "assume 需要 1 个条件参数：assume(cond)")
		for _, arg := range call.Args {
			a.analyzeExpr(arg)
		}
		return true
	}
	arg := call.Args[0]
	a.analyzeExpr(arg)
	t := InferExprType(arg, a.st)
	if t == nil || t.Kind != core.TypeBool {
		got := "未知"
		if t != nil {
			got = t.String()
		}
		a.diags.Error(arg.GetPos(), "assume 的条件必须是 bool，得到 '%s'", got)
	}
	if a.markers != nil {
		a.markers.MarkAssume(call.GetID())
	}
	return true
}
