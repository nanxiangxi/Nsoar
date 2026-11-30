package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
)

// ============================================================================
// 分支分析：作用域 + 所有权路径敏感的**唯一**入口（D361）
//
// 背景：此前 if / switch / match / select 各自手写一遍
//
//	Snapshot → EnterScope → analyzeBlock → ExitScope
//	→ FinalizeBranchLocals → Snapshot → Restore → Merge → PropagateEverMoved
//
// 这串操作的**顺序本身是有语义的**，写错一步就是 bug：
//   - Snapshot 必须在 EnterScope 之前（基线状态不含分支内声明）；
//   - FinalizeBranchLocals 必须在 ExitScope 之后（分支内局部变量已出栈，
//     但它们的 drop 标记仍要定型）；
//   - Restore 必须在分析另一分支之前（两条分支从同一基线出发）；
//   - Merge 必须在 Restore 之后、PropagateEverMoved 之前（Merge 会重置
//     未 move 分支的 IsMoved，先置位会被覆盖）。
//
// 每种控制流结构各抄一遍，等于把这段顺序知识复制了四份——任何一处漏掉
// FinalizeBranchLocals 或弄反 Merge/Propagate 的顺序，都会产生「分支内
// 声明的数组不释放」或「已返回的局部变量被误判成栈本体」这类静默内存错误。
//
// 本文件把这套协议收敛为一个函数：branchResult。调用方只负责「怎么分析
// 一个分支体」，其余由这里统一处理。
// ============================================================================

// branchResult 一个分支分析完成后的终态。
type branchResult struct {
	snap    borrowSnapshot
	exits   bool // 该分支是否总是退出（return/break/continue/panic）
	pos     core.SourcePos
}

// analyzeBranch 从当前基线状态分析一个分支体，返回其终态。
//
// 调用约定：
//   - 进入前 a.bc 处于**基线状态**（调用方已 Snapshot 或刚 Restore 回基线）；
//   - 本函数自己负责 EnterScope/ExitScope/FinalizeBranchLocals；
//   - 返回后 a.bc 仍处于该分支的终态，调用方需自行 Restore 回基线再分析
//     下一个分支（或直接用 finishBranches 一次性收尾）。
//
// body 为分析函数：调用方把「分析块」或「分析语句」包一层传进来，
// 这样 if / switch / match / select 的分支体形态差异不会污染协议本身。
//
// pos 是**收尾位置**（FinalizeBranchLocals 用）：分支体可能为 nil
// （match 的无块简写），此时调用方传分支自身的声明位置。
func (a *Analyzer) analyzeBranch(base borrowSnapshot, pos core.SourcePos, exits bool, body func()) branchResult {
	a.st.EnterScope("")
	body()
	a.st.ExitScope()
	a.bc.FinalizeBranchLocals(base, pos)
	return branchResult{snap: a.bc.Snapshot(), exits: exits, pos: pos}
}

// finishBranches 把所有分支的终态合并回基线，并处理「已退出分支里的 move」。
//
// 必须在所有分支分析完之后调用一次（a.bc 当前处于最后一个分支的终态，
// 本函数会先 Restore 回基线再 Merge）。
//
// baseReachable 用于「没有 default 的 switch」：可能一个分支都不命中，
// 那条路径的状态就是基线本身，也要参与合并。
func (a *Analyzer) finishBranches(base borrowSnapshot, results []branchResult) {
	a.finishBranchesWithBase(base, results, false)
}

// finishBranchesWithBase 同 finishBranches，但可指定基线路径是否参与合并。
func (a *Analyzer) finishBranchesWithBase(base borrowSnapshot, results []branchResult, baseReachable bool) {
	var reachable []borrowSnapshot
	if baseReachable {
		reachable = append(reachable, base)
	}
	for _, r := range results {
		if !r.exits {
			reachable = append(reachable, r.snap)
		}
	}
	a.bc.Restore(base)
	if len(reachable) > 0 {
		a.bc.Merge(base, reachable...)
	}
	// 已退出分支里发生的 move 也必须计入逃逸判定（D339）：
	// `if x { r> Box { f: local } }` 之后 local 已被返回体持有，
	// 不能再判成栈本体。必须在 Merge 之后（Merge 会重置未 move 分支的
	// IsMoved，先置位会被覆盖）。
	snaps := make([]borrowSnapshot, 0, len(results))
	for _, r := range results {
		snaps = append(snaps, r.snap)
	}
	if len(snaps) > 0 {
		a.bc.PropagateEverMoved(snaps...)
	}
}

// analyzeBranchBlock 便捷包装：分支体是一个块。
func (a *Analyzer) analyzeBranchBlock(base borrowSnapshot, body *parser.BlockStmt) branchResult {
	return a.analyzeBranch(base, body.GetPos(), blockAlwaysExits(body), func() {
		a.analyzeBlock(body)
	})
}
