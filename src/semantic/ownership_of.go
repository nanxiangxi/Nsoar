package semantic

// ============================================================================
// 值的归属判定（08_并发生命周期模型 §4.1）
//
// 背景：一个值"由谁负责释放"此前由 NodeMarker 上的**四个互相独立的布尔/
// 枚举字段**表达：LocalAlloc（分配点在本文件）、AllocRef（来自 arena 帧）、
// AllocKind（栈/堆/区域）、NeedDrop（是否释放）。它们的组合没有约束：
//
//   AllocRef=true + NeedDrop=true  → 按堆释放 arena 内存（ASan bad-free）
//   LocalAlloc=true + AllocKind=Heap → 本可入 arena 却上了堆（只是慢）
//   AllocRef=true + DropDesc=""    → 无法克隆，转移时静默降级（bad-free）
//
// 每新增一种"值来自哪里"的语法，就要记得同步这四个字段——漏一个就是
// 静默的内存错误。这正是同类缺陷反复出现的原因。
//
// 本文件把归属收敛为**一个枚举**：Ownership。AllocKind/AllocRef 已彻底
// 删除（§8）；LocalAlloc 只剩「字面量分配点在翻译器」这一候选语义。
// ============================================================================

// Ownership 值的归属（谁负责释放）
type Ownership uint8

const (
	// OwnNoResource 不持有堆资源（标量、句柄、借用视图）
	OwnNoResource Ownership = iota
	// OwnOnStack 栈帧内，函数返回时随帧回收
	OwnOnStack
	// OwnInRegion 本函数作用域 arena（字面量数组/Map），随本作用域回滚回收
	OwnInRegion
	// OwnInCalleeRegion 值来自被调方 arena 帧（区域继承函数返回 / !> /
	// try_scope）：本体不归本变量 free，随**调用方**作用域回滚回收。
	// 跨边界时必须晋升（克隆到堆/共享）。
	OwnInCalleeRegion
	// OwnOnHeap 独立堆所有权，持有者离开作用域时释放
	OwnOnHeap
	// OwnRefCounted 引用计数共享（Shared<T>），最后一个引用释放
	OwnRefCounted
	// OwnAsBorrow 借用视图（容器元素 / 字段 / 切片），不持有
	OwnAsBorrow
)

func (o Ownership) String() string {
	switch o {
	case OwnNoResource:
		return "none"
	case OwnOnStack:
		return "stack"
	case OwnInRegion:
		return "region"
	case OwnInCalleeRegion:
		return "callee-region"
	case OwnOnHeap:
		return "heap"
	case OwnRefCounted:
		return "shared"
	case OwnAsBorrow:
		return "borrowed"
	}
	return "unknown"
}

// OwnsHeapResource 该归属是否由持有者负责释放堆内容。
func (o Ownership) OwnsHeapResource() bool {
	return o == OwnOnHeap || o == OwnInRegion || o == OwnInCalleeRegion || o == OwnOnStack
}

// RequiresPromotion 跨越并发边界前必须显式提升为堆/共享。
//
// Region 的值本体在作用域帧里，跨任务/通道后帧已回收；
// Borrowed 的值根本不属于本变量，转移会 double-free。
func (o Ownership) RequiresPromotion() bool {
	return o == OwnInRegion || o == OwnInCalleeRegion || o == OwnAsBorrow
}

// setOwnership 把归属写入标记（§8：AllocKind/AllocRef 已删除，
// Ownership 是唯一权威）。
//
// 字面量的分配点在翻译器（LocalAlloc 标记候选），由最终逃逸分析写入
// OwnInRegion / OwnOnStack / OwnOnHeap；区域继承返回值直接是
// OwnInCalleeRegion。
func (m *NodeMarker) setOwnership(o Ownership) {
	m.Ownership = o
	m.OwnershipSet = true
	switch o {
	case OwnOnStack, OwnOnHeap:
		m.LocalAlloc = false
	}
}

