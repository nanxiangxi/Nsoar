package niropt

// ============================================================================
// C：共享全局可变状态的隐藏同步（设计见
// docs/开发流程/设计-全局状态与语言能力收尾.md §2）
//
// 输入：优化后的 NIR1（翻译器已产出 GlobalLoad/Store、容器指令、调用）。
// 输出：在「被任务可达代码访问」的可变全局的访问事务前后插入
//       nsoar_global_state_lock / nsoar_global_state_unlock。
//
// 关键约束：
//   - 不改变用户语法，不要求 Shared/Atomic/显式锁；
//   - 只有真正任务可达的全局才加锁；无并发时零成本；
//   - 事务内不允许挂起点（挂起调用把事务切开；直接对共享全局挂起则报错）；
//   - 同一函数内用数据流污染（taint）识别「由共享全局派生的值」，
//     对容器/结构体/内存指令按操作数角色决定是否属于全局事务。
// ============================================================================

import (
	"fmt"
	"strings"

	"Nsoar/nir"
)

// GlobalSyncOptions 控制 C 阶段的推断。
type GlobalSyncOptions struct {
	// Conservative 用于非 main 的用户库包：包可能被其他模块的 spawn 调用，
	// 因此把导出函数与地址被取用的函数也视为任务可达。
	Conservative bool
}

type gsScan struct {
	direct   map[string]bool
	calls    []string
	indirect bool
}

type gsPass struct {
	m          *nir.Module
	mutable    map[string]bool
	funcs      map[string]*nir.Function
	scans      map[string]*gsScan
	reach      map[string]bool
	shared     map[string]bool
	maySuspend map[string]bool
	addrTaken  map[string]bool
	inserted   int
}

// ApplyGlobalSync 推断共享全局并插入隐藏锁。返回插入的锁对数。
func ApplyGlobalSync(m *nir.Module, opts GlobalSyncOptions) (int, error) {
	if m == nil || len(m.Functions) == 0 {
		return 0, nil
	}
	p := &gsPass{
		m:          m,
		mutable:    make(map[string]bool),
		funcs:      make(map[string]*nir.Function),
		scans:      make(map[string]*gsScan),
		reach:      make(map[string]bool),
		shared:     make(map[string]bool),
		maySuspend: make(map[string]bool),
		addrTaken:  make(map[string]bool),
	}
	for _, g := range m.Globals {
		if g == nil || g.IsConst || g.IsThreadLocal || g.IsExternal {
			continue
		}
		if gsThreadSafeGlobalType(g.Type) {
			continue // Chan/Task/Shared/sync.*：自身已线程安全/单属主
		}
		p.mutable[g.Name] = true
	}
	if len(p.mutable) == 0 {
		return 0, nil
	}
	for _, fn := range m.Functions {
		p.funcs[fn.Name] = fn
	}
	p.scanFunctions()
	p.computeSuspend()
	p.computeReach(opts.Conservative)
	if len(p.reach) == 0 {
		return 0, nil
	}
	for name := range p.reach {
		s := p.scans[name]
		if s == nil {
			continue
		}
		for g := range s.direct {
			if p.mutable[g] {
				p.shared[g] = true
			}
		}
	}
	if len(p.shared) == 0 {
		return 0, nil
	}
	for _, fn := range m.Functions {
		if strings.HasPrefix(fn.Name, "nsr_init_") {
			continue // 全局初始化在任务启动之前，单线程
		}
		if err := p.instrument(fn); err != nil {
			return p.inserted, err
		}
	}
	// 插桩后自校验：共享全局访问必须全部在隐藏锁事务内。失败=编译器
	// 缺陷，编译错误而非静默放行（数据竞争证明的构造性检查）。
	if err := VerifyGlobalLockCoverage(m, p.shared); err != nil {
		return p.inserted, err
	}
	return p.inserted, nil
}

// gsThreadSafeGlobalType 识别自身已提供同步语义的全局类型。
//
// Chan<T>/Task<T>/Shared<T> 的 NIR 类型分别以 chan_/task_/shared_ 开头；
// 标准库 sync 的句柄类型直接以类型名出现（Atomic/Mutex/...）。
// 对它们的**方法调用**不需要外层全局锁；直接重新赋值这些全局句柄仍属于
// 未覆盖的极窄边界（需用户自己串行化），由文档说明。
func gsThreadSafeGlobalType(t string) bool {
	if strings.HasPrefix(t, "chan_") || strings.HasPrefix(t, "task_") ||
		strings.HasPrefix(t, "shared_") {
		return true
	}
	switch t {
	case "Atomic", "Mutex", "Semaphore", "WaitGroup", "Once", "Parker":
		return true
	}
	return false
}

func (p *gsPass) scanFunctions() {
	for _, fn := range p.m.Functions {
		s := &gsScan{direct: make(map[string]bool)}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.GlobalLoadInst:
					s.direct[x.Name] = true
				case *nir.GlobalStoreInst:
					s.direct[x.Name] = true
				case *nir.GlobalAddrInst:
					s.direct[x.Name] = true
				case *nir.CallInst:
					s.calls = append(s.calls, x.Func)
				case *nir.CallIndirectInst:
					s.indirect = true
				}
				for _, u := range inst.Uses() {
					if fr, ok := u.(*nir.FunctionRef); ok {
						p.addrTaken[fr.Name] = true
					}
				}
			}
		}
		p.scans[fn.Name] = s
	}
	// 闭包/方法值/具名函数值转发器都可能被间接调用；即使当前扫描没看到
	// FunctionRef（例如生成顺序/裁剪），也把它们视为候选目标。
	for name := range p.funcs {
		if strings.HasPrefix(name, "closure_") || strings.HasPrefix(name, "mval_") ||
			strings.HasPrefix(name, "fnval_") {
			p.addrTaken[name] = true
		}
	}
}

func (p *gsPass) computeSuspend() {
	// 直接挂起点
	for name, s := range p.scans {
		for _, callee := range s.calls {
			if gsImplicitSuspendName(callee) {
				p.maySuspend[name] = true
				break
			}
		}
	}
	// 沿调用图传播（固定点）
	for changed := true; changed; {
		changed = false
		for name, s := range p.scans {
			if p.maySuspend[name] {
				continue
			}
			for _, callee := range s.calls {
				if p.maySuspend[callee] {
					p.maySuspend[name] = true
					changed = true
					break
				}
			}
		}
	}
	// CallInst.Suspend 由翻译器精确标记：扫描时补进来（scanFunctions 没存）。
	for _, fn := range p.m.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if c, ok := inst.(*nir.CallInst); ok && c.Suspend {
					p.maySuspend[fn.Name] = true
				}
			}
		}
	}
	// Suspend 标记可能来自其它已挂起函数；再传播一次。
	for changed := true; changed; {
		changed = false
		for name, s := range p.scans {
			if p.maySuspend[name] {
				continue
			}
			for _, callee := range s.calls {
				if p.maySuspend[callee] {
					p.maySuspend[name] = true
					changed = true
					break
				}
			}
		}
	}
}

func gsImplicitSuspendName(name string) bool {
	switch name {
	case "nsoar_sleep_ms", "nsoar_task_wait", "nsoar_task_wait_ex",
		"nsoar_task_wait_or_panic", "nsoar_chan_send", "nsoar_chan_recv",
		"nsoar_chan_recv_into", "nsoar_select_wait", "nsoar_park_wait",
		"__park_wait", "sync.__park_wait", "io.ReadLine", "io.ReadInt",
		"io.ReadFloat", "os.ReadFile", "time.Sleep",
		"net.Conn.Read", "net.Conn.Write", "net.Listener.Accept", "net.Connect":
		return true
	}
	if strings.Contains(name, "scope_end") {
		return true
	}
	if strings.HasPrefix(name, "nsoar_net_") || strings.HasSuffix(name, "__net_read") ||
		strings.HasSuffix(name, "__net_write") || strings.HasSuffix(name, "__net_accept") ||
		strings.HasSuffix(name, "__net_connect") {
		return true
	}
	return false
}

func (p *gsPass) computeReach(conservative bool) {
	var work []string
	add := func(name string) {
		if name == "" || p.funcs[name] == nil || p.reach[name] {
			return
		}
		p.reach[name] = true
		work = append(work, name)
	}
	for _, fn := range p.m.Functions {
		if fn.TaskEntry {
			add(fn.Name)
		}
		if conservative {
			if gsExportedName(fn.Name) || p.addrTaken[fn.Name] {
				add(fn.Name)
			}
		}
	}
	for len(work) > 0 {
		name := work[0]
		work = work[1:]
		s := p.scans[name]
		if s == nil {
			continue
		}
		for _, callee := range s.calls {
			add(callee)
		}
		if s.indirect {
			for target := range p.addrTaken {
				add(target)
			}
		}
	}
}

func gsExportedName(name string) bool {
	base := name
	if i := strings.LastIndex(base, "."); i >= 0 {
		base = base[i+1:]
	}
	if base == "" {
		return false
	}
	c := base[0]
	return c >= 'A' && c <= 'Z'
}

// ---- 单函数污染分析 + 插桩 ----

type gsTaint struct {
	vr   map[int]bool
	vars map[string]bool
	ops  map[nir.Instruction]bool
}

func (p *gsPass) instrument(fn *nir.Function) error {
	if len(fn.Blocks) == 0 {
		return nil
	}
	// 快速跳过：没有任何共享全局的直接访问。
	s := p.scans[fn.Name]
	if s == nil {
		return nil
	}
	touches := false
	for g := range s.direct {
		if p.shared[g] {
			touches = true
			break
		}
	}
	if !touches {
		return nil
	}
	t := &gsTaint{vr: make(map[int]bool), vars: make(map[string]bool), ops: make(map[nir.Instruction]bool)}
	p.computeTaint(fn, t)
	for _, b := range fn.Blocks {
		if err := p.rewriteBlock(fn, b, t); err != nil {
			return err
		}
	}
	return nil
}

func (t *gsTaint) tainted(v nir.Value) bool {
	switch x := v.(type) {
	case *nir.VirtualRegister:
		return t.vr[x.ID]
	case *nir.VarRef:
		return t.vars[x.Name]
	}
	return false
}

func (t *gsTaint) anyTainted(vals []nir.Value) bool {
	for _, v := range vals {
		if t.tainted(v) {
			return true
		}
	}
	return false
}

func (p *gsPass) computeTaint(fn *nir.Function, t *gsTaint) {
	taintDefs := func(inst nir.Instruction) bool {
		changed := false
		for _, d := range inst.Defs() {
			if vr, ok := d.(*nir.VirtualRegister); ok && !t.vr[vr.ID] {
				t.vr[vr.ID] = true
				changed = true
			}
		}
		return changed
	}
	taintOne := func(v nir.Value) bool {
		if vr, ok := v.(*nir.VirtualRegister); ok && !t.vr[vr.ID] {
			t.vr[vr.ID] = true
			return true
		}
		return false
	}
	for changed := true; changed; {
		changed = false
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.GlobalLoadInst:
					if p.shared[x.Name] {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.GlobalAddrInst:
					if p.shared[x.Name] {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.GlobalStoreInst:
					if p.shared[x.Name] {
						t.ops[inst] = true
					}
				case *nir.ValDeclInst:
					if t.tainted(x.Init) && !t.vars[x.Name] {
						t.vars[x.Name] = true
						changed = true
					}
				case *nir.WriteInst:
					if t.tainted(x.Val) && !t.vars[x.Name] {
						t.vars[x.Name] = true
						changed = true
					}
				case *nir.ValRefInst:
					if t.vars[x.Name] && taintOne(x.Result) {
						changed = true
					}
				case *nir.ValAddrInst:
					if t.vars[x.Name] && taintOne(x.Result) {
						changed = true
					}
				case *nir.ElemAddrInst:
					if x.Symbol != "" && p.shared[x.Symbol] {
						if taintOne(x.Result) {
							changed = true
						}
					}
					if x.Base != nil && t.tainted(x.Base) && taintOne(x.Result) {
						changed = true
					}
				case *nir.LoadInst:
					if t.tainted(x.Ptr) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					} else if t.anyTainted(inst.Uses()) && taintDefs(inst) {
						changed = true
					}
				case *nir.StoreInst:
					if t.tainted(x.Ptr) {
						t.ops[inst] = true
					}
					if t.tainted(x.Val) && taintOne(x.Ptr) {
						changed = true
					}
				case *nir.InlineCopyInst:
					if t.tainted(x.Src) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.ArrGetInst:
					if t.tainted(x.Arr) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.ArrLenInst:
					if t.tainted(x.Arr) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.ArrDerefInst:
					if t.tainted(x.Arr) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.ArrSetInst:
					if t.tainted(x.Arr) {
						t.ops[inst] = true
					}
					if t.tainted(x.Val) && taintOne(x.Arr) {
						changed = true
					}
				case *nir.ArrPushInst:
					if t.tainted(x.Arr) || (x.Cell != nil && t.tainted(x.Cell)) {
						t.ops[inst] = true
					}
					if t.tainted(x.Val) {
						if taintOne(x.Arr) {
							changed = true
						}
						if x.Cell != nil && taintOne(x.Cell) {
							changed = true
						}
					}
					if t.tainted(x.Arr) && x.Result != nil && taintOne(x.Result) {
						changed = true
					}
				case *nir.ArrAppendInst:
					if t.tainted(x.Base) {
						t.ops[inst] = true
					}
					if t.tainted(x.Val) && taintOne(x.Base) {
						changed = true
					}
				case *nir.ArrReserveInst:
					if t.tainted(x.Arr) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.ArrPopInst:
					if t.tainted(x.Arr) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.ArrRemoveInst:
					if t.tainted(x.Arr) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.MapGetInst:
					if t.tainted(x.Map) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.MapSetInst:
					if t.tainted(x.Map) {
						t.ops[inst] = true
					}
					if t.tainted(x.Val) && taintOne(x.Map) {
						changed = true
					}
				case *nir.MapDelInst:
					if t.tainted(x.Map) {
						t.ops[inst] = true
					}
				case *nir.MapHasInst, *nir.MapLenInst, *nir.MapKeysInst, *nir.MapValuesInst:
					if t.anyTainted(inst.Uses()) {
						t.ops[inst] = true
					}
					if taintDefs(inst) {
						changed = true
					}
				case *nir.StructGetInst:
					if t.tainted(x.Obj) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.StructSetInst:
					if t.tainted(x.Obj) {
						t.ops[inst] = true
					}
					if t.tainted(x.Val) && taintOne(x.Obj) {
						changed = true
					}
				case *nir.TupleGetInst:
					if t.tainted(x.Buffer) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.TupleSetInst:
					if t.tainted(x.Buffer) {
						t.ops[inst] = true
					}
					if t.tainted(x.Val) && taintOne(x.Buffer) {
						changed = true
					}
				case *nir.StrConcatInst:
					if t.anyTainted(inst.Uses()) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.StrLenInst:
					if t.tainted(x.Str) {
						t.ops[inst] = true
						if taintOne(x.Result) {
							changed = true
						}
					}
				case *nir.AtomicInst:
					if t.tainted(x.Ptr) {
						t.ops[inst] = true
						if taintDefs(inst) {
							changed = true
						}
					}
				case *nir.CallInst:
					if p.callShouldLock(fn, x, t) {
						t.ops[inst] = true
					}
					// 调用结果视为独立所有权/副本，不继续传播污染。
				case *nir.CallIndirectInst:
					if t.tainted(x.FnPtr) || t.anyTainted(x.Args) {
						t.ops[inst] = true
					}
				default:
					if t.anyTainted(inst.Uses()) && taintDefs(inst) {
						changed = true
					}
				}
			}
		}
	}
}

// callShouldLock 判断一次调用是否属于共享全局事务。
func (p *gsPass) callShouldLock(fn *nir.Function, c *nir.CallInst, t *gsTaint) bool {
	if len(c.Args) == 0 {
		return false
	}
	any := false
	for _, a := range c.Args {
		if t.tainted(a) {
			any = true
			break
		}
	}
	if !any {
		return false
	}
	if callee := p.funcs[c.Func]; callee != nil {
		// 方法接收者/容器形参/mut 形参/指针形参：被调方可能直接读写全局对象。
		for i, a := range c.Args {
			if !t.tainted(a) {
				continue
			}
			if i >= len(callee.Params) {
				return true
			}
			pp := callee.Params[i]
			if pp.IsMut || pp.CellFor != "" || strings.HasSuffix(pp.Name, "__dp") {
				return true
			}
			if !gsCopySafeParam(pp.Type) {
				return true
			}
		}
		return false
	}
	// 运行时/预编译函数（无 NIR 函数体）：数组/Map/字符串/克隆/析构等
	// 直接操作全局对象；按 nsoar_ 前缀识别。
	//
	// **会挂起的调用不在此列**：如 `chan.send(全局string)`。此时只需要把
	// 全局值的读取放进锁内，调用本身必须切到锁外（持锁挂起会死锁）。
	// 运行时挂起函数不直接修改 Nsoar 全局对象本体。
	if p.gsCallSuspends(c) {
		return false
	}
	if strings.HasPrefix(c.Func, "nsoar_") || strings.HasPrefix(c.Func, "__") {
		return true
	}
	return false
}

func (p *gsPass) gsCallSuspends(c *nir.CallInst) bool {
	if c == nil {
		return false
	}
	return c.Suspend || p.maySuspend[c.Func] || gsImplicitSuspendName(c.Func)
}

func gsCopySafeParam(t string) bool {
	switch t {
	case "i1", "i8", "i16", "i32", "i64", "i128",
		"u8", "u16", "u32", "u64", "u128",
		"f32", "f64", "bool", "string", "void":
		return true
	}
	return strings.HasPrefix(t, "fn_")
}

// rewriteBlock 在块内按挂起点切段，每段包含全局操作时加锁。
func (p *gsPass) rewriteBlock(fn *nir.Function, b *nir.BasicBlock, t *gsTaint) error {
	instrs := b.Instrs
	if len(instrs) == 0 {
		return nil
	}
	var out []nir.Instruction
	flush := func(start, end int) {
		min, max := -1, -1
		for i := start; i < end; i++ {
			if t.ops[instrs[i]] {
				if min < 0 {
					min = i
				}
				max = i
			}
		}
		if min < 0 {
			out = append(out, instrs[start:end]...)
			return
		}
		out = append(out, instrs[start:min]...)
		out = append(out, p.lockCall())
		for i := min; i < end; i++ {
			out = append(out, instrs[i])
			if i == max {
				out = append(out, p.unlockCall())
			}
		}
		p.inserted++
	}
	start := 0
	for i, inst := range instrs {
		if !p.isBarrier(fn, inst) {
			continue
		}
		flush(start, i)
		if t.ops[inst] {
			return fmt.Errorf("共享全局访问跨越挂起点，无法自动同步：函数 %s 中的 `%s`；"+
				"请先取出快照/参数，挂起后再在锁内提交", fn.Name, inst.String())
		}
		out = append(out, inst)
		start = i + 1
	}
	flush(start, len(instrs))
	b.Instrs = out
	return nil
}

func (p *gsPass) isBarrier(fn *nir.Function, inst nir.Instruction) bool {
	c, ok := inst.(*nir.CallInst)
	if !ok {
		return false
	}
	return p.gsCallSuspends(c)
}

func (p *gsPass) lockCall() nir.Instruction {
	return &nir.CallInst{Func: "nsoar_global_state_lock", RetType: "void"}
}

func (p *gsPass) unlockCall() nir.Instruction {
	return &nir.CallInst{Func: "nsoar_global_state_unlock", RetType: "void"}
}

// ============================================================================
// C 阶段自校验：共享全局访问必须在隐藏锁事务内（数据竞争证明的构造性检查）
//
// ApplyGlobalSync 的插桩本身按构造把 taint 操作包进 lock/unlock；本检查
// 独立复算「直接共享全局访问」的锁覆盖，防止未来改插桩/新增指令时悄悄
// 漏锁。检查失败 = 编译器缺陷，直接拒绝编译（不静默放行）。
//
// 证明口径（写入设计文档）：
//   1. 任务可达的**可变全局**每次直接访问都在同一悬浮段内被一对全局锁
//      包住（本检查）；
//   2. 由共享全局派生的容器/结构体/内存操作由 taint 标记并一并入锁
//      （插桩阶段），跨挂起点会报错而不是分段；
//   3. Chan/Task/Shared/sync.* 由类型自身提供同步/单属主语义；
//   4. unsafe/extern/平台桩是显式 TCB。
// 因此任意任务交错下对共享可变状态的访问都被同一把锁串行化。
// ============================================================================

// verifyLockCoverage 复算每个函数入口的 must-lock 状态，检查直接共享
// 全局访问在锁内、lock/unlock 配对、出口不持锁。
func (p *gsPass) verifyLockCoverage() error {
	type blockState struct {
		locked bool
		known  bool
	}
	states := make(map[*nir.BasicBlock]*blockState)
	var violations []string
	note := func(fn *nir.Function, b *nir.BasicBlock, msg string) {
		v := fmt.Sprintf("全局状态同步自校验失败：函数 %s 块 %s：%s（编译器 bug：请报告）", fn.Name, b.Label, msg)
		for _, x := range violations {
			if x == v {
				return
			}
		}
		violations = append(violations, v)
	}
	shared := p.shared
	isDirectAccess := func(inst nir.Instruction) (string, bool) {
		switch x := inst.(type) {
		case *nir.GlobalLoadInst:
			if shared[x.Name] {
				return x.Name, true
			}
		case *nir.GlobalStoreInst:
			if shared[x.Name] {
				return x.Name, true
			}
		}
		return "", false
	}
	for _, fn := range p.m.Functions {
		if fn == nil || len(fn.Blocks) == 0 || strings.HasPrefix(fn.Name, "nsr_init_") {
			continue
		}
		// 只检查真正引用共享全局的函数；其余函数无需锁状态。
		touches := false
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if _, ok := isDirectAccess(inst); ok {
					touches = true
					break
				}
			}
			if touches {
				break
			}
		}
		if !touches {
			continue
		}
		states = make(map[*nir.BasicBlock]*blockState)
		entry := fn.Blocks[0]
		states[entry] = &blockState{locked: false, known: true}
		queue := []*nir.BasicBlock{entry}
		inQueue := map[*nir.BasicBlock]bool{entry: true}
		for len(queue) > 0 {
			b := queue[0]
			queue = queue[1:]
			inQueue[b] = false
			st := states[b]
			if st == nil || !st.known {
				continue
			}
			locked := st.locked
			for _, inst := range b.Instrs {
				if c, ok := inst.(*nir.CallInst); ok {
					switch c.Func {
					case "nsoar_global_state_lock":
						if locked {
							note(fn, b, "重复加锁（嵌套事务）")
						}
						locked = true
					case "nsoar_global_state_unlock":
						if !locked {
							note(fn, b, "解锁时未持有锁")
						}
						locked = false
					}
				}
				if name, ok := isDirectAccess(inst); ok && !locked {
					note(fn, b, "访问共享全局 "+name+" 时未持锁")
				}
			}
			if locked {
				note(fn, b, "出口仍持有全局锁（缺少 unlock）")
			}
			succs := p.succsOf(b)
			for _, s := range succs {
				if s == nil {
					continue
				}
				changed := false
				cur := states[s]
				switch {
				case cur == nil:
					states[s] = &blockState{locked: locked, known: true}
					changed = true
				case !cur.known:
					cur.locked, cur.known = locked, true
					changed = true
				case cur.locked && !locked:
					// must-lock：任一路径未持锁 → 汇合后未持锁。
					cur.locked = false
					changed = true
				}
				if !changed {
					continue
				}
				if !inQueue[s] {
					queue = append(queue, s)
					inQueue[s] = true
				}
			}
		}
	}
	if len(violations) > 0 {
		return fmt.Errorf("%s", strings.Join(violations, "\n"))
	}
	return nil
}

func (p *gsPass) succsOf(b *nir.BasicBlock) []*nir.BasicBlock {
	switch t := b.Terminator.(type) {
	case *nir.BranchInst:
		return []*nir.BasicBlock{t.Target}
	case *nir.CondBranchInst:
		return []*nir.BasicBlock{t.ThenBlock, t.ElseBlock}
	}
	return nil
}

// VerifyGlobalLockCoverage 对外暴露的锁覆盖自校验（单元测试与构建门禁用）。
// shared 为任务可达的可变全局集合。
func VerifyGlobalLockCoverage(m *nir.Module, shared map[string]bool) error {
	if m == nil || len(shared) == 0 {
		return nil
	}
	p := &gsPass{m: m, shared: shared}
	return p.verifyLockCoverage()
}
