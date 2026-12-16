package core

import (
	"strconv"
	"strings"
)

// ============================================================================
// 结构化析构/克隆描述（§8 desc 删除，D1）
//
// 语义层同时生成结构化 DropType DAG 与旧 desc 字符串；D1 用序列化断言
// 二者逐字节等价，D2 起 lower 直接消费结构树，最终删除字符串与解析器。
// 设计见 docs/开发流程/内存管理/设计-结构化析构描述.md。
// ============================================================================

// DropTypeKind 描述节点种类，与旧 desc 文法一一对应。
type DropTypeKind uint8

const (
	DescScalar  DropTypeKind = iota // 'i'  惰性值（8 字节槽）
	DescScalar1                     // 'i1' 窄标量（数组元素密集布局）
	DescScalar2                     // 'i2'
	DescScalar4                     // 'i4'
	DescWide                        // 'w'  i128/u128（16 字节）
	DescString                      // 's'  ARC 字符串
	DescFunc                        // 'f'  闭包对象（引用计数）
	DescStruct                      // 'S'  字段按顺序
	DescArray                       // 'a'  元素描述
	DescMap                         // 'm'  键种类 + 值描述
	DescEnum                        // 'T'  变体载荷
	DescUser                        // 'D'  用户 fn drop/clone + 结构描述
)

// DropType 一个结构化描述节点。Struct/Enum 节点带 FragID（表下标），
// 递归/共享引用直接指向同一节点（DAG），不再需要 '@N' 字符串表。
type DropType struct {
	Kind   DropTypeKind
	FragID int // Struct/Enum：描述表下标；-1 = 无
	// Handle Struct/Enum/User：运行时值是 64 位句柄（MAL §6.1 区域所有者）。
	// 生成器据此决定加载 i64+解引用（句柄）还是直接 i8*（纯值指针）。
	Handle bool
	// Inline 纯值结构体在父结构体**字段位置**内联（MAL §6.1）；Size 是其
	// 字节大小。根位置（变量/数组元素/Map 值）当前仍按指针 blob 处理。
	Inline bool
	Size   int64
	// Pooled 内建 Option<T> 本体：容器槽/字段里存 i8* 指针，释放走
	// nsoar_option_free、克隆走 nsoar_option_clone（运行时对象池），
	// 不能按内联结构体展开（D299/D303 的 Option 专用布局）。
	Pooled bool

	Elem *DropType // Array

	KeyKind byte      // Map：'s'/'f'/'i'/'b'/'p'（与旧 mapKeyKindDigit 一致）
	Val     *DropType // Map

	Fields []*DropType // Struct

	SlotCount    int           // Enum：本体槽数（含 tag）
	VariantCount int           // Enum：变体数
	Variants     [][]*DropType // Enum：每变体载荷

	DropperID string    // User
	ClonerID  string    // User（无 cloner 时全零）
	Inner     *DropType // User：结构描述（旧文法里是 @N 引用）
}

// SerializeDropDesc 把结构化描述序列化回旧 desc 格式（D1 等价断言用）。
// 返回 (顶层 desc, \x01 分隔的片段表)。
func SerializeDropDesc(root *DropType, frags []*DropType) (string, string) {
	desc := dropRefString(root)
	parts := make([]string, len(frags))
	for i, f := range frags {
		parts[i] = dropFragBody(f)
	}
	return desc, strings.Join(parts, "\x01")
}

// dropRefString 值位置的描述：Struct/Enum 一律经表引用 `@N-`。
func dropRefString(t *DropType) string {
	if t == nil {
		return "i"
	}
	switch t.Kind {
	case DescScalar:
		return "i"
	case DescScalar1:
		return "i1"
	case DescScalar2:
		return "i2"
	case DescScalar4:
		return "i4"
	case DescWide:
		return "w"
	case DescString:
		return "s"
	case DescFunc:
		return "f"
	case DescArray:
		return "a" + dropRefString(t.Elem)
	case DescMap:
		k := t.KeyKind
		if k == 0 {
			k = 's'
		}
		return "m" + string(k) + dropRefString(t.Val)
	case DescStruct, DescEnum:
		if t.FragID >= 0 {
			return "@" + strconv.Itoa(t.FragID) + "-"
		}
		return dropFragBody(t)
	case DescUser:
		id := t.DropperID
		if id == "" {
			id = "0000000000000000"
		}
		cl := t.ClonerID
		if cl == "" {
			cl = "0000000000000000"
		}
		prefix := ""
		if t.Handle {
			prefix = "H"
		}
		return prefix + "D" + id + cl + dropRefString(t.Inner)
	}
	return "i"
}

// dropFragBody 描述表里一个节点的本体（与旧 structDropDesc/enumPayloadDropDesc
// 写入 descFragments 的字符串逐字节一致）。
func dropFragBody(t *DropType) string {
	if t == nil {
		return "i"
	}
	switch t.Kind {
	case DescStruct:
		var sb strings.Builder
		if t.Handle {
			sb.WriteString("H")
		}
		if t.Inline {
			sb.WriteString("I")
			sb.WriteString(strconv.FormatInt(t.Size, 10))
			sb.WriteString(":")
		}
		sb.WriteString("S")
		sb.WriteString(strconv.Itoa(len(t.Fields)))
		for _, f := range t.Fields {
			sb.WriteString(dropRefString(f))
		}
		return sb.String()
	case DescEnum:
		var sb strings.Builder
		if t.Handle {
			sb.WriteString("H")
		}
		sb.WriteString("T")
		sb.WriteString(strconv.Itoa(t.SlotCount))
		sb.WriteString("-")
		sb.WriteString(strconv.Itoa(t.VariantCount))
		sb.WriteString("-")
		for _, fields := range t.Variants {
			sb.WriteString(strconv.Itoa(len(fields)))
			sb.WriteString("-")
			for _, f := range fields {
				sb.WriteString(dropRefString(f))
			}
		}
		return sb.String()
	}
	return dropRefString(t)
}
