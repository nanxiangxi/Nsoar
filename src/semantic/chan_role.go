package semantic

import (
	"Nsoar/parser"
	"reflect"
)

// ============================================================================
// 通道端点角色推导（08_并发生命周期模型 §5.2.2）
//
// 一个 `Chan<T>` 句柄在某个作用域内通常只承担一种角色：只发送、只接收、
// 或两者都有。推导出角色有两个用途：
//
//  1. **自动关闭（§5.2.1）**：只用于接收的句柄不应计入 sender_refs，
//     否则「主线程 spawn 生产者后自己收」会因为主线程的句柄永远不释放
//     而永不自动关闭（实测挂死）。
//  2. **静态检查（§5.2.2）**：判定为 Sender 的句柄调用 recv 是错误。
//
// 推导必须**保守**：任何无法确定的用法（传入未知函数、存入容器、闭包捕获、
// 作为返回值）都归为 Both，绝不误判。漏判只损失优化，误判会导致
// 通道提前关闭（丢消息）——因此一律从严。
// ============================================================================

// ChanRole 通道句柄在某作用域内的使用角色。
type ChanRole int

const (
	ChanRoleBoth     ChanRole = iota // 无法确定 / 两者都用（保守默认）
	ChanRoleSender                   // 只发送
	ChanRoleReceiver                 // 只接收
)

func (r ChanRole) String() string {
	switch r {
	case ChanRoleSender:
		return "sender"
	case ChanRoleReceiver:
		return "receiver"
	}
	return "both"
}

// chanRole 推导变量 varName 在当前函数体内的使用角色。
//
// 只看**方法调用**：`x.send(...)` / `x.recv()` / `x.close()` / `x.clone()`。
// 任何其他形式的出现（裸传参、字段、容器元素、闭包捕获）都视为 Both——
// 因为句柄可能流到看不见的地方，此时不能假定它不发送。
func (a *Analyzer) chanRole(varName string) ChanRole {
	if varName == "" || a.currentFnStmt == nil || a.currentFnStmt.Body == nil {
		return ChanRoleBoth
	}
	fn := a.currentFnStmt
	// 与形参同名 → 遮蔽关系复杂，放弃。
	for _, p := range fn.Params {
		if p.Name != nil && p.Name.Value == varName {
			return ChanRoleBoth
		}
	}

	sends, recvs := false, false
	unknown := false
	// 作为方法接收者出现过的标识符节点（这些不算「裸外流」）。
	recvNodes := make(map[*parser.Identifier]bool)
	// 声明处的名字节点（`val ch := ...` 的 ch）不算使用。
	declNodes := make(map[*parser.Identifier]bool)

	// 第一遍：收集方法调用的接收者节点与角色。
	walkASTNodes(reflect.ValueOf(fn.Body), spscWalkCtx{}, func(v reflect.Value, ctx spscWalkCtx) {
		call, ok := v.Interface().(*parser.CallExpr)
		if !ok {
			return
		}
		infix, isInfix := call.Func.(*parser.InfixExpr)
		if !isInfix || infix.Operator != "." {
			return
		}
		left, isID := infix.Left.(*parser.Identifier)
		if !isID || left.Value != varName {
			return
		}
		recvNodes[left] = true
		right, isRightID := infix.Right.(*parser.Identifier)
		if !isRightID {
			return
		}
		switch right.Value {
		case "send":
			sends = true
		case "recv":
			recvs = true
		case "clone":
			// **clone 算发送方向**：克隆出的句柄通常会交给别的任务去 send。
			// 若把它归为「不决定角色」，`val ch := chan.new(n)` +
			// `spawn w(ch.clone())` + `ch.recv()` 会被判成纯接收 → 走
			// `new_recvonly`（sender_refs 从 0 起）→ 主线程还在 spawn 时
			// 只要有任务跑完就归零 → 通道提前关闭（实测 spawn_join 20 万
			// 任务下约一半失败）。
			//
			// 归为发送方向后走普通 `chan.new`（sender_refs=1），由翻译器在
			// 「此后只 recv」的位置插入 `release_sender` 放弃这个身份，
			// 自动关闭的语义仍然成立（见 translator_call.go 的 recv 分支）。
			sends = true
		case "close", "len":
			// 不决定角色
		default:
			unknown = true
		}
	}, map[uintptr]bool{})

	// 第二遍：任何**非方法接收者**的裸出现都视为外流。
	// 但声明处的名字（`val ch := ...` 的 ch）不是使用，要排除。
	walkASTNodes(reflect.ValueOf(fn.Body), spscWalkCtx{}, func(v reflect.Value, ctx spscWalkCtx) {
		if vs, ok := v.Interface().(*parser.ValStmt); ok {
			for _, n := range vs.Names {
				if n != nil && n.Value == varName {
					declNodes[n] = true
				}
			}
		}
		if id, ok := v.Interface().(*parser.Identifier); ok && id.Value == varName {
			if !recvNodes[id] && !declNodes[id] {
				unknown = true
			}
		}
	}, map[uintptr]bool{})

	if unknown {
		return ChanRoleBoth
	}
	switch {
	case sends && !recvs:
		return ChanRoleSender
	case recvs && !sends:
		return ChanRoleReceiver
	}
	return ChanRoleBoth
}

// isChanNewExpr 判断表达式是否为 `chan.new(...)` / `chan.new_unbounded(...)`。
func isChanNewExpr(e parser.Expr) bool {
	call, ok := e.(*parser.CallExpr)
	if !ok {
		return false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	left, ok := infix.Left.(*parser.Identifier)
	if !ok || left.Value != "chan" {
		return false
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok {
		return false
	}
	return right.Value == "new" || right.Value == "new_unbounded" || right.Value == "new_spsc"
}
