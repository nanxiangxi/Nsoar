package niropt

import (
	"Nsoar/nir"
	"Nsoar/semantic"
	"fmt"
	"os"
)

// traceCloneSrc 诊断：NSOAR_CLONE_SRC_TRACE=1 时打印插入位置（默认关闭）。
func traceCloneSrc(format string, args ...any) {
	if os.Getenv("NSOAR_CLONE_SRC_TRACE") != "" {
		fmt.Fprintf(os.Stderr, "[clone-src] "+format+"\n", args...)
	}
}

// ============================================================================
// 区域继承值的「克隆源」收尾（S8-D 补充）
//
// `val v := f()`（f 是区域继承函数：返回值本体在调用方 arena 帧）后
// `v.clone()`：克隆只复制字段，**源值本体随 arena 回滚回收，但字段里的
// 静态/堆资源（字符串、克隆出的容器）不会随回滚释放** → 每轮泄漏一整套
// 字段资源（json 的 `out.set(key, v.clone())` 实测每轮泄漏克隆数组/字符串）。
//
// 判据（保守，绝不释放仍有用的值）：
//   - 变量标记 Ownership = OwnInCalleeRegion，未 move、未被捕获；
//   - 整个函数里该变量**只被读取一次**（恰好一条 ValRefInst），且该读取
//     的结果只被一条 `nsoar_clone_desc_h` 使用；
//   - 克隆描述是结构化 ConstDesc（Inline 值结构体跳过——值语义无需释放）。
//
// 成立时在克隆调用之后补 `nsoar_release_desc_h`（只释放字段，不 free 本体）。
// ============================================================================

// ReleaseInheritedCloneSources 给「唯一的克隆源」补字段释放，返回插入条数。
//
// 两部分：
//  1. 自动晋升克隆（AutoPromote）的源是**调用结果临时值**：克隆保留时
//     （未被包含证明消除）补 release_desc；
//  2. 变量形态（marker InCalleeRegion、全函数唯一读取且只供 clone 消费）。
func ReleaseInheritedCloneSources(m *nir.Module, markers *semantic.MemoryMarkers,
	extra []*semantic.MemoryMarkers) int {
	if m == nil {
		return 0
	}
	n := releaseLeftoverPromotionSources(m)
	// 变量形态暂不启用：注入器已经为这类变量在作用域结束发射 release
	// （json 的 parseObject/parseArray 实测：在克隆点再补一次会双释放，
	// 返回对象的 map 被提前释放 → Stringify 崩溃）。
	_ = markers
	_ = extra
	return n
}

// releaseLeftoverPromotionSources 自动晋升克隆若**没有被**包含证明消除，
// 源（区域继承调用临时值）的字段资源需要单独释放：克隆只复制字段，本体
// 随 arena 回滚，字段里的静态/堆资源不会随之释放。
func releaseLeftoverPromotionSources(m *nir.Module) int {
	inserted := 0
	for _, fn := range m.Functions {
		if fn == nil || len(fn.Blocks) == 0 {
			continue
		}
		defs := make(map[int]nir.Instruction)
		useCount := make(map[int]int)
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				for _, d := range inst.Defs() {
					if vr, ok := d.(*nir.VirtualRegister); ok && vr != nil {
						defs[vr.ID] = inst
					}
				}
				for _, u := range inst.Uses() {
					if vr, ok := u.(*nir.VirtualRegister); ok && vr != nil {
						useCount[vr.ID]++
					}
				}
			}
		}
		for _, b := range fn.Blocks {
			var out []nir.Instruction
			for _, inst := range b.Instrs {
				out = append(out, inst)
				call, ok := inst.(*nir.CallInst)
				if !ok || !call.AutoPromote || call.PromoteKind != nir.PromoteStore ||
					len(call.Args) < 2 {
					continue
				}
				vr, ok := call.Args[0].(*nir.VirtualRegister)
				if !ok || vr == nil || useCount[vr.ID] != 1 {
					continue
				}
				if _, isCall := defs[vr.ID].(*nir.CallInst); !isCall {
					continue
				}
				cd, ok := call.Args[1].(*nir.ConstDesc)
				if !ok || cd.Type == nil || cd.Type.Inline {
					continue
				}
				relFunc := "nsoar_release_desc"
				if call.Func == "nsoar_clone_desc_h" {
					relFunc = "nsoar_release_desc_h"
				}
				out = append(out, &nir.CallInst{
					Func:    relFunc,
					Args:    []nir.Value{call.Args[0], cd, &nir.ConstCString{Val: ""}},
					RetType: "void",
				})
				traceCloneSrc("promote src %s fn=%s", relFunc, fn.Name)
				inserted++
			}
			b.Instrs = out
		}
	}
	return inserted
}

// releaseInheritedVarCloneSources 变量形态（见文件头判据）。
func releaseInheritedVarCloneSources(m *nir.Module, markers *semantic.MemoryMarkers,
	extra []*semantic.MemoryMarkers) int {
	type varKey struct{ fn, name string }
	regions := make(map[varKey]*semantic.NodeMarker)
	add := func(mm *semantic.MemoryMarkers) {
		if mm == nil {
			return
		}
		for _, mk := range mm.All() {
			if mk == nil || mk.FuncName == "" || mk.VarName == "" {
				continue
			}
			if !mk.InCalleeRegion() || mk.IsMoved || mk.Captured {
				continue
			}
			k := varKey{mk.FuncName, mk.VarName}
			if _, ok := regions[k]; !ok {
				regions[k] = mk
			}
		}
	}
	add(markers)
	for _, mm := range extra {
		add(mm)
	}
	if len(regions) == 0 {
		return 0
	}

	count := 0
	for _, fn := range m.Functions {
		if fn == nil || len(fn.Blocks) == 0 {
			continue
		}
		var fnRegions []*semantic.NodeMarker
		for k, mk := range regions {
			if funcNameMatches(k.fn, fn.Name) {
				fnRegions = append(fnRegions, mk)
			}
		}
		if len(fnRegions) == 0 {
			continue
		}
		count += releaseForFunction(fn, fnRegions)
	}
	return count
}

// funcNameMatches 标记名与 NIR 函数名的后缀匹配（泛型特化/包前缀）。
func funcNameMatches(markerFn, nirFn string) bool {
	if markerFn == nirFn {
		return true
	}
	return hasDottedSuffix(markerFn, nirFn) || hasDottedSuffix(nirFn, markerFn)
}

func hasDottedSuffix(a, b string) bool {
	if len(b) >= len(a) {
		return false
	}
	n := len(b)
	return len(a) > n && a[len(a)-n:] == b && a[len(a)-n-1] == '.'
}

func releaseForFunction(fn *nir.Function, mks []*semantic.NodeMarker) int {
	// 每个变量的读取（ValRefInst）与写入（WriteInst）计数。
	refs := make(map[string][]*nir.ValRefInst)
	writes := make(map[string]int)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			switch x := inst.(type) {
			case *nir.ValRefInst:
				refs[x.Name] = append(refs[x.Name], x)
			case *nir.WriteInst:
				writes[x.Name]++
			}
		}
	}
	// 整函数的 VR → 使用它的指令（判断克隆读取结果是否只被克隆消费）。
	useOf := make(map[int][]nir.Instruction)
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			for _, u := range inst.Uses() {
				if vr, ok := u.(*nir.VirtualRegister); ok && vr != nil {
					useOf[vr.ID] = append(useOf[vr.ID], inst)
				}
			}
		}
	}
	inserted := 0
	for _, mk := range mks {
		name := mk.VarName
		if writes[name] > 0 || len(refs[name]) != 1 {
			continue
		}
		ref := refs[name][0]
		if ref.Result == nil {
			continue
		}
		users := useOf[ref.Result.ID]
		if len(users) != 1 {
			continue
		}
		clone, ok := users[0].(*nir.CallInst)
		if !ok || clone.Func != "nsoar_clone_desc_h" || len(clone.Args) < 2 || clone.Args[0] != nir.Value(ref.Result) {
			continue
		}
		cd, ok := clone.Args[1].(*nir.ConstDesc)
		if !ok || cd.Type == nil || cd.Type.Inline {
			continue
		}
		block := blockOfInst(fn, clone)
		if block == nil {
			continue
		}
		rel := &nir.CallInst{
			Func:    "nsoar_release_desc_h",
			Args:    []nir.Value{ref.Result, cd, &nir.ConstCString{Val: ""}},
			RetType: "void",
		}
		block.Instrs = insertAfter(block.Instrs, clone, rel)
		traceCloneSrc("var src %s fn=%s var=%s", rel.Func, fn.Name, name)
		inserted++
	}
	return inserted
}

func blockOfInst(fn *nir.Function, target nir.Instruction) *nir.BasicBlock {
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if inst == target {
				return b
			}
		}
	}
	return nil
}

func insertAfter(insts []nir.Instruction, after nir.Instruction, add nir.Instruction) []nir.Instruction {
	for i, inst := range insts {
		if inst == after {
			out := make([]nir.Instruction, 0, len(insts)+1)
			out = append(out, insts[:i+1]...)
			out = append(out, add)
			out = append(out, insts[i+1:]...)
			return out
		}
	}
	return insts
}
