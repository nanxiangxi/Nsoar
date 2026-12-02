package niropt

import (
	"Nsoar/nir"
	"os"
)

// ============================================================================
// 常量折叠 + 简单函数内联（NIR2 上运行，DCE 之前）
//
// 折叠：块内对纯算术/比较/位运算指令做编译期求值与恒等简化
// 内联：把"单块、纯运算、无调用、无内存操作"的小函数在调用点展开，
//       使折叠能跨函数传播（如 double(21) → 42）
// ============================================================================

// maxVRID 扫描模块中最大的虚拟寄存器 ID
func maxVRID(module *nir.Module) int {
	m := 0
	for _, fn := range module.Functions {
		for _, block := range fn.Blocks {
			for _, inst := range block.Instrs {
				for _, def := range inst.Defs() {
					if vr, ok := def.(*nir.VirtualRegister); ok && vr.ID >= m {
						m = vr.ID + 1
					}
				}
			}
			if block.Terminator != nil {
				for _, def := range block.Terminator.Defs() {
					if vr, ok := def.(*nir.VirtualRegister); ok && vr.ID >= m {
						m = vr.ID + 1
					}
				}
			}
		}
	}
	return m
}

// rewriteOperands 用替换表重写指令的操作数
func rewriteOperands(inst nir.Instruction, subst map[int]nir.Value) {
	rw := func(v nir.Value) nir.Value {
		if vr, ok := v.(*nir.VirtualRegister); ok && vr != nil {
			if sub, ok := subst[vr.ID]; ok {
				return sub
			}
		}
		return v
	}
	switch i := inst.(type) {
	case *nir.AddInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.SubInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.MulInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.DivInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.ModInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.ICmpInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.FCmpInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.AndInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.OrInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.NotInst:
		i.Val = rw(i.Val)
	case *nir.BitAndInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.BitOrInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.BitXorInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.BitNotInst:
		i.Val = rw(i.Val)
	case *nir.ShlInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.ShrInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.CallInst:
		for j := range i.Args {
			i.Args[j] = rw(i.Args[j])
		}
	case *nir.CallIndirectInst:
		i.FnPtr = rw(i.FnPtr)
		for j := range i.Args {
			i.Args[j] = rw(i.Args[j])
		}
	case *nir.ReturnInst:
		if i.Val != nil {
			i.Val = rw(i.Val)
		}
	case *nir.CondBranchInst:
		i.Cond = rw(i.Cond)
	case *nir.StoreInst:
		i.Val, i.Ptr = rw(i.Val), rw(i.Ptr)
	case *nir.DropInst:
		if i.Val != nil {
			i.Val = rw(i.Val)
		}
	case *nir.ValDeclInst:
		if i.Init != nil {
			i.Init = rw(i.Init)
		}
	case *nir.WriteInst:
		i.Val = rw(i.Val)
	case *nir.GlobalStoreInst:
		i.Val = rw(i.Val)
	case *nir.ArrGetInst:
		i.Arr, i.Index = rw(i.Arr), rw(i.Index)
	case *nir.ArrSetInst:
		i.Arr, i.Index, i.Val = rw(i.Arr), rw(i.Index), rw(i.Val)
	case *nir.ArrReserveInst:
		// 漏掉这一条会让 `nodes.reserve(1 << 21)` 的实参停在已被折叠删除的
		// VR 上——codegen 照着生成一个从未定义过的 SSA 名，LLVM 报
		// "use of undefined value"。
		i.Arr, i.N = rw(i.Arr), rw(i.N)
	case *nir.ArrLenInst:
		i.Arr = rw(i.Arr)
	case *nir.ArrPushInst:
		i.Arr, i.Val = rw(i.Arr), rw(i.Val)
	case *nir.ArrPopInst:
		i.Arr = rw(i.Arr)
	case *nir.ArrRemoveInst:
		i.Arr, i.Index = rw(i.Arr), rw(i.Index)
	case *nir.MapGetInst:
		i.Map, i.Key = rw(i.Map), rw(i.Key)
	case *nir.MapSetInst:
		i.Map, i.Key, i.Val = rw(i.Map), rw(i.Key), rw(i.Val)
	case *nir.MapDelInst:
		i.Map, i.Key = rw(i.Map), rw(i.Key)
	case *nir.MapHasInst:
		i.Map, i.Key = rw(i.Map), rw(i.Key)
	case *nir.MapLenInst:
		i.Map = rw(i.Map)
	case *nir.MapKeysInst:
		i.Map = rw(i.Map)
	case *nir.MapValuesInst:
		i.Map = rw(i.Map)
	case *nir.StructGetInst:
		i.Obj = rw(i.Obj)
	case *nir.StructSetInst:
		i.Obj, i.Val = rw(i.Obj), rw(i.Val)
	case *nir.StrConcatInst:
		i.LHS, i.RHS = rw(i.LHS), rw(i.RHS)
	case *nir.StrLenInst:
		i.Str = rw(i.Str)
	case *nir.PtrToIntInst:
		i.Ptr = rw(i.Ptr)
	case *nir.IntToPtrInst:
		i.IntVal = rw(i.IntVal)
	case *nir.AtomicInst:
		if i.Ptr != nil {
			i.Ptr = rw(i.Ptr)
		}
		if i.A != nil {
			i.A = rw(i.A)
		}
		if i.B != nil {
			i.B = rw(i.B)
		}
	case *nir.SitToFpInst:
		i.Val = rw(i.Val)
	case *nir.FPToSiInst:
		i.Val = rw(i.Val)
	case *nir.BitcastInst:
		i.Val = rw(i.Val)
	case *nir.TruncInst:
		i.Val = rw(i.Val)
	case *nir.SExtInst:
		i.Val = rw(i.Val)
	case *nir.ZExtInst:
		i.Val = rw(i.Val)
	case *nir.FPExtInst:
		i.Val = rw(i.Val)
	case *nir.FPTruncInst:
		i.Val = rw(i.Val)
	case *nir.TupleSetInst:
		i.Buffer = rw(i.Buffer)
		i.Val = rw(i.Val)
	case *nir.TupleGetInst:
		i.Buffer = rw(i.Buffer)
	case *nir.LoadInst:
		i.Ptr = rw(i.Ptr)
	case *nir.ArrNewInst:
		if i.Size != nil {
			i.Size = rw(i.Size)
		}
	case *nir.StructNewInst:
		for j := range i.Fields {
			if i.Fields[j] != nil {
				i.Fields[j] = rw(i.Fields[j])
			}
		}
	}
}

// asInt 取整数常量。
//
// 128 位常量（ConstInt.BigVal 非空）**不参与折叠**：Val 字段对它无意义
// （字面量超出 int64 时 Val 为 0），按 Val 折叠会把
// `170141183460469231731687303715884105727 - 100` 算成 `-100`（D378）。
// 返回 ok=false 让调用方跳过折叠，交由 LLVM 在 i128 上处理常量。
func asInt(v nir.Value) (int64, bool) {
	c, ok := v.(*nir.ConstInt)
	if !ok || c.BigVal != "" {
		return 0, false
	}
	return c.Val, true
}

// asBool 取布尔常量
func asBool(v nir.Value) (bool, bool) {
	c, ok := v.(*nir.ConstBool)
	if !ok {
		return false, false
	}
	return c.Val, true
}

// asFloat 取浮点常量
func asFloat(v nir.Value) (float64, bool) {
	c, ok := v.(*nir.ConstFloat)
	if !ok {
		return 0, false
	}
	return c.Val, true
}

// tryFoldIntBinop 整数二元运算折叠（lhs, rhs 已是原始操作数）
// 返回 (结果, 是否折叠)
func tryFoldIntBinop(op string, lhs, rhs nir.Value) (nir.Value, bool) {
	l, lok := asInt(lhs)
	r, rok := asInt(rhs)
	// 恒等简化（无需两侧都是常量）
	switch op {
	case "add":
		if rok && r == 0 {
			return lhs, true
		}
		if lok && l == 0 {
			return rhs, true
		}
	case "mul":
		if rok && r == 1 {
			return lhs, true
		}
		if lok && l == 1 {
			return rhs, true
		}
		if (rok && r == 0) || (lok && l == 0) {
			return &nir.ConstInt{Val: 0}, true
		}
	case "sub":
		if rok && r == 0 {
			return lhs, true
		}
	}
	if !lok || !rok {
		return nil, false
	}
	switch op {
	case "add":
		return &nir.ConstInt{Val: l + r}, true
	case "sub":
		return &nir.ConstInt{Val: l - r}, true
	case "mul":
		return &nir.ConstInt{Val: l * r}, true
	case "div":
		if r == 0 {
			return nil, false // 除零交给运行时（保持现有行为）
		}
		return &nir.ConstInt{Val: l / r}, true
	case "mod":
		if r == 0 {
			return nil, false
		}
		return &nir.ConstInt{Val: l % r}, true
	case "shl":
		if r < 0 || r > 63 {
			return nil, false
		}
		return &nir.ConstInt{Val: l << uint(r)}, true
	case "shr":
		if r < 0 || r > 63 {
			return nil, false
		}
		return &nir.ConstInt{Val: l >> uint(r)}, true // 算术右移（Go int64 >> 即 ashr）
	}
	return nil, false
}

// tryFoldICmp 整数比较折叠
func tryFoldICmp(cond string, lhs, rhs nir.Value) (nir.Value, bool) {
	// x == x → true / x != x → false（SSA 单赋值，同一 VR 必同值）
	if lv, ok := lhs.(*nir.VirtualRegister); ok {
		if rv, ok := rhs.(*nir.VirtualRegister); ok && lv.ID == rv.ID {
			switch cond {
			case "eq", "sle", "sge":
				return &nir.ConstBool{Val: true}, true
			case "ne", "slt", "sgt":
				return &nir.ConstBool{Val: false}, true
			}
		}
	}
	l, lok := asInt(lhs)
	r, rok := asInt(rhs)
	if !lok || !rok {
		return nil, false
	}
	switch cond {
	case "eq":
		return &nir.ConstBool{Val: l == r}, true
	case "ne":
		return &nir.ConstBool{Val: l != r}, true
	case "slt":
		return &nir.ConstBool{Val: l < r}, true
	case "sgt":
		return &nir.ConstBool{Val: l > r}, true
	case "sle":
		return &nir.ConstBool{Val: l <= r}, true
	case "sge":
		return &nir.ConstBool{Val: l >= r}, true
	}
	return nil, false
}

// tryFoldFCmp 浮点比较折叠
func tryFoldFCmp(cond string, lhs, rhs nir.Value) (nir.Value, bool) {
	l, lok := asFloat(lhs)
	r, rok := asFloat(rhs)
	if !lok || !rok {
		return nil, false
	}
	switch cond {
	case "oeq":
		return &nir.ConstBool{Val: l == r}, true
	case "one":
		return &nir.ConstBool{Val: l != r}, true
	case "olt":
		return &nir.ConstBool{Val: l < r}, true
	case "ogt":
		return &nir.ConstBool{Val: l > r}, true
	case "ole":
		return &nir.ConstBool{Val: l <= r}, true
	case "oge":
		return &nir.ConstBool{Val: l >= r}, true
	}
	return nil, false
}

// foldBlock 单个基本块的常量折叠与恒等简化
func (o *optimizer) foldBlock(block *nir.BasicBlock, crossBlock map[int]bool) {
	subst := make(map[int]nir.Value)
	var keep []nir.Instruction

	for _, inst := range block.Instrs {
		rewriteOperands(inst, subst)

		// 128 位整数运算不在此处折叠：tryFoldIntBinop 用 int64 计算，
		// 会把 `i128 常量 + 1` 折成 i64 回绕值（实测 val x i128 =
		// maxi64 + 1 变成 -2^63）。留给 LLVM 用真正的 i128 常量折叠。
		if is128IntInst(inst) {
			keep = append(keep, inst)
			continue
		}

		// 尝试折叠
		var result *nir.VirtualRegister
		var folded nir.Value
		switch i := inst.(type) {
		case *nir.AddInst:
			result = i.Result
			folded, _ = tryFoldIntBinop("add", i.LHS, i.RHS)
		case *nir.SubInst:
			result = i.Result
			folded, _ = tryFoldIntBinop("sub", i.LHS, i.RHS)
		case *nir.MulInst:
			result = i.Result
			folded, _ = tryFoldIntBinop("mul", i.LHS, i.RHS)
		case *nir.DivInst:
			result = i.Result
			folded, _ = tryFoldIntBinop("div", i.LHS, i.RHS)
		case *nir.ModInst:
			result = i.Result
			folded, _ = tryFoldIntBinop("mod", i.LHS, i.RHS)
		case *nir.ShlInst:
			result = i.Result
			folded, _ = tryFoldIntBinop("shl", i.LHS, i.RHS)
		case *nir.ShrInst:
			result = i.Result
			folded, _ = tryFoldIntBinop("shr", i.LHS, i.RHS)
		case *nir.ICmpInst:
			result = i.Result
			folded, _ = tryFoldICmp(i.Cond, i.LHS, i.RHS)
		case *nir.FCmpInst:
			result = i.Result
			folded, _ = tryFoldFCmp(i.Cond, i.LHS, i.RHS)
		case *nir.AndInst:
			result = i.Result
			if l, ok := asBool(i.LHS); ok {
				if !l {
					folded = &nir.ConstBool{Val: false}
				} else if r, ok2 := asBool(i.RHS); ok2 {
					folded = &nir.ConstBool{Val: r}
				}
			} else if r, ok := asBool(i.RHS); ok && !r {
				folded = &nir.ConstBool{Val: false}
			}
		case *nir.OrInst:
			result = i.Result
			if l, ok := asBool(i.LHS); ok {
				if l {
					folded = &nir.ConstBool{Val: true}
				} else if r, ok2 := asBool(i.RHS); ok2 {
					folded = &nir.ConstBool{Val: r}
				}
			} else if r, ok := asBool(i.RHS); ok && r {
				folded = &nir.ConstBool{Val: true}
			}
		case *nir.NotInst:
			result = i.Result
			if v, ok := asBool(i.Val); ok {
				folded = &nir.ConstBool{Val: !v}
			}
		case *nir.BitAndInst:
			result = i.Result
			if l, lok := asInt(i.LHS); lok {
				if l == 0 {
					folded = &nir.ConstInt{Val: 0}
				} else if r, rok := asInt(i.RHS); rok {
					folded = &nir.ConstInt{Val: l & r}
				}
			} else if r, rok := asInt(i.RHS); rok && r == 0 {
				folded = &nir.ConstInt{Val: 0}
			}
		case *nir.BitOrInst:
			result = i.Result
			if l, lok := asInt(i.LHS); lok {
				if l == -1 {
					folded = &nir.ConstInt{Val: -1}
				} else if r, rok := asInt(i.RHS); rok {
					folded = &nir.ConstInt{Val: l | r}
				}
			} else if r, rok := asInt(i.RHS); rok && r == -1 {
				folded = &nir.ConstInt{Val: -1}
			}
		case *nir.BitXorInst:
			result = i.Result
			if l, lok := asInt(i.LHS); lok {
				if r, rok := asInt(i.RHS); rok {
					folded = &nir.ConstInt{Val: l ^ r}
				} else if l == 0 {
					folded = rhs2(i.RHS)
				}
			} else if r, rok := asInt(i.RHS); rok && r == 0 {
				folded = i.LHS
			}
		case *nir.BitNotInst:
			result = i.Result
			if v, ok := asInt(i.Val); ok {
				folded = &nir.ConstInt{Val: ^v}
			}
		}

		// 结果被其他基本块使用时不折叠：subst 只在当前块生效，
		// 删除定义会让后续块引用未定义值（切片动态范围曾因此生成非法 IR）。
		if result != nil && folded != nil && !crossBlock[result.ID] {
			subst[result.ID] = folded
			continue // 删除已折叠指令
		}
		keep = append(keep, inst)
	}

	block.Instrs = keep
	// 终结指令操作数重写（如条件已折叠为常量 → 保留 CondBranch，DCE 后由 LLVM 优化）
	if block.Terminator != nil {
		rewriteOperands(block.Terminator, subst)
	}
}

// rhs2 帮助函数：x ^ 0 → x
func rhs2(v nir.Value) nir.Value { return v }

// ============================================================================
// 简单函数内联
// ============================================================================

// canInline 判断函数是否可内联：
//   - 单基本块、≤8 条指令
//   - 只含纯运算指令（算术/比较/位运算）与参数引用（ValRefInst）
//   - 以 return 结尾，无调用、无内存操作、无控制流
func canInline(fn *nir.Function) bool {
	if fn == nil || fn.IsIntrinsic || len(fn.Blocks) != 1 {
		if fn != nil && os.Getenv("NSOAR_INL_DEBUG") != "" {
			println("  reject", fn.Name, "blocks=", len(fn.Blocks), "intrinsic=", fn.IsIntrinsic)
		}
		return false
	}
	// **多返回值函数不能内联**：它们走 sret ABI（第一个参数是 __retptr，
	// 结果写进调用方给的缓冲），内联后这个隐含契约无处安放——实测
	// `fn f():(i64,string)!E { r> E::Bad }` 被内联后，`f() !>` 处的
	// 错误元组取值 VR 失去定义（LLVM 报 use of undefined value）。
	if len(fn.MultiRetTypes) > 0 {
		if os.Getenv("NSOAR_INL_DEBUG") != "" {
			println("  reject", fn.Name, "multi-return")
		}
		return false
	}
	// 带错误返回的函数同理：失败路径要写出错误槽，不是纯运算。
	if fn.ErrorType != "" {
		if os.Getenv("NSOAR_INL_DEBUG") != "" {
			println("  reject", fn.Name, "returns error")
		}
		return false
	}
	block := fn.Blocks[0]
	// 上限 20：典型的小工具函数（`rotr` 那种位运算）源码只有几个运算，
	// 但窄类型的每次读写都要 `trunc` / `sext` / `zext` 往返，实测 14 条。
	// 8 条的上限把这些函数全挡在门外，而它们的体积小到内联后不影响
	// 指令缓存——见 sha256 的 rotr（每轮压缩调用 6 次）。
	if len(block.Instrs) > 20 {
		if os.Getenv("NSOAR_INL_DEBUG") != "" {
			println("  reject", fn.Name, "too many instrs=", len(block.Instrs))
		}
		return false
	}
	for _, inst := range block.Instrs {
		switch inst.(type) {
		case *nir.AddInst, *nir.SubInst, *nir.MulInst, *nir.DivInst, *nir.ModInst,
			*nir.ICmpInst, *nir.FCmpInst, *nir.AndInst, *nir.OrInst, *nir.NotInst,
			*nir.BitAndInst, *nir.BitOrInst, *nir.BitXorInst, *nir.BitNotInst,
			*nir.ShlInst, *nir.ShrInst, *nir.ValRefInst,
			// 窄整数往返（u32 ↔ 内部 i64 载体）：纯无副作用转换
			*nir.TruncInst, *nir.SExtInst, *nir.ZExtInst, *nir.BitcastInst,
			// 函数级作用域书签（Arena=false 时不产生任何分配，纯标记）
			*nir.ScopeBeginInst, *nir.ScopeEndInst:
			// 纯指令
		default:
			if os.Getenv("NSOAR_INL_DEBUG") != "" {
				println("  reject", fn.Name, "bad inst:", inst.String())
			}
			return false
		}
	}
	if _, ok := block.Terminator.(*nir.ReturnInst); !ok {
		return false
	}
	return true
}

// inlineCalls 在单个函数内展开对候选函数的调用
func (o *optimizer) inlineCalls(fn *nir.Function, candidates map[string]*nir.Function) {
	for _, block := range fn.Blocks {
		subst := make(map[int]nir.Value) // 调用结果 VR → 替换值
		var out []nir.Instruction

		for _, inst := range block.Instrs {
			rewriteOperands(inst, subst)

			call, isCall := inst.(*nir.CallInst)
			if !isCall {
				out = append(out, inst)
				continue
			}
			callee := candidates[call.Func]
			if os.Getenv("NSOAR_INL_DEBUG") != "" && callee != nil {
				println("  call:", call.Func, "args=", len(call.Args), "params=", len(callee.Params))
			}
			if callee == nil || len(call.Args) != len(callee.Params) {
				out = append(out, inst)
				continue
			}

			// 参数映射：被调用函数参数名 → 调用实参
			pmap := make(map[string]nir.Value, len(callee.Params))
			for i, p := range callee.Params {
				pmap[p.Name] = call.Args[i]
			}

			// 克隆被调用函数体（ValRefInst 参数引用直接映射为实参，不生成指令）
			vmap := make(map[int]nir.Value)
			cblock := callee.Blocks[0]
			for _, ci := range cblock.Instrs {
				if vrRef, ok := ci.(*nir.ValRefInst); ok {
					if arg, ok := pmap[vrRef.Name]; ok {
						vmap[vrRef.Result.ID] = arg
					}
					continue // 参数引用无需克隆
				}
				// 函数级作用域书签在被调方是「自己的帧」，内联后由调用方的
				// 作用域承担——直接丢弃，不参与克隆（它不是可执行指令）。
				switch sc := ci.(type) {
				case *nir.ScopeBeginInst:
					if sc.RegionID <= 0 {
						continue
					}
				case *nir.ScopeEndInst:
					continue
				}
				clone := clonePureInst(ci, vmap, &o.vrNext)
				if clone == nil {
					out = append(out, inst) // 克隆失败：保留原调用
					goto nextInst
				}
				out = append(out, clone)
			}

			// 返回值 → 调用结果的替换
			if call.Result != nil {
				ret := cblock.Terminator.(*nir.ReturnInst)
				if ret.Val != nil {
					v := ret.Val
					if vr, ok := v.(*nir.VirtualRegister); ok {
						if sub, ok := vmap[vr.ID]; ok {
							v = sub
						}
					}
					subst[call.Result.ID] = v
				} else {
					subst[call.Result.ID] = &nir.ConstInt{Val: 0}
				}
			}
			// 调用指令本身不输出（内联完成）
			continue
		nextInst:
		}

		// 重写终结指令操作数
		if block.Terminator != nil {
			rewriteOperands(block.Terminator, subst)
		}
		block.Instrs = out
	}
}

// clonePureInst 克隆一条纯指令（分配新 VR，替换操作数）
func clonePureInst(inst nir.Instruction, vmap map[int]nir.Value, nextVR *int) nir.Instruction {
	newVR := func(old *nir.VirtualRegister) *nir.VirtualRegister {
		vr := &nir.VirtualRegister{ID: *nextVR}
		*nextVR++
		if old != nil {
			vmap[old.ID] = vr
		}
		return vr
	}
	rw := func(v nir.Value) nir.Value {
		if vr, ok := v.(*nir.VirtualRegister); ok {
			if sub, ok := vmap[vr.ID]; ok {
				return sub
			}
		}
		return v
	}

	switch i := inst.(type) {
	case *nir.AddInst:
		return &nir.AddInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.SubInst:
		return &nir.SubInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.MulInst:
		return &nir.MulInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.DivInst:
		return &nir.DivInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.ModInst:
		return &nir.ModInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.ICmpInst:
		return &nir.ICmpInst{Result: newVR(i.Result), Cond: i.Cond, LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.FCmpInst:
		return &nir.FCmpInst{Result: newVR(i.Result), Cond: i.Cond, LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.AndInst:
		return &nir.AndInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS)}
	case *nir.OrInst:
		return &nir.OrInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS)}
	case *nir.NotInst:
		return &nir.NotInst{Result: newVR(i.Result), Val: rw(i.Val)}
	case *nir.BitAndInst:
		return &nir.BitAndInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.BitOrInst:
		return &nir.BitOrInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.BitXorInst:
		return &nir.BitXorInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.BitNotInst:
		return &nir.BitNotInst{Result: newVR(i.Result), Val: rw(i.Val), Typ: i.Typ}
	case *nir.ShlInst:
		return &nir.ShlInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.ShrInst:
		return &nir.ShrInst{Result: newVR(i.Result), LHS: rw(i.LHS), RHS: rw(i.RHS), Typ: i.Typ}
	case *nir.TruncInst:
		return &nir.TruncInst{Result: newVR(i.Result), Val: rw(i.Val), To: i.To}
	case *nir.SExtInst:
		return &nir.SExtInst{Result: newVR(i.Result), Val: rw(i.Val), To: i.To}
	case *nir.ZExtInst:
		return &nir.ZExtInst{Result: newVR(i.Result), Val: rw(i.Val), To: i.To}
	case *nir.BitcastInst:
		return &nir.BitcastInst{Result: newVR(i.Result), Val: rw(i.Val), From: i.From, To: i.To}
	}
	return nil
}

// crossBlockUsed 返回在定义块之外被使用的 VR 集合。
func crossBlockUsed(fn *nir.Function) map[int]bool {
	defBlock := make(map[int]int)
	for bi, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			for _, def := range inst.Defs() {
				if vr, ok := def.(*nir.VirtualRegister); ok {
					defBlock[vr.ID] = bi
				}
			}
		}
	}
	cross := make(map[int]bool)
	mark := func(bi int, vals []nir.Value) {
		for _, v := range vals {
			if vr, ok := v.(*nir.VirtualRegister); ok {
				if db, defined := defBlock[vr.ID]; defined && db != bi {
					cross[vr.ID] = true
				}
			}
		}
	}
	for bi, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			mark(bi, inst.Uses())
		}
		if block.Terminator != nil {
			mark(bi, block.Terminator.Uses())
		}
	}
	return cross
}

// is128IntInst 判断整数运算指令是否是 128 位类型。
// 这类指令禁止用 int64 折叠（会静默回绕 / 符号错误）。
func is128IntInst(inst nir.Instruction) bool {
	typ := ""
	switch i := inst.(type) {
	case *nir.AddInst:
		typ = i.Typ
	case *nir.SubInst:
		typ = i.Typ
	case *nir.MulInst:
		typ = i.Typ
	case *nir.DivInst:
		typ = i.Typ
	case *nir.ModInst:
		typ = i.Typ
	case *nir.ShlInst:
		typ = i.Typ
	case *nir.ShrInst:
		typ = i.Typ
	case *nir.BitAndInst:
		typ = i.Typ
	case *nir.BitOrInst:
		typ = i.Typ
	case *nir.BitXorInst:
		typ = i.Typ
	default:
		return false
	}
	return typ == "i128" || typ == "u128"
}
