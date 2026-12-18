package nirgen

import (
	"Nsoar/lexer"
	"Nsoar/nir"
	niropt "Nsoar/nir/opt"
	"Nsoar/parser"
	"testing"
)

// S6-1：翻译器必须为每个词法作用域生成合法的 (Born,Dies) 区间，
// 且编号在函数边界重置（每个函数根 = 1）。
func TestRegionPlanGenerated(t *testing.T) {
	src := `package main

fn f(a i64) : i64 {
    val mut i := 0
    val mut s := 0
    for i < a {
        if i > 2 {
            s = s + i
        } else {
            s = s - 1
        }
        i = i + 1
    }
    r> s
}

fn g() : i64 {
    val mut i := 0
    for i < 3 {
        i = i + 1
    }
    r> i
}
`
	tokens := lexer.Tokenize(src, "t.nsr")
	prog, _ := parser.Parse(tokens, "t.nsr")
	if prog == nil {
		t.Fatal("解析失败")
	}
	mod, errs := Translate(prog, "t.nsr", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, false, nil)
	if len(errs) > 0 {
		t.Fatalf("翻译错误: %v", errs)
	}
	if mod == nil {
		t.Fatal("翻译返回空模块")
	}
	seen := map[string]bool{}
	for _, fn := range mod.Functions {
		if len(fn.Blocks) == 0 || fn.File != "t.nsr" {
			continue // 编译器合成的内建函数没有词法作用域元数据
		}
		seen[fn.Name] = true
		if len(fn.RegionPlan) == 0 {
			t.Fatalf("%s: 未生成 RegionPlan", fn.Name)
		}
		if got := fn.RegionPlan[0].ID; got != 1 || fn.RegionPlan[0].Parent != 0 {
			t.Fatalf("%s: 根 region 应为 ID=1/Parent=0，得到 %+v", fn.Name, fn.RegionPlan[0])
		}
		if errs := niropt.ValidateRegionPlan(fn.RegionPlan); len(errs) > 0 {
			t.Fatalf("%s: 非法区间表: %v", fn.Name, errs)
		}
		if v, ok := fn.VarRegion["i"]; !ok || v != nir.VarRegionStatic {
			t.Fatalf("%s: 标量局部 i 的 origin 应为静态(0)，得到 %v (ok=%v)", fn.Name, v, ok)
		}
	}
	if !seen["f"] || !seen["g"] {
		t.Fatalf("缺少函数，seen=%v", seen)
	}
	if got := len(mod.GetFunction("f").RegionPlan); got < 4 {
		t.Fatalf("f 应至少有 根/循环体/then/else 四个 region，得到 %d", got)
	}
}
