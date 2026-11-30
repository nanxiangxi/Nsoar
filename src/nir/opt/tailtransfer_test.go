package niropt

import (
	"Nsoar/nir"
	"testing"
)

func tailTestModule(build func(fn *nir.Function, b *nir.BasicBlock)) *nir.Module {
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	build(fn, b)
	return &nir.Module{Functions: []*nir.Function{fn}}
}

func markerRef(b *nir.BasicBlock, id int, name string) *nir.VirtualRegister {
	vr := &nir.VirtualRegister{ID: id}
	b.Instrs = append(b.Instrs, &nir.ValRefInst{Result: vr, Name: name, Typ: "i64"})
	return vr
}

// TestTailTransferValidTail：push → transfer 同一 marker = 合法尾段裁剪。
func TestTailTransferValidTail(t *testing.T) {
	mod := tailTestModule(func(fn *nir.Function, b *nir.BasicBlock) {
		b.Instrs = append(b.Instrs, &nir.ScopeBeginInst{Label: "fn", RegionID: 1, MarkSlot: "m1"})
		vr := markerRef(b, 1, "m1")
		b.Instrs = append(b.Instrs, &nir.CallInst{Func: "nsoar_region_transfer",
			Args: []nir.Value{vr}, RetType: "void"})
		b.SetTerminator(&nir.ReturnInst{})
	})
	if vs := VerifyTailTransfers(mod); len(vs) != 0 {
		t.Fatalf("合法尾段移交被误报: %v", vs)
	}
}

// TestTailTransferNested：内层先移交、外层再移交 = 两个连续尾段，合法。
func TestTailTransferNested(t *testing.T) {
	mod := tailTestModule(func(fn *nir.Function, b *nir.BasicBlock) {
		b.Instrs = append(b.Instrs,
			&nir.ScopeBeginInst{Label: "fn", RegionID: 1, MarkSlot: "outer"},
			&nir.ScopeBeginInst{Label: "scope", RegionID: 2, MarkSlot: "inner"})
		inner := markerRef(b, 1, "inner")
		b.Instrs = append(b.Instrs, &nir.CallInst{Func: "nsoar_region_transfer",
			Args: []nir.Value{inner}, RetType: "void"})
		outer := markerRef(b, 2, "outer")
		b.Instrs = append(b.Instrs, &nir.CallInst{Func: "nsoar_region_transfer",
			Args: []nir.Value{outer}, RetType: "void"})
		b.SetTerminator(&nir.ReturnInst{})
	})
	if vs := VerifyTailTransfers(mod); len(vs) != 0 {
		t.Fatalf("嵌套尾段移交被误报: %v", vs)
	}
}

// TestTailTransferStaleMarker：移交一个从未 push / 已关闭的 marker → 拒绝。
func TestTailTransferStaleMarker(t *testing.T) {
	mod := tailTestModule(func(fn *nir.Function, b *nir.BasicBlock) {
		b.Instrs = append(b.Instrs, &nir.ScopeBeginInst{Label: "fn", RegionID: 1, MarkSlot: "m1"})
		m1 := markerRef(b, 1, "m1")
		b.Instrs = append(b.Instrs, &nir.CallInst{Func: "nsoar_region_transfer",
			Args: []nir.Value{m1}, RetType: "void"})
		stale := markerRef(b, 2, "m1") // 同一个名字已关闭
		b.Instrs = append(b.Instrs, &nir.CallInst{Func: "nsoar_region_transfer",
			Args: []nir.Value{stale}, RetType: "void"})
		b.SetTerminator(&nir.ReturnInst{})
	})
	if vs := VerifyTailTransfers(mod); len(vs) == 0 {
		t.Fatalf("过期 marker 未被拒绝")
	}
}

// TestTailTransferUnknownMarker：计算出来的 marker（非 mark 变量）→ 拒绝。
func TestTailTransferUnknownMarker(t *testing.T) {
	mod := tailTestModule(func(fn *nir.Function, b *nir.BasicBlock) {
		b.Instrs = append(b.Instrs, &nir.ScopeBeginInst{Label: "fn", RegionID: 1, MarkSlot: "m1"})
		bad := &nir.VirtualRegister{ID: 9}
		b.Instrs = append(b.Instrs, &nir.AddInst{Result: bad,
			LHS: &nir.ConstInt{Val: 1}, RHS: &nir.ConstInt{Val: 2}, Typ: "i64"})
		b.Instrs = append(b.Instrs, &nir.CallInst{Func: "nsoar_region_transfer",
			Args: []nir.Value{bad}, RetType: "void"})
		b.SetTerminator(&nir.ReturnInst{})
	})
	if vs := VerifyTailTransfers(mod); len(vs) == 0 {
		t.Fatalf("非作用域 marker 未被拒绝")
	}
}

// TestTailTransferReturnWithLiveMark：返回时仍有未关闭标记 → 拒绝。
func TestTailTransferReturnWithLiveMark(t *testing.T) {
	mod := tailTestModule(func(fn *nir.Function, b *nir.BasicBlock) {
		b.Instrs = append(b.Instrs, &nir.ScopeBeginInst{Label: "fn", RegionID: 1, MarkSlot: "m1"})
		b.SetTerminator(&nir.ReturnInst{})
	})
	if vs := VerifyTailTransfers(mod); len(vs) == 0 {
		t.Fatalf("返回时残留 region 标记未被拒绝")
	}
}
