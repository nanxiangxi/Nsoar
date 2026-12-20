package semantic

import (
	"Nsoar/constexpr"
	"Nsoar/core"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// analyzeIf 分析 if 语句
func (a *Analyzer) analyzeIf(stmt *parser.IfStmt) {
	// 语句位置的 if 不产出值：直接出现的 y> 是误用
	a.checkIfStatementYields(stmt)
	a.analyzeExpr(stmt.Condition)

	// 检查条件类型必须是 bool
	condType := InferExprType(stmt.Condition, a.st)
	if condType != nil && condType.Kind != core.TypeBool {
		a.diags.Error(stmt.Condition.GetPos(), "if 条件必须是 bool 类型，得到 '%s'", condType.String())
	}

	// 路径敏感：两个分支各从同一基线状态分析，再合并可达分支的终态。
	// 分支协议（Snapshot/EnterScope/FinalizeBranchLocals/Merge/Propagate）
	// 统一由 branch.go 处理——顺序本身有语义，各控制流结构不应各抄一遍。
	base := a.bc.Snapshot()

	results := []branchResult{a.analyzeBranchBlock(base, stmt.Consequence)}
	if stmt.Alternative != nil {
		a.bc.Restore(base)
		results = append(results, a.analyzeBranch(base, stmt.Alternative.GetPos(),
			stmtAlwaysExits(stmt.Alternative), func() {
				a.analyzeStmt(stmt.Alternative)
			}))
	}

	a.finishBranches(base, results)
}

// analyzeIfExprChain 分析值位置 if 的 else-if 链。
//
// 值位置 if 与语句位置 if 必须走**同一套分支协议**：条件分析后取基线、
// 每个分支 EnterScope/ExitScope/FinalizeBranchLocals、分支之间 Restore、
// 最后 Merge + PropagateEverMoved。此前这里直接顺序分析 then/else，
// 导致 then 分支的 move/借用状态泄漏进 else 与外层（漏报 move、分支局部
// 变量不释放）。
//
// 值位置还要在这个**分支作用域内**检查并回填 `ValueType`：分支里 `y>` 的
// 值经常是分支内声明的局部变量（`val mut out []Node<M> = []` 然后 `y> out`），
// 分支出栈之后 InferExprType 查不到它 → 误报「y> 的值必须有确定的非 void 类型」，
// 且翻译器不知道结果槽该是什么类型（match 的 D333 回填是同一套做法）。
func (a *Analyzer) analyzeIfExprChain(stmt *parser.IfStmt) {
	a.analyzeExpr(stmt.Condition)
	base := a.bc.Snapshot()
	var firstType *core.Type
	var firstPos core.SourcePos
	check := func(block *parser.BlockStmt) {
		a.checkIfBranchYield(block, &firstType, &firstPos)
	}
	var results []branchResult
	results = append(results, a.analyzeBranch(base, stmt.Consequence.GetPos(),
		blockAlwaysExits(stmt.Consequence), func() {
			a.st.EnterScope("")
			if stmt.Consequence != nil {
				a.analyzeBlock(stmt.Consequence)
			}
			check(stmt.Consequence)
			a.st.ExitScope()
			a.bc.FinalizeBranchLocals(base, stmt.Consequence.GetPos())
		}))
	a.bc.Restore(base)
	baseReachable := false
	switch alt := stmt.Alternative.(type) {
	case *parser.IfStmt:
		results = append(results, a.analyzeIfExprAltBranch(base, alt, check))
	case *parser.BlockStmt:
		results = append(results, a.analyzeBranch(base, alt.GetPos(), blockAlwaysExits(alt), func() {
			a.st.EnterScope("")
			a.analyzeBlock(alt)
			check(alt)
			a.st.ExitScope()
			a.bc.FinalizeBranchLocals(base, alt.GetPos())
		}))
	default:
		baseReachable = true
	}
	a.finishBranchesWithBase(base, results, baseReachable)
	if firstType != nil {
		stmt.ValueType = firstType
	}
}

// checkIfBranchYield 在分支作用域内检查该分支顶层的 y>（数量 1、非 void），
// 并把首个分支的类型记进 firstType（后续分支按它做一致性检查，规则同 match）。
func (a *Analyzer) checkIfBranchYield(block *parser.BlockStmt, firstType **core.Type, firstPos *core.SourcePos) {
	if block == nil {
		return
	}
	ys := directBlockYields(block)
	if len(ys) != 1 {
		a.diags.Error(block.GetPos(), "if 分支必须有且仅有一个 y>，发现 %d 个", len(ys))
		return
	}
	t := InferExprType(ys[0].Value, a.st)
	if t == nil || t.Kind == core.TypeVoid {
		a.diags.Error(ys[0].GetPos(), "y> 的值必须有确定的非 void 类型")
		return
	}
	if *firstType == nil {
		*firstType, *firstPos = t, ys[0].GetPos()
		return
	}
	// 无注解整数字面量按首个分支类型窄化（同 match / val 初始化 / 数组元素）。
	if isIntegerLiteralExpr(ys[0].Value) && (*firstType).IsInteger() {
		return
	}
	if !(*firstType).Equals(t) {
		a.diags.Error(ys[0].GetPos(), "if 分支的 y> 类型不一致: '%s'（%d:%d）与 '%s'",
			*firstType, (*firstPos).Line, (*firstPos).Column, t)
	}
}

// analyzeIfExprAltBranch 把 else-if 子链作为一个整体分支分析，返回其终态快照。
// 子链内部同样完成自己的 Restore/Merge，因此对外表现为单一分支。
func (a *Analyzer) analyzeIfExprAltBranch(base borrowSnapshot, stmt *parser.IfStmt,
	check func(*parser.BlockStmt)) branchResult {
	a.analyzeExpr(stmt.Condition)
	cbase := a.bc.Snapshot()
	var results []branchResult
	results = append(results, a.analyzeBranch(cbase, stmt.Consequence.GetPos(),
		blockAlwaysExits(stmt.Consequence), func() {
			a.st.EnterScope("")
			if stmt.Consequence != nil {
				a.analyzeBlock(stmt.Consequence)
			}
			check(stmt.Consequence)
			a.st.ExitScope()
			a.bc.FinalizeBranchLocals(cbase, stmt.Consequence.GetPos())
		}))
	a.bc.Restore(cbase)
	baseReachable := false
	switch alt := stmt.Alternative.(type) {
	case *parser.IfStmt:
		results = append(results, a.analyzeIfExprAltBranch(cbase, alt, check))
	case *parser.BlockStmt:
		results = append(results, a.analyzeBranch(cbase, alt.GetPos(), blockAlwaysExits(alt), func() {
			a.st.EnterScope("")
			a.analyzeBlock(alt)
			check(alt)
			a.st.ExitScope()
			a.bc.FinalizeBranchLocals(cbase, alt.GetPos())
		}))
	default:
		baseReachable = true
	}
	a.finishBranchesWithBase(cbase, results, baseReachable)
	return branchResult{snap: a.bc.Snapshot(), pos: stmt.GetPos()}
}

// ifBranchBlocks 返回 if / else if / else 链的每个分支块。
func ifBranchBlocks(stmt *parser.IfStmt) []*parser.BlockStmt {
	var out []*parser.BlockStmt
	if stmt.Consequence != nil {
		out = append(out, stmt.Consequence)
	}
	switch alt := stmt.Alternative.(type) {
	case *parser.IfStmt:
		out = append(out, ifBranchBlocks(alt)...)
	case *parser.BlockStmt:
		out = append(out, alt)
	}
	return out
}

// ifChainHasElse 判断 if / else if 链是否以 else 块结束。
func ifChainHasElse(stmt *parser.IfStmt) bool {
	switch alt := stmt.Alternative.(type) {
	case *parser.IfStmt:
		return ifChainHasElse(alt)
	case *parser.BlockStmt:
		return true
	}
	return false
}

// directBlockYields 返回块顶层（直接作为语句）的 y> 表达式。
func directBlockYields(block *parser.BlockStmt) []*parser.YieldExpr {
	if block == nil {
		return nil
	}
	var out []*parser.YieldExpr
	for _, s := range block.Stmts {
		if es, ok := s.(*parser.ExprStmt); ok {
			if y, ok := es.Expr.(*parser.YieldExpr); ok {
				out = append(out, y)
			}
		}
	}
	return out
}

// checkIfStatementYields 语句位置 if：分支中不允许直接出现 y>。
func (a *Analyzer) checkIfStatementYields(stmt *parser.IfStmt) {
	for _, block := range ifBranchBlocks(stmt) {
		for _, y := range directBlockYields(block) {
			a.diags.Error(y.GetPos(), "y> 只能用于值位置的 if 分支")
		}
	}
}

// checkIfExprHasElse 值位置 if 必须有 else 分支（否则条件为假时没有值）。
// 各分支的 y> 数量/类型检查在 analyzeIfExprChain 的分支作用域内完成
//（checkIfBranchYield）——必须在那时做，才能看见分支内声明的局部变量。
func (a *Analyzer) checkIfExprHasElse(stmt *parser.IfStmt) {
	if !ifChainHasElse(stmt) {
		a.diags.Error(stmt.GetPos(), "值位置的 if 必须包含 else 分支")
	}
}

// blockAlwaysExits 块的最后语句是否必然离开当前控制流（无法自然落到后续语句）
func blockAlwaysExits(block *parser.BlockStmt) bool {
	if block == nil || len(block.Stmts) == 0 {
		return false
	}
	return stmtAlwaysExits(block.Stmts[len(block.Stmts)-1])
}

func stmtAlwaysExits(stmt parser.Stmt) bool {
	switch s := stmt.(type) {
	case *parser.ReturnStmt, *parser.BreakStmt, *parser.ContinueStmt:
		return true
	case *parser.BlockStmt:
		return blockAlwaysExits(s)
	case *parser.IfStmt:
		if s.Alternative == nil {
			return false
		}
		return blockAlwaysExits(s.Consequence) && stmtAlwaysExits(s.Alternative)
	case *parser.MatchStmt:
		// 只有存在通配分支且所有分支都退出时才能保证退出
		// （不检查枚举变体覆盖完整性）
		if s.Wildcard == nil || !blockAlwaysExits(s.Wildcard) {
			return false
		}
		for _, c := range s.Cases {
			if !blockAlwaysExits(c.Body) {
				return false
			}
		}
		return true
	}
	return false
}

// blockAlwaysReturns 判断块内所有执行路径是否都以 r> 结束。
// 顺序中任一语句保证返回，其后的语句不可达，整块即保证返回。
func blockAlwaysReturns(block *parser.BlockStmt) bool {
	if block == nil {
		return false
	}
	for _, s := range block.Stmts {
		if stmtAlwaysReturns(s) {
			return true
		}
	}
	return false
}

// stmtAlwaysReturns 判断语句是否保证以 r> 结束（break/continue 不算）。
func stmtAlwaysReturns(stmt parser.Stmt) bool {
	switch s := stmt.(type) {
	case *parser.ReturnStmt:
		return true
	case *parser.BlockStmt:
		return blockAlwaysReturns(s)
	case *parser.UnsafeStmt:
		// unsafe 是词法块（文档 01_语法/19_unsafe.md §3），块尾的 r> 同样是
		// 「所有路径都返回」——不当块处理会让 `unsafe { r> v }` 误报缺返回。
		return blockAlwaysReturns(s.Body)
	case *parser.IfStmt:
		if s.Alternative == nil {
			return false
		}
		return blockAlwaysReturns(s.Consequence) && stmtAlwaysReturns(s.Alternative)
	case *parser.MatchStmt:
		for _, c := range s.Cases {
			if !blockAlwaysReturns(c.Body) {
				return false
			}
		}
		if len(s.Cases) == 0 && s.Wildcard == nil {
			return false
		}
		if s.Wildcard != nil {
			return blockAlwaysReturns(s.Wildcard)
		}
		return s.Exhaustive
	case *parser.SwitchStmt:
		if s.Default == nil || !blockAlwaysReturns(s.Default) {
			return false
		}
		for _, c := range s.Cases {
			if !blockAlwaysReturns(c.Body) {
				return false
			}
		}
		return true
	case *parser.ForStmt:
		// 无条件的无限循环：体内没有 break 时永远不会自然落到函数末尾
		return s.Condition == nil && !blockHasBreak(s.Body)
	case *parser.ExprStmt:
		if sc, ok := s.Expr.(*parser.ScopeExpr); ok {
			return blockAlwaysReturns(sc.Body)
		}
	}
	return false
}

// blockHasBreak 判断块内是否有属于当前循环的 break。
// 嵌套的 for/switch/select 内的 break 绑定到内层结构，不向上穿透。
func blockHasBreak(block *parser.BlockStmt) bool {
	if block == nil {
		return false
	}
	for _, s := range block.Stmts {
		if stmtHasBreak(s) {
			return true
		}
	}
	return false
}

func stmtHasBreak(stmt parser.Stmt) bool {
	switch s := stmt.(type) {
	case *parser.BreakStmt:
		return true
	case *parser.BlockStmt:
		return blockHasBreak(s)
	case *parser.UnsafeStmt:
		return blockHasBreak(s.Body)
	case *parser.IfStmt:
		if blockHasBreak(s.Consequence) {
			return true
		}
		return s.Alternative != nil && stmtHasBreak(s.Alternative)
	case *parser.MatchStmt:
		for _, c := range s.Cases {
			if blockHasBreak(c.Body) {
				return true
			}
		}
		return blockHasBreak(s.Wildcard)
	case *parser.ExprStmt:
		if sc, ok := s.Expr.(*parser.ScopeExpr); ok {
			return blockHasBreak(sc.Body)
		}
	}
	return false
}

// analyzeFor 分析 for 循环
func (a *Analyzer) analyzeFor(stmt *parser.ForStmt) {
	a.st.EnterScope("")
	a.loopDepth++
	defer func() { a.loopDepth-- }()

	if stmt.Init != nil {
		a.analyzeStmt(stmt.Init)
	}
	if stmt.Condition != nil {
		a.analyzeExpr(stmt.Condition)

		// 检查条件类型必须是 bool
		condType := InferExprType(stmt.Condition, a.st)
		if condType != nil && condType.Kind != core.TypeBool {
			a.diags.Error(stmt.Condition.GetPos(), "for 条件必须是 bool 类型，得到 '%s'", condType.String())
		}
	}
	if stmt.IterExpr != nil {
		// 遍历借用视图是只读使用（§9.1）。
		a.analyzeExpr(stmt.IterExpr)
	}

	// 迭代源类型：数组 → ElemType；Map → KeyType/ValueType
	var iterType *core.Type
	if stmt.IterExpr != nil {
		iterType = InferExprType(stmt.IterExpr, a.st)
		if iterType == nil {
			a.diags.Error(stmt.IterExpr.GetPos(), "无法推断 for-in 遍历表达式的类型")
		} else if iterType.Kind != core.TypeArray && iterType.Kind != core.TypeMap &&
			iterType.Kind != core.TypeString {
			a.diags.Error(stmt.IterExpr.GetPos(),
				"for-in 只能遍历数组、Map 或字符串，得到 '%s'", iterType.String())
		}
	}
	isMap := iterType != nil && iterType.Kind == core.TypeMap

	// for-in 索引变量（for i, x in expr）：
	//   数组 → 下标 i64；Map → 键类型（双变量时第一个是键）
	if stmt.IndexVar != nil {
		idxType := core.I64Type
		if isMap {
			idxType = iterType.KeyType
			if idxType == nil {
				idxType = core.StringType
			}
		}
		// 字符串：索引是字节下标（int），与数组一致
		srcName := stmt.IndexVar.Value
		a.renameShadowed(stmt.IndexVar)
		a.defineVarSymbol(srcName, &Symbol{
			Name:      stmt.IndexVar.Value,
			Kind:      SymVariable,
			Type:      idxType,
			IsIterVar: true,
			IsMut:     false,
			Pos:       stmt.IndexVar.GetPos(),
		})
		a.bc.RegisterVariable(stmt.IndexVar.Value, stmt.IndexVar.GetID(), stmt.IndexVar.GetPos())
		if st := a.bc.GetVariableState(stmt.IndexVar.Value); st != nil {
			st.IterVar = true
		}
		a.markers.MarkAllocWithName(stmt.IndexVar.GetID(), stmt.IndexVar.Value)
	}

	// for-in 迭代变量需要注册到符号表
	if stmt.IterVar != nil {
		// 推断迭代变量类型：
		//   数组 → 元素；Map 单变量 → 键；Map 双变量 → 值（for.md §5）
		var varType *core.Type
		if iterType != nil {
			switch iterType.Kind {
			case core.TypeArray:
				varType = iterType.ElemType
			case core.TypeMap:
				if stmt.IndexVar != nil {
					varType = iterType.ValueType
				} else {
					varType = iterType.KeyType
				}
			case core.TypeString:
				// 字符串遍历产出**字节值**（0–255 的 int），与 strlib.ByteAt 一致。
				// 单变量 `for c in s` → c 是字节值；双变量 `for i, c in s` → (下标, 字节值)。
				varType = core.I64Type
			}
		}
		if varType == nil {
			varType = core.I64Type
		}

		iterSrcName := stmt.IterVar.Value
		a.renameShadowed(stmt.IterVar)
		a.defineVarSymbol(iterSrcName, &Symbol{
			Name:      stmt.IterVar.Value,
			Kind:      SymVariable,
			Type:      varType,
			IsIterVar: true,
			IsMut:     false,
			Pos:       stmt.IterVar.GetPos(),
		})

		// 注册到借用检查器
		a.bc.RegisterVariable(stmt.IterVar.Value, stmt.IterVar.GetID(), stmt.IterVar.GetPos())
		// 迭代变量每轮**重新绑定**：它不算「循环外声明的持久变量」，
		// 循环内消费它（`for c in xs { consume(c) }`）不该报「循环内转移
		// 循环外声明的变量」。
		if st := a.bc.GetVariableState(stmt.IterVar.Value); st != nil {
			st.IterVar = true
		}

		// 标记分配
		a.markers.MarkAllocWithName(stmt.IterVar.GetID(), stmt.IterVar.Value)

		// §9.1 V4b：遍历区域所有者元素时，迭代变量是**借用视图**（不复制、
		// 不拥有），宿主是词法可见的集合变量；体内破坏性改写宿主 → 错误。
		//
		// 遍历表达式可以是**字段链**（`for c in n.next`）或下标式
		// （`for c in m[k].xs`）：此时宿主取最外层根变量（与 decl.go 的
		// 借用视图绑定同一规则）。只认裸标识符会让这类迭代变量退化成
		// 「拥有型」——一旦循环体把它交给消费型形参（`consume(c)`，被调方
		// 内部 move 了形参字段），S8 就报 L3「借用/非拥有值被作为拥有型
		// 实参交出」，而它其实应当是「按值物化一份副本」的借用视图。
		host := ""
		if id, ok := stmt.IterExpr.(*parser.Identifier); ok {
			host = id.Value
		}
		if host == "" && stmt.IterExpr != nil {
			if root := rootIdentifier(stmt.IterExpr); root != nil {
				host = root.Value
			}
		}
		if host != "" && varType != nil && a.isMoveType(varType) {
			if st := a.bc.GetVariableState(stmt.IterVar.Value); st != nil {
				st.BorrowView = true
				st.ViewHost = host
				st.ViewKey = ""
			}
			if m := a.markers.GetOrCreate(stmt.IterVar.GetID()); m != nil {
				m.BorrowView = true
			}
			if a.blockDestructiveAfter(stmt.Body, host, "", stmt.IterVar.GetID()) {
				// 线性核心：遍历期间宿主被改写 → 翻译器对迭代集合做快照，
				// 迭代变量仍然是对快照的借用；用户无需改代码或 .clone()。
				a.markers.GetOrCreate(stmt.GetID()).IterSnapshot = true
			}
		}
	}

	// Update 在 Body 之前分析（语义检查），但执行时在 Body 末尾
	if stmt.Update != nil {
		a.analyzeStmt(stmt.Update)
	}

	// 循环体的所有权规则。
	//
	// 循环体会执行多次，而语义层只线性扫描一遍——若体内 move 了**循环外**
	// 声明的移动类型变量，第二轮迭代读到的就是第一轮已释放的值（实测：
	// `for ... { val y := x }` 编译通过、运行时崩溃）。静态分析无法在单遍
	// 扫描里发现，所以用保守规则：**循环内禁止 move 循环外变量**。
	// 由 BorrowChecker 按「循环深度 vs 声明深度」判定，见 MoveVariable。
	a.bc.EnterLoop()
	a.analyzeBlock(stmt.Body)
	a.bc.ExitLoop()

	a.st.ExitScope()
}

// analyzeSwitch 分析 switch 语句
// isTrueLiteral 判断表达式是否是字面量 true（switch true 条件形式）。
func isTrueLiteral(e parser.Expr) bool {
	b, ok := e.(*parser.BoolLit)
	return ok && b.Value
}

// isSwitchSubjectType switch 值匹配允许的类型：int/float/string/bool。
func isSwitchSubjectType(t *core.Type) bool {
	if t == nil {
		return false
	}
	return t.IsInteger() || t.IsFloat() || t.Kind == core.TypeString || t.Kind == core.TypeBool
}

// switchBodies 返回所有 case 体与 default 体。
func switchBodies(stmt *parser.SwitchStmt) []*parser.BlockStmt {
	var out []*parser.BlockStmt
	for _, c := range stmt.Cases {
		out = append(out, c.Body)
	}
	if stmt.Default != nil {
		out = append(out, stmt.Default)
	}
	return out
}

// checkSwitchStatementYields 语句位置 switch：分支中不允许直接 y>。
func (a *Analyzer) checkSwitchStatementYields(stmt *parser.SwitchStmt) {
	for _, body := range switchBodies(stmt) {
		for _, y := range directBlockYields(body) {
			a.diags.Error(y.GetPos(), "y> 只能用于值位置的 switch 分支")
		}
	}
}

// checkSwitchExprYields 值位置 switch：必须有 default，每个分支顶层恰好一个
// y>，且所有 y> 类型一致。
func (a *Analyzer) checkSwitchExprYields(stmt *parser.SwitchStmt) {
	if stmt.Default == nil {
		a.diags.Error(stmt.GetPos(), "值位置的 switch 必须包含 default 分支")
	}
	var firstType *core.Type
	var firstPos core.SourcePos
	for _, body := range switchBodies(stmt) {
		ys := directBlockYields(body)
		if len(ys) != 1 {
			a.diags.Error(body.GetPos(), "switch 分支必须有且仅有一个 y>，发现 %d 个", len(ys))
			continue
		}
		t := InferExprType(ys[0].Value, a.st)
		if t == nil || t.Kind == core.TypeVoid {
			a.diags.Error(ys[0].GetPos(), "y> 的值必须有确定的非 void 类型")
			continue
		}
		if firstType == nil {
			firstType, firstPos = t, ys[0].GetPos()
			continue
		}
		// 无注解整数字面量按首个分支类型窄化（同 match / if / val 初始化）。
		if isIntegerLiteralExpr(ys[0].Value) && firstType.IsInteger() {
			continue
		}
		if !firstType.Equals(t) {
			a.diags.Error(ys[0].GetPos(), "switch 分支的 y> 类型不一致: '%s'（%d:%d）与 '%s'",
				firstType, firstPos.Line, firstPos.Column, t)
		}
	}
}

func (a *Analyzer) analyzeSwitch(stmt *parser.SwitchStmt, isExpr bool) {
	a.switchDepth++
	defer func() { a.switchDepth-- }()
	// 分析 switch 表达式
	if stmt.Subject != nil {
		a.analyzeExpr(stmt.Subject)
	}

	condMode := stmt.Subject == nil || isTrueLiteral(stmt.Subject)
	var subjectType *core.Type
	if !condMode {
		subjectType = InferExprType(stmt.Subject, a.st)
		if subjectType == nil || !isSwitchSubjectType(subjectType) {
			if subjectType == nil {
				a.diags.Error(stmt.Subject.GetPos(), "无法推断 switch 匹配表达式的类型")
			} else {
				a.diags.Error(stmt.Subject.GetPos(),
					"switch 的匹配表达式类型不支持: '%s'（支持 int/float/string/bool）",
					subjectType.String())
			}
			subjectType = nil
		}
	}

	// case 值在分支外求值（与执行路径无关）
	for _, caseClause := range stmt.Cases {
		for _, val := range caseClause.Values {
			a.analyzeExpr(val)
			if condMode {
				if t := InferExprType(val, a.st); t != nil && t.Kind != core.TypeBool {
					a.diags.Error(val.GetPos(),
						"条件 switch 的 case 必须是 bool 类型，得到 '%s'", t.String())
				}
				continue
			}
			// 值匹配：case 值必须是编译期常量表达式，且与 subject 类型兼容
			cv, err := constexpr.Eval(val, &globalConstEnv{a: a})
			if err != nil {
				a.reportConstErr(err)
				continue
			}
			if subjectType != nil {
				if _, err := constexpr.Convert(cv, subjectType, val.GetPos()); err != nil {
					a.diags.Error(val.GetPos(),
						"case 值与 switch 类型 '%s' 不兼容: %v", subjectType.String(), err)
				}
			}
		}
	}

	if isExpr {
		a.checkSwitchExprYields(stmt)
	} else {
		a.checkSwitchStatementYields(stmt)
	}

	// 路径敏感合并：只有命中的那个 case 会执行；未命中的 default/无匹配路径
	// 从基线状态继续。分支协议统一由 branch.go 处理。
	base := a.bc.Snapshot()
	var results []branchResult
	for _, caseClause := range stmt.Cases {
		a.bc.Restore(base)
		results = append(results, a.analyzeBranchBlock(base, caseClause.Body))
	}

	if stmt.Default != nil {
		a.bc.Restore(base)
		results = append(results, a.analyzeBranchBlock(base, stmt.Default))
	}

	// 无 default：可能一个 case 都不命中 → 基线路径也参与合并
	a.finishBranchesWithBase(base, results, stmt.Default == nil)
}

// checkMatchStatementYields 语句位置 match：分支中不允许直接出现 y>。
func (a *Analyzer) checkMatchStatementYields(stmt *parser.MatchStmt) {
	for _, c := range stmt.Cases {
		if c.Shorthand {
			a.diags.Error(c.Body.GetPos(),
				"match 的无块简写只能用于值位置（语句位置请写分支代码块）")
			continue
		}
		for _, y := range directBlockYields(c.Body) {
			a.diags.Error(y.GetPos(), "y> 只能用于值位置的 match 分支")
		}
	}
	if stmt.Wildcard != nil {
		if stmt.WildcardShorthand {
			a.diags.Error(stmt.Wildcard.GetPos(),
				"match 的无块简写只能用于值位置（语句位置请写分支代码块）")
			return
		}
		for _, y := range directBlockYields(stmt.Wildcard) {
			a.diags.Error(y.GetPos(), "y> 只能用于值位置的 match 分支")
		}
	}
}

// checkMatchBranchYield 校验值位置 match 的一个分支：顶层恰好一个 y>，
// 且与先前分支的类型一致。必须在分支作用域内调用，才能推断分支局部变量
// （例如 `val s := ...; y> s`）的类型。
func (a *Analyzer) checkMatchBranchYield(body *parser.BlockStmt, shorthand bool, firstType **core.Type, firstPos *core.SourcePos) {
	if body == nil {
		return
	}
	ys := directBlockYields(body)
	if len(ys) != 1 {
		a.diags.Error(body.GetPos(), "match 分支必须有且仅有一个 y>，发现 %d 个", len(ys))
		return
	}
	if shorthand {
		if _, isYield := ys[0].Value.(*parser.YieldExpr); isYield {
			a.diags.Error(ys[0].GetPos(), "match 的无块简写中不能再写 y>")
		}
	}
	t := InferExprType(ys[0].Value, a.st)
	if t == nil || t.Kind == core.TypeVoid {
		a.diags.Error(ys[0].GetPos(), "y> 的值必须有确定的非 void 类型")
		return
	}
	if *firstType == nil {
		*firstType, *firstPos = t, ys[0].GetPos()
		return
	}
	// 无注解整数字面量按首个分支类型窄化（与 val 初始化、数组元素一致）：
	// `match { ... => big_i128  ...  => 0 }` 里的 0 应适配 i128，而不是
	// 因字面量默认 i64 报「类型不一致」。
	if isIntegerLiteralExpr(ys[0].Value) && (*firstType).IsInteger() {
		return
	}
	if !(*firstType).Equals(t) {
		a.diags.Error(ys[0].GetPos(), "match 分支的 y> 类型不一致: '%s'（%d:%d）与 '%s'",
			*firstType, (*firstPos).Line, (*firstPos).Column, t)
	}
}

// analyzeMatch 分析枚举 match：subject 必须是枚举类型，每个模式必须是
// 该枚举类型的合法变体；分支独立作用域并按路径敏感方式合并借用状态。
// isExpr 表示值位置（分支用 y> 产出值）；语句位置分支禁止 y>。
func (a *Analyzer) analyzeMatch(stmt *parser.MatchStmt, isExpr bool) {
	if stmt.Subject == nil {
		return
	}
	a.analyzeExpr(stmt.Subject)
	subjectType := InferExprType(stmt.Subject, a.st)
	if subjectType == nil || subjectType.Kind != core.TypeEnum {
		a.diags.Error(stmt.Subject.GetPos(), "match 的匹配表达式必须是枚举类型")
	}

	covered := map[string]bool{}
	for _, c := range stmt.Cases {
		// 模式不是普通表达式：`Shape.Circle(r, n)` 的实参是绑定占位符，
		// 不能走 analyzeExpr（会当成函数调用报「未定义」）。这里只解析
		// 模式指向的枚举类型并校验变体存在。
		patternType := matchPatternEnumType(c.Pattern, subjectType, a.st,
			func(pos core.SourcePos, msg string) { a.diags.Error(pos, "%s", msg) })
		typeMatches := subjectType != nil && patternType != nil && subjectType.Equals(patternType)
		if subjectType != nil && patternType != nil && !typeMatches {
			a.diags.Error(c.Pattern.GetPos(), "match 模式类型不匹配: 期望 '%s'，得到 '%s'",
				subjectType.String(), patternType.String())
		}
		// 变体必须存在（`Shape.Nope => ...` 要报错）
		if name, ok := matchPatternVariant(c.Pattern); ok && subjectType != nil {
			if _, found := subjectType.EnumVariantByName(name); !found {
				a.diags.Error(c.Pattern.GetPos(), "枚举 '%s' 没有变体 '%s'",
					subjectType.Name, name)
			}
		}
		// 只有类型匹配的分支才算覆盖：其他枚举的同名选项不能顶替（枚举规范 §4/§6.2）。
		if typeMatches {
			if name, ok := matchPatternVariant(c.Pattern); ok {
				if covered[name] {
					a.diags.Error(c.Pattern.GetPos(),
						"match 模式 '%s.%s' 重复", subjectType.Name, name)
				}
				covered[name] = true
			}
		}
	}
	if !isExpr {
		a.checkMatchStatementYields(stmt)
	}

	// 穷尽检查：无通配分支时必须覆盖枚举的全部变体
	if subjectType != nil && subjectType.Kind == core.TypeEnum && stmt.Wildcard == nil {
		var missing []string
		for _, v := range subjectType.Variants {
			if !covered[v.Name] {
				missing = append(missing, subjectType.Name+"."+v.Name)
			}
		}
		if len(missing) > 0 {
			a.diags.Error(stmt.GetPos(), "match 未覆盖所有枚举选项：缺少 %s",
				strings.Join(missing, ", "))
		} else {
			stmt.Exhaustive = true // 每个分支都返回时，match 整体保证退出
		}
	}

	// 路径敏感合并：与 switch 相同（命中的分支之间互斥）。
	// 分支协议统一由 branch.go 处理；match 的分支体可能为 nil（无块简写），
	// 载荷绑定在 EnterScope 之后、分析块之前完成。
	base := a.bc.Snapshot()
	var results []branchResult
	var firstYieldType *core.Type
	var firstYieldPos core.SourcePos
	for _, c := range stmt.Cases {
		a.bc.Restore(base)
		cc := c
		pos := cc.Body.GetPos()
		if cc.Body == nil {
			pos = stmt.GetPos()
		}
		results = append(results, a.analyzeBranch(base, pos, blockAlwaysExits(cc.Body), func() {
			// 载荷绑定（D331）：`Shape.Circle(r, n) => { ... }`。
			// 绑定变量是分支体作用域内的局部符号，按变体声明的载荷字段取类型。
			a.bindMatchCaseVars(cc, subjectType)
			if cc.Body != nil {
				a.analyzeBlock(cc.Body)
				if isExpr {
					a.checkMatchBranchYield(cc.Body, cc.Shorthand, &firstYieldType, &firstYieldPos)
				}
			}
		}))
	}

	if stmt.Wildcard != nil {
		a.bc.Restore(base)
		wild := stmt.Wildcard
		results = append(results, a.analyzeBranch(base, wild.GetPos(), blockAlwaysExits(wild), func() {
			a.analyzeBlock(wild)
			if isExpr {
				a.checkMatchBranchYield(wild, stmt.WildcardShorthand, &firstYieldType, &firstYieldPos)
			}
		}))
	}

	if isExpr {
		stmt.ValueType = firstYieldType
	}

	// 无通配分支：枚举值可能一个都不命中（编译器不检查变体覆盖完整性）
	a.finishBranchesWithBase(base, results, stmt.Wildcard == nil)

	// match 载荷绑定变量是 subject 载荷的**借用视图**（D379）：把它返回/存
	// 容器/交给拥有型形参时，翻译器按值语义物化独立副本（viewNeedsCopyExpr
	// + 各处 promote）。因此 subject 始终保留完整所有权，正常按作用域释放；
	// 这里**不再**把 subject 整体标记为已转移——那会让枚举本体与其余载荷
	// 字段全部泄漏（实测 val/103、enum 系列）。
}

// matchBindingVarMoved 该 match 是否有绑定变量在分支内被**返回**（移出到调用方）。
//
// 只认「返回」这一种：绑定变量是 subject 载荷的**借用视图**（16_enum.md §2.2，
// D379），把它传给别的函数参数是借用（只读参数不转移、可变参数是借用），
// 赋给局部变量由翻译器深拷贝。这些都不会让 subject 悬垂，不该把 subject
// 判为已转移——否则 `r> match inst { ... _ => single(inst) }` 这类完全合法的
// 写法会被误报「变量已转移」（D389）。
//
// 只有把载荷**返回**出去，所有权才真正交给调用方，而 subject 仍持有同一块
// 内存 → 必须判 subject 已转移（与 effect 层 matchBindingEscapes 同一口径）。
func matchBindingVarMoved(a *Analyzer, m *parser.MatchStmt) bool {
	for _, c := range m.Cases {
		for _, b := range c.Bindings {
			if b == nil || b.Value == "_" {
				continue
			}
			if bindingReturned(c.Body, b.Value) {
				return true
			}
		}
	}
	return false
}

// matchPatternEnumType 解析 match 模式指向的枚举类型。
//
// 模式形如 `Shape.Circle` / `Shape.Circle(r)` / `pkg.Shape.Circle`，
// 返回 Shape 的类型。解析不出来时退回 subjectType：模式与 subject 的
// 一致性由「变体是否属于 subject 枚举」的检查兜底，这样既不会误报
// 类型不匹配，也仍然拒绝跨枚举的同名变体。
// matchPatternEnumType 解析 match 模式指向的枚举类型。
//
// 模式形如 `Shape.Circle` / `Shape.Circle(r)` / `pkg.Shape.Circle`，
// 返回 Shape 的类型。解析不出来时**报错**并返回 subject 类型：
// 静默回退会让 `N.V0(...)`（枚举名写错）通过检查，最终生成引用未定义
// 类型的非法 IR（用户看到的是 LLVM 底层错误而不是「枚举未定义」）。
func matchPatternEnumType(pattern parser.Expr, subjectType *core.Type,
	st *SymbolTable, report func(core.SourcePos, string)) *core.Type {
	target := matchPatternTarget(pattern)
	infix, ok := target.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return subjectType
	}
	if sym := lookupEnumSymIn(infix.Left, st); sym != nil {
		return sym.Type
	}
	// 泛型枚举实例（D380）：模式 `Maybe.Some` 的 `Maybe` 是泛型枚举模板
	// （无具体 Type），变体从 subject 的实例类型 `Maybe<i64>` 取。左名去掉
	// `<...>` 后等于 subject 枚举基名时，回退 subject 类型（不报未定义）。
	if subjectType != nil && subjectType.Kind == core.TypeEnum {
		leftName := ""
		if id, ok := infix.Left.(*parser.Identifier); ok {
			leftName = id.Value
		} else if parts, ok := dottedParts(infix.Left); ok && len(parts) > 0 {
			leftName = strings.Join(parts, ".")
		}
		if leftName != "" {
			base := subjectType.Name
			if i := strings.Index(base, "<"); i >= 0 {
				base = base[:i]
			}
			if i := strings.LastIndex(base, "."); i >= 0 {
				base = base[i+1:]
			}
			// leftName 可能是 `Maybe` 或 `lib.Maybe`——取最后一段比较。
			leftShort := leftName
			if i := strings.LastIndex(leftShort, "."); i >= 0 {
				leftShort = leftShort[i+1:]
			}
			if leftShort == base {
				return subjectType
			}
		}
	}
	// 模式左侧既不是枚举也不是变量（变量形式 `x.Variant` 无意义）→ 报错
	if id, ok := infix.Left.(*parser.Identifier); ok {
		if _, isVar := stResolveLocal(st, id.Value); !isVar {
			report(infix.Left.GetPos(), "枚举 '"+id.Value+"' 未定义")
		}
	} else if parts, ok := dottedParts(infix.Left); ok && len(parts) > 0 {
		report(infix.Left.GetPos(), "枚举 '"+strings.Join(parts, ".")+"' 未定义")
	}
	return subjectType
}

// stResolveLocal 判断标识符在当前作用域是否解析为值（变量/常量）。
func stResolveLocal(st *SymbolTable, name string) (*Symbol, bool) {
	sym := st.Resolve(name)
	if sym == nil {
		return nil, false
	}
	switch sym.Kind {
	case SymConstant, SymVariable, SymFunction, SymPackage:
		return sym, true
	}
	return sym, false
}

// matchPatternTarget 取出模式里「变体访问」那个表达式：
// `Shape.Circle(r, n)` → `Shape.Circle`；纯标签模式原样返回。
// 模式实参是绑定占位符，不参与求值。
func matchPatternTarget(pattern parser.Expr) parser.Expr {
	if call, ok := pattern.(*parser.CallExpr); ok {
		return call.Func
	}
	return pattern
}

// matchPatternVariant 从 match 模式里取出「变体名」。
//
//	supported forms: Shape.Circle / Shape.Circle(r, n)
//	Left 是枚举（或包名.枚举）的点号链，Right 是变体标识符。
//	模式是 CallExpr 时（写了绑定实参），取其 Func。
func matchPatternVariant(pattern parser.Expr) (string, bool) {
	if call, ok := pattern.(*parser.CallExpr); ok {
		pattern = call.Func
	}
	infix, ok := pattern.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return "", false
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok {
		return "", false
	}
	return right.Value, true
}

// bindMatchCaseVars 把 match 分支的载荷绑定变量注册为分支局部符号（D331）。
//
// 校验：
//   - 纯标签变体不能写绑定实参（`Color.Red(x)` 报错）；
//   - 带载荷变体必须写齐与载荷字段数量一致的绑定（用 `_` 跳过也可以，
//     但要显式写出来）；
//   - 不做绑定可以只写变体名（相当于全部忽略）。
func (a *Analyzer) bindMatchCaseVars(c parser.MatchCase, subjectType *core.Type) {
	variantName, ok := matchPatternVariant(c.Pattern)
	if !ok || subjectType == nil || subjectType.Kind != core.TypeEnum {
		return
	}
	variant, found := subjectType.EnumVariantByName(variantName)
	if !found {
		return // 变体不存在的错误由变体访问校验报告
	}
	if !c.HasBindingArgs {
		return // 只写变体名：不绑定（带载荷也可，等于全部忽略）
	}
	if !variant.HasPayload() {
		a.diags.Error(c.Pattern.GetPos(),
			"枚举选项 '%s.%s' 不带载荷，不能写绑定实参", subjectType.Name, variantName)
		return
	}
	if len(c.Bindings) != len(variant.Fields) {
		a.diags.Error(c.Pattern.GetPos(),
			"枚举选项 '%s.%s' 有 %d 个载荷字段，模式绑定了 %d 个",
			subjectType.Name, variantName, len(variant.Fields), len(c.Bindings))
		return
	}
	for i, b := range c.Bindings {
		if b == nil || b.Value == "_" {
			continue // 占位：该位置不绑定
		}
		ft := variant.Fields[i].Type
		if ft == nil {
			ft = core.I64Type // 载荷类型尚未解析（不应发生）：退化为整数
		}
		a.st.Define(&Symbol{
			Name:  b.Value,
			Kind:  SymConstant,
			Type:  ft,
			IsMut: false,
			// 绑定变量按值持有载荷（字符串/结构体等需要析构的由分支作用域收尾释放）
			ExportLevel: core.ExportNone,
		})
		// 与普通 val 声明一致：所有权 + 分配标记 + 释放方式全部走同一入口
		// （decl.go），否则分支体结束时不释放绑定的容器/结构体载荷（泄漏），
		// 且翻译器拿不到 Ownership/析构类型。
		a.declareVar(b.Value, b.GetID(), b.GetPos(), ft, nil)
	}
}

// analyzeSelect 分析 select 多路通道等待：
// 每个 case 绑定变量为 Option<T>（与 chan.recv() 相同的所有权语义——
// 堆本体、作用域结束整体释放）；分支路径敏感合并（同 switch）。
func (a *Analyzer) analyzeSelect(stmt *parser.SelectStmt) {
	if len(stmt.Arms) == 0 {
		a.diags.Error(stmt.GetPos(), "select 至少需要一个 case 分支")
		return
	}
	base := a.bc.Snapshot()
	var results []branchResult
	for _, arm := range stmt.Arms {
		a.analyzeExpr(arm.Chan)
		// 无注解通道：select 的 send 分支可从发送值推断元素类型；
		// recv 分支无从推断 → 要求写 Chan<T>（并发规范 §2.5）。
		if arm.SendValue != nil {
			a.crossModifierAllowed++ // select 的 send 分支是合法跨界位置
			a.analyzeExpr(arm.SendValue)
			a.crossModifierAllowed--
			if a.needsCrossModifier(arm.SendValue) && crossModifierOf(arm.SendValue) == "" {
				// MAL §9.4：裸移动类型按透明拷贝发送（翻译器深拷贝）。
				if a.markers != nil {
					a.markers.MarkImplicitChanCopy(arm.SendValue.GetID())
				}
			}
			if sym := a.pendingChanOf(arm.Chan); sym != nil {
				if vt := InferExprType(arm.SendValue, a.st); vt != nil && vt.Kind != core.TypeVoid {
					a.resolveChanElem(sym, vt)
				}
			}
		} else {
			a.requireChanElem(arm.Chan, arm.Chan.GetPos())
		}
		chanType := InferExprType(arm.Chan, a.st)
		if chanType == nil || chanType.Kind != core.TypeChan {
			a.diags.Error(arm.GetPos(), "select 分支的通道表达式必须是 Chan<T>")
			continue
		}
		var optType *core.Type
		if arm.SendValue != nil {
			// send 分支：值在真正选中该分支时才求值/发送（懒求值）。
			// 所有权按「retain 副本」处理（不把来源变量标记为 move）——
			// 分支未必命中，条件性 move 无法在编译期表达，泄漏方向安全。
			if !a.checkBigLiteralTarget(arm.SendValue, chanType.ElemType, arm.SendValue.GetPos()) {
				if vt := InferExprType(arm.SendValue, a.st); vt != nil &&
					!vt.Equals(chanType.ElemType) && !a.isTypeCompatible(vt, chanType.ElemType) {
					// 未定型字面量按通道元素类型窄化（与普通 send 一致）。
					if !a.literalCompatHandled(arm.SendValue, chanType.ElemType, arm.SendValue.GetPos()) {
						a.diags.Error(arm.SendValue.GetPos(),
							"select send 值类型不匹配: 通道元素 '%s'，得到 '%s'",
							chanType.ElemType.String(), vt.String())
					}
				}
			}
			arm.OptTyp = ""
		} else {
			optType = core.NewOptionType(chanType.ElemType)
			arm.OptTyp = core.OptionTypeName(chanType.ElemType)
		}

		a.bc.Restore(base)
		armCopy := arm
		results = append(results, a.analyzeBranch(base, armCopy.Body.GetPos(),
			blockAlwaysExits(armCopy.Body), func() {
				if armCopy.Var != nil {
					// 直接以 Option<T> 注册绑定变量（不走 analyzeVal 的类型字符串
					// 往返——泛型实例化的源码名不可靠），drop 语义与 recv 结果一致。
					sourceName := armCopy.Var.Value
					a.renameShadowed(armCopy.Var)
					sym := &Symbol{
						Name:        armCopy.Var.Value,
						Kind:        SymConstant,
						Type:        optType,
						ExportLevel: getExportLevel(armCopy.Var.Value),
						Pos:         armCopy.Var.GetPos(),
					}
					if !a.defineVarSymbol(sourceName, sym) {
						a.diags.Error(armCopy.Var.GetPos(), "变量 '%s' 已在当前作用域中定义", sourceName)
					}
					// 与普通 val 声明走同一入口（decl.go）：所有权 + 标记一致
					a.declareVar(armCopy.Var.Value, armCopy.Var.GetID(), armCopy.Var.GetPos(), optType, nil)
				}
				a.analyzeBlock(armCopy.Body)
			}))
	}
	if stmt.Default != nil {
		a.bc.Restore(base)
		def := stmt.Default
		results = append(results, a.analyzeBranchBlock(base, def))
	}
	// 无 default：select 可能全部未就绪——但无 default 的 select 必然
	// 挂起直至就绪，不存在「跳过」路径，基线不参与合并。
	a.finishBranches(base, results)
}
func (a *Analyzer) analyzeTypeAlias(stmt *parser.TypeAliasStmt) {
	if stmt.Name == nil || stmt.Target == nil {
		return
	}
	a.checkPackageDeclName(stmt.Name, "类型别名")

	name := stmt.Name.Value
	targetName := stmt.Target.Value

	// 解析目标类型（void 只允许编译器内部使用）
	if typeNameUsesVoid(targetName) {
		a.diags.Error(stmt.Target.GetPos(), "不能定义 void 类型的别名")
		return
	}
	a.checkTypeAccess(targetName, stmt.Target.GetPos())
	targetType := ResolveTypeName(targetName, a.st)
	if targetType == nil {
		a.diags.Error(stmt.Target.GetPos(), "未定义的类型 '%s'", targetName)
		targetType = core.I64Type // 默认类型
	}

	// 注册类型别名
	exportLevel := getExportLevel(name)
	a.st.Define(&Symbol{
		Name:        name,
		Kind:        SymStruct, // 类型别名作为结构体类型处理
		Type:        targetType,
		ExportLevel: exportLevel,
	})
}

// analyzeInterface 分析接口声明
func (a *Analyzer) analyzeInterface(stmt *parser.InterfaceStmt) {
	if stmt.Name == nil {
		return
	}
	a.checkPackageDeclName(stmt.Name, "接口")

	name := stmt.Name.Value

	// 注册接口定义（用于约束检查）
	a.interfaceDefs[name] = stmt.Methods
	a.interfaceNames[name] = true

	// 接口不是值类型：V1 无虚表/动态派发，接口名不能出现在值/类型标注位置。
	// 这里不再登记伪装成空结构体的 Symbol（详见 resolveTypeNameAt 的诊断）。
	exportLevel := getExportLevel(name)

	// 注册接口方法（用于后续 impl 检查）
	var facts []DeclFactFunc
	for _, method := range stmt.Methods {
		if method.Name == nil {
			continue
		}

		// 构建方法类型
		var paramTypes []*core.Type
		var factParams []DeclFactParam
		for _, p := range method.Params {
			t := ResolveTypeName(p.Type.Value, a.st)
			if t == nil {
				t = core.I64Type
			}
			paramTypes = append(paramTypes, t)
			pn := ""
			if p.Name != nil {
				pn = p.Name.Value
			}
			factParams = append(factParams, DeclFactParam{Name: pn, Type: t.String()})
		}

		retType := core.VoidType
		if method.ReturnType != nil {
			t := ResolveTypeName(method.ReturnType.Value, a.st)
			if t != nil {
				retType = t
			}
		}
		ret := ""
		if retType != core.VoidType {
			ret = retType.String()
		}
		facts = append(facts, DeclFactFunc{
			Name: method.Name.Value, Params: factParams,
			Return: ret, Pos: method.Name.GetPos(), IsMethod: true,
		})

		methodType := core.NewFuncType(paramTypes, retType)
		fullName := name + "." + method.Name.Value

		a.st.Define(&Symbol{
			Name:        fullName,
			Kind:        SymFunction,
			Type:        methodType,
			ExportLevel: exportLevel,
		})
	}
	if a.RecordTypes {
		a.declFacts.recordInterface(stmt, facts, a.currentPkg)
	}
}

// analyzeSpawnExpr 分析 spawn call_expr：
//   - 必须位于结构化作用域内；
//   - 实参所有权转移给任务（标识符按 move 处理）。
func (a *Analyzer) analyzeSpawnExpr(e *parser.SpawnExpr) {
	if a.scopeDepth == 0 {
		a.diags.Error(e.GetPos(), "spawn 必须位于某个 scope 内")
	}
	call, ok := e.Call.(*parser.CallExpr)
	if !ok {
		a.diags.Error(e.GetPos(), "spawn 的操作数必须是函数调用")
		if e.Call != nil {
			a.analyzeExpr(e.Call)
		}
		return
	}
	// 多返回值函数可以 spawn：把 N 个返回值打包成一个隐藏结果结构体，
	// 作为 Task<__TaskResult_N> 的单一结果槽。wait() 侧按字段解包。
	// 这里合成结构体类型并记录在 SpawnExpr 节点上，供类型推导使用。
	if multi, _, ok := a.multiReturnTypes(call); ok {
		fields := make([]core.StructField, len(multi))
		for i, t := range multi {
			fields[i] = core.StructField{Name: fmt.Sprintf("f%d", i), Type: t}
		}
		name := fmt.Sprintf("__TaskResult_%d", e.ID)
		a.st.spawnResultStructs[e.ID] = core.NewStructType(name, fields)
	}
	// Task 结果经 16 字节双字槽在任务闭包与等待方之间传递：标量/字符串/
	// 容器/结构体/枚举直接搬运或按位模式打包；浮点/布尔/窄整数由闭包打包、
	// 等待方对称还原；128 位整数用满双字槽（nsoar_task_wait_wide）。
	if ret := InferCallType(call, a.st); ret != nil && !taskResultSupported(ret) {
		a.diags.Error(e.GetPos(),
			"spawn 暂不支持 '%s' 类型的返回值（支持 int/float/bool/窄整数/void/string/数组/Map/结构体/错误元组）",
			ret.String())
	}
	// 常规调用分析（参数/目标检查），随后强制所有移动类型实参转移所有权。
	// spawn 的被调函数在子任务执行，不属于当前任务的挂起点——临时标记豁免。
	prevMultiAllowed := a.multiRetAllowed
	if a.multiRetAllowed == nil {
		a.multiRetAllowed = call // 已给出 spawn 专用诊断，抑制通用「必须解包」
	}
	prevMarked := a.markedCall
	prevInHandler := a.inErrorHandler
	a.markedCall = call
	a.inErrorHandler = true  // 子任务的错误由 Task 结果携带，不向 spawn 点传播
	a.crossModifierAllowed++ // spawn 实参是合法的跨界位置
	a.analyzeExpr(call)
	a.crossModifierAllowed--
	a.markedCall = prevMarked
	a.inErrorHandler = prevInHandler
	a.multiRetAllowed = prevMultiAllowed
	for _, arg := range call.Args {
		// 并发规范 §2.4：移动类型（string/数组/Map/结构体/闭包）跨任务边界
		// 必须显式选择 .move() / .clone() / .share()。裸变量静默复制会让
		// 所有权意图不可见，也掩盖 arena 值跨界。
		if a.needsCrossModifier(arg) && crossModifierOf(arg) == "" {
			a.diags.Error(arg.GetPos(),
				"值 '%s' 跨任务边界，请使用 .move() / .clone() / .share()", exprName(arg))
			continue
		}
		// 带用户析构的类型（sync.* 等句柄包装）跨任务：编译器无法替库臆造所有权语义
		// （本体是栈值、句柄需按库的 clone 语义复制），静默跨界会释放别人的句柄
		// 或 free 非堆内存。安全方向是编译期明确拒绝，并指路。
		if at := InferExprType(arg, a.st); at != nil {
			if at.Kind == core.TypeStruct && a.structDropper(descKeyOf(at)) != "" {
				// 允许：arg 形式为 <expr>.clone() 且该类型提供了 fn clone(self)
				// → 翻译器调用用户克隆，任务持有独立的一份所有权。
				if !a.isUserCloneCall(arg, descKeyOf(at)) {
					a.diags.Error(arg.GetPos(),
						"类型 '%s' 带自定义析构，不能直接跨任务传递；请用 .clone()（需类型实现 fn clone(self)），或改传句柄（int）", at.Name)
					continue
				}
			}
		}
		id, ok := arg.(*parser.Identifier)
		if !ok {
			continue
		}
		if t := InferExprType(id, a.st); t != nil && a.isMoveType(t) {
			// 普通调用分析可能已按参数效果 move；避免重复 move 报错
			if st := a.bc.GetVariableState(id.Value); st != nil && !st.Info.canMove() {
				continue
			}
			a.bc.MoveVariable(id.Value, id.GetID(), id.GetPos())
		}
	}
}

// taskResultSupported 判断任务结果类型能否无损搬运
// （并发规范 ESC语法与语义.md §2.2：int/void/string/数组/Map/结构体；
// 错误型函数的 Task<{value,error}> 以值槽类型参与判断）。
//
// 结果槽是**16 字节**（D378）：一字类型用低 8 字节（浮点/布尔/窄整数按
// 位模式或符号扩展打包），128 位整数用满 16 字节——与容器/结构体字段
// 同一槽宽模型，不装箱、不额外堆分配。
func taskResultSupported(t *core.Type) bool {
	if t == nil {
		return true
	}
	switch t.Kind {
	case core.TypeVoid, core.TypeI64, core.TypeString,
		core.TypeArray, core.TypeMap, core.TypeStruct, core.TypeEnum,
		core.TypeI8, core.TypeI16, core.TypeI32,
		core.TypeU8, core.TypeU16, core.TypeU32, core.TypeU64,
		core.TypeI128, core.TypeU128,
		core.TypeF32, core.TypeF64, core.TypeBool:
		return true
	}
	return false
}

// isUserCloneCall 判断实参是否为「带用户克隆的类型」上的 .clone() 调用
// （跨边界受控传递：翻译器会用用户 fn clone 复制一份独立所有权）
func (a *Analyzer) isUserCloneCall(arg parser.Expr, structName string) bool {
	call, ok := arg.(*parser.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	infix, ok := call.Func.(*parser.InfixExpr)
	if !ok || infix.Operator != "." {
		return false
	}
	right, ok := infix.Right.(*parser.Identifier)
	if !ok || right.Value != "clone" {
		return false
	}
	return a.structCloner(structName) != ""
}

// analyzeScopeExpr 分析 scope/try_scope：独立符号作用域 + 并发作用域深度。
func (a *Analyzer) analyzeScopeExpr(e *parser.ScopeExpr) {
	a.st.EnterScope("")
	a.scopeDepth++
	if e.Body != nil {
		a.analyzeBlock(e.Body)
	}
	// try_scope 的块值类型必须在块作用域内推断（块内变量退出作用域后不可见）。
	// 每次分析都重算：泛型特化体共享同一 AST，第一次实例化的块值类型
	// （如 []int8）不能缓存给后续实例（如 []string）。
	if e.IsTry {
		if t := inferBlockValueType(e.Body, a.st); t != nil && t.Kind != core.TypeVoid {
			e.ValueType = coreTypeCanonicalName(t)
		}
	}
	a.scopeDepth--
	// 末表达式作为块值时转移所有权（与 y> 一致）。必须在 ExitScope 之前：
	// 块值离开作用域后仍被调用方使用，不能按块内变量释放。
	if e.IsTry && e.Body != nil && len(e.Body.Stmts) > 0 {
		if es, ok := e.Body.Stmts[len(e.Body.Stmts)-1].(*parser.ExprStmt); ok {
			if _, isYield := es.Expr.(*parser.YieldExpr); !isYield {
				a.moveExprIfIdent(es.Expr)
			}
		}
	}
	a.st.ExitScope()
}

// ============================================================================
// 挂起效果分析（ESC）
// ============================================================================
