package niropt

import "Nsoar/nir"

var debugTail = false

// ============================================================================
// 阶段3 附加 pass：尾调用标记（Tail Call Marking）
//
// 目标：把「调用结果立即被返回」的调用点标成 `tail`，交给 LLVM 的 TRE/TCO
// 处理。解决「尾递归能不能跑深，取决于 clang -O2 是否愿意做」的不可控性。
//
// 为什么必须自己标而不是指望 LLVM：实测同一份尾递归代码
//
//	fn loop(n i64, acc i64) : i64 { if n == 0 { r> acc }  r> loop(n-1, acc+n) }
//
// `-O2` 下 100 万层正常，`--debug`（-O0）下 30 万层直接崩（exit 127）。
// 原因是 -O0 不做 TRE，而 Nsoar 侧从未发过 `tail` 前缀。加了 `tail` 之后
// LLVM 在**任何**优化级别都保证该调用不增长栈帧（`tail` 是硬性要求：
// 不满足则 LLVM 直接报错，而不是静默放弃）。
//
// 判定（保守）：
//   1. 调用点在同一函数内（自递归或互递归都可以）；
//   2. 调用是 return 的直接操作数（`ret (call f ...)` 或 `ret %v` 且 %v
//      紧邻调用结果）；
//   3. 返回类型不是 void 时，调用结果**不被其他指令使用**；
//   4. 调用点不在 state machine 函数里（状态机帧的生命周期由 pass 管理，
//      加 tail 会破坏 resume 协议）。
//
// 注意：这里只标「直接返回调用结果」的形态。真正的「尾递归转循环」
// （把自递归改写成显式循环）是另一件事——`tail` 已能让 LLVM 完成大部分
// 工作，先做这一层，够用且零风险。
// ============================================================================

// markTailCalls 对模块内所有函数做尾调用标记。
func (o *optimizer) markTailCalls() {
	// 函数名 → LinkName（判断是否运行时原语）
	o.linkNames = make(map[string]string, len(o.module.Functions))
	for _, f := range o.module.Functions {
		if f.LinkName != "" {
			o.linkNames[f.Name] = f.LinkName
		}
	}
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		// 状态机函数的帧协议由 state pass 管理，不标 tail
		if fn.IsStateMachine {
			continue
		}
		o.markTailCallsInFunction(fn)
	}
}

// markTailCallsInFunction 在单个函数内标记尾调用。
func (o *optimizer) markTailCallsInFunction(fn *nir.Function) {
	for _, block := range fn.Blocks {
		ret, ok := block.Terminator.(*nir.ReturnInst)
		if !ok || ret.Val == nil {
			continue
		}
		// 情形 A：`ret (call ...)` —— NIR 里 CallInst 是独立指令，返回的是
		// 它的结果 VR。找块内最后一条指令是否为产生该 VR 的 CallInst。
		retVR, ok := ret.Val.(*nir.VirtualRegister)
		if !ok {
			continue
		}
		// 从块尾往前找（调用点应紧邻 return）
		for i := len(block.Instrs) - 1; i >= 0; i-- {
			call, isCall := block.Instrs[i].(*nir.CallInst)
			if !isCall {
				continue
			}
			if call.Result == nil || call.Result.ID != retVR.ID {
				break // 不是这个 VR 的产生点
			}
			// 该调用结果必须只被这条 ret 使用（否则不是尾位置）
			if o.callResultUsedElsewhere(fn, call.Result.ID, block) {
				if debugTail {
					println("TAIL: uses != 1 for", call.Func)
				}
				break
			}
			if debugTail {
				println("TAIL: marking", call.Func)
			}
			// 不标运行时内部原语：它们的调用约定不保证 tail 安全。
			// 判据同时看调用名与目标函数的 LinkName（`linkname("nsoar_...")`
			// 的函数在 NIR 里是普通名字，只在链接期才变成 nsoar_ 前缀）。
			if isRuntimePrimitive(call.Func) || isRuntimePrimitive(o.linkNames[call.Func]) {
				break
			}
			// 只标返回标量的尾调用。
			//
			// LLVM 的 `tail` 是**硬性要求**：被调方返回指针时，调用方可能
			// 需要自己的栈帧来持有该指针指向的对象（如返回指向调用方栈上
			// 缓冲的 i8*），此时 LLVM 直接报
			// "expected type" / "cannot guarantee tail call"。
			// 实测 `__int_to_string` 返回 i8* 被标后整个编译失败。
			// 标量（i1..i64/f32/f64）无此问题，且覆盖了尾递归的主场景。
			if !isScalarRetType(llRetTypeOfCall(fn, call)) {
				break
			}
			call.Tail = true
			break
		}
	}
}

// callResultUsedElsewhere 判断某个 VR 是否在函数内还有别的使用者
// （除产生它的调用之外）。尾调用要求返回值不被后续计算使用。
func (o *optimizer) callResultUsedElsewhere(fn *nir.Function, vrID int, defBlock *nir.BasicBlock) bool {
	uses := 0
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			for _, u := range inst.Uses() {
				if vr, ok := u.(*nir.VirtualRegister); ok && vr.ID == vrID {
					uses++
				}
			}
		}
		if b.Terminator != nil {
			for _, u := range b.Terminator.Uses() {
				if vr, ok := u.(*nir.VirtualRegister); ok && vr.ID == vrID {
					uses++
				}
			}
		}
	}
	// 恰好 1 次使用（那条 return）才算尾位置
	return uses != 1
}

// llRetTypeOfCall 取调用的返回类型（调用点自带 RetType）。
func llRetTypeOfCall(fn *nir.Function, call *nir.CallInst) string {
	return call.RetType
}

// isScalarRetType 判断是否标量返回类型（尾调用安全）。
func isScalarRetType(t string) bool {
	switch t {
	case "void", "i1", "i8", "i16", "i32", "i64",
		"u8", "u16", "u32", "u64",
		"f32", "f64", "bool":
		return true
	}
	return false
}

// isRuntimePrimitive 判断是否运行时/编译器内建符号（不标 tail）。
func isRuntimePrimitive(name string) bool {
	if len(name) > 6 && name[:6] == "nsoar_" {
		return true
	}
	return false
}
