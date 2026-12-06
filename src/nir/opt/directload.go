package niropt

import (
	"Nsoar/nir"
	"os"
	"sort"
	"strings"
)

// ============================================================================
// 阶段3 附加 pass：direct_load（MAL §3.7.3 / §3.7.4）
//
// 目标：`for k < N { s = s + A[i*N+k] * B[k*N+c] }` 这类热循环里，每次
// `arr[k]` 都要 `call @nsoar_handle_to_ptr(句柄)` 把句柄解析成数据段指针
// （查 arena 表 → 查块表 → 读块头 → 加偏移，约 10 条指令 + 一次真实调用）。
// 而**被访问的数组句柄在循环期间根本不变**（循环体没有写入该变量、没有
// push/remove/realloc、没有把它交给会转移所有权的调用）。
//
// 做法：把句柄解析提到循环 preheader 算一次，循环体内的数组访问改用
// 该结果。这正是 MAL §3.7.3 说的「循环外 load 一次 chunks_base，循环内
// chunks_base + slot，零额外查表」。
//
// 区间静止的证明义务（MAL §3.7.4，全部编译期）：
//
//	① 区间内无对该 region 的 alloc（否则可能扩容搬移）——本 pass 要求
//	   循环体内没有 ArrPush/ArrRemove/ArrReserve/ArrPop 作用于该数组，
//	   也没有对该变量的 WriteInst（重新赋值）。
//	② 区间内无 safe point（无 `!` 挂起、无可能触发 compact 的调用）——
//	   循环体内没有标记为可能挂起的调用。
//	③ direct_load 不可逃逸（不可存容器、不可返回、不可跨函数）——
//	   提升出的值是纯 SSA 临时量，只在循环体内被 ArrGet/ArrSet 使用，
//	   不写入任何槽。
//
// 证不出来 → 逐次 deref（正确性优先）。这是纯静态检查，运行时零簿记。
//
// 为什么必须自己做：`readonly` 属性不足以让 LLVM 提升。实测 matmul 1000³
// 内层循环 20 亿次迭代，每次两个 `handle_to_ptr`，`clang -O2` 一条都没
// 提到循环外——因为句柄存在 alloca 槽里，LLVM 要证明「槽在循环内没被写」
// 才能提升，而 Nsoar 的槽写入经过 ValRefInst/WriteInst 的间接层，别名
// 分析断链。Nsoar 比 LLVM 多知道一件事：**这是 Nsoar 的数组变量，只有
// push/remove/reserve/重新赋值能改它的身份**（MAL：句柄不可算术、不可
// 转地址）。据此可以直接判定，无需别名分析。
// ============================================================================

// hoistDirectLoads 对模块内所有函数做 direct_load 提升。
func (o *optimizer) hoistDirectLoads() {
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.hoistDirectLoadsInFunction(fn)
	}
}

// hoistDirectLoadsInFunction 在单个函数内把循环不变的数组句柄解析提到
// preheader。
func (o *optimizer) hoistDirectLoadsInFunction(fn *nir.Function) {
	// VR → ValRef 变量名（数组句柄常经 val_ref 取出）
	//
	// 必须写进 o.valRefNames：o.valueName 沿 VR 链解析名字时查的就是它
	// （`%v1743 = val_ref %A` → 名字 A）。用局部 map 会让 valueName 永远
	// 返回空串 → 一个访问点都认不出来（实测 matmul 标记全未置位）。
	o.valRefNames = make(map[int]string)
	vrNameOf := func(v nir.Value) string { return o.valueName(v) }
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				o.valRefNames[vr.Result.ID] = vr.Name
			}
		}
	}
	defer func() { o.valRefNames = nil }()

	for _, header := range fn.Blocks {
		cond, ok := header.Terminator.(*nir.CondBranchInst)
		if !ok {
			continue
		}
		if !loopBackTo(fn, cond.ThenBlock, header) {
			continue
		}
		body := collectLoopBody(fn, cond.ThenBlock, header)
		pre := findPreheader(fn, header, body)
		if pre == nil {
			continue
		}
		// 循环体内有 safe point（可能挂起/可能 compact 的调用）→ 放弃
		if blocksHasSuspend(body) {
			continue
		}
		// 收集「循环体内被数组访问的数组名」→ 该数组是否在循环内被变更
		accessNames := map[string]bool{}
		for _, b := range body {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.ArrGetInst:
					if n := vrNameOf(x.Arr); n != "" {
						accessNames[n] = true
					}
				case *nir.ArrSetInst:
					// 写入目标数组同样受益（写也要先解析句柄）
					if n := vrNameOf(x.Arr); n != "" {
						accessNames[n] = true
					}
				case *nir.ArrLenInst:
					// 长度检查（S5 守卫 / for 条件）同样只需数据段指针；
					// 否则内层循环每次 `ia < A.len()` 都重新 handle_to_ptr。
					if n := vrNameOf(x.Arr); n != "" {
						accessNames[n] = true
					}
				}
			}
		}
		if len(accessNames) == 0 {
			continue
		}
		// 逐个判定「区间静止」并插入提升。按名字排序：preheader 里的
		// val_ref/deref 插入顺序直接决定生成的 IR 顺序，遍历 map 会让
		// 两次构建产生不同字节（可复现构建实测，Windows 门禁抓到）。
		names := make([]string, 0, len(accessNames))
		for name := range accessNames {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if o.bodyMutatesArrayIdentity(body, name) {
				continue
			}
			// 只需保证 preheader 没有**让该数组失效**的动作（释放/重绑定）。
			// 不要求 preheader 内定义该数组：数组可以在更早的块定义
			// （实测 `A` 在 for 之前声明，preheader 只是上一个循环的 exit）。
			if blockInvalidatesArray(pre, name) {
				continue
			}
			// 在 preheader 末尾插入一次句柄解析（纯 SSA 值，不写槽 →
			// 不逃逸，MAL §3.7.4 义务③），循环体内的访问改引用它。
			//
			// 句柄来源必须是 **preheader 内合法的值**：循环体里的 `%v =
			// val_ref %A` 定义在 body 内，preheader 引用它违反支配性
			// （实测 LLVM 报 "Instruction does not dominate all uses"）。
			// 因此在 preheader 里新建一条 val_ref 取同一个变量名，
			// 它天然支配循环体。
			//
			// 只处理**句柄型**数组（MAL：数组是 i64 句柄）。闭包对象/函数值
			// 也是 i8* 裸布局（RawArr），它们的 Arr 操作数在 NIR 里是
			// fn 类型（lower 后是 ptr），不能当句柄解析——实测泛型高阶函数
			// 的 `f` 被误提升，生成 `handle_to_ptr(i64 %f)` 而 %f 是 ptr。
			handleTyp := arrayHandleNIRType(fn, name)
			if handleTyp == "" {
				continue // 不是句柄型数组变量 → 跳过
			}
			handle := &nir.VirtualRegister{ID: o.vrNext}
			o.vrNext++
			insertBeforeTerminator(pre, &nir.ValRefInst{
				Result: handle,
				Name:   name,
				Typ:    handleTyp,
			})
			deref := &nir.ArrDerefInst{
				Result: &nir.VirtualRegister{ID: o.vrNext},
				Arr:    handle,
			}
			o.vrNext++
			insertBeforeTerminator(pre, deref)
			if os.Getenv("NSOAR_DL_DEBUG") != "" {
				println("DL hoist:", fn.Name, "arr=", name)
			}
			// 循环体内所有访问该数组的 ArrGet/ArrSet 改用它
			for _, b := range body {
				for _, inst := range b.Instrs {
					switch x := inst.(type) {
					case *nir.ArrGetInst:
						if vrNameOf(x.Arr) == name {
							x.Arr = deref.Result
						}
					case *nir.ArrSetInst:
						if vrNameOf(x.Arr) == name {
							x.Arr = deref.Result
						}
					case *nir.ArrLenInst:
						if vrNameOf(x.Arr) == name {
							x.Arr = deref.Result
						}
					}
				}
			}
		}
	}
}

// bodyMutatesArrayIdentity 判断循环体是否可能改变该数组的**身份**
// （句柄指向的数据段指针）。以下任一成立即视为可能：
//   - ArrPush / ArrPop / ArrRemove / ArrReserve 作用于任何数组（保守：
//     realloc 会让旧数据段指针失效）；
//   - WriteInst / ValDeclInst 重新绑定同名变量；
//   - DropInst 释放该变量。
//
// 只检查**该数组本身**的变更——别的数组 push 不影响它的句柄。判定实参
// 用 o.valueName 解名（push 的 Arr 操作数通常也是 val_ref 出来的 VR）。
func (o *optimizer) bodyMutatesArrayIdentity(body []*nir.BasicBlock, arrName string) bool {
	for _, b := range body {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ArrPushInst:
				if o.valueName(x.Arr) == arrName {
					return true
				}
			case *nir.ArrPopInst:
				if o.valueName(x.Arr) == arrName {
					return true
				}
			case *nir.ArrRemoveInst:
				if o.valueName(x.Arr) == arrName {
					return true
				}
			case *nir.ArrReserveInst:
				if o.valueName(x.Arr) == arrName {
					return true
				}
			case *nir.WriteInst:
				if x.Name == arrName {
					return true
				}
			case *nir.ValDeclInst:
				if x.Name == arrName {
					return true
				}
			case *nir.DropInst:
				if x.VarName == arrName {
					return true
				}
			}
		}
	}
	return false
}

// arrayHandleNIRType 返回该变量作为**句柄型数组**（MAL i64 句柄）时适用的
// NIR 类型；不是句柄型数组时返回 ""。
//
// 判定依据：函数内所有 `val_ref %name` 里登记的类型必须是数组类型
// （`[]T` / `[T;N]`），且带具名类型说明它不是裸函数值/闭包对象。
// 保守方向：只看 val_ref 的 Typ，拿不到就跳过提升（少优化不倒错）。
func arrayHandleNIRType(fn *nir.Function, name string) string {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			vr, ok := inst.(*nir.ValRefInst)
			if !ok || vr.Name != name {
				continue
			}
			if isArrayNIRTypeName(vr.Typ) {
				return vr.Typ
			}
			return "" // 同名但类型不是数组：可能是闭包/函数值，放弃
		}
	}
	return ""
}

// isArrayNIRTypeName 判断 NIR 类型串是否是数组（`[]T` 或 `[T;N]`）。
func isArrayNIRTypeName(typ string) bool {
	return strings.HasPrefix(typ, "[]") ||
		(strings.HasPrefix(typ, "[") && strings.Contains(typ, ";"))
}

// MAL §3.7.4 义务②：区间内不得有 safe point——挂起会让出执行权，另一个
// 任务可能在同一 region 里 alloc 并触发扩容，缓存的 chunks_base 随之失效。
//
// 判定按**保守白名单**：只要循环体里出现任何 CallInst，且其被调方不是
// 明确无副作用的运行时原语，就放弃提升。真正的「不挂起」证明由状态机
// 变换负责（挂起点被改写为状态机跳转），此处只做安全兜底。
func blocksHasSuspend(blocks []*nir.BasicBlock) bool {
	for _, b := range blocks {
		for _, inst := range b.Instrs {
			if c, ok := inst.(*nir.CallInst); ok {
				if !nonSuspendingCallee(c.Func) {
					return true
				}
			}
		}
	}
	return false
}

// nonSuspendingCallee 明确不挂起、不改变 region 布局的运行时原语。
//
// 只列**纯读**或**纯算术**的运行时函数：它们既不会 park，也不会在 region
// 里分配。写类原语（push/remove/reserve/alloc）不在其中——那些已经由
// bodyMutatesArrayIdentity 挡掉，这里不再放宽。
func nonSuspendingCallee(name string) bool {
	switch name {
	case "nsoar_handle_to_ptr", "nsoar_array_get", "nsoar_array_set",
		"nsoar_array_len", "nsoar_array_cap", "nsoar_array_get_h",
		"nsoar_array_set_h", "nsoar_ptr_load", "nsoar_ptr_store",
		"nsoar_panic", "nsoar_memzero", "nsoar_slot_copy",
		"nsoar_tsc", "nsoar_dbg_line":
		return true
	}
	return false
}
