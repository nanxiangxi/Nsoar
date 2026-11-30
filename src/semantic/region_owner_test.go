package semantic

import (
	"Nsoar/core"
	"testing"
)

// S1：语义层预计算的「区域所有者」表（MAL §6.1 单一判据）必须覆盖
// 翻译层会查询的全部名字形态：短名、包限定名、带载荷枚举的 `<名>_tagged`。
func TestRegionOwnerNIRTable(t *testing.T) {
	a := NewAnalyzer("t.nsr")
	value := core.NewStructType("Rec", []core.StructField{{Name: "name", Type: core.StringType}})
	owned := core.NewStructType("Box", []core.StructField{{Name: "xs", Type: core.NewArrayType(core.I64Type)}})
	payload := core.NewEnumType("Tree", []core.EnumVariant{
		{Name: "Leaf"},
		{Name: "Node", Fields: []core.StructField{{Name: "v", Type: core.I64Type}}},
	})
	tagOnly := core.NewEnumType("Color", []core.EnumVariant{{Name: "Red"}})
	syncAtomic := core.NewStructType("Atomic", []core.StructField{{Name: "h", Type: core.NewArrayType(core.I64Type)}})
	syncAtomic.Pkg = "sync"

	for name, sym := range map[string]*Symbol{
		"Rec":    {Name: "Rec", Kind: SymStruct, Type: value},
		"Box":    {Name: "Box", Kind: SymStruct, Type: owned},
		"Tree":   {Name: "Tree", Kind: SymEnum, Type: payload},
		"Color":  {Name: "Color", Kind: SymEnum, Type: tagOnly},
		"Atomic": {Name: "Atomic", Kind: SymStruct, Type: syncAtomic, Pkg: "sync"},
	} {
		a.st.DefineGlobal(name, sym)
		a.st.SetPackageShortType(sym.Pkg, name, sym)
	}

	tbl := a.RegionOwnerNIRTable()
	cases := []struct {
		key  string
		want bool
	}{
		{"Rec", false},
		{"Box", true},
		{"Tree", true},
		{"Tree_tagged", true},
		{"Color", false},
		{"Color_tagged", false},
		{"Atomic", true},
		{"sync.Atomic", true},
		{"sync.Atomic_tagged", false}, // 结构体没有 tagged 名；未登记的键不出现
	}
	for _, c := range cases {
		got, ok := tbl[c.key]
		if c.key == "sync.Atomic_tagged" {
			if ok {
				t.Errorf("%s unexpectedly present", c.key)
			}
			continue
		}
		if !ok || got != c.want {
			t.Errorf("%s: got %v (present=%v), want %v", c.key, got, ok, c.want)
		}
	}
}
