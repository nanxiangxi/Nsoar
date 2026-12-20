package semantic

import (
	"testing"
)

// 区域继承函数的返回结构体：字段里的**容器本体**（数组 cell + 数据段）也
// 必须释放，即使元素全是标量。
//
// `dropTypeNeedsRelease` 只判「堆内容」（string / Map / 用户析构），对
// `[]i64` 返回 false → NeedDrop=false → 注入器第一道判断就 return，整条
// drop 不发射。数组扩容时若不在 arena 块尾会 `pushEscapeGrow` 把数据段
// 迁到静态 region（不随 arena 帧回滚）→ 每次调用泄漏一份数据段
// （实测 soar 的 StyleTree 5 个 `[]…` 字段，节点 ≥17 时 8.9KB/帧）。
func TestInCalleeContainerFieldNeedsDrop(t *testing.T) {
	program, markers, errCount := analyzeHelper(`package test

struct Tree
{
    ids []i64
}

fn NewTree() : Tree
{
    r> Tree { ids: [] }
}

fn main()
{
    val t := NewTree()
    val n := t.ids.len()
    _ = n
}`)
	if errCount > 0 {
		t.Fatalf("语义分析错误: %d 个错误", errCount)
	}
	target := findValStmt(program, "t")
	if target == nil || len(target.Names) == 0 {
		t.Fatal("未找到 t 声明")
	}
	m := markers.Get(target.Names[0].GetID())
	if m == nil {
		t.Fatal("t 没有内存标记")
	}
	if !m.InCalleeRegion() {
		t.Fatalf("t 的归属 = %v，期望 callee-region（前提不成立，测试无效）", m.Ownership)
	}
	if !m.NeedDrop {
		t.Errorf("区域继承结构体的容器字段（数组本体）必须 NeedDrop=true，" +
			"否则注入器跳过释放 → 逃逸到静态 region 的数据段每轮泄漏")
	}
	if !DropTypeHasOwnedContainer(m.DropType) {
		t.Errorf("t 的 DropType 必须含容器本体（数组描述），实际 %v", m.DropType)
	}
}
