package nirinject

import (
	"Nsoar/core"
	"Nsoar/nir"
	niropt "Nsoar/nir/opt"
	"Nsoar/semantic"
	"fmt"
	"os"
	"sort"
	"strings"
)

// ============================================================================
// 阶段2：内存指令注入（NIR1 → NIR2）
// 在函数退出点（ScopeEndInst）为仍持有所有权的堆变量插入 drop 指令
//
// 展开规则（缺一不可）：
//   1. 标记 NeedDrop（语义分析在作用域结束时按变量最终状态打标）
//   2. 变量在本函数中声明（防跨函数同名误配）
//   3. 标记的 FuncName 与当前函数匹配（限定名后缀匹配）
//   4. 未被 move（所有权已转移 → 由持有者释放）
//   5. 未被闭包捕获（闭包可能逃逸 → 泄漏优先于悬垂）
// ============================================================================

// Inject 根据 MemoryMarkers 注入内存管理指令
// extra 为附加 marker 表（如泛型特化函数的补充分析结果——特化体与泛型共享 AST，
// NodeID 与主表冲突，必须以独立表传入，按 marker.FuncName 区分归属）
//
// owners 为 S6-2b 唯一所有者证明（可为 nil）：`NSOAR_INJECT_INCALLEE=proven`
// 时，区域继承值只有在被证明为唯一所有者后才释放其字段。
func Inject(module *nir.Module, markers *semantic.MemoryMarkers, extra []*semantic.MemoryMarkers,
	owners *niropt.OwnerProof) *nir.Module {
	injector := &injector{
		module:    module,
		markers:   markers,
		extra:     extra,
		owners:    owners,
		trace:     os.Getenv("NSOAR_INJECT_TRACE") != "",
		skipDrops: parseDropSkipList(os.Getenv("NSOAR_SKIP_DROP")),
	}
	// 闭包局部变量的 marker 在语义阶段属于外层函数；翻译器记录了每个闭包
	// AST 节点对应的 NIR 函数名。这里统一改写 FuncName，让 drop 注入到
	// 闭包函数体内（主表与特化附加表都要处理）。
	if len(module.ClosureMarkerNames) > 0 {
		retarget := func(mm *semantic.MemoryMarkers) {
			if mm == nil {
				return
			}
			for _, m := range mm.All() {
				if m == nil || m.ClosureNodeID == 0 {
					continue
				}
				if name, ok := module.ClosureMarkerNames[m.ClosureNodeID]; ok {
					m.FuncName = name
				}
			}
		}
		retarget(markers)
		for _, mm := range extra {
			retarget(mm)
		}
	}
	injector.inject()
	return module
}

// injector 内存指令注入器
type injector struct {
	module  *nir.Module
	markers *semantic.MemoryMarkers
	extra   []*semantic.MemoryMarkers
	owners  *niropt.OwnerProof
	// trace 打印区域继承值的实际释放点（NSOAR_INJECT_TRACE；诊断用）。
	trace bool
	// skipDrops 屏蔽指定释放点（NSOAR_SKIP_DROP；定位不安全释放用）。
	skipDrops map[string]bool
}

// parseDropSkipList 解析 NSOAR_SKIP_DROP：逗号分隔的 `func:var` 或 `var`。
func parseDropSkipList(s string) map[string]bool {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	out := make(map[string]bool)
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out[p] = true
		}
	}
	return out
}

// shouldSkipDrop 诊断用：该 (函数, 变量) 的释放是否被屏蔽。
func (inj *injector) shouldSkipDrop(fn, name string) bool {
	if len(inj.skipDrops) == 0 {
		return false
	}
	return inj.skipDrops[fn+":"+name] || inj.skipDrops[name]
}

// inject 执行注入
func (inj *injector) inject() {
	for _, fn := range inj.module.Functions {
		inj.injectFunction(fn)
	}
}

// funcMatches 判断标记的所属函数是否是当前函数
// 语义阶段用（可能非限定的）源码函数名，NIR 阶段可能带包前缀；
// 本文件私有函数还会带 `pkg._f<hex>_name` 内部名，比较前先归一化，
// 否则点后缀匹配失败 → 整个函数体不展开 drop（实测 core.wrap /
// semantic.literal / semantic.substring 的拥有型局部从未被注入释放）。
func funcMatches(markerFunc, nirFunc string) bool {
	if markerFunc == "" {
		return false
	}
	if markerFunc == nirFunc || strings.HasSuffix(nirFunc, "."+markerFunc) {
		return true
	}
	if norm := core.NormalizeFilePrivateQualified(nirFunc); norm != nirFunc {
		return markerFunc == norm || strings.HasSuffix(norm, "."+markerFunc)
	}
	return false
}

// matchesFunc 判断标记是否属于当前 NIR 函数：
// 直接匹配之外，还要按 Module.MarkerFuncNames 把泛型/函数值特化体映射回
// 语义层源码名（`Map_i64_i64_dyn` → `Map`）。
func (inj *injector) matchesFunc(markerFunc, nirFunc string) bool {
	if funcMatches(markerFunc, nirFunc) {
		return true
	}
	if mapped := inj.module.MarkerFuncNameOf(nirFunc); mapped != nirFunc {
		return funcMatches(markerFunc, mapped)
	}
	return false
}

// injectFunction 处理单个函数：在每个作用域结束点按词法作用域变量表展开 drop
func (inj *injector) injectFunction(fn *nir.Function) {
	// 本函数声明的所有变量（跨基本块；drop 可能在与声明不同的块中）
	declared := make(map[string]bool)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if decl, ok := inst.(*nir.ValDeclInst); ok {
				declared[decl.Name] = true
			}
		}
	}

	// §8/S6-4：帧级 region 收割已合并进 nir/opt 的 region pass；
	// 语义归属通过 ValDeclInst.RegionBody* 元数据传递（见 frameregion.go）。

	// 本函数可释放变量表：VarName → DropInst
	// 过滤条件（缺一不可）：NeedDrop + 本函数声明 + FuncName 匹配 + 未 move + 未被闭包捕获
	droppable := make(map[string]*nir.DropInst)
	allMarkers := func(yield func(*semantic.NodeMarker)) {
		for _, m := range inj.markers.All() {
			yield(m)
		}
		for _, table := range inj.extra {
			if table == nil {
				continue
			}
			for _, m := range table.All() {
				yield(m)
			}
		}
	}
	allMarkers(func(marker *semantic.NodeMarker) {
		if !marker.NeedDrop || marker.DropReason != semantic.DropScopeEnd {
			return
		}
		if marker.VarName == "" || !declared[marker.VarName] {
			return
		}
		if !inj.matchesFunc(marker.FuncName, fn.Name) {
			return
		}
		// 捕获不再是「生命周期交给闭包」的豁免：闭包按**值**复制捕获物
		// （translator 的 captureOwnedCopy），源变量照常释放。仅 move 排除。
		if marker.IsMoved {
			return
		}
		// 区域继承返回值：本体与**嵌套结构体本体**都随 arena 帧回收，但
		// 字段里的堆资源（Map/string/数组）是独立分配——Map 恒在静态
		// region、string 在堆，都不随 arena 回滚。漏掉就是每个区域继承
		// 返回的结构体都泄漏这些字段（实测 `NewChecker` 返回的 Checker
		// 有多个 Map 字段）。有堆字段时改用 DropStack（release_desc：
		// 只释放字段，不 free 本体）。
		if marker.InCalleeRegion() && marker.DropperFn == "" {
			// 区域继承返回值（OwnInCalleeRegion）的本体在调用方 arena 帧中，
			// 字段里的堆资源（Map/string/数组）必须由作用域收尾单独释放。
			//
			// **默认释放（2026-11-27 起）**。历史上（2026-11-25）无条件释放会
			// 让自举 semdiff 段错误：当时 `arrayFreeStorage` 对「当前 arena」
			// 数组仍会把 cell 交还分配器，而区域继承值可能被只读视图别名。
			// 之后两处根因已修：
			//   ① 当前 arena 的数组/Map 释放是 **no-op**（tag 先判，本体随
			//      帧回滚）——早释放不会再让视图句柄失效；
			//   ② 跨包/多返回的区域摘要（§9.6）补齐，静态容器来源可判。
			// A/B 实测（2026-11-27）：`needs` 全量释放下 conformance
			// 1429/1429（普通 + ASan）、std 18 包、泄漏套件 45/45 全绿。
			// 因此不再需要「唯一所有者证明」门禁；proven 仅保留用于回滚与
			// 报告。
			//   NSOAR_INJECT_INCALLEE=proven       回滚：仅释放已证明独占的
			//   off|legacy                         回滚：不释放区域继承值
			//   all                                调试用（仅容器本体）
			mode := os.Getenv("NSOAR_INJECT_INCALLEE")
			if mode == "" {
				mode = "needs"
			}
			if mode == "off" || mode == "legacy" {
				return
			}
			// ① 字段有堆内容（Map/string/用户析构）→ 必须 release；
			// ② 字段/自身含数组/Map 的**本体**（静态 region 的 arrayNewH/
			//    mapNew，即使元素全标量也要释放身份单元+数据段）→ 同样必须
			//    release，否则每个数组泄漏一个 cell（实测 ParseArena 返回的
			//    Ast.nodes 数组，单文件即泄漏 1000+ 个 16 字节 cell）。
			need := semantic.DropTypeNeedsRelease(marker.DropType)
			switch mode {
			case "proven":
				// 回滚模式：唯一所有者证明。证不出 → 不释放。
				if !inj.owners.Proven(fn.Name, marker.VarName) {
					return
				}
				need = true
			case "all":
				if semantic.DropTypeHasOwnedContainer(marker.DropType) {
					need = true
				}
			default: // needs / 默认
				// 字符串字段是 ARC 值：释放只减一份引用，任何持有者都安全。
				// 容器/用户析构字段的**本体**释放则要求唯一所有者证明：
				// 区域继承值的容器可能与仍存活的对象共享（历史 semdiff 段
				// 错误的根因）。证不出 → 不释放，S7 strict 会把它变成编译
				// 错误（内存语义缺陷必须编译期报错）。
				if semantic.DropTypeHasOwnedContainer(marker.DropType) {
					if !inj.owners.Proven(fn.Name, marker.VarName) {
						return
					}
					need = true
				}
			}
			if !need {
				return
			}
			// 诊断（定位不安全释放）：打印实际释放点；NSOAR_SKIP_DROP 命中则
			// 本次不释放（二分崩溃点用，不改变默认行为）。
			if inj.trace {
				fmt.Fprintf(os.Stderr, "[release] %s %s %s\n", fn.Name, marker.VarName, marker.DropKind)
			}
			if inj.shouldSkipDrop(fn.Name, marker.VarName) {
				if inj.trace {
					fmt.Fprintf(os.Stderr, "[release-skip] %s %s\n", fn.Name, marker.VarName)
				}
				return
			}
		}
		if _, exists := droppable[marker.VarName]; exists {
			return // 同名变量只取首个标记（作用域遮蔽场景只释放一次）
		}
		droppable[marker.VarName] = &nir.DropInst{
			Val:        &nir.VarRef{Name: marker.VarName},
			VarName:    marker.VarName,
			Kind:       marker.DropKind,
			DropType:   marker.DropType,
			DropperFn:  marker.DropperFn,
			PooledFree: marker.PooledFree,
			HeapBody:   marker.Ownership == semantic.OwnOnHeap,
		}
		// 栈/arena 分配的本体：只释放字段/元素，不 free 本体。
		// 本体由栈帧或作用域 arena 回滚整体回收 —— 用 drop_desc(free 本体)
		// 会堆损坏。
		if marker.OnStack() || marker.InRegion() {
			droppable[marker.VarName].Kind = core.DropStack
		}
		// arena 数组的**元素本体**也在同一 arena 里（D366：push 结构体字面量
		// 时元素用 nsoar_struct_arena 分配）。ArenaElem 让 lower 把数组根
		// 转成 'A'：元素本体不 free，只释放其堆字段（否则 ASan bad-free）。
		if marker.InLocalRegion() && marker.DropType != nil &&
			marker.DropType.Kind == core.DescArray {
			droppable[marker.VarName].ArenaElem = true
		}
	})

	// 取消清理描述：每个挂起点记录「仍在作用域内的可释放变量」（逆声明序）。
	// 必须在 ScopeEnd 消费之前做——droppable 与调用点都还在。
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			call, ok := inst.(*nir.CallInst)
			if !ok || len(call.ActiveVars) == 0 {
				continue
			}
			seen := make(map[string]bool)
			var drops []nir.CancelDrop
			for i := len(call.ActiveVars) - 1; i >= 0; i-- {
				name := call.ActiveVars[i]
				if seen[name] {
					continue
				}
				seen[name] = true
				d, ok := droppable[name]
				if !ok {
					continue
				}
				drops = append(drops, nir.CancelDrop{
					Name:       d.VarName,
					DropType:   d.DropType,
					ArenaElem:  d.ArenaElem,
					Kind:       d.Kind,
					DropperFn:  d.DropperFn,
					PooledFree: d.PooledFree,
				})
			}
			call.CancelDrops = drops
			// 完整性校验（08_并发生命周期模型 §4.3 / §6）：
			// 挂起点处仍在作用域内、且**可释放**的变量必须都有清理条目。
			// 漏一条意味着取消时该值永不释放（泄漏）或其内容与本体一起
			// 被错误回收（悬垂）。这里只做**编译期断言**——把不一致变成
			// 明确的内部错误，而不是让它在运行时静默发生。
			got := make(map[string]bool, len(drops))
			for _, d := range drops {
				got[d.Name] = true
			}
			for i := len(call.ActiveVars) - 1; i >= 0; i-- {
				name := call.ActiveVars[i]
				d, ok := droppable[name]
				if !ok {
					continue // 不可释放（标量/借用/已 move）
				}
				if !got[d.VarName] {
					panic("injector: 挂起点活跃变量缺少清理条目（" + fn.Name + ":" + d.VarName + "）")
				}
			}
		}
	}

	// 在每个 ScopeEndInst 处按其 Vars 列表展开（消费标记指令）
	declOrder := make(map[string]int)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if d, ok := inst.(*nir.ValDeclInst); ok && d.DeclOrder > 0 {
				if _, seen := declOrder[d.Name]; !seen {
					declOrder[d.Name] = d.DeclOrder
				}
			}
		}
	}
	for _, block := range fn.Blocks {
		// S3 阶段 2：release 需要一个新的 VR 装载 marker 槽，先算本函数最大 VR。
		nextVR := 1
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				for _, d := range inst.Defs() {
					if vr, ok := d.(*nir.VirtualRegister); ok && vr.ID >= nextVR {
						nextVR = vr.ID + 1
					}
				}
			}
		}
		var newInstrs []nir.Instruction
		changed := false
		for _, inst := range block.Instrs {
			if se, isScopeEnd := inst.(*nir.ScopeEndInst); isScopeEnd {
				changed = true
				// MAL §5.3/§9.7：析构段按**注册逆序**执行（后声明的对象先析构）。
				// 注册序用 ValDeclInst.DeclOrder（词法声明序号），不依赖
				// ScopeEnd.Vars 的物理排列（嵌套作用域可能交叉）。
				seen := make(map[string]bool)
				type dropEntry struct {
					inst  *nir.DropInst
					order int
				}
				var entries []dropEntry
				for _, name := range se.Vars {
					if seen[name] {
						continue
					}
					seen[name] = true
					d, ok := droppable[name]
					if !ok {
						continue
					}
					cp := *d // 每个插入点独立实例，防止后续处理互相影响
					entries = append(entries, dropEntry{inst: &cp, order: declOrder[name]})
				}
				sort.SliceStable(entries, func(i, j int) bool {
					return entries[i].order > entries[j].order
				})
				for _, e := range entries {
					newInstrs = append(newInstrs, e.inst)
				}
				// region 回退（MAL §3.4）：先释放元素（上方 drops）再按 marker
				// 回退水位。Pops 与 MarkSlots 由 translator 编译期同步回填：
				// 用**最外层**（最后一个）marker 一次性回退到目标水位。
				// 二者失配 = 编译期缺陷，直接报错（绝不生成猜测式释放）。
				//
				// S4：返回路径是「尾段移交」——只跑 drops，不 release；
				// 随后的 region.transfer(fn_marker) 把整段尾区交给调用方。
				if se.NoRelease {
					continue // 消费 ScopeEndInst（drops 已在上面展开）
				}
				if se.Pops != len(se.MarkSlots) {
					panic("injector: region 回退点标记缺失（" + fn.Name +
						" Pops=" + itoa(se.Pops) + " markers=" + itoa(len(se.MarkSlots)) + "）")
				}
				if se.Pops > 0 {
					outer := se.MarkSlots[len(se.MarkSlots)-1]
					m := &nir.VirtualRegister{ID: nextVR}
					nextVR++
					newInstrs = append(newInstrs,
						&nir.ValRefInst{Result: m, Name: outer, Typ: "i64"},
						&nir.CallInst{Func: "nsoar_region_release",
							Args: []nir.Value{m}, RetType: "void"})
				}
				continue // 消费 ScopeEndInst
			}
			newInstrs = append(newInstrs, inst)
		}
		if changed {
			block.Instrs = newInstrs
		}
	}
}

// itoa 小型整数转字符串（注入器内报错信息用，避免引入 strconv 依赖歧义）。
func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
