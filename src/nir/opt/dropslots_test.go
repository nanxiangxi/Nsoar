package niropt

import (
	"Nsoar/nir"
	"testing"
)

func dropTestModule(decls []nir.ValDeclInst, ends []*nir.ScopeEndInst, drops []*nir.DropInst) *nir.Module {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	for i := range decls {
		d := decls[i]
		b.Instrs = append(b.Instrs, &d)
	}
	for _, se := range ends {
		b.Instrs = append(b.Instrs, se)
	}
	for _, d := range drops {
		b.Instrs = append(b.Instrs, d)
	}
	b.SetTerminator(&nir.ReturnInst{})
	return &nir.Module{Functions: []*nir.Function{fn}}
}

// TestDropPlanValid：slot 表合法（已声明、无重复、有 DeclOrder）。
func TestDropPlanValid(t *testing.T) {
	m := dropTestModule([]nir.ValDeclInst{
		{Name: "a", DeclOrder: 1},
		{Name: "b", DeclOrder: 2},
	}, []*nir.ScopeEndInst{
		{Label: "fn_exit", Vars: []string{"a", "b"}},
	}, nil)
	if vs := VerifyScopeDropPlan(m); len(vs) != 0 {
		t.Fatalf("合法 slot 表被误报: %v", vs)
	}
}

// TestDropPlanUndeclared：登记未声明 slot → 拒绝。
func TestDropPlanUndeclared(t *testing.T) {
	m := dropTestModule([]nir.ValDeclInst{{Name: "a", DeclOrder: 1}},
		[]*nir.ScopeEndInst{{Label: "fn_exit", Vars: []string{"a", "ghost"}}}, nil)
	if vs := VerifyScopeDropPlan(m); len(vs) == 0 {
		t.Fatalf("未声明 slot 未被拒绝")
	}
}

// TestDropPlanDuplicate：同一 ScopeEnd 重复登记 slot → 拒绝。
func TestDropPlanDuplicate(t *testing.T) {
	m := dropTestModule([]nir.ValDeclInst{{Name: "a", DeclOrder: 1}},
		[]*nir.ScopeEndInst{{Label: "fn_exit", Vars: []string{"a", "a"}}}, nil)
	if vs := VerifyScopeDropPlan(m); len(vs) == 0 {
		t.Fatalf("重复 slot 未被拒绝")
	}
}

// TestDropPlanMissingOrder：slot 缺少词法声明序号 → 拒绝。
func TestDropPlanMissingOrder(t *testing.T) {
	m := dropTestModule([]nir.ValDeclInst{{Name: "a"}},
		[]*nir.ScopeEndInst{{Label: "fn_exit", Vars: []string{"a"}}}, nil)
	if vs := VerifyScopeDropPlan(m); len(vs) == 0 {
		t.Fatalf("缺少 DeclOrder 未被拒绝")
	}
}

// TestInjectedDropsReverse：注入后的 DropInst 段必须是逆注册序。
func TestInjectedDropsReverse(t *testing.T) {
	decls := []nir.ValDeclInst{
		{Name: "a", DeclOrder: 1},
		{Name: "b", DeclOrder: 2},
	}
	good := dropTestModule(decls, nil, []*nir.DropInst{
		{VarName: "b"}, {VarName: "a"},
	})
	if vs := VerifyInjectedDrops(good); len(vs) != 0 {
		t.Fatalf("逆序析构被误报: %v", vs)
	}
	bad := dropTestModule(decls, nil, []*nir.DropInst{
		{VarName: "a"}, {VarName: "b"},
	})
	if vs := VerifyInjectedDrops(bad); len(vs) == 0 {
		t.Fatalf("正序析构未被拒绝")
	}
}

// TestInjectedDropsDuplicate：同一析构段内重复 slot → 拒绝（双放）。
func TestInjectedDropsDuplicate(t *testing.T) {
	m := dropTestModule([]nir.ValDeclInst{{Name: "a", DeclOrder: 1}}, nil,
		[]*nir.DropInst{{VarName: "a"}, {VarName: "a"}})
	if vs := VerifyInjectedDrops(m); len(vs) == 0 {
		t.Fatalf("析构段重复 slot 未被拒绝")
	}
}
