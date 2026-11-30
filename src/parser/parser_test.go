package parser

import (
	"Nsoar/lexer"
	"testing"
)

func parseHelper(input string) (*Program, int) {
	tokens := lexer.Tokenize(input, "test.nsr")
	program, diags := Parse(tokens, "test.nsr")
	return program, len(diags.Errors())
}

func TestParseValStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
val x := 10`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}
	if len(program.Stmts) != 1 {
		t.Fatalf("期望 1 条语句，得到 %d", len(program.Stmts))
	}

	valStmt, ok := program.Stmts[0].(*ValStmt)
	if !ok {
		t.Fatalf("期望 ValStmt，得到 %T", program.Stmts[0])
	}
	if valStmt.Names[0].Value != "x" {
		t.Errorf("变量名期望 'x'，得到 '%s'", valStmt.Names[0].Value)
	}
	if !valStmt.IsMut == false {
		t.Errorf("期望不可变 (val)，得到可变")
	}
}

func TestParseMutStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
val mut y := 20`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	mutStmt, ok := program.Stmts[0].(*ValStmt)
	if !ok {
		t.Fatalf("期望 ValStmt，得到 %T", program.Stmts[0])
	}
	if !mutStmt.IsMut {
		t.Errorf("期望可变 (mut)")
	}
}

func TestParseFnStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
fn add(x i64, y i64) : i64 {
	r> x + y
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	fnStmt, ok := program.Stmts[0].(*FnStmt)
	if !ok {
		t.Fatalf("期望 FnStmt，得到 %T", program.Stmts[0])
	}
	if fnStmt.Name.Value != "add" {
		t.Errorf("函数名期望 'add'，得到 '%s'", fnStmt.Name.Value)
	}
	if len(fnStmt.Params) != 2 {
		t.Errorf("期望 2 个参数，得到 %d", len(fnStmt.Params))
	}
	if len(fnStmt.ReturnTypes) == 0 || fnStmt.ReturnTypes[0].Value != "i64" {
		t.Errorf("返回类型期望 'i64'")
	}
}

func TestParseIfStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
if x > 0 {
	val y := 1
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	ifStmt, ok := program.Stmts[0].(*IfStmt)
	if !ok {
		t.Fatalf("期望 IfStmt，得到 %T", program.Stmts[0])
	}
	if ifStmt.Condition == nil {
		t.Errorf("条件表达式为空")
	}
	if ifStmt.Consequence == nil {
		t.Errorf("consequence 为空")
	}
}

func TestParseForStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
for val mut i := 0, i < 10, i = i + 1
{
	val x := i
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	forStmt, ok := program.Stmts[0].(*ForStmt)
	if !ok {
		t.Fatalf("期望 ForStmt，得到 %T", program.Stmts[0])
	}
	if forStmt.Init == nil {
		t.Errorf("init 为空")
	}
	if forStmt.Condition == nil {
		t.Errorf("condition 为空")
	}
	if forStmt.Update == nil {
		t.Errorf("update 为空")
	}
}

func TestParseSwitchStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
switch x {
case 1: { val a := 1 }
case 2: { val b := 2 }
default: { val c := 0 }
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	switchStmt, ok := program.Stmts[0].(*SwitchStmt)
	if !ok {
		t.Fatalf("期望 SwitchStmt，得到 %T", program.Stmts[0])
	}
	if len(switchStmt.Cases) != 2 {
		t.Errorf("期望 2 个 case，得到 %d", len(switchStmt.Cases))
	}
	if switchStmt.Default == nil {
		t.Errorf("default 分支为空")
	}
}

func TestParseStructStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
struct Point {
    x i64
    y i64
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	structStmt, ok := program.Stmts[0].(*StructStmt)
	if !ok {
		t.Fatalf("期望 StructStmt，得到 %T", program.Stmts[0])
	}
	if structStmt.Name.Value != "Point" {
		t.Errorf("结构体名期望 'Point'，得到 '%s'", structStmt.Name.Value)
	}
	if len(structStmt.Fields) != 2 {
		t.Errorf("期望 2 个字段，得到 %d", len(structStmt.Fields))
	}
}

func TestParseInterfaceStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
interface Drawable {
	fn draw()
	fn resize(factor f64)
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	ifaceStmt, ok := program.Stmts[0].(*InterfaceStmt)
	if !ok {
		t.Fatalf("期望 InterfaceStmt，得到 %T", program.Stmts[0])
	}
	if ifaceStmt.Name.Value != "Drawable" {
		t.Errorf("接口名期望 'Drawable'，得到 '%s'", ifaceStmt.Name.Value)
	}
	if len(ifaceStmt.Methods) != 2 {
		t.Errorf("期望 2 个方法，得到 %d", len(ifaceStmt.Methods))
	}
}

func TestParseTypeAlias(t *testing.T) {
	program, errCount := parseHelper(`package test
type MyInt i64`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	typeStmt, ok := program.Stmts[0].(*TypeAliasStmt)
	if !ok {
		t.Fatalf("期望 TypeAliasStmt，得到 %T", program.Stmts[0])
	}
	if typeStmt.Name.Value != "MyInt" {
		t.Errorf("别名期望 'MyInt'，得到 '%s'", typeStmt.Name.Value)
	}
	if typeStmt.Target.Value != "i64" {
		t.Errorf("目标类型期望 'i64'，得到 '%s'", typeStmt.Target.Value)
	}
}

func TestParseExpressionPrecedence(t *testing.T) {
	program, errCount := parseHelper(`package test
val x := 1 + 2 * 3`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	valStmt := program.Stmts[0].(*ValStmt)
	infix, ok := valStmt.Values[0].(*InfixExpr)
	if !ok {
		t.Fatalf("期望 InfixExpr，得到 %T", valStmt.Values[0])
	}
	// 1 + (2 * 3): 左边应该是 1，右边应该是 2 * 3
	if infix.Operator != "+" {
		t.Errorf("顶层操作符期望 '+'，得到 '%s'", infix.Operator)
	}
	_, rightIsMul := infix.Right.(*InfixExpr)
	if !rightIsMul {
		t.Errorf("右侧应该是乘法表达式")
	}
}

func TestParseImportStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
import "fmt"`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	if len(program.Imports) == 0 {
		t.Fatalf("期望至少 1 个导入")
	}
	importStmt := program.Imports[0]
	if importStmt.Path != "fmt" {
		t.Errorf("导入路径期望 'fmt'，得到 '%s'", importStmt.Path)
	}
}

func TestParseImportWithAlias(t *testing.T) {
	program, errCount := parseHelper(`package test
import f "fmt"`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	if len(program.Imports) == 0 {
		t.Fatalf("期望至少 1 个导入")
	}
	importStmt := program.Imports[0]
	if importStmt.Alias == nil || importStmt.Alias.Value != "f" {
		t.Errorf("别名期望 'f'")
	}
	if importStmt.Path != "fmt" {
		t.Errorf("导入路径期望 'fmt'，得到 '%s'", importStmt.Path)
	}
}

func TestParseImplStmt(t *testing.T) {
	tokens := lexer.Tokenize(`package test
impl Point {
	fn new(x int, y int) : Point {
		r> Point { x: x, y: y }
	}
	fn self get_x() : int {
		r> self.x
	}
}`, "test.nsr")
	program, diags := Parse(tokens, "test.nsr")
	if diags.HasErrors() {
		for _, d := range diags.Errors() {
			t.Errorf("  %s", d.String())
		}
		t.Fatalf("解析错误: %d 个错误", len(diags.Errors()))
	}

	implStmt, ok := program.Stmts[0].(*ImplStmt)
	if !ok {
		t.Fatalf("期望 ImplStmt，得到 %T", program.Stmts[0])
	}
	if implStmt.StructName.Value != "Point" {
		t.Errorf("结构体名期望 'Point'，得到 '%s'", implStmt.StructName.Value)
	}
	if len(implStmt.Methods) != 2 {
		t.Errorf("期望 2 个方法，得到 %d", len(implStmt.Methods))
	}
}

func TestParseMultiReturn(t *testing.T) {
	// 多返回值目前使用括号形式 (int, int) 暂不支持，先测试单返回值
	tokens := lexer.Tokenize(`package test
fn swap(a i64, b i64) : i64 {
	r> b
}`, "test.nsr")
	program, diags := Parse(tokens, "test.nsr")
	if diags.HasErrors() {
		for _, d := range diags.Errors() {
			t.Errorf("  %s", d.String())
		}
		t.Fatalf("解析错误: %d 个错误", len(diags.Errors()))
	}

	fnStmt, ok := program.Stmts[0].(*FnStmt)
	if !ok {
		t.Fatalf("期望 FnStmt，得到 %T", program.Stmts[0])
	}
	if len(fnStmt.Params) != 2 {
		t.Errorf("期望 2 个参数，得到 %d", len(fnStmt.Params))
	}
	if len(fnStmt.ReturnTypes) == 0 || fnStmt.ReturnTypes[0].Value != "i64" {
		t.Errorf("返回类型期望 'i64'")
	}
}

func TestParseForInStmt(t *testing.T) {
	program, errCount := parseHelper(`package test
for item in items {
	println(item)
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	forStmt, ok := program.Stmts[0].(*ForStmt)
	if !ok {
		t.Fatalf("期望 ForStmt，得到 %T", program.Stmts[0])
	}
	if forStmt.IterVar == nil || forStmt.IterVar.Value != "item" {
		t.Errorf("迭代变量期望 'item'")
	}
	if forStmt.IterExpr == nil {
		t.Errorf("迭代表达式为空")
	}
}

func TestParseCallExpr(t *testing.T) {
	program, errCount := parseHelper(`package test
println("hello")`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	exprStmt, ok := program.Stmts[0].(*ExprStmt)
	if !ok {
		t.Fatalf("期望 ExprStmt，得到 %T", program.Stmts[0])
	}
	callExpr, ok := exprStmt.Expr.(*CallExpr)
	if !ok {
		t.Fatalf("期望 CallExpr，得到 %T", exprStmt.Expr)
	}
	if len(callExpr.Args) != 1 {
		t.Errorf("期望 1 个参数，得到 %d", len(callExpr.Args))
	}
}

func TestParseIfExpression(t *testing.T) {
	program, errCount := parseHelper(`package test
val result := if x > 0 {
	y> "positive"
} else {
	y> "negative"
}`)

	if errCount > 0 {
		t.Fatalf("解析错误: %d 个错误", errCount)
	}

	valStmt, ok := program.Stmts[0].(*ValStmt)
	if !ok {
		t.Fatalf("期望 ValStmt，得到 %T", program.Stmts[0])
	}
	if len(valStmt.Values) == 0 {
		t.Fatalf("期望初始值")
	}
	_, ok = valStmt.Values[0].(*IfStmt)
	if !ok {
		t.Fatalf("期望 IfStmt，得到 %T", valStmt.Values[0])
	}
}

// TestNodeIDGlobalUnique 验证不同文件解析出的 NodeID 不冲突。
// MemoryMarkers 跨文件共享（主程序 + 所有 import 的包文件），
// 若 NodeID 按文件从 1 重新计数，包文件与主程序的 marker 会互相覆盖
// （表现为包内变量 drop 标记丢失、静默泄漏）。
func TestNodeIDGlobalUnique(t *testing.T) {
	prog1, _ := parseHelper(`package a
val x := 1`)
	prog2, _ := parseHelper(`package b
val y := 2`)

	if prog1.ID == prog2.ID {
		t.Errorf("两次独立解析的 Program.ID 冲突: %d（NodeID 应全局唯一）", prog1.ID)
	}
	if len(prog1.Stmts) == 0 || len(prog2.Stmts) == 0 {
		t.Fatalf("解析未产生语句")
	}
	if prog1.Stmts[0].GetID() == prog2.Stmts[0].GetID() {
		t.Errorf("两次独立解析的首个语句 ID 冲突: %d", prog1.Stmts[0].GetID())
	}
}
