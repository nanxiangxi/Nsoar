package niropt

import (
	"Nsoar/nir"
	"os"
)



// nonNilDisabled 回滚/消融开关（NSOAR_NO_NONNIL=1）。
var nonNilDisabled = os.Getenv("NSOAR_NO_NONNIL") == "1"

// ============================================================================
// 数组非空证明（跳过逐次判空）
//
// 背景：数组访问的内联发射会先判空——`arr == nil` 在语言里表示「空数组」
// （`.len()` 为 0、下标越界 panic），所以数据段指针为空时必须走慢路径/报错。
// 每个访问都带一次 `icmp ne` + 分支；在热循环里这既耗指令，也让 LLVM 的
// 向量化器放弃整个循环（循环体里有分支）。
//
// **证明来源（不是假设）**：运行时契约 `arena.nsr` 的 `arenaAlloc`——
// 分配失败**直接 panic，绝不返回空**。因此：
//
//	ArrNewInst 的结果  恒非零（构造函数分配失败即 panic，见 panicArrCtor）
//	ArrPushInst 的结果 恒非零（nil 数组 push 会物化一个新数组；否则原句柄）
//
// 于是「变量的**所有**定义都来自这两者（或来自另一个已证明非 nil 的变量）」
// ⟹ 该变量在其整个生命周期内非 nil。这与 MAL §3.3 的纪律一致：
// 前提由编译器**静态证明**，证明成立才省略运行时检查；证不出来保持判空。
//
// 保守性：只认上面三种来源。调用结果（可能返回 nil）、字段读取、参数
// 一律不认——宁可多一次判空。
// ============================================================================

// proveArrayNonNull 对模块内所有函数做「数组非空」证明并给访问打标记。
func (o *optimizer) proveArrayNonNull() {
	if nonNilDisabled {
		return
	}
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.proveArrayNonNullInFunction(fn)
	}
}

func (o *optimizer) proveArrayNonNullInFunction(fn *nir.Function) {
	good, valRefName, nonNilVR := analyzeArrayNonNull(fn)
	if len(good) == 0 {
		return
	}

	// ③ 给访问点打标记
	isNonNull := func(v nir.Value) bool {
		vr, ok := v.(*nir.VirtualRegister)
		if !ok {
			return false
		}
		if nonNilVR[vr.ID] {
			return true
		}
		if vn, ok2 := valRefName[vr.ID]; ok2 {
			return good[vn]
		}
		return false
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ArrGetInst:
				if isNonNull(x.Arr) {
					x.NullProven = true
				}
			case *nir.ArrSetInst:
				if isNonNull(x.Arr) {
					x.NullProven = true
				}
			case *nir.ArrLenInst:
				if isNonNull(x.Arr) {
					x.NullProven = true
				}
			}
		}
	}
}

// analyzeArrayNonNull 计算「恒非 nil 的数组变量」不动点。
// 返回 good（变量名）、valRefName（VR → 变量名）、nonNilVR（恒非零 VR）。
// 单点判据：proveArrayNonNull 与 push 回写消除共用（禁止两套推导）。
func analyzeArrayNonNull(fn *nir.Function) (map[string]bool, map[int]string, map[int]bool) {
	// ① 恒非零的值：数组构造与 push 的结果
	nonNilVR := make(map[int]bool)
	// ValRef 结果 VR → 变量名（用于「变量引用已证明非 nil 的变量」）
	valRefName := make(map[int]string)
	// 变量 → 它的全部定义值（ValDecl 初始化 + 所有 WriteInst）
	defs := make(map[string][]nir.Value)

	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ArrNewInst:
				if x.Result != nil {
					nonNilVR[x.Result.ID] = true
				}
			case *nir.ArrPushInst:
				if x.Result != nil {
					nonNilVR[x.Result.ID] = true
				}
			case *nir.ArrReserveInst:
				// reserve 对零值数组会先建空数组，非零数组句柄不变 → 恒非零
				if x.Result != nil {
					nonNilVR[x.Result.ID] = true
				}
				// 注意：**不能**把 ArrRemoveInst 也算进来——`arrayRemoveH`
				// 对零值数组返回的是 `r> arrH`（即 0），并非恒非零。
				// 保守方向：少证一条，多一次判空。
			case *nir.ValRefInst:
				if x.Result != nil {
					valRefName[x.Result.ID] = x.Name
				}
			case *nir.ValDeclInst:
				if x.Init != nil {
					defs[x.Name] = append(defs[x.Name], x.Init)
				}
			case *nir.WriteInst:
				defs[x.Name] = append(defs[x.Name], x.Val)
			}
		}
	}
	if len(defs) == 0 {
		return nil, valRefName, nonNilVR
	}

	// ② 不动点：变量非 nil ⟺ 每个定义值都恒非零（或是对已证明变量的 ValRef）
	good := make(map[string]bool)
	for changed := true; changed; {
		changed = false
		for name, vals := range defs {
			if good[name] || len(vals) == 0 {
				continue
			}
			all := true
			for _, v := range vals {
				vr, ok := v.(*nir.VirtualRegister)
				if ok && nonNilVR[vr.ID] {
					continue
				}
				if ok {
					if vn, ok2 := valRefName[vr.ID]; ok2 && good[vn] {
						continue
					}
				}
				all = false
				break
			}
			if all {
				good[name] = true
				changed = true
			}
		}
	}
	return good, valRefName, nonNilVR
}
