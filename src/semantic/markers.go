package semantic

import "Nsoar/core"

// ============================================================================
// MemoryMarkers — 语义分析输出的内存标记表
// 设计原则：独立于 AST，通过 NodeID 关联
// ============================================================================

// DropReason 释放原因
type DropReason int

const (
	DropScopeEnd DropReason = iota // 作用域结束
	DropExplicit                   // 显式释放
	DropMove                       // 所有权转移后原位置释放
)

// BorrowKind 一次**借用事件**的种类（用于内存标记与诊断）。
//
// 与 BorrowState（ownership_model.go）的区别：
//   - BorrowKind 描述「这一次借用是什么」（含闭包捕获这一特殊种类）；
//   - BorrowState 是「当前所有活跃借用的摘要」（Free/Read/Write），
//     用于判定能否再借、能否 move。
//
// 一个变量可以有多个 BorrowKind=Immutable 的事件，摘要仍是 BorrowRead。
type BorrowKind int

const (
	BorrowNone      BorrowKind = iota
	BorrowImmutable            // 不可变借用（只读）
	BorrowMutable              // 可变借用（读写）
	BorrowCapture              // 闭包捕获：借用期 = 整个函数（闭包可逃逸）
)

// NodeMarker 单个节点的内存标记
type NodeMarker struct {
	NodeID   core.NodeID
	VarName  string // 关联的变量名（用于 drop 指令）
	FuncName string // 所属函数（限定名）— drop 展开时按函数过滤
	// Assume 该调用节点是编译期契约 `assume(cond)`（08_array.md §3.1）：
	// 翻译器只把它变成 AssumeInst（不生成运行期检查），供静态证明使用。
	Assume bool
	// ImplicitChanCopy 通道 send 的**裸移动类型实参**（未写 .move/.clone/
	// .share）：翻译器先深拷贝再发送，源变量保持可用（MAL §9.4 的透明
	// 拷贝回退；用户仍可用 .move() 走零拷贝移交）。
	ImplicitChanCopy bool
	// Linear 该变量的类型属于内部线性核心（区域所有者/资源或持有它们的
	// 值类型）：唯一所有者、恰好一次消费；编译器隐式插入 move/copy，
	// 用户不感知（设计-线性核心与隐式借用）。
	Linear bool
	// ExternHandle 该变量持有**不透明外部句柄**（extern type NAME）的所有权：
	// 它必须在某处被消耗（传给 `take` 形参 / 返回 / 存入容器/字段 / 显式
	// 释放），否则离开作用域即泄漏 C 侧资源。语义层据此在出口报 L1 类错误。
	ExternHandle bool
	// IterSnapshot for-in 遍历期间宿主体被破坏性改写：翻译器先复制迭代集合，
	// 对快照遍历（线性核心：不再要求用户改代码/报借用错误）。
	IterSnapshot bool
	// ForceCopy 值语义要求该视图在所有权转移点（入容器/返回/消费型实参）
	// 物化独立副本；翻译器据此在使用点克隆，用户不需要 .clone()。
	ForceCopy bool
	// DropOld 赋值语句（`x = ...`）覆盖了一个**仍被本作用域拥有**的旧值：
	// 翻译器必须在写入前释放旧值（重绑丢失 = 泄漏）。挂在 AssignExpr 节点上。
	DropOld bool
	// ClosureNodeID 非零：该变量在闭包体内声明。翻译器把 NIR 闭包函数名
	// 写进模块的 ClosureMarkerNames，注入器据此把 FuncName 改成闭包函数名，
	// 让闭包局部变量的 drop 能落到闭包函数里（而不是泄漏）。
	ClosureNodeID core.NodeID
	DropKind  string // 释放方式（core.Drop* 常量，空串 = 不释放）
	// DropType 结构化析构/克隆描述（§8 D3）。
	DropType   *core.DropType
	NeedAlloc  bool
	LocalAlloc bool // 初始化为本文件字面量（分配点在翻译器 → 可进作用域 arena）
	NeedDrop   bool
	DropPos    core.SourcePos
	DropReason DropReason
	IsMoved    bool
	MovePos    core.SourcePos
	IsBorrowed bool
	BorrowKind BorrowKind
	Captured   bool // 被闭包捕获 → 不自动释放（防止闭包持有悬空指针）
	// 用户自定义析构（约定：impl 中的 fn drop）：作用域结束时改调该函数
	// 而不是 desc 深释放。句柄类包装（sync.*）由它释放句柄。
	DropperFn string
	// PooledFree：内建 Option<T> 本体由运行时 Option 池分配，释放走
	// nsoar_option_free（回收复用）而非 free。仅对 chan.recv/select 绑定
	// 的 Option 变量置位（HeapBody）。
	PooledFree bool
	// AutoSpsc：该 chan.new 构造点在编译期可证明「单发送者 + 单接收者」，
	// 翻译器据此发射 nsoar_chan_new_spsc（位置推进免原子 RMW）。
	// 判定见 semantic/spsc_detect.go；未置位一律走通用 MPMC。
	AutoSpsc bool
	// Ownership 值的归属（08_并发生命周期模型 §4.1）。
	//
	// 这是归属的**权威来源**（§8：AllocKind 已删除）。LocalAlloc/AllocRef
	// 是分配点/来源的派生标志，新代码优先读 Ownership。
	Ownership Ownership
	// OwnershipSet 标记 Ownership 已被显式设置（Ownership 的零值是
	// OwnNone，无法区分"未设置"与"显式无归属"）。
	OwnershipSet bool
	// RegionID 变量所属 region 的编译期编号（MAL §3）。0 = 非 region 归属
	// （堆/栈/共享/借用，物理位置由 Ownership 决定）；>0 = 该变量的对象
	// 分配在第 N 号 region（词法作用域）里，作用域结束整段回退。
	//
	// 由 borrow_checker.finalizeOwned 在逃逸分析终判后写入（OwnInRegion
	// 且非 AllocRef 的本函数 arena 字面量）；NIR 的 region 元数据与句柄
	// region_id 来源。
	RegionID int
	// ChanReceiverOnly 该 chan.new 构造出的句柄在作用域内**只用于接收**
	// （§5.2.2 端点角色推导）。翻译器据此发射不计发送端计数的构造器，
	// 使「spawn 生产者后自己收」的形态能自动关闭（§5.2.1）。
	ChanReceiverOnly bool
	// BorrowView 该变量是 §9.1 的**借用视图**（区域所有者元素/字段/迭代
	// 变量）：不拥有、不释放、不能整体逃逸；翻译器直接绑定句柄（跳过克隆）。
	BorrowView bool
	// ValueNoClone 内联值类型结构体的**副本省略**优化：宿主在本函数内只读
	// 且视图不被写/不逃逸时，绑定共享本体（值语义可观察等价）。
	// 与 BorrowView 区分：值类型没有对象身份，不适用借用登记/写穿透规则。
	ValueNoClone bool
}

// Ownership 派生查询（§8：AllocKind / AllocRef 删除后，分配位置与来源
// 统一由 Ownership 表达）。
//
//   - OnStack：本体在栈帧，drop 只释放堆字段、不 free 本体；
//   - InLocalRegion：本函数 arena 里的字面量数组/Map；
//   - InRegion：含被调方帧继承值（OwnInCalleeRegion），语义是「本体不归
//     本变量 free」。
func (m *NodeMarker) OnStack() bool {
	return m != nil && m.Ownership == OwnOnStack
}

func (m *NodeMarker) InLocalRegion() bool {
	return m != nil && m.Ownership == OwnInRegion
}

func (m *NodeMarker) InRegion() bool {
	return m != nil && (m.Ownership == OwnInRegion || m.Ownership == OwnInCalleeRegion)
}

// InCalleeRegion 值本体在被调方 arena 帧（区域继承返回值）。
func (m *NodeMarker) InCalleeRegion() bool {
	return m != nil && m.Ownership == OwnInCalleeRegion
}

// MemoryMarkers 语义分析输出的内存标记表
type MemoryMarkers struct {
	markers map[core.NodeID]*NodeMarker
}

// NewMemoryMarkers 创建空的内存标记表
func NewMemoryMarkers() *MemoryMarkers {
	return &MemoryMarkers{
		markers: make(map[core.NodeID]*NodeMarker),
	}
}

// Get 获取节点的内存标记（不存在返回 nil）
func (mm *MemoryMarkers) Get(id core.NodeID) *NodeMarker {
	return mm.markers[id]
}

// MarkAssume 把调用节点标记为编译期契约 `assume(cond)`。
func (mm *MemoryMarkers) MarkAssume(id core.NodeID) {
	m := mm.markers[id]
	if m == nil {
		m = &NodeMarker{NodeID: id}
		mm.markers[id] = m
	}
	m.Assume = true
}

// MarkImplicitChanCopy 标记通道 send 的裸移动类型实参：翻译器深拷贝后
// 发送，源变量保持可用（MAL §9.4 透明拷贝回退）。
func (mm *MemoryMarkers) MarkImplicitChanCopy(id core.NodeID) {
	m := mm.markers[id]
	if m == nil {
		m = &NodeMarker{NodeID: id}
		mm.markers[id] = m
	}
	m.ImplicitChanCopy = true
}

// CopyAssumeTo 把本表里的 assume 标记并入 dst。
//
// 泛型单态化的语义分析产出独立 marker 表（同一份 AST 的多个特化不能共享
// DropDesc），但翻译器只持有主表。assume 不依赖特化类型，可以安全合并：
// 同一 AST 节点的 assume 标记对所有特化都相同。
func (mm *MemoryMarkers) CopyAssumeTo(dst *MemoryMarkers) {
	if mm == nil || dst == nil {
		return
	}
	for id, m := range mm.markers {
		if m.Assume {
			dst.MarkAssume(id)
		}
	}
}

// IsLocalRegionByName 按变量名 + 函数名判断该变量是否落在**本函数 arena**
// （OwnInRegion 且不是被调方帧的继承值）。翻译器据此为 `reserve` 选择
// arena 入口（arena 内存不能 realloc）。
//
// 用途与旧 GetAllocKindByName 相同：翻译器与语义层用两份 AST（NodeID 不
// 通用），只能按名字查。查不到按堆处理（保守，堆版 reserve 是正确的）。
func (mm *MemoryMarkers) IsLocalRegionByName(varName, funcName string) bool {
	for _, m := range mm.markers {
		if m.VarName == varName && m.FuncName == funcName {
			return m.Ownership == OwnInRegion
		}
	}
	for _, m := range mm.markers {
		if m.VarName == varName {
			return m.Ownership == OwnInRegion
		}
	}
	return false
}

// Set 设置节点的内存标记
func (mm *MemoryMarkers) Set(id core.NodeID, marker *NodeMarker) {
	mm.markers[id] = marker
}

// GetOrCreate 获取或创建节点的内存标记
func (mm *MemoryMarkers) GetOrCreate(id core.NodeID) *NodeMarker {
	if m, ok := mm.markers[id]; ok {
		return m
	}
	m := &NodeMarker{NodeID: id}
	mm.markers[id] = m
	return m
}

// All 获取所有标记
func (mm *MemoryMarkers) All() map[core.NodeID]*NodeMarker {
	return mm.markers
}

// Count 获取标记数量
func (mm *MemoryMarkers) Count() int {
	return len(mm.markers)
}

// MarkAllocWithName 标记节点需要分配（带变量名）。
// 初始归属由逃逸分析在 ExitScope/finalizeOwned 终判（§8：不再携带分配类别）。
func (mm *MemoryMarkers) MarkAllocWithName(id core.NodeID, name string) {
	m := mm.GetOrCreate(id)
	m.NeedAlloc = true
	m.VarName = name
}

// MarkDrop 标记节点需要释放
func (mm *MemoryMarkers) MarkDrop(id core.NodeID, pos core.SourcePos, reason DropReason) {
	m := mm.GetOrCreate(id)
	m.NeedDrop = true
	m.DropPos = pos
	m.DropReason = reason
}

// MarkMove 标记节点所有权转移
func (mm *MemoryMarkers) MarkMove(id core.NodeID, pos core.SourcePos) {
	m := mm.GetOrCreate(id)
	m.IsMoved = true
	m.MovePos = pos
}

// MarkBorrow 标记节点被借用
func (mm *MemoryMarkers) MarkBorrow(id core.NodeID, kind BorrowKind) {
	m := mm.GetOrCreate(id)
	m.IsBorrowed = true
	m.BorrowKind = kind
}
