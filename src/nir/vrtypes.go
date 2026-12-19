package nir

import "strings"

// ============================================================================
// 虚拟寄存器类型表（VRTypeMap）
//
// 背景：无栈状态机把跨挂起点的值存进帧槽（统一按 i64 存），恢复时按原类型
// 还原（指针要 inttoptr、浮点要 bitcast、窄整数要 trunc）。"原类型"此前由
// codegen 的 `vrTypes` 记录，而它是**发射指令时的副作用**——62 处手工赋值，
// 且状态机变换后新建的指令不一定被覆盖。漏一处的表现是：
//
//   %ld.22 = load i64, ptr %fsp.21        ; 槽里存的是 i8*
//   %agnn  = icmp ne i8* %ld.22, null     ; 直接当指针用 → 非法 IR
//
// 或者更糟：类型对得上但语义错位，静默算错。
//
// 本文件把"每个 VR 的 LLVM 类型"变成**从 NIR 指令静态推导**的结果：
// 每条指令自己携带类型（ElemType / FieldType / RetType / Typ），扫描一遍即可
// 得到完整的 id → LLVM 类型映射，与发射顺序无关，也与是否发生过状态机变换无关。
//
// 这是 09_编译器/08_并发生命周期模型.md §4.3 的第 1 步实现。
// ============================================================================

// VRTypeMap 虚拟寄存器 ID → LLVM 类型（"i64" / "i8*" / "double" / "i1" …）
type VRTypeMap map[int]string

// BuildVRTypeMap 扫描函数全部指令，静态推导每个定义 VR 的 LLVM 类型。
//
// 只填**确定**的类型；推导不出的（极少数，如无类型来源的占位）不填，
// 由调用方决定是否报错——状态机帧槽需要类型时必须报错（见 state 校验）。
func BuildVRTypeMap(fn *Function) VRTypeMap {
	m := make(VRTypeMap)
	if fn == nil {
		return m
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if t, vr := vrTypeOf(inst); vr != nil && t != "" {
				m[vr.ID] = t
			}
		}
	}
	return m
}

// vrTypeOf 返回一条指令定义值（若有）的 LLVM 类型。
//
// 类型来源优先级：指令自带的显式类型字段 > 由操作数类型推导 > 指令类别固有类型。
func vrTypeOf(inst Instruction) (string, *VirtualRegister) {
	switch i := inst.(type) {
	// ---- 整数运算：结果位宽 = Typ ----
	case *AddInst:
		return llvmIntOf(i.Typ), i.Result
	case *SubInst:
		return llvmIntOf(i.Typ), i.Result
	case *MulInst:
		return llvmIntOf(i.Typ), i.Result
	case *DivInst:
		return llvmIntOf(i.Typ), i.Result
	case *ModInst:
		return llvmIntOf(i.Typ), i.Result
	case *BitAndInst:
		return llvmIntOf(i.Typ), i.Result
	case *BitOrInst:
		return llvmIntOf(i.Typ), i.Result
	case *BitXorInst:
		return llvmIntOf(i.Typ), i.Result
	case *BitNotInst:
		return llvmIntOf(i.Typ), i.Result
	case *ShlInst:
		return llvmIntOf(i.Typ), i.Result
	case *ShrInst:
		return llvmIntOf(i.Typ), i.Result

	// ---- 比较：结果恒为 i1 ----
	case *ICmpInst:
		return "i1", i.Result
	case *FCmpInst:
		return "i1", i.Result
	case *AndInst:
		return "i1", i.Result
	case *OrInst:
		return "i1", i.Result
	case *NotInst:
		return "i1", i.Result

	// ---- 内存与容器 ----
	case *AllocaInst:
		return "i8*", i.Result
	case *StackAllocInst:
		return "i8*", i.Result
	case *LoadInst:
		return mapTypeToLLVM(i.Typ), i.Result
	case *ArrGetInst:
		// 数组元素槽：元素类型由 ElemType 给出（空 = 机器字 i64）
		return mapTypeToLLVM(orDefault(i.ElemType, "i64")), i.Result
	case *ArrLenInst:
		return "i64", i.Result
	case *ArrReserveInst:
		// MAL 句柄编码：数组对象身份是句柄 i64。
		return "i64", i.Result
	case *ArrPushInst:
		// MAL 句柄编码：push 返回新数组句柄（i64）。
		return "i64", i.Result
	case *ArrPopInst:
		return mapTypeToLLVM(orDefault(i.ElemType, "i64")), i.Result
	case *ArrRemoveInst:
		// MAL 句柄编码：remove 返回新数组句柄（i64）。
		return "i64", i.Result
	case *MapGetInst:
		return mapTypeToLLVM(orDefault(i.ValType, "i64")), i.Result
	case *MapHasInst:
		return "i1", i.Result
	case *MapLenInst:
		return "i64", i.Result
	case *MapKeysInst:
		return "i8*", i.Result
	case *MapValuesInst:
		return "i8*", i.Result
	case *StructGetInst:
		ft := mapTypeToLLVM(i.FieldType)
		if ft == "void" {
			ft = "i8*"
		}
		return ft, i.Result
	case *TupleGetInst:
		return mapTypeToLLVM(i.Typ), i.Result
	case *StrLenInst:
		return "i64", i.Result
	case *StrConcatInst:
		return "i8*", i.Result
	case *GlobalLoadInst:
		return mapTypeToLLVM(i.Typ), i.Result
	case *ValRefInst:
		return mapTypeToLLVM(i.Typ), i.Result

	// ---- 调用 ----
	case *CallInst:
		if i.Result == nil {
			return "", nil
		}
		return mapTypeToLLVM(orDefault(i.RetType, "void")), i.Result
	case *CallIndirectInst:
		if i.Result == nil {
			return "", nil
		}
		return mapTypeToLLVM(orDefault(i.RetType, "void")), i.Result
	case *StateCallInst:
		if i.Result == nil {
			return "", nil
		}
		return mapTypeToLLVM(orDefault(i.RetType, "void")), i.Result

	// ---- 类型转换 ----
	case *BitcastInst:
		return mapTypeToLLVM(i.To), i.Result
	case *TruncInst:
		return mapTypeToLLVM(i.To), i.Result
	case *SExtInst:
		return mapTypeToLLVM(i.To), i.Result
	case *ZExtInst:
		return mapTypeToLLVM(i.To), i.Result
	case *SitToFpInst:
		return mapTypeToLLVM(i.To), i.Result
	case *FPToSiInst:
		return mapTypeToLLVM(i.To), i.Result
	case *FPExtInst:
		return mapTypeToLLVM(i.To), i.Result
	case *FPTruncInst:
		return mapTypeToLLVM(i.To), i.Result
	case *IntToPtrInst:
		return "i8*", i.Result
	case *PtrToIntInst:
		return mapTypeToLLVM(orDefault(i.Typ, "i64")), i.Result
	case *ValAddrInst:
		return "i8*", i.Result
	case *ElemAddrInst:
		return "i8*", i.Result
	case *GlobalAddrInst:
		return "i8*", i.Result
	}
	return "", nil
}

// llvmIntOf 把 NIR 整数类型串映射到 LLVM 整数类型（空 = i64）。
func llvmIntOf(t string) string {
	if t == "" {
		return "i64"
	}
	return mapTypeToLLVM(t)
}

// SlotBytes 返回 NIR 类型串在**容器槽 / 结构体字段 / 帧槽**中占用的字节数。
//
// 与 core.Type.SlotBytes 同一约定（D378）：值模型按「机器字槽」存放，
// 只有宽于机器字的 128 位整数占两字（16 字节），其余一律一字（8 字节）。
//
// 这是 nir 层的唯一槽宽事实来源——lower（数组/结构体降级）、codegen
// （字段偏移/帧槽）、framelayout 都从这里取，不允许再硬编码 8。
func SlotBytes(nirType string) int64 {
	switch nirType {
	case "i128", "u128":
		return 16
	}
	return 8
}

// IsWideSlot 判断 NIR 类型是否为跨字槽类型（128 位整数）。
func IsWideSlot(nirType string) bool {
	return SlotBytes(nirType) > 8
}

// ElemBytes 返回**数组元素**在数据段里的物理宽度（字节）。
//
// 与 SlotBytes 的区别：SlotBytes 是「机器字槽」宽度（局部变量、结构体
// 字段、帧槽、Map 值槽），统一按一字存放；数组元素是**密集存储**，按
// 真实宽度排布（否则 `[]u32` 白占一倍内存，填充/遍历带宽翻倍）。
//
// 物理布局仍由运行时拥有（MAL §9.8）：编译器与运行时通过每次数组调用
// 的 elemSize 实参达成一致，描述串（desc）用 'i1'/'i2'/'i4' 记录数组
// 元素的宽度，供 clone/drop 计算步长。
func ElemBytes(nirType string) int64 {
	switch MapTypeToLLVM(nirType) {
	case "i8":
		return 1
	case "i16":
		return 2
	case "i32", "float":
		return 4
	case "i128":
		return 16
	}
	return 8
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// mapTypeToLLVM 把 NIR 类型串映射为 LLVM 类型。
//
// 与 codegen 中的同名函数保持一致：这里是 NIR 层的静态类型推导，
// codegen 需要同一套映射来发射指令。两边都是纯函数、无状态，
// 因此各自持有一份而不跨包依赖（nir 不能依赖 codegen）。
func mapTypeToLLVM(typ string) string {
	if strings.HasPrefix(typ, "task_") || strings.HasPrefix(typ, "chan_") {
		return "i64" // 句柄
	}
	// MAL 句柄编码（阶段 3b）：数组与 Map 都是区域所有者 → 占句柄（i64）。
	// 定长数组 [N]T 运行时表示与 []T 相同（堆数组），也映射 i64。
	if strings.HasPrefix(typ, "[]") || strings.HasPrefix(typ, "[") ||
		strings.HasPrefix(typ, "map[") || typ == "map" {
		return "i64"
	}
	if strings.HasPrefix(typ, "shared_") {
		return "i8*"
	}
	if typ == "ptr" || strings.HasPrefix(typ, "ptr_") {
		return "i8*"
	}
	switch typ {
	case "i1":
		return "i1"
	case "i8", "u8":
		return "i8"
	case "i16", "u16":
		return "i16"
	case "i32", "u32":
		return "i32"
	case "i64", "u64":
		return "i64"
	case "i128", "u128":
		return "i128"
	case "f32", "float":
		return "float"
	case "f64", "double":
		return "double"
	case "bool":
		return "i1"
	case "string":
		return "i8*"
	case "cstr":
		return "i8*"
	case "void":
		return "void"
	default:
		return "i8*"
	}
}

// MapTypeToLLVM 把 NIR 类型串映射为 LLVM 类型（导出版，供 codegen 复用）。
// codegen 与 nir 曾各持一份完全相同的实现；收敛到此处单一来源，避免漂移。
func MapTypeToLLVM(typ string) string { return mapTypeToLLVM(typ) }
