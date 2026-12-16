package nir

import "testing"

// ============================================================================
// VRTypeMap 静态类型推导（08_并发生命周期模型 §4.3）
//
// 帧槽按 i64 存值，恢复时必须按原类型还原。此前类型靠 codegen 发射时的
// 副作用记录，状态机变换后新建/克隆的指令可能漏掉 → 把 i8* 当 i64 用，
// 生成非法 IR。本表从指令自身字段静态推导，与发射顺序无关。
// ============================================================================

func TestVRTypeMapPointerResults(t *testing.T) {
	fn := NewFunction("f", "i64")
	b := fn.NewBlock("entry")
	// 数组元素是结构体指针（ElemType = i8*）
	arr := &VirtualRegister{ID: 1}
	idx := &VirtualRegister{ID: 2}
	b.AddInst(&ArrGetInst{Result: arr, Arr: &ConstInt{Val: 0}, Index: idx, ElemType: "i8*"})
	// 结构体字段是数组（FieldType = string → i8*）
	fld := &VirtualRegister{ID: 3}
	b.AddInst(&StructGetInst{Result: fld, Obj: arr, Field: "payload", FieldType: "string", FieldIndex: 1})

	m := BuildVRTypeMap(fn)
	if got := m[1]; got != "i8*" {
		t.Errorf("ArrGet(ElemType=i8*) 应为 i8*，得到 %q", got)
	}
	if got := m[3]; got != "i8*" {
		t.Errorf("StructGet(FieldType=string) 应为 i8*，得到 %q", got)
	}
}

func TestVRTypeMapScalarsAndCalls(t *testing.T) {
	fn := NewFunction("f", "i64")
	b := fn.NewBlock("entry")
	n1 := &VirtualRegister{ID: 10}
	n2 := &VirtualRegister{ID: 11}
	c1 := &VirtualRegister{ID: 12}
	c2 := &VirtualRegister{ID: 13}
	b.AddInst(&ArrLenInst{Result: n1, Arr: &ConstInt{Val: 0}})
	b.AddInst(&AddInst{Result: n2, LHS: n1, RHS: &ConstInt{Val: 1}, Typ: "i64"})
	b.AddInst(&CallInst{Result: c1, Func: "g", RetType: "string"})
	b.AddInst(&CallInst{Result: c2, Func: "h", RetType: "f64"})

	m := BuildVRTypeMap(fn)
	for id, want := range map[int]string{10: "i64", 11: "i64", 12: "i8*", 13: "double"} {
		if got := m[id]; got != want {
			t.Errorf("VR %d 应为 %q，得到 %q", id, want, got)
		}
	}
}

func TestVRTypeMapCoversEverySpilledVR(t *testing.T) {
	// 状态机里每个进入帧槽的 VR 都必须有类型——缺失就是非法 IR 的源头。
	fn := NewFunction("f", "i64")
	b := fn.NewBlock("entry")
	obj := &VirtualRegister{ID: 20}
	arr := &VirtualRegister{ID: 21}
	lenVR := &VirtualRegister{ID: 22}
	b.AddInst(&ArrGetInst{Result: obj, Arr: &ConstInt{Val: 0}, Index: &ConstInt{Val: 0}, ElemType: "i8*"})
	b.AddInst(&StructGetInst{Result: arr, Obj: obj, Field: "payload", FieldType: "string", FieldIndex: 1})
	b.AddInst(&ArrLenInst{Result: lenVR, Arr: arr})
	b.SetTerminator(&ReturnInst{Val: lenVR})

	fn.FrameSpill = map[int]bool{20: true, 21: true, 22: true}
	m := BuildVRTypeMap(fn)
	for id := range fn.FrameSpill {
		if m[id] == "" {
			t.Errorf("帧槽 VR %d 缺少类型（会生成非法 IR）", id)
		}
	}
}
