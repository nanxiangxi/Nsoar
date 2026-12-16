package niropt

import (
	"Nsoar/nir"
	"strconv"
	"strings"
)

// ============================================================================
// 阶段3 附加 pass：边界检查消除（Bounds Check Elimination, BCE）
//
// 目标：把「编译器已经能证明安全」的数组下标访问标记出来，让 codegen 跳过
// 内联边界检查（emitArrayBoundsGuard 发射的 null 检查 + 读长度 + 无符号比较
// + 两个分支，约 7 条指令 / 每次访问）。
//
// 为什么必须自己做而不是靠 LLVM：实测 `clang -O2` 对本项目生成的
// `br i1 %aginb, label %agok, label %agoob`（oob 块里是
// `call @nsoar_panic; unreachable`）**一条都不消除**——LLVM 的 BCE 需要
// `llvm.assume` 或 `inbounds GEP` 才能用上这些信息。同一份代码里，常量除数
// `100/7` 和常量移位 `1<<3` 已被 NIR 常量折叠成 0 条 IR（D269），而数组边界
// 检查在 `for i < xs.len() { xs[i] }` 这种教科书场景里仍有 2 条。这正是
// 「能在编译期解决的绝不放到运行时」要求补上的一环。
//
// 证明策略（保守，宁可漏证不可错证）：
//
//	① 常量索引：idx 是常量且 0 <= idx < 已知长度 → 安全。
//	② 循环归纳变量：idx 是循环变量 i，循环条件是 `i < len(arr)`，
//	   且循环体内没有对 i 的「减 / 置零 / 改写成未知值」→ 安全。
//	   这正是 `for i < xs.len() { xs[i] }` 的形态。
//
// 证明不了就**不打标记**，codegen 照旧发射检查（安全方向）。
//
// 实现要点：本 pass 只做「标记」，不删指令。检查在 codegen 里发射，所以
// 标记必须能传递到 codegen —— 走 ArrGetInst.BoundsProven 字段。
// ============================================================================

// eliminateBoundsChecks 对模块内所有函数做边界检查消除标记。
func (o *optimizer) eliminateBoundsChecks() {
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.proveBoundsInFunction(fn)
	}
}

// loopFact 一个循环的归纳变量事实：
//
//	变量名 varName 在循环内满足 `varName < limit`（limit 是某个 VR，
//	通常是 arr.len 的结果），因此用它作下标访问该数组是安全的。
type loopFact struct {
	varName string            // 归纳变量名（NIR 里的 ValRefInst.Name）
	arrName string            // 上界来自哪个数组（arr.len 的源变量名）
	arrKey  string            // 上界来源的数组**表达式键**（包含字段访问，见 arrayKey）
	blocks  []*nir.BasicBlock // 该事实生效的循环体块集合
	// limit/hasLimit 当循环条件是 `i < 常量` 时记录该常量上界。
	// 线性下标证明（proveLinear）需要它算 idx 的最大值。
	limit    int64
	hasLimit bool
	// limitVar/limitOff 上界是**稳定变量**时的符号形式：
	//   `i <= X` → limitVar=X, limitOff=0  （i 的最大值 = X）
	//   `i <  X` → limitVar=X, limitOff=-1 （i 的最大值 = X-1）
	limitVar string
	limitOff int64
	// hasIdx0 归纳变量在进入循环前初值是否为 0（填充事实的前提：
	// 只有从 0 起步，`i < X` 才恰好迭代 X 次）。
	hasIdx0 bool
	// startVal/hasStart 归纳变量的**常量起点**：所有定义都是同一个
	// 常量，或「自己 + 1」。于是循环体内该变量恒 >= startVal，
	// 可证明 `t-16 >= 0` 这类负常数偏移下标的下界。
	startVal int64
	hasStart bool
	// exitIdx 循环出口块的下标：`for v < L` 正常退出后 v >= L，
	// 可作为后续访问中该变量的下界。
	exitIdx int
	// blockIdx 循环体块下标集合：上界只对该集合内的访问有效。
	// 同一变量可被多个循环复用（sha256 的 t 先 <16 再 <64），
	// 不能用全局最小上界张冠李戴。
	blockIdx map[int]bool
	// directBound 上界来自循环**入口条件**本身（`idx <= X` / `idx < X`），
	// 与归纳变量如何更新无关。步长不是 +1 时（如 `m = m + p`）仍可用，
	// 但只适用于循环体入口块中、且在写回 idx 之前发生的访问。
	directBound bool
	entryBody   *nir.BasicBlock
	// boundOff 循环条件写成 `i + C < len(arr)` 时的偏移量 C（默认 0）。
	//
	// 相邻元素比较/滑动窗口的标准写法就是这种形态：
	//
	//	for i + 1 < a.len() { if a[i] > a[i + 1] { … } }
	//
	// 条件 `i + C < len` 等价于 `i < len - C`。于是对任意 `0 <= k <= C`
	// 的下标 `i + k` 都有 `i + k <= i + C < len` 成立（上界），这正是
	// `a[i]` 与 `a[i + 1]` 能同时被证明的原因。C 由 matchIndexBound 提取，
	// 常量上界时已折算进 limit（此处保持 0）。
	boundOff int64
}

// proveBoundsInFunction 在单个函数内收集循环事实，并据此标记数组访问。
func (o *optimizer) proveBoundsInFunction(fn *nir.Function) {
	// 建两个映射（整个函数范围）：
	//   valRefNames: VR → ValRef 变量名（归纳变量 / 被访问数组的名字）
	//   arrLenSrc:   VR → 「该 VR 是某数组的 len」的源数组名
	o.valRefNames = make(map[int]string)
	o.arrLenSrc = make(map[int]string)
	o.arrLenKey = make(map[int]string)
	o.arrLenKeyLen = make(map[int]string)
	// vrDefs：VR → 定义它的指令（线性下标解析要沿 add/mul 回溯）
	o.vrDefs = make(map[int]nir.Instruction)
	// nameDef：变量名 → 它的算术定义结果 VR（`val base := t*4` 的 base）
	o.nameDef = make(map[string]int)
	o.slotNames = make(map[int]string)
	o.divFacts = make(map[string]divFact)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if vr, ok := inst.(*nir.ValRefInst); ok && vr.Result != nil {
				o.valRefNames[vr.Result.ID] = vr.Name
			}
			if id := instResultID(inst); id >= 0 {
				// **只记算术指令**。ValRefInst 不参与：它只是「读变量」，
				// 对线性展开没有信息量；而且 `val base := t*4` 的 base VR
				// 在某些 lowering 形态下会被登记成 ValRefInst 的结果，
				// 若让它占住 vrDefs 就会挡住真正的 MulInst 定义。
				if _, isValRef := inst.(*nir.ValRefInst); !isValRef {
					o.vrDefs[id] = inst
				}
			}
			// 变量声明：把「变量名 → 初值 VR」记下来，供线性展开沿定义回溯。
			//
			// **只认 val 声明**，不认 WriteInst：`for t < N { ... t = t + 1 }`
			// 的写回也是 WriteInst，若登记成「定义」会让展开绕回自身，
			// 而它恰恰是要被当作自由变量的循环归纳变量。
			if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name != "" {
				if vr, ok2 := vd.Init.(*nir.VirtualRegister); ok2 {
					o.nameDef[vd.Name] = vr.ID
				}
			}
		}
	}
	// arr.len 的源可能是中间 VR（%v1102 = val_ref %xs），需要二段解析
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if al, ok := inst.(*nir.ArrLenInst); ok && al.Result != nil {
				if src := o.valueName(al.Arr); src != "" {
					o.arrLenSrc[al.Result.ID] = src
				}
			}
		}
	}
	// 商变量：`val nb = n / C`（C > 0）。结果 VR 经 nameDef 反查变量名。
	vrToName := make(map[int]string, len(o.nameDef))
	for name, id := range o.nameDef {
		vrToName[id] = name
	}
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			d, ok := inst.(*nir.DivInst)
			if !ok || d.Result == nil {
				continue
			}
			ci, isConst := d.RHS.(*nir.ConstInt)
			if !isConst || ci.Val <= 0 {
				continue
			}
			dividend := o.valueName(d.LHS)
			varName := vrToName[d.Result.ID]
			if dividend == "" || varName == "" {
				continue
			}
			o.divFacts[varName] = divFact{dividend: dividend, divisor: ci.Val}
		}
	}
	// 稳定变量：函数内从来没有 WriteInst、也没有取过地址的变量。
	// 符号化 BCE 只能拿这类变量去关联「填充上界」与「访问上界」——
	// 值恒定才能保证两处看到的是同一个上界。
	written := make(map[string]bool)
	addrTaken := make(map[string]bool)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			switch x := inst.(type) {
			case *nir.WriteInst:
				written[x.Name] = true
			case *nir.ValAddrInst:
				addrTaken[x.Name] = true
			}
		}
	}
	o.stableVars = make(map[string]bool)
	declaredYes := make(map[string]bool)
	for _, p := range fn.Params {
		declaredYes[p.Name] = true
	}
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if vd, ok := inst.(*nir.ValDeclInst); ok && vd.Name != "" {
				declaredYes[vd.Name] = true
			}
		}
	}
	for name := range declaredYes {
		if !written[name] && !addrTaken[name] {
			o.stableVars[name] = true
		}
	}
	defer func() { o.stableVars = nil }()

	// arr.len 的**表达式键**：字段读取（self.parts）两处的 VR 不同，但指向
	// 同一个数组。键的计算需要 stableVars（基变量稳定），因此放在这里。
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			if al, ok := inst.(*nir.ArrLenInst); ok && al.Result != nil {
				if key := o.arrayKey(al.Arr); key != "" {
					o.arrLenKey[al.Result.ID] = key
				}
				if key := o.lenKeyOf(al.Arr); key != "" {
					o.arrLenKeyLen[al.Result.ID] = key
				}
			}
		}
	}

	// 长度别名：`val n := xs.len()` 的 n 恒等于 xs 的长度。
	//
	// 一定要在 arrLenKeyLen 之后建（别名要指向**已解析好的长度身份键**），
	// 且只在 n 是稳定变量时登记——n 一旦被写回，它就不再等于那个长度，
	// 而循环条件的上界是运行期读到的值，继续沿用别名会把边界证明建立在
	// 一个已经失效的等式上（安全方向必须是拒绝，不是放行）。
	o.lenAlias = make(map[string]string)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			vd, ok := inst.(*nir.ValDeclInst)
			if !ok || vd.Name == "" || !o.stableVars[vd.Name] {
				continue
			}
			// 初值形态：`%v = arr.len %arr` 直接给出，或 `%v = val_ref %w`
			// 且 w 已经是长度别名（`val m := n` 这类再绑定）。
			if key := o.lenKeyOfValue(vd.Init); key != "" {
				o.lenAlias[vd.Name] = key
			}
		}
	}

	facts := o.collectLoopFacts(fn)
	// 直行 push 计数（入口块内的顺序构造）：与函数级事实互补。
	o.proveSequentialPushLens(fn)
	constLens, vrLen := o.collectConstArrayLens(fn)
	o.constLenByVR = vrLen
	defer func() { o.constLenByVR = nil }()
	filled := o.collectFillFacts(fn)
	// bulk fill 合并后的长度事实：填充循环已变成一次运行时调用，
	// collectFillFacts 看不到了，这里把 mergeFillLoops 登记的事实并进来。
	for name, fact := range o.bulkFillByFunc[fn.Name] {
		// bulk fill 是合并后的权威事实，覆盖 collectFillFacts 的旧事实。
		filled[name] = fact
	}
	guards := o.collectGuardFacts(fn)
	if len(facts) == 0 && len(constLens) == 0 && len(filled) == 0 && len(guards) == 0 && len(vrLen) == 0 {
		return
	}

	for bi, block := range fn.Blocks {
		inLoop := o.blocksCoveredBy(facts, block)
		for instIdx, inst := range block.Instrs {
			switch x := inst.(type) {
			case *nir.ArrGetInst:
				if o.provenSafeAt(x.Arr, x.Index, inLoop, facts, constLens, filled, guards, bi, instIdx, block, x) {
					x.BoundsProven = true
				}
			case *nir.ArrSetInst:
				if o.provenSafeAt(x.Arr, x.Index, inLoop, facts, constLens, filled, guards, bi, instIdx, block, x) {
					x.BoundsProven = true
				}
			}
		}
	}
	o.valRefNames = nil
	o.arrLenSrc = nil
	o.arrLenKey = nil
	o.arrLenKeyLen = nil
	o.lenAlias = nil
	o.vrDefs = nil
	o.nameDef = nil
	o.slotNames = nil
	o.divFacts = nil
}

// instResultID 取指令的结果 VR ID（无结果返回 -1）。
//
// 只枚举线性下标证明会用到的算术/取值指令——不需要覆盖全部指令类型。
func instResultID(inst nir.Instruction) int {
	switch x := inst.(type) {
	case *nir.AddInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.SubInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.MulInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.DivInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.ModInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.ValRefInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.ShlInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.ArrLenInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.LoadInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.StructGetInst:
		// 字段读取（`self.parts`）：arrayKey 沿它解析数组表达式的身份。
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.ArrGetInst:
		// 嵌套字面量/容器元素（`matrix[1]`）：arrayKey 用它构造元素身份键。
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.ArrNewInst:
		// 数组字面量的创建 VR：arrayKey 的表达式键（同 VR 身份兜底）。
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.MapKeysInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.MapValuesInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.MapGetInst:
		// Map 值（可能是数组）：长度身份键要沿它解析（mapGetKey）。
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.GlobalLoadInst:
		// 全局容器：长度身份键 = "g:<符号>"。每个读取点 VR 不同，必须按
		// 符号归并，assume 与访问才会指向同一个数组。
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.CallInst:
		// 调用结果（`for x in f()` 的临时数组、克隆结果）：VR 身份兜底
		// 需要 vrDefs 有定义才能给出 "vrN" 键。
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.CallIndirectInst:
		if x.Result != nil {
			return x.Result.ID
		}
	case *nir.StateCallInst:
		if x.Result != nil {
			return x.Result.ID
		}
	}
	return -1
}

// provenSafe 判断一次数组访问是否已被静态证明安全。
//
// 匹配口径是**底层名字**而不是 VR：NIR 里 `arr.get %v1106, %v1107` 的
// 操作数是中间 VR，而 `%v1106 = val_ref %xs` / `%v1107 = val_ref %i`
// 才带名字。循环条件里的 `icmp slt %v1101, %v1103`（%v1101 = val_ref %i、
// %v1103 = arr.len(val_ref %xs)）同理。所以两侧都要沿 VR 链解到名字。
func (o *optimizer) provenSafe(arr, idx nir.Value, facts []loopFact, constLens map[string]int64) bool {
	// 常量下标 + 编译期已知长度（含字面量/切片结果的 VR 长度）。
	if ci, ok := idx.(*nir.ConstInt); ok {
		if n, ok2 := o.arrayLenOf(arr, constLens); ok2 {
			return ci.Val >= 0 && ci.Val < n
		}
	}
	arrName := o.valueName(arr)
	idxName := o.valueName(idx)
	// ① 常量索引 + 已知常量长度
	if ci, ok := idx.(*nir.ConstInt); ok && arrName != "" {
		if n, ok2 := constLens[arrName]; ok2 {
			return ci.Val >= 0 && ci.Val < n
		}
	}
	// ② 线性组合下标：idx = a*i + b（a ≥ 0、b ≥ 0 为常量），
	//    且「i 的循环上界」与「数组长度」都能静态确定 → 见 proveLinear。
	if ok, decided := o.proveLinear(arr, idx, facts, constLens); decided {
		return ok
	}
	// ③ 循环归纳变量：idx 解到变量 i，且存在事实「i < len(arr)」。
	// 数组身份优先按表达式键匹配（字段容器没有变量名），详见下方循环。
	if idxName == "" {
		// ③b 偏移下标：idx = i + k（k 为常量、k >= 0）。
		//
		// 循环条件写成 `i + C < len(arr)` 时（C 记在 fact.boundOff），
		// 任何 `k <= C` 的下标 `i + k` 都满足
		//   i + k <= i + C < len(arr)。
		// 这是相邻元素比较的标准写法，也是它以前证不出来的原因：
		//
		//	for i + 1 < a.len() { if a[i] > a[i + 1] { … } }
		//
		// 上界由 boundOff 给，下界仍要求归纳变量非负（indexNonNegative），
		// 因为 `i + k >= 0` 依赖 i >= 0 且 k >= 0。
		terms, constPart, okLin := o.linearTerms(idx)
		if !okLin || constPart < 0 || len(terms) != 1 {
			return false
		}
		var vName string
		for n, coef := range terms {
			if coef != 1 {
				return false
			}
			vName = n
		}
		for _, f := range facts {
			if f.varName != vName || f.boundOff < constPart {
				continue
			}
			if f.arrKey != "" {
				if f.arrKey != o.arrayKey(arr) {
					continue
				}
			} else if f.arrName == "" || f.arrName != o.valueName(arr) {
				continue
			}
			if !o.indexNonNegative(vName, f) {
				continue
			}
			return true
		}
		return false
	}
	for _, f := range facts {
		if f.varName != idxName {
			continue
		}
		// 数组身份：优先用表达式键（字段访问也能匹配）；没有键时退回名字。
		if f.arrKey != "" {
			if f.arrKey != o.arrayKey(arr) {
				continue
			}
		} else if f.arrName == "" || f.arrName != arrName {
			continue
		}
		// **下界必须单独成立**。条件 `i < len` 只约束上界；数组下标是
		// 有符号 i64，负下标读到的是堆上的越界内存——不是崩溃，是静默
		// 错值（MAL §3.9 要求证不出即编译错误）。
		//
		// 归纳变量恒 >= 0 的两个充分条件（任一成立即可）：
		//   · 起点是常量且 >= 0（`val mut i := 0`）；
		//   · 循环体内从未写回 i（`for j >= 0` 这类递减循环、`for i < n`
		//     里直接读参数）——此时 i 的值就是入口条件判过的那个值。
		//
		// 起点为负且确实会被写回的一律拒绝：`val mut i := -3` 配
		// `for i < arr.len()` 会让 arr[-3] 通过证明。
		if !o.indexNonNegative(idxName, f) {
			continue
		}
		// i 在循环体内只做 +1（collectLoopFacts 已校验），数组长度只会增长
		// （push 让 len 变大，是放宽而非收紧）→ i < len 在整个循环体内成立。
		return true
	}
	return false
}

// indexNonNegative 归纳变量在**该循环体内**是否恒 >= 0。
//
// 只做「下界」这一件事，与上界证明解耦。保守方向：判不出就返回 false
// （调用方退回报错，宁可多报也不放过负下标）。
//
// 规则③ 只接受非 direct 事实（collectLoopFacts 仅在此时填 startVal/hasStart，
// direct 事实的 arrName/arrKey 被清空、根本进不了规则③）。非 direct 意味着
// 归纳变量在体内要么不写、要么只写 `i = i + 1`，两种情况都由起点决定下界：
//   · 不写 → 值恒等于起点；
//   · 只 +1 → 单调不减，最小值就是起点。
// 因此「起点 >= 0 ⟺ 全程 >= 0」，一次判断即足。
func (o *optimizer) indexNonNegative(name string, f loopFact) bool {
	if !f.hasStart {
		return false
	}
	return f.startVal >= 0
}

// divFact 商变量与被除数/正除数的关系。
// `nb = n / C`（C > 0）且循环内 `blk <= nb - 1` ⇒
// `C*blk <= n - C`（sdiv 向 0 取整；循环入口保证 nb > 0）。
type divFact struct {
	dividend string
	divisor  int64
}

// fillFact 「填充循环」推出的数组长度事实。
//
// 形态：`for i < N { arr.push(x) }`，N 是**编译期常量**，循环体内对 arr
// 只有这一次 push，且 arr 在函数内没有别的 push/remove/reserve。
// 执行完这个循环后 `len(arr) == N`。
//
// after 是循环出口块的块下标：该长度只对**出口之后**的访问成立
// （循环体内与循环之前都不能用）。
type fillFact struct {
	length int64
	after  int
	// 符号化长度：len(arr) = lenVar + lenOff，lenVar 非空时以它为准。
	// 用于 `for i <= n { arr.push }` 这类上界是**稳定变量**的填充循环：
	// `< n` 推 len = n（lenOff=0），`<= n` 推 len = n+1（lenOff=1）。
	lenVar string
	lenOff int64
}

// collectFillFacts 收集「常量次数填充循环」推出的数组长度。
//
// 为什么需要：sha256 的 `w` 是 `[]i32{}` + `reserve(64)` + `for z<64 { push }`，
// 之后稠密访问 `w[t]`（t<64）。没有这条推断，len 不是编译期常量，BCE
// 一条都证不出来——实测边界检查占 sha256 的 30%（99ms vs 70ms）。
func (o *optimizer) collectFillFacts(fn *nir.Function) map[string]fillFact {
	out := make(map[string]fillFact)
	pushes := make(map[string]int)
	mutated := make(map[string]bool)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ArrPushInst:
				if n := o.valueName(x.Arr); n != "" {
					pushes[n]++
				}
			case *nir.ArrRemoveInst:
				if n := o.valueName(x.Arr); n != "" {
					mutated[n] = true
				}
				// ArrReserveInst **不算**改写：reserve 只调整容量，不动 len。
				// 把它算进来会让 `w.reserve(64); for z<64 { w.push(0) }` 这条
				// 最常见的「预分配 + 定次填充」形态无法推出 len==64。
			}
		}
	}
	for _, block := range fn.Blocks {
		cond, ok := block.Terminator.(*nir.CondBranchInst)
		if !ok {
			continue
		}
		cmpr, ok := valRefOf(cond.Cond, block)
		if !ok {
			continue
		}
		idxName, _, _, limit, hasLimit, ok, boundOff := o.matchIndexBound(fn, cmpr)
		lenVar := ""
		lenOff := int64(0)
		if ok && boundOff != 0 {
			// `for i + C < N { arr.push }` 迭代 N-C 次：常量上限里已减去 C，
			// 但这类写法不是「定长填充」的常见形态，保守不推断。
			continue
		}
		if !ok {
			// 符号上界：`for i < X` / `for i <= X`（X 是稳定变量）
			// 恰好迭代 X 次（`<`）或 X+1 次（`<=`）→ len = X + (off+1)
			l, v, off, okSym := o.symbolicBound(cmpr)
			if !okSym {
				continue
			}
			idxName, lenVar, lenOff = l, v, off+1
		} else if !hasLimit || limit <= 0 {
			continue
		}
		// **前提**：归纳变量从 0 起步。`for i := 5; i < 10` 只迭代 5 次，
		// 按 `len = 10` 推会让长度偏大 → 边界检查被错误跳过。
		if !o.indexStartsAtZero(fn, idxName) {
			continue
		}
		var pushed []string
		for _, b := range collectLoopBody(fn, cond.ThenBlock, block) {
			for _, inst := range b.Instrs {
				if p, ok2 := inst.(*nir.ArrPushInst); ok2 {
					if n := o.valueName(p.Arr); n != "" {
						pushed = append(pushed, n)
					}
				}
			}
		}
		if len(pushed) != 1 {
			continue
		}
		a := pushed[0]
		if mutated[a] || pushes[a] != 1 {
			continue
		}
		exitIdx := indexOfBlock(fn, cond.ElseBlock)
		if exitIdx < 0 {
			continue
		}
		// **可靠性门控**：长度事实只在「该数组从此不再被改写」时成立。
		//   · 循环体之外对它的任何 write（重绑定到别的数组）→ 放弃
		//     （例外：`arr.reserve(n)` 的回写——reserve 不改 len）
		//   · 出口之后把它传给任何非数组原语的函数（可能 push/clear）→ 放弃
		body := collectLoopBody(fn, cond.ThenBlock, block)
		inBody := make(map[*nir.BasicBlock]bool, len(body))
		for _, b := range body {
			inBody[b] = true
		}
		// reserve 结果的 VR：它的回写不改变长度，可以放行。
		reserveVR := make(map[int]bool)
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if r, ok2 := inst.(*nir.ArrReserveInst); ok2 && r.Result != nil {
					reserveVR[r.Result.ID] = true
				}
			}
		}
		unsafe := false
		for bi2, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				switch x := inst.(type) {
				case *nir.WriteInst:
					if x.Name != a || inBody[b] {
						continue
					}
					if vr, ok3 := x.Val.(*nir.VirtualRegister); ok3 && reserveVR[vr.ID] {
						continue
					}
					unsafe = true
				case *nir.CallInst:
					if isDerefLikeCall(x.Func) || isAllocCall(x.Func) {
						continue
					}
					if bi2 > exitIdx {
						for _, arg := range x.Args {
							if o.valueName(arg) == a {
								unsafe = true
							}
						}
					}
				}
			}
		}
		if unsafe {
			continue
		}
		out[a] = fillFact{length: limit, after: exitIdx, lenVar: lenVar, lenOff: lenOff}
	}
	return out
}

// arrayLenOf 数组表达式在编译期已知的长度：值 VR（字面量/切片结果）优先，
// 其次变量名（constLens）。
func (o *optimizer) arrayLenOf(arr nir.Value, constLens map[string]int64) (int64, bool) {
	if vr, ok := arr.(*nir.VirtualRegister); ok {
		if n, ok2 := o.constLenByVR[vr.ID]; ok2 {
			return n, true
		}
	}
	if name := o.valueName(arr); name != "" {
		if n, ok2 := constLens[name]; ok2 {
			return n, true
		}
	}
	return 0, false
}

// arrayKnownLen 取数组的已知长度：优先常量长度，其次填充循环推出的长度
// （后者要求访问点在循环出口之后）。
func (o *optimizer) arrayKnownLen(arrName string, constLens map[string]int64, filled map[string]fillFact, blkIdx int) (int64, bool) {
	// 填充循环推出的长度**优先**：`val w := []i32{}` 的创建点是 count=0，
	// 若先取 constLens 会得到 0，把「填充后 len==64」这条更精确的事实盖掉
	// （实测 sha256 因此一条都没证明）。
	if f, ok := filled[arrName]; ok && blkIdx > f.after {
		if f.lenVar != "" {
			// 符号长度（len = 变量 + 偏移）：常量比较无意义，
			// 交给 provenSafeAt 的符号规则处理。
			return 0, false
		}
		return f.length, true
	}
	if n, ok := constLens[arrName]; ok {
		return n, true
	}
	return 0, false
}

// directAccessSafe 直接上界事实只在同一循环体入口块、且索引尚未被写回时成立。
//
// `for m <= n { arr[m] = 0; m = m + p }` 中，访问点的 m 仍受入口条件约束；
// 但写回之后的 m 不再受约束。因此只认「idx 是直接的 val_ref 且访问点
// 位于任何对该变量的 WriteInst 之前」。
func (o *optimizer) directAccessSafe(block *nir.BasicBlock, access nir.Instruction, idx nir.Value, idxName string, entryBody *nir.BasicBlock) bool {
	if block != entryBody {
		return false
	}
	vr, ok := idx.(*nir.VirtualRegister)
	if !ok || o.valRefNames[vr.ID] != idxName {
		return false
	}
	for _, inst := range block.Instrs {
		if inst == access {
			return true
		}
		if w, isWrite := inst.(*nir.WriteInst); isWrite && w.Name == idxName {
			return false
		}
	}
	return false
}

// provenSafeAt 同 provenSafe，但带上访问点所在块下标（用于填充循环事实）。
func (o *optimizer) provenSafeAt(arr, idx nir.Value, facts, allFacts []loopFact, constLens map[string]int64, filled map[string]fillFact, guards []guardFact, blkIdx, instIdx int, block *nir.BasicBlock, access nir.Instruction) bool {
	// 显式守卫（`if i >= 0 { if i < arr.len() { arr[i] } }`）优先：
	// 它给出的是访问点直接成立的区间事实，与循环结构无关。
	if o.guardProvesSafe(arr, idx, guards, blkIdx, instIdx) {
		return true
	}
	// 常量下标 + 编译期已知长度（字面量/切片结果/名字）直接可证。
	if ci, ok := idx.(*nir.ConstInt); ok {
		if n, ok2 := o.arrayLenOf(arr, constLens); ok2 {
			return ci.Val >= 0 && ci.Val < n
		}
	}
	arrName := o.valueName(arr)
	// 注意：字段容器（self.parts）没有变量名，arrName 为空——不能在这里
	// 提前返回，后续 provenSafe 的表达式键路径（arrayKey）能证明它。
	// **符号化证明**：数组由 `for i <= X { arr.push }` 填满（len = X + lenOff），
	// 而本次访问在 `for idx <= X` / `for idx < X` 的循环里（idx 最大 = X + limitOff）。
	// 同一个稳定变量 X ⟹ idx_max < len ⟺ limitOff < lenOff。
	//
	// 两处绑定的必须是**同一个稳定变量**（函数内从不被写、地址未被取），
	// 否则两次看到的 X 可能不同，证明不成立。
	if f, ok2 := filled[arrName]; ok2 && blkIdx > f.after && f.lenVar != "" {
		// 线性下标 + 整除上界：`blk < nbytes/64` ⇒ `64*blk <= nbytes - 64`。
		// 与下面「直接变量」路径分开——这里的下标是一个表达式。
		if safe, decided := o.symbolicLinearSafe(idx, f, allFacts, blkIdx); decided {
			return safe
		}
		if idxName := o.valueName(idx); idxName != "" {
			var match *loopFact
			ambiguous := false
			for i := range facts {
				if facts[i].varName != idxName {
					continue
				}
				if match != nil {
					ambiguous = true
					break
				}
				match = &facts[i]
			}
			if match != nil && !ambiguous && match.limitVar == f.lenVar {
				// directBound 事实的强度只到「循环体入口处」：索引若已被
				// 写回，条件不再约束当前值。必须在访问点校验。
				if match.directBound && !o.directAccessSafe(block, access, idx, idxName, match.entryBody) {
					return false
				}
				if match.limitOff < f.lenOff {
					return true
				}
				// 上界不满足：不证明（照旧检查，安全方向），但也不再退回
				// 常量规则——长度是符号值，常量比较没有意义。
				return false
			}
		}
	}
	arrLen, ok := o.arrayKnownLen(arrName, constLens, filled, blkIdx)
	if !ok {
		return o.provenSafe(arr, idx, facts, constLens)
	}
	// 常量索引
	if ci, ok2 := idx.(*nir.ConstInt); ok2 {
		return ci.Val >= 0 && ci.Val < arrLen
	}
	// 线性组合下标：下界 >= 0 且最大值 < arrLen。
	//
	// 负常数偏移（如 `t-16`）过去一律放弃；但循环归纳变量若有可证的
	// 起点（如 `t := 16` 或上一循环的退出值 16），则 t-16 >= 0 可静态
	// 成立。这正好覆盖 sha256 消息扩展的 `w[t-16]` 等访问。
	terms, constPart, ok2 := o.linearTerms(idx)
	if !ok2 {
		return o.provenSafe(arr, idx, facts, constLens)
	}
	minTotal := constPart
	maxTotal := constPart
	for name, coef := range terms {
		if coef < 0 {
			return o.provenSafe(arr, idx, facts, constLens)
		}
		lim, ok3 := o.constLoopLimitAt(allFacts, name, blkIdx)
		if !ok3 {
			return o.provenSafe(arr, idx, facts, constLens)
		}
		start, ok4 := o.constLoopStart(allFacts, name, blkIdx)
		if !ok4 {
			return o.provenSafe(arr, idx, facts, constLens)
		}
		minTotal += coef * start
		maxTotal += coef * (lim - 1)
	}
	if minTotal < 0 {
		return false
	}
	return maxTotal < arrLen
}

// proveLinear 证明「线性下标 a*i + b 恒在界内」。
//
// 目标形态（sha256 的消息扩展是最典型的一例）：
//
//	for blk < n {                       // 外层，n 任意
//	    for t < 16 {                    // 内层，上界 16 是**常量**
//	        val base := blk*64 + t*4    // idx = 64*blk + 4*t
//	        buf[base + 3]               // idx = 64*blk + 4*t + 3
//	    }
//	}
//
// 证明方式：把下标解析成「常量系数 × 循环变量」的线性组合，每个变量的
// 取值范围由循环条件给出（`t < 16` → t ≤ 15）。取每个变量在其上界的
// 最大值求 idx_max，再与数组的已知长度比较。
//
// **只处理「上界是常量」的循环**：`for i < xs.len()` 那种上界依赖数组
// 自身的形态已被 proveBoundsInFunction 的 ③ 覆盖；这里若上界是运行期值，
// idx_max 不可知 → 直接放弃（decided=false，让调用方继续尝试其它规则）。
//
// 返回 (是否安全, 是否已判定)。decided=false 表示「不适用本规则」。
func (o *optimizer) proveLinear(arr, idx nir.Value, facts []loopFact, constLens map[string]int64) (bool, bool) {
	arrLen, ok := o.arrayLenOf(arr, constLens)
	if !ok || arrLen <= 0 {
		return false, false
	}
	// 解析下标：得到 常量项 + Σ(变量名 → 系数)
	terms, constPart, ok := o.linearTerms(idx)
	if !ok {
		return false, false
	}
	// 每个变量都必须有一个「上界为常量」的循环事实，且系数非负
	// （负系数会让 max 落在下界处，本规则不处理 —— 保守放弃）。
	total := constPart
	for name, coef := range terms {
		if coef < 0 {
			return false, false
		}
		limit, ok := o.constLoopLimit(facts, name)
		if !ok {
			return false, false
		}
		// `for name < limit` ⟹ name ≤ limit-1
		total += coef * (limit - 1)
	}
	if constPart < 0 {
		return false, false
	}
	return total < arrLen, true
}

// linearTerms 把索引表达式解析成「常量 + Σ(coef × 变量名)」。
//
// 支持的运算：常量、变量（val_ref）、加减、乘以常量。任何其它形态
// （数组下标、函数调用、非常量乘法）都返回 ok=false。
//
// 解析深度有限（默认 64 层），防止病态表达式把编译期拖死。
func (o *optimizer) linearTerms(v nir.Value) (map[string]int64, int64, bool) {
	terms := make(map[string]int64)
	constPart := int64(0)
	if !o.linearAccum(v, terms, &constPart, 0) {
		return nil, 0, false
	}
	return terms, constPart, true
}

func (o *optimizer) linearAccum(v nir.Value, terms map[string]int64, constPart *int64, depth int) bool {
	if depth > 64 || v == nil {
		return false
	}
	switch x := v.(type) {
	case *nir.ConstInt:
		*constPart += x.Val
		return true
	case *nir.VirtualRegister:
		// ① 这个 VR 由算术指令直接产生（`t*4` 的结果）→ 展开
		if inst := o.vrDefs[x.ID]; inst != nil {
			if ok, decided := o.linearFromInst(inst, terms, constPart, depth); decided {
				return ok
			}
		}
		// ② 是一次变量读取：
		//    - 变量有算术定义（`val base := t*4`）→ 沿该定义展开再继续
		//    - 否则视为自由变量（循环归纳变量），记入未知量集合
		//
		// 顺序很关键：只看名字会把 `base` 当成独立未知量，`t` 的上界
		// 信息完全用不上（实测 sha256 的 `buf[base+k]` 一条都消不掉）。
		if name := o.valRefNames[x.ID]; name != "" {
			// 变量的算术定义只有在**不是自增回边**时才展开。
			// `t = t + 1` 也建立了 nameDef，若沿它展开会永远绕回自身；
			// 这种变量正是循环归纳变量，应当作为自由变量记录。
			if defVR, ok := o.nameDef[name]; ok {
				if inst := o.vrDefs[defVR]; inst != nil {
					if ok2, decided := o.linearFromInst(inst, terms, constPart, depth); decided {
						return ok2
					}
				}
			}
			terms[name]++
			return true
		}
		// ③ alloca 槽直接作为操作数（`val_ref` 之前的最简形态）
		if name := o.slotNames[x.ID]; name != "" {
			if defVR, ok2 := o.nameDef[name]; ok2 {
				if d := o.vrDefs[defVR]; d != nil {
					if ok3, decided := o.linearFromInst(d, terms, constPart, depth); decided {
						return ok3
					}
				}
			}
			terms[name]++
			return true
		}
		return false
	}
	return false
}

// linearFromInst 尝试把「产生某 VR 的算术指令」展开成线性组合。
// decided=false 表示该指令不是可展开的算术形态。
func (o *optimizer) linearFromInst(inst nir.Instruction, terms map[string]int64, constPart *int64, depth int) (bool, bool) {
	switch d := inst.(type) {
	case *nir.AddInst:
		return o.linearAccum(d.LHS, terms, constPart, depth+1) &&
			o.linearAccum(d.RHS, terms, constPart, depth+1), true
	case *nir.SubInst:
		// a - b 转成 a + (-1)*b：只接受「减常量」，减变量不可判定符号
		if ci, ok := d.RHS.(*nir.ConstInt); ok {
			rhs := &nir.ConstInt{Val: -ci.Val}
			return o.linearAccum(d.LHS, terms, constPart, depth+1) &&
				o.linearAccum(rhs, terms, constPart, depth+1), true
		}
		return false, true
	case *nir.MulInst:
		// 乘法：一侧必须是常量，另一侧继续展开并整体放大系数
		if ci, ok := d.RHS.(*nir.ConstInt); ok {
			return o.linearScale(d.LHS, ci.Val, terms, constPart, depth+1), true
		}
		if ci, ok := d.LHS.(*nir.ConstInt); ok {
			return o.linearScale(d.RHS, ci.Val, terms, constPart, depth+1), true
		}
		return false, true
	case *nir.ShlInst:
		// 常量折叠常把 `t * 4` 变成 `t << 2` —— 按 2^k 系数展开
		sh, ok := d.RHS.(*nir.ConstInt)
		if !ok || sh.Val < 0 || sh.Val > 32 {
			return false, true
		}
		return o.linearScale(d.LHS, int64(1)<<uint(sh.Val), terms, constPart, depth+1), true
	}
	return false, false
}

// linearScale 把子表达式乘以常量 coef 后并入累加器。
//
// 用「先解析到临时累加器，再乘系数合并」的方式，避免在乘数为 0 或
// 表达式非法时污染外层累加器。
func (o *optimizer) linearScale(v nir.Value, coef int64, terms map[string]int64, constPart *int64, depth int) bool {
	sub := make(map[string]int64)
	subConst := int64(0)
	if !o.linearAccum(v, sub, &subConst, depth) {
		return false
	}
	for k, c := range sub {
		terms[k] += c * coef
	}
	*constPart += subConst * coef
	return true
}

// constLoopLimit 取变量所属循环的**常量**上界（`for v < limit`）。
// 多个事实里取最小的上界（更保守）。
func (o *optimizer) constLoopLimit(facts []loopFact, name string) (int64, bool) {
	best := int64(-1)
	found := false
	for _, f := range facts {
		if f.varName != name || !f.hasLimit {
			continue
		}
		if !found || f.limit < best {
			best = f.limit
			found = true
		}
	}
	return best, found
}

// loopFactAt 找到覆盖访问块的下标变量循环事实。
func (o *optimizer) loopFactAt(facts []loopFact, name string, blkIdx int) *loopFact {
	for i := range facts {
		f := &facts[i]
		if f.varName != name || f.directBound {
			continue
		}
		if f.blockIdx != nil && f.blockIdx[blkIdx] {
			return f
		}
	}
	return nil
}

// symbolicLinearSafe 证明线性下标 < lenVar + lenOff，其中数组长度是
// 符号变量（来自填充循环）。支持两类上界：
//
//   - 常量上界：`t < 16` ⇒ t ≤ 15；
//   - 整除上界：`blk < nbytes/64` ⇒ 64*blk ≤ nbytes - 64。
//
// 后者依赖 divFacts 与正除数。所有系数必须为正，且变量起点非负
// （否则下界无法保证）。
func (o *optimizer) symbolicLinearSafe(idx nir.Value, f fillFact, facts []loopFact, blkIdx int) (bool, bool) {
	terms, constPart, ok := o.linearTerms(idx)
	if !ok || len(terms) == 0 {
		return false, false
	}
	lower := constPart
	symCoef := int64(0)
	upperConst := constPart
	lenVarNonneg := false
	for name, coef := range terms {
		if coef <= 0 {
			return false, false
		}
		start, ok2 := o.constLoopStart(facts, name, blkIdx)
		if !ok2 || start < 0 {
			return false, false
		}
		lower += coef * start
		lf := o.loopFactAt(facts, name, blkIdx)
		if lf == nil {
			return false, false
		}
		if lf.hasLimit && lf.limitVar == "" {
			upperConst += coef * (lf.limit - 1)
			continue
		}
		if lf.limitVar != "" {
			if lf.limitVar == f.lenVar {
				symCoef += coef
				upperConst += coef * lf.limitOff
				lenVarNonneg = true
				continue
			}
			if df, exists := o.divFacts[lf.limitVar]; exists &&
				df.dividend == f.lenVar && df.divisor > 0 && coef%df.divisor == 0 &&
				lf.limitOff < 0 { // 只认严格上界：`blk < n/64` ⇒ 64*blk <= n-64
				symCoef += coef / df.divisor
				upperConst += coef * lf.limitOff
				// var >= 0 且 var < lenVar/divisor ⇒ lenVar > 0。
				lenVarNonneg = true
				continue
			}
		}
		return false, false
	}
	if lower < 0 || !lenVarNonneg || symCoef > 1 {
		return false, false
	}
	if symCoef == 1 {
		return upperConst < f.lenOff, true
	}
	// symCoef == 0：lenVar >= 0，需上界常数 < lenOff。
	return lenVarNonneg && upperConst < f.lenOff, true
}

// constLoopStart 取变量在访问点blkIdx之前的**已知下界**：
//   - 全局起点（val_decl 的常量 + 只做 +1）；
//   - 之前某个 `for v < L` 循环退出后 v >= L。
//
// 多个来源取最大值（最强下界）。出口块必须严格早于访问点，避免把
// 当前循环的上界误当成下界。
func (o *optimizer) constLoopStart(facts []loopFact, name string, blkIdx int) (int64, bool) {
	best := int64(0)
	found := false
	for _, f := range facts {
		if f.varName != name || f.directBound {
			continue
		}
		if f.hasStart && (!found || f.startVal > best) {
			best, found = f.startVal, true
		}
		if f.hasLimit && f.exitIdx >= 0 && f.exitIdx < blkIdx && (!found || f.limit > best) {
			best, found = f.limit, true
		}
	}
	return best, found
}

// constLoopLimitAt 取**覆盖当前访问块**的循环上界。
// 同一变量可被多个循环复用（sha256 的 t 先 <16 再 <64），
// 全局最小上界会把第二个循环的访问误判为上界 16 → 下标算出负数。
func (o *optimizer) constLoopLimitAt(facts []loopFact, name string, blkIdx int) (int64, bool) {
	best := int64(-1)
	found := false
	for _, f := range facts {
		if f.varName != name || !f.hasLimit {
			continue
		}
		if f.blockIdx == nil || !f.blockIdx[blkIdx] {
			continue
		}
		if !found || f.limit < best {
			best, found = f.limit, true
		}
	}
	if found {
		return best, true
	}
	return o.constLoopLimit(facts, name)
}

// vrDef 返回定义该 VR 的指令（全函数范围）。
func (o *optimizer) vrDef(id int) nir.Instruction {
	return o.vrDefs[id]
}

// arrayKey 把「数组表达式」解析成稳定的**元素身份**键：
//
//	val_ref %xs              → "xs"
//	StructGet(self, "parts") → "self.parts"（基对象必须是稳定变量）
//	其它（调用/下标/常量）   → ""
//
// 为什么需要：`for i < self.parts.len() { self.parts[i] }` 里循环条件与
// 循环体各读一次字段，VR 不同；只按变量名匹配（valueName）会漏掉这类
// 最常见的「遍历自己的容器字段」。键把两次读取归并为同一身份。
// 字段所在基变量必须稳定（函数内不被写），否则键可能对应不同数组。
func (o *optimizer) arrayKey(v nir.Value) string {
	return o.exprKey(v, false)
}

// lenKeyOf 把「数组表达式」解析成**长度身份**键（S5 守卫/assume 事实）。
//
// 比 arrayKey 多认三种「长度相同」的形态，它们只在长度维度成立：
//   - 全局变量读取 → "g:<符号>"（每次读取是独立 VR，但长度同一）；
//   - 克隆调用      → 与源数组同键（克隆复制当前长度）；
//   - Map 值 / 变量下标元素 → "map:m[\"k\"]" / "items[v:k]"。
//
// 键的根在 assume 与访问之间被改写/缩短时由 invalidationIdxs 撤销事实，
// 因此这里不要求根变量稳定（与 arrayKey 的区别）。
func (o *optimizer) lenKeyOf(v nir.Value) string {
	return o.exprKey(v, true)
}

// exprKey 数组表达式键的公共实现。lenMode=true 时生成长度身份键
// （见 lenKeyOf），否则生成元素身份键（见 arrayKey，结构键要求根稳定）。
func (o *optimizer) exprKey(v nir.Value, lenMode bool) string {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return ""
	}
	if n, ok2 := o.valRefNames[vr.ID]; ok2 {
		// 只读数组形参的 direct ABI：`fn f(xs []T)` 在 NIR 里拆成
		// `xs__dp`（数据指针）与 `xs__ln`（长度）两个参数。二者与源数组
		// 是同一个身份，键统一还原成 `xs`，循环条件与访问才能对上。
		if strings.HasSuffix(n, "__dp") {
			return strings.TrimSuffix(n, "__dp")
		}
		if strings.HasSuffix(n, "__ln") {
			return strings.TrimSuffix(n, "__ln")
		}
		return n
	}
	if inst := o.vrDefs[vr.ID]; inst != nil {
		switch d := inst.(type) {
		case *nir.StructGetInst:
			base := o.exprKey(d.Obj, lenMode)
			if base == "" {
				return ""
			}
			if !lenMode && !o.stableRoot(base) {
				return ""
			}
			return base + "." + d.Field
		case *nir.ArrGetInst:
			// 嵌套字面量/容器元素：`matrix[1]`。元素槽的指针/句柄在整个
			// 外层数组不被改写期间不变 → 用「外层键 + 下标」作为身份。
			// 长度身份还认变量下标（`items[k].tags.len()`，假设与访问
			// 用同一个 k；k 被改写时事实失效，见 invalidationIdxs）。
			base := o.exprKey(d.Arr, lenMode)
			if base == "" {
				return ""
			}
			if !lenMode && !o.stableRoot(base) {
				return ""
			}
			if ci, ok := d.Index.(*nir.ConstInt); ok && ci.BigVal == "" {
				return base + "[" + strconv.FormatInt(ci.Val, 10) + "]"
			}
			if !lenMode {
				return ""
			}
			if nm := o.valueName(d.Index); nm != "" {
				return base + "[v:" + nm + "]"
			}
			return ""
		case *nir.MapKeysInst:
			if k := o.exprKey(d.Map, lenMode); k != "" {
				return "keys:" + k
			}
		case *nir.MapValuesInst:
			if k := o.exprKey(d.Map, lenMode); k != "" {
				return "values:" + k
			}
		case *nir.MapGetInst:
			if !lenMode {
				return ""
			}
			return o.mapElemKey(d.Map, d.Key)
		case *nir.GlobalLoadInst:
			if !lenMode {
				return ""
			}
			return "g:" + d.Name
		case *nir.CallInst:
			// 克隆复制源数组的当前长度：同一长度的两个独立数组。
			if lenMode && strings.HasPrefix(d.Func, "nsoar_clone_desc") && len(d.Args) > 0 {
				return o.exprKey(d.Args[0], true)
			}
		}
	}
	// SSA VR 身份兜底：同一个 VR 结果永远表示同一个数组（句柄语义下
	// 扩容不改句柄）。用于 `for x in f()` / keys()/values() 这类无变量名形态。
	if o.vrDefs[vr.ID] != nil {
		return "vr" + strconv.Itoa(vr.ID)
	}
	return ""
}

// mapElemKey Map 取值的元素长度身份键：`map:<map键>["<常量键>"]`。
// 非常量键的 get 无法归一（不同读取取到的可能是不同值的数组）。
func (o *optimizer) mapElemKey(m, k nir.Value) string {
	base := o.exprKey(m, true)
	if base == "" {
		return ""
	}
	if s, ok := k.(*nir.ConstString); ok {
		return "map:" + base + "[\"" + s.Val + "\"]"
	}
	return ""
}

// lenKeyOfValue 把一个**初值表达式**解析成「它等于哪个数组的长度」的长度身份键。
//
// 覆盖 `val n := xs.len()` 的落地形态：
//   - `%v = arr.len %xs`（普通数组/字段容器）→ 用 arrLenKeyLen（已由
//     lenKeyOf 解析好的长度身份键）；
//   - `%v = val_ref %xs__ln`（只读形参 direct ABI）→ 去 `__ln` 还原成 `xs`；
//   - `val m := n`（n 本身已是长度别名）→ 查 lenAlias 传递下去。
//
// **绝不**退回到 exprKey 的「SSA VR 身份兜底」（`vr<ID>`）：那个兜底的含义是
// 「同一个 VR 结果表示同一个数组」，对长度身份毫无信息量。一旦让它进
// lenAlias，任何 `val q := 某算术结果` 都会被登记成「q 是某数组的长度」，
// 之后 matchIndexBound 会把 `for blk < q` 误判成 `blk < len(arr)` 形态，
// 把 `hasLimit=false` 的垃圾事实塞进 collectLoopFacts —— 真正的常量/整除
// 上界事实被顶掉，BCE 整个失效（实测 array/54_symbolic_bounds：
// `val nb := n / 4` 的 nb 被登记成 len 别名 → `blk < nb` 不再走 divFact
// 路径 → `a[blk*4+t]` 证不出来）。
//
// 解析不出返回空串（调用方据此不登记）。
func (o *optimizer) lenKeyOfValue(v nir.Value) string {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return ""
	}
	// ① 该 VR 本身就是某个数组的 len（arr.len 指令的结果）
	if key := o.arrLenKeyLen[vr.ID]; key != "" {
		return key
	}
	// ② VR 来自 val_ref：可能是 `xs__ln`，也可能是另一个别名变量
	if n, ok2 := o.valRefNames[vr.ID]; ok2 {
		if strings.HasSuffix(n, "__ln") {
			return strings.TrimSuffix(n, "__ln")
		}
		if key, ok3 := o.lenAlias[n]; ok3 {
			return key
		}
	}
	return ""
}

// stableRoot 表达式键的根变量是否稳定（函数内不被写、未取地址）。
// 容器元素/字段的身份依赖根对象不被重新赋值。
func (o *optimizer) stableRoot(key string) bool {
	root := key
	if i := strings.IndexAny(root, ".[:("); i >= 0 {
		root = root[:i]
	}
	return o.stableVars[root]
}

// valueName 把 nir.Value 沿 val_ref / arr.len 链解析成「变量名」。
//   - VirtualRegister 由 ValRefInst 产生 → 该变量的名字
//   - VirtualRegister 由 ArrLenInst 产生 → 其源数组的名字（带 "[]" 前缀区分）
//   - 裸 Value（如 Param 引用）→ 空
func (o *optimizer) valueName(v nir.Value) string {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return ""
	}
	if n, ok2 := o.valRefNames[vr.ID]; ok2 {
		return n
	}
	if src, ok2 := o.arrLenSrc[vr.ID]; ok2 {
		return src
	}
	return ""
}

// arrayShrinksInBlocks 循环体内是否对同一数组做 pop/remove（len 会缩短）。
//
// 规则 ③ 的前提是「数组长度只会增长」（push）。pop/remove 会缩短长度，
// 若同轮体里访问尚未处理的元素就可能真正越界——此时不得证明。
func (o *optimizer) arrayShrinksInBlocks(blocks []*nir.BasicBlock, key, name string) bool {
	for _, b := range blocks {
		for _, inst := range b.Instrs {
			var arr nir.Value
			switch x := inst.(type) {
			case *nir.ArrPopInst:
				arr = x.Arr
			case *nir.ArrRemoveInst:
				arr = x.Arr
			default:
				continue
			}
			if key != "" {
				if k := o.arrayKey(arr); k != "" && k == key {
					return true
				}
			}
			if name != "" && o.valueName(arr) == name {
				return true
			}
		}
	}
	return false
}

// collectLoopFacts 收集所有「for i < arr.len()」形态的循环事实。
//
// NIR 里的形态（来自 translator 的 for 三段式）：
//
//	bb_cond:  %a = val_ref %i
//	          %b = val_ref %arr
//	          %c = arr.len %b
//	          %d = icmp slt %a, %c
//	          br %d, label %bb_body, label %bb_exit
//	bb_body:  ... arr.get %arr2, %i2 ...
//	          %e = val_ref %i
//	          %f = add %e, 1
//	          write %i, %f
//	          br label %bb_update
//	bb_update: br label %bb_cond
func (o *optimizer) collectLoopFacts(fn *nir.Function) []loopFact {
	valRefs := o.valRefNames

	var facts []loopFact
	for bi, block := range fn.Blocks {
		cond, ok := block.Terminator.(*nir.CondBranchInst)
		if !ok {
			continue
		}
		// 条件必须直接来自 icmp
		cmpr, ok := valRefOf(cond.Cond, block)
		if !ok {
			continue
		}
		// 找 icmp slt/sle (i, len | const)
		sl, arrName, arrKey, limit, hasLimit, ok, boundOff := o.matchIndexBound(fn, cmpr)
		limVar := ""
		limOff := int64(0)
		if !ok {
			// 符号上界：`for i < X` / `for i <= X`，X 是**稳定变量**
			// （函数内从不被写、地址未被取），两处循环看到的是同一个值。
			var okSym bool
			sl, limVar, limOff, okSym = o.symbolicBound(cmpr)
			if !okSym {
				continue
			}
			ok = true
		}
		// 确认循环回边：body 块最终跳回本块
		bodyIdx := indexOfBlock(fn, cond.ThenBlock)
		if bodyIdx < 0 {
			continue
		}
		if !loopBackTo(fn, cond.ThenBlock, block) {
			continue
		}
		// 收集循环体块集合（body 及其后继直到回到 cond）
		bodyBlocks := collectLoopBody(fn, cond.ThenBlock, block)
		// 循环体内若对同一数组 pop/remove（len 缩短），`i < len` 不再保证
		// 访问时仍在界内 → 不建立该事实（保守方向）。
		if o.arrayShrinksInBlocks(bodyBlocks, arrKey, arrName) {
			continue
		}
		// 体内对归纳变量的写不是 +1（如 `m = m + p`）时，圆归纳变量的
		// 最大值不再能靠步长推算，但**循环入口条件本身**仍是当前值的
		// 直接上界：只要在写回之前访问，条件 `m <= X` 恒成立。
		// 这类事实只用于 directBound 证明（见 provenSafeAt）。
		direct := writesIndexOtherThanInc(bodyBlocks, sl, valRefs)
		_ = bi
		blockIdx := make(map[int]bool, len(bodyBlocks))
		for _, bodyBlock := range bodyBlocks {
			blockIdx[indexOfBlock(fn, bodyBlock)] = true
		}
		fact := loopFact{
			varName:     sl,
			arrName:     arrName,
			arrKey:      arrKey,
			blocks:      bodyBlocks,
			blockIdx:    blockIdx,
			limitVar:    limVar,
			limitOff:    limOff,
			directBound: direct,
			entryBody:   cond.ThenBlock,
			boundOff:    boundOff,
		}
		if direct {
			// 非 +1 步长的事实只走 directBound 证明：
			//   · provenSafe 的 arrName 路径假设「索引只 +1」，不能让它命中；
			//   · proveLinear 的常量上界路径同样依赖步长，已清空 hasLimit。
			fact.arrName = ""
			fact.arrKey = ""
			fact.hasLimit = false
			fact.limit = 0
		} else {
			fact.limit = limit
			fact.hasLimit = hasLimit
			fact.hasIdx0 = o.indexStartsAtZero(fn, sl)
			fact.startVal, fact.hasStart = o.indexStartValue(fn, sl)
		}
		fact.exitIdx = indexOfBlock(fn, cond.ElseBlock)
		facts = append(facts, fact)
	}
	return facts
}

// matchIndexBound 从 icmp 指令里提取 `i < len(arr)` 或 `i < 常量` 形态。
// 返回归纳变量名、数组变量名与**表达式键**（常量上界时为空）、常量上界、
// 及其存在性，以及左边写成 `i + C` 时的偏移 C（见 loopFact.boundOff）。
func (o *optimizer) matchIndexBound(fn *nir.Function, cmp *nir.ICmpInst) (string, string, string, int64, bool, bool, int64) {
	// 只认有符号小于/小于等于（for 循环的典型条件）
	if cmp.Cond != "slt" && cmp.Cond != "sle" {
		return "", "", "", 0, false, false, 0
	}
	// 左边允许写成 `i + C`（相邻元素比较/滑动窗口的典型上界）：
	// 归纳变量取 `i`，偏移记在 boundOff。左边不是「变量 + 常量」时拒绝。
	lhsName := o.valueName(cmp.LHS)
	boundOff := int64(0)
	if lhsName == "" {
		terms, constPart, okLin := o.linearTerms(cmp.LHS)
		if !okLin || constPart < 0 || len(terms) != 1 {
			return "", "", "", 0, false, false, 0
		}
		for n, coef := range terms {
			if coef != 1 {
				return "", "", "", 0, false, false, 0
			}
			lhsName = n
		}
		boundOff = constPart
	}
	if lhsName == "" {
		return "", "", "", 0, false, false, 0
	}
	// RHS 是常量 → `for i < 16`；`for i + C < 16` 等价于 `i < 16 - C`
	if ci, ok := cmp.RHS.(*nir.ConstInt); ok {
		limit := ci.Val
		// `i <= limit` 等价于 `i < limit+1`
		if cmp.Cond == "sle" {
			limit++
		}
		return lhsName, "", "", limit - boundOff, true, true, boundOff
	}
	// RHS 是 arr.len 的结果 → 取源数组名与表达式键
	rhsVR, ok := cmp.RHS.(*nir.VirtualRegister)
	if !ok {
		return "", "", "", 0, false, false, 0
	}
	arrName, hasName := o.arrLenSrc[rhsVR.ID]
	arrKey := o.arrLenKey[rhsVR.ID]
	if !hasName && arrKey == "" {
		// 只读数组形参 direct ABI：`i < xs__ln` 就是 `i < len(xs)`。
		if n := o.valueName(cmp.RHS); strings.HasSuffix(n, "__ln") {
			base := strings.TrimSuffix(n, "__ln")
			return lhsName, base, base, 0, false, true, boundOff
		}
		// 长度别名：`val n := xs.len()` 之后循环写成 `for i < n`。
		// n 恒等于 xs 的长度（登记时已验证 n 不被写回），因此上界就是
		// len(xs)，与 `for i < xs.len()` 完全等价。
		if n := o.valueName(cmp.RHS); n != "" {
			if key, okAlias := o.lenAlias[n]; okAlias && key != "" {
				return lhsName, n, key, 0, false, true, boundOff
			}
		}
		return "", "", "", 0, false, false, 0
	}
	return lhsName, arrName, arrKey, 0, false, true, boundOff
}

// symbolicBound 从 `i < X` / `i <= X` 提取符号上界（X 必须是稳定变量）。
// 返回 (归纳变量, 上界变量, off, ok)：`i <= X` → off=0（i 最大 = X），
// `i < X` → off=-1（i 最大 = X-1）。
func (o *optimizer) symbolicBound(cmp *nir.ICmpInst) (string, string, int64, bool) {
	if cmp.Cond != "slt" && cmp.Cond != "sle" {
		return "", "", 0, false
	}
	lhs := o.valueName(cmp.LHS)
	rhs := o.valueName(cmp.RHS)
	if lhs == "" || rhs == "" || lhs == rhs || !o.stableVars[rhs] {
		return "", "", 0, false
	}
	off := int64(0)
	if cmp.Cond == "slt" {
		off = -1
	}
	return lhs, rhs, off, true
}

// indexStartsAtZero 归纳变量的所有定义都是「0」或「自己 + 1」，且至少被
// 赋过一次 0——进入循环前它的值是 0，于是 `i < X` 恰迭代 X 次。
//
// 这是**填充长度事实的前提**：`for i := 5; i < 10` 只迭代 5 次，若仍按
// `len = 10` 推，长度就偏大、边界检查会被错误跳过。宁可少证不可错证。
func (o *optimizer) indexStartsAtZero(fn *nir.Function, name string) bool {
	start, ok := o.indexStartValue(fn, name)
	return ok && start == 0
}

// indexStartValue 归纳变量的所有定义都是**同一个常量起点**或「自己 + 1」，
// 且至少被赋过一次该常量。成立时循环体内变量恒 >= 起点。
func (o *optimizer) indexStartValue(fn *nir.Function, name string) (int64, bool) {
	if name == "" {
		return 0, false
	}
	start := int64(0)
	sawStart := false
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			var v nir.Value
			switch x := inst.(type) {
			case *nir.ValDeclInst:
				if x.Name != name {
					continue
				}
				v = x.Init
			case *nir.WriteInst:
				if x.Name != name {
					continue
				}
				v = x.Val
			default:
				continue
			}
			if v == nil {
				return 0, false
			}
			if ci, ok2 := v.(*nir.ConstInt); ok2 {
				if sawStart {
					// 多次常量赋值说明变量被重置：循环之间的值不再单调，
					// 不能用「上一循环退出值」当下界。保守放弃。
					return 0, false
				}
				start, sawStart = ci.Val, true
				continue
			}
			// 允许 `i = i + 1`：写回值是 AddInst 的结果 VR，沿 vrDefs 回溯。
			var add *nir.AddInst
			if vr, ok2 := v.(*nir.VirtualRegister); ok2 {
				if d, ok3 := o.vrDefs[vr.ID]; ok3 {
					add, _ = d.(*nir.AddInst)
				}
			}
			if add == nil {
				return 0, false
			}
			one, self := false, false
			for _, operand := range []nir.Value{add.LHS, add.RHS} {
				if c, ok3 := operand.(*nir.ConstInt); ok3 && c.Val == 1 {
					one = true
				}
				if o.valueName(operand) == name {
					self = true
				}
			}
			if !one || !self {
				return 0, false
			}
		}
	}
	return start, sawStart
}

// collectConstArrayLens 收集「长度在编译期已知」的数组。
//
// 返回两级映射：变量名 → 长度；值 VR → 长度（嵌套字面量/切片结果往往没有
// 稳定的变量名）。来源：
//   - ArrNewInst.Size / array_*_h(count) 是常量（数组字面量）；
//   - 变量初值直接是该 VR，或另一个**已知长度**的变量（move/复制）；
//   - 数组切片 `arr[lo:hi]` 且 lo/hi 常量、源长度已知 → hi-lo。
//
// 迭代到不动点（切片可能依赖经名字绑定的长度，名字绑定又依赖切片结果 VR）。
// 可变绑定的目标只有在函数内**从不 pop/remove**（长度单调不减）时才绑定：
// push 只会让长度变大，常量下标的证明仍然成立。
func (o *optimizer) collectConstArrayLens(fn *nir.Function) (map[string]int64, map[int]int64) {
	lens := make(map[string]int64)
	vrLen := make(map[int]int64)
	// 1) 字面量创建（常量的元素数 / 常量 count 的分配调用）
	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			switch x := inst.(type) {
			case *nir.ArrNewInst:
				if x.Result != nil {
					if ci, ok2 := x.Size.(*nir.ConstInt); ok2 {
						vrLen[x.Result.ID] = ci.Val
					}
				}
			case *nir.CallInst:
				if x.Result == nil || len(x.Args) < 2 {
					continue
				}
				if x.Func != "nsoar_array_arena_h" && x.Func != "nsoar_array_new_h" {
					continue
				}
				if ci, ok2 := x.Args[1].(*nir.ConstInt); ok2 && ci.Val > 0 {
					vrLen[x.Result.ID] = ci.Val
				}
			}
		}
	}
	// resolveLen 解析一个「长度值」：常量 / 已知 VR / 名字 / arr.len 结果。
	resolveLen := func(v nir.Value) (int64, bool) {
		switch t := v.(type) {
		case *nir.ConstInt:
			if t.BigVal == "" {
				return t.Val, true
			}
		case *nir.VirtualRegister:
			if n, ok := vrLen[t.ID]; ok {
				return n, true
			}
			if nm := o.valRefNames[t.ID]; nm != "" {
				if n, ok := lens[nm]; ok {
					return n, true
				}
			}
			if src, ok := o.arrLenSrc[t.ID]; ok {
				if n, ok2 := lens[src]; ok2 {
					return n, true
				}
			}
		}
		return 0, false
	}
	for pass := 0; pass < 4; pass++ {
		changed := false
		// 2) 名字绑定：ValDeclInit 指向已知长度的 VR / 值；Write 同理（保持旧行为）。
		for _, block := range fn.Blocks {
			for _, inst := range block.Instrs {
				switch x := inst.(type) {
				case *nir.ValDeclInst:
					if x.Name == "" {
						continue
					}
					if _, done := lens[x.Name]; done {
						continue
					}
					if vr, ok2 := x.Init.(*nir.VirtualRegister); ok2 {
						if n, ok3 := resolveLen(vr); ok3 {
							if o.bindableArrayLen(fn, x.Name, x.IsMut) {
								lens[x.Name] = n
								changed = true
							}
						}
					}
				case *nir.WriteInst:
					if x.Name == "" {
						continue
					}
					if vr, ok2 := x.Val.(*nir.VirtualRegister); ok2 {
						if n, ok3 := resolveLen(vr); ok3 {
							if old, done := lens[x.Name]; !done || old != n {
								if o.bindableArrayLen(fn, x.Name, true) {
									lens[x.Name] = n
									changed = true
								}
							}
						}
					}
				}
			}
		}
		// 3) 切片结果：`arr[lo:hi]` 长度 = hi - lo。
		for _, block := range fn.Blocks {
			for _, inst := range block.Instrs {
				c, ok := inst.(*nir.CallInst)
				if !ok || c.Result == nil || len(c.Args) < 4 {
					continue
				}
				if c.Func != "nsoar_array_slice_desc_h" && c.Func != "nsoar_array_slice_desc" {
					continue
				}
				if _, done := vrLen[c.Result.ID]; done {
					continue
				}
				lo, okLo := resolveLen(c.Args[1])
				hi, okHi := resolveLen(c.Args[2])
				srcLen, okSrc := resolveLen(c.Args[0])
				if !okLo || !okHi || !okSrc {
					continue
				}
				if lo < 0 || hi < lo || hi > srcLen {
					continue
				}
				vrLen[c.Result.ID] = hi - lo
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return lens, vrLen
}

// bindableArrayLen 该变量能否使用「已知长度」事实作为上界。
//
// 不可变绑定：长度只可能是常量（规范禁止 push/改元素）→ 总是安全。
// 可变绑定：push 只让长度变大（常量下标安全性仍成立），但 pop/remove 会让
// 长度变小 → 必须先证明函数内对同名数组没有 pop/remove。
func (o *optimizer) bindableArrayLen(fn *nir.Function, name string, isMut bool) bool {
	if !isMut {
		return true
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			var arr nir.Value
			switch x := inst.(type) {
			case *nir.ArrPopInst:
				arr = x.Arr
			case *nir.ArrRemoveInst:
				arr = x.Arr
			default:
				continue
			}
			if o.valueName(arr) == name {
				return false
			}
		}
	}
	return true
}

// blocksCoveredBy 返回当前块命中的循环事实（块必须在事实的循环体内）。
func (o *optimizer) blocksCoveredBy(facts []loopFact, block *nir.BasicBlock) []loopFact {
	var out []loopFact
	for _, f := range facts {
		for _, b := range f.blocks {
			if b == block {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// --- 小工具 ---

func vrNameOf(v nir.Value, valRefs map[int]string) string {
	if vr, ok := v.(*nir.VirtualRegister); ok {
		return valRefs[vr.ID]
	}
	return ""
}

func valRefOf(v nir.Value, block *nir.BasicBlock) (*nir.ICmpInst, bool) {
	vr, ok := v.(*nir.VirtualRegister)
	if !ok {
		return nil, false
	}
	for _, inst := range block.Instrs {
		if ic, ok2 := inst.(*nir.ICmpInst); ok2 && ic.Result != nil && ic.Result.ID == vr.ID {
			return ic, true
		}
	}
	return nil, false
}

func indexOfBlock(fn *nir.Function, b *nir.BasicBlock) int {
	for i, x := range fn.Blocks {
		if x == b {
			return i
		}
	}
	return -1
}

// loopBackTo 判断从 start 块出发能否沿边回到 header（限步防环）。
func loopBackTo(fn *nir.Function, start, header *nir.BasicBlock) bool {
	seen := make(map[*nir.BasicBlock]bool)
	stack := []*nir.BasicBlock{start}
	for len(stack) > 0 && len(seen) < len(fn.Blocks)+1 {
		b := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if b == nil || seen[b] {
			continue
		}
		seen[b] = true
		for _, succ := range successors(b) {
			if succ == header {
				return true
			}
			stack = append(stack, succ)
		}
	}
	return false
}

// collectLoopBody 收集 header 的 True 分支可达、且不越过 header 的块集合。
func collectLoopBody(fn *nir.Function, start, header *nir.BasicBlock) []*nir.BasicBlock {
	var out []*nir.BasicBlock
	seen := make(map[*nir.BasicBlock]bool)
	stack := []*nir.BasicBlock{start}
	for len(stack) > 0 {
		b := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if b == nil || b == header || seen[b] {
			continue
		}
		seen[b] = true
		out = append(out, b)
		for _, succ := range successors(b) {
			if succ != header {
				stack = append(stack, succ)
			}
		}
	}
	return out
}

func successors(b *nir.BasicBlock) []*nir.BasicBlock {
	if b == nil {
		return nil
	}
	switch t := b.Terminator.(type) {
	case *nir.BranchInst:
		return []*nir.BasicBlock{t.Target}
	case *nir.CondBranchInst:
		return []*nir.BasicBlock{t.ThenBlock, t.ElseBlock}
	}
	return nil
}

// writesIndexOtherThanInc 检查循环体内是否对归纳变量做了「不是 +1」的写。
// 保守：任何 write 都要求它的来源是 `add <同一变量>, 1`；否则视为不安全。
func writesIndexOtherThanInc(blocks []*nir.BasicBlock, varName string, valRefs map[int]string) bool {
	// 建 VR → 指令 索引（仅本块范围足够，循环体很小）
	for _, b := range blocks {
		for _, inst := range b.Instrs {
			w, ok := inst.(*nir.WriteInst)
			if !ok || w.Name != varName {
				continue
			}
			// 写值必须是 add(x, 1) 且 x 也是该变量的 val_ref
			add, ok2 := w.Val.(*nir.VirtualRegister)
			if !ok2 {
				return true
			}
			var addInst *nir.AddInst
			for _, i2 := range b.Instrs {
				if a, ok3 := i2.(*nir.AddInst); ok3 && a.Result != nil && a.Result.ID == add.ID {
					addInst = a
					break
				}
			}
			if addInst == nil {
				return true
			}
			if ci, ok4 := addInst.RHS.(*nir.ConstInt); !ok4 || ci.Val != 1 {
				return true
			}
			if vrNameOf(addInst.LHS, valRefs) != varName {
				return true
			}
		}
	}
	return false
}
