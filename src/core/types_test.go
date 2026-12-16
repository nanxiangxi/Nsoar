package core

import "testing"

// MAL §6.1 单一判据：区域所有者 = 移动类型。这些用例锁定边界语义，
// 防止 string / 泛型实例化 / 嵌套值类型在判据上分叉。
func TestIsRegionOwner(t *testing.T) {
	scalar := NewStructType("Point", []StructField{
		{Name: "x", Type: I64Type}, {Name: "y", Type: I64Type},
	})
	withString := NewStructType("Rec", []StructField{{Name: "name", Type: StringType}})
	owned := NewStructType("Box", []StructField{{Name: "xs", Type: NewArrayType(I64Type)}})
	nestedValue := NewStructType("Wrap", []StructField{{Name: "p", Type: scalar}})
	nestedOwned := NewStructType("Pkg", []StructField{{Name: "w", Type: owned}})
	generic := NewStructType("Box<i64>", []StructField{{Name: "value", Type: I64Type}})
	payloadEnum := NewEnumType("Tree", []EnumVariant{
		{Name: "Leaf"}, {Name: "Node", Fields: []StructField{{Name: "l", Type: NewStructType("Tree", nil)}}},
	})
	tagEnum := NewEnumType("Color", []EnumVariant{{Name: "Red"}, {Name: "Blue"}})

	cases := []struct {
		name string
		t    *Type
		want bool
	}{
		{"scalar struct", scalar, false},
		{"string field struct (ARC value)", withString, false},
		{"array field struct", owned, true},
		{"nested value struct", nestedValue, false},
		{"nested owner struct", nestedOwned, true},
		{"generic instantiation", generic, true},
		{"payload enum", payloadEnum, true},
		{"tag-only enum", tagEnum, false},
		{"array", NewArrayType(StringType), true},
		{"map", NewMapType(StringType, I64Type), true},
		{"fixed array", NewFixedArrayType(4, I64Type), false},
		{"string", StringType, false},
	}
	for _, c := range cases {
		if got := IsRegionOwner(c.t, nil); got != c.want {
			t.Errorf("%s: IsRegionOwner = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIsLinearType 线性核心：资源线性、字符串/纯值/Shared 非线性的边界。
func TestIsLinearType(t *testing.T) {
	scalar := NewStructType("Point", []StructField{{Name: "x", Type: I64Type}})
	owned := NewStructType("Box", []StructField{{Name: "xs", Type: NewArrayType(I64Type)}})
	withString := NewStructType("Rec", []StructField{{Name: "name", Type: StringType}})
	nestedOwned := NewStructType("Pkg", []StructField{{Name: "b", Type: owned}})
	shared := &Type{Kind: TypeShared, ElemType: I64Type}
	fixedOwner := NewFixedArrayType(2, NewArrayType(I64Type))
	fixedScalar := NewFixedArrayType(2, I64Type)

	cases := []struct {
		name string
		t    *Type
		want bool
	}{
		{"scalar struct", scalar, false},
		{"string field struct", withString, false},
		{"array owner", NewArrayType(I64Type), true},
		{"map owner", NewMapType(StringType, I64Type), true},
		{"owner struct", owned, true},
		{"nested owner", nestedOwned, true},
		{"shared handle", shared, false},
		{"string", StringType, false},
		{"fixed array of scalars", fixedScalar, false},
		{"fixed array of owners", fixedOwner, true},
	}
	for _, c := range cases {
		if got := IsLinearType(c.t, nil); got != c.want {
			t.Errorf("%s: IsLinearType = %v, want %v", c.name, got, c.want)
		}
	}
}
