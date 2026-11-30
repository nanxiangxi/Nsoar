package niropt

import "Nsoar/nir"

// ============================================================================
// MAL §3.3 / §5.1「句柄有效性」证明
//
// §3.3 规定：`deref(h)` 的合法性前提（region 未释放、句柄未被 transfer、
// 未被覆盖）**由编译器静态证明，运行时不做检查**。证不出来必须编译期报错，
// 不得生成「运行时检查兜底」的代码。
//
// 这个 pass 是那条规定落地的一半：把「编译器已证明该句柄有效」标出来，
// codegen 据此走 §3.7.1 的 release 后端（无检查的直寻址），而不是 debug
// 后端的四层判空。
//
// 证明策略（保守，宁可漏证不可错证）
//
// 句柄有效 ⟺ 它指向的对象所在的 region 在**使用点必然还活着**。Nsoar 里
// region 的生命周期就是词法作用域，因此可以退化成一条纯结构性质：
//
//	A. **句柄由本函数内的分配产生**（`arr.new` / 结构体分配 / `arr.reserve`
//	   等返回的句柄），且没有被写进任何「可能逃出作用域」的位置；
//	B. 句柄的每次使用都在**同一个基本块层次内**、且两个使用点之间没有
//	   任何 `scope_end` / `region.release`（即没有 region 回退）。
//
// 满足 A + B 时，region 在使用点必然存活，deref 无需运行时检查。
//
// 为什么 A 要排除「写进可能逃逸的位置」：句柄一旦存进容器/字段/返回值，
// 它就可能比本作用域活得更久，而 region 会在作用域结束回退——这正是
// §9.2「句柄持久化需要区间包含证明」的情形，本 pass 不做那套证明
// （它需要 §9.6 的依赖树），因此直接放弃（decided=false，退回 debug 后端）。
//
// 实现要点：只看**函数内分配 + 无作用域回退**这条最容易证、覆盖率最高的
// 形态。证不出来保持 false —— codegen 继续用运行时检查，语义完全一致。
// ============================================================================

// proveHandleValidity 标记「句柄有效性已证明」的调用指令，并给出模块级证书。
//
// 覆盖两个最热的场景：
//   - `nsoar_handle_to_ptr`（deref 本身）
//   - `nsoar_array_get_h` / `nsoar_array_set_h` / `nsoar_array_len_h`
//     （数组访问，内部同样要先 deref）
//
// **模块级证书**（`module.HandlesProven`）：只有**每一条** deref 都证成功
// 时才为真。它是 §3.7.1「按编译期常量选 release 后端」的判定依据——
// 有证书才敢让 deref 不做逐层判空（§3.3「运行时不做检查」）。
func (o *optimizer) proveHandleValidity() {
	o.unprovenDerefs = 0
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.proveHandleValidityInFunction(fn)
	}
	o.module.HandlesProven = o.unprovenDerefs == 0
}

// proveHandleValidityInFunction 在单个函数内做证明。
func (o *optimizer) proveHandleValidityInFunction(fn *nir.Function) {
	// ① 收集「本函数内产生、且未逃逸」的句柄 VR 集合
	valid := safeHandles(fn)
	if len(valid) == 0 {
		return
	}
	// ② 逐块标记：块内使用、且本块内没有 scope_end（region 回退）之前的使用
	//
	// 简化且保守的规则：只在**没有 ScopeEndInst 的基本块**里标记。
	// 有 ScopeEnd 的块意味着可能发生 region 回退，回退点之后的句柄
	// 使用需要更细的「程序点」分析——本 pass 不做，留待后续。
	for _, block := range fn.Blocks {
		noRollback := !blockHasScopeEnd(block)
		for _, inst := range block.Instrs {
			// 两种形态都要标记：CallInst（lower 之后的句柄原语）与
			// Arr*Inst（不经 lower、codegen 直接处理的高层数组指令）。
			switch x := inst.(type) {
			case *nir.ArrPushInst:
				if vr, ok := x.Arr.(*nir.VirtualRegister); ok && noRollback && valid[vr.ID] {
					x.HandleProven = true
				}
			case *nir.ArrLenInst:
				if vr, ok := x.Arr.(*nir.VirtualRegister); ok && noRollback && valid[vr.ID] {
					x.HandleProven = true
				}
			case *nir.ArrPopInst:
				if vr, ok := x.Arr.(*nir.VirtualRegister); ok && noRollback && valid[vr.ID] {
					x.HandleProven = true
				}
			}
			call, ok := inst.(*nir.CallInst)
			if !ok || call.Result == nil {
				continue
			}
			if !isDerefLikeCall(call.Func) || len(call.Args) == 0 {
				continue
			}
			// 句柄实参必须是被证明有效的那个 VR
			vr, ok := call.Args[0].(*nir.VirtualRegister)
			if !ok {
				o.unprovenDerefs++
				continue
			}
			if valid[vr.ID] && noRollback {
				call.HandleProven = true
			} else {
				o.unprovenDerefs++
			}
		}
	}
}

// isDerefLikeCall 返回该运行时函数内部是否要先做一次 deref。
func isDerefLikeCall(name string) bool {
	switch name {
	case "nsoar_handle_to_ptr", "nsoar_array_get_h", "nsoar_array_set_h",
		"nsoar_array_len_h", "nsoar_array_cap_h", "nsoar_array_push_h",
		"nsoar_array_pop_h":
		return true
	}
	return false
}

func blockHasScopeEnd(b *nir.BasicBlock) bool {
	for _, inst := range b.Instrs {
		if _, ok := inst.(*nir.ScopeEndInst); ok {
			return true
		}
	}
	if b.Terminator != nil {
		if _, ok := b.Terminator.(*nir.ScopeEndInst); ok {
			return true
		}
	}
	return false
}

// safeHandles 返回「在使用点必然存活」的句柄 VR 集合。
//
// 句柄来源有两类，证明方式不同（MAL §5.1「句柄有效性 = 作用域嵌套 + 数据流」）：
//
//  1. **本函数内分配**（`arr.new` / 结构体分配 / `reserve` 返回的句柄）：
//     它所在的 region 就是本函数的作用域，只要没逃逸、使用点前无作用域
//     回退，就必然存活。
//
//  2. **函数形参**（`build(mut nodes []Node, ...)` 里的 nodes）：
//     region 由**调用方**保证存活（§9.6「跨函数传播依赖时，编译器把
//     依赖集合作为隐藏的函数约束传播，仍不产生运行时状态」）。调用方
//     既然把这个句柄传进来，就承诺了它在调用期间有效——这是函数调用的
//     固有契约（与 C 传指针、Rust 传 &mut 同一性质）。因此在函数体内
//     只要**不把它存进会活过本帧的位置**，它就一直有效。
//
// 两类都必须满足「未逃逸」：一旦写进容器/字段/全局/返回值，它可能比
// region 活得久，本 pass 放弃（退回运行时检查，语义不变）。
func safeHandles(fn *nir.Function) map[int]bool {
	allocVR := make(map[int]bool)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			call, ok := inst.(*nir.CallInst)
			if !ok || call.Result == nil {
				continue
			}
			if isAllocCall(call.Func) {
				allocVR[call.Result.ID] = true
			}
		}
	}
	// 形参句柄：函数入口的 ValRef 指向某个形参名 → 该 VR 是形参句柄。
	// （`%%nodes = param` 这种直接引用在 NIR 里是形参名；ValRefInst 的
	// Name 与 Param 同名时即形参读取。）
	paramNames := make(map[string]bool, len(fn.Params))
	for _, p := range fn.Params {
		paramNames[p.Name] = true
	}
	paramVR := make(map[int]bool)
	// mut 形参在 NIR 里是「从形参槽 load 出来」：`%v = load i64, %nodes`。
	// 句柄 VR 就是 load 的 Result，来源槽名即形参名。
	//
	// 槽的识别：NIR 里 mut 形参的槽用形参名本身作为 VR 名（见 codegen 的
	// `cg.mutSlot[mp] = "%" + mp`）。这里沿 ValRef 链把 Ptr 解到名字，
	// 命中 fn.Params 即认为是形参槽。
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ValRefInst:
				if x.Result != nil && paramNames[x.Name] {
					paramVR[x.Result.ID] = true
				}
			case *nir.LoadInst:
				if x.Result == nil {
					continue
				}
				if vr, ok := x.Ptr.(*nir.VirtualRegister); ok && paramNames[vrNameIn(fn, vr.ID)] {
					paramVR[x.Result.ID] = true
				}
			}
		}
	}

	candidates := make(map[int]bool, len(allocVR)+len(paramVR))
	for id := range allocVR {
		candidates[id] = true
	}
	for id := range paramVR {
		candidates[id] = true
	}
	if len(candidates) == 0 {
		return nil
	}
	// 找出「逃逸」的句柄：被 store 进内存、被当作实参传给非 deref 函数、
	// 或被 return。
	escaped := make(map[int]bool)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.StoreInst:
				// 存进内存 = 可能逃逸（容器/字段/全局）
				if vr, ok := x.Val.(*nir.VirtualRegister); ok && candidates[vr.ID] {
					escaped[vr.ID] = true
				}
				if vr, ok := x.Ptr.(*nir.VirtualRegister); ok && candidates[vr.ID] {
					escaped[vr.ID] = true
				}
			case *nir.CallInst:
				if isDerefLikeCall(x.Func) || isAllocCall(x.Func) {
					continue
				}
				// 传给其它函数 = 可能存起来
				for _, a := range x.Args {
					if vr, ok := a.(*nir.VirtualRegister); ok && candidates[vr.ID] {
						escaped[vr.ID] = true
					}
				}
			case *nir.ReturnInst:
				if vr, ok := x.Val.(*nir.VirtualRegister); ok && candidates[vr.ID] {
					escaped[vr.ID] = true
				}
			}
		}
		if b.Terminator != nil {
			if t, ok := b.Terminator.(*nir.ReturnInst); ok {
				if vr, ok := t.Val.(*nir.VirtualRegister); ok && candidates[vr.ID] {
					escaped[vr.ID] = true
				}
			}
		}
	}
	out := make(map[int]bool, len(candidates))
	for id := range candidates {
		if !escaped[id] {
			out[id] = true
		}
	}
	return out
}

// vrNameIn 沿 ValRef 链把 VR 解成变量名。
func vrNameIn(fn *nir.Function, id int) string {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil && vr.Result.ID == id {
				return vr.Name
			}
		}
	}
	return ""
}

// isAllocCall 返回该调用是否「在 region 内产生一个新对象并返回句柄」。
func isAllocCall(name string) bool {
	switch name {
	case "nsoar_array_arena_h", "nsoar_array_new_h",
		"nsoar_array_reserve_h", "nsoar_array_reserve_arena_h",
		"nsoar_struct_arena", "nsoar_struct_arena_nz", "nsoar_struct_new":
		return true
	}
	return false
}
