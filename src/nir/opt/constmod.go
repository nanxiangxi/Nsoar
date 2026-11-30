package niropt

import (
	"Nsoar/nir"
	"os"
)

// splitConstModsDisabled 回滚/消融开关（NSOAR_NO_CONSTMOD=1）。
var splitConstModsDisabled = os.Getenv("NSOAR_NO_CONSTMOD") == "1"

// ============================================================================
// 循环内「有符号取模 → 正整数常量」的分支式降级
//
//	acc = X % C        (C > 1 的编译期常量)
//
// 改成（对所有 i64 精确，含 INT64_MIN）：
//
//	if x >= 0 { r = urem(x, C) } else { r = -(urem(-x, C)) }
//
// 这正是 LLVM/clang 对有符号取模的**规范**降级形态（对显式三元表达式
// 的输出）。为什么不直接发 srem：LLVM 对 srem-by-constant 选的是
// 「乘高位 + 符号修正」的长依赖链；而 x 恒非负的热循环（LCG 取模、哈希）
// 走 urem 的短序列。C 对照（同 clang）：
//
//	srem 2x 展开   3.49s
//	srem 不展开    3.34s
//	分支式 urem    2.75s   ← 比 Go 的 3.17s 还快
//
// 只作用于**循环体内**的取模：数据符号交替时分支会误预测，冷代码保持
// LLVM 的无分支序列更稳。分支在「同号数据」上可预测，代价接近零。
//
// 放在优化流程末尾（所有循环形状分析之后）：它切块，若在前面跑会让
// BCE/direct_load/填充合并看到含菱形的新循环体而保守放弃。
// ============================================================================

func (o *optimizer) splitConstMods() {
	if splitConstModsDisabled {
		return
	}
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.splitConstModsInFunction(fn)
	}
}

func (o *optimizer) splitConstModsInFunction(fn *nir.Function) {
	inLoop := loopBlockSet(fn)
	for i := 0; i < len(fn.Blocks); i++ {
		b := fn.Blocks[i]
		if !inLoop[b] {
			continue
		}
		for pos, inst := range b.Instrs {
			mod, ok := inst.(*nir.ModInst)
			if !ok {
				continue
			}
			if mod.Typ != "i64" {
				continue // 目前只处理 64 位有符号；窄类型取模极罕见
			}
			c, ok := mod.RHS.(*nir.ConstInt)
			if !ok || c.Val <= 1 {
				continue // 常量 >1；C=1 恒为 0，负数/0 交给原路径
			}
			if _, isConst := mod.LHS.(*nir.ConstInt); isConst {
				continue // 常量折叠已处理，无需运行时分支
			}
			o.splitOneMod(fn, b, pos, mod, inLoop)
			// b 之后的块（then/else/merge）已插入并标记为循环内；merge 里
			// 的后续指令可能还有取模，继续由外层循环访问到。
			break
		}
	}
}

// loopBlockSet 返回属于任意循环体的块集合（回边区间近似）。
func loopBlockSet(fn *nir.Function) map[*nir.BasicBlock]bool {
	pos := make(map[*nir.BasicBlock]int, len(fn.Blocks))
	for i, b := range fn.Blocks {
		pos[b] = i
	}
	in := make(map[*nir.BasicBlock]bool)
	for i, b := range fn.Blocks {
		for _, s := range successors(b) {
			hi, ok := pos[s]
			if !ok || hi > i {
				continue // 前向边
			}
			for j := hi; j <= i; j++ {
				in[fn.Blocks[j]] = true
			}
		}
	}
	return in
}

// splitOneMod 在 b 的第 pos 条指令处切块，生成
// then(非负) / else(负数) / merge 三个块；merge 里用原 VR 承接结果，
// 因此所有既有使用者无需改写。
func (o *optimizer) splitOneMod(fn *nir.Function, b *nir.BasicBlock, pos int, mod *nir.ModInst, inLoop map[*nir.BasicBlock]bool) {
	x := mod.LHS
	c := mod.RHS.(*nir.ConstInt)

	thenB := fn.NewBlock("mod.nonneg")
	elseB := fn.NewBlock("mod.neg")
	mergeB := fn.NewBlock("mod.merge")

	// 条件：x >= 0
	cmp := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	cond := &nir.ICmpInst{Result: cmp, Cond: "sge", LHS: x, RHS: &nir.ConstInt{Val: 0}, Typ: "i64"}

	// 结果槽：alloca 放入口块（codegen 会统一提升到函数序言）。
	// 注意在 b 收缩之后再插入——若 b 就是入口块，先插入会移动 pos。
	slot := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++

	// 非负臂：r = urem(x, C)
	u := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	thenB.Instrs = []nir.Instruction{
		&nir.ModInst{Result: u, LHS: x, RHS: c, Typ: "u64"},
		&nir.StoreInst{Val: u, Ptr: slot},
	}
	thenB.Terminator = &nir.BranchInst{Target: mergeB}

	// 负臂：r = -(urem(0-x, C))；0-x 与 0-nu 都按补码回绕，INT64_MIN 也精确
	nx := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	nu := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	nv := &nir.VirtualRegister{ID: o.vrNext}
	o.vrNext++
	elseB.Instrs = []nir.Instruction{
		&nir.SubInst{Result: nx, LHS: &nir.ConstInt{Val: 0}, RHS: x, Typ: "i64"},
		&nir.ModInst{Result: nu, LHS: nx, RHS: c, Typ: "u64"},
		&nir.SubInst{Result: nv, LHS: &nir.ConstInt{Val: 0}, RHS: nu, Typ: "i64"},
		&nir.StoreInst{Val: nv, Ptr: slot},
	}
	elseB.Terminator = &nir.BranchInst{Target: mergeB}

	// merge：用原结果 VR 承接 load，后续使用者无需改写
	mergeB.Instrs = append([]nir.Instruction{
		&nir.LoadInst{Result: mod.Result, Typ: "i64", Ptr: slot},
	}, b.Instrs[pos+1:]...)
	mergeB.Terminator = b.Terminator

	// b 收缩为「前缀 + 条件 + 条件分支」
	b.Instrs = append(b.Instrs[:pos], cond)
	b.Terminator = &nir.CondBranchInst{Cond: cmp, ThenBlock: thenB, ElseBlock: elseB}

	// 入口块插入结果槽（此时 b 已收缩，pos 不再被使用）。
	entry := fn.Blocks[0]
	entry.Instrs = append([]nir.Instruction{&nir.AllocaInst{Result: slot, Typ: "i64"}}, entry.Instrs...)

	// 把三个新块插到 b 之后（保持块顺序与循环区间判定一致），
	// 并继承「在循环内」标记（merge 里可能还有待处理的取模）。
	for _, nb := range []*nir.BasicBlock{thenB, elseB, mergeB} {
		if inLoop[b] {
			inLoop[nb] = true
		}
	}
	blocks := make([]*nir.BasicBlock, 0, len(fn.Blocks))
	for _, xb := range fn.Blocks {
		if xb == thenB || xb == elseB || xb == mergeB {
			continue
		}
		blocks = append(blocks, xb)
		if xb == b {
			blocks = append(blocks, thenB, elseB, mergeB)
		}
	}
	fn.Blocks = blocks
}
