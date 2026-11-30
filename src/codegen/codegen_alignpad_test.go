package codegen

import (
	"Nsoar/nir"
	"testing"
)

// TestSimpleSelfRecursiveFn 锁定「前置对齐填充」的准入判定：
// 只有单参数、无局部槽、且**仅**调用自身的朴素自递归函数才享受
// 入口 ≡ 0x30 mod 64 的填充（见 Generate 中的性能说明）。
//
// 放宽这个判定曾让 trees 的 build/total（3 参数、有槽）也加填充，
// 固定 0x30 偏移不再是循环对齐 → trees 从 1.00 掉到 0.97。
func TestSimpleSelfRecursiveFn(t *testing.T) {
	self := func(name string, extra ...nir.Instruction) *nir.Function {
		insts := []nir.Instruction{
			&nir.CallInst{Func: name},
		}
		insts = append(insts, extra...)
		return &nir.Function{
			Name:   name,
			Params: []nir.Param{{Name: "n"}},
			Blocks: []*nir.BasicBlock{{ID: 0, Instrs: insts}},
		}
	}

	if !simpleSelfRecursiveFn(self("fib")) {
		t.Fatal("单参数、只调用自身的函数应为 true")
	}

	// 调用其它函数：prologue/循环形状不可预期。
	other := self("fib", &nir.CallInst{Func: "helper"})
	if simpleSelfRecursiveFn(other) {
		t.Fatal("调用了其它函数的自递归不应填充")
	}

	// 有局部槽（ValDecl）：prologue 长度不可预期。
	slot := self("fib", &nir.ValDeclInst{Name: "x", Typ: "i64"})
	if simpleSelfRecursiveFn(slot) {
		t.Fatal("有局部槽的自递归不应填充")
	}

	// 多参数：prologue 长度不同。
	multi := &nir.Function{
		Name:   "walk",
		Params: []nir.Param{{Name: "a"}, {Name: "b"}},
		Blocks: []*nir.BasicBlock{{ID: 0, Instrs: []nir.Instruction{
			&nir.CallInst{Func: "walk"},
		}}},
	}
	if simpleSelfRecursiveFn(multi) {
		t.Fatal("多参数自递归不应填充")
	}

	// 非递归：不填充。
	plain := &nir.Function{
		Name:   "plain",
		Params: []nir.Param{{Name: "n"}},
		Blocks: []*nir.BasicBlock{{ID: 0, Instrs: []nir.Instruction{
			&nir.CallInst{Func: "other"},
		}}},
	}
	if simpleSelfRecursiveFn(plain) {
		t.Fatal("非自递归函数不应填充")
	}
}
