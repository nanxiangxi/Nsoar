package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
)

// ============================================================================
// 持锁跨挂起点检测（08_并发生命周期模型 §6.2）
//
// 规则：**不允许持锁跨挂起点**。
//
// 为什么：`sync.Mutex.Lock()` 本身是可挂起的（它内部 park 等待信号量）。
// 若任务在持锁期间挂起，另一个任务可能永久等待这把锁——单 worker 下直接
// 死锁，多 worker 下表现为吞吐塌陷。而「持锁期间调用了带 `!` 的函数」
// 正是这种形态最常见的来源。
//
// 检测方式：在语义层按词法顺序追踪「已加锁未解锁」的锁变量。
//   - `x.Lock()`  → 加入集合
//   - `x.Unlock()` / `x.Free()` / `x.drop()` → 移出集合
//   - 遇到 `!` 调用 → 集合非空即报错
//
// 保守性：只追踪**裸标识符接收者**的 Lock/Unlock。任何别名、存入容器、
// 跨闭包传递的锁都不追踪（不报错）——漏报只损失检查，误报会拒绝合法程序。
// ============================================================================

// lockMethodKind 判断方法调用是否为加锁/解锁。
func lockMethodKind(method string) int {
	switch method {
	case "Lock", "Acquire":
		return 1 // 加锁
	case "Unlock", "Release", "Free":
		return -1 // 解锁
	}
	return 0
}

// trackLockCall 根据方法调用更新持锁集合。
func (a *Analyzer) trackLockCall(recv parser.Expr, method string) {
	kind := lockMethodKind(method)
	if kind == 0 {
		return
	}
	id, ok := recv.(*parser.Identifier)
	if !ok {
		return
	}
	if a.heldLocks == nil {
		a.heldLocks = make(map[string]core.SourcePos)
	}
	if kind > 0 {
		a.heldLocks[id.Value] = id.GetPos()
	} else {
		delete(a.heldLocks, id.Value)
	}
}

// checkHeldLocksAtSuspend 挂起点处检查是否持锁。
//
// pos 是挂起调用的位置，callee 用于诊断信息。
//
// 标准库豁免：`sync.Mutex.Lock()` 的内部实现就是「park 等待信号量」——
// 它自己既是被检查的锁，又是合法的挂起点。标准库（inStdlib）与运行时
// 实现不参与本检查，否则会把锁原语本身判成违规。
func (a *Analyzer) checkHeldLocksAtSuspend(pos core.SourcePos, callee string) {
	if a.inStdlib || a.AllowIntrinsic {
		return
	}
	if len(a.heldLocks) == 0 {
		return
	}
	// 按名字排序保证诊断稳定
	names := make([]string, 0, len(a.heldLocks))
	for n := range a.heldLocks {
		names = append(names, n)
	}
	sortStrings(names)
	// 本次调用若是「加锁」本身（`m.Lock()!`），它的挂起发生在真正持锁**之前**
	// （等锁阶段），不算持锁跨挂起点——排除它。
	lockingSelf := ""
	if i := lastDot(callee); i >= 0 {
		if lockMethodKind(callee[i+1:]) > 0 {
			lockingSelf = callee[:i]
		}
	}
	for _, n := range names {
		if n == lockingSelf {
			continue
		}
		lockPos := a.heldLocks[n]
		a.diags.Error(pos,
			"不允许持锁跨挂起点：调用 '%s' 时 '%s' 仍处于加锁状态（加锁于 %s）；"+
				"请在挂起前 Unlock，或把挂起移到锁外",
			callee, n, lockPos.String())
	}
}

// lastDot 返回最后一个 '.' 的下标（无则 -1）。
func lastDot(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '.' {
			return i
		}
	}
	return -1
}

// sortStrings 简单插入排序（避免引入 sort 依赖的额外 import 开销）。
func sortStrings(xs []string) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

// callName 取调用的可读名字（诊断用）。
func callName(call *parser.CallExpr) string {
	if call == nil {
		return "?"
	}
	switch f := call.Func.(type) {
	case *parser.Identifier:
		return f.Value
	case *parser.InfixExpr:
		if right, ok := f.Right.(*parser.Identifier); ok {
			if left, ok := f.Left.(*parser.Identifier); ok {
				return left.Value + "." + right.Value
			}
			return right.Value
		}
	}
	return "?"
}
