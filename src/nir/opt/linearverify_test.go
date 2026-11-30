package niropt

import (
	"Nsoar/nir"
	"testing"
)

func linearMod(decls []nir.ValDeclInst, ends []*nir.ScopeEndInst) *nir.Module {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	for i := range decls {
		d := decls[i]
		b.Instrs = append(b.Instrs, &d)
	}
	for _, se := range ends {
		b.Instrs = append(b.Instrs, se)
	}
	b.SetTerminator(&nir.ReturnInst{})
	return &nir.Module{Functions: []*nir.Function{fn}}
}

func TestLinearNIRValid(t *testing.T) {
	m := linearMod([]nir.ValDeclInst{
		{Name: "a", Linear: true, NeedsDrop: true},
		{Name: "b", Linear: true, ConsumedByMove: true},
		{Name: "c", Linear: true, NoRelease: true},
		{Name: "v", Linear: true, BorrowSlot: true},
	}, []*nir.ScopeEndInst{{Label: "fn_exit", Vars: []string{"a"}}})
	if vs := VerifyLinearOwnership(m); len(vs) != 0 {
		t.Fatalf("合法线性消费被误报: %v", vs)
	}
}

func TestLinearNIRUnconsumed(t *testing.T) {
	m := linearMod([]nir.ValDeclInst{{Name: "a", Linear: true}}, nil)
	if vs := VerifyLinearOwnership(m); len(vs) == 0 {
		t.Fatalf("未消费 Linear 未被拒绝")
	}
}

func TestLinearNIRMissingDropSlot(t *testing.T) {
	m := linearMod([]nir.ValDeclInst{{Name: "a", Linear: true, NeedsDrop: true}},
		[]*nir.ScopeEndInst{{Label: "fn_exit", Vars: []string{}}})
	if vs := VerifyLinearOwnership(m); len(vs) == 0 {
		t.Fatalf("NeedsDrop 无析构段未被拒绝")
	}
}

func TestLinearNIRBorrowWithDrop(t *testing.T) {
	m := linearMod([]nir.ValDeclInst{{Name: "a", Linear: true, BorrowSlot: true, NeedsDrop: true}}, nil)
	if vs := VerifyLinearOwnership(m); len(vs) == 0 {
		t.Fatalf("借用视图带析构段未被拒绝")
	}
}
