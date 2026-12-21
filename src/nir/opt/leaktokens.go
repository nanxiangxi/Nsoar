package niropt

import (
	"Nsoar/nir"
	"Nsoar/semantic"
	"fmt"
	"sort"
	"strings"
)

// ============================================================================
// S8-A：编译期泄漏闭合证明（所有权令牌）
//
// 设计见 docs/开发流程/内存管理/设计-S8编译期泄漏闭合证明.md。
//
// 与 R1–R4 的根本区别：**不信任语义标记**。从 NIR2 里真实存在的分配指令
// 与被调方形参所有权契约出发，枚举每个「拥有型令牌」，要求它沿控制流到达
// 一个归宿（释放 / 转移 / region 回收 / 返回 / TCB）。证不出即编译错误。
//
// 本文件实现设计 §3 的**前向 must-liveness**（阶段 2）：
//   - 状态 = 每个令牌的 {live, dead} 位 + 变量绑定 + 宿主字段令牌表；
//   - 汇合点取并集（只要存在一条未消费路径到出口 → 泄漏）；
//   - 重绑覆盖仍存活的令牌 → 泄漏（L1）；
//   - 消费后被再次借用/消费 → 悬垂（L2）；
//   - 借用值被作为拥有型实参交出 → 悬垂（L3）；
//   - 拥有型形参未消费（L4）、返回所有权不一致（L5）按出口检查；
//   - 调用点 ArgOwned 与被调方 Param.Owned 契约不一致/缺失（L6）：把
//     「翻译器没抄所有权契约 → callSinks 整段跳过（fail-open）」变成编译错误。
// 字段搬出协议（`r> s.f` = StructGet + 槽置零）把宿主字段的令牌复活到
// 提取值上，退回/再存都进入同一 live 集合。
// ============================================================================

// LeakViolation 一条编译期泄漏闭合证明失败。
type LeakViolation struct {
	Func   string
	File   string
	Kind   string // L1 / L2 / L3 / L4 / L5 / L6
	Var    string
	Reason string
}

func (v LeakViolation) String() string {
	return fmt.Sprintf("%s: [%s] %s", v.Func, v.Kind, v.Reason)
}

// VerifyLeakClosure 对注入后的 NIR2 做令牌闭合证明（阶段 1）。
//
// markers/extra 只用于一条「免除」：语义层的 OwnInCalleeRegion 变量表示本体
// 在**调用方 arena 帧**中（继承函数返回），由作用域回滚整体回收 → 该绑定
// 上的令牌是 region 令牌，不需要逐值归宿。它不是泄漏义务的来源，漏标只会
// 让验证器更严（误报），不会放过泄漏。
func VerifyLeakClosure(m *nir.Module, markers *semantic.MemoryMarkers,
	extra []*semantic.MemoryMarkers, inherited func(string) bool) []LeakViolation {
	if m == nil {
		return nil
	}
	byFunc := markerIndex(markers, extra)
	var out []LeakViolation
	for _, fn := range m.Functions {
		if fn == nil || len(fn.Blocks) == 0 {
			continue
		}
		mks := funcMarkers(byFunc, m, fn)
		calleeVars := calleeVarSet(mks)
		out = append(out, verifyFnLeakClosure(m, fn, calleeVars, inherited)...)
	}
	// L6：调用点的 `ArgOwned` 必须与被调方 `Param.Owned` 契约**一致**。
	// 见 verifyCallOwnershipContract。放在按函数遍历之后，因为它需要
	// 全模块的签名（被调方可能尚未/已翻译）。
	out = append(out, verifyCallOwnershipContract(m)...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Func != out[j].Func {
			return out[i].Func < out[j].Func
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

// verifyCallOwnershipContract L6：调用点 ArgOwned 与被调方 Param.Owned 交叉核对。
//
// 为什么要有它：`ArgOwned` 是翻译器从被调方的 `Param.Owned` **抄来的**
// （translator_call.go：`ownedArgs[j] = callee.Params[j].Owned`）。两侧
// 同源 → 一致是**构造保证**，看起来是一道冗余检查——但它防的是**另一件事**：
//
//   - 翻译器若因某种原因**没抄**（被调方还没进 module / 泛型特化名不匹配 /
//     跨包别名查不到），`ArgOwned` 就是 nil 或长度不符 → `callSinks` 里的
//     `len(x.ArgOwned) == len(x.Args)` 守卫**直接失败 → 整个实参循环被跳过**
//     （fail-open：实参令牌既没被转移也没被消费）。
//   - 或者抄错（被调方 Owned 与调用方认为的借用/转移不一致）→ 调用方把
//     借用当拥有型交出（L3 方向）或把拥有型当借用（泄漏方向）。
//
// 数据流证明看不见第一类：`ArgOwned` 为 nil 时它只是「没消费」，若该值
// 恰好另有归宿（例如绑在变量上，出口 drop）就完全不报——那是一个
// **静默的所有权契约分叉**。这条 L6 把它变成编译错误。
//
// 检查两条：
//   1. 被调方**有拥有型形参**时，`ArgOwned` 长度必须等于 `Args` 长度
//      （「翻译器漏抄」—— 这才是 fail-open 有后果的形态）；
//   2. 逐实参：`ArgOwned[i]` 必须等于被调方第 i 物理形参的 `Owned`。
//
// 例外（无法对齐的调用形态，不检查）：
//   - 被调方不在 module（内部原语/预编译/无法解析）：无法核对；
//   - 物理实参比形参多/少（多返回值 sret 前置 `__retptr`：这种调用的
//     `Args` 已被翻译器在前面插了 retPtr，`ArgOwned` 同长 → 仍可对齐；
//     长度不等就跳过）；
//   - 被调方**没有任何 Owned 形参**（全标量/只读）：`ArgOwned` 缺失无后果
//     （`callSinks` 的实参转移循环对「全 false」与「nil」等价），不报。
//     ——编译器合成调用（`error_to_string(i16)`）就属此类。
func verifyCallOwnershipContract(m *nir.Module) []LeakViolation {
	var out []LeakViolation
	for _, fn := range m.Functions {
		if fn == nil || len(fn.Blocks) == 0 {
			continue
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				call, ok := inst.(*nir.CallInst)
				if !ok || call == nil {
					continue
				}
				callee := m.GetFunction(call.Func)
				if callee == nil || len(callee.Params) == 0 {
					continue
				}
				if len(call.Args) != len(callee.Params) {
					continue // 形态对不上（sret/变参/未对齐），不在此核对
				}
				calleeOwnsAny := false
				for _, p := range callee.Params {
					if p.Owned {
						calleeOwnsAny = true
						break
					}
				}
				if len(call.ArgOwned) != len(call.Args) {
					if !calleeOwnsAny {
						continue // 被调方没有拥有型形参 → nil 与全 false 等价，无 fail-open
					}
					// 翻译器没抄所有权契约（fail-open 隐患）
					out = append(out, LeakViolation{
						Func: fn.Name, File: fn.File, Kind: "L6",
						Var: call.Func,
						Reason: fmt.Sprintf("调用 %s 的实参所有权契约缺失（ArgOwned len=%d ≠ Args len=%d）"+
							"：翻译器没有从被调方 Param.Owned 抄过来 → 实参转移判定会被整段跳过（fail-open）",
							call.Func, len(call.ArgOwned), len(call.Args)),
					})
					continue
				}
				for i, owned := range call.ArgOwned {
					want := callee.Params[i].Owned
					if owned != want {
						out = append(out, LeakViolation{
							Func: fn.Name, File: fn.File, Kind: "L6",
							Var: call.Func,
							Reason: fmt.Sprintf("调用 %s 第 %d 个实参所有权契约分叉（ArgOwned=%v，被调方 Param.Owned=%v）"+
								"：两侧效果判定不一致 → 调用方按借用传、被调方当拥有型释放（悬垂方向）或反之（泄漏方向）",
								call.Func, i, owned, want),
						})
					}
				}
			}
		}
	}
	return out
}


// markerIndex 按函数名分组语义 marker（主表 + 泛型特化附加表）。
func markerIndex(markers *semantic.MemoryMarkers, extra []*semantic.MemoryMarkers) map[string][]*semantic.NodeMarker {
	byFunc := make(map[string][]*semantic.NodeMarker)
	addMarkers := func(mm *semantic.MemoryMarkers) {
		if mm == nil {
			return
		}
		for _, mk := range mm.All() {
			if mk == nil || mk.FuncName == "" {
				continue
			}
			byFunc[mk.FuncName] = append(byFunc[mk.FuncName], mk)
		}
	}
	addMarkers(markers)
	for _, mm := range extra {
		addMarkers(mm)
	}
	return byFunc
}

// funcMarkers 取某 NIR 函数对应的 marker 列表（含特化/别名映射）。
func funcMarkers(byFunc map[string][]*semantic.NodeMarker, m *nir.Module, fn *nir.Function) []*semantic.NodeMarker {
	mks := markersForFuncName(byFunc, fn.Name)
	if mapped := m.MarkerFuncNameOf(fn.Name); mapped != fn.Name {
		mks = append(mks, markersForFuncName(byFunc, mapped)...)
	}
	return mks
}

func calleeVarSet(mks []*semantic.NodeMarker) map[string]bool {
	out := make(map[string]bool)
	for _, mk := range mks {
		if mk != nil && mk.InCalleeRegion() && mk.VarName != "" {
			out[mk.VarName] = true
		}
	}
	return out
}

// leakTok 一个拥有型令牌。
type leakTok struct {
	origin string
	region bool   // 作用域 arena 分配：region 回滚整体回收，不要求逐值归宿
	varOf  string // 绑定的变量名（用于诊断；可能为空 = 临时值）
	// arc 引用计数对象（fn_ 闭包对象）：令牌是一份**引用**，retain 增、
	// release/drop 减；活到出口的引用 = 泄漏，减到 0 后再用/再释放 = 悬垂。
	arc bool
	// str 字符串 ARC 令牌：分配点产生一份引用，retain 增、release/drop 减。
	// 出口仍存活且未逃逸（未存入宿主/未返回/未作为拥有型实参）→ L1 泄漏。
	str bool
	// loopAlloc 分配点在循环体内（块处于环上）。静态令牌把**不同迭代**的
	// 同一分配点当成同一令牌：循环里 `val next := T{...}; tl = next`
	// 的 DropOld 释放的是上一轮的 next 本体，却会把本轮 next 的令牌标死
	//（regexp.MatchString 实测误报 L2）。这类令牌的「消费后使用」判定
	// 不可靠 → 不做 L2 报告（泄漏/悬垂由 ASan + 泄漏套件覆盖）。
	loopAlloc bool
}

type fnLeak struct {
	fn       *nir.Function
	m        *nir.Module
	toks     map[int]*leakTok
	alias    map[int]int             // VR → 源 VR（PtrToInt/IntToPtr/Bitcast）
	vrFrom   map[int]string          // ValRef 结果 VR → 变量名
	vrName   map[int]string          // 构造结果 VR → 绑定变量名（ValDecl/Write 反查）
	// closureObjVR 闭包对象本体 VR（nsoar_closure_new 结果）：向它写槽是
	// 捕获（函数期借用）而非容器持有，不能消费被捕获值的令牌。
	closureObjVR map[int]bool
	// spawnObjVR spawn 任务闭包对象（作为 nsoar_task_spawn* 实参的闭包）：
	// 捕获槽持有的是**移交给任务**的所有权，捕获写入即消费，任务 drop 释放。
	spawnObjVR map[int]bool
	// usedVR 被任何指令/终结指令真实使用的 VR。翻译器会为字段名等生成
	// **结果不被使用**的 val_ref 产物（`%v = val_ref %field`）：它们不是
	// 对同名变量的真实读取，不能据此报消费后再用。
	usedVR map[int]bool
	// tokBlock 分配令牌的指令所在块（出口释放合成判断「分配支配出口」）。
	tokBlock map[int]*nir.BasicBlock
	paramTok map[string]int          // 拥有型形参名 → 令牌 id
	// mutParams `mut` 形参名：写入便是把新值交还调用方（out 语义）。
	mutParams map[string]bool
	// calleeVars 语义层标记为 OwnInCalleeRegion 的变量（本体在调用方 arena）
	calleeVars map[string]bool
	// inherited 区域继承函数判定（返回值本体在调用方 arena 帧里，随 region
	// 回收，不要求逐值归宿）。
	inherited func(string) bool

	// ---- 字符串别名引用（2026-11-27）----
	// retainCredit 某条消费指令之前有 nsoar_string_retain，即翻译器为它
	// **复制**了一份引用（宿主/调用方拥有），源引用仍归本地绑定。没有
	// credit 的 store/return/拥有型实参是**转移**（源引用离开本函数）。
	// 预扫描按块内指令顺序配对，结果与数据流迭代次数无关。
	retainCredit map[nir.Instruction]bool
	// callArgCopy 调用点被复制（而非转移）的字符串实参下标。
	callArgCopy map[nir.Instruction]map[int]bool
	// aliasTok 字符串绑定的别名令牌：ValDecl/Write 消费的是 retain 出来的
	// 新引用，绑定自己拥有一份计数引用。令牌 id 为负数（合成）。
	aliasTok map[nir.Instruction]int
	// bindBlock 合成别名令牌的绑定指令所在块（循环标记用）。
	bindBlock map[int]*nir.BasicBlock
	// synthetic 合成令牌集合（初始化状态与生产者令牌不同）。
	synthetic map[int]bool
	synthID   int
	// curDefs 当前块内**已经过 def** 的令牌（按块传输重置）。用于区分
	// 「本轮刚计算出的值」和「上一轮遗留的绑定」：写入指令的 Val 是前者
	// 时不做消费后再用判定（旧绑定释放造成的 dead 位属于上一轮身份）。
	curDefs map[int]bool
	// loopHeaders 循环头（回边目标）：进入新一轮迭代时清空 cur。
	loopHeaders map[*nir.BasicBlock]bool
	curBlock    *nir.BasicBlock
	curWhere    string
	// ownsRelease 该字符串 release 实参携带的正是**变量绑定自己的**令牌
	// （而不是别名副本）。release→use 路径检查只对这类消费点生效。
	ownsRelease map[nir.Instruction]bool

	// 预扫描（字段搬出协议）
	vrDef    map[int]nir.Instruction // 结果 VR → 定义指令（字段搬出用）
	allDef   map[int]nir.Instruction // 结果 VR → 任意定义指令（字符串返回 ABI 检查）
	movedGet   map[int]bool            // StructGet 结果 VR：同块其后有字段置零（搬出）
	movedHosts map[string]bool          // 有字段被部分 move 的宿主变量（Drop 时不归属其它字段）
	zeroed   map[string]map[string]bool
	dropped  map[string]bool
}

// newFnLeak 建立单个函数的令牌模型（诊断与出口释放合成共用）。
func newFnLeak(m *nir.Module, fn *nir.Function, calleeVars map[string]bool, inherited func(string) bool) *fnLeak {
	a := &fnLeak{
		fn:         fn,
		m:          m,
		toks:       make(map[int]*leakTok),
		alias:      make(map[int]int),
		vrFrom:     make(map[int]string),
		vrName:     make(map[int]string),
		paramTok:   make(map[string]int),
		mutParams:  make(map[string]bool),
		calleeVars: calleeVars,
		inherited:  inherited,
		tokBlock:   make(map[int]*nir.BasicBlock),
		retainCredit: make(map[nir.Instruction]bool),
		callArgCopy:  make(map[nir.Instruction]map[int]bool),
		aliasTok:     make(map[nir.Instruction]int),
		bindBlock:    make(map[int]*nir.BasicBlock),
		synthetic:    make(map[int]bool),
		synthID:      -1 << 30,
		curDefs:      make(map[int]bool),
		loopHeaders:  make(map[*nir.BasicBlock]bool),
		ownsRelease:  make(map[nir.Instruction]bool),
	}
	a.collectParams()
	a.collectTokens(m)
	a.collectStringAliases()
	a.markLoopTokens()
	a.prescanFields()
	return a
}

func verifyFnLeakClosure(m *nir.Module, fn *nir.Function, calleeVars map[string]bool, inherited func(string) bool) []LeakViolation {
	a := newFnLeak(m, fn, calleeVars, inherited)
	return a.flowVerify()
}

func (a *fnLeak) collectParams() {
	for i, p := range a.fn.Params {
		if p.IsMut {
			a.mutParams[p.Name] = true
		}
		if !p.Owned || p.IsReadOnly || p.IsMut {
			continue
		}
		id := -(i + 1)
		a.toks[id] = &leakTok{origin: "param:" + p.Name, varOf: p.Name}
		a.paramTok[p.Name] = id
	}
}

// tokenResult 该指令是否产生拥有型令牌；region 标记作用域 arena 分配。
func tokenResult(m *nir.Module, fn *nir.Function, inst nir.Instruction, inherited func(string) bool) (vr *nir.VirtualRegister, region bool, origin string, ok bool) {
	switch x := inst.(type) {
	case *nir.ArrNewInst:
		return x.Result, x.RegionID > 0, "arr.new", x.Result != nil
	case *nir.ArrPopInst:
		// pop 把元素所有权交给调用方（05_内存管理 §… / 08_array §5）：
		// 元素类型拥有令牌时，结果是一个新令牌。
		if x.Result == nil {
			return nil, false, "", false
		}
		if nirTypeOwnsToken(m, x.ElemType) {
			return x.Result, false, "arr.pop", true
		}
		return nil, false, "", false
	case *nir.StrNewInst:
		// 新建字符串（rc=1，所有权归调用方）。
		return x.Result, false, "str.new", x.Result != nil
	case *nir.StrConcatInst:
		// 拼接产生新字符串引用（rc=1）。
		return x.Result, false, "str.concat", x.Result != nil
	case *nir.MapNewInst:
		return x.Result, false, "map.new", x.Result != nil
	case *nir.MapKeysInst:
		// keys()/values() 快照是**新建数组**（元素可能 retain）：所有权归
		// 调用方，必须被释放/转移（for-in 快照在循环退出释放）。
		return x.Result, false, "map.keys", x.Result != nil
	case *nir.MapValuesInst:
		return x.Result, false, "map.values", x.Result != nil
	case *nir.StructNewInst:
		// 编译器内部布局（错误元组 sret 缓冲等）由专门的打包/解包路径管理，
		// 不进入用户层令牌集合。
		if strings.HasPrefix(x.Name, "__") {
			return nil, false, "", false
		}
		return x.Result, x.RegionID > 0, "struct.new " + x.Name, x.Result != nil
	case *nir.CallInst:
		if x.Result == nil {
			return nil, false, "", false
		}
		// 字符串返回：ARC 契约要求被调方把一份**已持有的引用**交给调用方
		// （返回别名时翻译器在 return 前 retain），调用方负责 release/drop。
		if x.Func != "nsoar_string_retain" && x.Func != "nsoar_string_release" {
			// `string.toString` 是恒等转发（返回 self，不新增引用）→ 借用。
			if x.Func == "string.toString" {
				break
			}
			rt := x.RetType
			if callee := m.GetFunction(x.Func); callee != nil && callee.ReturnType != "" {
				rt = callee.ReturnType
			}
			if rt == "string" {
				// 只有翻译器标记「返回新引用」的调用才产生拥有型令牌。
				// 借用返回（net.Conn.Read、string.toString 等）没有所有权
				// 移交：绑定时翻译器会 retain → 绑定获得自己的别名令牌。
				if !x.StringFresh {
					break
				}
				return x.Result, false, "call " + x.Func, true
			}
		}
		// 错误元组（`!E` 调用的返回值）：被调方用 struct.new 分配一份独立
		// 本体，调用方取出 value/error 后必须 `nsoar_free_body` 回收。
		// 进入令牌集合后，任何漏回收路径都会被 L1 发现（本轮修掉的
		// 「每次 !E 调用泄漏 16B」正是被 __ 前缀豁免掩盖的）。
		{
			rt := x.RetType
			if callee := m.GetFunction(x.Func); callee != nil && callee.ReturnType != "" {
				rt = callee.ReturnType
			}
			if strings.HasPrefix(rt, "__tuple_") {
				return x.Result, false, "call " + x.Func, true
			}
		}
		if ownerFreshCtor(x.Func) {
			if ownerArenaCtor(x.Func) {
				return x.Result, true, x.Func, true
			}
			// 内联值结构体的克隆是**栈/槽内字节复制**（descriptor Inline），
			// 不分配独立堆本体 → 不是令牌（否则值结构体元素读取会被误报泄漏）。
			if ownerCloneCtor(x.Func) && len(x.Args) > 1 {
				if cd, ok := x.Args[1].(*nir.ConstDesc); ok && cd.Type != nil && cd.Type.Inline {
					return nil, false, "", false
				}
			}
			return x.Result, false, x.Func, true
		}
		// 区域继承函数：返回值本体在调用方 arena 帧里，随 region 回收——
		// 是 region 令牌，不要求逐值归宿（不能单独释放）。
		if inheritedEither(inherited, x.Func) {
			return x.Result, true, "call " + x.Func, true
		}
		// 用户/标准库函数返回拥有型值：调用结果对调用方是令牌。
		callee := m.GetFunction(x.Func)
		retType := x.RetType
		if callee != nil && callee.ReturnType != "" {
			retType = callee.ReturnType
		}
		if nirReturnOwnsToken(m, retType) {
			return x.Result, false, "call " + x.Func, true
		}
	case *nir.CallIndirectInst:
		// 函数值/闭包调用的返回值同样按调用约定归调用方所有（结果类型拥有
		// 令牌时）。漏掉会让 `f() ` 返回的数组/结构体永远无人释放。
		if x.Result != nil && x.RetType == "string" {
			return x.Result, false, "call_indirect_string", true
		}
		if x.Result != nil && strings.HasPrefix(x.RetType, "__tuple_") {
			return x.Result, false, "call_indirect", true
		}
		if x.Result != nil && nirReturnOwnsToken(m, x.RetType) {
			return x.Result, false, "call_indirect", true
		}
	case *nir.StateCallInst:
		if x.Result == nil {
			return nil, false, "", false
		}
		if x.RetType == "string" {
			// 字符串是 ARC 堆资源，不随 arena 帧移交 → 不是 region 令牌。
			return x.Result, false, "state_call_string " + x.Func, true
		}
		if strings.HasPrefix(x.RetType, "__tuple_") {
			return x.Result, false, "state_call " + x.Func, true
		}
		if !nirReturnOwnsToken(m, x.RetType) {
			return nil, false, "", false
		}
		if inheritedEither(inherited, x.Func) {
			return x.Result, true, "state_call " + x.Func, true
		}
		return x.Result, false, "state_call " + x.Func, true
	}
	return nil, false, "", false
}

// tokenIsArc 该令牌是否是引用计数对象（fn_ 闭包对象）。
func tokenIsArc(m *nir.Module, inst nir.Instruction) bool {
	switch x := inst.(type) {
	case *nir.CallInst:
		if x.Func == "nsoar_closure_new" {
			return true
		}
		rt := x.RetType
		if callee := m.GetFunction(x.Func); callee != nil && callee.ReturnType != "" {
			rt = callee.ReturnType
		}
		return strings.HasPrefix(rt, "fn_")
	case *nir.CallIndirectInst:
		return strings.HasPrefix(x.RetType, "fn_")
	case *nir.StateCallInst:
		return strings.HasPrefix(x.RetType, "fn_")
	}
	return false
}

// tokenIsString 该令牌是否是字符串 ARC 引用（字符串分配点）。
func tokenIsString(m *nir.Module, inst nir.Instruction) bool {
	switch x := inst.(type) {
	case *nir.StrNewInst, *nir.StrConcatInst:
		return true
	case *nir.CallInst:
		if x.Func == "nsoar_string_retain" || x.Func == "nsoar_string_release" {
			return false
		}
		rt := x.RetType
		if callee := m.GetFunction(x.Func); callee != nil && callee.ReturnType != "" {
			rt = callee.ReturnType
		}
		return rt == "string"
	case *nir.CallIndirectInst:
		return x.RetType == "string"
	case *nir.StateCallInst:
		return x.RetType == "string"
	}
	return false
}

func (a *fnLeak) collectTokens(m *nir.Module) {
	for _, b := range a.fn.Blocks {
		for _, inst := range b.Instrs {
			if vr, region, origin, ok := tokenResult(m, a.fn, inst, a.inherited); ok && vr != nil {
				isStr := tokenIsString(m, inst)
				a.toks[vr.ID] = &leakTok{origin: origin, region: region,
					arc: tokenIsArc(m, inst) || isStr, str: isStr}
				a.tokBlock[vr.ID] = b
			}
			switch x := inst.(type) {
			case *nir.PtrToIntInst:
				if x.Result != nil && x.Ptr != nil {
					if p, ok := x.Ptr.(*nir.VirtualRegister); ok && p != nil {
						a.alias[x.Result.ID] = p.ID
					}
				}
			case *nir.IntToPtrInst:
				if x.Result != nil {
					if p, ok := x.IntVal.(*nir.VirtualRegister); ok && p != nil {
						a.alias[x.Result.ID] = p.ID
					}
				}
			case *nir.BitcastInst:
				if x.Result != nil {
					if p, ok := x.Val.(*nir.VirtualRegister); ok && p != nil {
						a.alias[x.Result.ID] = p.ID
					}
				}
			case *nir.ValRefInst:
				if x.Result != nil && x.Name != "" {
					a.vrFrom[x.Result.ID] = x.Name
				}
			}
		}
	}
}

// ============================================================================
// 字符串别名引用预扫描（2026-11-27）
// ============================================================================
//
// 字符串是引用类型：赋值/传参/返回不转移所有权，翻译器在「别名进入新的
// 拥有者」处 emit nsoar_string_retain。S8 用保留指令的位置把引用分成两类：
//
//   - **复制**（副本）：retain 后紧跟的消费指令（绑定/存入宿主/返回/
//     拥有型实参）——新引用由新拥有者持有，源绑定**仍持有自己的引用**，
//     源令牌不逃逸、继续按 drop/release 计；
//   - **转移**：消费指令前没有对应 retain——源引用的所有权离开本函数
//     （fresh 临时值、显式 move），源令牌按消费处理。
//
// 绑定到变量的副本（`val s := obj.field` / `val y := x`）获得自己的别名
// 令牌：绑定持有恰好一份引用，作用域 drop 平衡它；释放后再用 → L2。
// 预扫描按块内指令顺序配对，结果与数据流迭代次数无关。
func valueVRID(v nir.Value) (int, bool) {
	if vr, ok := v.(*nir.VirtualRegister); ok && vr != nil {
		return vr.ID, true
	}
	return 0, false
}

// aliasVRID 沿 ptrtoint/inttoptr/bitcast 别名链解析到源 VR。
// retain 的配对必须穿过这些无损转换：错误元组的 value 槽是 i64，
// 字符串先 ptrtoint 再 struct.set；否则副本写入会被误判为转移。
func (a *fnLeak) aliasVRID(v nir.Value) (int, bool) {
	id, ok := valueVRID(v)
	if !ok {
		return 0, false
	}
	for depth := 0; depth < 8; depth++ {
		src, ok := a.alias[id]
		if !ok || src == id {
			break
		}
		id = src
	}
	return id, true
}

// stringAliasSink 该指令消费的字符串值（复制语义下由新拥有者持有）。
func stringAliasSink(inst nir.Instruction) (nir.Value, bool) {
	switch x := inst.(type) {
	case *nir.ValDeclInst:
		return x.Init, x.Init != nil
	case *nir.WriteInst:
		return x.Val, x.Val != nil
	case *nir.ArrPushInst:
		return x.Val, x.Val != nil
	case *nir.ArrSetInst:
		return x.Val, x.Val != nil
	case *nir.MapSetInst:
		// 键由运行时内部拷贝、不做 retain；值按 ARC 复制。
		return x.Val, x.Val != nil
	case *nir.TupleSetInst:
		return x.Val, x.Val != nil
	case *nir.GlobalStoreInst:
		return x.Val, x.Val != nil
	case *nir.StoreInst:
		return x.Val, x.Val != nil
	case *nir.StructSetInst:
		return x.Val, x.Val != nil
	case *nir.ReturnInst:
		return x.Val, x.Val != nil
	case *nir.StateReturnInst:
		return x.Val, x.Val != nil
	}
	return nil, false
}

func (a *fnLeak) collectStringAliases() {
	for _, b := range a.fn.Blocks {
		if b == nil {
			continue
		}
		pend := make(map[int]int)
		handle := func(inst nir.Instruction) {
			if inst == nil {
				return
			}
			// retain 指令：登记一份待配对的副本引用（不改变源令牌）。
			if c, ok := inst.(*nir.CallInst); ok && c != nil {
				if c.Func == "nsoar_string_retain" && len(c.Args) >= 1 {
					if id, ok := a.aliasVRID(c.Args[0]); ok {
						pend[id]++
					}
					return
				}
				// 拥有型字符串实参若在调用前被 retain → 调用持有副本，
				// 源绑定不受影响（转移与否由 ArgOwned 决定）。
				if len(c.ArgOwned) == len(c.Args) {
					copied := make(map[int]bool)
					for i, arg := range c.Args {
						if !c.ArgOwned[i] {
							continue
						}
						if id, ok := a.aliasVRID(arg); ok && pend[id] > 0 {
							pend[id]--
							copied[i] = true
						}
					}
					if len(copied) > 0 {
						a.callArgCopy[inst] = copied
					}
				}
				return
			}
			val, ok := stringAliasSink(inst)
			if !ok {
				return
			}
			id, ok := a.aliasVRID(val)
			if !ok || pend[id] == 0 {
				return
			}
			pend[id]--
			a.retainCredit[inst] = true
			// 绑定到新变量：该变量获得一份独立引用 → 合成别名令牌。
			var name string
			switch x := inst.(type) {
			case *nir.ValDeclInst:
				name = x.Name
			case *nir.WriteInst:
				name = x.Name
			}
			if name == "" {
				return
			}
			tok := a.synthID
			a.synthID++
			a.toks[tok] = &leakTok{origin: "alias:" + name, varOf: name, arc: true, str: true}
			a.tokBlock[tok] = b
			a.aliasTok[inst] = tok
			a.synthetic[tok] = true
		}
		for _, inst := range b.Instrs {
			handle(inst)
		}
		handle(b.Terminator)
	}
}


// ============================================================================
// 预扫描：字段搬出协议 + 变量/构造结果别名
// ============================================================================

// prescanFields 记录：
//   - vrDef：结果 VR → 定义指令（L5 的字段搬出检查用）；
//   - vrName：构造结果 VR → 绑定变量名（构造点 struct.set 的 Obj 往往是
//     分配 VR，而不是 `val_ref %var`；字段令牌必须记到变量名下才能在被
//     搬出时找回）；
//   - movedGet：同一块内「StructGet 后紧跟该字段置零」的读取 = 搬出协议；
//   - zeroed/dropped：字段搬出与显式释放的证据（L5 兜底）。
func (a *fnLeak) prescanFields() {
	a.vrDef = make(map[int]nir.Instruction)
	a.allDef = make(map[int]nir.Instruction)
	a.movedGet = make(map[int]bool)
	a.movedHosts = make(map[string]bool)
	a.zeroed = make(map[string]map[string]bool)
	a.dropped = make(map[string]bool)
	a.closureObjVR = make(map[int]bool)
	a.spawnObjVR = make(map[int]bool)
	a.usedVR = make(map[int]bool)
	for _, b := range a.fn.Blocks {
		for _, inst := range b.Instrs {
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
					a.allDef[vr.ID] = inst
				}
			}
			for _, u := range inst.Uses() {
				if vr, ok := u.(*nir.VirtualRegister); ok && vr != nil {
					a.usedVR[vr.ID] = true
				}
			}
			switch x := inst.(type) {
			case *nir.ValDeclInst:
				if vr, ok := x.Init.(*nir.VirtualRegister); ok && vr != nil && x.Name != "" {
					a.vrName[vr.ID] = x.Name
				}
			case *nir.WriteInst:
				if vr, ok := x.Val.(*nir.VirtualRegister); ok && vr != nil && x.Name != "" {
					a.vrName[vr.ID] = x.Name
				}
			case *nir.CallInst:
				if x.Func == "nsoar_closure_new" && x.Result != nil {
					a.closureObjVR[x.Result.ID] = true
				}
				if strings.HasPrefix(x.Func, "nsoar_task_spawn") {
					for _, arg := range x.Args {
						a.markClosureObjectChain(arg)
					}
				}
			}
			if g, ok := inst.(*nir.StructGetInst); ok && g.Result != nil {
				a.vrDef[g.Result.ID] = inst
			}
		}
		markUse := func(v nir.Value) {
			if vr, ok := v.(*nir.VirtualRegister); ok && vr != nil {
				a.usedVR[vr.ID] = true
			}
		}
		switch t := b.Terminator.(type) {
		case *nir.CondBranchInst:
			markUse(t.Cond)
		case *nir.ReturnInst:
			markUse(t.Val)
		case *nir.StateReturnInst:
			markUse(t.Val)
		}
	}
	for _, b := range a.fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.StructSetInst:
				if z, ok := x.Val.(*nir.ConstInt); ok && z.Val == 0 {
					for name := range a.varNamesOf(x.Obj) {
						if a.zeroed[name] == nil {
							a.zeroed[name] = make(map[string]bool)
						}
						a.zeroed[name][x.Field] = true
					}
				}
			case *nir.DropInst:
				if x.VarName != "" {
					a.dropped[x.VarName] = true
				}
			case *nir.CallInst:
				if dropPrimitive(x.Func) && len(x.Args) > 0 {
					for name := range a.varNamesOf(x.Args[0]) {
						a.dropped[name] = true
					}
				}
			}
		}
		// 同块内「get 之后该字段被置零」= 搬出。
		for i, inst := range b.Instrs {
			g, ok := inst.(*nir.StructGetInst)
			if !ok || g.Result == nil {
				continue
			}
			names := a.varNamesOf(g.Obj)
			if len(names) == 0 {
				continue
			}
			zeroIdx := -1
			for j := i + 1; j < len(b.Instrs); j++ {
				ss, ok := b.Instrs[j].(*nir.StructSetInst)
				if !ok || ss.Field != g.Field {
					continue
				}
				z, ok := ss.Val.(*nir.ConstInt)
				if !ok || z.Val != 0 {
					continue
				}
				hit := false
				for name := range a.varNamesOf(ss.Obj) {
					if names[name] {
						hit = true
						break
					}
				}
				if hit {
					zeroIdx = j
					break
				}
			}
			if zeroIdx < 0 {
				continue
			}
			// 同块同字段可能有多条 get（`p.prog.push(...)` 读接收者 + 随后
			// 把 p.prog 交给返回值；或 `r> b.items, b.items` 第一次搬移、
			// 第二次深拷贝）。搬出的是**结果直接交给拥有型槽位**的那条；
			// 没有这种消费时取最后一条（前面的 get 是借用，否则每次 push
			// 都会把数组令牌复活到 push 结果上 → 泄漏）。
			type fieldGet struct {
				idx int
				g   *nir.StructGetInst
			}
			var group []fieldGet
			for j := i; j < zeroIdx; j++ {
				g2, ok := b.Instrs[j].(*nir.StructGetInst)
				if !ok || g2.Result == nil || g2.Field != g.Field {
					continue
				}
				hit := false
				for name := range a.varNamesOf(g2.Obj) {
					if names[name] {
						hit = true
						break
					}
				}
				if hit {
					group = append(group, fieldGet{j, g2})
				}
			}
			if len(group) == 0 {
				continue
			}
			moved := group[len(group)-1].g
			for _, fg := range group {
				consumed := false
				for j := fg.idx + 1; j < zeroIdx; j++ {
					ts, ok := b.Instrs[j].(*nir.TupleSetInst)
					if !ok {
						continue
					}
					if v, ok := ts.Val.(*nir.VirtualRegister); ok && v.ID == fg.g.Result.ID {
						consumed = true
						break
					}
				}
				if consumed {
					moved = fg.g
					break
				}
			}
			a.movedGet[moved.Result.ID] = true
			for name := range a.varNamesOf(moved.Obj) {
				a.movedHosts[name] = true
			}
		}
	}
}

// dropPrimitive 运行期释放原语（实参 0 被消费）。
func dropPrimitive(name string) bool {
	switch name {
	case "nsoar_drop_desc", "nsoar_drop_desc_h",
		"nsoar_release_desc", "nsoar_release_desc_h",
		"nsoar_drop_array_h", "nsoar_free_body", "nsoar_static_free_handle",
		"nsoar_option_free", "nsoar_closure_release",
		"nsoar_shared_drop", "nsoar_chan_drop", "nsoar_drop":
		return true
	}
	return false
}

// ============================================================================
// 前向 must-liveness 数据流
//
// 状态 = 每个令牌的 {live, dead, ext} 位 + 变量绑定 + 宿主字段令牌表。
// 汇合点取并集：只要存在一条「分配后未被消费」的路径到出口 → 泄漏（L1）；
// 只要存在一条「已消费」的路径能被后续使用命中 → 悬垂（L2）。
// `ext` = 已交还调用方（mut 形参 out 语义）：不得再释放，但本地借用读取合法。
// ============================================================================

const (
	stLive uint8 = 1 // 可能存活
	stDead uint8 = 2 // 可能已消费（已移交/释放）
	stExt  uint8 = 4 // 已交还调用方（值仍可借用，不得再释放）
)

type flowState struct {
	bits   map[int]uint8
	must   map[int]bool // 必然存活：所有到达路径都已分配且未消费（汇合取交集）
	ready  bool         // must 已由某个前驱初始化（未就绪不参与交集）
	arc    map[int]int  // 引用计数令牌的 may 引用数（汇合取 max）
	// esc 令牌已「逃逸」：存入宿主 / 被 retain 复制 / 返回 / 交给拥有型形参。
	// 这些引用由宿主或调用方负责释放，出口泄漏检查不再追究该令牌
	// （汇合取并集：任一路径逃逸即豁免，保守避免误报）。
	esc    map[int]bool
	// leakMay 存在一条路径：字符串令牌仍有**本地义务**引用（存活且未转移）。
	// 汇合取并集；出口用它判 L1，避免 esc 并集把局部路径泄漏一起豁免。
	leakMay map[int]bool
	bind   map[string]map[int]bool
	bstat  map[string]map[int]uint8 // 变量绑定上的令牌状态（路径敏感：重绑后旧令牌不在该绑定里）
	vrStat map[int]map[int]uint8    // SSA 值携带的令牌状态（ValRef 读取时的绑定状态快照）
	field  map[string]map[string]map[int]bool
	vr     map[int]map[int]bool
	// cur 本**迭代**已定义的令牌（循环头重置）：用于识别 write 的值是
	// 本轮新算出的（旧绑定释放留下的 dead 位不属于它）。
	cur map[int]bool
	// relVar 令牌最近被哪些**变量绑定**的 release/drop 释放过。循环更新
	// 模式 `x = f(x)` 中，旧 x 的 release 与新一轮 x 的值共享静态令牌 id；
	// 写入同一变量 x 时据此跳过消费判定（其他使用点仍检查）。
	relVar map[int]map[string]bool
}

func newFlowState() *flowState {
	return &flowState{
		bits:   make(map[int]uint8),
		must:   make(map[int]bool),
		arc:    make(map[int]int),
		esc:     make(map[int]bool),
		leakMay: make(map[int]bool),
		bind:   make(map[string]map[int]bool),
		bstat:  make(map[string]map[int]uint8),
		vrStat: make(map[int]map[int]uint8),
		field:  make(map[string]map[string]map[int]bool),
		vr:     make(map[int]map[int]bool),
		cur:    make(map[int]bool),
		relVar: make(map[int]map[string]bool),
	}
}

func cloneSet(s map[int]bool) map[int]bool {
	if len(s) == 0 {
		return nil
	}
	out := make(map[int]bool, len(s))
	for k := range s {
		out[k] = true
	}
	return out
}

func cloneMapSets(s map[string]map[int]bool) map[string]map[int]bool {
	out := make(map[string]map[int]bool, len(s))
	for k, v := range s {
		out[k] = cloneSet(v)
	}
	return out
}

func (s *flowState) clone() *flowState {
	c := newFlowState()
	c.ready = s.ready
	for k, v := range s.bits {
		c.bits[k] = v
	}
	for k := range s.must {
		c.must[k] = true
	}
	for k, v := range s.arc {
		c.arc[k] = v
	}
	for k := range s.esc {
		c.esc[k] = true
	}
	for k := range s.leakMay {
		c.leakMay[k] = true
	}
	for k, v := range s.bind {
		c.bind[k] = cloneSet(v)
	}
	for k, v := range s.bstat {
		m := make(map[int]uint8, len(v))
		for t, b := range v {
			m[t] = b
		}
		c.bstat[k] = m
	}
	for k, v := range s.vrStat {
		m := make(map[int]uint8, len(v))
		for t, b := range v {
			m[t] = b
		}
		c.vrStat[k] = m
	}
	for k, fs := range s.field {
		m := make(map[string]map[int]bool, len(fs))
		for f, toks := range fs {
			m[f] = cloneSet(toks)
		}
		c.field[k] = m
	}
	for k, v := range s.vr {
		c.vr[k] = cloneSet(v)
	}
	for k, names := range s.relVar {
		m := make(map[string]bool, len(names))
		for n := range names {
			m[n] = true
		}
		c.relVar[k] = m
	}
	for k := range s.cur {
		c.cur[k] = true
	}
	return c
}

// mergeFlow 并集汇合；返回是否有变化。
func mergeFlow(dst, src *flowState) bool {
	changed := false
	// 必然存活（must）：各前驱交集。首个就绪前驱直接拷贝（TOP 未就绪的
	// 前驱不参与——它可能还没收到自己的入口状态）。
	if src.ready {
		if !dst.ready {
			dst.must = cloneSet(src.must)
			dst.ready = true
			changed = true
		} else {
			for t := range dst.must {
				if !src.must[t] {
					delete(dst.must, t)
					changed = true
				}
			}
		}
	}
	for t, b := range src.bits {
		if dst.bits[t]|b != dst.bits[t] {
			dst.bits[t] |= b
			changed = true
		}
	}
	for t, n := range src.arc {
		if n > dst.arc[t] {
			dst.arc[t] = n
			changed = true
		}
	}
	for t := range src.leakMay {
		if !dst.leakMay[t] {
			dst.leakMay[t] = true
			changed = true
		}
	}
	for t := range src.esc {
		if !dst.esc[t] {
			dst.esc[t] = true
			changed = true
		}
	}
	unionInto := func(dst map[string]map[int]bool, src map[string]map[int]bool) bool {
		ch := false
		for k, toks := range src {
			if len(toks) == 0 {
				continue // 空集合与缺失等价；写入 nil 会破坏不动点判定
			}
			if dst[k] == nil {
				dst[k] = cloneSet(toks)
				ch = true
				continue
			}
			for t := range toks {
				if !dst[k][t] {
					dst[k][t] = true
					ch = true
				}
			}
		}
		return ch
	}
	if unionInto(dst.bind, src.bind) {
		changed = true
	}
	// 绑定状态按路径取并集（live|dead 同时出现 = 某些路径已失效）。
	for name, bs := range src.bstat {
		if len(bs) == 0 {
			continue
		}
		if dst.bstat[name] == nil {
			dst.bstat[name] = make(map[int]uint8, len(bs))
		}
		for t, b := range bs {
			if dst.bstat[name][t]|b != dst.bstat[name][t] {
				dst.bstat[name][t] |= b
				changed = true
			}
		}
	}
	for vr, bs := range src.vrStat {
		if len(bs) == 0 {
			continue
		}
		if dst.vrStat[vr] == nil {
			dst.vrStat[vr] = make(map[int]uint8, len(bs))
		}
		for t, b := range bs {
			if dst.vrStat[vr][t]|b != dst.vrStat[vr][t] {
				dst.vrStat[vr][t] |= b
				changed = true
			}
		}
	}
	for name, fs := range src.field {
		if len(fs) == 0 {
			continue
		}
		if dst.field[name] == nil {
			dst.field[name] = make(map[string]map[int]bool, len(fs))
		}
		if unionInto(dst.field[name], fs) {
			changed = true
		}
	}
	for vr, toks := range src.vr {
		if len(toks) == 0 {
			continue
		}
		if dst.vr[vr] == nil {
			dst.vr[vr] = cloneSet(toks)
			changed = true
			continue
		}
		for t := range toks {
			if !dst.vr[vr][t] {
				dst.vr[vr][t] = true
				changed = true
			}
		}
	}
	for k := range src.cur {
		if !dst.cur[k] {
			dst.cur[k] = true
			changed = true
		}
	}
	for t, names := range src.relVar {
		if len(names) == 0 {
			continue
		}
		if dst.relVar[t] == nil {
			dst.relVar[t] = make(map[string]bool, len(names))
		}
		for n := range names {
			if !dst.relVar[t][n] {
				dst.relVar[t][n] = true
				changed = true
			}
		}
	}
	return changed
}

func (s *flowState) live(t int) bool { return s.bits[t]&stLive != 0 }
func (s *flowState) dead(t int) bool { return s.bits[t]&stDead != 0 }
func (s *flowState) ext(t int) bool  { return s.bits[t]&stExt != 0 }

// revive 分配 / 字段搬出：令牌重新归值所有（清空 dead/ext）。
func (s *flowState) revive(t int) {
	s.bits[t] = stLive
	s.must[t] = true
	for _, bs := range s.bstat {
		if _, ok := bs[t]; ok {
			bs[t] = stLive
		}
	}
}

// kill 消费：从可能存活集合移除，加入可能已消费集合。
func (s *flowState) kill(t int) { s.bits[t] = (s.bits[t] &^ (stLive | stExt)) | stDead }

func (s *flowState) setField(name, field string, toks map[int]bool) {
	if s.field[name] == nil {
		s.field[name] = make(map[string]map[int]bool)
	}
	s.field[name][field] = cloneSet(toks)
}

// leakRec 诊断收集（fixpoint 阶段传 nil：只传播状态，不报错）。
type leakRec struct {
	a    *fnLeak
	out  []LeakViolation
	seen map[string]bool
}

func (r *leakRec) add(kind, varName, reason, key string) {
	if r == nil {
		return
	}
	k := kind + "|" + key
	if r.seen[k] {
		return
	}
	r.seen[k] = true
	r.out = append(r.out, LeakViolation{Func: r.a.fn.Name, File: r.a.fn.File,
		Kind: kind, Var: varName, Reason: reason})
}

// computeFlow 前向 may-live/may-dead 数据流求不动点，返回每个块的入口状态
// 与可达性（诊断与出口释放合成共用同一份状态）。
func (a *fnLeak) computeFlow() (map[*nir.BasicBlock]*flowState, map[*nir.BasicBlock]bool) {
	succs := a.successors()
	reach := a.reachableBlocks(succs)
	inStates := make(map[*nir.BasicBlock]*flowState, len(a.fn.Blocks))
	if len(a.fn.Blocks) == 0 || !reach[a.fn.Blocks[0]] {
		return inStates, reach
	}
	for _, b := range a.fn.Blocks {
		inStates[b] = newFlowState()
	}
	init := newFlowState()
	for name, tok := range a.paramTok {
		init.revive(tok)
		init.bind[name] = map[int]bool{tok: true}
		init.bstat[name] = map[int]uint8{tok: stLive}
	}
	inStates[a.fn.Blocks[0]] = init
	init.ready = true

	queue := make([]*nir.BasicBlock, 0, len(a.fn.Blocks))
	inQueue := make(map[*nir.BasicBlock]bool, len(a.fn.Blocks))
	for _, b := range a.fn.Blocks {
		if reach[b] {
			queue = append(queue, b)
			inQueue[b] = true
		}
	}
	for len(queue) > 0 {
		b := queue[0]
		queue = queue[1:]
		inQueue[b] = false
		st := inStates[b].clone()
		a.transferBlock(st, b, nil)
		for _, s := range succs[b] {
			if s == nil || inStates[s] == nil {
				continue
			}
			if mergeFlow(inStates[s], st) && !inQueue[s] {
				queue = append(queue, s)
				inQueue[s] = true
			}
		}
	}
	return inStates, reach
}

func (a *fnLeak) flowVerify() []LeakViolation {
	inStates, reach := a.computeFlow()

	r := &leakRec{a: a, seen: make(map[string]bool)}
	for _, b := range a.fn.Blocks {
		if !reach[b] {
			continue
		}
		st := inStates[b].clone()
		a.transferBlock(st, b, r)
	}
	a.checkReleaseUseReachability(r)
	a.checkFieldReleaseUseReachability(r)
	return r.out
}

// checkReleaseUseReachability 在**循环内**做一条路径敏感的兜底检查：
// release/drop 某变量后，若存在一条不经过该变量重绑的路径仍读取它，
// 就是确定的悬垂（不依赖汇合状态里的 must-dead 近似）。
//
// 这补上「同一循环里一条分支 release、另一条分支/汇合处 use」的缺口：
// 数据流在汇合处只有 live|dead，为避免迭代混淆会跳过 L2；这里直接沿
// CFG 找路径（遇到写该变量的指令即认为重绑、停止该路径）。
func (a *fnLeak) checkReleaseUseReachability(r *leakRec) {
	if r == nil {
		return
	}
	succs := a.successors()
	// 循环成员：存在头 h 使 h 可达 b 且 b 可回头 h。
	reaches := func(start, target *nir.BasicBlock) bool {
		seen := map[*nir.BasicBlock]bool{}
		work := []*nir.BasicBlock{start}
		for len(work) > 0 {
			b := work[len(work)-1]
			work = work[:len(work)-1]
			if b == nil || seen[b] {
				continue
			}
			if b == target {
				return true
			}
			seen[b] = true
			work = append(work, succs[b]...)
		}
		return false
	}
	inLoop := func(b *nir.BasicBlock) bool {
		for h := range a.loopHeaders {
			if reaches(h, b) && reaches(b, h) {
				return true
			}
		}
		return false
	}
	readsName := func(inst nir.Instruction, name string) bool {
		if vr, ok := inst.(*nir.ValRefInst); ok && vr != nil && vr.Name == name {
			return true
		}
		if d, ok := inst.(*nir.DropInst); ok && d != nil && d.VarName == name {
			return true
		}
		for _, u := range inst.Uses() {
			switch v := u.(type) {
			case *nir.VarRef:
				if v.Name == name {
					return true
				}
			case *nir.VirtualRegister:
				// 字段搬出的值已不属于宿主绑定：使用搬出的字段值不是
				// 「读取被 drop 的宿主」。穿透 ptrtoint/bitcast 别名链。
				if v == nil {
					continue
				}
				if a.movedGet[v.ID] {
					continue
				}
				if a.varNamesOf(v)[name] {
					return true
				}
			}
		}
		return false
	}
	for _, b := range a.fn.Blocks {
		if b == nil || !inLoop(b) {
			continue
		}
		for i, inst := range b.Instrs {
			var names map[string]bool
			switch x := inst.(type) {
			case *nir.CallInst:
				if (x.Func == "nsoar_string_release" || x.Func == "nsoar_closure_release") && len(x.Args) > 0 {
					// 只检查消费变量自己引用的 release；别名副本的释放
					// 不影响绑定的生命周期。
					if !a.ownsRelease[inst] {
						continue
					}
					// 字段视图的 release（drop_desc(StructGet host.f) 路径）
					// 只消费字段值，宿主变量本身仍有效 → 交给字段检查器。
					if vr, ok := x.Args[0].(*nir.VirtualRegister); ok && vr != nil {
						if g, isGet := a.vrDef[vr.ID].(*nir.StructGetInst); isGet && g != nil {
							continue
						}
					}
					names = a.varNamesOf(x.Args[0])
					if ref, ok := x.Args[0].(*nir.VarRef); ok && ref != nil && ref.Name != "" {
						if names == nil {
							names = make(map[string]bool)
						}
						names[ref.Name] = true
					}
				}
			}
			for name := range names {
				type pos struct {
					b *nir.BasicBlock
					i int
				}
				seen := map[pos]bool{}
				work := []pos{{b, i + 1}}
				steps := 0
				for len(work) > 0 && steps < 20000 {
					steps++
					p := work[len(work)-1]
					work = work[:len(work)-1]
					if p.b == nil || seen[p] {
						continue
					}
					seen[p] = true
					if p.i >= len(p.b.Instrs) {
						t := p.b.Terminator
						if t != nil && readsName(t, name) {
							r.add("L2", name,
								fmt.Sprintf("释放后仍读取该变量（悬垂风险）：变量 %s [消费点 %s，读取 %s]", name, inst.String(), func() string { if p.i < len(p.b.Instrs) { return p.b.Instrs[p.i].String() }; if p.b.Terminator != nil { return p.b.Terminator.String() }; return "?" }()),
								fmt.Sprintf("relread:%s:%d", name, p.b.ID))
							continue
						}
						for _, s := range succs[p.b] {
							if s != nil {
								work = append(work, pos{s, 0})
							}
						}
						continue
					}
					next := p.b.Instrs[p.i]
					if w, ok := next.(*nir.WriteInst); ok && w.Name == name {
						continue // 重绑：该路径上的后续读取是新值
					}
					if vd, ok := next.(*nir.ValDeclInst); ok && vd.Name == name {
						continue // 遮蔽/新声明
					}
					// 值结构体整体重绑的翻译形态是「drop 旧值 + 逐字段
					// struct.set」；对同名宿主的字段写入视为重绑边界。
					if ss, ok := next.(*nir.StructSetInst); ok {
						sameHost := false
						for n := range a.varNamesOf(ss.Obj) {
							if n == name {
								sameHost = true
								break
							}
						}
						if sameHost {
							continue
						}
					}
					// 下一轮 `val key := ...` 的 retain 发生在 ValDecl 之前：
					// 它读的是新值，不是已释放的旧绑定 → 该路径到此为止。
					if isNewBindingRetain(p.b, p.i, next, name) {
						continue
					}
					if readsName(next, name) {
						r.add("L2", name,
							fmt.Sprintf("释放后仍读取该变量（悬垂风险）：变量 %s [消费点 %s，读取 %s]", name, inst.String(), func() string { if p.i < len(p.b.Instrs) { return p.b.Instrs[p.i].String() }; if p.b.Terminator != nil { return p.b.Terminator.String() }; return "?" }()),
							fmt.Sprintf("relread:%s:%d", name, p.b.ID))
						continue
					}
					work = append(work, pos{p.b, p.i + 1})
				}
			}
		}
	}
}

// successors 控制流后继（循环回边也在其中）。
func (a *fnLeak) successors() map[*nir.BasicBlock][]*nir.BasicBlock {
	out := make(map[*nir.BasicBlock][]*nir.BasicBlock, len(a.fn.Blocks))
	for _, b := range a.fn.Blocks {
		switch t := b.Terminator.(type) {
		case *nir.BranchInst:
			if t.Target != nil {
				out[b] = []*nir.BasicBlock{t.Target}
			}
		case *nir.CondBranchInst:
			if t.ThenBlock != nil {
				out[b] = append(out[b], t.ThenBlock)
			}
			if t.ElseBlock != nil {
				out[b] = append(out[b], t.ElseBlock)
			}
		}
	}
	return out
}

func (a *fnLeak) reachableBlocks(succs map[*nir.BasicBlock][]*nir.BasicBlock) map[*nir.BasicBlock]bool {
	reach := map[*nir.BasicBlock]bool{}
	if len(a.fn.Blocks) == 0 {
		return reach
	}
	work := []*nir.BasicBlock{a.fn.Blocks[0]}
	reach[a.fn.Blocks[0]] = true
	for len(work) > 0 {
		b := work[len(work)-1]
		work = work[:len(work)-1]
		for _, s := range succs[b] {
			if s != nil && !reach[s] {
				reach[s] = true
				work = append(work, s)
			}
		}
	}
	return reach
}

func (a *fnLeak) isRegionTok(t int) bool {
	lt := a.toks[t]
	return lt != nil && lt.region
}

// tokenOfValue 值当前携带的令牌集合（经 SSA 结果 / 变量绑定 / 别名传播）。
func (a *fnLeak) tokenOfValue(st *flowState, v nir.Value) map[int]bool {
	switch x := v.(type) {
	case *nir.VirtualRegister:
		if x == nil {
			return nil
		}
		if toks, ok := st.vr[x.ID]; ok {
			return toks
		}
		if _, ok := a.toks[x.ID]; ok {
			return map[int]bool{x.ID: true}
		}
		if src, ok := a.alias[x.ID]; ok {
			return a.tokenOfValue(st, &nir.VirtualRegister{ID: src})
		}
		return nil
	case *nir.VarRef:
		out := cloneSet(st.bind[x.Name])
		if id, ok := a.paramTok[x.Name]; ok {
			if out == nil {
				out = make(map[int]bool)
			}
			out[id] = true
		}
		return out
	}
	return nil
}

func (a *fnLeak) bindsOf(st *flowState, name string) map[int]bool {
	return a.tokenOfValue(st, &nir.VarRef{Name: name})
}

// killTokens 消费一组令牌。已交还调用方（ext）的令牌再释放 = 双重释放。
// isClosureObject 该值是否是闭包对象本体（nsoar_closure_new 结果，经别名）。
func (a *fnLeak) isClosureObject(v nir.Value) bool {
	for depth := 0; depth < 8; depth++ {
		vr, ok := v.(*nir.VirtualRegister)
		if !ok || vr == nil {
			return false
		}
		if a.closureObjVR[vr.ID] {
			return true
		}
		src, ok := a.alias[vr.ID]
		if !ok {
			return false
		}
		v = &nir.VirtualRegister{ID: src}
	}
	return false
}

// markClosureObjectChain 把实参别名链上的闭包对象标记为 spawn 任务闭包。
func (a *fnLeak) markClosureObjectChain(v nir.Value) {
	for depth := 0; depth < 8; depth++ {
		vr, ok := v.(*nir.VirtualRegister)
		if !ok || vr == nil {
			return
		}
		if a.closureObjVR[vr.ID] {
			a.spawnObjVR[vr.ID] = true
		}
		src, ok := a.alias[vr.ID]
		if !ok {
			return
		}
		v = &nir.VirtualRegister{ID: src}
	}
}

// isSpawnObject 该值是否是 spawn 任务闭包对象。
func (a *fnLeak) isSpawnObject(v nir.Value) bool {
	for depth := 0; depth < 8; depth++ {
		vr, ok := v.(*nir.VirtualRegister)
		if !ok || vr == nil {
			return false
		}
		if a.spawnObjVR[vr.ID] {
			return true
		}
		src, ok := a.alias[vr.ID]
		if !ok {
			return false
		}
		v = &nir.VirtualRegister{ID: src}
	}
	return false
}

// captureStore 闭包对象槽位写入。捕获是**函数期借用**（05_内存管理 §7）：
// 不消费被捕获值的令牌。唯一例外是翻译器为 arena 捕获物化的独立堆副本
// （clone 构造）：它归闭包对象所有、由闭包 drop 函数释放 → 在此消费。
func (a *fnLeak) captureStore(st *flowState, val nir.Value, spawn bool, r *leakRec) {
	if spawn {
		// spawn 捕获的字符串实参所有权移交任务闭包（spawn_drop 释放）。
		a.escapeStringToks(st, a.tokenOfValue(st, val))
	}
	owned := make(map[int]bool)
	for t := range a.tokenOfValue(st, val) {
		lt := a.toks[t]
		if lt == nil {
			continue
		}
		if spawn {
			// spawn 任务闭包：捕获的实参在 spawn 点已**移交任务**，闭包槽
			// 持有其唯一所有权（任务结束由 spawn_drop 释放）→ 捕获即消费。
			owned[t] = true
			continue
		}
		// 普通闭包捕获：只有闭包对象持有的一份引用（独立克隆 / ARC retain）
		// 在捕获点消费；借用捕获不消费源令牌。
		if lt.arc || strings.HasPrefix(lt.origin, "nsoar_clone") {
			owned[t] = true
		}
	}
	a.killTokens(st, owned, r)
}

// escapeStringToks 字符串令牌逃逸：引用由宿主/调用方持有，出口不再追究。
func (a *fnLeak) escapeStringToks(st *flowState, toks map[int]bool) {
	for t := range toks {
		if lt := a.toks[t]; lt != nil && lt.str {
			st.esc[t] = true
			delete(st.leakMay, t)
		}
	}
}


// killNonString 消费非字符串令牌；字符串令牌已按「逃逸」处理（宿主持有）。
func (a *fnLeak) killNonString(st *flowState, toks map[int]bool, r *leakRec) {
	rest := make(map[int]bool)
	for t := range toks {
		if lt := a.toks[t]; lt != nil && lt.str {
			continue
		}
		rest[t] = true
	}
	if len(rest) > 0 {
		a.killTokens(st, rest, r)
	}
}

// killStringToks 转移语义下消费字符串令牌：本地引用随 transfer 离开，出口
// 不再把它当成本地义务。副本（retain）路径不调用。
func (a *fnLeak) killStringToks(st *flowState, toks map[int]bool, r *leakRec) {
	rest := make(map[int]bool)
	for t := range toks {
		if lt := a.toks[t]; lt != nil && lt.str {
			rest[t] = true
		}
	}
	if len(rest) > 0 {
		a.killTokens(st, rest, r)
	}
}

func (a *fnLeak) killTokens(st *flowState, toks map[int]bool, r *leakRec) {
	for t := range toks {
		if a.isRegionTok(t) {
			continue
		}
		if lt := a.toks[t]; lt != nil && lt.arc {
			if lt.str {
				// 字符串：释放一份引用；减到 0 即 dead。字符串别名可能来自
				// 未知宿主（未建模的 retain），计数到 0 后再 release 不报 L2
				//（只做泄漏方向，避免跨字段/跨函数的误报）。
				if st.arc[t] > 0 {
					st.arc[t]--
				} else if r != nil && !st.esc[t] && !lt.loopAlloc {
					// 循环环上分配的令牌（loopAlloc）：arc 归零后跨迭代残留，
					// 下一轮数据流迭代重跑时 arc 仍为 0，再 kill 会误报双重释放
					// （D438）。循环内令牌每轮重新分配（cur 在循环头重置），
					// 跨迭代的 arc 残留不是真实双重释放。
					r.add("L2", a.varNameOfTok(t),
						fmt.Sprintf("字符串引用计数已归零后再次释放（双重释放）：来源 %s", lt.origin),
						fmt.Sprintf("arcdrop:%d", t))
				}
				if st.arc[t] == 0 {
					st.bits[t] = (st.bits[t] &^ (stLive | stExt)) | stDead
					delete(st.leakMay, t)
					delete(st.must, t)
					a.killBindings(st, t)
				}
				continue
			}
			// 引用计数：释放一份引用。计数归零后再释放/使用 = 悬垂。
			if st.arc[t] > 0 {
				st.arc[t]--
			} else if r != nil {
				r.add("L2", a.varNameOfTok(t),
					fmt.Sprintf("闭包对象引用计数已归零后再次释放：来源 %s [%s]", lt.origin, a.curWhere),
					fmt.Sprintf("arcdrop:%d", t))
			}
			if st.arc[t] == 0 {
				st.bits[t] |= stDead
				delete(st.must, t)
				a.killBindings(st, t)
			}
			continue
		}
		if r != nil && st.ext(t) {
			r.add("L2", a.varNameOfTok(t),
				"已交还调用方的值被再次释放（双重释放）",
				fmt.Sprintf("extdouble:%d", t))
		}
		st.kill(t)
		delete(st.must, t)
		a.killBindings(st, t)
	}
}

// killBindings 令牌失效时，把它在**每条变量绑定**上的状态标为 dead。
// 绑定状态是路径敏感的：某条路径重绑该变量后，旧令牌不再属于该绑定，
// 另一条路径上的仍有效绑定不会被误判为「消费后再用」。
func (a *fnLeak) killBindings(st *flowState, t int) {
	mark := func(bs map[int]uint8) {
		if _, ok := bs[t]; ok {
			bs[t] = (bs[t] &^ stLive) | stDead
		}
	}
	for _, bs := range st.bstat {
		mark(bs)
	}
	for _, bs := range st.vrStat {
		mark(bs)
	}
}

// isNewBindingRetain 该指令是否是「即将重绑同名变量」的 retain：
// `retain(v); val name := v` / `retain(v); write name, v`。这类 retain 读的
// 是新值，不是已释放的旧绑定。
func isNewBindingRetain(b *nir.BasicBlock, idx int, inst nir.Instruction, name string) bool {
	c, ok := inst.(*nir.CallInst)
	if !ok || c.Func != "nsoar_string_retain" || len(c.Args) != 1 {
		return false
	}
	v := c.Args[0]
	for j := idx + 1; j < len(b.Instrs); j++ {
		switch x := b.Instrs[j].(type) {
		case *nir.ValDeclInst:
			if x.Name == name {
				return x.Init == v
			}
		case *nir.WriteInst:
			if x.Name == name {
				return x.Val == v
			}
		}
	}
	return false
}

// checkFieldReleaseUseReachability 宿主字段的「释放后再用」路径检查。
//
// 字段覆盖/部分 move 的翻译模式是：StructGet(host, f) → drop_desc（释放旧
// 字段值）→ StructSet(host, f, 新值)。旧字段值在 drop 后失效。若在重新
// 赋值之前（或在没有重新赋值的路径上）仍读取同一宿主的同一字段，就是悬垂。
// 字段读是借用视图，不一定有令牌（普通 StructGet 不建所有权令牌），因此
// 这里像 release→use 一样沿 CFG 找路径，不依赖令牌汇合状态。
func (a *fnLeak) checkFieldReleaseUseReachability(r *leakRec) {
	if r == nil {
		return
	}
	succs := a.successors()
	// 取得被 drop 的字段读取（drop_desc/release_desc 的实参）。
	dropGet := func(inst nir.Instruction) *nir.StructGetInst {
		c, ok := inst.(*nir.CallInst)
		if !ok || !dropPrimitive(c.Func) || len(c.Args) == 0 {
			return nil
		}
		if g, ok := c.Args[0].(*nir.StructGetInst); ok {
			return g
		}
		if vr, ok := c.Args[0].(*nir.VirtualRegister); ok && vr != nil {
			if g, ok := a.vrDef[vr.ID].(*nir.StructGetInst); ok {
				return g
			}
		}
		return nil
	}
	namesIntersect := func(a1, a2 map[string]bool) bool {
		for n := range a1 {
			if a2[n] {
				return true
			}
		}
		return false
	}
	for _, b := range a.fn.Blocks {
		if b == nil {
			continue
		}
		for i, inst := range b.Instrs {
			g := dropGet(inst)
			if g == nil || g.Result == nil {
				continue
			}
			hosts := a.varNamesOf(g.Obj)
			if len(hosts) == 0 {
				continue
			}
			field := g.Field
			type pos struct {
				b *nir.BasicBlock
				i int
			}
			seen := map[pos]bool{}
			work := []pos{{b, i + 1}}
			steps := 0
			for len(work) > 0 && steps < 20000 {
				steps++
				p := work[len(work)-1]
				work = work[:len(work)-1]
				if p.b == nil || seen[p] {
					continue
				}
				seen[p] = true
				if p.i >= len(p.b.Instrs) {
					for _, s := range succs[p.b] {
						if s != nil {
							work = append(work, pos{s, 0})
						}
					}
					continue
				}
				next := p.b.Instrs[p.i]
				// 同一字段重新赋值：该路径后续读取是新值。
				if ss, ok := next.(*nir.StructSetInst); ok && ss.Field == field &&
					namesIntersect(a.varNamesOf(ss.Obj), hosts) {
					continue
				}
				// 宿主本身被 drop：字段生命周期结束；宿主令牌的 L2 负责。
				if d, ok := next.(*nir.DropInst); ok && d.VarName != "" && hosts[d.VarName] {
					continue
				}
				// 释放后读取同一字段（且读取结果被真实使用）→ 悬垂。
				if get, ok := next.(*nir.StructGetInst); ok && get.Field == field &&
					get.Result != nil && a.usedVR[get.Result.ID] &&
					namesIntersect(a.varNamesOf(get.Obj), hosts) {
					r.add("L2", field,
						fmt.Sprintf("宿主字段释放后仍读取该字段（悬垂风险）：字段 %s", field),
						fmt.Sprintf("fieldread:%s:%d", field, p.b.ID))
					continue
				}
				work = append(work, pos{p.b, p.i + 1})
			}
		}
	}
}

// checkDropUse 变量作用域结束的 drop 检查。
//
// 与 checkBindUse 的区别：drop 是编译器在块结束时插入的**清理**，drop 一个
// 在本迭代内定义、且已被消费（拼接/转移）的令牌是合法的 no-op——不能算
// 「消费后再次使用」。
//
// 触发场景（D438）：循环体内分支里声明的局部字符串
//
//	if c { val e := f(); out = out + e }   // e 拼接消费后块结束 drop
//
// 每轮 e 是新令牌；但回边汇合会把上一轮 e 的 drop 后 dead 位带到本轮状态，
// drop 时误报 L2。循环环上分配的令牌（lt.loopAlloc）在这里放行——它们每轮
// 重新分配、本轮消费、本轮 drop。真正的「消费后再读」由 checkBindUse
// （读操作路径）判定。
func (a *fnLeak) checkDropUse(st *flowState, name, where string, r *leakRec) {
	if r == nil {
		return
	}
	for t, b := range st.bstat[name] {
		lt := a.toks[t]
		if lt == nil || lt.region || (lt.str && st.esc[t]) {
			continue
		}
		if lt.loopAlloc {
			continue
		}
		if b&stDead != 0 && (!lt.arc || st.arc[t] == 0) {
			vn := a.varNameOfTok(t)
			r.add("L2", name,
				fmt.Sprintf("令牌在消费后被再次使用（悬垂风险）：来源 %s#%d（变量 %s）[%s]", lt.origin, t, vn, where),
				fmt.Sprintf("drop:%s:%d", name, t))
		}
	}
}

// checkBindUse 变量读取：只看该变量**当前绑定**上的令牌状态（路径敏感）。
func (a *fnLeak) checkBindUse(st *flowState, name, where string, r *leakRec) {
	if r == nil {
		return
	}
	for t, b := range st.bstat[name] {
		lt := a.toks[t]
		if lt == nil || lt.region || (lt.str && st.esc[t]) {
			continue
		}
		if b&stDead != 0 && (!lt.arc || st.arc[t] == 0) {
			// 循环体内定义的令牌：静态 id 跨迭代复用，上一轮的 release 会在
			// 汇合状态里留下 dead 位。只有**所有路径都 dead**（must-dead）
			// 才是确定的消费后再用；live|dead 同时存在时是迭代身份混淆，
			// 交给迭代模型/运行时回归覆盖。
			if lt.loopAlloc && b&stLive != 0 {
				continue
			}
			vn := a.varNameOfTok(t)
			r.add("L2", name,
				fmt.Sprintf("令牌在消费后被再次使用（悬垂风险）：来源 %s#%d（变量 %s）[%s]", lt.origin, t, vn, where),
				fmt.Sprintf("bind:%s:%d", name, t))
		}
	}
}

// checkUseOperand 操作数使用检查：VR 值优先用其携带的令牌状态快照
// （ValRef 读取时的路径敏感绑定状态）；没有快照时退回全局状态。
func (a *fnLeak) checkUseOperand(st *flowState, v nir.Value, where string, r *leakRec) {
	if r == nil || v == nil {
		return
	}
	if ref, ok := v.(*nir.VarRef); ok && ref != nil {
		// 变量引用：按路径敏感的绑定状态检查（与 ValRef 一致）。
		a.checkBindUse(st, ref.Name, where, r)
		return
	}
	toks := a.tokenOfValue(st, v)
	vrID := -1
	if vr, ok := v.(*nir.VirtualRegister); ok && vr != nil {
		vrID = vr.ID
	}
	for t := range toks {
		lt := a.toks[t]
		if lt == nil || lt.region || (lt.str && st.esc[t]) {
			continue
		}
		dead := st.dead(t)
		if vrID >= 0 {
			if bs, ok := st.vrStat[vrID][t]; ok {
				dead = bs&stDead != 0
			}
		}
		if dead && (!lt.arc || st.arc[t] == 0) {
			// 循环令牌的迭代身份混淆：live|dead 同时存在时不做 L2 判定
			// （must-dead 才是确定的消费后再用）。
			if lt.loopAlloc {
				if st.live(t) {
					continue
				}
				if vrID >= 0 {
					if bs, ok := st.vrStat[vrID][t]; ok && bs&stLive != 0 {
						continue
					}
				}
			}
			name := a.varNameOfTok(t)
			r.add("L2", name,
				fmt.Sprintf("令牌在消费后被再次使用（悬垂风险）：来源 %s#%d（变量 %s）[%s]", lt.origin, t, name, where),
				fmt.Sprintf("use:%d", t))
		}
	}
}

// checkUse 借用使用：令牌在任一路径上已消费 → 悬垂风险（L2）。
func (a *fnLeak) checkUse(st *flowState, toks map[int]bool, where string, r *leakRec) {
	if r == nil {
		return
	}
	for t := range toks {
		lt := a.toks[t]
		if lt == nil || lt.region || (lt.str && st.esc[t]) {
			continue
		}
		if st.dead(t) && (!lt.arc || st.arc[t] == 0) {
			if lt.loopAlloc && st.live(t) {
				continue // 迭代身份混淆：非 must-dead
			}
			name := a.varNameOfTok(t)
			r.add("L2", name,
				fmt.Sprintf("令牌在消费后被再次使用（悬垂风险）：来源 %s（变量 %s）[%s]", lt.origin, name, where),
				fmt.Sprintf("use:%d", t))
		}
	}
}

func (a *fnLeak) varNameOfTok(t int) string {
	if lt := a.toks[t]; lt != nil && lt.varOf != "" {
		return lt.varOf
	}
	return "temp"
}

func (a *fnLeak) transferBlock(st *flowState, b *nir.BasicBlock, r *leakRec) {
	a.curDefs = make(map[int]bool)
	a.curBlock = b
	if a.loopHeaders[b] {
		// 新迭代：上一轮的定义不再算「本轮值」。
		st.cur = make(map[int]bool)
	}
	for _, inst := range b.Instrs {
		a.transferInst(st, inst, r)
	}
	a.finishTerm(st, b.Terminator, r)
}

// sinkCopy 该消费指令拿到的是 retain 出来的**副本**（源引用仍归本地）。
// 预扫描已按块内顺序配对 retain 与消费点。
func (a *fnLeak) sinkCopy(inst nir.Instruction) bool {
	return inst != nil && a.retainCredit[inst]
}

func (a *fnLeak) transferInst(st *flowState, inst nir.Instruction, r *leakRec) {
	if inst == nil {
		return
	}
	where := inst.String()
	a.curWhere = where
	// ValRef：读取变量（借用使用），结果是该变量当前令牌的别名。
	if vr, ok := inst.(*nir.ValRefInst); ok {
		if vr.Result != nil && !a.usedVR[vr.Result.ID] {
			// 编译器生成的死读（字段名等），不是真实使用。
			return
		}
		toks := a.bindsOf(st, vr.Name)
		a.checkBindUse(st, vr.Name, where, r)
		if vr.Result != nil {
			st.vr[vr.Result.ID] = cloneSet(toks)
			if bs := st.bstat[vr.Name]; len(bs) > 0 {
				cp := make(map[int]uint8, len(bs))
				for t, b := range bs {
					cp[t] = b
				}
				st.vrStat[vr.Result.ID] = cp
			}
		}
		return
	}
	if d, ok := inst.(*nir.DropInst); ok && d.VarName != "" {
		a.checkDropUse(st, d.VarName, where, r)
	}
	var writeVal nir.Value
	writeName := ""
	if w, ok := inst.(*nir.WriteInst); ok {
		writeVal = w.Val
		writeName = w.Name
	}
	// drop 的「操作数」是清理目标，不是使用：已由 checkDropUse 单独检查
	// （drop 一个本轮消费过的值是合法 no-op）。这里跳过，避免把 drop 的
	// 变量当作读取再报一次 L2（D438）。
	_, isDropInst := inst.(*nir.DropInst)
	for _, u := range inst.Uses() {
		if isDropInst {
			continue
		}
		if writeVal != nil && u == writeVal {
			skip := false
			if vr, ok := u.(*nir.VirtualRegister); ok && vr != nil && a.curDefs[vr.ID] {
				skip = true
			}
			if !skip {
				for t := range a.tokenOfValue(st, u) {
					if st.cur[t] {
						// 本轮新定义的令牌：旧绑定释放留下的 dead 位属于
						// 上一个迭代身份，不对当前值报「消费后再用」。
						skip = true
						break
					}
					if writeName != "" && st.bind[writeName][t] {
						// 写入的值就是目标变量当前持有的引用（`x = x` /
						// 循环 `x = f(x)` 的 retain-release 平衡）：存储的是
						// 同一份存活引用，不是消费后再用。
						skip = true
						break
					}
					if lt := a.toks[t]; lt != nil && lt.loopAlloc &&
						writeName != "" && st.relVar[t][writeName] {
						// 循环更新 `x = f(x)`：旧 x 的释放与新一轮值共享
						// 静态令牌 id；写入同一变量 x 是合法的新旧交接。
						skip = true
						break
					}
				}
			}
			if skip {
				continue
			}
		}
		a.checkUseOperand(st, u, where, r)
	}

	switch x := inst.(type) {
	case *nir.PtrToIntInst:
		if x.Result != nil {
			st.vr[x.Result.ID] = a.tokenOfValue(st, x.Ptr)
		}
	case *nir.IntToPtrInst:
		if x.Result != nil {
			st.vr[x.Result.ID] = a.tokenOfValue(st, x.IntVal)
		}
	case *nir.BitcastInst:
		if x.Result != nil {
			st.vr[x.Result.ID] = a.tokenOfValue(st, x.Val)
		}
	case *nir.ArrPushInst:
		// push 返回数组句柄本身（可能扩容）：结果沿用数组令牌。
		if x.Result != nil {
			st.vr[x.Result.ID] = a.tokenOfValue(st, x.Arr)
		}
		// 字符串元素：副本（retain）→ 源绑定不受影响；转移 → 宿主持有。
		copyPush := a.sinkCopy(inst)
		if !copyPush {
			a.escapeStringToks(st, a.tokenOfValue(st, x.Val))
		}
		// 内联值结构体元素且**不是 MoveInline**（字面量搬运）：codegen 做
		// 字段级 ARC 复制，容器持有独立副本，源令牌不被消费（值语义）。
		if !a.inlineCopyStore(x.ElemType, x.MoveInline) {
			if copyPush {
				a.killNonString(st, a.tokenOfValue(st, x.Val), r)
			} else {
				a.killTokens(st, a.tokenOfValue(st, x.Val), r)
			}
		}
	case *nir.ArrSetInst:
		if a.isClosureObject(x.Arr) {
			a.captureStore(st, x.Val, a.isSpawnObject(x.Arr), r)
		} else if !a.inlineCopyStore(x.ElemType, false) {
			if a.sinkCopy(inst) {
				a.killNonString(st, a.tokenOfValue(st, x.Val), r)
			} else {
				a.escapeStringToks(st, a.tokenOfValue(st, x.Val))
				a.killNonString(st, a.tokenOfValue(st, x.Val), r)
			}
		}
	case *nir.ArrRemoveInst:
		if x.Result != nil {
			st.vr[x.Result.ID] = a.tokenOfValue(st, x.Arr)
		}
	case *nir.ArrReserveInst:
		if x.Result != nil {
			st.vr[x.Result.ID] = a.tokenOfValue(st, x.Arr)
		}
	case *nir.StructGetInst:
		st.vr[x.Result.ID] = a.fieldMoveTokens(st, x)
	case *nir.StructSetInst:
		a.structSet(st, x, r)
	case *nir.CallInst:
		a.callSinks(st, x, r)
	case *nir.CallIndirectInst:
		// 函数值/闭包调用按**借用**传实参（15_generics §8：调用不转移
		// 实参所有权）。实参令牌仍归调用方：变量由作用域收尾释放，临时值
		// 由翻译器在调用后释放（disposeIndirectCallArgs）。闭包对象本身
		// 也由调用方变量释放（fn_ 令牌 → drop）。
	case *nir.StateCallInst:
		for _, arg := range x.Args {
			a.killTokens(st, a.tokenOfValue(st, arg), r)
		}
	case *nir.ArrAppendInst:
		if !a.inlineCopyStore(x.ElemType, x.MoveInline) {
			a.killTokens(st, a.tokenOfValue(st, x.Val), r)
		}
	case *nir.MapSetInst:
		if !a.inlineCopyStore(x.ValType, false) {
			if !a.sinkCopy(inst) {
				a.killStringToks(st, a.tokenOfValue(st, x.Val), r)
			}
			a.killNonString(st, a.tokenOfValue(st, x.Val), r)
		}
	case *nir.TupleSetInst:
		if !a.sinkCopy(inst) {
			a.killStringToks(st, a.tokenOfValue(st, x.Val), r)
		}
		a.killNonString(st, a.tokenOfValue(st, x.Val), r)
	case *nir.GlobalStoreInst:
		if !a.sinkCopy(inst) {
			a.killStringToks(st, a.tokenOfValue(st, x.Val), r)
		}
		a.killNonString(st, a.tokenOfValue(st, x.Val), r)
	case *nir.StoreInst:
		if !a.sinkCopy(inst) {
			a.killStringToks(st, a.tokenOfValue(st, x.Val), r)
		}
		a.killNonString(st, a.tokenOfValue(st, x.Val), r)
	case *nir.WriteInst:
		if tok, ok := a.aliasTok[inst]; ok {
			// 副本绑定（retain 出来的新引用）：源值若是无绑定的临时令牌，
			// 其归属不可静态确认，仍按逃逸处理；有绑定的源令牌保持本地义务。
			a.bindVar(st, x.Name, map[int]bool{tok: true}, r, true)
		} else {
			a.bindVar(st, x.Name, a.tokenOfValue(st, x.Val), r, true)
		}
	case *nir.ValDeclInst:
		var toks map[int]bool
		if x.Init != nil {
			toks = a.tokenOfValue(st, x.Init)
		}
		if tok, ok := a.aliasTok[inst]; ok {
			a.bindVar(st, x.Name, map[int]bool{tok: true}, r, false)
		} else {
			a.bindVar(st, x.Name, toks, r, false)
		}
	case *nir.DropInst:
		toks := cloneSet(a.tokenOfValue(st, x.Val))
		if x.VarName != "" {
			if toks == nil {
				toks = make(map[int]bool)
			}
			for t := range st.bind[x.VarName] {
				toks[t] = true
			}
			// 记录「被哪个变量绑定释放」：循环更新模式里旧绑定的释放与
			// 新一轮值共享静态令牌 id，写入同一变量时据此豁免。
			for t := range toks {
				if st.relVar[t] == nil {
					st.relVar[t] = make(map[string]bool)
				}
				st.relVar[t][x.VarName] = true
			}
		}
		a.killTokens(st, toks, r)
	}

	// 结果 VR：分配产生令牌（region 令牌排除在逐值义务之外）；其余记为空。
	// 分配指令**每次执行都重新产生令牌**（循环里同一条指令每轮各一次）：
	// 不能因为状态里已有该 VR 的实现条目就跳过（否则第二轮起令牌一直是
	// 上一轮 drop 后的 dead → 误报消费后再用）。
	for _, d := range inst.Defs() {
		vr, ok := d.(*nir.VirtualRegister)
		if !ok || vr == nil {
			continue
		}
		// 本块内已定义的 SSA 值（含 ValRef/clone 结果）：作为 write 的 Val
		// 时不重复做消费后再用判定（变量读取本身已在 ValRef 处检查）。
		a.curDefs[vr.ID] = true
		if _, isTok := a.toks[vr.ID]; isTok {
			lt := a.toks[vr.ID]
			if !a.isRegionTok(vr.ID) {
				if lt != nil && lt.arc {
					st.arc[vr.ID] = 1
					st.bits[vr.ID] &^= stDead
					if lt.str && !a.isRegionTok(vr.ID) {
						st.must[vr.ID] = true
						st.leakMay[vr.ID] = true
					}
				} else {
					st.revive(vr.ID)
				}
			}
			st.vr[vr.ID] = map[int]bool{vr.ID: true}
			a.curDefs[vr.ID] = true
			st.cur[vr.ID] = true
			continue
		}
		if _, done := st.vr[vr.ID]; done {
			continue
		}
		st.vr[vr.ID] = nil
	}
}

// bindVar 变量绑定 / 重绑。旧绑定中仍存活的令牌被覆盖且新值不携带 → 泄漏。
func (a *fnLeak) bindVar(st *flowState, name string, toks map[int]bool, r *leakRec, isWrite bool) {
	if name == "" {
		return
	}
	old := st.bind[name]
	if r != nil {
		for t := range old {
			if toks[t] || a.isRegionTok(t) {
				continue
			}
			if st.live(t) {
				lt := a.toks[t]
				origin := "?"
				if lt != nil {
					origin = lt.origin
				}
				r.add("L1", name,
					fmt.Sprintf("重绑覆盖仍存活的令牌（旧值泄漏）：来源 %s（变量 %s，令牌 #%d arc=%d）", origin, name, t, st.arc[t]),
					fmt.Sprintf("rebind:%d", t))
			}
		}
	}
	if a.calleeVars[name] {
		for t := range toks {
			if lt := a.toks[t]; lt != nil {
				lt.region = true
			}
		}
	}
	if toks == nil {
		toks = make(map[int]bool)
	}
	// 合成别名令牌：绑定时获得恰好一份本地引用。生产者令牌的 arc/bits 已
	// 在定义指令处初始化，这里只处理副本绑定产生的新令牌。
	for t := range toks {
		if a.synthetic[t] {
			st.arc[t] = 1
			st.bits[t] |= stLive
			st.must[t] = true
			st.leakMay[t] = true
			// 合成别名令牌是**本迭代**绑定处新建的（如 `val e := f()` 的绑定
			// 令牌）。标记 cur：块结束 drop 它时按「drop 自己的值」处理，
			// 不误报消费后再用（D438）。
			st.cur[t] = true
		}
	}
	st.bind[name] = toks
	bs := make(map[int]uint8, len(toks))
	for t := range toks {
		bs[t] = stLive
	}
	st.bstat[name] = bs
	if isWrite && a.mutParams[name] {
		// mut 形参整体赋值 = 把新值交还调用方（05_内存管理 §2.4）。
		for t := range toks {
			if a.isRegionTok(t) {
				continue
			}
			st.bits[t] = (st.bits[t] &^ stLive) | stExt
			delete(st.must, t)
		}
	}
}

// inlineCopyStore 该写入是否按**内联值结构体字段级复制**处理：容器/字段
// 持有独立副本（ARC 感知），源令牌不被消费。moveInline=true 表示翻译器已
// 确认实参所有权随字节搬运转移（新建栈本体），此时仍按转移处理。
func (a *fnLeak) inlineCopyStore(typ string, moveInline bool) bool {
	if typ == "" || moveInline {
		return false
	}
	_, ok := a.m.InlineValueSize(typ)
	return ok
}

// structSet 字段写入：宿主持有字段令牌；覆盖未搬出的旧字段 = 泄漏。
func (a *fnLeak) structSet(st *flowState, x *nir.StructSetInst, r *leakRec) {
	// 字符串字段写入：副本（retain）→ 宿主持有新引用、源绑定不受影响；
	// 转移 → 宿主持有源引用（逃逸）。
	copySet := a.sinkCopy(x)
	if !copySet {
		a.escapeStringToks(st, a.tokenOfValue(st, x.Val))
	}
	// 内联值结构体字段：lower 改写成字段级 inlinecopy（ARC 复制），源不被
	// 消费，字段槽也不是独立堆本体 → 无令牌义务。
	if x.FieldDrop != nil && x.FieldDrop.Inline {
		return
	}
	names := a.varNamesOf(x.Obj)
	// 常量写入（含搬出协议的「置零」）：不携带令牌。字段搬出时令牌已由
	// StructGet 取走（fieldMoveTokens 清空该槽），这里只需处理直接覆盖。
	constVal := false
	switch x.Val.(type) {
	case *nir.ConstInt, *nir.ConstFloat, *nir.ConstBool, *nir.ConstString:
		constVal = true
	}
	toks := a.tokenOfValue(st, x.Val)
	if constVal {
		toks = nil
	}
	if len(names) == 0 {
		// 宿主没有变量绑定（结构体字面量直接返回/作为临时值）：字段写入
		// 仍按副本/转移语义处理，不能在这里无条件消费字符串源引用。
		if copySet {
			a.killNonString(st, toks, r)
		} else {
			a.killTokens(st, toks, r)
		}
		return
	}
	for name := range names {
		old := st.field[name][x.Field]
		for t := range old {
			if toks[t] || a.isRegionTok(t) {
				continue
			}
			// 旧字段令牌没有随新值离开 → 宿主的这份引用丢失 = 泄漏。
			if r != nil {
				lt := a.toks[t]
				origin := "?"
				if lt != nil {
					origin = lt.origin
				}
				r.add("L1", name,
					fmt.Sprintf("宿主字段被覆盖，旧字段令牌失去归宿（泄漏）：来源 %s（变量 %s.%s）",
						origin, name, x.Field),
					fmt.Sprintf("field:%d", t))
			}
		}
		st.setField(name, x.Field, toks)
	}
	if copySet {
		a.killNonString(st, toks, r)
	} else {
		a.killTokens(st, toks, r)
	}
}

// fieldMoveTokens StructGet 的令牌：搬出协议（同块后续字段置零）把宿主字段
// 的令牌交还给提取值；普通读取是借用视图，不产生令牌。
func (a *fnLeak) fieldMoveTokens(st *flowState, g *nir.StructGetInst) map[int]bool {
	if g == nil || g.Result == nil || !a.movedGet[g.Result.ID] {
		return nil
	}
	names := a.varNamesOf(g.Obj)
	out := make(map[int]bool)
	for name := range names {
		for t := range st.field[name][g.Field] {
			out[t] = true
		}
		st.setField(name, g.Field, nil)
	}
	for t := range out {
		if a.isRegionTok(t) {
			continue
		}
		st.revive(t)
		// 搬出的字段值现在由提取结果拥有一份引用；struct.set 存入时可能
		// 已把计数归零（转移语义），这里恢复为 1，后续 release/drop 才平衡。
		if lt := a.toks[t]; lt != nil && lt.arc {
			st.arc[t] = 1
			if lt.str {
				st.leakMay[t] = true
			}
		}
	}
	return out
}

func (a *fnLeak) callSinks(st *flowState, x *nir.CallInst, r *leakRec) {
	// ARC retain：闭包对象增加一份引用（不消费；变量绑定不增引用，
	// 每一份引用对应一次 drop/release）。
	if x.Func == "nsoar_closure_retain" && len(x.Args) > 0 {
		for t := range a.tokenOfValue(st, x.Args[0]) {
			if lt := a.toks[t]; lt != nil && lt.arc {
				st.arc[t]++
				st.bits[t] &^= stDead
			}
		}
	}
	// 字符串 retain：为别名/宿主/调用方复制一份引用。副本的归宿由接收方
	// 负责，**不改变源引用的本地义务**：源令牌继续按 drop/release 计，
	// 出口未释放即 L1、释放后再用即 L2。
	if x.Func == "nsoar_string_retain" && len(x.Args) > 0 {
		// 无状态变化（副本引用由消费点接管；见 retainCredit 预扫描）。
	}
	// 字符串 release：消费一份引用（引用计数 -1）。
	if x.Func == "nsoar_string_release" && len(x.Args) > 0 {
		toks := a.tokenOfValue(st, x.Args[0])
		names := a.varNamesOf(x.Args[0])
		if ref, ok := x.Args[0].(*nir.VarRef); ok && ref != nil && ref.Name != "" {
			if names == nil {
				names = make(map[string]bool)
			}
			names[ref.Name] = true
		}
		// 只把「消费的是变量绑定自己的令牌」的 release 记为 ownsRelease；
		// 别名副本的 release 不能触发 release→use 路径检查（否则误报）。
		owns := false
		for t := range toks {
			for n := range names {
				if st.bind[n][t] {
					owns = true
					break
				}
			}
			if owns {
				break
			}
		}
		if owns {
			a.ownsRelease[x] = true
		}
		if len(names) > 0 {
			for t := range toks {
				if st.relVar[t] == nil {
					st.relVar[t] = make(map[string]bool)
				}
				for n := range names {
					st.relVar[t][n] = true
				}
			}
		}
		a.killTokens(st, toks, r)
	}
	// 拥有型实参：所有权交给被调方（ArgOwned 来自被调方契约）。
	// 若调用前已 retain（副本），源绑定仍持有自己的引用、不逃逸。
	if len(x.ArgOwned) == len(x.Args) {
		copied := a.callArgCopy[x]
		for i, arg := range x.Args {
			if x.ArgOwned[i] && !copied[i] {
				a.escapeStringToks(st, a.tokenOfValue(st, arg))
			}
		}
	}
	if x.Func == "nsoar_closure_release" && len(x.Args) > 0 {
		// 闭包引用消费：记录 ownsRelease 供循环内 release→use 路径检查。
		toks := a.tokenOfValue(st, x.Args[0])
		names := a.varNamesOf(x.Args[0])
		owns := false
		for t := range toks {
			for n := range names {
				if st.bind[n][t] {
					owns = true
					break
				}
			}
			if owns {
				break
			}
		}
		if owns {
			a.ownsRelease[x] = true
		}
	}
	if dropPrimitive(x.Func) && len(x.Args) > 0 {
		// 释放宿主字段的旧值：翻译器用 StructGet(宿主, 字段) 取出旧值再
		// drop_desc。这份令牌是「寄存在宿主字段」的（parked），不在值上，
		// 必须从字段表取回再消费，否则后续字段覆盖会误报泄漏
		// （`b.xs = [3]` 的旧数组实际已被释放）。
		if !a.killFieldView(st, x.Args[0], r) {
			a.killTokens(st, a.tokenOfValue(st, x.Args[0]), r)
		}
	}
	// 任务派生：闭包对象与结果描述移交给任务运行时（TCB 合同）。
	if strings.HasPrefix(x.Func, "nsoar_task_spawn") {
		for _, arg := range x.Args {
			a.escapeStringToks(st, a.tokenOfValue(st, arg))
			a.killNonString(st, a.tokenOfValue(st, arg), r)
		}
	}
	// Shared<T> 包装：负载所有权移交给共享控制块。
	if strings.HasPrefix(x.Func, "nsoar_shared_new") && len(x.Args) > 0 {
		a.escapeStringToks(st, a.tokenOfValue(st, x.Args[0]))
		a.killNonString(st, a.tokenOfValue(st, x.Args[0]), r)
	}
	// 通道发送：消息所有权移交给通道（接收方或通道析构负责释放）。
	if strings.HasPrefix(x.Func, "nsoar_chan_send") && len(x.Args) > 1 {
		for _, arg := range x.Args[1:] {
			a.escapeStringToks(st, a.tokenOfValue(st, arg))
			a.killNonString(st, a.tokenOfValue(st, arg), r)
		}
	}
	for i, owned := range x.ArgOwned {
		if !owned || i >= len(x.Args) {
			continue
		}
		toks := a.tokenOfValue(st, x.Args[i])
		heap := make(map[int]bool)
		for t := range toks {
			if lt := a.toks[t]; lt != nil && lt.str {
				// 字符串作为拥有型实参：引用交给被调方，逃逸。
				st.esc[t] = true
				delete(st.leakMay, t)
				continue
			}
			if !a.isRegionTok(t) {
				heap[t] = true
			}
		}
		if len(heap) == 0 {
			// 拥有型形参位置交出借用/region 值：被调方会释放不属于自己的
			// 对象（L3 悬垂）。零值实参没有所有权，跳过。
			if r != nil && !isZeroConst(x.Args[i]) {
				r.add("L3", "",
					fmt.Sprintf("借用/非拥有值被作为拥有型实参交给 %s（悬垂风险）", x.Func),
					fmt.Sprintf("L3|%s#%d", x.Func, i))
			}
			continue
		}
		a.killTokens(st, heap, r)
	}
}

// killFieldView 释放原语的实参是「宿主字段读取」时，消费寄存在字段表里的
// 令牌（翻译器释放旧字段用的正是这条路径）。返回 true 表示按字段处理。
func (a *fnLeak) killFieldView(st *flowState, v nir.Value, r *leakRec) bool {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok || vr == nil {
		return false
	}
	get, ok := a.vrDef[vr.ID].(*nir.StructGetInst)
	if !ok || get == nil {
		return false
	}
	names := a.varNamesOf(get.Obj)
	if len(names) == 0 {
		return false
	}
	toks := make(map[int]bool)
	any := false
	for name := range names {
		for t := range st.field[name][get.Field] {
			// struct.set 在**存入时**已按转移消费过令牌（bits=dead），字段
			// 随宿主析构的运行时释放不需要再消费一次；只有仍然存活的字段
			// 令牌（字段搬出后 revive / 直接 park）才在这里消费。
			if st.dead(t) {
				continue
			}
			toks[t] = true
			any = true
		}
		st.setField(name, get.Field, nil)
	}
	if !any {
		return true // 字段表已清空，仍然视为已处理
	}
	a.killTokens(st, toks, r)
	return true
}

func isZeroConst(v nir.Value) bool {
	switch x := v.(type) {
	case *nir.ConstInt:
		return x.Val == 0
	case *nir.ConstFloat:
		return x.Val == 0
	case *nir.ConstBool:
		return !x.Val
	case *nir.ConstString:
		return true
	}
	return false
}

// finishTerm 出口检查：返回交出令牌；剩余 live = 泄漏；拥有型形参剩余 = L4。
// stringResultSlotName 编译器合成的分支/匹配/try_scope 结果槽：其引用由
// 槽拥有，return 时直接移交。
func stringResultSlotName(name string) bool {
	for _, p := range []string{"__if_result_", "__match_result_", "__switch_result_",
		"__try_scope_result_", "__err_result_"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// stringReturnOwned 该字符串 return 路径是否交出了拥有引用（统一 ABI）。
func (a *fnLeak) stringReturnOwned(term nir.Instruction) bool {
	if a.sinkCopy(term) {
		return true // return 前 retain 了一份副本
	}
	var val nir.Value
	switch t := term.(type) {
	case *nir.ReturnInst:
		val = t.Val
	case *nir.StateReturnInst:
		val = t.Val
	default:
		return true
	}
	switch x := val.(type) {
	case nil:
		return false
	case *nir.ConstString, *nir.ConstCString:
		return true // 静态字面量/空串：rc=-1，release 是 no-op
	case *nir.ConstInt:
		return x.Val == 0 // 零值/null
	case *nir.VarRef:
		return stringResultSlotName(x.Name)
	case *nir.VirtualRegister:
		if x == nil {
			return false
		}
		if a.movedGet[x.ID] {
			return true // 字段搬出：所有权随返回值交出
		}
		switch d := a.allDef[x.ID].(type) {
		case *nir.StrNewInst, *nir.StrConcatInst:
			return true // 新构造
		case *nir.CallInst:
			// 真实调用转移其拥有引用；借用型内建必须已有前置 retain（上面已查）。
			return d.StringFresh
		case *nir.ValRefInst:
			return stringResultSlotName(d.Name)
		}
	}
	return false
}

func (a *fnLeak) finishTerm(st *flowState, term nir.Instruction, r *leakRec) {
	var val nir.Value
	switch t := term.(type) {
	case *nir.ReturnInst:
		val = t.Val
	case *nir.StateReturnInst:
		val = t.Val
	case nil:
		// 无终结指令 = 隐式出口
	default:
		return // 分支 / cancel 返回
	}
	owningRet := len(a.fn.MultiRetTypes) == 0 && nirReturnOwnsToken(a.m, a.fn.ReturnType)
	// 字符串统一返回 ABI：每个 return 路径都必须交出一份**拥有引用**
	// （新构造/字段搬出/内层拥有型调用转移，或 return 前 retain 副本）。
	// 调用方对所有真实字符串返回调用不再额外 retain；缺了这一步就会悬垂/
	// 双重释放。这里是该 ABI 的机器检查。
	if r != nil && a.fn.ReturnType == "string" && len(a.fn.MultiRetTypes) == 0 &&
		term != nil && !a.stringReturnOwned(term) {
		r.add("SABI", "",
			fmt.Sprintf("字符串返回路径没有交出拥有引用（调用方会按拥有引用释放；函数 %s）", a.fn.Name),
			"sabi:"+a.fn.Name)
	}
	var retToks map[int]bool
	if val != nil {
		retToks = a.tokenOfValue(st, val)
	}
	if owningRet {
		if len(retToks) == 0 && r != nil && !a.fieldMovedOut(st, val) {
			r.add("L5", "",
				fmt.Sprintf("返回类型 %s 是拥有型，但该路径返回的不是拥有型令牌（调用方无法安全处置：丢=泄漏/放=悬垂）", a.fn.ReturnType),
				"L5|"+a.fn.Name)
		}
		a.killTokens(st, retToks, r)
	} else if a.fn.ReturnType != "void" && len(retToks) > 0 {
		if a.sinkCopy(term) {
			// 返回的是 retain 出来的**副本**：调用方持有新引用，本地绑定
			// 仍持有自己的引用（作用域收尾释放）。无绑定的临时令牌按逃逸
			// 处理；非字符串令牌照常按交出消费。
			a.killNonString(st, retToks, r)
		} else {
			// 非拥有型返回：值结构体堆副本 / 标量擦除句柄按「交出」处理。
			heap := make(map[int]bool)
			for t := range retToks {
				if !a.isRegionTok(t) {
					heap[t] = true
				}
			}
			a.killTokens(st, heap, r)
		}
	}
	if r == nil {
		return
	}
	for t, bits := range st.bits {
		if bits&stLive == 0 || t < 0 || a.isRegionTok(t) {
			continue
		}
		if lt := a.toks[t]; lt != nil && lt.arc {
			continue // 引用计数令牌按 arc 计数检查（下方）
		}
		lt := a.toks[t]
		origin := "?"
		if lt != nil {
			origin = lt.origin
		}
		name := a.varNameOfTok(t)
		r.add("L1", name,
			fmt.Sprintf("拥有型令牌在函数出口仍存活（存在未释放路径）：来源 %s#%d（变量 %s）", origin, t, name),
			fmt.Sprintf("exit:%d", t))
	}
	for t, n := range st.arc {
		if n <= 0 || a.isRegionTok(t) {
			continue
		}
		lt := a.toks[t]
		origin := "?"
		if lt != nil {
			origin = lt.origin
		}
		name := a.varNameOfTok(t)
		if lt != nil && lt.str {
			// 字符串：只要存在一条路径该令牌仍有**本地义务**引用
			// （存活且未转移/未释放）就是泄漏。leakMay 按路径取并集，
			// 不会被「另一条路径逃逸」整体豁免。
			if !st.leakMay[t] {
				continue
			}
			r.add("L1", name,
				fmt.Sprintf("字符串引用在函数出口仍存活（未释放且未转移）：来源 %s（变量 %s）", origin, name),
				fmt.Sprintf("strace:%d", t))
			continue
		}
		r.add("L1", name,
			fmt.Sprintf("闭包对象引用在函数出口仍存活（存在未释放路径）：来源 %s（变量 %s）", origin, name),
			fmt.Sprintf("arc:%d", t))
	}
	for name, tok := range a.paramTok {
		if st.live(tok) && !a.isRegionTok(tok) {
			r.add("L4", name, "拥有型形参未被消费（被调方泄漏形参）", "param:"+name)
		}
	}
}

// markLoopTokens 标记分配点在循环环上的令牌（见 leakTok.loopAlloc）。
func (a *fnLeak) markLoopTokens() {
	succ := a.successors()
	reaches := func(start, target *nir.BasicBlock) bool {
		seen := make(map[*nir.BasicBlock]bool)
		work := []*nir.BasicBlock{start}
		for len(work) > 0 {
			b := work[len(work)-1]
			work = work[:len(work)-1]
			if b == nil || seen[b] {
				continue
			}
			if b == target {
				return true
			}
			seen[b] = true
			work = append(work, succ[b]...)
		}
		return false
	}
	for id, blk := range a.tokBlock {
		if blk == nil {
			continue
		}
		for _, s := range succ[blk] {
			if s != nil && reaches(s, blk) {
				if t := a.toks[id]; t != nil {
					t.loopAlloc = true
				}
				break
			}
		}
	}
	// 循环头：存在边 blk→s 且 s 能回到 blk（则必有回边 x→blk）。
	for _, blk := range a.fn.Blocks {
		if blk == nil {
			continue
		}
		for _, s := range succ[blk] {
			if s != nil && reaches(s, blk) {
				a.loopHeaders[blk] = true
				break
			}
		}
	}
}

// fieldMovedOut 返回值是否来自「从拥有型宿主搬出的字段」（L5 兜底）：
// StructGet 的宿主字段随后被置零，且宿主令牌已收尾（drop/region）——
// 搬出协议把字段所有权交给返回值。
func (a *fnLeak) fieldMovedOut(st *flowState, v nir.Value) bool {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok || vr == nil {
		return false
	}
	get, ok := a.vrDef[vr.ID].(*nir.StructGetInst)
	if !ok || get == nil {
		return false
	}
	names := a.varNamesOf(get.Obj)
	if len(names) == 0 {
		return false
	}
	for name := range names {
		if !a.zeroed[name][get.Field] {
			continue
		}
		if a.dropped[name] {
			return true
		}
		// 宿主令牌必须已不在 may-live（已 drop/转移）或属于 region。
		closed := true
		any := false
		for t := range st.bind[name] {
			any = true
			if st.live(t) && !a.isRegionTok(t) {
				closed = false
				break
			}
		}
		if any && closed {
			return true
		}
	}
	return false
}

// varNamesOf 值（经 val_ref / 构造结果绑定 / 指针转换别名链）对应的变量名集合。
func (a *fnLeak) varNamesOf(v nir.Value) map[string]bool {
	out := make(map[string]bool)
	var walk func(val nir.Value, depth int)
	walk = func(val nir.Value, depth int) {
		if depth > 8 {
			return
		}
		vr, ok := val.(*nir.VirtualRegister)
		if !ok || vr == nil {
			return
		}
		if name, ok := a.vrFrom[vr.ID]; ok && name != "" {
			out[name] = true
			return
		}
		if name, ok := a.vrName[vr.ID]; ok && name != "" {
			out[name] = true
			return
		}
		if src, ok := a.alias[vr.ID]; ok {
			walk(&nir.VirtualRegister{ID: src}, depth+1)
		}
	}
	walk(v, 0)
	return out
}

// nirTypeOwnsToken NIR 类型是否表示「携带拥有型令牌」的返回值。
// nirReturnOwnsToken 返回位置的拥有型判定（与参数位置不同）：
//
//   - `fn_*`：闭包对象是引用计数对象，返回即把一份引用交给调用方，调用方
//     负责 release；
//   - `[N]T`：定长数组在 NIR 里同样是数组句柄，返回的是**新建副本**（调用方
//     变量负责释放）；
//   - 其余与 nirTypeOwnsToken 一致。
func nirReturnOwnsToken(m *nir.Module, typ string) bool {
	if strings.HasPrefix(typ, "fn_") {
		return true
	}
	if strings.HasPrefix(typ, "[") && !strings.HasPrefix(typ, "[]") {
		return true
	}
	return nirTypeOwnsToken(m, typ)
}

func nirTypeOwnsToken(m *nir.Module, typ string) bool {
	switch {
	case typ == "" || typ == "string" || typ == "void" || strings.HasPrefix(typ, "__"):
		return false
	case strings.HasPrefix(typ, "Option_"):
		return true
	case strings.HasPrefix(typ, "fn_"), strings.HasPrefix(typ, "task_"),
		strings.HasPrefix(typ, "chan_"), strings.HasPrefix(typ, "shared_"):
		return false
	case strings.HasPrefix(typ, "[]"):
		return true
	case strings.HasPrefix(typ, "["):
		return false // [N]T 定长数组：值类型
	case strings.HasPrefix(typ, "map["):
		return true
	}
	if m.IsHandleType(typ) {
		return true
	}
	if v, ok := m.OwnerStructs[typ]; ok {
		return v
	}
	if strings.Contains(typ, "<") || strings.HasSuffix(typ, "_tagged") {
		return true
	}
	return false
}

// FormatLeakViolations 逐条格式化（诊断开关用）。
func FormatLeakViolations(vs []LeakViolation) string {
	var sb strings.Builder
	for _, v := range vs {
		sb.WriteString("  ")
		sb.WriteString(v.String())
		sb.WriteString("\n")
	}
	return sb.String()
}

// scalarNIRType 该 NIR 类型是否是标量/指针（ABI 上无类型擦除信息的形态）。
func scalarNIRType(typ string) bool {
	switch typ {
	case "i1", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64",
		"i128", "u128", "f32", "f64", "ptr", "bool", "void":
		return true
	}
	return strings.HasPrefix(typ, "ptr_")
}

// inheritedEither 按全名与短名（最后一个点号之后）判定区域继承函数。
func inheritedEither(inherited func(string) bool, name string) bool {
	if inherited == nil || name == "" {
		return false
	}
	if inherited(name) {
		return true
	}
	if i := strings.LastIndex(name, "."); i >= 0 && inherited(name[i+1:]) {
		return true
	}
	return false
}
