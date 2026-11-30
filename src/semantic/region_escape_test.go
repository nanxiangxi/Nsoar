package semantic

import (
	"Nsoar/parser"
	"testing"
)

// findValStmt 递归查找指定名字的 val 声明（函数体内的也算）。
func findValStmt(program *parser.Program, name string) *parser.ValStmt {
	var found *parser.ValStmt
	var walk func(s parser.Stmt)
	walk = func(s parser.Stmt) {
		if found != nil || s == nil {
			return
		}
		switch x := s.(type) {
		case *parser.ValStmt:
			for _, n := range x.Names {
				if n != nil && n.Value == name {
					found = x
					return
				}
			}
		case *parser.FnStmt:
			walk(x.Body)
		case *parser.BlockStmt:
			for _, ss := range x.Stmts {
				walk(ss)
			}
		case *parser.IfStmt:
			walk(x.Consequence)
			walk(x.Alternative)
		case *parser.ForStmt:
			walk(x.Body)
		}
	}
	for _, s := range program.Stmts {
		walk(s)
	}
	return found
}

// 数组作为 mut 实参传给被调方后，本体必须离开 arena（OwnOnHeap）。
//
// 为什么：被调方可能 push 扩容，新数据段若留在被调方的 region（它有自己的
// region_mark），返回时 `region_release` 回滚 → 调用方数组悬垂（实测自举
// semdiff 在 17-32 个元素跨扩容点时崩溃）。
//
// 线性所有权要求数据段唯一归属：要么 region 回收、要么 drop 释放，跨归属
// 边界必然出问题。这里的契约是「可能跨 scope 增长的数组不进 arena」。
func TestArrayArgEscapesArena(t *testing.T) {
	program, markers, errCount := analyzeHelper(`package test
fn inner(mut xs []string)
{
	xs.push("x")
}
fn outer()
{
	val mut a []string = []
	inner(a)
}`)
	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
	target := findValStmt(program, "a")
	if target == nil {
		t.Fatal("未找到变量 a 的声明")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("变量 a 没有内存标记")
	}
	if m.Ownership == OwnInRegion {
		t.Errorf("数组作为 mut 实参后仍标为 OwnInRegion（arena）——"+
			"被调方扩容会悬垂；期望 OwnOnHeap，实际 Ownership=%v", m.Ownership)
	}
}

// 同一 scope 内自用的数组仍应进 arena（性能契约不变）。
func TestArrayLocalStaysInArena(t *testing.T) {
	program, markers, errCount := analyzeHelper(`package test
fn main()
{
	val mut a []string = []
	a.push("x")
}`)
	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
	target := findValStmt(program, "a")
	if target == nil {
		t.Fatal("未找到变量 a 的声明")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("变量 a 没有内存标记")
	}
	if m.Ownership != OwnInRegion {
		t.Errorf("同作用域自用的数组应留在 arena（OwnInRegion），实际 Ownership=%v", m.Ownership)
	}
}

// 方法调用的 mut 实参同样必须离开 arena（effectName 还原为「类型.方法」）。
func TestArrayArgToMethodEscapesArena(t *testing.T) {
	program, markers, errCount := analyzeHelper(`package test
struct C
{
	x i64
}
impl C
{
	fn self mut fill(mut xs []string)
	{
		xs.push("x")
	}
}
fn outer()
{
	val mut c := C { x: 1 }
	val mut a []string = []
	c.fill(a)
}`)
	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
	target := findValStmt(program, "a")
	if target == nil {
		t.Fatal("未找到变量 a 的声明")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("变量 a 没有内存标记")
	}
	if m.Ownership == OwnInRegion {
		t.Errorf("方法 mut 实参后仍标为 OwnInRegion（arena）——被调方扩容会悬垂")
	}
}

// 含 Map 字段的局部结构体：本体在帧内（不 free），但字段必须释放
// （NeedDrop=true）——否则每个含 Map 的局部结构体都泄漏 Map header。
func TestStructWithMapFieldNeedsDrop(t *testing.T) {
	program, markers, errCount := analyzeHelper(`package test
struct C
{
	m map[string]i64
	x i64
}
fn f()
{
	val mut c := C { m: {}, x: 1 }
	c.m.set("a", 1)
}`)
	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
	target := findValStmt(program, "c")
	if target == nil {
		t.Fatal("未找到变量 c 的声明")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("变量 c 没有内存标记")
	}
	if !m.NeedDrop {
		t.Errorf("含 Map 字段的局部结构体必须 NeedDrop（释放字段），实际 Ownership=%v NeedDrop=false", m.Ownership)
	}
}

// 区域继承函数返回的含 Map 结构体：本体在 arena（不 free），字段必须释放。
func TestCalleeRegionStructWithMapNeedsDrop(t *testing.T) {
	program, markers, errCount := analyzeHelper(`package test
struct C
{
	m map[string]i64
}
fn make() : C
{
	r> C { m: {} }
}
fn f()
{
	val mut c := make()
	c.m.set("a", 1)
}`)
	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
	target := findValStmt(program, "c")
	if target == nil {
		t.Fatal("未找到变量 c 的声明")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("变量 c 没有内存标记")
	}
	if !m.NeedDrop {
		t.Errorf("区域继承返回的含 Map 结构体必须 NeedDrop（释放字段），实际 Ownership=%v", m.Ownership)
	}
}

func TestFuncLocalMarkerHasFuncName(t *testing.T) {
	program, markers, _ := analyzeHelper(`package test
fn f()
{
	val mut a []string = []
	a.push("x")
}`)
	// 找 f 的 body 里的 a
	var fn *parser.FnStmt
	for _, s := range program.Stmts {
		if f2, ok := s.(*parser.FnStmt); ok && f2.Name != nil && f2.Name.Value == "f" {
			fn = f2
		}
	}
	if fn == nil || fn.Body == nil {
		t.Fatal("未找到 f")
	}
	var target *parser.ValStmt
	for _, s := range fn.Body.Stmts {
		if vs, ok := s.(*parser.ValStmt); ok {
			target = vs
		}
	}
	if target == nil {
		t.Fatal("未找到 a")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("a 无 marker")
	}
	t.Logf("f.a: VarName=%q FuncName=%q Ownership=%v", m.VarName, m.FuncName, m.Ownership)
	if m.FuncName == "" {
		t.Error("函数内局部变量的 marker 必须有 FuncName（否则注入器不生成 drop）")
	}
}

func TestMultiValMarkerHasFuncName(t *testing.T) {
	program, markers, errCount := analyzeHelper(`package test
fn pair() : (i64, i64)
{
	r> 1, 2
}
fn f()
{
	val mut a, b := pair()
	a = a + b
}`)
	if errCount > 0 {
		t.Fatalf("错误: %d", errCount)
	}
	var fn *parser.FnStmt
	for _, s := range program.Stmts {
		if f2, ok := s.(*parser.FnStmt); ok && f2.Name != nil && f2.Name.Value == "f" {
			fn = f2
		}
	}
	var target *parser.ValStmt
	for _, s := range fn.Body.Stmts {
		if vs, ok := s.(*parser.ValStmt); ok {
			target = vs
		}
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("a 无 marker")
	}
	t.Logf("multi.a: VarName=%q FuncName=%q Ownership=%v", m.VarName, m.FuncName, m.Ownership)
	if m.FuncName == "" {
		t.Error("多值解包的局部变量 marker 必须有 FuncName")
	}
}
