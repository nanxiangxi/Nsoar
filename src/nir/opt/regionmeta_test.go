package niropt

import (
	"Nsoar/nir"
	"testing"
)

// 括号区间：根 [1,6]，子 A [2,5]，孙 B [3,4]，另一子 C [6?] 不相交。
func samplePlan() []nir.RegionInfo {
	return []nir.RegionInfo{
		{ID: 1, Parent: 0, Born: 1, Dies: 12}, // 根
		{ID: 2, Parent: 1, Born: 2, Dies: 7},  // if 分支
		{ID: 3, Parent: 2, Born: 3, Dies: 4},  // 循环体
		{ID: 4, Parent: 2, Born: 5, Dies: 6},  // 循环后块
		{ID: 5, Parent: 1, Born: 9, Dies: 10},
	}
}

func TestValidateRegionPlan(t *testing.T) {
	if errs := ValidateRegionPlan(samplePlan()); len(errs) != 0 {
		t.Fatalf("合法区间表被拒绝: %v", errs)
	}
	bad := samplePlan()
	bad[1].Dies = 3 // 不再包含子作用域 [3,4]
	if errs := ValidateRegionPlan(bad); len(errs) == 0 {
		t.Fatal("非法区间表应被拒绝")
	}
}

func TestRegionContains(t *testing.T) {
	plan := samplePlan()
	cases := []struct {
		outer, inner int
		want         bool
		desc         string
	}{
		{1, 1, true, "自身"},
		{1, 3, true, "根包含孙"},
		{2, 3, true, "父包含子"},
		{2, 4, true, "父包含另一子（不相交但包含）"},
		{3, 2, false, "子不包含父"},
		{3, 4, false, "兄弟不相交"},
		{nir.VarRegionStatic, 3, true, "静态包含有限作用域"},
		{3, nir.VarRegionStatic, false, "有限作用域不包含静态宿主"},
		{nir.VarRegionStatic, nir.VarRegionStatic, true, "静态包含静态"},
		{nir.VarRegionUnknown, 3, false, "未知不成立"},
		{3, nir.VarRegionUnknown, false, "未知不成立"},
	}
	for _, c := range cases {
		if got := RegionContains(plan, c.outer, c.inner); got != c.want {
			t.Errorf("%s: Contain(%d,%d)=%v want %v", c.desc, c.outer, c.inner, got, c.want)
		}
	}
}
