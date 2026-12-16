package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
)

// ============================================================================
// 所有权模型：三层状态（D362）
//
// 此前用单一枚举 OwnershipState（Valid/Moved/Dropped）+ 一个 Borrows 切片
// 表达一切。问题：
//   - 「借用」与「所有权」是**正交**的两件事，混在一层后，借用结束恢复时
//     必须猜「回到 Valid 还是别的」，加共享所有权后还会出现
//     OwnBorrowedImm + OwnShared 这类状态冲突；
//   - 部分字段移动（`val x = s.f; use(s.g)`）无法表达——它既不是 Valid
//     也不是 Moved；
//   - 分支/循环合并时只能整体合并，无法分别处理所有权与借用。
//
// 现拆成三层，各自独立推进、独立合并：
//
//	OwnershipState  值是否还存在、能否 move/drop
//	BorrowState     当前是否允许读、写、再借用
//	InitState       变量是否已经可用（含部分字段移动）
//
// 三者合起来决定一个变量的全部可操作性，见 canRead/canWrite/canMove/canDrop。
// ============================================================================

// OwnershipState 所有权层：值本身是否还存在。
type OwnershipState int

const (
	// OwnValid 有效：持有所有权，可 move / drop。
	OwnValid OwnershipState = iota
	// OwnMoved 已转移：所有权已移走，不可恢复。
	OwnMoved
	// OwnDropped 已释放：内存已释放，不可恢复。
	OwnDropped
	// OwnShared 被共享所有权引用持有（如 Rc/Arc 语义的 Shared<T>）。
	// 不能直接 move/drop，需通过共享引用规则访问。
	// 当前 Nsoar 的 Shared<T> 走句柄引用计数，尚未产生这种状态，
	// 但模型先留出——加共享所有权时只需扩展这一层，不动借用层。
	OwnShared
)

// BorrowState 借用层：当前活跃借用的**最强**约束。
//
// 这是「状态」而不是「列表」：多个不可变借用等价于一个 BorrowRead；
// 一旦出现可变借用，任何其他借用都不允许存在，所以 BorrowWrite 就够。
// 需要诊断「谁借的」时才回查 Borrows 列表（保留给报错信息）。
type BorrowState int

const (
	// BorrowFree 无活跃借用。
	BorrowFree BorrowState = iota
	// BorrowRead 存在活跃不可变借用：可再不可变借用，不可可变借用，不可 move。
	BorrowRead
	// BorrowWrite 存在活跃可变借用：不可再借用，不可 move，原值不可直接写。
	BorrowWrite
)

// InitState 初始化层：变量是否可用。
//
// Nsoar 没有「已声明未赋值」的变量（零值安全：`val x i64` 得到 0，
// 句柄类由语义层在声明处直接拒绝），所以不存在 Uninit 状态。
type InitState int

const (
	// InitValid 已初始化，整个值可用。
	InitValid InitState = iota
	// InitPartiallyMoved 部分字段已移动：已移动的字段不可访问，其余仍可用。
	// 已移动字段的集合见 OwnershipInfo.MovedFields。
	InitPartiallyMoved
)

// OwnershipInfo 一个变量在语义分析中的完整状态。
//
// 三层独立：合并时所有权与借用分别合并（见 mergeInto），
// 不会出现「借用一个已 move 的变量」这种自相矛盾的中间态。
type OwnershipInfo struct {
	State  OwnershipState
	Borrow BorrowState
	Init   InitState
	// MovedFields 已移动的字段名集合（仅 InitPartiallyMoved 时有意义）。
	//
	// 为什么需要字段级追踪：`val x := s.a` 之后 `s.a` 已交给 x，
	// 但 `s.b` 仍然可用。若把整个 s 标成 OwnMoved，会误拒 `s.b`；
	// 若保持 InitValid，又会放行 `s.a` 的悬垂访问。
	//
	// 注意：Nsoar 的 `obj.field` 默认是**借用视图**（05_内存管理 §5），
	// 不产生移动。只有显式 `.move()` 或字段本身是移动类型且被当作
	// 所有权转移使用时才登记到这里。
	MovedFields map[string]bool
}

// newOwnedInfo 新声明的变量：有效、无借用、已初始化。
func newOwnedInfo() OwnershipInfo {
	return OwnershipInfo{State: OwnValid, Borrow: BorrowFree, Init: InitValid}
}

// newSharedInfo 共享所有权变量（Shared<T>）：OwnShared + 已初始化。
func newSharedInfo() OwnershipInfo {
	return OwnershipInfo{State: OwnShared, Borrow: BorrowFree, Init: InitValid}
}

// canRead 能否读取。
//
//	OwnMoved / OwnDropped → 否
//	InitPartiallyMoved → 可读（具体字段由 canReadField 判断）
//	其余 → 是（BorrowWrite 下原值不可直接写，但可读）
func (o OwnershipInfo) canRead() bool {
	return o.State == OwnValid || o.State == OwnShared || o.Init == InitPartiallyMoved
}

// canReadField 能否读取某个字段（仅 InitPartiallyMoved 时需要）。
// 未移动的字段可读；已移动的不可读。
func (o OwnershipInfo) canReadField(field string) bool {
	if o.Init != InitPartiallyMoved {
		return o.canRead()
	}
	return !o.MovedFields[field]
}

// canWrite 能否直接写入（重新赋值/可变借用）。
//
//	必须已初始化、持有独占所有权、且没有活跃借用。
//	OwnShared 不可写（共享值只读）。
func (o OwnershipInfo) canWrite() bool {
	return o.Init == InitValid && o.State == OwnValid && o.Borrow == BorrowFree
}

// canMove 能否转移所有权。
//
//	必须已初始化、持有**独占**所有权、且没有活跃借用。
//	OwnShared 不可 move（共享所有权由引用计数管理）。
func (o OwnershipInfo) canMove() bool {
	return o.Init == InitValid && o.State == OwnValid && o.Borrow == BorrowFree
}

// canDrop 能否释放。
//
//	已 move / 已 drop → 不能再释放。
//	OwnShared 由引用计数决定，编译器不直接 drop（走 nsoar_shared_drop）。
func (o OwnershipInfo) canDrop() bool {
	// InitPartiallyMoved：部分字段已被 `.move()` 交出，但**剩余字段仍由
	// 宿主负责释放**，本体也必须回收。漏掉它会让「部分 move 后离开作用域」
	// 的宿主连同其余字段一起泄漏（实测 20 万次循环泄漏 10MB）。
	return (o.Init == InitValid || o.Init == InitPartiallyMoved) && o.State == OwnValid
}

// canBorrowRead 能否新增不可变借用。
//
//	有效或共享；不可变借用可叠加，可变借用阻止一切。
func (o OwnershipInfo) canBorrowRead() bool {
	if o.State != OwnValid && o.State != OwnShared {
		return false
	}
	return o.Borrow != BorrowWrite
}

// canBorrowWrite 能否新增可变借用。
//
//	必须持有独占所有权、且没有任何活跃借用。
//	OwnShared 不允许可变借用（共享值的可变性由运行时同步原语管理）。
func (o OwnershipInfo) canBorrowWrite() bool {
	return o.Init == InitValid && o.State == OwnValid && o.Borrow == BorrowFree
}

// markFieldMoved 登记一个字段已移动。
//
// 全部字段都移动后，变量整体转为 OwnMoved（等价于整个值被移走）。
// totalFields 是类型的字段总数，用于判断是否「全部移走」。
func (o OwnershipInfo) markFieldMoved(field string, totalFields int) OwnershipInfo {
	if o.Init == InitPartiallyMoved && o.MovedFields != nil {
		o.MovedFields[field] = true
	} else {
		o.Init = InitPartiallyMoved
		o.MovedFields = map[string]bool{field: true}
	}
	if totalFields > 0 && len(o.MovedFields) >= totalFields {
		o.State = OwnMoved
		o.Init = InitValid
		o.MovedFields = nil
	}
	return o
}

// mergeInto 把另一个状态合并进来（分支/循环汇合用）。
//
// 规则：
//   - 所有权：只要任一路径 move/drop 过，汇合后就不可用
//     （保守：值可能已失效）。
//   - 借用：汇合点没有活跃借用（借用是词法作用域的，分支结束即结束）。
//   - 初始化：任一路径部分移动 → 汇合后取**并集**（保守：任一路径移走的
//     字段都算移走，因为执行时可能走那条路径）。
func (o OwnershipInfo) mergeInto(other OwnershipInfo) OwnershipInfo {
	out := o
	if other.State != OwnValid {
		out.State = other.State
	}
	// 部分移动取并集：任一路径移走的字段，汇合后都视为已移走
	if other.Init == InitPartiallyMoved || o.Init == InitPartiallyMoved {
		merged := make(map[string]bool)
		for f := range o.MovedFields {
			merged[f] = true
		}
		for f := range other.MovedFields {
			merged[f] = true
		}
		out.Init = InitPartiallyMoved
		out.MovedFields = merged
	}
	// 借用不跨分支汇合：两边都回到无借用
	out.Borrow = BorrowFree
	return out
}

// ownershipStateName 诊断用名字。
func ownershipStateName(s OwnershipState) string {
	switch s {
	case OwnValid:
		return "有效"
	case OwnMoved:
		return "已转移"
	case OwnDropped:
		return "已释放"
	case OwnShared:
		return "共享持有"
	}
	return "未知"
}

// 确保 core 被引用（Diagnostics 等通过 BorrowChecker 使用）。
var _ = core.InvalidNodeID

// fieldOfReceiver 把 `obj.field` 形式的表达式拆成（字段名, 宿主标识符）。
// 宿主不是裸标识符（如 `arr[i].f` / `a.b.c`）时返回 false——
// 那些场景没有稳定的变量状态可登记。
func fieldOfReceiver(e parser.Expr) (field string, owner *parser.Identifier, ok bool) {
	infix, isInfix := e.(*parser.InfixExpr)
	if !isInfix || infix.Operator != "." {
		return "", nil, false
	}
	fid, isIdent := infix.Right.(*parser.Identifier)
	if !isIdent {
		return "", nil, false
	}
	owner, isIdent = infix.Left.(*parser.Identifier)
	if !isIdent {
		return "", nil, false
	}
	return fid.Value, owner, true
}
