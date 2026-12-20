package semantic

import (
	"testing"
)

// 泛型特化分析（AnalyzeSpecializedFunc）必须能解析**同包的包级函数短名**：
// 特化体是在包作用域已退出之后分析的，`a.st` 里只剩包级限定名
// （`soar.app`），源码里写的是 `app(...)`。解析失败 → 调用表达式的类型
// 退化成 i64 → `DropKind=""`、`NeedDrop=false` → 注入器整条跳过 →
// 每次循环泄漏（实测 soar 的 `StBuild<M>` 里 `val anc2 := AppendStr(...)`
// 泄漏字符串数组，节点 ≥17 时 8.9KB/帧）。
func TestSpecializedFuncResolvesPackageFnShortName(t *testing.T) {
	a := analyzeForSummary(t, `package soar

fn app(a []string, s string) : []string
{
    val mut out []string = []
    for x in a
    {
        out.push(x)
    }
    out.push(s)
    r> out
}

fn use2(xs []string) : i64
{
    r> xs.len()
}

fn g<M>(n i64, anc []string, d M) : i64
{
    val mut k := 0
    if n > 0
    {
        val anc2 := app(anc, "x")
        k = use2(anc2) + g<M>(n - 1, anc2, d)
    }
    r> k
}
`)
	fs := a.fnAsts["g"]
	if fs == nil || fs.stmt == nil {
		t.Fatal("no g")
	}
	fs.stmt.TypeParams = nil
	m := a.AnalyzeSpecializedFunc(fs.stmt, map[string]string{"M": "i64"}, "soar.g")

	var found *NodeMarker
	for _, mk := range m.All() {
		if mk != nil && mk.VarName == "anc2" {
			found = mk
			break
		}
	}
	if found == nil {
		t.Fatalf("特化体里没有 anc2 的标记（共 %d 条）", m.Count())
	}
	if !found.NeedDrop {
		t.Errorf("anc2 必须 NeedDrop=true（否则注入器跳过 → 每轮泄漏）")
	}
	if found.DropKind != "array" {
		t.Errorf("anc2 DropKind = %q，期望 \"array\"（短名解析失败会退化成 i64/空）", found.DropKind)
	}
	if found.DropType == nil || found.DropType.Kind != 0x08 /* core.DescArray */ {
		t.Errorf("anc2 DropType 必须是数组描述，实际 %v", found.DropType)
	}
}
