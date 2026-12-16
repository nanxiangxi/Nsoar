package state

import (
	"Nsoar/nir"
	"fmt"
	"os"
	"sort"
	"strings"
)

// ============================================================================
// ESC 无栈状态机 lowering pass（backend=states）
//
// 输入：Core NIR（translator 已给 `!` 调用点打 CallInst.Suspend，
//       spawn 合成闭包已标 Function.TaskEntry）。
// 输出：任务可达且可能挂起的函数被改写为 resume 状态机：
//
//	i32 fu__resume(i8* frame, i32 status)
//
// 每个挂起点切分状态块：
//   B: ...前缀...; call; [suspend_take]; br susp? S : C
//   R: 重新执行 call（恢复入口）; [suspend_take]; br susp? S : C
//   S: pc = R.ID; ret SUSPENDED
//   C: 后续指令（可能继续切分）
//
// 所有局部值在 stateful 函数中经帧槽往返（v1 保守策略：不做活跃分析），
// 因此恢复后无需重放求值链。调用其它状态机走 StateCallInst（子帧 + resume ABI）。
//
// v1 支持范围（明确拒绝其余形态，而不是静默降级）：
//   - 任务体内挂起点：sleep / Task.wait / Chan.send / Chan.recv
//   - 不支持：scope 收尾（隐式等待）、select、I/O 卸载、net、sync.Parker
// ============================================================================

// Options 控制 pass 行为
type Options struct {
	// Enabled 为 false 时不做任何事（Fiber 后端，默认）
	Enabled bool
}

func Transform(m *nir.Module, opts Options) error {
	if !opts.Enabled {
		return nil
	}
	p := &pass{module: m}
	for _, fn := range m.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				for _, d := range inst.Defs() {
					if vr, ok := d.(*nir.VirtualRegister); ok && vr.ID >= p.nextVRID {
						p.nextVRID = vr.ID + 1
					}
				}
			}
		}
	}

	reach := p.taskReachable()
	if len(reach) == 0 {
		return nil
	}
	if err := p.validate(reach); err != nil {
		return err
	}
	maySuspend := p.maySuspendSet(reach)

	var stateful []*nir.Function
	for _, fn := range m.Functions {
		if reach[fn.Name] && maySuspend[fn.Name] {
			// time.Sleep 是 std 的挂起包装：状态机调用点直接降级为
			// nsoar_sleep_ms，函数本身不必（也不应）变成状态机——
			// 否则非任务上下文的包装路径会与运行时阻塞路径语义重叠。
			if fn.Name == "time.Sleep" {
				continue
			}
			fn.IsStateMachine = true
			stateful = append(stateful, fn)
		}
	}
	if len(stateful) == 0 {
		return nil
	}

	for _, fn := range stateful {
		if err := p.transformFunction(fn); err != nil {
			return err
		}
	}
	// 帧布局必须在所有块/指令定型后计算
	for _, fn := range stateful {
		fn.FrameSize = nir.ComputeFrameLayout(fn).Size
		if fn.FrameSize < 32 {
			fn.FrameSize = 32
		}
	}
	// 回填 StateCallInst / FrameAllocInst 的子帧大小，以及 spawn 入口帧大小
	p.fillFrameSizes()
	p.patchSpawnCalls()
	return nil
}

type pass struct {
	module   *nir.Module
	nextVRID int
	// forcedSpill: 挂起调用在 B 与恢复块 R 中各定义一次（共享 VR ID），
	// 即使结果未被跨块使用也必须落槽，否则两个块里会出现同名 SSA 重定义。
	forcedSpill map[*nir.Function]map[int]bool
	// cancelSites：每个挂起点对应的恢复块与取消清理素材
	cancelSites map[*nir.Function][]*cancelSite
}

// cancelSite 一个挂起点的取消清理信息
type cancelSite struct {
	resume      *nir.BasicBlock
	drops       []nir.CancelDrop
	defers      []nir.CancelDefer
	isStateCall bool
	callee      string
	frame       nir.Value
}

func (p *pass) addCancelSite(fn *nir.Function, s *cancelSite) {
	if p.cancelSites == nil {
		p.cancelSites = make(map[*nir.Function][]*cancelSite)
	}
	p.cancelSites[fn] = append(p.cancelSites[fn], s)
}

func (p *pass) forceSpill(fn *nir.Function, id int) {
	if p.forcedSpill == nil {
		p.forcedSpill = make(map[*nir.Function]map[int]bool)
	}
	m := p.forcedSpill[fn]
	if m == nil {
		m = make(map[int]bool)
		p.forcedSpill[fn] = m
	}
	m[id] = true
}

func (p *pass) newVR() *nir.VirtualRegister {
	vr := &nir.VirtualRegister{ID: p.nextVRID}
	p.nextVRID++
	return vr
}

// ---------------------------------------------------------------------------
// 可达性 / 挂起效果
// ---------------------------------------------------------------------------

func (p *pass) funcByName(name string) *nir.Function {
	for _, fn := range p.module.Functions {
		if fn.Name == name {
			return fn
		}
	}
	return nil
}

// taskReachable 从 spawn 合成的任务入口出发，沿直接调用可达的函数集合。
// 间接调用无法静态解析，不参与传播（validate 会对状态机内的间接调用报错）。
func (p *pass) taskReachable() map[string]bool {
	reach := make(map[string]bool)
	var queue []string
	for _, fn := range p.module.Functions {
		if fn.TaskEntry && fn.Name != "main" {
			reach[fn.Name] = true
			queue = append(queue, fn.Name)
		}
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		fn := p.funcByName(name)
		if fn == nil {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if call, ok := inst.(*nir.CallInst); ok {
					if callee := p.funcByName(call.Func); callee != nil && !reach[callee.Name] {
						reach[callee.Name] = true
						queue = append(queue, callee.Name)
					}
				}
			}
		}
	}
	return reach
}

// maySuspendSet 在任务可达集合内做挂起效果传播：
// 直接含 `!` 调用 → 可能挂起；调用可能挂起的函数 → 可能挂起。
func (p *pass) maySuspendSet(reach map[string]bool) map[string]bool {
	set := make(map[string]bool)
	for _, fn := range p.module.Functions {
		if !reach[fn.Name] {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				call, ok := inst.(*nir.CallInst)
				if !ok {
					continue
				}
				// safepoint 在无栈后端是可恢复让出点（抢占 + 纯 CPU 循环取消），
				// 含它的任务可达函数也需要状态机。
				if call.Suspend || call.Func == "nsoar_safepoint" ||
					strings.HasPrefix(call.Func, "nsoar_scope_end") ||
					stdIOSuspend(call) || parkWaitCall(call) || netSuspend(call) ||
					selectMayBlock(call) {
					set[fn.Name] = true
				}
			}
		}
	}
	for {
		changed := false
		for _, fn := range p.module.Functions {
			if !reach[fn.Name] || set[fn.Name] {
				continue
			}
			if p.callsSuspend(fn, set) {
				set[fn.Name] = true
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return set
}

func (p *pass) callsSuspend(fn *nir.Function, set map[string]bool) bool {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if call, ok := inst.(*nir.CallInst); ok {
				if set[call.Func] {
					return true
				}
			}
		}
	}
	return false
}

// selectMayBlock 判断 nsoar_select_wait 调用是否可能真正挂起：
// 第二参 nonBlocking=1（有 default）时只做扫描、永不注册/挂起。
func selectMayBlock(call *nir.CallInst) bool {
	if call == nil || call.Func != "nsoar_select_wait" {
		return false
	}
	if len(call.Args) < 2 {
		return true
	}
	if c, ok := call.Args[1].(*nir.ConstInt); ok {
		return c.Val == 0
	}
	return true
}

// 任务体内允许的状态机内建挂起点（其余运行时名称一律拒绝）
var supportedSuspendCalls = map[string]bool{
	"nsoar_sleep_ms":           true,
	"nsoar_task_wait":          true,
	"nsoar_task_wait_ex":       true,
	"nsoar_task_wait_or_panic": true,
	"nsoar_chan_send":          true,
	"nsoar_chan_recv":          true,
	"nsoar_chan_recv_into":     true,
}

// 隐式挂起/等待的运行时调用：v1 状态机后端仍不能表达的那些。
//
// net 与 I/O 卸载**已经支持**（见 netSuspend / stdIOSuspend，运行时侧有
// 堆上 op + `task->io_job`/`net_st` 跨挂起 + 恢复后重进入取结果），因此
// 它们不再出现在本表——曾经在这里的 nsoar_net_* 与 __io_* 条目是过时残留，
// 会无条件抢先命中并报错，把本来可用的组合挡在门外。
var unsupportedImplicitCalls = map[string]string{}

// 预编译 std 包装函数（模块内无定义）中的隐式挂起点：这些没有 `!` 标记，
// 由编译器按名称识别为状态机挂起点。运行时对应函数在无栈任务中
// 「堆上作业投递 → 挂起请求」，恢复后重进入取结果。
var stdIOSuspendCalls = map[string]bool{
	"io.ReadLine":  true,
	"io.ReadInt":   true,
	"io.ReadFloat": true,
	"os.ReadFile":  true,
}

func stdIOSuspend(call *nir.CallInst) bool {
	return call != nil && stdIOSuspendCalls[call.Func]
}

// parkWaitCall：sync 底座等待（可能来自标准库包装或直接调用）
// netSuspend：net 挂起 I/O。可能出现在两种层级：
//   - 用户/标准库包装函数名（net.Conn.Read / net.Listen 的 Accept 等）；
//   - 运行时 intrinsic 名（__net_read / net.__net_read / nsoar_net_read）。
//
// 运行时在无栈任务中已改为「堆上 op + 挂起请求」，恢复后重进入取结果。
func netSuspend(call *nir.CallInst) bool {
	if call == nil {
		return false
	}
	name := call.Func
	for _, suf := range []string{"__net_read", "__net_write", "__net_accept", "__net_connect",
		"__net_udp_sendto", "__net_udp_recv",
		"__os_proc_read", "__os_proc_read_err", "__os_proc_write",
		"__tls_connect", "__tls_read", "__tls_write", "__tls_accept",
		"nsoar_net_read", "nsoar_net_write", "nsoar_net_accept", "nsoar_net_connect"} {
		if name == suf || strings.HasSuffix(name, "."+suf) {
			return true
		}
	}
	switch name {
	case "net.Conn.Read", "net.Conn.Write", "net.Listener.Accept", "net.Connect":
		return true
	}
	return false
}

func parkWaitCall(call *nir.CallInst) bool {
	if call == nil {
		return false
	}
	switch call.Func {
	case "nsoar_park_wait", "__park_wait", "sync.__park_wait":
		return true
	}
	return false
}

// closureMaySuspend 判断闭包函数体是否含任何形式的挂起点。
// 函数值调用不携带挂起效果（语言层也不允许对函数值写 `!`），一旦这种
// 闭包被传入高阶函数并在任务中执行，编译器无法生成状态机 → 明确拒绝。
func (p *pass) closureMaySuspend(fn *nir.Function) bool {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			call, ok := inst.(*nir.CallInst)
			if !ok {
				continue
			}
			if call.Suspend || call.Func == "nsoar_safepoint" ||
				strings.HasPrefix(call.Func, "nsoar_scope_end") ||
				stdIOSuspend(call) || parkWaitCall(call) || netSuspend(call) ||
				selectMayBlock(call) || call.Func == "nsoar_task_spawn_st" ||
				call.Func == "nsoar_task_spawn_ex" {
				return true
			}
		}
	}
	return false
}

func (p *pass) validate(reach map[string]bool) error {
	var bad []string
	// 挂起闭包作为函数值：v1 无法把挂起效果传播过函数指针边界。
	for _, fn := range p.module.Functions {
		if fn.TaskEntry || !strings.HasPrefix(fn.Name, "closure_") {
			continue
		}
		if p.closureMaySuspend(fn) {
			bad = append(bad, fmt.Sprintf(
				"闭包 %s 含挂起点：states 后端暂不支持把可能挂起的闭包作为函数值传递（请改为具名函数或 spawn）",
				fn.Name))
		}
	}

	for _, fn := range p.module.Functions {
		if !reach[fn.Name] || fn.Name == "time.Sleep" {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch it := inst.(type) {
				case *nir.CallInst:
					if why, ok := unsupportedImplicitCalls[it.Func]; ok {
						bad = append(bad, fmt.Sprintf("函数 %s 中的 %s 使用%s", fn.Name, it.Func, why))
						continue
					}
					if it.Suspend && !supportedSuspendCalls[it.Func] && !parkWaitCall(it) &&
						!stdIOSuspend(it) && !netSuspend(it) {
						// 合法：用户状态机函数（含包函数）。非法：intrinsic
						// （无函数体，实现完全在运行时）或找不到的目标。
						callee := p.funcByName(it.Func)
						if callee == nil || callee.IsIntrinsic || len(callee.Blocks) == 0 {
							bad = append(bad, fmt.Sprintf("函数 %s 中的挂起调用 %s 在 states 后端未支持", fn.Name, it.Func))
						}
					}
				case *nir.CallIndirectInst:
					// 间接调用无法传播挂起效果；只有真正会挂起的函数才必须拒绝
					// （这里保守地记录，稍后仅对状态机函数报错）
				}
			}
		}
	}
	// 间接调用（函数值调用）：语言层函数值没有挂起效果（不能写 `!`），
	// 因此间接调用**永不挂起**，可以作为普通指令留在状态机块里（D378）。
	// 只需保证它不落在挂起点切分产生的「恢复块重放」路径上——这点由
	// splitBlock 的切分逻辑保证（间接调用不是挂起点，不会被重放）。
	// 历史上这里一刀切拒绝「含间接调用且可能挂起的函数」，导致
	// sync.Once.Do 这类「先调 body() 再 park」的方法无法进任务。
	if len(bad) > 0 {
		sort.Strings(bad)
		return fmt.Errorf("states 后端暂不支持：\n  %s", strings.Join(unique(bad), "\n  "))
	}
	return nil
}

func unique(in []string) []string {
	seen := make(map[string]bool)
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 函数变换
// ---------------------------------------------------------------------------

func (p *pass) transformFunction(fn *nir.Function) error {
	// 1) 逐个块切分挂起点（会追加新块，块列表在下标 0 之后增长）
	resumeBlocks := make(map[*nir.BasicBlock]bool)
	// 只处理切分前的原始块；切分产生的恢复块 R 内含同一挂起调用的副本，
	// 若再处理会无限自我切分。后续块 C 由 splitBlock 递归处理。
	origBlocks := append([]*nir.BasicBlock(nil), fn.Blocks...)
	for _, b := range origBlocks {
		p.splitBlock(fn, b, resumeBlocks)
	}

	// 2) return → 状态机返回。挂起块以 SuspendInst 结束，由 codegen 发射
	//    ret i32 1，不能补成普通返回。
	for _, b := range fn.Blocks {
		if ret, ok := b.Terminator.(*nir.ReturnInst); ok {
			b.Terminator = &nir.StateReturnInst{Val: ret.Val}
		}
		if b.Terminator == nil {
			if n := len(b.Instrs); n > 0 {
				if _, ok := b.Instrs[n-1].(*nir.SuspendInst); ok {
					continue
				}
			}
			b.Terminator = &nir.StateReturnInst{}
		}
	}

	// 3) 入口派发：原 block 0 变为 start 块，新 block 0 只做 pc 派发
	if len(fn.Blocks) == 0 {
		return fmt.Errorf("状态机函数 %s 没有基本块", fn.Name)
	}
	var resumes []*nir.BasicBlock
	// 按块 ID 排序保证确定性
	for b := range resumeBlocks {
		resumes = append(resumes, b)
	}
	sort.Slice(resumes, func(i, j int) bool { return resumes[i].ID < resumes[j].ID })

	// 取消清理链：每个恢复块对应一条「被调方清理 → 释放子帧 → 本层变量 LIFO
	// 释放 → ret 2」的块。挂起点集中在 r 块上，pc 即 r.ID。
	cancelTargets := make(map[int64]*nir.BasicBlock)
	for _, site := range p.cancelSites[fn] {
		cb := p.newBlock(fn, "state.cancel")
		if site.isStateCall {
			cb.AddInst(&nir.CancelStateCallInst{Func: site.callee, Frame: site.frame})
			cb.AddInst(&nir.FrameFreeInst{Frame: site.frame})
		}
		// defer 先于变量释放执行：正常退出路径也是这个顺序
		// （emitDefersDownTo 在 ScopeEnd 的 drop 之前）。
		for _, df := range site.defers {
			cb.AddInst(&nir.CancelDeferInst{Defer: df})
		}
		for _, d := range site.drops {
			cb.AddInst(&nir.CancelDropsInst{Drop: d})
		}
		cb.SetTerminator(&nir.CancelReturnInst{})
		cancelTargets[int64(site.resume.ID)] = cb
	}

	old0 := fn.Blocks[0]
	old0.ID = p.newBlockID(fn)
	dispatch := &nir.BasicBlock{ID: 0, Label: "state.dispatch"}
	dispatch.AddInst(&nir.StateDispatchInst{Start: old0, Resumes: resumes, CancelTargets: cancelTargets})
	fn.Blocks = append([]*nir.BasicBlock{dispatch}, fn.Blocks...)

	// 4) 活跃性收窄：只有跨块存活/被重放定义的值需要帧槽，其余保持 SSA
	fn.FrameSpill = nir.ComputeSpillSet(fn)
	for id := range p.forcedSpill[fn] {
		fn.FrameSpill[id] = true
	}
	return nil
}

func (p *pass) newBlockID(fn *nir.Function) int {
	max := 0
	for _, b := range fn.Blocks {
		if b.ID > max {
			max = b.ID
		}
	}
	// 预留下一个可用：以块数为起点也安全，但统一用 max+1 并保证唯一
	for {
		max++
		used := false
		for _, b := range fn.Blocks {
			if b.ID == max {
				used = true
				break
			}
		}
		if !used {
			return max
		}
	}
}

func (p *pass) newBlock(fn *nir.Function, label string) *nir.BasicBlock {
	b := &nir.BasicBlock{ID: p.newBlockID(fn), Label: label}
	fn.Blocks = append(fn.Blocks, b)
	return b
}

// suspendKind 描述一条指令在状态机中的挂起形态
type suspendKind int

const (
	kindNone        suspendKind = iota
	kindRuntimeCall             // 运行时挂起函数：恢复时重新执行调用
	kindStateCall               // 用户状态机函数：恢复时重新执行 resume 调用
)

// splitBlock 在块内第一个挂起点处切分，并递归处理后续块。
func (p *pass) splitBlock(fn *nir.Function, b *nir.BasicBlock, resumes map[*nir.BasicBlock]bool) {
	cut := -1
	kind := kindNone
	for i, inst := range b.Instrs {
		switch it := inst.(type) {
		case *nir.CallInst:
			if it.Func == "time.Sleep" {
				// std 里的挂起包装在 states 后端直接降级为运行时挂起点
				it.Func = "nsoar_sleep_ms"
				it.RetType = "i64"
				it.Suspend = true
				cut, kind = i, kindRuntimeCall
				break
			}
			// 优先按「被调方是否是本模块的状态机函数」分类：包装函数名
			// （net.Listener.Accept / io.ReadLine）同时在运行时挂起名单里，
			// 若先按名字走「重放调用」会以普通 ABI 调包装器，任务内一挂起
			// 就会在包装器里 panic。
			if callee := p.funcByName(it.Func); callee != nil && callee.IsStateMachine {
				cut, kind = i, kindStateCall
				break
			}
			if (it.Suspend && supportedSuspendCalls[it.Func]) || it.Func == "nsoar_safepoint" ||
				strings.HasPrefix(it.Func, "nsoar_scope_end") || stdIOSuspend(it) ||
				parkWaitCall(it) || netSuspend(it) || selectMayBlock(it) {
				cut, kind = i, kindRuntimeCall
				break
			}
		}
		if cut >= 0 {
			break
		}
	}
	if cut < 0 {
		return
	}

	target := b.Instrs[cut]
	pre := append([]nir.Instruction(nil), b.Instrs[:cut]...)
	rest := append([]nir.Instruction(nil), b.Instrs[cut+1:]...)
	term := b.Terminator
	b.Terminator = nil
	b.Instrs = pre

	// 后续块 C：原块的剩余指令与终结指令
	c := p.newBlock(fn, "state.cont")
	c.Instrs = rest
	c.Terminator = term

	// 挂起块 S（B 与 R 共用）
	s := p.newBlock(fn, "state.suspend")

	// 恢复块 R：重新执行挂起点
	r := p.newBlock(fn, "state.resume")
	resumes[r] = true

	switch kind {
	case kindRuntimeCall:
		orig := target.(*nir.CallInst)
		if orig.Result != nil {
			p.forceSpill(fn, orig.Result.ID)
		}
		b.Instrs = append(b.Instrs, orig)
		p.emitSuspendCheck(b, s, c)
		clone := *orig
		r.Instrs = append(r.Instrs, &clone)
		p.emitSuspendCheck(r, s, c)
		if os.Getenv("NSOAR_DEBUG_CANCEL") != "" {
			fmt.Fprintf(os.Stderr, "[cancel] fn=%s call=%s active=%v drops=%d defers=%d\n",
				fn.Name, orig.Func, orig.ActiveVars, len(orig.CancelDrops), len(orig.CancelDefers))
		}
		p.addCancelSite(fn, &cancelSite{resume: r, drops: orig.CancelDrops, defers: orig.CancelDefers})
	case kindStateCall:
		orig := target.(*nir.CallInst)
		callee := p.funcByName(orig.Func)
		frame := p.newVR()
		// 子帧只在「进入」路径分配；恢复路径直接复用帧槽里的指针
		b.Instrs = append(b.Instrs,
			&nir.FrameAllocInst{Result: frame, Size: callee.FrameSize})
		sc := &nir.StateCallInst{
			Result:    orig.Result,
			Status:    p.newVR(),
			Func:      orig.Func,
			Args:      orig.Args,
			RetType:   orig.RetType,
			Frame:     frame,
			FrameSize: callee.FrameSize,
		}
		b.Instrs = append(b.Instrs, sc)
		p.emitStateCallCheck(b, sc.Status, s, c)
		cloneSC := *sc
		cloneSC.Status = p.newVR()
		r.Instrs = append(r.Instrs, &cloneSC)
		p.emitStateCallCheck(r, cloneSC.Status, s, c)
		p.addCancelSite(fn, &cancelSite{
			resume: r, drops: orig.CancelDrops, defers: orig.CancelDefers,
			isStateCall: true, callee: orig.Func, frame: frame,
		})
		// 被调方 DONE 之后释放子帧（C 只由 B/R 的非挂起分支进入）
		c.Instrs = append([]nir.Instruction{&nir.FrameFreeInst{Frame: frame}}, c.Instrs...)
	default:
		return
	}
	s.Instrs = append(s.Instrs, &nir.SuspendInst{State: int64(r.ID)})
	// r 的 pc 恢复值在 s 中引用；r 已在 resumes 中登记
	// 继续处理后续块中的下一个挂起点
	p.splitBlock(fn, c, resumes)
}

func (p *pass) emitSuspendCheck(b *nir.BasicBlock, s, c *nir.BasicBlock) {
	st := p.newVR()
	b.Instrs = append(b.Instrs, &nir.CallInst{Result: st, Func: "nsoar_suspend_take", RetType: "i64"})
	cond := p.newVR()
	b.Instrs = append(b.Instrs, &nir.ICmpInst{Result: cond, Cond: "ne", LHS: st, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
	b.Terminator = &nir.CondBranchInst{Cond: cond, ThenBlock: s, ElseBlock: c}
}

func (p *pass) emitStateCallCheck(b *nir.BasicBlock, status *nir.VirtualRegister, s, c *nir.BasicBlock) {
	cond := p.newVR()
	b.Instrs = append(b.Instrs, &nir.ICmpInst{Result: cond, Cond: "ne", LHS: status, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"})
	b.Terminator = &nir.CondBranchInst{Cond: cond, ThenBlock: s, ElseBlock: c}
}

// fillFrameSizes 回填子帧大小（StateCallInst 与对应的 FrameAllocInst）
func (p *pass) fillFrameSizes() {
	sizeOf := func(name string) int64 {
		if fn := p.funcByName(name); fn != nil && fn.IsStateMachine {
			return fn.FrameSize
		}
		return 0
	}
	// 先回填每个 StateCallInst 的子帧大小
	for _, fn := range p.module.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if sc, ok := inst.(*nir.StateCallInst); ok {
					sc.FrameSize = sizeOf(sc.Func)
				}
			}
		}
	}
	// FrameAllocInst 与 StateCallInst 的帧 VR 一一对应，按 VR ID 建表
	allocSize := make(map[int]int64)
	for _, fn := range p.module.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if sc, ok := inst.(*nir.StateCallInst); ok {
					if vr, ok := sc.Frame.(*nir.VirtualRegister); ok {
						if sc.FrameSize > 0 {
							allocSize[vr.ID] = sc.FrameSize
						}
					}
				}
			}
		}
	}
	for _, fn := range p.module.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if fa, ok := inst.(*nir.FrameAllocInst); ok {
					if sz, ok := allocSize[fa.Result.ID]; ok {
						fa.Size = sz
					}
				}
			}
		}
	}
}

// definingInstr 在模块中查找定义给定 VR 的指令（spawn 入口指针回填用）
func (p *pass) definingInstr(vr *nir.VirtualRegister) nir.Instruction {
	for _, fn := range p.module.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				for _, d := range inst.Defs() {
					if dv, ok := d.(*nir.VirtualRegister); ok && dv.ID == vr.ID {
						return inst
					}
				}
			}
		}
	}
	return nil
}

// patchSpawnCalls 导出供 Transform 使用
func (p *pass) patchSpawnCalls() {
	for _, fn := range p.module.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				call, ok := inst.(*nir.CallInst)
				if !ok || call.Func != "nsoar_task_spawn_st" || len(call.Args) < 7 {
					continue
				}
				entry := ""
				// 入口指针不按固定下标取：运行时 ABI 可能在降级阶段被
				// 扩展（如 S2-E3 给任务结果加释放/克隆函数指针）。按
				// 「指向 TaskEntry 函数的 PtrToInt」识别入口，帧大小写在
				// 它的**下一个**实参。
				idx := -1
				var ptrInst nir.Instruction
				for i, a := range call.Args {
					var cand nir.Instruction
					switch v := a.(type) {
					case *nir.PtrToIntInst:
						cand = v
					case *nir.VirtualRegister:
						cand = p.definingInstr(v)
					}
					pti, ok := cand.(*nir.PtrToIntInst)
					if !ok {
						continue
					}
					ref, ok := pti.Ptr.(*nir.FunctionRef)
					if !ok {
						continue
					}
					if ef := p.funcByName(ref.Name); ef != nil && ef.TaskEntry {
						idx = i
						ptrInst = pti
						entry = ref.Name
						break
					}
				}
				if entry == "" || idx < 0 || idx+1 >= len(call.Args) {
					continue
				}
				var fr *nir.FunctionRef
				if pti, ok := ptrInst.(*nir.PtrToIntInst); ok {
					if ref, ok := pti.Ptr.(*nir.FunctionRef); ok {
						fr = ref
					}
				}
				var size int64
				if ef := p.funcByName(entry); ef != nil && ef.IsStateMachine {
					size = ef.FrameSize
					// 入口已改写为状态机：运行时必须调用 resume ABI，
					// 而不是同名普通 ABI 包装（否则闭包参数槽是空的）。
					fr.Name = entry + "__resume"
				}
				call.Args[idx+1] = &nir.ConstInt{Val: size}
			}
		}
	}
}
