package semantic

import (
	"Nsoar/core"
	"Nsoar/parser"
	"fmt"
	"os"
	"strings"
)

// ============================================================================
// P5：函数返回来源摘要（返回 provenance）
//
// 用一份逐函数摘要统一替代 fnInherit/genericInherit 布尔与翻译层的 AST 猜测：
//
//	ReturnStatic  返回值本体不在任何词法 region（标量/字符串/静态/堆对象）
//	ReturnFresh   返回值是本函数帧内新建的 region 对象
//	ReturnParam   返回值来自第 i 个实参（含方法接收者）
//	ReturnUnknown 无法静态证明（按 Fresh 保守处理）
//
// 「是否需要 region.transfer」与「调用方如何接收返回值」都从这里派生。
// ============================================================================

// ReturnKind 函数返回值的来源类别。
type ReturnKind int

const (
	ReturnStatic ReturnKind = iota
	ReturnFresh
	ReturnParamOrigin
	ReturnUnknown
)

// returnOrigin 内部摘要值。
type returnOrigin struct {
	kind  ReturnKind
	param int
}

func staticOrigin() returnOrigin { return returnOrigin{kind: ReturnStatic, param: -1} }
func unknownOrigin() returnOrigin {
	return returnOrigin{kind: ReturnUnknown, param: -1}
}
func paramOrigin(i int) returnOrigin { return returnOrigin{kind: ReturnParamOrigin, param: i} }
func freshOrigin() returnOrigin      { return returnOrigin{kind: ReturnFresh, param: -1} }

// mergeOrigin 汇合点合并：相同保留；混合 Fresh/Unknown → Unknown；
// Param/Static → Static（两者都不在本帧，无需移交）；不同 Param → Unknown。
func mergeOrigin(a, b returnOrigin) returnOrigin {
	if a.kind == b.kind && (a.kind != ReturnParamOrigin || a.param == b.param) {
		return a
	}
	if a.kind == ReturnUnknown || b.kind == ReturnUnknown {
		return unknownOrigin()
	}
	if a.kind == ReturnFresh || b.kind == ReturnFresh {
		return unknownOrigin()
	}
	return staticOrigin()
}

func cloneOriginVars(src map[string]returnOrigin) map[string]returnOrigin {
	out := make(map[string]returnOrigin, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// returnSummaryState 单个函数体分析状态。
type returnSummaryState struct {
	vars   map[string]returnOrigin
	result returnOrigin
	saw    bool
	// strFresh/strSaw：所有 return 值是否都是「新构造字符串引用」（字面量/
	// 拼接/深拷贝/新构造），供翻译器决定存储时是否 retain。别名（形参、
	// 接收者字段、未知表达式）→ false。
	strFresh bool
	strSaw   bool
}

// newBranchState 分支分析状态（与 addResult 一样从「未见过 return」开始）。
func newBranchState(vars map[string]returnOrigin) *returnSummaryState {
	return &returnSummaryState{vars: cloneOriginVars(vars), result: staticOrigin(), strFresh: true}
}

// mergeBranch 把分支的状态合并回 st（变量表/返回值/字符串新鲜度）。
func mergeBranch(st, branch *returnSummaryState) {
	mergeVarMaps(st.vars, branch.vars)
	if branch.strSaw {
		if !st.strSaw {
			st.strFresh, st.strSaw = branch.strFresh, true
		} else {
			st.strFresh = st.strFresh && branch.strFresh
		}
	}
	if branch.saw {
		st.addResult(branch.result)
	}
}

// stringExprFresh 某个 return 值表达式是否是新构造的字符串引用。
func (a *Analyzer) stringExprFresh(st *returnSummaryState, e parser.Expr) bool {
	if e == nil {
		return false
	}
	// match/if/switch 作为返回值的表达式：按各分支 `y>` 的值判定。
	switch x := e.(type) {
	case *parser.MatchStmt:
		seen, ok := a.matchStringFresh(x)
		return seen && ok
	case *parser.IfStmt:
		seen, ok := a.ifStringFresh(x)
		return seen && ok
	case *parser.SwitchStmt:
		seen, ok := a.switchStringFresh(x)
		return seen && ok
	case *parser.YieldExpr:
		return a.stringExprFresh(st, x.Value)
	case *parser.SuspendExpr:
		return a.stringExprFresh(st, x.Value)
	case *parser.CastExpr:
		return a.stringExprFresh(st, x.Value)
	}
	o := a.summaryExpr(st, e)
	switch o.kind {
	case ReturnFresh:
		return true
	case ReturnStatic:
		switch e.(type) {
		case *parser.StringLit, *parser.IntLit, *parser.FloatLit, *parser.BoolLit,
			*parser.NilLit:
			return true
		}
		return false
	}
	return false
}

// stringExprLooksFresh 分支 `y>` 值的新鲜度（无变量状态，保守规则）：
// 字面量/拼接/返回新字符串的调用 → 是；标识符/字段/下标 → 否。
func (a *Analyzer) stringExprLooksFresh(e parser.Expr) bool {
	switch x := e.(type) {
	case *parser.StringLit, *parser.IntLit, *parser.FloatLit, *parser.BoolLit:
		return true
	case *parser.InfixExpr:
		return x.Operator == "+"
	case *parser.CallExpr:
		name := staticCallName(x)
		if name == "" {
			return false
		}
		if name == "mem.stringFrom" || name == "mem.allocString" || name == "mem.allocCString" {
			return true
		}
		return a.StringReturnFresh(name)
	case *parser.YieldExpr:
		return a.stringExprLooksFresh(x.Value)
	case *parser.SuspendExpr:
		return a.stringExprLooksFresh(x.Value)
	case *parser.CastExpr:
		return a.stringExprLooksFresh(x.Value)
	case *parser.MatchStmt:
		seen, ok := a.matchStringFresh(x)
		return seen && ok
	case *parser.IfStmt:
		seen, ok := a.ifStringFresh(x)
		return seen && ok
	case *parser.SwitchStmt:
		seen, ok := a.switchStringFresh(x)
		return seen && ok
	}
	return false
}

// blockStringFreshAll 块内所有 `y>` 值是否都是新构造字符串引用。
func (a *Analyzer) blockStringFreshAll(body *parser.BlockStmt) (seen, allFresh bool) {
	if body == nil {
		return false, false
	}
	allFresh = true
	consider := func(e parser.Expr) {
		if e == nil {
			return
		}
		seen = true
		if !a.stringExprLooksFresh(e) {
			allFresh = false
		}
	}
	var walk func([]parser.Stmt)
	walk = func(stmts []parser.Stmt) {
		for _, s := range stmts {
			switch x := s.(type) {
			case *parser.ExprStmt:
				if y, ok := x.Expr.(*parser.YieldExpr); ok {
					consider(y.Value)
				}
			case *parser.ReturnStmt:
				// match 表达式臂里的 r> 是函数返回，不参与表达式值
			case *parser.BlockStmt:
				walk(x.Stmts)
			case *parser.IfStmt:
				walk(x.Consequence.Stmts)
				if alt := x.Alternative; alt != nil {
					switch a2 := alt.(type) {
					case *parser.BlockStmt:
						walk(a2.Stmts)
					case *parser.IfStmt:
						walk([]parser.Stmt{a2})
					}
				}
			case *parser.MatchStmt:
				for _, c := range x.Cases {
					walk(c.Body.Stmts)
				}
				if x.Wildcard != nil {
					walk(x.Wildcard.Stmts)
				}
			case *parser.SwitchStmt:
				for _, c := range x.Cases {
					walk(c.Body.Stmts)
				}
				if x.Default != nil {
					walk(x.Default.Stmts)
				}
			case *parser.ForStmt:
				walk(x.Body.Stmts)
			case *parser.UnsafeStmt:
				walk(x.Body.Stmts)
			}
		}
	}
	walk(body.Stmts)
	return seen, allFresh
}

func (a *Analyzer) matchStringFresh(m *parser.MatchStmt) (seen, allFresh bool) {
	allFresh = true
	merge := func(s, f bool) {
		if !s {
			return
		}
		seen = true
		if !f {
			allFresh = false
		}
	}
	for _, c := range m.Cases {
		if c.Body == nil {
			continue
		}
		s, f := a.blockStringFreshAll(c.Body)
		merge(s, f)
	}
	if m.Wildcard != nil {
		s, f := a.blockStringFreshAll(m.Wildcard)
		merge(s, f)
	}
	return seen, allFresh
}

func (a *Analyzer) ifStringFresh(x *parser.IfStmt) (seen, allFresh bool) {
	allFresh = true
	if x.Consequence != nil {
		s, f := a.blockStringFreshAll(x.Consequence)
		if s {
			seen, allFresh = true, allFresh && f
		}
	}
	if alt := x.Alternative; alt != nil {
		switch a2 := alt.(type) {
		case *parser.BlockStmt:
			if s, f := a.blockStringFreshAll(a2); s {
				seen, allFresh = true, allFresh && f
			}
		case *parser.IfStmt:
			if s, f := a.ifStringFresh(a2); s {
				seen, allFresh = true, allFresh && f
			}
		}
	}
	return seen, allFresh
}

func (a *Analyzer) switchStringFresh(x *parser.SwitchStmt) (seen, allFresh bool) {
	allFresh = true
	for _, c := range x.Cases {
		if c.Body == nil {
			continue
		}
		if s, f := a.blockStringFreshAll(c.Body); s {
			seen, allFresh = true, allFresh && f
		}
	}
	if x.Default != nil {
		if s, f := a.blockStringFreshAll(x.Default); s {
			seen, allFresh = true, allFresh && f
		}
	}
	return seen, allFresh
}

func (st *returnSummaryState) addResult(o returnOrigin) {
	if !st.saw {
		st.result = o
		st.saw = true
		return
	}
	st.result = mergeOrigin(st.result, o)
}

func mergeVarMaps(dst, branch map[string]returnOrigin) {
	for k, v := range branch {
		if old, ok := dst[k]; ok {
			dst[k] = mergeOrigin(old, v)
		}
	}
}

// ReturnOriginOf 导出函数返回来源摘要（翻译器用于返回深度/晋升判定）。
// ok=false 表示查不到函数体（外部函数/内建）：按 Static 处理。
func (a *Analyzer) ReturnOriginOf(name string) (ReturnKind, int, bool) {
	if a == nil || name == "" {
		return ReturnStatic, -1, false
	}
	o, ok := a.returnSummaryFor(name)
	if !ok {
		return ReturnStatic, -1, false
	}
	// 与区域临时互斥：函数体内存在本地 region 变量时，返回字面量回退堆。
	if o.kind == ReturnFresh && a.fnHasRegionVarsFinal(name) {
		return ReturnStatic, -1, true
	}
	return o.kind, o.param, true
}

// StringReturnFresh 查询函数（含方法短名）返回的字符串是否是**新构造**的
// 独立引用（拼接/深拷贝/构造器）。翻译器据此决定存储时是否 retain：
// 只有「返还形参/接收者字段」的别名需要 retain。
//
// 后缀匹配必须唯一：多个类型有同名方法时保守返回 false（按别名 retain）。
func (a *Analyzer) StringReturnFresh(name string) bool {
	if a == nil || name == "" || a.retStringFresh == nil {
		return false
	}
	if os.Getenv("NSOAR_STR_FRESH") == "0" {
		return false
	}
	if v, ok := a.retStringFresh[name]; ok {
		if os.Getenv("NSOAR_STRING_FRESH_TRACE") != "" {
			fmt.Fprintf(os.Stderr, "[strfresh] %s = %v (exact)\n", name, v)
		}
		return v
	}
	// 泛型特化/跨包限定名归一：`lib.Box_string.Get` → `Box.Get`，
	// `Pair_i64_string.get_second` → `Pair.get_second`（摘要按定义名登记）。
	for _, cand := range freshNameCandidates(name) {
		if v, ok := a.retStringFresh[cand]; ok {
			if os.Getenv("NSOAR_STRING_FRESH_TRACE") != "" {
				fmt.Fprintf(os.Stderr, "[strfresh] %s = %v (via %s)\n", name, v, cand)
			}
			return v
		}
	}
	hit, n := false, 0
	var firstVal bool
	agree := true
	for k, v := range a.retStringFresh {
		if strings.HasSuffix(k, "."+name) || strings.HasSuffix(name, "."+k) {
			if os.Getenv("NSOAR_STRING_FRESH_TRACE") != "" {
				fmt.Fprintf(os.Stderr, "[strfresh]   match %s=%v for %s\n", k, v, name)
			}
			if n == 0 {
				firstVal = v
			} else if v != firstVal {
				agree = false
			}
			hit, n = v, n+1
		}
	}
	// 同一函数可能以限定名（`B.Build`）与调用点接收者名（`b.Build`）
	// 各登记一次：后缀命中多个但结论一致时仍可采用。
	if n >= 1 && agree {
		if os.Getenv("NSOAR_STRING_FRESH_TRACE") != "" {
			fmt.Fprintf(os.Stderr, "[strfresh] %s = %v (suffix n=%d)\n", name, firstVal, n)
		}
		return firstVal
	}
	_ = hit
	if os.Getenv("NSOAR_STRING_FRESH_TRACE") != "" && n > 0 {
		fmt.Fprintf(os.Stderr, "[strfresh] %s = false (suffix n=%d agree=%v)\n", name, n, agree)
	}
	return false
}

// freshNameCandidates 泛型特化/跨包名 → 定义名候选（仅用于精确查表）。
// 例：lib.Box_string.Get → Box_string.Get / Box.Get；
// Pair_i64_string.get_second → Pair_i64.get_second / Pair.get_second；
// lib.Unwrap_string → Unwrap_string / Unwrap。
func freshNameCandidates(name string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s == "" || s == name || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	stripParts := func(s string) []string {
		var parts []string
		for i := len(s) - 1; i > 0; i-- {
			if s[i] != '_' {
				continue
			}
			parts = append(parts, s[:i])
		}
		return parts
	}
	addParts := func(s string) {
		add(s)
		for _, p := range stripParts(s) {
			add(p)
		}
	}
	if i := strings.IndexByte(name, '.'); i > 0 {
		addParts(name[i+1:])
	}
	if j := strings.LastIndexByte(name, '.'); j > 0 {
		recv, meth := name[:j], name[j+1:]
		if i := strings.IndexByte(recv, '.'); i > 0 {
			recv = recv[i+1:]
		}
		addParts(recv + "." + meth)
		for _, r := range stripParts(recv) {
			add(r + "." + meth)
		}
	}
	addParts(name)
	return out
}
func (a *Analyzer) IsFuncInherited(funcName string) bool {
	if a == nil || funcName == "" {
		return false
	}
	// 编译器合成的动态分发包装 `_dyn` 与被调源码函数同源（翻译层
	// fnSourceNames 已做同样归一）：不归一会让 S8 把继承函数的返回当成
	// 独立堆令牌要求逐值归宿（stdlib/20 的 FilterInt_dyn 实测 L1 误报）。
	if strings.HasSuffix(funcName, "_dyn") {
		funcName = strings.TrimSuffix(funcName, "_dyn")
	}
	// 返回**带用户析构结构体**的函数不是区域继承：这类值是资源包装
	// （sync.*），本体必须在静态/堆里（翻译层用 struct.new 分配），
	// 所有权直接交给调用方——按区域继承处理会让调用方把它放进 arena
	// 帧，跨任务捕获后随帧回滚而悬垂（sync/05 实测「无效句柄」）。
	if def := a.fnAstForName(funcName); def != nil && def.stmt != nil && len(def.stmt.ReturnTypes) == 1 {
		if t := ResolveTypeName(def.stmt.ReturnTypes[0].Value, a.st); t != nil &&
			t.Kind == core.TypeStruct && a.structDropper(descKeyOf(t)) != "" {
			return false
		}
	}
	o, ok := a.returnSummaryFor(funcName)
	if !ok {
		return false
	}
	if o.kind == ReturnFresh && a.fnHasRegionVarsFinal(funcName) {
		return false
	}
	return o.kind == ReturnFresh || o.kind == ReturnUnknown
}

// fnHasRegionVarsFinal 带缓存的 fnHasRegionVars。
// finalize 时预填；分析期回退到实时扫描（标记尚未收集完）。
func (a *Analyzer) fnHasRegionVarsFinal(name string) bool {
	if a == nil {
		return false
	}
	if a.fnRegionVarCache != nil {
		if v, ok := a.fnRegionVarCache[name]; ok {
			return v
		}
		// 后缀匹配（pkg.Func / Type.method）与 fnHasRegionVars 的短名登记对齐。
		short := name
		if i := strings.LastIndexByte(short, '.'); i >= 0 {
			short = short[i+1:]
		}
		if v, ok := a.fnRegionVarCache[short]; ok {
			return v
		}
		return false
	}
	return a.fnHasRegionVars(name)
}

// finalizeReturnSummaries 分析结束后统一重算摘要缓存，并固化 region 变量表。
func (a *Analyzer) finalizeReturnSummaries() {
	if a == nil {
		return
	}
	a.fnRegionVarCache = make(map[string]bool)
	for _, m := range a.markers.All() {
		if m != nil && m.InLocalRegion() && m.FuncName != "" {
			a.fnRegionVarCache[m.FuncName] = true
		}
	}
	a.retSummaries = make(map[string]returnOrigin)
	a.retSummaryVisiting = make(map[string]bool)
	a.retStringFresh = make(map[string]bool)
	// 逐函数在**所属包**上下文里重算：导入包的枚举/类型短名只有在包内
	// 才解析得到；用主程序上下文重算会让 `Value.Arr(...)` 之类变体构造器
	// 退化成 Static（json.Parse 实测）。
	savedPkg, savedFile := a.currentPkg, a.currentFile
	for name, e := range a.fnAsts {
		if e != nil && e.pkg != "" {
			a.currentPkg = e.pkg
		}
		a.returnSummaryFor(name)
	}
	a.currentPkg, a.currentFile = savedPkg, savedFile
	if a.st != nil {
		for name := range a.st.genericFuncs {
			a.returnSummaryFor(name)
		}
	}
}

// returnSummaryFor 取得（必要时计算）函数返回摘要；ok=false = 无函数体。
func (a *Analyzer) returnSummaryFor(name string) (returnOrigin, bool) {
	if a == nil || name == "" {
		return staticOrigin(), false
	}
	if a.retSummaries == nil {
		a.retSummaries = make(map[string]returnOrigin)
	}
	if o, ok := a.retSummaries[name]; ok {
		return o, true
	}
	if a.retSummaryVisiting == nil {
		a.retSummaryVisiting = make(map[string]bool)
	}
	if a.retSummaryVisiting[name] {
		return unknownOrigin(), true // 递归环：保守
	}

	var stmt *parser.FnStmt
	if def := a.genericFuncForName(name); def != nil {
		stmt = def
	} else if entry := a.fnAstForName(name); entry != nil {
		stmt = entry.stmt
	}
	// 本文件私有名
	if stmt == nil && a.currentPkg != "" && a.currentFile != "" && strings.Contains(name, ".") {
		if entry := a.fnAstForName(name); entry != nil {
			stmt = entry.stmt
		}
	}
	if stmt == nil || stmt.Body == nil {
		// 方法短名有多个候选（多个类型定义了同名方法）→ 摘要未知；
		// 未知被 IsFuncInherited 当作可能继承（保守，宁多克隆不悬垂）。
		if a.fnAstAmbiguous(name) {
			o := unknownOrigin()
			a.retSummaries[name] = o
			return o, true
		}
		a.retSummaries[name] = staticOrigin()
		return staticOrigin(), false
	}

	a.retSummaryVisiting[name] = true
	defer delete(a.retSummaryVisiting, name)

	vars := make(map[string]returnOrigin, len(stmt.Params)+1)
	offset := 0
	if stmt.Receiver != nil && stmt.Receiver.Name != nil {
		vars[stmt.Receiver.Name.Value] = paramOrigin(0)
		offset = 1
	}
	for i, p := range stmt.Params {
		if p.Name != nil {
			vars[p.Name.Value] = paramOrigin(offset + i)
		}
	}
	st := &returnSummaryState{vars: vars, result: staticOrigin(), strFresh: true}
	a.summaryBlock(st, stmt.Body)
	o := staticOrigin()
	if st.saw {
		o = st.result
	}
	// 字符串/标量的「新引用」判定见 stringExprFresh / mergeBranch：只有
	// 每个 return 值都是字面量/拼接/新构造时才算新引用（调用方免 retain）。
	// 标量/字符串/指针/通道/任务/函数值/纯标签枚举不在词法 region 内：
	// 无论表达式形态如何都不需要 region.transfer。
	//
	// 多返回值（sret ABI）：符号的 ReturnType 是 Void，各分量在 MultiReturns；
	// 不能按 ReturnType 判「非 region」。此前 `regexp.Compile` 这类
	// `(数组, 数组, string)` 函数被强制降为 static → 调用方不认为它是区域
	// 继承函数，不发射调用作用域的 mark/release，callee 移交的 arena 尾段
	// 按调用次数累积（实测 2 万次 Compile 后 8MB 上限 OOM）。
	canRegion := false
	haveTypeInfo := false
	resolvedAll := true
	if sym := a.resolveFuncSym(name); sym != nil && sym.Type != nil &&
		sym.Type.Kind == core.TypeFunc {
		haveTypeInfo = true
		if len(sym.Type.MultiReturns) > 0 {
			for _, t := range sym.Type.MultiReturns {
				if t == nil {
					resolvedAll = false
					continue
				}
				if returnTypeCanBeRegion(t) {
					canRegion = true
				}
			}
		} else if sym.Type.ReturnType == nil {
			resolvedAll = false
		} else {
			canRegion = returnTypeCanBeRegion(sym.Type.ReturnType)
		}
	} else {
		// 符号表查不到（包根编译 std 时限定名/泛型实例可能没有登记）：
		// 回退按声明返回类型名解析。**任一类型解析不出就保守不降级**，
		// 避免把真正的 arena 返回类型误判成 static（会漏发射 region 分段）。
		// 此前 json.Stringify（string）在 std 单元里因查不到符号跳过类型
		// 门槛，摘要 Fresh → 被认作区域继承 → 递归调用处 clone_desc 字符串，
		// S8 每次 Stringify 留 3 个「克隆令牌」。
		haveTypeInfo = true
		if len(stmt.ReturnTypes) == 0 && stmt.ErrorType == nil {
			// void：canRegion=false，按 static 处理。
		} else {
			for _, rt := range stmt.ReturnTypes {
				var t *core.Type
				if rt != nil && rt.Value != "" {
					t = ResolveTypeName(rt.Value, a.st)
				}
				if t == nil {
					resolvedAll = false
					continue
				}
				if returnTypeCanBeRegion(t) {
					canRegion = true
				}
			}
		}
	}
	if haveTypeInfo && resolvedAll && !canRegion {
		o = staticOrigin()
	}
	a.retSummaries[name] = o
	if stmt.Name != nil && stmt.Name.Value != "" {
		// 短名别名：与 fnAstForName 的后缀匹配保持一致。
		a.retSummaries[stmt.Name.Value] = o
	}
	if a.retStringFresh != nil {
		fresh := st.strSaw && st.strFresh
		a.retStringFresh[name] = fresh
		if stmt.Name != nil && stmt.Name.Value != "" {
			a.retStringFresh[stmt.Name.Value] = fresh
		}
	}
	return o, true
}

// summaryBlock 顺序分析块；分支在变量表副本上分析后按 merge 汇合。
func (a *Analyzer) summaryBlock(st *returnSummaryState, body *parser.BlockStmt) {
	if body == nil {
		return
	}
	for _, s := range body.Stmts {
		a.summaryStmt(st, s)
	}
}

func (a *Analyzer) summaryStmt(st *returnSummaryState, s parser.Stmt) {
	switch x := s.(type) {
	case *parser.ValStmt:
		if len(x.Names) == 0 {
			return
		}
		if len(x.Values) == 1 && len(x.Names) > 1 {
			// 多值解包：来源无法逐槽确定 → Unknown（保守）。
			for _, n := range x.Names {
				if n != nil {
					st.vars[n.Value] = unknownOrigin()
				}
			}
			return
		}
		for i, n := range x.Names {
			if n == nil {
				continue
			}
			o := staticOrigin()
			if i < len(x.Values) {
				o = a.summaryExpr(st, x.Values[i])
			}
			st.vars[n.Value] = o
		}
	case *parser.ExprStmt:
		switch e := x.Expr.(type) {
		case *parser.AssignExpr:
			if id, ok := e.Left.(*parser.Identifier); ok {
				st.vars[id.Value] = a.summaryExpr(st, e.Right)
			}
		}
	case *parser.ReturnStmt:
		for _, v := range x.Values {
			if _, isTag := v.(*parser.ErrorTagExpr); isTag {
				st.addResult(staticOrigin())
				continue
			}
			ok := a.stringExprFresh(st, v)
			if !st.strSaw {
				st.strFresh, st.strSaw = ok, true
			} else {
				st.strFresh = st.strFresh && ok
			}
			st.addResult(a.summaryExpr(st, v))
		}
	case *parser.BlockStmt:
		branch := newBranchState(st.vars)
		a.summaryBlock(branch, x)
		mergeBranch(st, branch)
	case *parser.UnsafeStmt:
		branch := newBranchState(st.vars)
		a.summaryBlock(branch, x.Body)
		mergeBranch(st, branch)
	case *parser.IfStmt:
		base := cloneOriginVars(st.vars)
		thenSt := newBranchState(base)
		a.summaryBlock(thenSt, x.Consequence)
		mergeBranch(st, thenSt)
		if x.Alternative != nil {
			elseSt := newBranchState(base)
			switch alt := x.Alternative.(type) {
			case *parser.BlockStmt:
				a.summaryBlock(elseSt, alt)
			case *parser.IfStmt:
				a.summaryStmt(elseSt, alt)
			}
			mergeBranch(st, elseSt)
		}
	case *parser.ForStmt:
		if x.Init != nil {
			a.summaryStmt(st, x.Init)
		}
		base := cloneOriginVars(st.vars)
		bodySt := newBranchState(base)
		a.summaryBlock(bodySt, x.Body)
		mergeBranch(st, bodySt)
		if x.Update != nil {
			a.summaryStmt(st, x.Update)
		}
	case *parser.MatchStmt:
		base := cloneOriginVars(st.vars)
		for _, c := range x.Cases {
			cs := newBranchState(base)
			a.summaryBlock(cs, c.Body)
			mergeBranch(st, cs)
		}
		if x.Wildcard != nil {
			ws := newBranchState(base)
			a.summaryBlock(ws, x.Wildcard)
			mergeBranch(st, ws)
		}
	case *parser.SwitchStmt:
		base := cloneOriginVars(st.vars)
		for _, c := range x.Cases {
			cs := newBranchState(base)
			a.summaryBlock(cs, c.Body)
			mergeBranch(st, cs)
		}
		if x.Default != nil {
			ds := newBranchState(base)
			a.summaryBlock(ds, x.Default)
			mergeBranch(st, ds)
		}
	case *parser.SelectStmt:
		base := cloneOriginVars(st.vars)
		for _, arm := range x.Arms {
			as := newBranchState(base)
			if arm.Var != nil {
				as.vars[arm.Var.Value] = unknownOrigin()
			}
			a.summaryBlock(as, arm.Body)
			mergeBranch(st, as)
		}
		if x.Default != nil {
			ds := newBranchState(base)
			a.summaryBlock(ds, x.Default)
			mergeBranch(st, ds)
		}
	}
}

// summaryExpr 表达式来源。
func (a *Analyzer) summaryExpr(st *returnSummaryState, e parser.Expr) returnOrigin {
	if e == nil {
		return staticOrigin()
	}
	switch x := e.(type) {
	case *parser.StructLit, *parser.ArrayLit, *parser.MapLit:
		return freshOrigin()
	case *parser.Identifier:
		if o, ok := st.vars[x.Value]; ok {
			return o
		}
		return staticOrigin() // 全局/包常量/函数名
	case *parser.CallExpr:
		return a.summaryCall(st, x)
	case *parser.ErrorHandlerExpr:
		o := a.summaryExpr(st, x.Expr)
		if x.Handler != nil {
			o = mergeOrigin(o, a.summaryExpr(st, x.Handler))
		}
		return o
	case *parser.ScopeExpr:
		if x.IsTry && isContainerTypeName(x.ValueType) {
			return freshOrigin()
		}
		return a.summaryBlockValue(st, x.Body)
	case *parser.BlockExpr:
		return a.summaryBlockValue(st, x.Block)
	case *parser.IfStmt:
		// if/match/switch 作为表达式：分支 `y>` 产出结果。
		o := a.summaryBlockValue(st, x.Consequence)
		if x.Alternative != nil {
			switch alt := x.Alternative.(type) {
			case *parser.BlockStmt:
				o = mergeOrigin(o, a.summaryBlockValue(st, alt))
			case *parser.IfStmt:
				o = mergeOrigin(o, a.summaryExpr(st, alt))
			}
		}
		return o
	case *parser.MatchStmt:
		var o returnOrigin
		first := true
		for _, c := range x.Cases {
			bo := a.summaryBlockValue(st, c.Body)
			if first {
				o, first = bo, false
			} else {
				o = mergeOrigin(o, bo)
			}
		}
		if x.Wildcard != nil {
			bo := a.summaryBlockValue(st, x.Wildcard)
			if first {
				o, first = bo, false
			} else {
				o = mergeOrigin(o, bo)
			}
		}
		if first {
			return staticOrigin()
		}
		return o
	case *parser.SwitchStmt:
		var o returnOrigin
		first := true
		for _, c := range x.Cases {
			bo := a.summaryBlockValue(st, c.Body)
			if first {
				o, first = bo, false
			} else {
				o = mergeOrigin(o, bo)
			}
		}
		if x.Default != nil {
			bo := a.summaryBlockValue(st, x.Default)
			if first {
				o, first = bo, false
			} else {
				o = mergeOrigin(o, bo)
			}
		}
		if first {
			return staticOrigin()
		}
		return o
	case *parser.YieldExpr:
		return a.summaryExpr(st, x.Value)
	case *parser.CastExpr:
		return a.summaryExpr(st, x.Value)
	case *parser.PrefixExpr:
		return a.summaryExpr(st, x.Right)
	case *parser.AssignExpr:
		return a.summaryExpr(st, x.Right)
	case *parser.IndexExpr:
		return a.summaryExpr(st, x.Left)
	case *parser.SliceExpr:
		return a.summaryExpr(st, x.Left)
	case *parser.InfixExpr:
		if x.Operator == "." {
			return a.summaryExpr(st, x.Left) // 字段/方法接收者视图
		}
		// 字符串拼接产生新引用（与翻译层 isStringFreshExpr 的 `+` 同口径）；
		// 其余算术/比较是标量值。
		if x.Operator == "+" {
			return freshOrigin()
		}
		return staticOrigin()
	case *parser.ClosureExpr:
		return staticOrigin() // 闭包对象堆分配
	case *parser.IntLit, *parser.FloatLit, *parser.StringLit, *parser.BoolLit,
		*parser.NilLit, *parser.ErrorTagExpr, *parser.SpawnExpr:
		return staticOrigin()
	}
	return unknownOrigin()
}

// summaryCall 调用表达式：被调方摘要为 Param(i) 时沿第 i 个实参回溯。
func (a *Analyzer) summaryCall(st *returnSummaryState, call *parser.CallExpr) returnOrigin {
	if call == nil {
		return staticOrigin()
	}
	// 枚举变体构造器（`Value.Arr(items)`）：带载荷变体在 NIR 里是
	// struct.new 出来的新对象，归调用方独占 → Fresh。漏判会让
	// json.Parse 这类「把变体构造值返回」的函数摘要变 Static → 调用方
	// 不认它是区域继承函数，不发射 region 分段，callee 移交的 arena
	// 尾段按调用次数累积（实测 json 循环 10 万次 +58MB）。
	if _, _, ok := a.enumVariantCtorOf(call); ok {
		return freshOrigin()
	}
	name := staticCallName(call)
	if name == "" {
		return unknownOrigin() // 函数值/闭包调用：目标不可静态确定
	}
	// 编译器内建内存原语里的字符串构造：返回全新字符串（rc=1，所有权归
	// 调用方）。与翻译层 isStringFreshExpr 的 mem 白名单同口径。
	if (name == "mem.stringFrom" || name == "mem.allocString" || name == "mem.allocCString") &&
		os.Getenv("NSOAR_STR_FRESH") != "0" {
		return freshOrigin()
	}
	o, ok := a.returnSummaryFor(name)
	if !ok {
		return staticOrigin() // 外部/内建：不持有词法 region
	}
	// 被调方函数体内存在**本地 region 变量**时其返回字面量回退堆（见 §2.4）：
	// `IsFuncInherited` / `ReturnOriginOf` 都把这种函数降为 Static。沿调用链
	// 传播摘要时必须在**任何** Fresh 快捷通道之前应用同一规则，否则包装函数
	// （`fn ResolveStyle<M>(...) : Style { r> ResolveStyle0(...) }`）继续拿到
	// Fresh → 被判为区域继承 → 调用方按 OwnInCalleeRegion 不释放，而被调方
	// 实际返回的是堆克隆 → 每帧每节点泄漏一份本体（soar 的 ResolveStyle
	// 实测每帧 +248B/节点）。
	if o.kind == ReturnFresh && a.fnHasRegionVarsFinal(name) {
		return staticOrigin()
	}
	// 字符串返回摘要：新构造（拼接/Join/深拷贝）→ Fresh 继续向上传播，
	// 让「方法 → Build → Join」这条链在调用方也判定为免 retain。
	if a.retStringFresh != nil && a.retStringFresh[name] && os.Getenv("NSOAR_STR_FRESH") != "0" {
		return freshOrigin()
	}
	if o.kind != ReturnParamOrigin {
		return o
	}
	args := callEffectiveArgs(call)
	if o.param < 0 || o.param >= len(args) {
		return unknownOrigin()
	}
	return a.summaryExpr(st, args[o.param])
}

// callEffectiveArgs 方法调用的有效实参（接收者作为第 0 个）。
// 静态方法 `Type.method(...)` 没有接收者实参。
func callEffectiveArgs(call *parser.CallExpr) []parser.Expr {
	if call == nil {
		return nil
	}
	if inf, ok := call.Func.(*parser.InfixExpr); ok && inf.Operator == "." {
		if id, ok := inf.Left.(*parser.Identifier); ok && isTypeLikeName(id.Value) {
			return call.Args
		}
		out := make([]parser.Expr, 0, len(call.Args)+1)
		out = append(out, inf.Left)
		return append(out, call.Args...)
	}
	return call.Args
}

// returnTypeCanBeRegion 返回类型是否可能承载词法 region 内的本体。
// 标量/字符串/指针/通道/任务/函数值/纯标签枚举都在 region 之外。
func returnTypeCanBeRegion(t *core.Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case core.TypeArray, core.TypeMap, core.TypeStruct:
		return true
	case core.TypeEnum:
		for _, v := range t.Variants {
			if len(v.Fields) > 0 {
				return true
			}
		}
		return false
	}
	return false
}

// isTypeLikeName 粗判标识符是否像类型名（首字母大写或含泛型括号）。
// 仅用于决定方法调用是否把接收者算作实参：误判只会让摘要 Unknown，
// 不会产生错误证明。
func isTypeLikeName(name string) bool {
	if name == "" {
		return false
	}
	if strings.Contains(name, "<") {
		return true
	}
	c := name[0]
	return c >= 'A' && c <= 'Z'
}

// summaryBlockValue 块表达式/blocks 的值来源（y> 产出）。
func (a *Analyzer) summaryBlockValue(st *returnSummaryState, body *parser.BlockStmt) returnOrigin {
	if body == nil {
		return staticOrigin()
	}
	local := &returnSummaryState{vars: cloneOriginVars(st.vars), result: staticOrigin()}
	a.collectYieldOrigins(local, body)
	if local.saw {
		return local.result
	}
	return staticOrigin()
}

// collectYieldOrigins 扫描块内的 y> 值（含嵌套控制流）。
func (a *Analyzer) collectYieldOrigins(st *returnSummaryState, body *parser.BlockStmt) {
	if body == nil {
		return
	}
	for _, s := range body.Stmts {
		switch x := s.(type) {
		case *parser.ExprStmt:
			switch e := x.Expr.(type) {
			case *parser.YieldExpr:
				st.addResult(a.summaryExpr(st, e.Value))
			case *parser.AssignExpr:
				if id, ok := e.Left.(*parser.Identifier); ok {
					st.vars[id.Value] = a.summaryExpr(st, e.Right)
				}
			}
		case *parser.ValStmt:
			for i, n := range x.Names {
				if n == nil {
					continue
				}
				o := staticOrigin()
				if i < len(x.Values) {
					o = a.summaryExpr(st, x.Values[i])
				}
				st.vars[n.Value] = o
			}
		case *parser.BlockStmt:
			a.collectYieldOrigins(st, x)
		case *parser.UnsafeStmt:
			a.collectYieldOrigins(st, x.Body)
		case *parser.IfStmt:
			a.collectYieldOrigins(st, x.Consequence)
			switch alt := x.Alternative.(type) {
			case *parser.BlockStmt:
				a.collectYieldOrigins(st, alt)
			case *parser.IfStmt:
				a.collectYieldOrigins(st, alt.Consequence)
				if b, ok := alt.Alternative.(*parser.BlockStmt); ok {
					a.collectYieldOrigins(st, b)
				}
			}
		case *parser.ForStmt:
			a.collectYieldOrigins(st, x.Body)
		case *parser.MatchStmt:
			for _, c := range x.Cases {
				a.collectYieldOrigins(st, c.Body)
			}
			a.collectYieldOrigins(st, x.Wildcard)
		case *parser.SwitchStmt:
			for _, c := range x.Cases {
				a.collectYieldOrigins(st, c.Body)
			}
			a.collectYieldOrigins(st, x.Default)
		case *parser.SelectStmt:
			for _, arm := range x.Arms {
				a.collectYieldOrigins(st, arm.Body)
			}
			a.collectYieldOrigins(st, x.Default)
		}
	}
}
