package semantic

import (
	"Nsoar/core"
	"testing"
)

// §8 D3：结构化描述的唯一构建入口（旧的 desc 字符串已删除）。
func TestStructuredDropType(t *testing.T) {
	arrI32 := &core.Type{Kind: core.TypeArray, ElemType: core.I32Type}
	mapStrStrArr := &core.Type{
		Kind: core.TypeMap, KeyType: core.StringType,
		ValueType: &core.Type{Kind: core.TypeArray, ElemType: core.StringType},
	}
	simple := &core.Type{
		Kind: core.TypeStruct, Name: "Simple",
		Fields: []core.StructField{
			{Name: "x", Type: core.I64Type},
			{Name: "name", Type: core.StringType},
		},
	}
	recursive := &core.Type{Kind: core.TypeStruct, Name: "Node"}
	recursive.Fields = []core.StructField{{Name: "next", Type: recursive}, {Name: "v", Type: core.I64Type}}

	payloadEnum := &core.Type{
		Kind: core.TypeEnum, Name: "E",
		Variants: []core.EnumVariant{
			{Name: "A", Index: 0, Fields: []core.StructField{{Name: "x", Type: core.I64Type}}},
			{Name: "B", Index: 1, Fields: []core.StructField{{Name: "s", Type: core.StringType}}},
		},
	}
	userDrop := &core.Type{
		Kind: core.TypeStruct, Name: "H",
		Fields: []core.StructField{{Name: "x", Type: core.I64Type}},
	}

	// 标量/宽标量
	if a := NewAnalyzer("t"); a.dropTypeOf(core.I64Type).Kind != core.DescScalar {
		t.Fatal("i64 应为惰性标量")
	}
	if a := NewAnalyzer("t"); a.dropTypeOf(core.StringType).Kind != core.DescString {
		t.Fatal("string 应为 DescString")
	}
	if a := NewAnalyzer("t"); a.dropTypeOf(core.I128Type).Kind != core.DescWide {
		t.Fatal("i128 应为 DescWide")
	}

	// 窄数组元素：i32 → DescScalar4
	if a := NewAnalyzer("t"); func() bool {
		dt := a.dropTypeOf(arrI32)
		return dt.Kind == core.DescArray && dt.Elem != nil && dt.Elem.Kind == core.DescScalar4
	}() == false {
		t.Fatal("[]i32 元素应为 DescScalar4")
	}

	// map[string][]string
	a := NewAnalyzer("t")
	m := a.dropTypeOf(mapStrStrArr)
	if m.Kind != core.DescMap || m.KeyKind != 's' || m.Val == nil ||
		m.Val.Kind != core.DescArray || m.Val.Elem == nil || m.Val.Elem.Kind != core.DescString {
		t.Fatalf("map 结构错误: %+v", m)
	}

	// 结构体字段顺序与递归 DAG
	a = NewAnalyzer("t")
	s := a.dropTypeOf(simple)
	if s.Kind != core.DescStruct || len(s.Fields) != 2 ||
		s.Fields[0].Kind != core.DescScalar || s.Fields[1].Kind != core.DescString {
		t.Fatalf("struct 结构错误: %+v", s)
	}
	a = NewAnalyzer("t")
	r := a.dropTypeOf(recursive)
	if r.Kind != core.DescStruct || r.Fields[0] != r {
		t.Fatal("递归字段必须指向同一节点（DAG）")
	}

	// 枚举：变体载荷
	a = NewAnalyzer("t")
	e := a.dropTypeOf(payloadEnum)
	if e.Kind != core.DescEnum || len(e.Variants) != 2 ||
		len(e.Variants[0]) != 1 || e.Variants[1][0].Kind != core.DescString {
		t.Fatalf("enum 结构错误: %+v", e)
	}
	if e.SlotCount < 2 {
		t.Fatalf("enum 槽数 = %d，至少含 tag + 载荷", e.SlotCount)
	}

	// 用户析构：D 包装 + 内层结构
	a = NewAnalyzer("t")
	a.structDroppers["H"] = "H.drop"
	h := a.dropTypeOf(userDrop)
	if h.Kind != core.DescUser || h.DropperID != DropperID("H.drop") || h.Inner == nil {
		t.Fatalf("用户析构结构错误: %+v", h)
	}

	// 释放需求判定（落栈/堆的分支依据）
	a = NewAnalyzer("t")
	if dropTypeNeedsRelease(a.dropTypeOf(core.I64Type)) {
		t.Fatal("标量不应有堆内容")
	}
	if !dropTypeNeedsRelease(a.dropTypeOf(core.StringType)) {
		t.Fatal("字符串需要释放")
	}
	if dropTypeNeedsRelease(a.dropTypeOf(simple.Fields[0].Type)) {
		t.Fatal("纯标量结构体不应有堆内容")
	}
	if !dropTypeNeedsRelease(a.dropTypeOf(simple)) {
		t.Fatal("含字符串字段的结构体需要释放")
	}

	// P2b-2：全值字段（标量/字符串）结构体可内联；区域所有者不内联。
	a = NewAnalyzer("t")
	value := &core.Type{Kind: core.TypeStruct, Name: "V",
		Fields: []core.StructField{{Name: "s", Type: core.StringType}, {Name: "x", Type: core.I64Type}}}
	vt := a.dropTypeOf(value)
	if !vt.Inline || vt.Size != 16 {
		t.Fatalf("值结构体应内联 size=16，得到 Inline=%v Size=%d", vt.Inline, vt.Size)
	}
	if a.dropTypeOf(arrI32).Inline {
		t.Fatal("数组不参与字段内联")
	}
}
