package nirlower

import (
	"Nsoar/core"
	"Nsoar/nir"
)

// ============================================================================
// §8 D2：结构化 DropType → lower 的 descNode
//
// DropInst 携带 core.DropType 时优先走结构树（不解析字符串）；descNode 的
// 'R' 递归节点仍复用现有生成器的「片段表」机制：表由 DAG 现场序列化得到
// （不经过 NIR 传输、不解析），FragID 对齐 → 生成器无需改动。
// 字符串路径保留为 D2 过渡回退；D3 删除。
// ============================================================================

// dropRoot 取 DropInst 的结构化描述根（§8 D3：字符串路径已删除）。
func (l *lowerer) dropRoot(d *nir.DropInst) (descNode, bool) {
	if d.DropType == nil {
		return descNode{}, false
	}
	return l.coreDescNode(d.DropType, d.ArenaElem), true
}

// coreDescNode 把 core.DropType DAG 转成 lower 的 descNode 值树。
// Struct/Enum 的重复出现变成 'R' 节点（frag=FragID，table=现场序列表），
// 生成器的递归处理与字符串路径完全一致。
func (l *lowerer) coreDescNode(root *core.DropType, arenaElem bool) descNode {
	frags := collectFragTypes(root)
	_, table := core.SerializeDropDesc(root, frags)
	seen := make(map[*core.DropType]bool)
	return l.convDropNode(root, table, seen, true, arenaElem)
}

// collectFragTypes 把从 root 可达的 Struct/Enum 节点按 FragID 放进切片
// （空洞填 nil；SerializeDropDesc 会序列化成占位 'i'，不影响下标对齐）。
func collectFragTypes(root *core.DropType) []*core.DropType {
	byID := make(map[int]*core.DropType)
	maxID := -1
	var walk func(n *core.DropType)
	seen := make(map[*core.DropType]bool)
	walk = func(n *core.DropType) {
		if n == nil || seen[n] {
			return
		}
		seen[n] = true
		switch n.Kind {
		case core.DescStruct:
			if n.FragID >= 0 {
				if _, ok := byID[n.FragID]; !ok {
					byID[n.FragID] = n
					if n.FragID > maxID {
						maxID = n.FragID
					}
				}
			}
			for _, f := range n.Fields {
				walk(f)
			}
		case core.DescEnum:
			if n.FragID >= 0 {
				if _, ok := byID[n.FragID]; !ok {
					byID[n.FragID] = n
					if n.FragID > maxID {
						maxID = n.FragID
					}
				}
			}
			for _, vs := range n.Variants {
				for _, f := range vs {
					walk(f)
				}
			}
		case core.DescUser:
			walk(n.Inner)
		case core.DescArray:
			walk(n.Elem)
		case core.DescMap:
			walk(n.Val)
		}
	}
	walk(root)
	if maxID < 0 {
		return nil
	}
	frags := make([]*core.DropType, maxID+1)
	for id, n := range byID {
		frags[id] = n
	}
	return frags
}

func (l *lowerer) convDropNode(n *core.DropType, table string, seen map[*core.DropType]bool, top, arenaElem bool) descNode {
	if n == nil {
		return descNode{kind: 'i'}
	}
	switch n.Kind {
	case core.DescScalar:
		return descNode{kind: 'i'}
	case core.DescScalar1:
		return descNode{kind: 'i', scalarSize: 1}
	case core.DescScalar2:
		return descNode{kind: 'i', scalarSize: 2}
	case core.DescScalar4:
		return descNode{kind: 'i', scalarSize: 4}
	case core.DescWide:
		return descNode{kind: 'w'}
	case core.DescString:
		return descNode{kind: 's'}
	case core.DescFunc:
		return descNode{kind: 'f'}
	case core.DescArray:
		k := byte('a')
		if top && arenaElem {
			k = 'A'
		}
		child := l.convDropNode(n.Elem, table, seen, false, false)
		return descNode{kind: k, fields: []descNode{child}}
	case core.DescMap:
		val := l.convDropNode(n.Val, table, seen, false, false)
		return descNode{kind: 'm', keyKind: n.KeyKind, fields: []descNode{val}}
	case core.DescUser:
		inner := l.convDropNode(n.Inner, table, seen, false, false)
		tbl := l.descTables()
		return descNode{
			kind: 'D', handle: n.Handle, dropper: tbl.droppers[n.DropperID],
			cloner: tbl.cloners[n.ClonerID], fields: []descNode{inner},
		}
	case core.DescStruct:
		if !n.Inline && seen[n] {
			return descNode{kind: 'R', frag: n.FragID, table: table}
		}
		if !n.Inline {
			seen[n] = true
		}
		nd := descNode{kind: 'S', handle: n.Handle, inlineVal: n.Inline,
			size: n.Size, pooled: n.Pooled}
		for _, f := range n.Fields {
			nd.fields = append(nd.fields, l.convDropNode(f, table, seen, false, false))
		}
		return nd
	case core.DescEnum:
		if seen[n] {
			return descNode{kind: 'R', frag: n.FragID, table: table, handle: n.Handle}
		}
		seen[n] = true
		nd := descNode{kind: 'T', bodySlots: n.SlotCount, handle: n.Handle}
		for _, vs := range n.Variants {
			var fields []descNode
			for _, f := range vs {
				fields = append(fields, l.convDropNode(f, table, seen, false, false))
			}
			nd.variants = append(nd.variants, fields)
		}
		return nd
	}
	return descNode{kind: 'i'}
}

// nodePlainFree 结构体字段全是惰性标量 → 深释放退化为一次 free(本体)。
func nodePlainFree(n descNode) bool {
	if n.kind != 'S' {
		return false
	}
	for _, f := range n.fields {
		if f.kind != 'i' {
			return false
		}
	}
	return true
}
