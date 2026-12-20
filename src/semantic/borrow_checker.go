package semantic

import (
	"Nsoar/core"
	"fmt"
	"sort"
)

// ============================================================================
// 借用检查器（Borrow Checker）
// 参考 Rust 的借用检查机制，追踪变量的所有权和借用状态
// ============================================================================

// BorrowInfo 借用信息
type BorrowInfo struct {
	Kind     BorrowKind
	Pos      core.SourcePos
	FuncName string // 借用发生的函数名
}

// BorrowVariableState 变量的完整状态（D362：三层模型）。
//
// Info 里的 State/Borrow/Init 三层的语义见 ownership_model.go。
// 其余字段是诊断与内存管理所需的附加信息（位置、释放方式、归属函数等），
// 不参与状态推导。
type BorrowVariableState struct {
	Name string
	// Info 三层状态：所有权 / 借用 / 初始化。
	// 状态判断必须走 Info.canXxx()，不要直接比较 Info.State——
	// 直接比较会漏掉借用层与初始化层的约束。
	Info       OwnershipInfo
	Borrows    []BorrowInfo   // 活跃借用的明细（诊断用；Info.Borrow 是它的摘要）
	MovePos    core.SourcePos // 所有权转移的位置
	MoveReason string         // 转移原因（如「Task 句柄已被 wait() 消费」），用于后续诊断
	DropPos    core.SourcePos // 释放的位置
	ScopeLevel int            // 所在作用域层级
	// RegionLevel 变量声明时所属 region 的编译期编号（MAL §3：编译器为每个
	// 词法作用域自动创建 region）。初值 = 声明时的 scopeLevel；最终是否
	// 落进 region（而非堆/栈）由 finalizeOwned 的逃逸分析终判决定。
	//
	// 与 ScopeLevel 的区别：ScopeLevel 是借用检查器的**活性追踪**（判断变量
	// 何时离开作用域）；RegionLevel 是 region 归属的**持久记录**（定型后写
	// 入 NodeMarker.RegionID，供 NIR/codegen 携带 region 语义）。两者在
	// 声明时相同，之后 ScopeLevel 随进出作用域变化、RegionLevel 不变。
	RegionLevel int
	EverMoved   bool        // 曾经被 move（即使后来重新初始化也不能进 arena/栈）
	AllocNodeID core.NodeID // 声明节点 ID（drop 标记挂在该节点上）
	DropKind    string      // 释放方式（core.Drop* 常量，空串 = 不释放）
	// DropType 结构化析构/克隆描述（§8 D3）。
	DropType *core.DropType
	// DeclLoopDepth 声明时所在的循环嵌套深度。
	// move 时若「当前循环深度 > 声明时深度」，说明这个变量在循环**外**声明、
	// 在循环**内**被转移——第二轮迭代会读到第一轮已释放的值，必须拒绝。
	DeclLoopDepth int
	// FieldCount 结构体字段总数（用于判断「所有字段都移走」→ 整体 OwnMoved）。
	// 0 表示未知（非结构体或未登记），此时永不退化为整体 move（安全方向）。
	FieldCount int
	HeapBody   bool // 结构体本体恒在堆（内建 Option<T>）→ 作用域结束整体 free
	// FrameBody：本体在**任务帧/调用方栈**里（chan.recv 的无分配 Option，
	// D266）。作用域结束时**不能** free——它根本不是 malloc 出来的。
	FrameBody bool
	// EscapesAsArg：变量的值被作为**实参**交给被调方（可能被写进容器或
	// 结构体字段）。本体因此不能在当前帧的栈上——被调方持有的指针会在本帧
	// 返回后悬垂。但所有权仍然属于当前作用域（实参不转移所有权，
	// 08_array.md §8），所以**照常释放本体**，只是释放位置改到堆上。
	//
	// 与 EverMoved 的区别：EverMoved 表示「所有权已经交出去了，本作用域不再
	// 释放」；EscapesAsArg 只影响**分配位置**，不影响释放。两者混用会漏掉
	// 释放（泄漏）或重复释放（`generics/34` 里 `Box<i64>` 的栈本体被
	// nsoar_drop_desc free → ASan attempting free on non-malloc address）。
	EscapesAsArg bool
	// ValueHeapBody 纯值结构体变量，但初值来自**非继承函数返回**：翻译层
	// 返回的是独立堆副本（不是调用方 arena 帧），变量必须按堆所有权释放本体。
	// 典型：`fn ident(p P) : P { r> p }`；`val q := ident(p)`。
	ValueHeapBody bool
	// ---- §9.1 借用视图（方案 A）----
	// BorrowView 该变量是 `host[i]` / `host.field` / `m[k]` 的**借用绑定**：
	// 不拥有对象、不释放、不能作为整体值逃逸；对象归宿主所有。
	BorrowView bool
	// ViewHost/ViewKey 借用来源（宿主变量名 / 元素下标或字段名）。
	ViewHost string
	ViewKey  string
	// ForceCopy 借用视图在后续使用中需要作为整体值（逃逸/返回值/传参等）：
	// 线性核心要求编译器在声明点物化为独立副本，而不是报错。
	ForceCopy bool
	// ViewDropKind 视图若被 ForceCopy 转成拥有型副本时使用的释放方式
	// （声明时的 dropKindOfType 结果；BorrowView 分支会暂时清空 DropKind）。
	ViewDropKind string
	// BorrowedFromClosure 闭包形参：调用方值的**借用**（15_generics §8：
	// 函数值调用不转移实参所有权）。不拥有、不释放；在转移位置由翻译器
	// 按借用视图物化独立副本（closureBorrowParams）。
	BorrowedFromClosure bool
	// IterVar 该变量是 for-in 的迭代/索引变量（每轮迭代**重新绑定**一个
	// 新值，不是循环外声明的持久变量）。所以「循环内移动循环外变量」的
	// 诊断对它不适用：`for c in xs { consume(c) }` 里 consume 若消费了
	// 形参（比如 move 了它的字段），移动的是**本轮**的迭代绑定。
	// 见 loopMoveDiag 的跳过条件。
	IterVar bool
	// RegionOwnerBody 该值的类型是**区域所有者**（core.IsRegionOwner）：
	// 结构体带数组/Map 字段、带载荷枚举、泛型实例。翻译层对这类值用
	// struct.new 在 region 中分配本体（句柄表示），本体**不在栈帧内**——
	// 作用域收尾必须 free 本体，不能按「栈本体」只释放字段。
	RegionOwnerBody bool
	// ValType 声明/形参的静态类型（析构描述按字段名屏蔽「已 .move() 的
	// 字段」时用；DropType.Fields 与 Type.Fields 同序）。
	ValType *core.Type
}

// BorrowChecker 借用检查器
type BorrowChecker struct {
	variables  map[string]*BorrowVariableState
	diags      *core.Diagnostics
	scopeLevel int
	markers    *MemoryMarkers
	// loopDepth 当前循环嵌套深度（由语义层在进入/离开循环体时维护）。
	// 与变量的 DeclLoopDepth 比较，用于拒绝「循环外声明、循环内 move」。
	loopDepth int
	// loopMoves 每层循环内「被 move 但尚未重新初始化」的变量（按循环深度分栈）。
	//
	// 为什么需要：`left = Expr.Add(left, right)` 是递归下降解析器的标准写法——
	// 每轮把 left move 进新节点、又立刻重新赋值，完全安全。若在 move 处直接
	// 拒绝（初版做法），这类代码就无法编译。
	//
	// 判据：move 时若在循环内，先登记到当前层；ResetVariable（重新赋值）
	// 时从所有层移除；ExitLoop 时该层仍剩下的才报错——它们才是「第二轮会
	// 读到已释放值」的真问题。
	loopMoves []map[string]core.SourcePos
	// suppressLoopMove 为真时，循环内的 move 不登记到 loopMoves。
	// 用于 `r>`（停止并返回整个函数）值求值：该路径终止当前函数，循环不会
	// 再进入下一轮，不存在「第二轮读到已释放值」——例如词法器 readString 里
	// `if ch==0 { r> token.New(..., pos, ...) }`（pos 逃逸进 Token 被 move）。
	// 漏掉这个豁免会把合法的「循环体内 `r>` 之后的 move」误报为错误。
	suppressLoopMove bool
	// allocFragID 给「部分 move 屏蔽副本」分配新的描述片段号（由 Analyzer
	// 注入；nil 时退回沿用原 FragID 的旧行为，仅用于独立单测）。
	allocFragID func(node *core.DropType) int
}

// NewBorrowChecker 创建新的借用检查器
func NewBorrowChecker(diags *core.Diagnostics, markers *MemoryMarkers) *BorrowChecker {
	return &BorrowChecker{
		variables:  make(map[string]*BorrowVariableState),
		diags:      diags,
		scopeLevel: 0,
		markers:    markers,
	}
}

// EnterScope 进入新作用域
func (bc *BorrowChecker) EnterScope() {
	bc.scopeLevel++
}

// BeginFunction 函数分析开始：隔离变量状态表（同名变量不得跨函数污染），
// 返回外层状态表供 EndFunction 恢复。
func (bc *BorrowChecker) BeginFunction() map[string]*BorrowVariableState {
	saved := bc.variables
	bc.variables = make(map[string]*BorrowVariableState)
	return saved
}

// EndFunction 函数分析结束：恢复外层状态表
func (bc *BorrowChecker) EndFunction(saved map[string]*BorrowVariableState) {
	bc.variables = saved
}

// BeginClosure 进入闭包体分析：在**副本**状态表上分析。
//
// 为什么是副本而不是空表：捕获的外层变量仍需可见（UseVariable/捕获借用标记），
// 但又不能让闭包局部变量（包括与外层同名的声明）污染外层状态。
//
// 返回外层状态表供 EndClosure 恢复。
func (bc *BorrowChecker) BeginClosure() map[string]*BorrowVariableState {
	saved := bc.variables
	bc.variables = make(map[string]*BorrowVariableState, len(saved))
	for name, st := range saved {
		cp := *st
		cp.Borrows = append([]BorrowInfo(nil), st.Borrows...)
		bc.variables[name] = &cp
	}
	return saved
}

// EndClosure 结束闭包体分析：定型闭包局部变量并把捕获状态传播回外层。
func (bc *BorrowChecker) EndClosure(saved map[string]*BorrowVariableState,
	closureNodeID core.NodeID, pos core.SourcePos) {
	for name, st := range bc.variables {
		if outer, ok := saved[name]; ok && outer.AllocNodeID == st.AllocNodeID {
			// 外层变量的副本：把借用/移动状态写回外层（捕获标记、Moved 等）。
			outer.Info = st.Info
			outer.Borrows = st.Borrows
			outer.EverMoved = st.EverMoved
			outer.MovePos = st.MovePos
			outer.ForceCopy = st.ForceCopy
			outer.HeapBody = st.HeapBody
			outer.FrameBody = st.FrameBody
			continue
		}
		// 闭包局部变量（含遮蔽外层同名变量）：按闭包体作用域收尾定型。
		if st.Info.canDrop() {
			bc.finalizeOwned(st, pos)
		}
		if st.AllocNodeID != core.InvalidNodeID {
			if m := bc.markers.Get(st.AllocNodeID); m != nil {
				m.ClosureNodeID = closureNodeID
			}
		}
	}
	bc.variables = saved
}

// SetMarkers 更换借用检查器写入的 marker 表，返回旧表
// （泛型特化补分析时写入独立表，避免与主程序/其他特化的 NodeID 冲突）
func (bc *BorrowChecker) SetMarkers(mm *MemoryMarkers) *MemoryMarkers {
	old := bc.markers
	bc.markers = mm
	return old
}

// ExitScope 退出作用域 — 为作用域内仍持有的堆变量标记释放
func (bc *BorrowChecker) ExitScope(pos core.SourcePos) {
	for _, state := range bc.variables {
		// 能否释放由 canDrop() 判定（三层模型）：已初始化 + 持有独占所有权。
		// OwnShared（共享引用）由引用计数管理，编译器不直接 drop。
		if state.ScopeLevel == bc.scopeLevel && state.Info.canDrop() {
			bc.finalizeOwned(state, pos)
		}
	}
	bc.scopeLevel--
}

// finalizeOwned 把一个在作用域结束时仍持有所有权的变量定型为待释放：
// 状态置 OwnDropped，并按逃逸分析结果写 NeedDrop / Ownership 标记。
func (bc *BorrowChecker) finalizeOwned(state *BorrowVariableState, pos core.SourcePos) {
	// 闭包形参是调用方值的借用：不拥有、不释放（使用点复制由翻译器完成）。
	if state.BorrowedFromClosure {
		if m := bc.markers.Get(state.AllocNodeID); m != nil {
			m.Ownership = OwnAsBorrow
			m.OwnershipSet = true
		}
		state.Borrows = nil
		state.Info.Borrow = BorrowFree
		state.Info.State = OwnDropped
		return
	}
	// §9.1 借用视图不拥有对象：作用域结束只解除借用，不登记释放。
	if state.BorrowView {
		if state.ForceCopy {
			// 线性核心：视图在编译期被判定需要独立副本（逃逸/整体使用），
			// 声明点会物化深拷贝 → 这里按普通拥有型变量定型。
			state.BorrowView = false
			state.DropKind = state.ViewDropKind
			if m := bc.markers.Get(state.AllocNodeID); m != nil {
				m.BorrowView = false
				m.ValueNoClone = false
				m.ForceCopy = true
			}
		} else {
			if m := bc.markers.Get(state.AllocNodeID); m != nil {
				m.Ownership = OwnAsBorrow
				m.OwnershipSet = true
			}
			state.Borrows = nil
			state.Info.Borrow = BorrowFree
			state.Info.State = OwnDropped
			return
		}
	}
	// 释放活跃借用（调用点借用应已在调用结束时释放；这里做安全兜底清理）
	state.Borrows = nil
	state.Info.Borrow = BorrowFree
	state.Info.State = OwnDropped
	state.DropPos = pos

	// 堆分配变量（数组/Map/结构体）：标记作用域结束释放
	// 已 move 的变量（State != OwnValid）不会进入本分支 → 由持有者释放
	// 被闭包捕获的变量不释放（闭包可能逃逸 → 泄漏优先于悬垂），但**必须**
	// 落在堆上：arena/栈帧在本函数返回时回收，捕获指针会随之悬垂
	// （实测捕获 arena 数组返回的闭包读到 901 而非 22）。
	if state.DropKind == "" || state.AllocNodeID == core.InvalidNodeID {
		return
	}
	m := bc.markers.Get(state.AllocNodeID)
	if m == nil {
		return
	}
	// 闭包捕获按**值**复制进闭包对象（翻译器 clone/retain 一份独立副本，
	// 由闭包对象的 drop 函数释放）→ 源变量照常在本作用域收尾释放。
	// 此前这里无条件跳过源变量的 drop（「捕获值生命周期交给闭包对象」），
	// 而闭包捕获槽是借用、闭包 drop 不释放 → 每个被捕获对象永久泄漏
	// （enum/63 捕获枚举、function/57 捕获闭包实测）。
	//
	// 例外：带用户析构的资源包装（sync.*）按身份共享，不能复制也不能由
	// 源作用域释放（句柄所有权在闭包借用期间仍被使用）→ 维持不释放。
	if m.Captured && m.DropperFn != "" {
		m.NeedDrop = false
		m.LocalAlloc = false
		return
	}
	m.NeedDrop = true
	m.DropKind = state.DropKind
	m.DropType = state.DropType
	m.DropPos = pos
	m.DropReason = DropScopeEnd
	// 部分 move（InitPartiallyMoved）：整型描述会连同**已交出**的字段一起
	// 释放 → 双重释放。把已移动的字段在描述里屏蔽为惰性，只释放剩余字段
	// 与本体。描述无法按名屏蔽时保守跳过整块释放（只泄漏、不悬垂）。
	// 屏蔽副本必须分到**新的 FragID**（allocFragID）：沿用原类型的编号会
	// 让递归结构体的深层同名实例也读到屏蔽版片段 → 深层字段少释放。
	if len(state.Info.MovedFields) > 0 {
		if masked := maskMovedFields(state.DropType, state.ValType,
			state.Info.MovedFields, bc.allocFragID); masked != nil {
			m.DropType = masked
		} else {
			m.NeedDrop = false
			return
		}
	}

	// 分配位置终判（逃逸分析）：进入本分支已保证未 move 未捕获。
	// - 结构体本体尺寸编译期已知 → 栈；纯标量字段连释放都省略
	// - 数组/Map 且分配点是字面量（翻译器发射分配）→ 作用域 arena
	// - 其余（调用返回/借用视图等分配点在被调方）→ 堆
	// 曾被 move 的变量一律堆分配：其指针可能仍被其他变量持有，
	// 不能让它落进 arena/栈（否则接收方按堆释放会 free 非堆内存）
	if m.DropperFn != "" {
		// 用户自定义析构（sync.* 等句柄包装）：调用户析构函数释放句柄，
		// 本体是栈/arena 值不 free，也与 desc 深释放无关。
		// 必须排在 OwnInCalleeRegion 之前：句柄不是 arena 内存，arena 回滚
		// 回收不了它。
		m.NeedDrop = true
		// **曾被 move 的带析构结构体必须堆分配**。
		//
		// 带析构结构体在函数内被 `r>` 返回 / move 给别的变量后，接收方在
		// 本作用域结束后仍持有它的本体。若本体是栈（AllocStack），函数返回
		// 后栈槽被复用，接收方读到的是垃圾（实测 sync.Semaphore.New 把栈
		// 本体返回给调用方，`s.Release()` 读 `s.h` 时栈已被 fmt.Println 覆盖，
		// 触发「同步原语：空句柄」panic——因为栈槽内容不再是句柄）。
		//
		// 带析构结构体本体必须能在栈帧外存活 → move 过就改堆。
		// **带用户析构的结构体一律堆本体**：它可能在函数内被 move/返回，
		// 接收方在本作用域结束后仍持有本体（栈槽会被复用）；而且「被 move
		// 的源」与「接收方」需要一致的表示——源被 move 后就堆分配，接收方
		// 若按栈本体收尾（DropStack）就不会 free 这份堆本体 → 每次 move 泄漏
		// 一份本体。因此：被 move 过、或初值来自被 move 的源（ValueHeapBody）
		// 时按堆所有权（用户 drop 之后由降低层 free 本体）；否则本体仍在帧/
		// arena 里（如 sync.WaitGroup.New() 的区域继承返回），只调用户析构、
		// 不 free 本体。
		if state.EverMoved || state.ValueHeapBody {
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.LocalAlloc = false
		} else {
			m.Ownership = OwnOnStack
			m.OwnershipSet = true
		}
	} else if m.InCalleeRegion() {
		// 区域继承函数的返回（OwnInCalleeRegion）：本体与嵌套结构体本体在
		// 调用方的 arena 帧中，由块回滚整体回收——`release_desc` 走
		// `structdrop`，对 arena 句柄只调 `static_free_handle`（no-op），
		// 不会 free 本体，安全。
		//
		// 但**字段里的堆资源**（Map/string/数组）是独立分配：Map 恒在静态
		// region（`mapNew`）、string 在堆，都不随 arena 回滚。漏掉就是每个
		// 区域继承返回的结构体都泄漏这些字段（实测 `NewChecker` 返回的
		// Checker 有多个 Map 字段，单文件即泄漏数十个 Map header）。
		// 线性所有权的「恰好一次释放」对字段同样成立。
		//
		// **容器本体**（数组的 cell+数据段、Map header）同样是独立分配：
		// 区域继承函数里的数组在扩容时若不在块尾会逃逸到静态 region
		// （`pushEscapeGrow`），不随调用方帧回滚。`dropTypeNeedsRelease`
		// 只看「堆内容」（string/func/Map/用户析构），对 `[]i64` 这类纯标量
		// 元素数组返回 false → 此前 NeedDrop=false，注入器整条跳过 →
		// 每帧泄漏（实测 soar 的 StyleTree 5 个 `[]…` 字段：节点数 ≥17 触发
		// 扩容逃逸 → 8.9KB/帧）。必须连同容器本体一起判。
		m.OwnershipSet = true
		m.NeedDrop = dropTypeNeedsRelease(state.DropType) ||
			dropTypeHasOwnedContainerIn(state.DropType, map[*core.DropType]bool{})
	} else if state.EverMoved {
		m.Ownership = OwnOnHeap
		m.OwnershipSet = true
		m.LocalAlloc = false
	} else if state.DropKind == core.DropStruct {
		// FrameBody 必须最先判：chan.recv 的 Option 本体在**本任务帧**里
		// （没有与之配对的池分配），只是恰好看上去是内建 Option。若先命中
		// 下方的 Pooled 分支，本地作用域收尾会对帧内地址调 nsoar_option_free
		// → bad-free（实测 esc/95/96/100 通道压力用例 ASan 报
		// 「attempting free on address which was not malloc()-ed」）。
		if state.FrameBody {
			// 帧内本体：本体不 free（没有分配与之配对），但**字段里的堆
			// 资源必须释放**——string/数组/Map/用户析构字段都是独立分配，
			// 漏掉就是每个含这类字段的局部结构体都泄漏（实测 Checker 的
			// 多个 Map 字段泄漏 32 字节 header，单文件即超 100 个）。
			// 线性所有权的「恰好一次释放」对字段同样成立。
			//
			// **容器本体**同样必须算（与 InCalleeRegion 分支同一处修正）：
			// `chan.recv()!` 得到的 `Option<[]i64>` 本体在任务帧里
			// （FrameBody）——`dropTypeNeedsRelease` 对纯标量元素数组返回
			// false → NeedDrop=false → 每轮 recv 的 `[]i64` 数据段没人释放。
			// 实测 40 万轮 @8MB 撞上限（`arena 分配失败`）。
			m.Ownership = OwnOnStack
			m.OwnershipSet = true
			m.NeedDrop = dropTypeNeedsRelease(state.DropType) ||
				dropTypeHasOwnedContainerIn(state.DropType, map[*core.DropType]bool{})
			// 帧内本体是 **stackalloc**（`chanRecvInto` 的 16 字节缓冲），
			// 不是运行时 Option 池的块 → 描述必须去掉 Pooled：否则
			// descfunc 生成的 structdrop 末尾会调 `nsoar_option_free(p)`，
			// 对栈地址 free → ASan bad-free（实测 `chan.recv()!` 2 万轮
			// 崩溃，WSL ASan: attempting free on address which was not
			// malloc()-ed）。只释放字段（value 槽里的容器本体）。
			if m.NeedDrop && m.DropType != nil && m.DropType.Pooled {
				cp := *m.DropType
				cp.Pooled = false
				if bc.allocFragID != nil {
					cp.FragID = bc.allocFragID(&cp)
				}
				m.DropType = &cp
			}
		} else if state.DropType != nil && state.DropType.Pooled {
			// 内建 Option<T>：本体由运行时对象池分配，**任何** Option 绑定
			// （无论载荷是否是标量）都必须走 nsoar_option_free 归还池块。
			// 漏掉就是每个 `val f Option<i64> = Option.None` 泄漏一个池块
			// （esc/109 实测 L1）。
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.PooledFree = true
			m.LocalAlloc = false
		} else if state.ValueHeapBody {
			// 纯值结构体、初值来自非继承函数返回：独立堆副本，变量释放本体。
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.LocalAlloc = false
		} else if state.HeapBody {
			// 内建 Option 本体由运行时 Option 池分配（chan.recv/select）：
			// 按堆管理，释放走池化回收（nsoar_option_free），避免每消息
			// malloc+free（实测约 22ns/对，占通道基准近半）。
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.PooledFree = true
		} else if state.EscapesAsArg {
			// 作为实参交给被调方：本体必须能在本帧返回后存活 → 堆分配；
			// 但所有权仍在当前作用域，照常释放（NeedDrop 保持上面的 true）。
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.LocalAlloc = false
		} else if state.RegionOwnerBody {
			// 区域所有者类型（含容器字段的结构体 / 带载荷枚举 / 泛型实例）：
			// 本体由翻译层用 struct.new 在 region 中分配并以句柄表示，**不在
			// 栈帧内**。OwnOnStack 生成的 DropStack 只释放字段、不 free 本体
			// → 每个局部变量/形参泄漏一份本体（实测 `val e := Node.Empty`
			// 循环 100 万次耗尽 32MB region；`Box{items}` 连同数组一起泄漏）。
			// 因此按堆所有权定型：drop 同时释放本体与字段。
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.LocalAlloc = false
		} else if dropTypeNeedsRelease(state.DropType) {
			m.Ownership = OwnOnStack
			m.OwnershipSet = true
		} else {
			m.Ownership = OwnOnStack
			m.OwnershipSet = true
			m.NeedDrop = false
		}
	} else if m.LocalAlloc && (state.DropKind == core.DropArray || state.DropKind == core.DropMap) {
		if state.EscapesAsArg {
			// 数组/Map 作为**实参**传给被调方：被调方可能 push/set 扩容，
			// 新数据段会分配到被调方自己的 region（它有自己的 region_mark），
			// 返回时 `region_release` 回滚 → 调用方数组悬垂（实测 17-32 个
			// 元素跨扩容点崩溃）。本体必须能在本帧之外存活 → 静态 region
			// 分配（OwnOnHeap 走 arrayNewH/mapNew），drop 时正常释放。
			//
			// 这是**逻辑层**的所有权推导：线性类型要求数据段所有权唯一归属
			// （要么 region 回收、要么 drop 释放），跨归属边界必然出问题。
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.LocalAlloc = false
		} else {
			m.Ownership = OwnInRegion
			m.OwnershipSet = true
			// MAL §3：编译器为每个词法作用域自动创建 region。字面量数组/Map
			// 进声明作用域的 region，作用域结束整段回退（O(1) 水位回退）。
			// RegionLevel 在 RegisterVariable 时已记录 = 声明时的 scopeLevel。
			m.RegionID = state.RegionLevel
		}
	} else {
		m.Ownership = OwnOnHeap
		m.OwnershipSet = true
	}
	// 描述必须与表示一致：OwnOnHeap 的值由翻译层用 struct.new 分配独立
	// 本体（指针），不能再带「内联槽」描述（inline 描述生成的析构是字节级
	// 只释放字段、不 free 本体 → noop 泄漏）。典型：被 move/逃逸的值结构体
	// `Wrap{i128}` 每次构造泄漏 16 字节。
	if m.Ownership == OwnOnHeap {
		m.DropType = nonInlineDropType(m.DropType)
	}
}

// FinalizeBranchLocals 分支作用域结束：为**该分支中新声明**的变量定型释放。
// 路径敏感分析在分支结束后会 Restore(base) 丢弃分支局部的所有权状态；
// 若不在此之前定型 drop 标记，分支内声明的数组/Map/结构体将永远不释放
// （实测 if/switch 分支内字面量逐轮泄漏）。同名遮蔽变量（声明节点不同）
// 也按分支局部处理：Restore 会恢复外层状态，内层实例仍需自己的释放点。
func (bc *BorrowChecker) FinalizeBranchLocals(base borrowSnapshot, pos core.SourcePos) {
	for name, state := range bc.variables {
		if bs, ok := base.states[name]; ok && bs.AllocNodeID == state.AllocNodeID {
			continue // 分支外已有的变量：状态由 Merge 处理
		}
		if state.Info.State != OwnValid {
			continue // 分支内已 move / 已释放
		}
		bc.finalizeOwned(state, pos)
	}
}

// RegisterVariable 注册新变量
// RegisterSharedVariable 登记一个 Shared<T> 变量：所有权状态为 OwnShared。
//
// Shared<T> 是引用计数共享所有权，不能 move（会绕过 clone/drop），
// 也不能直接 drop（必须走 nsoar_shared_drop）。见 ownership_model.go。
func (bc *BorrowChecker) RegisterSharedVariable(name string, nodeID core.NodeID, pos core.SourcePos) {
	bc.finalizeShadowed(name, nodeID, pos)
	bc.variables[name] = &BorrowVariableState{
		Name:          name,
		Info:          newSharedInfo(),
		Borrows:       []BorrowInfo{},
		ScopeLevel:    bc.scopeLevel,
		RegionLevel:   bc.scopeLevel,
		AllocNodeID:   nodeID,
		DeclLoopDepth: bc.loopDepth,
	}
}

func (bc *BorrowChecker) RegisterVariable(name string, nodeID core.NodeID, pos core.SourcePos) {
	// 同名遮蔽：外层/上一作用域的实例如果仍持有所有权，必须先定型释放。
	// bc.variables 以名字为键，直接覆盖会丢失旧实例，函数作用域收尾时只看到
	// 新实例 → 旧实例永远没有 drop 标记（实测循环内 `val k := ...` 之后
	// 又有 `for k in m`：第一处 k 的字符串逐轮泄漏）。旧实例的词法作用域
	// 在新声明处已经结束（之后的同名引用都属于新实例），因此在这里定型。
	bc.finalizeShadowed(name, nodeID, pos)
	bc.variables[name] = &BorrowVariableState{
		Name:          name,
		Info:          newOwnedInfo(),
		Borrows:       []BorrowInfo{},
		ScopeLevel:    bc.scopeLevel,
		RegionLevel:   bc.scopeLevel,
		AllocNodeID:   nodeID,
		DeclLoopDepth: bc.loopDepth,
	}
}

// finalizeShadowed 为被同名新声明遮蔽、仍持有所有权的旧实例定型释放标记。
// 声明节点相同 = 重复注册（泛型特化/重分析），不处理。
func (bc *BorrowChecker) finalizeShadowed(name string, nodeID core.NodeID, pos core.SourcePos) {
	prev, ok := bc.variables[name]
	if !ok || prev == nil || prev.AllocNodeID == nodeID {
		return
	}
	if prev.Info.canDrop() {
		bc.finalizeOwned(prev, pos)
	}
}

// EnterLoop / ExitLoop 维护循环嵌套深度（语义层在分析循环体前后调用）。
// EnterLoop / ExitLoop 维护循环嵌套深度与「待验证的循环内 move」栈。
//
// ExitLoop 时检查本层仍未被重新初始化的 move：这些变量在第二轮迭代时
// 仍是已失效状态，才是真正危险的。被重新赋值过的（`left = f(left)`）已从
// 集合移除，不报错。
func (bc *BorrowChecker) EnterLoop() {
	bc.loopDepth++
	bc.loopMoves = append(bc.loopMoves, map[string]core.SourcePos{})
}

func (bc *BorrowChecker) ExitLoop() {
	if n := len(bc.loopMoves); n > 0 {
		pending := bc.loopMoves[n-1]
		bc.loopMoves = bc.loopMoves[:n-1]
		// 按名字排序保证诊断顺序稳定（map 遍历无序）
		names := make([]string, 0, len(pending))
		for name := range pending {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			bc.diags.Error(pending[name],
				"不能在循环内转移循环外声明的变量 '%s' 的所有权：循环会执行多次，第二次迭代将读取已释放的值（请把声明移入循环体，或在每轮末尾重新赋值）",
				name)
		}
	}
	bc.loopDepth--
}

// markLoopMove 在循环内 move 一个变量时登记，等 ExitLoop 时验证它是否
// 在同一轮内被重新初始化。
func (bc *BorrowChecker) markLoopMove(name string, pos core.SourcePos) {
	if n := len(bc.loopMoves); n > 0 {
		bc.loopMoves[n-1][name] = pos
	}
}

// clearLoopMove 变量被重新初始化：从所有层的待验证集合移除。
func (bc *BorrowChecker) clearLoopMove(name string) {
	for _, m := range bc.loopMoves {
		delete(m, name)
	}
}

// SetDropKind 设置变量的释放方式（core.Drop* 常量，空串表示不自动释放）
func (bc *BorrowChecker) SetDropKind(name, kind string) {
	if state, ok := bc.variables[name]; ok {
		state.DropKind = kind
	}
}

// SetDropType 记录变量类型的结构化描述（§8 D2，与 DropDesc/Table 并行）。
func (bc *BorrowChecker) SetDropType(name string, dt *core.DropType) {
	if state, ok := bc.variables[name]; ok {
		state.DropType = dt
	}
}

// MarkHeapBody 标记结构体本体恒在堆（内建 Option<T>）：作用域结束整体释放。
func (bc *BorrowChecker) MarkHeapBody(name string) {
	if state, ok := bc.variables[name]; ok {
		state.HeapBody = true
	}
}

// SetValueType 记录值的静态类型，并按 core.IsRegionOwner（与翻译层
// isHandleType 同一规则）标记本体是否由翻译层在 region 中分配（句柄表示）。
func (bc *BorrowChecker) SetValueType(name string, t *core.Type) {
	if state, ok := bc.variables[name]; ok {
		state.ValType = t
		state.RegionOwnerBody = core.IsRegionOwner(t, nil)
	}
}

// MarkFrameBody 标记 Option 本体在任务帧内（chan.recv 的无分配路径，D266）：
// 作用域结束时不释放。与 HeapBody 互斥。
func (bc *BorrowChecker) MarkFrameBody(name string) {
	if state, ok := bc.variables[name]; ok {
		state.FrameBody = true
	}
}

// MarkEscapesToContainer 标记变量被**存进容器**（`arr.push(x)` / `m.set(k, x)`
// / `arr[i] = x`），即它的值可能比当前栈帧活得更久。
//
// 为什么必须单独标记：栈/arena 分配的结构体本体是**栈地址**，一旦被 push
// 进堆容器，容器在函数返回后仍持有那个栈指针 → 悬垂读（实测两次
// `addOne(pr, 49/50)` 后两个元素都读到 50：都指向同一个栈槽）；更糟时容器
// 析构会 `free` 一个栈地址，ASan 报
// 「attempting free on address which was not malloc()-ed」。
//
// 与 `MoveVariable` 的区别：`push` 是把**值**放进容器（容器持有自己的那份），
// 不是转移所有权。所以这里只置 `EverMoved`（分配策略按堆处理）与 `HeapBody`，
// **不改 `Info.State`**——变量之后仍可用，也不能报「所有权已转移」。
func (bc *BorrowChecker) MarkEscapesToContainer(name string, pos core.SourcePos) {
	state, ok := bc.variables[name]
	if !ok {
		return // 全局变量或未知名字：全局本就按堆管理
	}
	// 只影响**分配位置**（EscapesAsArg → 堆），不影响所有权与释放：
	// 实参/容器元素并不接管所有权，源变量照常在本作用域结束时释放。
	//
	// **不能动 HeapBody**：它的语义是「内建 Option<T> 本体由运行时对象池
	// 分配」，`finalizeOwned` 命中它会设 `PooledFree = true` → 释放走
	// `nsoar_option_free`。普通结构体套上这个标志会被当成池对象释放
	// （实测 `memory/80_return_in_loop_move_ok` 的 `P` 形参被
	// `nsoar_option_free` → 池元数据越界 → 静默崩溃）。
	state.EscapesAsArg = true
	if state.AllocNodeID != core.InvalidNodeID {
		if m := bc.markers.GetOrCreate(state.AllocNodeID); m != nil && !m.InCalleeRegion() {
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.LocalAlloc = false
		}
	}
	_ = pos
}

// MarkCapturedByClosure 标记变量被闭包捕获，并登记一条**函数生命周期**的
// 不可变借用：闭包对象可以逃逸（存容器/返回/跨函数传递），捕获值必须一直
// 有效到闭包被回收为止——这至少覆盖当前函数，因此借用期 = 函数结束。
//
// 借用的三个后果（与 Rust 借用规则同构）：
//  1. 捕获后不能转移所有权（move/传给可变参数/赋给容器）——否则闭包持有
//     的指针在接收方释放后悬垂（曾实测 exit 139 / ASan UAF）；
//  2. 捕获后不能对变量重新赋值（同理，旧缓冲区被替换/释放）；
//  3. 捕获值的分配方式必须为堆（不得落进 arena/栈），否则函数返回时帧
//     回收会让闭包读已释放内存（曾实测读到 901 而非 22）。
//
// 闭包体内部对捕获变量的**读取**不受影响（不可变借用允许共享读）。
func (bc *BorrowChecker) MarkCapturedByClosure(name string, pos core.SourcePos) {
	state, ok := bc.variables[name]
	if !ok || state.AllocNodeID == core.InvalidNodeID {
		return
	}
	if m := bc.markers.GetOrCreate(state.AllocNodeID); m != nil {
		m.Captured = true
	}
	// 登记函数期借用（每条捕获只登记一次）
	for _, b := range state.Borrows {
		if b.Kind == BorrowCapture {
			return
		}
	}
	state.Borrows = append(state.Borrows, BorrowInfo{
		Kind: BorrowCapture,
		Pos:  pos,
	})
	// 同步借用层摘要（D362）：捕获是**不可变借用**，必须体现在 Info.Borrow 上。
	// 漏掉这一步会让 canMove() 判定为「可 move」——而闭包持有的指针会在
	// 接收方释放后悬垂（实测 memory/48 回归失败）。
	// 若已有可变借用，保持 BorrowWrite（更强）；否则至少升到 BorrowRead。
	if state.Info.Borrow == BorrowFree {
		state.Info.Borrow = BorrowRead
	}
}

// HasClosureBorrow 判断变量是否被闭包捕获（借用期覆盖整个函数）。
func (bc *BorrowChecker) HasClosureBorrow(name string) bool {
	state, ok := bc.variables[name]
	if !ok {
		return false
	}
	for _, b := range state.Borrows {
		if b.Kind == BorrowCapture {
			return true
		}
	}
	return false
}

// MoveVariableWithReason 同 MoveVariable，并记录转移原因，
// 让之后「使用已移动值」的诊断能说明为什么被消费（如 Task.wait）。
func (bc *BorrowChecker) MoveVariableWithReason(name string, nodeID core.NodeID, pos core.SourcePos, reason string) {
	bc.MoveVariable(name, nodeID, pos)
	if state, ok := bc.variables[name]; ok {
		state.MoveReason = reason
	}
}

// UseField 检查字段能否读取（D362 字段级追踪）。
//
// 变量整体失效（move/drop）时由 UseVariable 报错，这里只管「部分移动」
// 场景下该字段是否已被移走。
func (bc *BorrowChecker) UseField(ownerName, fieldName string, pos core.SourcePos) {
	state, ok := bc.variables[ownerName]
	if !ok {
		return
	}
	if state.Info.Init != InitPartiallyMoved {
		return // 整体状态由 UseVariable 负责
	}
	if !state.Info.canReadField(fieldName) {
		bc.diags.Error(pos, "无法读取字段 '%s.%s'：它已经被移动", ownerName, fieldName)
	}
}

// MoveField 转移**结构体的一个字段**的所有权（D362）。
//
// `s.a.move()` 之后：s.a 不可再读，s.b 仍然可用。全部字段移走时
// 整体退化为 OwnMoved。
//
// 为什么需要字段级追踪：Nsoar 的 `obj.field` 默认是借用视图，不产生移动；
// 只有显式 .move()/.share() 才真正交出字段所有权。若把整个 s 标成
// OwnMoved 会误拒 `s.b`；若不动，又会放行 `s.a` 的悬垂访问。
func (bc *BorrowChecker) MoveField(ownerName, fieldName string, pos core.SourcePos) {
	state, exists := bc.variables[ownerName]
	if !exists {
		return
	}
	if !state.Info.canMove() && state.Info.Init != InitPartiallyMoved {
		return // 整体已失效，MoveVariable 那边会报错
	}
	// 字段总数用于判断「是否全部移走」。调用方未提供类型信息时按 0 处理
	// （永不退化为整体 move），这是安全方向：宁可少判也不误判。
	total := 0
	if state.FieldCount > 0 {
		total = state.FieldCount
	}
	state.Info = state.Info.markFieldMoved(fieldName, total)
	// 若本次移动让全部字段移走，变量整体退化为 OwnMoved —— 记下位置，
	// 后续使用该变量时的诊断才能指出「所有权在这里被转移」。
	if state.Info.State == OwnMoved {
		state.EverMoved = true
		state.MovePos = pos
		if state.AllocNodeID != core.InvalidNodeID {
			bc.markers.MarkMove(state.AllocNodeID, pos)
		}
	}
}

// MoveVariable 转移变量所有权。
//
// 能否 move 由 OwnershipInfo.canMove() 统一判定（D362 三层模型）：
// 必须已初始化、持有所有权、且没有任何活跃借用。
// 借用层用 Info.Borrow 而不是 Borrows 切片——后者只用于报错时取位置。
func (bc *BorrowChecker) MoveVariable(name string, nodeID core.NodeID, pos core.SourcePos) {
	if st, ok := bc.variables[name]; ok && st.BorrowedFromClosure {
		// 闭包形参是借用：把它交给拥有型位置时翻译器会复制一份，源保持
		// 有效（不是 move）。这里不做状态变更。
		return
	}
	if st, ok := bc.variables[name]; ok && st.BorrowView {
		if st.ForceCopy {
			// 声明点已经物化了独立副本：它现在就是普通拥有型值，
			// 再次消费按真正的移动处理（否则两个变量都持同一句柄 → 双释放）。
			bc.moveVariableInner(name, nodeID, pos)
			return
		}
		// 线性核心：视图被要求转移所有权（push/返回/传参）时，编译器
		// 在声明点物化独立副本，用户无需写 .clone()。源不需要标 Moved：
		// 后续使用仍看到绑定时的值语义副本。
		st.ForceCopy = true
		return
	}
	bc.moveVariableInner(name, nodeID, pos)
}

func (bc *BorrowChecker) moveVariableInner(name string, nodeID core.NodeID, pos core.SourcePos) {
	state, exists := bc.variables[name]
	if !exists {
		return // 变量不存在，可能是全局变量
	}

	// 循环内转移循环外声明的变量：**先登记，ExitLoop 时验证**。
	//
	// 循环体会执行多次，而语义层只线性扫描一遍。若第一轮 move 后没有重新
	// 初始化，第二轮读到的就是已释放的内存。但 `left = f(left)` 这类写法
	// （递归下降解析器的标准模式）每轮都「move 后立刻重新赋值」，完全安全。
	//
	// 所以不能在这里直接拒绝：登记到 loopMoves，ResetVariable 时移除，
	// ExitLoop 时仍剩下的才报错。
	//
	// **for-in 迭代/索引变量除外**：它们每轮迭代都**重新绑定**一个新值
	// （不是循环外声明的持久变量）——`for c in xs { consume(c) }` 里
	// consume 消费形参（例如 move 了它的字段），移动的是**本轮**绑定。
	if bc.loopDepth > state.DeclLoopDepth && !bc.suppressLoopMove && !state.IterVar {
		bc.markLoopMove(name, pos)
	}

	if state.Info.canMove() {
		// 转移所有权
		state.Info.State = OwnMoved
		// move 后不存在活跃借用（canMove 已保证）；显式清零让三层状态自洽
		state.Info.Borrow = BorrowFree
		state.Borrows = nil
		state.EverMoved = true
		state.MovePos = pos
		bc.markers.MarkMove(nodeID, pos)

		if state.AllocNodeID != core.InvalidNodeID {
			bc.markers.MarkMove(state.AllocNodeID, pos)
			// 保留**类型元数据**（DropKind/DropType）供路径敏感出口释放
			// 合成使用：变量在一条路径被 r> 返回，另一条路径仍存活 →
			// 那条路径必须释放。NeedDrop 不置位（注入器按 IsMoved 跳过静态
			// 释放，避免返回路径重复释放），只补类型描述。
			if m := bc.markers.Get(state.AllocNodeID); m != nil {
				if m.DropKind == "" {
					m.DropKind = state.DropKind
				}
				if m.DropType == nil {
					m.DropType = state.DropType
				}
			}
		}
		// **被 move 的价值必须落在堆上**（接收方会按拥有者释放）。
		//
		// 逃逸分析默认可能把「无堆字段」的值类型结构体定型为 AllocStack
		// （本体在栈上、作用域结束不 free）。一旦它被 move 给别的变量/返回体，
		// 接收方按正常所有权 free 它 —— free 栈地址即
		// 「attempting free on address which was not malloc()-ed」。
		//
		// 实测：memory/56 里 `val pos := Pos{file:"a.nsr", line:7}` 在
		// `if n == 0 { r> Tok{pos: pos} }` 里被移进返回体，pos 若留在栈上，
		// 递归返回后调用方读到的是复用栈槽（输出 140704306896178 这类垃圾）。
		//
		// EverMoved 分支在 finalizeOwned 里也会定型为堆，但那时 drop 展开
		// 已按「未 move」生成；这里提前改掉归属，让翻译器在声明点就
		// 按堆分配（translateStructLitStack 的 canStackStruct 读 Ownership）。
		if state.AllocNodeID != core.InvalidNodeID {
			if m := bc.markers.GetOrCreate(state.AllocNodeID); m != nil && !m.InCalleeRegion() {
				m.Ownership = OwnOnHeap
				m.OwnershipSet = true
				m.LocalAlloc = false
			}
		}
		return
	}

	// 不可 move：按三层状态给出精确诊断
	switch {
	case state.Info.State == OwnMoved:
		bc.diags.Error(pos, "变量 '%s' 的所有权已经被转移（在 %s）",
			name, state.MovePos.String())
	case state.Info.State == OwnDropped:
		bc.diags.Error(pos, "变量 '%s' 已经被释放（在 %s）",
			name, state.DropPos.String())
	case state.Info.State == OwnShared:
		bc.diags.Error(pos, "无法转移变量 '%s' 的所有权：它被共享引用持有（由引用计数管理）", name)
	case state.Info.Borrow != BorrowFree:
		// 借用层阻止 move：取明细给出精确位置
		if len(state.Borrows) > 0 {
			borrow := state.Borrows[0]
			if borrow.Kind == BorrowCapture {
				bc.diags.Error(pos,
					"无法转移变量 '%s' 的所有权：它已被闭包捕获（闭包可能逃逸，转移后闭包读到的是已释放内存）",
					name)
				return
			}
			bc.diags.Error(pos, "无法转移变量 '%s' 的所有权，因为它正在被借用（在 %s）",
				name, borrow.Pos.String())
			return
		}
		bc.diags.Error(pos, "无法转移变量 '%s' 的所有权：它当前有活跃借用", name)
	default:
		bc.diags.Error(pos, "无法转移变量 '%s' 的所有权（状态：%s）",
			name, ownershipStateName(state.Info.State))
	}
}

// BorrowVariable 借用变量。
//
// 规则由 OwnershipInfo 的 canBorrowXxx 给出（三层模型，见 ownership_model.go）：
// 借用层只回答「当前还能不能再借」，所有权/初始化层的约束由 canXxx 统一处理。
func (bc *BorrowChecker) BorrowVariable(name string, kind BorrowKind, nodeID core.NodeID, pos core.SourcePos, funcName string) {
	state, exists := bc.variables[name]
	if !exists {
		return // 变量不存在，可能是全局变量
	}

	// 所有权/初始化层：值必须存在才能借
	if state.Info.State == OwnMoved {
		bc.diags.Error(pos, "无法借用变量 '%s'，因为它的所有权已经被转移（在 %s）",
			name, state.MovePos.String())
		return
	}
	if state.Info.State == OwnDropped {
		bc.diags.Error(pos, "无法借用变量 '%s'，因为它已经被释放（在 %s）",
			name, state.DropPos.String())
		return
	}

	// 借用层：规则由模型统一给出
	if kind == BorrowMutable {
		if !state.Info.canBorrowWrite() {
			if state.Info.Borrow != BorrowFree && len(state.Borrows) > 0 {
				bc.diags.Error(pos, "无法可变借用变量 '%s'，因为它已经被借用（在 %s）",
					name, state.Borrows[0].Pos.String())
			} else {
				bc.diags.Error(pos, "无法可变借用变量 '%s'：它当前不可写（%s）",
					name, ownershipStateName(state.Info.State))
			}
			return
		}
		state.Info.Borrow = BorrowWrite
	} else {
		if !state.Info.canBorrowRead() {
			if state.Info.Borrow == BorrowWrite && len(state.Borrows) > 0 {
				for _, borrow := range state.Borrows {
					if borrow.Kind == BorrowMutable {
						bc.diags.Error(pos, "无法不可变借用变量 '%s'，因为它已经被可变借用（在 %s）",
							name, borrow.Pos.String())
						return
					}
				}
			}
			bc.diags.Error(pos, "无法不可变借用变量 '%s'：它当前不可读", name)
			return
		}
		// 多个不可变借用叠加，状态仍是 BorrowRead
		if state.Info.Borrow == BorrowFree {
			state.Info.Borrow = BorrowRead
		}
	}

	// 添加借用明细（诊断用；Info.Borrow 是它的摘要）
	state.Borrows = append(state.Borrows, BorrowInfo{
		Kind:     kind,
		Pos:      pos,
		FuncName: funcName,
	})

	// 标记借用
	borrowKind := BorrowImmutable
	if kind == BorrowMutable {
		borrowKind = BorrowMutable
	}
	bc.markers.MarkBorrow(nodeID, borrowKind)
}

// UnborrowVariable 释放借用
func (bc *BorrowChecker) UnborrowVariable(name string, kind BorrowKind, pos core.SourcePos) {
	state, exists := bc.variables[name]
	if !exists {
		return
	}

	// 查找并移除借用明细
	for i, borrow := range state.Borrows {
		if borrow.Kind == kind {
			state.Borrows = append(state.Borrows[:i], state.Borrows[i+1:]...)
			break
		}
	}

	// 同步借用层的摘要状态（D362）。
	//
	// 这里**不需要**判断「回到 OwnValid 还是 OwnShared」——那正是旧模型
	// 把借用与所有权压在一层时的问题。借用层只关心「还剩什么借用」：
	//   · 还有可变借用 → BorrowWrite
	//   · 只剩不可变借用 → BorrowRead
	//   · 一个都不剩 → BorrowFree
	state.Info.Borrow = BorrowFree
	for _, borrow := range state.Borrows {
		if borrow.Kind == BorrowMutable {
			state.Info.Borrow = BorrowWrite
			break
		}
		if state.Info.Borrow == BorrowFree {
			state.Info.Borrow = BorrowRead
		}
	}
}

// UseVariable 使用变量。
//
// 可读性由 OwnershipInfo.canRead() 统一给出（三层模型）：
// 未初始化 / 已 move / 已释放 → 不可读。
func (bc *BorrowChecker) UseVariable(name string, pos core.SourcePos) {
	state, exists := bc.variables[name]
	if !exists {
		return // 变量不存在，可能是全局变量
	}

	if state.Info.canRead() {
		return
	}
	switch {
	case state.Info.State == OwnMoved:
		if state.MoveReason != "" {
			bc.diags.Error(pos, "无法使用变量 '%s'：%s（在 %s）",
				name, state.MoveReason, state.MovePos.String())
		} else {
			bc.diags.Error(pos, "无法使用变量 '%s'，因为它的所有权已经被转移（在 %s）",
				name, state.MovePos.String())
		}
	case state.Info.State == OwnDropped:
		bc.diags.Error(pos, "无法使用变量 '%s'，因为它已经被释放（在 %s）",
			name, state.DropPos.String())
	default:
		bc.diags.Error(pos, "无法使用变量 '%s'（状态：%s）", name,
			ownershipStateName(state.Info.State))
	}
}

// CheckAssignment 检查赋值操作。
// 左侧允许已被 move：`x = fresh` 是重新初始化（Rust 同语义），
// 随后由 ResetVariable 恢复 valid 状态。
func (bc *BorrowChecker) CheckAssignment(leftName string, rightName string, pos core.SourcePos) {
	// 右侧值必须可读（三层模型：未初始化/已 move/已释放都不可读）
	if rightState, exists := bc.variables[rightName]; exists && !rightState.Info.canRead() {
		switch rightState.Info.State {
		case OwnMoved:
			bc.diags.Error(pos, "无法使用已移动的变量 '%s' 进行赋值", rightName)
		case OwnDropped:
			bc.diags.Error(pos, "无法使用已释放的变量 '%s' 进行赋值", rightName)
		default:
			bc.diags.Error(pos, "无法使用变量 '%s' 进行赋值：它还没有被初始化", rightName)
		}
		return
	}
	// 左侧：若变量已存在且当前有活跃借用，不能直接覆盖（借用期间写原值
	// 会让借用方看到被替换前的旧值或已释放的旧值）。
	if leftState, exists := bc.variables[leftName]; exists && !leftState.Info.canWrite() {
		if leftState.Info.State == OwnValid && leftState.Info.Borrow != BorrowFree {
			bc.diags.Error(pos, "无法给变量 '%s' 赋值：它正在被借用", leftName)
			return
		}
	}
}

// borrowSnapshot 借用/所有权状态快照（分支路径分析用）
type borrowSnapshot struct {
	states map[string]BorrowVariableState
	moved  map[core.NodeID]bool
}

// Snapshot 保存当前所有权状态（含声明节点上的 move 标记）
func (bc *BorrowChecker) Snapshot() borrowSnapshot {
	s := borrowSnapshot{
		states: make(map[string]BorrowVariableState, len(bc.variables)),
		moved:  make(map[core.NodeID]bool),
	}
	for k, v := range bc.variables {
		cp := *v
		cp.Borrows = append([]BorrowInfo(nil), v.Borrows...)
		s.states[k] = cp
		if v.AllocNodeID != core.InvalidNodeID {
			if m := bc.markers.Get(v.AllocNodeID); m != nil {
				s.moved[v.AllocNodeID] = m.IsMoved
			}
		}
	}
	return s
}

// Restore 回到快照状态（分支分析前重置；丢弃分支内新声明的变量）
func (bc *BorrowChecker) Restore(s borrowSnapshot) {
	bc.variables = make(map[string]*BorrowVariableState, len(s.states))
	for k, v := range s.states {
		cp := v
		bc.variables[k] = &cp
	}
	for id, moved := range s.moved {
		if m := bc.markers.Get(id); m != nil {
			m.IsMoved = moved
		}
	}
}

// Merge 合并分支结果：只要任一可达分支 move 了变量，合流后视为 moved；
// 否则保持 valid。base 提供变量集合，branches 为可达分支的终态快照。
func (bc *BorrowChecker) Merge(base borrowSnapshot, branches ...borrowSnapshot) {
	for name, bst := range base.states {
		moved := false
		var movePos core.SourcePos
		for _, s := range branches {
			bs, ok := s.states[name]
			if !ok || bs.AllocNodeID != bst.AllocNodeID {
				// 分支内同名新声明（遮蔽）不是同一个变量。
				continue
			}
			if bs.Info.State == OwnMoved {
				moved = true
				if movePos.Line == 0 {
					movePos = bs.MovePos
				}
			}
		}
		state := bc.variables[name]
		if state == nil {
			continue
		}
		if moved {
			state.Info.State = OwnMoved
			state.EverMoved = true
			state.MovePos = movePos
			state.Borrows = nil
			state.Info.Borrow = BorrowFree
			if state.AllocNodeID != core.InvalidNodeID {
				if m := bc.markers.Get(state.AllocNodeID); m != nil {
					m.IsMoved = true
				}
			}
		} else {
			// 所有权层取**各分支终态**的并集：`bst.Info` 是基线，
			// 分支里的部分字段移动/初始化变化必须通过 mergeInto 合并进来
			// （只用 bst 会把分支内 MoveField 静默丢弃）。
			merged := bst.Info
			for _, s := range branches {
				if bs, ok := s.states[name]; ok {
					// 分支内同名**新声明**（遮蔽）：不是同一个变量，
					// 不能把它的状态合并到外层（否则 match 绑定的释放状态
					// 会污染同名参数）。
					if bs.AllocNodeID != bst.AllocNodeID {
						continue
					}
					merged = merged.mergeInto(bs.Info)
				}
			}
			state.Info = merged
			state.Info.Borrow = BorrowFree
			state.Borrows = nil
			// ForceCopy 是「声明点已物化副本」的事实，与分支内是否再次
			// 消费无关；只要任一路径要求过就必须保留（否则 finalize 当成
			// 纯借用，逃逸值没有克隆 → 悬垂）。
			if bst.ForceCopy {
				state.ForceCopy = true
			}
			for _, s := range branches {
				if bs, ok := s.states[name]; ok && bs.AllocNodeID == bst.AllocNodeID && bs.ForceCopy {
					state.ForceCopy = true
				}
			}
			if state.AllocNodeID != core.InvalidNodeID {
				if m := bc.markers.Get(state.AllocNodeID); m != nil {
					// EverMoved 是粘性的生命周期事实：变量在更早的路径上已被
					// 转移（典型：`if x { r> none }` 之后的另一个 if），本次合流
					// 只是「这条分支没再 move」——不能把 IsMoved 清回 false。
					// 清掉后 PropagateEverMoved 又因 EverMoved 为真而跳过，
					// 注入器就会给已交出去的本体补一条 drop（实测：返回的
					// 空数组在返回前被 nsoar_drop_desc 释放，长度读成垃圾）。
					m.IsMoved = state.EverMoved
				}
			}
		}
	}
}

// PropagateEverMoved 合并分支的「曾经 move」事实（D339）。
//
// EverMoved 是**生命周期属性**而不是路径属性：只要变量在任一路径上被
// move 过，它的本体就可能已经交给别人，分配策略必须按堆处理。
//
// 为什么不能只靠 Merge：总 return / break 的分支不参与 Merge（它们之后的
// 状态无意义），但它们在分支内**做过**的 move 仍必须记下来。漏记时
//
//	val pos := Pos { file: "abc", line: 1 }
//	if n == 0 { r> Tok { typ: 0, pos: pos } }   // ← move 发生在这里
//	r> next(n - 1)
//
// 里的 pos 会被判成**栈本体**（EverMoved 被 Restore 丢弃 → finalizeOwned
// 走 AllocStack），而它的地址已写进返回的结构体 → 函数返回即悬垂。
// 递归时下层调用复用同一栈槽，读到的就是下层的垃圾（实测 pos.file 变成空）。
//
// 调用方传入**全部分支**的快照（含已退出分支），本方法只做单向置位，
// 不改变当前所有权状态。必须在 Merge **之后**调用：Merge 对未 move 的
// 可达分支会重置 IsMoved，先置位会被它覆盖。
//
// 同时置 marker.IsMoved：注入器据此**跳过作用域结束的 drop**。
// 这是必需的——drop 是按变量名在作用域结束处统一发射的，无法表达
// 「这条路径已 move、那条路径没 move」。选「不 drop」（泄漏方向安全），
// 否则 move 的那条路径会在返回体仍引用该内存时把它释放掉（悬垂）。
func (bc *BorrowChecker) PropagateEverMoved(snaps ...borrowSnapshot) {
	for name, state := range bc.variables {
		if state.EverMoved {
			continue
		}
		moved := false
		var movePos core.SourcePos
		for _, s := range snaps {
			bs, ok := s.states[name]
			if !ok {
				continue
			}
			if bs.EverMoved || bs.Info.State == OwnMoved {
				moved = true
				if movePos.Line == 0 {
					movePos = bs.MovePos
				}
			}
		}
		if !moved {
			continue
		}
		state.EverMoved = true
		if state.AllocNodeID != core.InvalidNodeID {
			bc.markers.MarkMove(state.AllocNodeID, movePos)
		}
	}
}

// ResetVariable 赋值重新初始化：恢复 valid 状态并清除 move 标记
// （否则作用域结束会因旧 marker.IsMoved 跳过释放 → 新值泄漏）
func (bc *BorrowChecker) ResetVariable(name string) {
	state, ok := bc.variables[name]
	if !ok {
		return
	}
	// 重新初始化：三层状态全部回到「全新声明」的样子（D362）。
	// 用 newOwnedInfo() 而不是逐字段赋值——以后给模型加层（如 OwnShared
	// 的引用计数）时，这里自动跟上，不会漏。
	state.Info = newOwnedInfo()
	// 重新初始化也意味着「值的来源形状」改变：旧的视图/本体位置标志
	// 不能沿用（例如 Option 变量被赋成 chan.recv 的帧内本体，或视图变量
	// 被赋成全新堆数组）。调用方按右侧类型重新登记必要标志。
	state.BorrowView = false
	state.ViewHost = ""
	state.ViewKey = ""
	state.ViewDropKind = ""
	state.ForceCopy = false
	state.HeapBody = false
	state.FrameBody = false
	// 重新初始化：从「循环内待验证 move」集合移除（`left = f(left)` 安全）
	bc.clearLoopMove(name)
	state.Borrows = nil
	state.MovePos = core.SourcePos{}
	if state.AllocNodeID != core.InvalidNodeID {
		if m := bc.markers.Get(state.AllocNodeID); m != nil {
			m.IsMoved = false
			m.BorrowView = false
			m.ForceCopy = false
			m.PooledFree = false
			// 赋值右侧按常规表达式分配（字面量/调用 → 堆）；
			// 旧值若在 arena 中由 arena 回滚回收，不在此释放
			m.Ownership = OwnOnHeap
			m.OwnershipSet = true
			m.LocalAlloc = false
		}
	}
}

// GetVariableState 获取变量状态
func (bc *BorrowChecker) GetVariableState(name string) *BorrowVariableState {
	return bc.variables[name]
}

// String 返回变量状态的字符串表示
func (vs *BorrowVariableState) String() string {
	ownershipStr := "valid"
	switch vs.Info.State {
	case OwnMoved:
		ownershipStr = "moved"
	case OwnDropped:
		ownershipStr = "dropped"
	}

	borrowStr := "none"
	if len(vs.Borrows) > 0 {
		borrowStr = fmt.Sprintf("%d active", len(vs.Borrows))
	}

	return fmt.Sprintf("%s (ownership: %s, borrows: %s)", vs.Name, ownershipStr, borrowStr)
}
