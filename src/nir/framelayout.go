package nir

import (
	"fmt"
	"sort"
)

// ============================================================================
// 状态机帧布局（backend=states）
//
// 帧头固定：
//   +0   pc        i64   0 = 从头开始；>0 = 恢复目标块 ID
//   +8   result    16B   状态机返回值（DONE 时由 StateReturnInst 写入）。
//                        16 字节以容纳 128 位结果（D378）；标量只用低 8 字节。
//   +24  参数区   每个参数占 SlotBytes(type) 字节（128 位占 16 字节）
//
// 之后依次是：局部变量（ValDecl）、核心 AllocaInst、StackAllocInst、其余
// 有定义的虚拟寄存器槽。所有值槽按 8 字节对齐；StackAlloc 按实际字节数。
//
// **命名规约**：槽用 "n:<变量名>" 与 "v:<VR ID>" 作为键。参数偏移按参数
// 类型序列累加（见 ParamOffsetOf），调用方与被调方用同一规则。
// ============================================================================

const (
	FramePCOffset     int64 = 0
	FrameResultOffset int64 = 8
	// FrameResultSize 结果区字节数：容纳 128 位结果（D378）。
	FrameResultSize int64 = 16
	FrameParamBase  int64 = FrameResultOffset + FrameResultSize // = 24
)

type FrameLayout struct {
	Size  int64
	Slots map[string]int64
	// AllocData: AllocaInst/StackAllocInst 的**数据区**偏移。
	// 它们除了一个 8 字节“指针槽”（Slots["v:<id>"]）外，还需要独立的
	// 数据区——否则指针指向自己的槽，写入数据会覆盖指针本身。
	AllocData map[int]int64
	// Names 保持分配顺序（调试/打印用）
	Names []string
}

func align8(v int64) int64 { return (v + 7) &^ 7 }

// ParamOffsetOf 按**参数类型序列**计算第 index 个参数的帧偏移。
//
// 帧参数区布局：+24 起依次排布，每个参数占 SlotBytes(type) 字节。
// 128 位参数占 16 字节，因此其后参数的偏移不再是 24+8*i。
// 调用方（emitStateCall 写参数）与被调方（帧布局读参数）必须用同一规则。
func ParamOffsetOf(paramTypes []string, index int) int64 {
	off := FrameParamBase
	for i := 0; i < index && i < len(paramTypes); i++ {
		off += SlotBytes(paramTypes[i])
	}
	return off
}

// ParamAreaSize 返回参数区的总字节数（含对齐）。
func ParamAreaSize(paramTypes []string) int64 {
	off := FrameParamBase
	for _, t := range paramTypes {
		off += SlotBytes(t)
	}
	return align8(off)
}

// ComputeFrameLayout 扫描函数体（必须已经过状态机 pass，指令集为最终形态）。
func ComputeFrameLayout(fn *Function) *FrameLayout {
	l := &FrameLayout{Slots: make(map[string]int64), AllocData: make(map[int]int64)}
	// VR 的静态类型：决定帧槽宽度（D378）。128 位值占两字（16 字节），
	// 否则跨挂起点后只保留低 64 位 → 静默截断。
	vrTypes := BuildVRTypeMap(fn)
	next := int64(16)
	alloc := func(size int64) int64 {
		if size < 8 {
			size = 8
		}
		off := next
		next = align8(next + size)
		return off
	}
	add := func(key string, size int64) int64 {
		if off, ok := l.Slots[key]; ok {
			return off
		}
		off := alloc(size)
		l.Slots[key] = off
		l.Names = append(l.Names, key)
		return off
	}

	for i := range fn.Params {
		// 参数槽由调用方按固定偏移写入，不参与 next 递增。
		// 偏移按参数真实槽宽累加（128 位占两字，D378）。
		paramTypes := make([]string, len(fn.Params))
		for k := range fn.Params {
			paramTypes[k] = fn.Params[k].Type
		}
		l.Slots["n:"+fn.Params[i].Name] = ParamOffsetOf(paramTypes, i)
	}
	paramTypes := make([]string, len(fn.Params))
	for k := range fn.Params {
		paramTypes[k] = fn.Params[k].Type
	}
	next = ParamAreaSize(paramTypes)

	for _, block := range fn.Blocks {
		for _, inst := range block.Instrs {
			switch it := inst.(type) {
			case *ValDeclInst:
				// 局部变量槽按其声明类型的槽宽分配；内联值结构体（P2b-2c）
				// 直接占本体字节。
				size := SlotBytes(it.Typ)
				if it.InlineSlot && it.InlineSize > 0 {
					size = it.InlineSize
				}
				add("n:"+it.Name, size)
			case *AllocaInst:
				add(fmt.Sprintf("v:%d", it.Result.ID), 8)
				if _, ok := l.AllocData[it.Result.ID]; !ok {
					l.AllocData[it.Result.ID] = alloc(8)
				}
			case *StackAllocInst:
				add(fmt.Sprintf("v:%d", it.Result.ID), 8)
				if _, ok := l.AllocData[it.Result.ID]; !ok {
					l.AllocData[it.Result.ID] = alloc(it.Size)
				}
			}
			for _, d := range inst.Defs() {
				if vr, ok := d.(*VirtualRegister); ok {
					// VR 槽按静态类型决定宽度（128 位 → 16 字节）
					add(fmt.Sprintf("v:%d", vr.ID), SlotBytes(vrTypes[vr.ID]))
				}
			}
		}
	}
	l.Size = align8(next)
	if l.Size < FrameParamBase {
		l.Size = FrameParamBase
	}
	return l
}

// SortedKeys 返回按偏移排序的槽键（调试/快照用）
func (l *FrameLayout) SortedKeys() []string {
	keys := make([]string, 0, len(l.Slots))
	for k := range l.Slots {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return l.Slots[keys[i]] < l.Slots[keys[j]] })
	return keys
}
