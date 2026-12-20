package niropt

import (
	"Nsoar/core"
	"Nsoar/nir"
	"Nsoar/semantic"
	"fmt"
	"sort"
	"strings"
)

// ============================================================================
// S7-1：拥有型值的「恰好一次释放」复核（注入后 NIR2）
//
// 目的：把「无泄漏」变成**编译期可证明的属性**，而不是靠人工逐条推断。
// 语义层已经为每个变量给出最终归属（NeedDrop / IsMoved / Captured /
// DropReason）；本 pass 做三条保守的复核：
//
//   R1（泄漏侧）「标记为 DropScopeEnd 需要释放、且仍持有所有权（未 move/
//      未捕获）的拥有型变量，必须在某个 DropInst 中出现。」
//   R2（悬垂侧）「每个 DropInst 都必须对应一个可释放标记」——释放已 move/
//      被捕获/借用/区域本体的值会双重释放或悬垂。
//   R3（标记完整性）「每个本函数新建拥有型对象的 val 绑定都必须有归属
//      标记（NeedAlloc）」——R1/R2 以标记为前提，漏标则它们看不见。
//
// 例外（R1 不报）：借用视图（BorrowSlot / OwnAsBorrow）不拥有对象；
// 区域继承/区域值里没有独立堆内容的纯值随帧回滚即可；标量无堆内容。
//
// 标记归属函数名与 NIR 函数名按**点后缀**匹配（与注入器 funcMatches
// 一致）：语义层可能只写短名 `Error`，NIR 名是 `core.Diagnostics.Error`。
// 必须对每个函数逐一匹配，不能「按标记名反查唯一函数」——同名短名在多个
// 包里并存时会解析到错误的函数（实测 `nextToken`/`p1` 被误报）。
//
// 纯静态复核，不改变 NIR。
// ============================================================================

// OwnershipViolation 一条「拥有型值未被释放」的证明失败。
type OwnershipViolation struct {
	Func   string
	File   string // 函数源码文件（TCB 判定：标准库/运行时豁免用）
	Var    string
	Kind   string
	Reason string
}

func (v OwnershipViolation) String() string {
	return fmt.Sprintf("%s: 变量 %s（%s）%s", v.Func, v.Var, v.Kind, v.Reason)
}

// fnOwnershipInfo 单函数的释放相关信息（一次扫描）。
type fnOwnershipInfo struct {
	declared   map[string]bool
	regionBody map[string]bool
	borrowSlot map[string]bool
	dropped    map[string]bool
	defs       map[int]nir.Instruction
}

func buildFnOwnershipInfo(fn *nir.Function) *fnOwnershipInfo {
	fi := &fnOwnershipInfo{
		declared:   make(map[string]bool),
		regionBody: make(map[string]bool),
		borrowSlot: make(map[string]bool),
		dropped:    make(map[string]bool),
		defs:       make(map[int]nir.Instruction),
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			for _, d := range inst.Defs() {
				if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
					fi.defs[vr.ID] = inst
				}
			}
			switch x := inst.(type) {
			case *nir.ValDeclInst:
				if x.Name != "" {
					fi.declared[x.Name] = true
					if x.RegionBody {
						fi.regionBody[x.Name] = true
					}
					if x.BorrowSlot {
						// 借用视图不拥有对象：不释放是正确的，不算泄漏。
						fi.borrowSlot[x.Name] = true
					}
				}
			case *nir.DropInst:
				if x.VarName != "" {
					fi.dropped[x.VarName] = true
				}
			}
		}
	}
	return fi
}

// markersForFuncName 返回所有「语义层函数名与 nir 函数名点后缀匹配」的标记。
// 例：nir 名 `a.b.c` 匹配标记名 `a.b.c` / `b.c` / `c`。
// 本文件私有内部名 `pkg._f<hex>_name` 先归一化为 `pkg.name` 再匹配
// （与注入器 funcMatches 一致）。
func markersForFuncName(byFunc map[string][]*semantic.NodeMarker, fnName string) []*semantic.NodeMarker {
	var out []*semantic.NodeMarker
	add := func(n string) {
		out = append(out, byFunc[n]...)
		for i := 0; i < len(n); i++ {
			if n[i] == '.' {
				out = append(out, byFunc[n[i+1:]]...)
			}
		}
	}
	add(fnName)
	if norm := core.NormalizeFilePrivateQualified(fnName); norm != fnName {
		add(norm)
	}
	return out
}

// VerifyOwnedAccounting 在注入后的 NIR2 上复核拥有型值的释放覆盖。
func VerifyOwnedAccounting(m *nir.Module, markers *semantic.MemoryMarkers,
	extra []*semantic.MemoryMarkers) []OwnershipViolation {
	if m == nil {
		return nil
	}
	// 标记按「语义层函数名」索引；NIR 函数名逐条后缀匹配。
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

	var out []OwnershipViolation
	seen := make(map[string]bool)
	seenRelease := make(map[string]bool)
	seenAlloc := make(map[string]bool)
	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		mks := markersForFuncName(byFunc, fn.Name)
		// 泛型/函数值特化体：按 Module.MarkerFuncNames 映射回源码名。
		if mapped := m.MarkerFuncNameOf(fn.Name); mapped != fn.Name {
			mks = append(mks, markersForFuncName(byFunc, mapped)...)
		}
		fi := buildFnOwnershipInfo(fn)

		// ---- R1：需要释放的值必须有 DropInst ----
		for _, marker := range mks {
			if !marker.NeedDrop || marker.DropReason != semantic.DropScopeEnd {
				continue
			}
			// 闭包捕获按**值**复制（translator 的 captureOwnedCopy），源变量
			// 照常作用域收尾释放；只有「按身份共享、不复制也不释放」的
			// 资源包装捕获（NeedDrop=false）才豁免。
			if marker.VarName == "" || marker.IsMoved || (marker.Captured && !marker.NeedDrop) {
				continue
			}
			if !fi.declared[marker.VarName] {
				continue // 未在本函数声明（同名/特化表）
			}
			if fi.dropped[marker.VarName] {
				continue // 已释放
			}
			// 借用视图（`val p := xs[0]`）不拥有对象：不释放是正确的。
			if fi.borrowSlot[marker.VarName] || marker.Ownership == semantic.OwnAsBorrow {
				continue
			}
			hasHeap := semantic.DropTypeNeedsRelease(marker.DropType) ||
				semantic.DropTypeHasOwnedContainer(marker.DropType)
			if !hasHeap {
				continue // 纯值/标量：帧回收即可
			}
			key := fn.Name + "\x00" + marker.VarName
			if seen[key] {
				continue
			}
			seen[key] = true
			reason := fmt.Sprintf("标记需要释放但没有任何 DropInst（字段/本体不随 region 回滚；ownership=%d）", int(marker.Ownership))
			if fi.regionBody[marker.VarName] {
				reason = fmt.Sprintf("区域继承值的字段有独立堆内容，但注入器跳过了释放（泄漏；ownership=%d）", int(marker.Ownership))
			}
			out = append(out, OwnershipViolation{
				Func:   fn.Name,
				File:   fn.File,
				Var:    marker.VarName,
				Kind:   marker.DropKind,
				Reason: reason,
			})
		}

		// ---- R2：DropInst 必须对应可释放标记（悬垂侧） ----
		releasable := make(map[string]bool)
		for _, mk := range mks {
			if mk == nil || !mk.NeedDrop || mk.DropReason != semantic.DropScopeEnd {
				continue
			}
			if mk.VarName == "" || mk.IsMoved || (mk.Captured && !mk.NeedDrop) {
				continue
			}
			releasable[mk.VarName] = true
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				d, ok := inst.(*nir.DropInst)
				if !ok || d.VarName == "" || releasable[d.VarName] {
					continue
				}
				key := fn.Name + "\x00" + d.VarName
				if seenRelease[key] {
					continue
				}
				seenRelease[key] = true
				out = append(out, OwnershipViolation{
					Func:   fn.Name,
					File:   fn.File,
					Var:    d.VarName,
					Kind:   d.Kind,
					Reason: "释放了没有「需要释放」标记的值（已 move/被捕获/借用/区域本体 → 悬垂风险）",
				})
			}
		}

		// ---- R3：新建拥有型对象的绑定必须有归属标记 ----
		markedAlloc := make(map[string]bool)
		varMarkerInfo := make(map[string][]string)
		for _, mk := range mks {
			if mk.VarName == "" {
				continue
			}
			flags := ""
			if mk.NeedAlloc {
				flags += "alloc,"
				markedAlloc[mk.VarName] = true
			}
			if mk.NeedDrop {
				flags += "drop,"
			}
			if mk.IsMoved {
				flags += "moved,"
			}
			if mk.BorrowView || mk.ValueNoClone {
				flags += "view,"
			}
			if mk.Captured {
				flags += "captured,"
			}
			if flags == "" {
				flags = "-"
			}
			varMarkerInfo[mk.VarName] = append(varMarkerInfo[mk.VarName],
				mk.FuncName+"("+flags+")")
		}
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				vd, ok := inst.(*nir.ValDeclInst)
				if !ok || vd.Name == "" || vd.Name == "_" || strings.HasPrefix(vd.Name, "__") {
					continue // 编译器内部槽不参与
				}
				vr, ok := vd.Init.(*nir.VirtualRegister)
				if !ok || vr == nil {
					continue
				}
				if !ownerAllocInst(fi.defs[vr.ID]) {
					continue
				}
				key := fn.Name + "\x00" + vd.Name
				if markedAlloc[vd.Name] || seenAlloc[key] {
					continue
				}
				seenAlloc[key] = true
				reason := "拥有型分配没有任何归属标记（语义层漏标 → 泄漏/悬垂）"
				if mapped := m.MarkerFuncNameOf(fn.Name); mapped != fn.Name {
					reason += "；映射源码名：" + mapped
				}
				if infoList := varMarkerInfo[vd.Name]; len(infoList) > 0 {
					reason += "；本函数同名标记：" + strings.Join(infoList, " ")
				}
				out = append(out, OwnershipViolation{
					Func:   fn.Name,
					File:   fn.File,
					Var:    vd.Name,
					Kind:   "fresh",
					Reason: reason,
				})
			}
		}
		// ---- R4：临时拥有型对象必须被转移（无变量承载） ----
		out = append(out, verifyTemporaryOwnership(fn, fi)...)
		// ---- R5：类型驱动的释放覆盖（**不依赖语义层 NeedDrop 结论**） ----
		//
		// R1 的前提是「语义层说这个变量需要释放」。语义层一旦把
		// `NeedDrop` 判错（典型：`dropTypeNeedsRelease` 只看「堆内容」，
		// 对纯标量元素数组 `[]i64` 返回 false → 区域继承返回的结构体的
		// 容器字段本体被整条跳过），R1 就**看不见**这条变量 —— 泄漏被
		// 静默放行。
		//
		// 实测（2026-12-21）：把 InCallee 分支的 `dropTypeHasOwnedContainerIn`
		// 回退成 `dropTypeNeedsRelease`，`leak/inherited_container_field` 的
		// 探针依然 **rc=0**（S7 与 S8 都没报）——「无泄漏」全靠人工修对
		// 那一行，不是证明出来的。
		//
		// R5 把判据换成**类型事实**：类型本身带着「有没有独立堆内容 /
		// 容器本体」的 DropType（与 NeedDrop 无关，是类型描述）。若类型
		// 确有这类内容、变量仍持有所有权（未 move / 未捕获 / 非借用视图 /
		// 非 region 本体），就**必须**在某个 DropInst 或释放原语里出现；
		// 否则报错。这样「语义层漏标」会从「静默泄漏」变成编译错误。
		out = append(out, verifyDropCoverageByType(fn, fi, mks, seen)...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Func != out[j].Func {
			return out[i].Func < out[j].Func
		}
		return out[i].Var < out[j].Var
	})
	return out
}

// verifyDropCoverageByType R5：按**类型事实**复核释放覆盖（fail-closed）。
//
// 与 R1 的分工：R1 问「语义层说该释放的，释放了吗」；R5 问「类型说有
// 独立堆内容/容器本体的，释放了吗」——后者不采信 NeedDrop，所以语义层
// 判错时 R5 仍然报错（把静默泄漏变成编译失败）。
//
// 豁免条件（都与「这个变量是否需要自己释放」有关，不是标记的结论）：
//   - 未在本函数声明（同名/特化表）/ 已被 DropInst 或释放原语释放过；
//   - 借用视图（ValDeclInst.BorrowSlot / Ownership==OwnAsBorrow）：不拥有；
//   - 已 move（IsMoved）/ 被捕获（Captured）：所有权在别处；
//   - 类型不含独立堆内容（DropType 全标量 / inline 值结构体无字段资源）；
//   - 纯栈本体且无字段资源（DropType 判定）。
func verifyDropCoverageByType(fn *nir.Function, fi *fnOwnershipInfo,
	mks []*semantic.NodeMarker, seen map[string]bool) []OwnershipViolation {
	// 释放点集合：DropInst 的 VarName + 释放原语第一实参对应的变量名。
	released := make(map[string]bool)
	for name := range fi.dropped {
		released[name] = true
	}
	releasedByCall := releasedVarsByPrimitive(fn)

	// 同一变量名可能有多条 marker（声明点 + 该变量的借用/使用点）。
	// **必须聚合**：只取「碰到的第一条」会因 map 遍历无序而随机误报
	// （实测 compress.ZipCreate 的 `val f := files[i]`：借用视图标记
	//  BorrowView=true 与别的同名的标记混杂，取到后者就报泄漏）。
	byVar := make(map[string][]*semantic.NodeMarker)
	for _, mk := range mks {
		if mk == nil || mk.VarName == "" {
			continue
		}
		byVar[mk.VarName] = append(byVar[mk.VarName], mk)
	}

	var out []OwnershipViolation
	for name, group := range byVar {
		if name == "" || !fi.declared[name] {
			continue // 未在本函数声明
		}
		if released[name] || releasedByCall[name] {
			continue // 已释放
		}
		if fi.borrowSlot[name] {
			continue // 借用视图不拥有对象
		}
		// 任一 marker 说明「所有权不在本变量」→ 豁免。
		exempt := false
		var decl *semantic.NodeMarker
		for _, mk := range group {
			if mk.Ownership == semantic.OwnAsBorrow || mk.BorrowView ||
				mk.IsMoved || mk.Captured ||
				mk.DropperFn != "" || mk.PooledFree {
				exempt = true
				break
			}
			// 类型描述以「作用域结束释放」那条（声明点）为准。
			if mk.DropType != nil && (decl == nil || mk.DropReason == semantic.DropScopeEnd) {
				if decl == nil || mk.DropReason == semantic.DropScopeEnd {
					decl = mk
				}
			}
		}
		if exempt {
			continue
		}
		if decl == nil || decl.DropType == nil {
			continue // 没有类型描述 → 由 R3 报「漏标」
		}
		// **归属必须确实是「持有堆资源」**：语义层给元素/字段读出（值副本、
		// 借用视图）的 marker 是 OwnershipSet=false（未定型）或
		// 不持有资源的归属 —— 这类变量本来就不负责释放（实测
		// `val f := files[i]`（ZipFile 值结构体）与 `val p := ps[0]`）。
		// 只有「语义层明确判为拥有型」的变量才进入 R5 的义务集合。
		if !decl.OwnershipSet || !decl.Ownership.OwnsHeapResource() {
			continue
		}
		hasHeap := semantic.DropTypeNeedsRelease(decl.DropType) ||
			semantic.DropTypeHasOwnedContainer(decl.DropType)
		if !hasHeap {
			continue // 类型本身不含独立堆内容（纯标量/内联值无字段资源）
		}
		key := fn.Name + "\x00" + name
		if seen[key] {
			continue // R1 已报同一条（去重）
		}
		seen[key] = true
		out = append(out, OwnershipViolation{
			Func: fn.Name,
			File: fn.File,
			Var:  name,
			Kind: decl.DropKind,
			Reason: fmt.Sprintf("类型含独立堆内容/容器本体，但该变量没有任何释放点"+
				"（语义层 NeedDrop=%v droptype=%v；R5 按类型事实判定 → 泄漏）",
				decl.NeedDrop, string(decl.DropKind)),
		})
	}
	return out
}

// releasedVarsByPrimitive 直接调释放原语（nsoar_release_desc / drop_desc /
// free_body / array_free_storage / option_free / closure_release …）时，
// 第一实参对应的变量名集合。
func releasedVarsByPrimitive(fn *nir.Function) map[string]bool {
	out := make(map[string]bool)
	if fn == nil {
		return out
	}
	// VR → 变量名（ValRef / ValDecl 的结果）。
	vrName := make(map[int]string)
	vrAddr := make(map[int]string)
	for _, b := range fn.Blocks {
		for i, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ValRefInst:
				if x.Result != nil && x.Name != "" {
					vrName[x.Result.ID] = x.Name
				}
			case *nir.ValAddrInst:
				if x.Result != nil && x.Name != "" {
					vrAddr[x.Result.ID] = x.Name
				}
			case *nir.CallInst:
				if !dropPrimitive(x.Func) || len(x.Args) == 0 {
					continue
				}
				_ = i
				switch a := x.Args[0].(type) {
				case *nir.VarRef:
					if a.Name != "" {
						out[a.Name] = true
					}
				case *nir.VirtualRegister:
					if a != nil {
						if n, ok := vrName[a.ID]; ok {
							out[n] = true
						}
						if n, ok := vrAddr[a.ID]; ok {
							out[n] = true
						}
					}
				}
			}
		}
	}
	return out
}

// ownerAllocInst 该指令是否「新建拥有型对象」（标记覆盖检查用）。
func ownerAllocInst(d nir.Instruction) bool {
	switch x := d.(type) {
	case *nir.ArrNewInst, *nir.StructNewInst, *nir.MapNewInst:
		return true
	case *nir.CallInst:
		return ownerFreshCtor(x.Func)
	}
	return false
}

// ownerCloneCtor 深克隆构造函数：其**第一个实参是源对象**，克隆不消费源。
func ownerCloneCtor(name string) bool {
	switch name {
	case "nsoar_clone_desc", "nsoar_clone_desc_h", "nsoar_array_clone_new",
		"nsoar_map_clone_h", "nsoar_option_clone":
		return true
	}
	return false
}

// verifyTemporaryOwnership R4：没有变量承载的新建拥有型对象必须被**转移**。
//
// 「转移位置」= 返回、任意调用实参（被调方可能接管；保守不误报）、
// push/set/字段写/全局写/写变量槽/显式 drop/tuple.set/普通 store（槽位），
// 以及 val 绑定的初值（由 R1/R3 覆盖）。
// 只读使用（get/len/宿主位置）与「作为克隆源」都不消费对象——如果新建对象
// 只有这类使用，它永远不会被释放，即临时值泄漏。
func verifyTemporaryOwnership(fn *nir.Function, fi *fnOwnershipInfo) []OwnershipViolation {
	transferred := make(map[int]bool)
	// 地址↔整数/位转换不改变所有权：转换结果若被转移（存字段/返回/入容器），
	// 源对象同样算被转移。枚举/元组的 `ptrtoint` 打包就走这条路
	// （`makeBox` 把标签枚举本体按 i64 存进返回元组）。
	convSrc := make(map[int]int)
	add := func(v nir.Value) {
		if vr, ok := v.(*nir.VirtualRegister); ok && vr != nil {
			transferred[vr.ID] = true
		}
	}
	regOf := func(v nir.Value) int {
		if vr, ok := v.(*nir.VirtualRegister); ok && vr != nil {
			return vr.ID
		}
		return -1
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ReturnInst:
				add(x.Val)
			case *nir.CallInst:
				start := 0
				if ownerCloneCtor(x.Func) {
					start = 1 // 克隆源不算转移
				}
				for i := start; i < len(x.Args); i++ {
					add(x.Args[i])
				}
			case *nir.CallIndirectInst:
				for _, a := range x.Args {
					add(a)
				}
			case *nir.StateCallInst:
				for _, a := range x.Args {
					add(a)
				}
			case *nir.ArrPushInst:
				add(x.Val)
			case *nir.ArrSetInst:
				add(x.Val)
			case *nir.MapSetInst:
				add(x.Val)
			case *nir.StructSetInst:
				add(x.Val)
			case *nir.GlobalStoreInst:
				add(x.Val)
			case *nir.WriteInst:
				add(x.Val)
			case *nir.DropInst:
				add(x.Val)
			case *nir.TupleSetInst:
				add(x.Val)
			case *nir.StoreInst:
				add(x.Val)
			case *nir.ValDeclInst:
				add(x.Init)
			case *nir.PtrToIntInst:
				if r, s := regOf(x.Result), regOf(x.Ptr); r >= 0 && s >= 0 {
					convSrc[r] = s
				}
			case *nir.IntToPtrInst:
				if r, s := regOf(x.Result), regOf(x.IntVal); r >= 0 && s >= 0 {
					convSrc[r] = s
				}
			case *nir.BitcastInst:
				if r, s := regOf(x.Result), regOf(x.Val); r >= 0 && s >= 0 {
					convSrc[r] = s
				}
			}
		}
		if b.Terminator != nil {
			if r, ok := b.Terminator.(*nir.ReturnInst); ok {
				add(r.Val) // 终止指令不在 Instrs 里
			}
		}
	}
	// 转换链传递（到达定点：`ptrtoint → bitcast → 入容器`）。
	for changed := true; changed; {
		changed = false
		for r, s := range convSrc {
			if transferred[r] && !transferred[s] {
				transferred[s] = true
				changed = true
			}
		}
	}
	var out []OwnershipViolation
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if !ownerAllocInst(inst) {
				continue
			}
			var vr *nir.VirtualRegister
			switch x := inst.(type) {
			case *nir.ArrNewInst:
				vr = x.Result
			case *nir.StructNewInst:
				vr = x.Result
			case *nir.MapNewInst:
				vr = x.Result
			case *nir.CallInst:
				vr = x.Result
			}
			if vr == nil || transferred[vr.ID] {
				continue
			}
			// 作用域 arena 分配（ArrNew/StructNew RegionID>0、arena 构造函数）
			// 由 region 回滚整体回收，不需要逐个转移/释放。
			switch x := inst.(type) {
			case *nir.ArrNewInst:
				if x.RegionID > 0 {
					continue
				}
			case *nir.StructNewInst:
				if x.RegionID > 0 {
					continue
				}
			case *nir.CallInst:
				if ownerArenaCtor(x.Func) {
					continue
				}
			}
			kind := "temp"
			out = append(out, OwnershipViolation{
				Func:   fn.Name,
				File:   fn.File,
				Var:    fmt.Sprintf("v%d", vr.ID),
				Kind:   kind,
				Reason: "临时拥有型对象没有被转移/释放（只读使用或作为克隆源 → 泄漏）",
			})
		}
	}
	return out
}

// FormatOwnershipViolations 渲染逐条报告。
func FormatOwnershipViolations(vs []OwnershipViolation) string {
	var sb strings.Builder
	for _, v := range vs {
		sb.WriteString("  ")
		sb.WriteString(v.String())
		sb.WriteString("\n")
	}
	return sb.String()
}
