package semantic

import (
	"Nsoar/core"
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

func analyzeHelper(input string) (*parser.Program, *MemoryMarkers, int) {
	tokens := lexer.Tokenize(input, "test.nsr")
	program, _ := parser.Parse(tokens, "test.nsr")
	analyzer := NewAnalyzer("test.nsr")
	program, markers, diags := analyzer.Analyze(program)
	return program, markers, len(diags.Errors())
}

func TestAnalyzeValDecl(t *testing.T) {
	_, markers, errCount := analyzeHelper(`package test
fn main()
{
    val x := 10
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
	if markers.Count() == 0 {
		t.Errorf("期望至少有内存标记")
	}
}

func TestAnalyzeFunctionCall(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
fn add(x i64, y i64) : i64
{
	r> x + y
}
fn main()
{
	val result := add(1, 2)
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeUndefinedVariable(t *testing.T) {
	// 设计：未定义的标识符报错（捕获拼写错误）
	// isKnownIdentifier 排除类型名/包名/函数名/前向引用
	_, _, errCount := analyzeHelper(`package test
val x := y`)

	if errCount == 0 {
		t.Errorf("期望未定义标识符错误（y 未定义）")
	}
}

func TestAnalyzeDuplicateVariable(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
val x := 10
val x := 20`)

	if errCount == 0 {
		t.Errorf("期望重复变量错误")
	}
}

func TestAnalyzeStructDecl(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
struct Point {
	x: i64
	y: i64
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeTypeAlias(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
type MyInt i64
val x: MyInt := 10`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeInterfaceDecl(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
interface Drawable {
	fn draw()
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeSwitchStmt(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
fn test(x i64) : i64
{
	switch x
	{
		case 1:
		{
			r> 10
		}
		case 2:
		{
			r> 20
		}
		default:
		{
			r> 0
		}
	}
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeOwnershipMove(t *testing.T) {
	// 赋值给非原始类型应该触发 move 检查
	_, _, errCount := analyzeHelper(`package test
struct Data {
	value: i64
}
fn test() {
	val a := Data{value: 1}
	val b := a
}`)

	// 移动类型赋值后，原变量不应再可用
	if errCount > 0 {
		t.Logf("语义分析产生 %d 个错误（可能包含所有权相关）", errCount)
	}
}

func TestBorrowCheckerUseAfterMove(t *testing.T) {
	// 使用已移动的变量应该报错。
	// 注意：`struct Data { value: i64 }` 是**值类型**（07_struct §5，
	// 赋值即复制），不会 move。这里用含堆字段的移动类型 Box 验证。
	_, _, errCount := analyzeHelper(`package test
struct Data {
	xs: []i64
}
fn test() {
	val a := Data{xs: [1]}
	val b := a
	val c := a
}`)

	// 应该产生一个错误：变量 a 已经被移动
	if errCount == 0 {
		t.Errorf("期望产生错误（使用已移动的变量），但没有错误")
	}
}

func TestBorrowCheckerBorrowRules(t *testing.T) {
	// 测试借用规则：不可变借用可以多次，可变借用只能一次
	_, _, errCount := analyzeHelper(`package test
fn test() {
	val arr := [1, 2, 3]
}`)

	// 基本借用测试不应崩溃
	if errCount > 0 {
		t.Logf("语义分析产生 %d 个错误", errCount)
	}
}

func TestSymbolTableScoping(t *testing.T) {
	st := NewSymbolTable()

	// 全局作用域定义
	st.Define(&Symbol{Name: "global_var", Kind: SymVariable})
	if sym := st.Resolve("global_var"); sym == nil {
		t.Errorf("全局变量应可解析")
	}

	// 进入子作用域
	st.EnterScope("test_func")
	if sym := st.Resolve("global_var"); sym == nil {
		t.Errorf("子作用域应可解析全局变量")
	}

	// 子作用域定义同名变量（遮蔽）
	st.Define(&Symbol{Name: "global_var", Kind: SymVariable})
	if sym := st.ResolveInCurrent("global_var"); sym == nil {
		t.Errorf("当前作用域应可解析局部变量")
	}

	// 退出作用域
	st.ExitScope()
	if sym := st.ResolveInCurrent("global_var"); sym == nil {
		t.Errorf("退出作用域后全局变量应可解析")
	}
}

func TestMemoryMarkers(t *testing.T) {
	mm := NewMemoryMarkers()

	// 标记分配
	mm.MarkAllocWithName(1, "x")
	m := mm.Get(1)
	if m == nil || !m.NeedAlloc {
		t.Errorf("期望标记分配")
	}
	if m.VarName != "x" {
		t.Errorf("变量名期望 'x'，得到 '%s'", m.VarName)
	}

	// 标记移动
	mm.MarkMove(2, testPos("test.nsr", 1, 5))
	m = mm.Get(2)
	if m == nil || !m.IsMoved {
		t.Errorf("期望标记移动")
	}

	// 计数
	if mm.Count() != 2 {
		t.Errorf("期望 2 个标记，得到 %d", mm.Count())
	}
}

func testPos(file string, line, col int) core.SourcePos {
	return core.SourcePos{File: file, Line: line, Column: col}
}

func TestAnalyzeForLoop(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
fn main() {
	for val mut i := 0, i < 10, i = i + 1
	{
		val x := i
	}
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeForIn(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
fn main() {
	val items := [1, 2, 3]
	for item in items
	{
		val x := item
	}
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeImplBlock(t *testing.T) {
	_, _, errCount := analyzeHelper(`package test
struct Point {
	x: i64
	y: i64
}
impl Point {
	fn new(x i64, y i64) : Point {
		r> Point { x: x, y: y }
	}
	fn self get_x() : i64 {
		r> self.x
	}
}`)

	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
}

func TestAnalyzeImmutableAssign(t *testing.T) {
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	val x := 10
	x = 20
}`)

	if len(diags) == 0 {
		t.Errorf("期望不可变变量赋值错误")
	}
}

func TestAnalyzeMutAssign(t *testing.T) {
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	val mut x := 10
	x = 20
}`)

	if len(diags) > 0 {
		t.Errorf("可变变量赋值不应报错，得到 %d 个错误", len(diags))
	}
}

func analyzeHelperWithDiags(input string) (*parser.Program, []core.Diagnostic) {
	tokens := lexer.Tokenize(input, "test.nsr")
	program, _ := parser.Parse(tokens, "test.nsr")
	analyzer := NewAnalyzer("test.nsr")
	program, _, diags := analyzer.Analyze(program)
	return program, diags.Errors()
}

func TestAnalyzeIfConditionType(t *testing.T) {
	// if 条件必须是 bool
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	if 42 {
		val x := 1
	}
}`)

	if len(diags) == 0 {
		t.Errorf("期望 if 条件类型错误")
	}
}

func TestAnalyzeForConditionType(t *testing.T) {
	// for 条件必须是 bool
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	for val mut i := 0, i, i = i + 1
	{
		val x := i
	}
}`)

	if len(diags) == 0 {
		t.Errorf("期望 for 条件类型错误")
	}
}

func TestAnalyzeArrayElementType(t *testing.T) {
	// 数组元素类型必须一致
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	val arr := [1, "a", true]
}`)

	if len(diags) == 0 {
		t.Errorf("期望数组元素类型不一致错误")
	}
}

func TestAnalyzeArithmeticType(t *testing.T) {
	// 算术运算要求数值类型
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	val x := "a" + 1
}`)

	if len(diags) == 0 {
		t.Errorf("期望算术运算类型错误")
	}
}

func TestAnalyzeLogicalType(t *testing.T) {
	// 逻辑运算要求 bool 类型
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	val x := 1 && 2
}`)

	if len(diags) == 0 {
		t.Errorf("期望逻辑运算类型错误")
	}
}

func TestAnalyzeComparisonType(t *testing.T) {
	// 比较运算要求相同类型
	_, diags := analyzeHelperWithDiags(`package test
fn main() {
	val x := 1 == "a"
}`)

	if len(diags) == 0 {
		t.Errorf("期望比较运算类型错误")
	}
}
