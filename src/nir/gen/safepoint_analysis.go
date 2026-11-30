package nirgen

import "Nsoar/parser"

// ============================================================================
// safepoint 可达性分析
//
// 循环回边上的 safepoint（抢占 + 协作取消）只对「可能作为任务体执行」的
// 代码有意义：主线代码运行在 main 线程上（t_cur_task == NULL），运行时
// 直接返回，但每次迭代一次外部调用的代价会阻止 LLVM 把循环变量留在寄存器
// 里，热数值循环（Mandelbrot/BinaryTrees 等）会慢一个数量级。
//
// 因此先做一次保守的调用图分析：只有从「含 spawn 的函数」或「spawn 目标
// 函数」可达的函数才插入 safepoint。未参与并发的函数零开销。
//
// 保守方向：只可能少标记（漏掉经由函数指针间接调用的目标），不会误标记
// 主线热点。函数指针间接调用链上的 CPU 循环没有 safepoint，文档化为限制。
// ============================================================================

// spScan 遍历一个函数体：是否含 spawn、调用了哪些具名函数
type spScan struct {
	hasSpawn   bool
	hasSuspend bool
	calls      map[string]bool
}

// blockContainsSuspend 判断块内是否含挂起点（后缀 `!`）。
// 含挂起点的循环已经会在挂起处让出 worker，无需额外插入 safepoint；
// 只为纯 CPU 循环插入，避免每次迭代一次外部调用的开销。
func blockContainsSuspend(b *parser.BlockStmt) bool {
	s := &spScan{calls: map[string]bool{}}
	s.block(b)
	return s.hasSuspend
}

func (s *spScan) block(b *parser.BlockStmt) {
	if b == nil {
		return
	}
	for _, st := range b.Stmts {
		s.stmt(st)
	}
}

func (s *spScan) stmt(st parser.Stmt) {
	switch n := st.(type) {
	case nil:
		return
	case *parser.ValStmt:
		for _, v := range n.Values {
			s.expr(v)
		}
	case *parser.FnStmt:
		s.block(n.Body)
	case *parser.IfStmt:
		s.expr(n.Condition)
		s.block(n.Consequence)
		s.stmt(n.Alternative)
	case *parser.MatchStmt:
		s.expr(n.Subject)
		for _, c := range n.Cases {
			s.expr(c.Pattern)
			s.block(c.Body)
		}
		s.block(n.Wildcard)
	case *parser.ForStmt:
		s.stmt(n.Init)
		s.expr(n.Condition)
		s.stmt(n.Update)
		s.expr(n.IterExpr)
		s.block(n.Body)
	case *parser.ReturnStmt:
		for _, v := range n.Values {
			s.expr(v)
		}
	case *parser.DeferStmt:
		s.expr(n.Expr)
	case *parser.BlockStmt:
		s.block(n)
	case *parser.UnsafeStmt:
		// unsafe 是词法块：块内语句照常参与挂起点扫描
		s.block(n.Body)
	case *parser.ExprStmt:
		s.expr(n.Expr)
	case *parser.SwitchStmt:
		s.expr(n.Subject)
		for _, c := range n.Cases {
			for _, v := range c.Values {
				s.expr(v)
			}
			s.block(c.Body)
		}
		s.block(n.Default)
	case *parser.SelectStmt:
		for _, arm := range n.Arms {
			s.expr(arm.Chan)
			s.block(arm.Body)
		}
		s.block(n.Default)
	}
}

func (s *spScan) expr(e parser.Expr) {
	switch n := e.(type) {
	case nil:
		return
	case *parser.InfixExpr:
		s.expr(n.Left)
		s.expr(n.Right)
	case *parser.PrefixExpr:
		s.expr(n.Right)
	case *parser.CallExpr:
		// 直接调用 / 限定调用 / 方法调用：记录被调函数名
		switch f := n.Func.(type) {
		case *parser.Identifier:
			s.calls[f.Value] = true
		case *parser.InfixExpr:
			if id, ok := f.Right.(*parser.Identifier); ok {
				s.calls[id.Value] = true
			}
			s.expr(f.Left)
		default:
			s.expr(f)
		}
		for _, a := range n.Args {
			s.expr(a)
		}
	case *parser.ClosureExpr:
		s.block(n.Body)
	case *parser.IndexExpr:
		s.expr(n.Left)
		s.expr(n.Index)
	case *parser.SliceExpr:
		s.expr(n.Left)
		s.expr(n.Low)
		s.expr(n.High)
	case *parser.CastExpr:
		s.expr(n.Value)
	case *parser.ArrayLit:
		for _, el := range n.Elems {
			s.expr(el)
		}
	case *parser.MapLit:
		for _, k := range n.Keys {
			s.expr(k)
		}
		for _, v := range n.Vals {
			s.expr(v)
		}
	case *parser.StructLit:
		for _, v := range n.Fields {
			s.expr(v)
		}
	case *parser.YieldExpr:
		s.expr(n.Value)
	case *parser.SpawnExpr:
		s.hasSpawn = true
		s.expr(n.Call)
	case *parser.SuspendExpr:
		s.hasSuspend = true
		s.expr(n.Value)
	case *parser.ScopeExpr:
		s.block(n.Body)
	case *parser.MatchStmt:
		s.expr(n.Subject)
		for _, c := range n.Cases {
			s.expr(c.Pattern)
			s.block(c.Body)
		}
		s.block(n.Wildcard)
	case *parser.ErrorHandlerExpr:
		s.expr(n.Expr)
		s.expr(n.Handler)
	case *parser.BlockExpr:
		s.block(n.Block)
	case *parser.AssignExpr:
		s.expr(n.Left)
		s.expr(n.Right)
	}
}

// safepointReachable 返回需要插入循环 safepoint 的函数名集合。
func safepointReachable(program *parser.Program) map[string]bool {
	funcs := make(map[string]*parser.FnStmt)
	var visitFn func(fn *parser.FnStmt)
	visitFn = func(fn *parser.FnStmt) {
		if fn == nil || fn.Name == nil || fn.Body == nil {
			return
		}
		funcs[fn.Name.Value] = fn
	}
	for _, st := range program.Stmts {
		switch n := st.(type) {
		case *parser.FnStmt:
			visitFn(n)
		case *parser.ImplStmt:
			for _, m := range n.Methods {
				visitFn(m)
			}
		}
	}

	scans := make(map[string]*spScan, len(funcs))
	for name, fn := range funcs {
		s := &spScan{calls: map[string]bool{}}
		s.block(fn.Body)
		scans[name] = s
	}

	marked := map[string]bool{}
	// 根：含 spawn 的函数 + spawn 的目标函数（上面已把 spawn 调用的函数名
	// 记入 calls，但根需要区分「被 spawn」——保守起见从含 spawn 的函数出发）
	var queue []string
	for name, s := range scans {
		if s.hasSpawn {
			if !marked[name] {
				marked[name] = true
				queue = append(queue, name)
			}
		}
	}
	// 含 spawn 的函数体内所有被调用者都可能在任务上下文中执行
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		s := scans[name]
		if s == nil {
			continue
		}
		for callee := range s.calls {
			if !marked[callee] {
				if _, exists := funcs[callee]; exists {
					marked[callee] = true
					queue = append(queue, callee)
				}
			}
		}
	}
	return marked
}
