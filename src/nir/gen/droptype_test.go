package nirgen

import (
	"Nsoar/core"
	"testing"
)

// D3：结构化克隆描述直接构建（不再经过描述串）。
// 覆盖递归结构体（同一指针）、map、定长数组与字段顺序。
func TestCloneTypeFor(t *testing.T) {
	tr := &Translator{
		structFields: map[string]map[string]string{
			// 字段故意乱序注册：结构化路径必须按索引排序。
			"Node": {"s": "string", "next": "Node", "v": "i64"},
		},
		structFieldIndices: map[string]map[string]int{
			"Node": {"next": 0, "s": 1, "v": 2},
		},
	}
	node := tr.cloneTypeFor("Node")
	if node.Kind != core.DescStruct || node.FragID != 0 || len(node.Fields) != 3 {
		t.Fatalf("Node 结构错误: %+v", node)
	}
	if node.Fields[0] != node {
		t.Fatal("递归字段必须指向同一节点（DAG）")
	}
	if node.Fields[1].Kind != core.DescString || node.Fields[2].Kind != core.DescScalar {
		t.Fatalf("字段顺序/种类错误: %+v", node.Fields)
	}

	m := tr.cloneTypeFor("map[string][]Node")
	if m.Kind != core.DescMap || m.KeyKind != 's' || m.Val == nil ||
		m.Val.Kind != core.DescArray || m.Val.Elem == nil ||
		m.Val.Elem.Kind != core.DescStruct || m.Val.Elem.Fields[0] != m.Val.Elem {
		t.Fatalf("map[string][]Node 结构错误: %+v", m)
	}

	a := tr.cloneTypeFor("[4]string")
	if a.Kind != core.DescArray || a.Elem == nil || a.Elem.Kind != core.DescString {
		t.Fatalf("[4]string 结构错误: %+v", a)
	}
}
