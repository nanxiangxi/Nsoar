package nirlower

import (
	"Nsoar/core"
	"testing"
)

// D2：结构化 DAG → descNode 的转换（含递归成环与 arena 数组）。
func TestCoreDescNodeConversion(t *testing.T) {
	l := &lowerer{}
	// 简单结构体 {x i64, s string}
	st := &core.DropType{Kind: core.DescStruct, FragID: 0}
	st.Fields = []*core.DropType{
		{Kind: core.DescScalar, FragID: -1},
		{Kind: core.DescString, FragID: -1},
	}
	nd := l.coreDescNode(st, false)
	if nd.kind != 'S' || len(nd.fields) != 2 || nd.fields[1].kind != 's' {
		t.Fatalf("结构体转换错误: %+v", nd)
	}
	if !nodePlainFree(descNode{kind: 'S', fields: []descNode{{kind: 'i'}}}) {
		t.Fatal("全惰性字段结构体应判定为 plain-free")
	}

	// 递归结构体 Node { next Node } → 字段变成 'R'（frag=0）
	rec := &core.DropType{Kind: core.DescStruct, FragID: 0}
	rec.Fields = []*core.DropType{rec}
	rn := l.coreDescNode(rec, false)
	if rn.kind != 'S' || len(rn.fields) != 1 || rn.fields[0].kind != 'R' ||
		rn.fields[0].frag != 0 {
		t.Fatalf("递归结构体应产生 R 节点: %+v", rn)
	}

	// arena 数组：顶层 kind 'A'
	arr := &core.DropType{Kind: core.DescArray, FragID: -1,
		Elem: &core.DropType{Kind: core.DescScalar, FragID: -1}}
	an := l.coreDescNode(arr, true)
	if an.kind != 'A' {
		t.Fatalf("arena 数组根应为 A，得到 %+v", an)
	}
}
