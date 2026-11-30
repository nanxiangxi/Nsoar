package nirlower

import (
	"Nsoar/nir"
	"testing"
)

// BCE 结论必须随降级传递：ArrGetInst.BoundsProven → 调用指令同名字段。
func TestLowerArrGetKeepsBoundsProven(t *testing.T) {
	l := newValTestLowerer(nir.NewModule("t"))
	arr := &nir.VirtualRegister{ID: 1}
	get := &nir.ArrGetInst{Result: &nir.VirtualRegister{ID: 2}, Arr: arr,
		Index: &nir.ConstInt{Val: 0}, ElemType: "i64", BoundsProven: true, NullProven: true}
	out := l.lowerArrGet(get)
	if len(out) < 2 {
		t.Fatalf("instructions = %d", len(out))
	}
	c, ok := out[0].(*nir.CallInst)
	if !ok || !c.BoundsProven || !c.NullProven {
		t.Fatalf("call = %+v，BCE 结论丢失", out[0])
	}
}
