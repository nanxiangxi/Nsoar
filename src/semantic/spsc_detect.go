package semantic

import (
	"Nsoar/parser"
	"reflect"
)

// ============================================================================
// 编译期零成本 SPSC 判定（chan.new → chan.new_spsc）
// ============================================================================
//
// chan.new_spsc 把环形缓冲的位置推进从「CAS + 每槽序号」降级为纯位置指针
// （见 src/runtime/rt_chan.inc 与 docs/语言设计/并发/架构设计.md），代价是
// 运行期强制「唯一发送者 + 唯一接收者」契约（第二个身份 panic）。此前尝试
// 让运行时按线程身份自动降级失败：安全降级需要每消息一次 StoreLoad 屏障，
// 反而更慢。因此降级必须由编译期**证明**，运行时零成本。
//
// 本文件对 `val x: Chan<T> = chan.new(cap)` 做保守别名分析，只有能证明
// 「恰好一个发送者 + 一个接收者」时才允许发射 nsoar_chan_new_spsc。
// 判定条件（全部满足才降级，任一条无法确认就保持通用 MPMC）：
//
//  1. 通道变量的全部使用都在创建它的函数体内可见（出现闭包即放弃）；
//  2. 该变量恰好被 clone 两次，且两次 clone 都是 spawn 调用的直接实参；
//  3. 两次 spawn 都不在循环内（否则运行期会派生出多个发送/接收者）；
//  4. 被 spawn 的函数体对形参只有 send / recv / close，不 clone、不外传、
//     不存字段、不含闭包/select；两次 spawn 合计至多一个发送者、一个接收者。
//
// 漏判只损失性能，误判会破坏内存安全 —— 因此一律从严。

// spscWalkCtx AST 遍历上下文
type spscWalkCtx struct {
	loopDepth int // 当前所处的 for 循环嵌套深度
}

// walkASTNodes 以反射遍历 AST 子树，对每个节点指针回调 visit。
// seen 按指针去重，防止异常结构造成无限递归。
func walkASTNodes(v reflect.Value, ctx spscWalkCtx, visit func(reflect.Value, spscWalkCtx), seen map[uintptr]bool) {
	if !v.IsValid() {
		return
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		walkASTNodes(v.Elem(), ctx, visit, seen)
	case reflect.Ptr:
		if v.IsNil() {
			return
		}
		p := v.Pointer()
		if seen[p] {
			return
		}
		seen[p] = true
		visit(v, ctx)
		// for 循环体内的 spawn 会在运行期派生出多个发送/接收者
		if _, isFor := v.Interface().(*parser.ForStmt); isFor {
			ctx.loopDepth++
		}
		walkASTNodes(v.Elem(), ctx, visit, seen)
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			if t.Field(i).PkgPath != "" { // 非导出字段（nodeBase 等）不参与
				continue
			}
			walkASTNodes(v.Field(i), ctx, visit, seen)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			walkASTNodes(v.Index(i), ctx, visit, seen)
		}
	}
}

// cloneReceiverOf 若 e 形如 `name.clone()`，返回接收者标识符节点。
func cloneReceiverOf(e parser.Expr, name string) *parser.Identifier {
	call, ok := e.(*parser.CallExpr)
	if !ok || len(call.Args) != 0 {
		return nil
	}
	inf, ok := call.Func.(*parser.InfixExpr)
	if !ok || inf.Operator != "." {
		return nil
	}
	m, ok := inf.Right.(*parser.Identifier)
	if !ok || m.Value != "clone" {
		return nil
	}
	left, ok := inf.Left.(*parser.Identifier)
	if !ok || left.Value != name {
		return nil
	}
	return left
}

// chanParamRole 扫描被 spawn 的函数体，判断通道形参的角色。
// 只允许 `p.send(...)` / `p.recv()` / `p.close()`；出现 clone、外传、
// 存字段、闭包、select、同名遮蔽等一律返回 ok=false。
func chanParamRole(body *parser.BlockStmt, paramName string) (sends, recvs, ok bool) {
	if body == nil || paramName == "" {
		return false, false, false
	}
	var idents []*parser.Identifier
	allowed := make(map[*parser.Identifier]bool)
	decls := make(map[*parser.Identifier]bool)
	bad := false
	walkASTNodes(reflect.ValueOf(body), spscWalkCtx{}, func(v reflect.Value, ctx spscWalkCtx) {
		switch x := v.Interface().(type) {
		case *parser.Identifier:
			if x.Value == paramName {
				idents = append(idents, x)
			}
		case *parser.ValStmt:
			for _, n := range x.Names {
				if n != nil && n.Value == paramName {
					decls[n] = true
				}
			}
		case *parser.ForStmt:
			if x.IndexVar != nil && x.IndexVar.Value == paramName {
				decls[x.IndexVar] = true
			}
			if x.IterVar != nil && x.IterVar.Value == paramName {
				decls[x.IterVar] = true
			}
		case *parser.ClosureExpr:
			bad = true // 闭包可能被多次派生 → 身份数不可静态确认
		case *parser.SelectStmt:
			bad = true
		case *parser.CallExpr:
			inf, isInf := x.Func.(*parser.InfixExpr)
			if !isInf || inf.Operator != "." {
				return
			}
			recv, isID := inf.Left.(*parser.Identifier)
			m, isM := inf.Right.(*parser.Identifier)
			if !isID || !isM || recv.Value != paramName {
				return
			}
			switch m.Value {
			case "send":
				if len(x.Args) == 1 {
					sends = true
					allowed[recv] = true
				} else {
					bad = true
				}
			case "recv":
				if len(x.Args) == 0 {
					recvs = true
					allowed[recv] = true
				} else {
					bad = true
				}
			case "close":
				if len(x.Args) == 0 {
					allowed[recv] = true
				} else {
					bad = true
				}
			default:
				bad = true
			}
		}
	}, map[uintptr]bool{})
	if bad || len(decls) != 0 {
		return false, false, false
	}
	for _, id := range idents {
		if !allowed[id] {
			return false, false, false
		}
	}
	return sends, recvs, true
}

// canAutoSpsc 判定 `val x: Chan<T> = chan.new(cap)` 能否零成本降级为 SPSC。
// 仅在主程序（非包编译）内判定：跨包被 spawn 的函数体对通道形参的用法
// 无法在编译期确认。
func (a *Analyzer) canAutoSpsc(varName string) bool {
	if a.currentPkg != "" || varName == "" || a.currentFnStmt == nil || a.currentFnStmt.Body == nil {
		return false
	}
	fn := a.currentFnStmt
	for _, p := range fn.Params {
		if p.Name != nil && p.Name.Value == varName {
			return false // 与形参同名 → 遮蔽关系复杂，放弃
		}
	}

	var idents []*parser.Identifier
	var spawns []*parser.SpawnExpr
	decls := make(map[*parser.Identifier]bool)
	hasClosure, loopSpawn := false, false
	walkASTNodes(reflect.ValueOf(fn.Body), spscWalkCtx{}, func(v reflect.Value, ctx spscWalkCtx) {
		switch x := v.Interface().(type) {
		case *parser.Identifier:
			if x.Value == varName {
				idents = append(idents, x)
			}
		case *parser.ValStmt:
			for _, n := range x.Names {
				if n != nil && n.Value == varName {
					decls[n] = true
				}
			}
		case *parser.ForStmt:
			if x.IndexVar != nil && x.IndexVar.Value == varName {
				decls[x.IndexVar] = true
			}
			if x.IterVar != nil && x.IterVar.Value == varName {
				decls[x.IterVar] = true
			}
		case *parser.SpawnExpr:
			spawns = append(spawns, x)
			if ctx.loopDepth > 0 {
				loopSpawn = true
			}
		case *parser.ClosureExpr:
			hasClosure = true
		}
	}, map[uintptr]bool{})

	// 恰好一个声明（就是本次分析的 val 本身）；闭包与循环内 spawn 一律放弃
	if hasClosure || loopSpawn || len(decls) != 1 {
		return false
	}

	type target struct {
		fnName string
		idx    int
	}
	allowed := make(map[*parser.Identifier]bool)
	var targets []target
	for _, sp := range spawns {
		call, isCall := sp.Call.(*parser.CallExpr)
		if !isCall {
			continue
		}
		fname, isID := call.Func.(*parser.Identifier)
		if !isID {
			continue // 方法/跨包/函数值调用 → 放弃
		}
		for i, arg := range call.Args {
			if left := cloneReceiverOf(arg, varName); left != nil {
				allowed[left] = true
				targets = append(targets, target{fnName: fname.Value, idx: i})
			}
		}
	}
	if len(targets) != 2 {
		return false
	}
	// 变量的全部使用必须恰好是这两次 clone
	uses := 0
	for _, id := range idents {
		if decls[id] {
			continue
		}
		if !allowed[id] {
			return false
		}
		uses++
	}
	if uses != 2 {
		return false
	}

	senders, receivers := 0, 0
	for _, tg := range targets {
		entry := a.fnAsts[tg.fnName]
		if entry == nil || entry.stmt == nil || entry.pkg != "" {
			return false // 找不到函数体 / 来自其他包
		}
		st := entry.stmt
		if len(st.TypeParams) > 0 || st.Body == nil || tg.idx >= len(st.Params) {
			return false
		}
		pn := st.Params[tg.idx].Name
		if pn == nil {
			return false
		}
		s, r, ok := chanParamRole(st.Body, pn.Value)
		if !ok {
			return false
		}
		if s {
			senders++
		}
		if r {
			receivers++
		}
	}
	return senders <= 1 && receivers <= 1
}
