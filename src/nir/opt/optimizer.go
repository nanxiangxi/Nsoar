package niropt

import (
	"Nsoar/nir"
	"os"
)

// ============================================================================
// 阶段3：NIR 优化（NIR2 → NIR3）
// 消除冗余 drop、DCE、常量折叠
// ============================================================================

// Optimize 优化 NIR 模块
func Optimize(module *nir.Module) *nir.Module {
	opt := &optimizer{module: module}
	opt.optimize()
	return module
}

// optimizer 优化器
type optimizer struct {
	module *nir.Module
	vrNext int // 内联克隆的新 VR 起始 ID
	// valRefNames 当前正在分析的函数的「VR → ValRef 变量名」映射。
	// 由 eliminateBoundsChecks 逐函数建立，供循环归纳变量证明使用。
	valRefNames map[int]string
	// arrLenSrc 当前函数的「VR → 源数组名」映射（arr.len 结果反查）。
	arrLenSrc map[int]string
	// arrLenKey 当前函数的「arr.len 结果 VR → 数组**表达式键**」映射。
	// 键把 `self.parts` 这类字段表达式的两处读取归并为同一身份（循环条件
	// 与循环体各读一次字段，VR 不同但语义是同一个数组）。
	arrLenKey map[int]string
	// arrLenKeyLen 当前函数的「arr.len 结果 VR → **长度身份**键」映射。
	// 与 arrLenKey 的区别：克隆结果与源同键（克隆复制长度）、全局按符号
	// 归并、Map 值按元素键归并。这些身份只对长度成立（S5 守卫/assume
	// 事实用），元素身份仍走 arrayKey。
	arrLenKeyLen map[int]string
	// lenAlias 当前函数的「变量名 → 它是哪个**长度身份键**的别名」映射。
	// 对应最常见的写法 `val n := xs.len()`：变量 n 本身不是数组，但它
	// 恒等于 xs 的长度身份键所指表达式的长度。没有这层映射时，
	// `for i < n { xs[i] }` 无证可证（循环条件的上界解析成变量名 n，
	// 与访问点 xs 的长度身份接不上），而同一逻辑写成 `for i < xs.len()`
	// 却能证明——两种语义等价的写法一个通过一个被拒，属实现缺陷。
	// 只在 n 函数内不被写回时登记（见 stableVars）。
	lenAlias map[string]string
	// constLenByVR 当前函数的「数组值 VR → 编译期已知长度」映射
	// （字面量、切片结果等没有变量名时用它做常量下标证明）。
	constLenByVR map[int]int64
	// stableVars 当前函数内**值恒定**的变量名：全程无 WriteInst（只被
	// 声明时初始化一次），且地址未被取过（ValAddrInst）。符号化 BCE 用它
	// 关联「填充循环的上界」与「访问循环的上界」必须是同一个稳定变量。
	stableVars map[string]bool
	// bulkFillByFunc 函数名 → 数组名 → bulk fill 后的长度事实。
	// mergeFillLoops 把填充循环合并成一次运行时调用后，原先由
	// collectFillFacts 推导的 len 事实会消失；这里显式传给 BCE。
	bulkFillByFunc map[string]map[string]fillFact
	// divFacts 当前函数的「商变量 → 被除数变量名 / 正除数」。
	// 用于证明 `blk < nbytes/64` ⇒ `64*blk + off < nbytes`。
	divFacts map[string]divFact
	// vrDefs 当前函数的「VR → 定义它的指令」映射。线性下标证明
	// （`a*i + b` 形态）要沿 add/mul 链回溯到 val_ref 才拿得到变量名。
	vrDefs map[int]nir.Instruction
	// unprovenDerefs 本模块内「句柄有效性证不出来」的 deref 条数。
	// 为 0 时 module.HandlesProven 置位（MAL §3.3 模块级证书）。
	unprovenDerefs int
	// nameDef 变量名 → 其算术定义的结果 VR（`val base := t*4` 的 base）。
	// 线性下标展开遇到变量读取时沿它回溯到乘加链。
	nameDef map[string]int
	// slotNames alloca VR → 变量名（循环变量 `t` 的槽）
	slotNames map[int]string
	// linkNames 函数名 → LinkName（尾调用标记时判断是否运行时原语）。
	linkNames map[string]string
}

// optimize 执行优化
func (o *optimizer) optimize() {
	// 常量折叠 + 简单内联（先于 DCE：折叠/内联产生新的死代码）
	o.vrNext = maxVRID(o.module)

	// 收集可内联候选（纯运算小函数）
	candidates := make(map[string]*nir.Function)
	for _, fn := range o.module.Functions {
		if canInline(fn) {
			if os.Getenv("NSOAR_INL_DEBUG") != "" {
				println("inline candidate:", fn.Name, "blocks=", len(fn.Blocks), "instrs=", fn.InstrCount())
			}
			candidates[fn.Name] = fn
		}
	}
	if len(candidates) > 0 {
		for _, fn := range o.module.Functions {
			if fn.IsIntrinsic || len(fn.Blocks) == 0 {
				continue
			}
			o.inlineCalls(fn, candidates)
		}
	}
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		cross := crossBlockUsed(fn)
		for _, block := range fn.Blocks {
			o.foldBlock(block, cross)
		}
	}

	// 不可变局部变量的 SSA 提升：`val n := f()` 的栈槽往返（alloca +
	// store + 每次 val_ref 的 load）替换为纯 SSA 值。
	//
	// 放在 CSE 之前：提升后 ValRef 消失、直接引用初值，后续 pass 与
	// codegen 都少一层间接。trees 的 total() 每层递归省掉 3 条内存指令。

	// 跨 pass 传递的填充长度事实（键是函数名，逐函数覆盖）。
	o.bulkFillByFunc = make(map[string]map[string]fillFact)

	// 填充循环合并（for i { arr.push(常量) } → 一次 bulk fill）。
	//
	// **放在 BCE 之前**：合并后循环体变成死代码，原本由 collectFillFacts
	// 推导的 len 事实会消失；mergeFillLoops 把等价的 fillFact 登记到
	// o.bulkFillByFunc，BCE 随后消费（见 eliminateBoundsChecks）。
	o.mergeFillLoops()

	// 批量追加合并（reserve + 定长 push 循环 → prepare/append/commit）。
	//
	// 放在填充合并之后：常量填充已由上一 pass 变成一次运行时调用，
	// 这里处理「值随归纳变量变化」的循环。仍放在 BCE 之前，
	// 循环体里的元素写入要能被后续的边界/别名分析看到。
	o.mergeAppendLoops()

	// 边界检查消除：标记「已证明安全」的数组访问（BCE）
	//
	// 放在折叠/内联之后：内联会把小函数体摊开，更多索引变成常量或暴露成
	// 循环归纳变量；放在 DCE 之前，标记随指令一起存活。
	o.eliminateBoundsChecks()

	// 循环内长度缓存：把 `for i < xs.len()` 的 len 提到 preheader
	// （BCE 之后做：BCE 依赖循环条件里的 arr.len 形态，先让它看到原样）
	o.hoistLoopLengths()

	// 数组非空证明：标记「句柄恒非零」的数组访问，codegen 据此跳过判空
	// （见 nonnil.go）。证明来源是运行时契约「分配失败即 panic，绝不返回空」。
	// 放在长度提升之后：`.len()` 已被提到 preheader 的循环不再需要本标记，
	// 剩下的访问才是逐次判空、值得省掉的那些。
	o.proveArrayNonNull()

	// P6：恒非 nil 数组的 push 回写是空操作，删除（句柄稳定化）。
	o.eliminateStablePushWritebacks()

	// direct_load（MAL §3.7.3/§3.7.4）：标记「区间静止」证明成立的数组访问，
	// codegen 据此缓存句柄解析结果（循环内零 deref）。
	// 放在 BCE / 长度提升之后：三者都依赖同形的循环结构，互不修改该结构。
	o.hoistDirectLoads()

	// 句柄有效性证明（MAL §3.3 / §5.1）：标记「region 在使用点必然存活」
	// 的 deref 调用，codegen 据此走 release 后端（无逐层判空）。
	//
	// 放在所有会改变控制流/指令集合的 pass 之后：它读的是最终的块结构
	// （尤其 ScopeEnd 的位置），前面的 pass 一旦增删基本块，标记就会失准。
	o.proveHandleValidity()

	// 块内 ValRef CSE：同一变量在同一基本块内的多次 `val_ref` 合并成一个。
	//
	// **放在 BCE / direct_load 之后**：那些 pass 靠 ValRef 链解析变量名
	// （`o.valRefNames`）。若先合并，它们的名字映射会指向已删除的 VR，
	// 生成非法 IR（实测 fixed_array/map/package/string 5 个用例报
	// "use of undefined value"）。
	//
	// 合并的收益仍然保留：codegen 的块内句柄解析 CSE（h2pCSE）按**句柄
	// SSA 名**匹配，合并后 len 与 push 引用同一 VR → 同一 SSA 名。
	o.cseBlockValRefs()

	// 尾调用标记：结果立即被返回的调用点发 `tail`
	o.markTailCalls()

	// 循环内「有符号取模 → 正整数常量」的分支式降级（见 constmod.go）。
	// 放在所有循环形状分析之后：它会切块，前面的 BCE / direct_load /
	// 填充合并依赖原始循环体形状；切块后它们只会保守放弃，不会算错。
	o.splitConstMods()

	// DCE + 冗余 drop 消除
	for _, fn := range o.module.Functions {
		o.optimizeFunction(fn)
	}
}

// optimizeFunction 优化单个函数
func (o *optimizer) optimizeFunction(fn *nir.Function) {
	// 先收集整个函数中所有被使用的 VR（跨块引用）
	usedValues := make(map[int]bool)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			for _, use := range inst.Uses() {
				if vr, ok := use.(*nir.VirtualRegister); ok {
					usedValues[vr.ID] = true
				}
			}
		}
		if block.Terminator != nil {
			for _, use := range block.Terminator.Uses() {
				if vr, ok := use.(*nir.VirtualRegister); ok {
					usedValues[vr.ID] = true
				}
			}
		}
	}

	for _, block := range fn.Blocks {
		o.optimizeBlock(block, usedValues)
	}
}

// optimizeBlock 优化单个基本块
func (o *optimizer) optimizeBlock(block *nir.BasicBlock, usedValues map[int]bool) {
	// 移除未使用的指令（DCE）。
	// 注意：不再有「move 后消除冗余 drop」这一趟——所有权转移由语义层
	// 直接决定是否发 drop，NIR 里不存在 move 指令（见 instructions.go）。
	o.removeUnusedInstructions(block, usedValues)
}

// removeUnusedInstructions 移除未使用的指令
func (o *optimizer) removeUnusedInstructions(block *nir.BasicBlock, usedValues map[int]bool) {
	// 移除未使用的指令（保留有副作用的指令）
	var optimized []nir.Instruction
	for _, inst := range block.Instrs {
		defs := inst.Defs()
		if len(defs) == 0 {
			// 无定义的指令（如 store、call void）总是保留
			optimized = append(optimized, inst)
			continue
		}
		// 调用可能有副作用，即使返回值无人使用也必须保留。
		// 无 Result 的 void 调用已由上面的无定义分支保留。
		switch inst.(type) {
		case *nir.CallInst, *nir.CallIndirectInst, *nir.StateCallInst:
			optimized = append(optimized, inst)
			continue
		}
		// 数组变更指令有副作用（push 扩容 / pop 递减长度 / remove 移动元素）：
		// 即使结果未被使用也必须保留。此前 `a.pop()` 作为语句时被当作
		// 「未使用指令」删除 → 长度不变（静默 no-op）。
		switch inst.(type) {
		case *nir.ArrPopInst, *nir.ArrPushInst, *nir.ArrRemoveInst:
			optimized = append(optimized, inst)
			continue
		}
		// 原子指令**写内存**，即使结果未被使用也必须保留（D225：`mem.atomicAdd(p, 1)`
		// 作为语句时结果天然没人用，但副作用是计数器真的加了）。此前漏了这条，
		// 原子累加被 DCE 整条删除，计数器恒为 0。
		if _, ok := inst.(*nir.AtomicInst); ok {
			optimized = append(optimized, inst)
			continue
		}
		// 检查是否有任何定义被使用
		keep := false
		for _, def := range defs {
			if vr, ok := def.(*nir.VirtualRegister); ok && usedValues[vr.ID] {
				keep = true
				break
			}
		}
		if keep {
			optimized = append(optimized, inst)
		}
	}
	block.Instrs = optimized
}

// getUses 获取指令使用的值
