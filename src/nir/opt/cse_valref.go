package niropt

import (
	"Nsoar/nir"
	"reflect"
)

// ============================================================================
// 阶段3 附加 pass：块内 ValRef 公共子表达式消除
//
// `%a = val_ref %nodes` 在 NIR 里是「读取变量当前值」。同一基本块内，
// 两次读取之间若没有对同一变量的 write/drop，两次结果**恒等**——可以
// 合并成一个 VR，后续使用者直接引用第一次的结果。
//
// 为什么必须做：codegen 无法自己合并。句柄解析（`nsoar_handle_to_ptr`）
// 在 codegen 里是独立调用，它的实参是两个不同的 SSA 名（%v1374 / %v1376），
// 即使两者都来自 `load i64, i64* %nodes` 且中间无 store，LLVM 也需要
// 完整的别名分析才能合并——实测 `clang -O2` 没有做（trees 的 build() 每
// 节点 2 次句柄解析）。
//
// 合并后：`nodes.len()` 与 `nodes.push()` 用同一个 ValRef → codegen 的
// 块内 CSE（h2pCSE）能识别出「同一句柄」并复用解析结果。
//
// 保守方向：
//   - 只在**同一基本块内**合并（跨块要支配性分析，收益/风险不划算）；
//   - 遇 WriteInst / DropInst / ValDeclInst 同名即清空该变量的缓存；
//   - 只合并 ValRefInst（其它指令的结果不可这样等价替换）。
// ============================================================================

// cseBlockValRefs 对模块内所有函数做块内 ValRef CSE。
func (o *optimizer) cseBlockValRefs() {
	for _, fn := range o.module.Functions {
		if fn.IsIntrinsic || len(fn.Blocks) == 0 {
			continue
		}
		o.cseValRefsInFunction(fn)
	}
}

func (o *optimizer) cseValRefsInFunction(fn *nir.Function) {
	for _, block := range fn.Blocks {
		// 变量名 → 该块内首次 val_ref 的 VR
		first := make(map[string]*nir.VirtualRegister)
		// 被合并掉的 VR → 替代 VR（可能链式，需最终解析）
		replace := make(map[int]*nir.VirtualRegister)
		// 本块内被取址（ValAddrInst）过的变量：地址逃逸后其值可能被
		// 被调方改写，跨调用不得复用。
		addressed := make(map[string]bool)
		var kept []nir.Instruction

		for _, inst := range block.Instrs {
			switch x := inst.(type) {
			case *nir.ValRefInst:
				if x.Result == nil {
					kept = append(kept, inst)
					continue
				}
				if prev, ok := first[x.Name]; ok {
					// **保留指令本体**，只把使用者指向首次的 VR。
					//
					// 为什么不能删：codegen 按指令顺序 emit，`emitCall` 会
					// 在发射前就 resolve 所有实参（含尚未 emit 的 ValRef
					// 结果）。删掉 ValRef 后该 VR 永远不会被定义，而
					// resolve 会为它分配一个悬空名字 → 非法 IR
					// （实测 fixed_array/map/string 等 5 个用例）。
					// 保留指令则定义一定存在（未使用，LLVM 会 DCE）。
					replace[x.Result.ID] = prev
					kept = append(kept, inst)
					continue
				}
				first[x.Name] = x.Result
			case *nir.WriteInst:
				delete(first, x.Name)
			case *nir.DropInst:
				if x.VarName != "" {
					delete(first, x.VarName)
				}
			case *nir.ValDeclInst:
				delete(first, x.Name)
			case *nir.ValAddrInst:
				// 变量取址（`val_addr %nodes` → 传给 mut 参数/闭包）：
				// 地址逃逸后，被调方可以通过它改写变量值，块内后续的
				// val_ref 不再与之前的等价。**必须清空该变量的缓存**。
				//
				// 漏这一步会让 `build(nodes, ...)` 递归调用后的
				// `nodes.len()` 复用递归前的句柄 → 越界 panic
				// （trees 实测）。
				delete(first, x.Name)
				addressed[x.Name] = true
			case *nir.CallInst:
				// 调用只能通过「已知逃逸的地址」改写局部变量，因此
				// 只需清掉本块内取过址的那些；没有取址的变量值不可能
				// 被被调方触及（局部槽对它是不可见的）。
				//
				// 原先无条件清空全部缓存，导致「len → 普通函数调用 →
				// push」这类形态完全失去 CSE 收益。
				for k := range addressed {
					delete(first, k)
				}
			}
			kept = append(kept, inst)
		}
		if len(replace) == 0 {
			continue
		}
		block.Instrs = kept
		// 把所有使用者里的被合并 VR 换成替代 VR（可能多级，先解析到底）
		resolve := func(vr *nir.VirtualRegister) *nir.VirtualRegister {
			seen := 0
			for seen < 64 {
				next, ok := replace[vr.ID]
				if !ok {
					return vr
				}
				vr = next
				seen++
			}
			return vr
		}
		subst := func(v nir.Value) nir.Value {
			if vr, ok := v.(*nir.VirtualRegister); ok {
				return resolve(vr)
			}
			return v
		}
		for _, inst := range block.Instrs {
			substituteUses(inst, subst)
		}
		if block.Terminator != nil {
			substituteUses(block.Terminator, subst)
		}
	}
}

// substituteUses 把指令的每个操作数过一遍替换函数。
//
// 用反射统一处理：NIR 有 80+ 种指令类型，逐个手写既易漏又会随新指令
// 失效。这里只处理「实现了 nir.Instruction 且字段类型为 nir.Value 或
// []nir.Value」的字段，其它字段原样保留。
func substituteUses(inst nir.Instruction, subst func(nir.Value) nir.Value) {
	rv := reflect.ValueOf(inst)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return
	}
	elem := rv.Elem()
	if elem.Kind() != reflect.Struct {
		return
	}
	valueIface := reflect.TypeOf((*nir.Value)(nil)).Elem()
	for i := 0; i < elem.NumField(); i++ {
		f := elem.Field(i)
		if !f.CanSet() {
			continue
		}
		ft := f.Type()
		switch {
		case ft == valueIface:
			if f.IsNil() {
				continue
			}
			old, ok := f.Interface().(nir.Value)
			if !ok {
				continue
			}
			nv := subst(old)
			if nv != nil {
				f.Set(reflect.ValueOf(nv))
			}
		case ft.Kind() == reflect.Slice && ft.Elem() == valueIface:
			for j := 0; j < f.Len(); j++ {
				old, ok := f.Index(j).Interface().(nir.Value)
				if !ok || old == nil {
					continue
				}
				nv := subst(old)
				if nv != nil {
					f.Index(j).Set(reflect.ValueOf(nv))
				}
			}
		}
	}
}
