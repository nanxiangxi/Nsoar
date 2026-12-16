package niropt

import (
	"Nsoar/nir"
	"os"
	"strings"
)

// mergeAppendLoopsDisabled 回滚/消融开关（NSOAR_NO_APPEND_LOOP=1）。
var mergeAppendLoopsDisabled = os.Getenv("NSOAR_NO_APPEND_LOOP") == "1"

// ============================================================================
// 批量追加合并：把
//
//	i := 0
//	for i < X { arr.push(E(i)); i = i + 1 }
//
// 换成：
//
//	base = nsoar_array_append_prepare_h(handle, elemSize, X)   // 循环前
//	for i < X { arr.append base[i], E(i); i = i + 1 }          // 循环体
//	nsoar_array_append_commit_h(handle, X)                     // 循环后
//
// 设计见 docs/开发流程/内存管理/设计-批量追加.md。
//
// 动机（实测，sha256 1MB 构造）：逐次 push 的循环体每次都要
// handle → tag → arena 表 → chunk → 数据指针 → len/cap → 判容量，约
// 15–18 条指令且是依赖链；LLVM 因潜在别名无法外提。合并后循环体只剩
// 「算下标 + 写元素」，句柄解析与容量判断各只做一次，LLVM 还能向量化。
//
// 循环体**可以是带条件分支的结构**（如 `if i+1<n { push(i+1) } else
// { push(-1) }`）：准入不要求直线形，而要求「从 then 到 header 的每条
// 路径恰好执行一次 push、一次索引自增，且自增在 push 之后」。
//
// 与填充合并（fillloop.go）的分工：
//   - 填充合并处理**常量值**，直接换成一次运行时调用，循环体变死代码；
//   - 本 pass 处理**值随归纳变量变化**的循环，保留循环，只改写法。
//
// 保守方向：证不出就保持原循环。任何调用、数组读、提前退出、路径
// 计数不为 1 的循环都拒绝。
// ============================================================================

func (o *optimizer) mergeAppendLoops() {
	if mergeAppendLoopsDisabled {
		return
	}
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.mergeAppendLoopsInFunction(fn)
	}
}

// appendLoopCandidate 一个已判定可合并的批量追加循环。
type appendLoopCandidate struct {
	header     *nir.BasicBlock
	exit       *nir.BasicBlock
	pre        *nir.BasicBlock
	arrName    string
	idxName    string
	pushes     []*nir.ArrPushInst
	pushWrites []*nir.WriteInst
	elemType   string
	limitVar   string // 非空：上界是稳定变量
	limitOff   int64  // sle → 0；slt → -1
	limitVal   int64  // 常量上界（limitVar 为空时有效）
	hasConst   bool
}

func (o *optimizer) mergeAppendLoopsInFunction(fn *nir.Function) {
	// 与填充合并同一套分析表：VR → 变量名 / VR → 定义指令 / 稳定变量。
	savedNames, savedDefs, savedStable := o.valRefNames, o.vrDefs, o.stableVars
	defer func() {
		o.valRefNames, o.vrDefs, o.stableVars = savedNames, savedDefs, savedStable
	}()
	o.valRefNames = make(map[int]string)
	o.vrDefs = make(map[int]nir.Instruction)
	declared := make(map[string]bool)
	written := make(map[string]bool)
	addrTaken := make(map[string]bool)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				o.valRefNames[vr.Result.ID] = vr.Name
			}
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok {
					if _, isVR := inst.(*nir.ValRefInst); !isVR {
						o.vrDefs[vr.ID] = inst
					}
				}
			}
			switch x := inst.(type) {
			case *nir.ValDeclInst:
				declared[x.Name] = true
			case *nir.WriteInst:
				written[x.Name] = true
			case *nir.ValAddrInst:
				addrTaken[x.Name] = true
			}
		}
	}
	o.stableVars = make(map[string]bool)
	for name := range declared {
		if !written[name] && !addrTaken[name] {
			o.stableVars[name] = true
		}
	}

	for _, header := range fn.Blocks {
		c := o.appendCandidate(fn, header)
		if c == nil {
			continue
		}
		o.applyAppendCandidate(fn, c)
	}
}

// appendCandidate 判定 header 是否是「定长、值可算的 push 循环」。
func (o *optimizer) appendCandidate(fn *nir.Function, header *nir.BasicBlock) *appendLoopCandidate {
	cond, ok := header.Terminator.(*nir.CondBranchInst)
	if !ok {
		return nil
	}
	cmpr, ok := valRefOf(cond.Cond, header)
	if !ok {
		return nil
	}
	idxName, arrBound, _, limit, hasLimit, okBound, boundOff := o.matchIndexBound(fn, cmpr)
	limitVar := ""
	limitOff := int64(0)
	hasConst := false
	if okBound && hasLimit && boundOff == 0 {
		// `for i + C < N` 的迭代次数是 N-C：不是定长追加的常见形态，
		// 保守不推断（见 loopFact.boundOff）。
		hasConst = true
	} else {
		idxName, limitVar, limitOff, okBound = o.symbolicBound(cmpr)
		if !okBound {
			return nil
		}
	}
	// `i < arr.len()` 是「边 push 边读自身长度」，实际是无限循环语义的
	// 危险形态，不属于定长追加；arrBound 非空一律拒绝。
	if idxName == "" || arrBound != "" || !loopBackTo(fn, cond.ThenBlock, header) {
		return nil
	}
	body := collectLoopBody(fn, cond.ThenBlock, header)
	pre := findPreheader(fn, header, body)
	if pre == nil {
		return nil
	}
	// 每条路径恰好一次 push、一次索引自增，没有环/提前退出。
	inBody := make(map[*nir.BasicBlock]bool, len(body))
	for _, b := range body {
		inBody[b] = true
	}
	if !bodyPathOK(cond.ThenBlock, header, idxName, inBody) {
		return nil
	}
	if !o.indexStartsAtZero(fn, idxName) {
		return nil
	}
	if writesIndexOtherThanInc(body, idxName, o.valRefNames) {
		return nil
	}
	// 出口块只能由 header 进入（否则 commit 会在非循环路径上执行）。
	if predCount(fn, cond.ElseBlock) != 1 {
		return nil
	}

	var pushes []*nir.ArrPushInst
	var pushWrites []*nir.WriteInst
	arrName, elemType := "", ""
	valRefCount := make(map[string]int)
	var incBlocks []*nir.BasicBlock
	pushBlocks := make(map[*nir.BasicBlock]bool)
	for _, b := range body {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ValRefInst:
				if x.Result != nil {
					valRefCount[o.valRefNames[x.Result.ID]]++
				}
			case *nir.ArrPushInst:
				if x.Result == nil {
					return nil
				}
				// 只处理一字宽整数元素：窄整数零扩展写入与 push 的
				// 「清零槽 + 窄写」字节一致；指针/浮点元素首版不碰。
				if nir.ElemBytes(x.ElemType) > 8 || nir.ElemBytes(x.ElemType) < 1 || !isAppendIntElem(x.ElemType) {
					return nil
				}
				name := o.valueName(x.Arr)
				if name == "" {
					return nil
				}
				if arrName == "" {
					arrName, elemType = name, x.ElemType
				} else if name != arrName || x.ElemType != elemType {
					return nil
				}
				if pushBlocks[b] {
					return nil // 同一块里两次 push：下标语义不明
				}
				pushBlocks[b] = true
				pushes = append(pushes, x)
			case *nir.WriteInst:
				if x.Name == idxName {
					incBlocks = append(incBlocks, b)
				}
			default:
				// 循环体只允许「纯值计算」：算术/比较/位运算/类型转换/
				// 局部声明。调用、内存读写、其它数组操作、析构、
				// 作用域指令一律拒绝（保守方向）。
				if !isPureValueInst(inst) {
					return nil
				}
			}
		}
	}
	if len(pushes) == 0 {
		return nil
	}
	// 每个 push 的结果必须只被同块里的 `write arrName, 结果` 使用；
	// 且这是唯一允许的数组变量写入。
	pushByVR := make(map[int]*nir.ArrPushInst, len(pushes))
	for _, p := range pushes {
		pushByVR[p.Result.ID] = p
	}
	seenWrite := make(map[*nir.ArrPushInst]bool, len(pushes))
	for _, b := range body {
		for _, inst := range b.Instrs {
			w, ok := inst.(*nir.WriteInst)
			if !ok || w.Name != arrName {
				continue
			}
			vr, isVR := w.Val.(*nir.VirtualRegister)
			if !isVR {
				return nil
			}
			p, found := pushByVR[vr.ID]
			if !found || seenWrite[p] || !blockHasInstr(b, p) {
				return nil
			}
			seenWrite[p] = true
			pushWrites = append(pushWrites, w)
		}
	}
	if len(pushWrites) != len(pushes) {
		return nil
	}
	for _, p := range pushes {
		if !seenWrite[p] {
			return nil
		}
		if !pushResultOnlyUsedByWrite(fn, p.Result, writeBackFor(p, pushWrites, pushByVR)) {
			return nil
		}
	}
	// 数组句柄在循环体内只被 push 读（表达式里出现数组即拒绝）。
	if valRefCount[arrName] != len(pushes) {
		return nil
	}
	// 数组必须由本函数内的 arr.new 创建（与填充合并同一保守范围）。
	if !o.arrayFromArrNew(fn, arrName) {
		return nil
	}
	if nameAddrTaken(fn, arrName) || nameAddrTaken(fn, idxName) {
		return nil
	}
	// 索引自增块必须唯一，且后支配每个 push 块 —— 保证每条路径上
	// 「先写元素、后 +1」，写出下标恰为 0,1,2,…。
	if len(incBlocks) != 1 {
		return nil
	}
	if !incrementsAfterPushes(body, incBlocks[0], idxName, pushes) {
		return nil
	}
	// 数组与索引的声明必须**支配**循环（declares 在循环外）。
	// 反例：`for i<n { val mut a := []i64{}; a.push(i); i=i+1 }`——数组每轮
	// 重建，push 的目标与长度语义完全不同；若误变换，preheader 的
	// val_ref 会读到未初始化的槽。
	if b, _ := declBlock(fn, arrName); b == nil || !blockDominates(fn, b, pre) {
		return nil
	}
	if b, _ := declBlock(fn, idxName); b == nil || !blockDominates(fn, b, pre) {
		return nil
	}
	if hasConst {
		if limit <= 0 {
			return nil
		}
	} else if o.valueName(cmpr.RHS) != limitVar {
		return nil
	}

	return &appendLoopCandidate{
		header: header, exit: cond.ElseBlock, pre: pre,
		arrName: arrName, idxName: idxName,
		pushes: pushes, pushWrites: pushWrites, elemType: elemType,
		limitVar: limitVar, limitOff: limitOff, limitVal: limit, hasConst: hasConst,
	}
}

// writeBackFor 返回某个 push 对应的回写指令。
func writeBackFor(p *nir.ArrPushInst, writes []*nir.WriteInst, byVR map[int]*nir.ArrPushInst) *nir.WriteInst {
	for _, w := range writes {
		if vr, ok := w.Val.(*nir.VirtualRegister); ok {
			if q, found := byVR[vr.ID]; found && q == p {
				return w
			}
		}
	}
	return nil
}

// blockHasInstr 判断指令是否在该块里。
func blockHasInstr(b *nir.BasicBlock, target nir.Instruction) bool {
	for _, inst := range b.Instrs {
		if inst == target {
			return true
		}
	}
	return false
}

// isAppendIntElem 只接受整数标量元素（i8/i16/i32/i64，槽宽 8）。
// 浮点需要按位搬运，指针/容器元素涉及 ARC 与逃逸，首版都不纳入。
func isAppendIntElem(t string) bool {
	if t == "" {
		return true // 未标注即默认 i64
	}
	if !isFillScalarElem(t) {
		return false
	}
	ll := nir.MapTypeToLLVM(t)
	if !strings.HasPrefix(ll, "i") || strings.HasPrefix(ll, "i128") {
		return false
	}
	// 指针/字符串经 MapTypeToLLVM 会落成 i8*，前缀也是 "i"；
	// 上面的 isFillScalarElem 已排除它们，这里再按后缀兜住指针形态。
	return !strings.HasSuffix(ll, "*")
}

// isPureValueInst 循环体允许出现、且不影响数组语义的纯计算指令。
func isPureValueInst(inst nir.Instruction) bool {
	switch inst.(type) {
	case *nir.ValRefInst, *nir.ValDeclInst,
		*nir.AddInst, *nir.SubInst, *nir.MulInst, *nir.DivInst, *nir.ModInst,
		*nir.AndInst, *nir.OrInst, *nir.NotInst,
		*nir.BitAndInst, *nir.BitOrInst, *nir.BitXorInst, *nir.BitNotInst,
		*nir.ShlInst, *nir.ShrInst,
		*nir.ICmpInst, *nir.FCmpInst,
		*nir.TruncInst, *nir.SExtInst, *nir.ZExtInst,
		*nir.SitToFpInst, *nir.FPToSiInst, *nir.FPExtInst, *nir.FPTruncInst,
		*nir.BitcastInst:
		return true
	}
	return false
}

// bodyPathOK 校验循环体控制流：从 start 到 header 的**每条路径**恰好执行
// 一次 push、一次索引自增，且路径上没有环、没有提前退出。
//
// 路径只允许经过 inBody 里的块或终止于 header：任何跳出循环体的边
// （break / return / 外层循环）都直接判失败，避免把循环外的 push 也算进来。
func bodyPathOK(start, header *nir.BasicBlock, idxName string, inBody map[*nir.BasicBlock]bool) bool {
	type memoKey struct {
		b    *nir.BasicBlock
		p, i int
	}
	memo := map[memoKey]bool{}
	onPath := map[*nir.BasicBlock]bool{}
	var walk func(b *nir.BasicBlock, p, i int) bool
	walk = func(b *nir.BasicBlock, p, i int) bool {
		if p > 1 || i > 1 {
			return false
		}
		if b == header {
			return p == 1 && i == 1
		}
		if b == nil || onPath[b] {
			return false
		}
		k := memoKey{b, p, i}
		if v, ok := memo[k]; ok {
			return v
		}
		onPath[b] = true
		bp, bi := 0, 0
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ArrPushInst:
				bp++
			case *nir.WriteInst:
				if x.Name == idxName {
					bi++
				}
			}
		}
		ok := true
		succ := successors(b)
		if len(succ) == 0 {
			ok = false // 提前退出（return / 无后继终止符）
		}
		for _, s := range succ {
			if s != header && !inBody[s] {
				ok = false // 跳出循环体（break / return / 外层循环边）
				break
			}
			if !walk(s, p+bp, i+bi) {
				ok = false
				break
			}
		}
		onPath[b] = false
		memo[k] = ok
		return ok
	}
	return walk(start, 0, 0)
}

// incrementsAfterPushes 判断「索引自增块」是否后支配每个 push 块。
// 同块时要求 push 指令在该块的自增写之前。
func incrementsAfterPushes(body []*nir.BasicBlock, incBlock *nir.BasicBlock, idxName string, pushes []*nir.ArrPushInst) bool {
	pd := postDominatorSets(body, incBlock)
	for _, p := range pushes {
		block, pos := findInstructionInBody(body, p)
		if block == nil {
			return false
		}
		if block == incBlock {
			// 同块：push 必须在自增写之前
			ok := false
			for i, inst := range incBlock.Instrs {
				if w, isWrite := inst.(*nir.WriteInst); isWrite && w.Name == idxName && i > pos {
					ok = true
					break
				}
			}
			if !ok {
				return false
			}
			continue
		}
		if !pd[block] {
			return false
		}
	}
	return true
}

// findInstructionInBody 在循环体块里查找指令。
func findInstructionInBody(body []*nir.BasicBlock, target nir.Instruction) (*nir.BasicBlock, int) {
	for _, b := range body {
		for i, inst := range b.Instrs {
			if inst == target {
				return b, i
			}
		}
	}
	return nil, -1
}

// postDominatorSets 计算循环体内各块到「离开循环体」的后支配集合。
//
// 返回 block → 是否必经 query：为真表示从该块到循环体的任意出口
// （header 或提前退出）的每条路径都经过 query。
func postDominatorSets(body []*nir.BasicBlock, query *nir.BasicBlock) map[*nir.BasicBlock]bool {
	// pd[b] = 从 b 出发到循环出口（header）必须经过的块集合
	inBody := make(map[*nir.BasicBlock]bool, len(body))
	for _, b := range body {
		inBody[b] = true
	}
	// 以「离开循环体」为终止：后继不在 body 里即视为出口。
	sets := make(map[*nir.BasicBlock]map[*nir.BasicBlock]bool, len(body))
	for _, b := range body {
		m := make(map[*nir.BasicBlock]bool, len(body))
		for _, x := range body {
			m[x] = true
		}
		sets[b] = m
	}
	for changed := true; changed; {
		changed = false
		for _, b := range body {
			var inter map[*nir.BasicBlock]bool
			for _, s := range successors(b) {
				if !inBody[s] {
					continue // 出口边：不贡献约束
				}
				ps := sets[s]
				if inter == nil {
					inter = make(map[*nir.BasicBlock]bool, len(ps))
					for x := range ps {
						inter[x] = true
					}
					continue
				}
				for x := range inter {
					if !ps[x] {
						delete(inter, x)
					}
				}
			}
			if inter == nil {
				// 所有后继都在体外：该块必然直接离开循环，没有必经的体块。
				inter = map[*nir.BasicBlock]bool{}
			}
			inter[b] = true
			if !sameBlockSet(inter, sets[b]) {
				sets[b] = inter
				changed = true
			}
		}
	}
	out := make(map[*nir.BasicBlock]bool, len(sets))
	for _, b := range body {
		out[b] = sets[b][query]
	}
	return out
}

func sameBlockSet(a, b map[*nir.BasicBlock]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for x := range a {
		if !b[x] {
			return false
		}
	}
	return true
}

// predCount 统计块的前驱数。
func predCount(fn *nir.Function, target *nir.BasicBlock) int {
	n := 0
	for _, b := range fn.Blocks {
		for _, s := range successors(b) {
			if s == target {
				n++
			}
		}
	}
	return n
}

// declBlock 返回变量 ValDeclInst 所在的块与该指令。
func declBlock(fn *nir.Function, name string) (*nir.BasicBlock, *nir.ValDeclInst) {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name == name {
				return b, vd
			}
		}
	}
	return nil, nil
}

// blockDominates 判断 a 是否支配 b（a 在入口到 b 的每条路径上）。
// 不可达块一律返回 false（保守方向）。
func blockDominates(fn *nir.Function, a, b *nir.BasicBlock) bool {
	if len(fn.Blocks) == 0 {
		return false
	}
	entry := fn.Blocks[0]
	// 可达性
	reach := map[*nir.BasicBlock]bool{}
	stack := []*nir.BasicBlock{entry}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if x == nil || reach[x] {
			continue
		}
		reach[x] = true
		stack = append(stack, successors(x)...)
	}
	if !reach[a] || !reach[b] {
		return false
	}
	if a == b {
		return true
	}
	preds := make(map[*nir.BasicBlock][]*nir.BasicBlock)
	all := map[*nir.BasicBlock]bool{}
	for _, blk := range fn.Blocks {
		if !reach[blk] {
			continue
		}
		all[blk] = true
		for _, s := range successors(blk) {
			preds[s] = append(preds[s], blk)
		}
	}
	dom := make(map[*nir.BasicBlock]map[*nir.BasicBlock]bool)
	for blk := range all {
		if blk == entry {
			dom[blk] = map[*nir.BasicBlock]bool{blk: true}
			continue
		}
		m := make(map[*nir.BasicBlock]bool, len(all))
		for x := range all {
			m[x] = true
		}
		dom[blk] = m
	}
	for changed := true; changed; {
		changed = false
		for blk := range all {
			if blk == entry {
				continue
			}
			var inter map[*nir.BasicBlock]bool
			for _, p := range preds[blk] {
				if inter == nil {
					inter = make(map[*nir.BasicBlock]bool, len(dom[p]))
					for x := range dom[p] {
						inter[x] = true
					}
					continue
				}
				for x := range inter {
					if !dom[p][x] {
						delete(inter, x)
					}
				}
			}
			if inter == nil {
				continue // 不可达（前面已排除，防御）
			}
			inter[blk] = true
			if len(inter) != len(dom[blk]) {
				dom[blk] = inter
				changed = true
				continue
			}
			for x := range inter {
				if !dom[blk][x] {
					dom[blk] = inter
					changed = true
					break
				}
			}
		}
	}
	return dom[b][a]
}

// pushResultOnlyUsedByWrite push 的结果是否只被它自己的回写指令使用。
func pushResultOnlyUsedByWrite(fn *nir.Function, res *nir.VirtualRegister, w *nir.WriteInst) bool {
	if w == nil {
		return false
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if inst == nir.Instruction(w) {
				continue
			}
			for _, u := range inst.Uses() {
				if vr, ok := u.(*nir.VirtualRegister); ok && vr.ID == res.ID {
					return false
				}
			}
		}
		if b.Terminator != nil {
			for _, u := range b.Terminator.Uses() {
				if vr, ok := u.(*nir.VirtualRegister); ok && vr.ID == res.ID {
					return false
				}
			}
		}
	}
	return true
}

// applyAppendCandidate 执行批量追加变换（保留循环与块结构，只替换写元素）。
func (o *optimizer) applyAppendCandidate(fn *nir.Function, c *appendLoopCandidate) {
	// ① 循环前：句柄 + 追加个数 + 容量准备
	handle := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	insertBeforeTerminator(c.pre, &nir.ValRefInst{Result: handle, Name: c.arrName, Typ: "i64"})

	var count nir.Value
	if c.hasConst {
		count = &nir.ConstInt{Val: c.limitVal}
	} else {
		lim := &nir.VirtualRegister{ID: o.vrNext}
		o.vrNext++
		insertBeforeTerminator(c.pre, &nir.ValRefInst{Result: lim, Name: c.limitVar, Typ: "i64"})
		if c.limitOff == 0 { // `i <= X` → X+1 次
			add := &nir.VirtualRegister{ID: o.vrNext}
			o.vrNext++
			insertBeforeTerminator(c.pre, &nir.AddInst{
				Result: add, LHS: lim, RHS: &nir.ConstInt{Val: 1}, Typ: "i64",
			})
			count = add
		} else { // `i < X` → X 次
			count = lim
		}
	}

	base := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	insertBeforeTerminator(c.pre, &nir.CallInst{
		Result: base,
		Func:   "nsoar_array_append_prepare_h",
		Args: []nir.Value{
			handle,
			&nir.ConstInt{Val: o.module.ElemStorageSize(c.elemType)},
			count,
		},
		RetType: "i8*",
	})

	// ② 循环体：每个 push 换成「按下标写元素」。下标在写入点重新读一次，
	//    保证用的是本次迭代的归纳变量值（自增在 push 之后）。
	removeSet := make(map[nir.Instruction]bool, len(c.pushWrites))
	for _, w := range c.pushWrites {
		removeSet[w] = true
	}
	for _, push := range c.pushes {
		block, _ := findInstruction(fn, push)
		if block == nil {
			return
		}
		idxRef := &nir.VirtualRegister{ID: o.vrNext}
		o.vrNext++
		out := make([]nir.Instruction, 0, len(block.Instrs)+1)
		for _, inst := range block.Instrs {
			if inst == nir.Instruction(push) {
				out = append(out,
					&nir.ValRefInst{Result: idxRef, Name: c.idxName, Typ: "i64"},
					&nir.ArrAppendInst{Base: base, Index: idxRef, Val: push.Val, ElemType: c.elemType, MoveInline: push.MoveInline})
				continue
			}
			if removeSet[inst] {
				continue // 句柄不变，回写可删
			}
			out = append(out, inst)
		}
		block.Instrs = out
	}

	// ③ 循环出口：一次发布长度。出口块只由 header 进入（准入已验），
	//    放在块首，保证后续任何对 len 的读取都看到最终值。
	exitHandle := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	commit := &nir.CallInst{
		Func:    "nsoar_array_append_commit_h",
		Args:    []nir.Value{exitHandle, count},
		RetType: "void",
	}
	c.exit.Instrs = append([]nir.Instruction{
		&nir.ValRefInst{Result: exitHandle, Name: c.arrName, Typ: "i64"},
		commit,
	}, c.exit.Instrs...)

	// ④ 长度事实交给 BCE：合并前 `collectFillFacts` 能从 push 循环直接推出
	//    `len == count`；合并后循环里没有 push 了，必须在这里登记，否则
	//    sha256 的 `w`（64 次填充）长度不再已知，热循环的边界检查全部回来
	//    （实测每轮哈希慢 13%）。
	//
	//    事实方向：循环后 len = 旧长度 + count >= count。若数组在循环前
	//    非空，登记 count 是**低估**——BCE 只用它证明 `idx < len`，
	//    低估只会让证明更保守，不会误删检查。
	if o.bulkFillByFunc[fn.Name] == nil {
		o.bulkFillByFunc[fn.Name] = make(map[string]fillFact)
	}
	if _, exists := o.bulkFillByFunc[fn.Name][c.arrName]; !exists {
		fact := fillFact{after: indexOfBlock(fn, c.exit)}
		if c.hasConst {
			fact.length = c.limitVal
		} else {
			fact.lenVar = c.limitVar
			fact.lenOff = c.limitOff + 1
		}
		o.bulkFillByFunc[fn.Name][c.arrName] = fact
	}
}

// findInstruction 返回指令所在的块与块内位置。
func findInstruction(fn *nir.Function, target nir.Instruction) (*nir.BasicBlock, int) {
	for _, b := range fn.Blocks {
		for i, inst := range b.Instrs {
			if inst == target {
				return b, i
			}
		}
	}
	return nil, -1
}
