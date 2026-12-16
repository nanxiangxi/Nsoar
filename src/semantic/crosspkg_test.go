package semantic

import (
	"Nsoar/lexer"
	"Nsoar/module"
	"Nsoar/parser"
	"os"
	"testing"
)

// 跨包调用返回值必须能推断出类型（`val ck := semantic.NewChecker(...)`），
// 否则 valType 退化成 I64、DropType 成标量 → 结构体字段永远不释放。
func TestCrossPkgCallReturnType(t *testing.T) {
	const f = "../../src-nsoar/tests/semdiff_arena/main.nsr"
	src, err := os.ReadFile(f)
	if err != nil {
		t.Skipf("读取失败: %v", err)
	}
	toks := lexer.Tokenize(string(src), f)
	prog, pdiags := parser.Parse(toks, f)
	if pdiags != nil && len(pdiags.Errors()) > 0 {
		t.Fatalf("解析错误: %d", len(pdiags.Errors()))
	}
	a := NewAnalyzer(f)
	a.SetPackageLoader(module.NewStandaloneLoader(f, module.LoaderOptions{}))
	a.Analyze(prog)
	sym := a.st.Resolve("semantic.NewChecker")
	if sym == nil {
		t.Fatal("符号 semantic.NewChecker 未发布到主符号表")
	}
	if sym.Type == nil {
		t.Fatal("semantic.NewChecker 没有类型")
	}
	t.Logf("类型 kind=%v", sym.Type.Kind)
	if sym.Type.ReturnType == nil {
		t.Fatal("semantic.NewChecker 的返回类型为空")
	}
	t.Logf("返回类型: %s", sym.Type.ReturnType.String())
}

// ck 的最终 marker：跨包返回的 Checker 含 Map 字段，NeedDrop 必须为 true。
func TestCrossPkgCkMarker(t *testing.T) {
	const f = "../../src-nsoar/tests/semdiff_arena/main.nsr"
	src, err := os.ReadFile(f)
	if err != nil {
		t.Skipf("读取失败: %v", err)
	}
	toks := lexer.Tokenize(string(src), f)
	prog, pdiags := parser.Parse(toks, f)
	if pdiags != nil && len(pdiags.Errors()) > 0 {
		t.Fatalf("解析错误: %d", len(pdiags.Errors()))
	}
	a := NewAnalyzer(f)
	a.SetPackageLoader(module.NewStandaloneLoader(f, module.LoaderOptions{}))
	_, markers, _ := a.Analyze(prog)
	target := findValStmt(prog, "ck")
	if target == nil {
		t.Fatal("未找到 ck 的声明")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("ck 没有内存标记")
	}
	t.Logf("ck: Ownership=%v NeedDrop=%v DropType=%v", m.Ownership, m.NeedDrop, m.DropType)
	if !m.NeedDrop {
		t.Errorf("跨包返回的 Checker（含 Map 字段）必须 NeedDrop")
	}
}

// ParseArena 返回的 Ast：区域继承，但含 nodes 数组本体（静态）→ 必须 release。
func TestParseArenaAstMarker(t *testing.T) {
	const f = "../../src-nsoar/tests/semdiff_arena/main.nsr"
	src, err := os.ReadFile(f)
	if err != nil {
		t.Skipf("读取失败: %v", err)
	}
	toks := lexer.Tokenize(string(src), f)
	prog, _ := parser.Parse(toks, f)
	a := NewAnalyzer(f)
	a.SetPackageLoader(module.NewStandaloneLoader(f, module.LoaderOptions{}))
	_, markers, _ := a.Analyze(prog)
	target := findValStmt(prog, "ast")
	if target == nil {
		t.Skip("未找到 ast 声明（可能是多值解包形式）")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("ast 没有内存标记")
	}
	t.Logf("ast: Ownership=%v NeedDrop=%v Reason=%v VarName=%q FuncName=%q Moved=%v Captured=%v", m.Ownership, m.NeedDrop, m.DropReason, m.VarName, m.FuncName, m.IsMoved, m.Captured)
	if m.Ownership == OwnInCalleeRegion && !m.NeedDrop {
		t.Errorf("区域继承的 Ast 含数组本体，必须 NeedDrop")
	}
}

func TestDumpAstMarkers(t *testing.T) {
	const f = "../../src-nsoar/tests/semdiff_arena/main.nsr"
	src, err := os.ReadFile(f)
	if err != nil {
		t.Skipf("读取失败: %v", err)
	}
	toks := lexer.Tokenize(string(src), f)
	prog, _ := parser.Parse(toks, f)
	a := NewAnalyzer(f)
	a.SetPackageLoader(module.NewStandaloneLoader(f, module.LoaderOptions{}))
	_, markers, _ := a.Analyze(prog)
	for _, m := range markers.All() {
		if m.VarName == "ast" {
			t.Logf("marker: VarName=%q FuncName=%q Ownership=%v NeedDrop=%v Reason=%v", m.VarName, m.FuncName, m.Ownership, m.NeedDrop, m.DropReason)
		}
	}
}

func TestArenaErrorsAstMarker(t *testing.T) {
	const f = "../../src-nsoar/tests/semdiff_arena/main.nsr"
	src, err := os.ReadFile(f)
	if err != nil {
		t.Skipf("读取失败: %v", err)
	}
	toks := lexer.Tokenize(string(src), f)
	prog, _ := parser.Parse(toks, f)
	a := NewAnalyzer(f)
	a.SetPackageLoader(module.NewStandaloneLoader(f, module.LoaderOptions{}))
	_, markers, _ := a.Analyze(prog)
	// 只找 arenaErrors 函数体里的 ast
	var fn *parser.FnStmt
	for _, s := range prog.Stmts {
		if f2, ok := s.(*parser.FnStmt); ok && f2.Name != nil && f2.Name.Value == "arenaErrors" {
			fn = f2
			break
		}
	}
	if fn == nil || fn.Body == nil {
		t.Fatal("未找到 arenaErrors")
	}
	var walk func(ss parser.Stmt) *parser.ValStmt
	walk = func(ss parser.Stmt) *parser.ValStmt {
		switch x := ss.(type) {
		case *parser.ValStmt:
			for _, n := range x.Names {
				if n != nil && n.Value == "ast" {
					return x
				}
			}
		case *parser.BlockStmt:
			for _, c := range x.Stmts {
				if r := walk(c); r != nil {
					return r
				}
			}
		}
		return nil
	}
	target := walk(fn.Body)
	if target == nil {
		t.Fatal("arenaErrors 内未找到 ast")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("ast 无 marker")
	}
	t.Logf("arenaErrors.ast: FuncName=%q Ownership=%v NeedDrop=%v", m.FuncName, m.Ownership, m.NeedDrop)
}
