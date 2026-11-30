package nir

import (
	"fmt"

	"Nsoar/core"
)

// ============================================================================
// NIR 指令 — 统一定义在 nir 包中
// 包含核心指令和高级语义指令
// ============================================================================

// Value 值接口
type Value interface{ String() string }

// Instruction 指令接口
type Instruction interface {
	Defs() []Value
	Uses() []Value
	String() string
}

// ============================================================================
// 核心指令（直接映射 LLVM IR）
// ============================================================================

// --- 算术 ---

type AddInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *AddInst) Defs() []Value  { return []Value{i.Result} }
func (i *AddInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *AddInst) String() string { return fmt.Sprintf("%s = add %s, %s", i.Result, i.LHS, i.RHS) }

type SubInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *SubInst) Defs() []Value  { return []Value{i.Result} }
func (i *SubInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *SubInst) String() string { return fmt.Sprintf("%s = sub %s, %s", i.Result, i.LHS, i.RHS) }

type MulInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *MulInst) Defs() []Value  { return []Value{i.Result} }
func (i *MulInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *MulInst) String() string { return fmt.Sprintf("%s = mul %s, %s", i.Result, i.LHS, i.RHS) }

type DivInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *DivInst) Defs() []Value  { return []Value{i.Result} }
func (i *DivInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *DivInst) String() string { return fmt.Sprintf("%s = div %s, %s", i.Result, i.LHS, i.RHS) }

type ModInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *ModInst) Defs() []Value  { return []Value{i.Result} }
func (i *ModInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *ModInst) String() string { return fmt.Sprintf("%s = mod %s, %s", i.Result, i.LHS, i.RHS) }

// --- 比较 ---

type ICmpInst struct {
	Result   *VirtualRegister
	Cond     string
	LHS, RHS Value
	Typ      string
}

func (i *ICmpInst) Defs() []Value { return []Value{i.Result} }
func (i *ICmpInst) Uses() []Value { return []Value{i.LHS, i.RHS} }
func (i *ICmpInst) String() string {
	return fmt.Sprintf("%s = icmp %s %s, %s", i.Result, i.Cond, i.LHS, i.RHS)
}

type FCmpInst struct {
	Result   *VirtualRegister
	Cond     string
	LHS, RHS Value
	Typ      string
}

func (i *FCmpInst) Defs() []Value { return []Value{i.Result} }
func (i *FCmpInst) Uses() []Value { return []Value{i.LHS, i.RHS} }
func (i *FCmpInst) String() string {
	return fmt.Sprintf("%s = fcmp %s %s, %s", i.Result, i.Cond, i.LHS, i.RHS)
}

// --- 逻辑 ---

type AndInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
}

func (i *AndInst) Defs() []Value  { return []Value{i.Result} }
func (i *AndInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *AndInst) String() string { return fmt.Sprintf("%s = and %s, %s", i.Result, i.LHS, i.RHS) }

type OrInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
}

func (i *OrInst) Defs() []Value  { return []Value{i.Result} }
func (i *OrInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *OrInst) String() string { return fmt.Sprintf("%s = or %s, %s", i.Result, i.LHS, i.RHS) }

type NotInst struct {
	Result *VirtualRegister
	Val    Value
}

func (i *NotInst) Defs() []Value  { return []Value{i.Result} }
func (i *NotInst) Uses() []Value  { return []Value{i.Val} }
func (i *NotInst) String() string { return fmt.Sprintf("%s = not %s", i.Result, i.Val) }

// --- 位运算 ---

type BitAndInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string // 结果/操作数位宽类型（i8/i16/i32/i64/u8...；空 = i64）
}

func (i *BitAndInst) Defs() []Value { return []Value{i.Result} }
func (i *BitAndInst) Uses() []Value { return []Value{i.LHS, i.RHS} }
func (i *BitAndInst) String() string {
	return fmt.Sprintf("%s = bitand %s, %s", i.Result, i.LHS, i.RHS)
}

type BitOrInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *BitOrInst) Defs() []Value  { return []Value{i.Result} }
func (i *BitOrInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *BitOrInst) String() string { return fmt.Sprintf("%s = bitor %s, %s", i.Result, i.LHS, i.RHS) }

type BitXorInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *BitXorInst) Defs() []Value { return []Value{i.Result} }
func (i *BitXorInst) Uses() []Value { return []Value{i.LHS, i.RHS} }
func (i *BitXorInst) String() string {
	return fmt.Sprintf("%s = bitxor %s, %s", i.Result, i.LHS, i.RHS)
}

type BitNotInst struct {
	Result *VirtualRegister
	Val    Value
	Typ    string
}

func (i *BitNotInst) Defs() []Value  { return []Value{i.Result} }
func (i *BitNotInst) Uses() []Value  { return []Value{i.Val} }
func (i *BitNotInst) String() string { return fmt.Sprintf("%s = bitnot %s", i.Result, i.Val) }

type ShlInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string // 结果类型（决定位宽与截断；移位检查按该位宽）
}

func (i *ShlInst) Defs() []Value  { return []Value{i.Result} }
func (i *ShlInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *ShlInst) String() string { return fmt.Sprintf("%s = shl %s, %s", i.Result, i.LHS, i.RHS) }

type ShrInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
	Typ      string
}

func (i *ShrInst) Defs() []Value  { return []Value{i.Result} }
func (i *ShrInst) Uses() []Value  { return []Value{i.LHS, i.RHS} }
func (i *ShrInst) String() string { return fmt.Sprintf("%s = shr %s, %s", i.Result, i.LHS, i.RHS) }

// --- 内存 ---

type AllocaInst struct {
	Result *VirtualRegister
	Typ    string
}

func (i *AllocaInst) Defs() []Value  { return []Value{i.Result} }
func (i *AllocaInst) Uses() []Value  { return nil }
func (i *AllocaInst) String() string { return fmt.Sprintf("%s = alloca %s", i.Result, i.Typ) }

type LoadInst struct {
	Result *VirtualRegister
	Typ    string
	Ptr    Value
	// Invariant 发 `!invariant.load` 元数据：该地址在**函数生命周期内**
	// 内容不变，LLVM 可把它提出循环、跨调用复用。
	//
	// 由运行时源码的 `mem.loadPtrInvariant` / `mem.loadI64Invariant` 产生
	// （见 runtime/nsr/mem.nsr）。这是「区间静止」在 LLVM 层的表达——
	// 只能由**知道物理语义的一方**（运行时）声明，编译器不猜测。
	Invariant bool
}

func (i *LoadInst) Defs() []Value  { return []Value{i.Result} }
func (i *LoadInst) Uses() []Value  { return []Value{i.Ptr} }
func (i *LoadInst) String() string { return fmt.Sprintf("%s = load %s, %s", i.Result, i.Typ, i.Ptr) }

type StoreInst struct {
	Val, Ptr Value
	// Typ 非空时**覆盖**写入宽度（LLVM 类型串，如 "i8"/"i64"）。
	// 用于 `ptr<T>.store(v)`：写入宽度由指针的元素类型决定，而不是值的类型
	// （裸 `ptr` = `ptr<byte>`，写 1 字节）。为空时按值类型写入（旧行为）。
	Typ string
}

func (i *StoreInst) Defs() []Value  { return nil }
func (i *StoreInst) Uses() []Value  { return []Value{i.Val, i.Ptr} }
func (i *StoreInst) String() string { return fmt.Sprintf("store %s, %s", i.Val, i.Ptr) }

// --- 控制流 ---

type BranchInst struct{ Target *BasicBlock }

func (i *BranchInst) Defs() []Value  { return nil }
func (i *BranchInst) Uses() []Value  { return nil }
func (i *BranchInst) String() string { return fmt.Sprintf("br label %%bb%d", i.Target.ID) }

type CondBranchInst struct {
	Cond                 Value
	ThenBlock, ElseBlock *BasicBlock
}

func (i *CondBranchInst) Defs() []Value { return nil }
func (i *CondBranchInst) Uses() []Value { return []Value{i.Cond} }
func (i *CondBranchInst) String() string {
	return fmt.Sprintf("br %s, label %%bb%d, label %%bb%d", i.Cond, i.ThenBlock.ID, i.ElseBlock.ID)
}

type ReturnInst struct{ Val Value }

func (i *ReturnInst) Defs() []Value { return nil }
func (i *ReturnInst) Uses() []Value {
	if i.Val != nil {
		return []Value{i.Val}
	}
	return nil
}
func (i *ReturnInst) String() string {
	if i.Val != nil {
		return fmt.Sprintf("ret %s", i.Val)
	}
	return "ret void"
}

// --- 函数调用 ---

// PromoteKind 自动晋升深拷贝的原因（§9.2 迁移诊断分类）。
type PromoteKind uint8

const (
	// PromoteNone 非自动晋升（普通值语义拷贝）。
	PromoteNone PromoteKind = iota
	// PromoteStore region 值存入宿主（容器元素/Map 值/结构体字段/全局）。
	// 纯 region 模型下必须靠区间包含证明，证不出 = 编译错误。
	PromoteStore
	// PromoteCallArg 作为普通函数实参（所有权转移/被调方约束，由 §9.6 摘要处理）。
	PromoteCallArg
	// PromoteBoundary 跨任务/通道边界（§9.4 允许编译器透明拷贝）。
	PromoteBoundary
	// PromoteMutArg mut 借用实参的独立副本（实现策略，不属于持久化）。
	PromoteMutArg
	// PromoteReturn 返回路径形态未知时的兜底克隆（P5 transfer 统一后删除）。
	PromoteReturn
)

// PromoteKind 名称（诊断输出）。
func (k PromoteKind) String() string {
	switch k {
	case PromoteStore:
		return "store"
	case PromoteCallArg:
		return "call-arg"
	case PromoteBoundary:
		return "boundary"
	case PromoteMutArg:
		return "mut-arg"
	case PromoteReturn:
		return "return"
	}
	return "none"
}

// CallInst 普通函数调用
type CallInst struct {
	Result  *VirtualRegister
	Func    string
	Args    []Value
	RetType string
	// StringFresh 字符串返回调用是否把一份**新引用**交给调用方（S8-A
	// 字符串 ARC 契约）。翻译器用与绑定点相同的 `isStringFreshExpr`
	// 判定填写；false 表示借用/未知 → 调用结果不产生拥有型令牌，
	// 调用方需要 retain 才能长期持有。
	StringFresh bool
	// ArgOwned S8-A：调用点对每个**物理实参**的所有权转移判定
	// （len 与 Args 对齐；nil 表示未记录）。真 = 所有权交给被调方
	// （被调方拥有型形参），假 = 借用（只读/ mut / 标量）。
	//
	// 验证器把它与被调方 `Param.Owned` 交叉核对：两者不一致说明调用方与
	// 被调方的效果判定分叉（泛型特化/方法接收者/跨包），必须编译期报错。
	ArgOwned []bool
	// Suspend: 源码中带挂起标记 `!` 的调用点（ESC 效果分析的精确结果）。
	// 无栈状态机 pass 据此切分状态块。
	Suspend bool
	// ActiveVars: 调用点处仍在词法作用域内的局部变量名（外→内、声明顺序）。
	// 翻译器填；注入器据此生成取消清理用 CancelDrops。
	ActiveVars []string
	// CancelDrops: 取消时需释放的变量（逆声明序）。由 injector 按语义标记
	// 过滤后填入，供无栈状态机生成清理链。
	CancelDrops []CancelDrop
	// CancelDefers: 该挂起点处仍有效的 defer 调用（LIFO：先执行的在前面）。
	// 翻译器在标记 Suspend 时**快照**，取消时（states 后端）在清理链里
	// 逐个发射，语义与正常退出一致。
	//
	// 为什么必须快照而不是取消时再读 deferStack：翻译按词法顺序单遍进行，
	// NIR 里没有「作用域栈」这种运行时结构；只有挂起点那一刻知道「哪些
	// defer 还活着」。快照后 cancel 块就自足了。
	CancelDefers []CancelDefer
	// BoundsProven: 该调用是数组访问（nsoar_array_get/set）且编译器已静态
	// 证明下标在界内（BCE，见 nir/opt/bce.go）。lower 从 ArrGetInst/ArrSetInst
	// 搬运过来，codegen 据此跳过内联边界检查。
	BoundsProven bool
	// NullProven: 该调用是数组访问且编译器已静态证明**数组非 nil**
	// （句柄恒非零，见 nir/opt/nonnil.go）。lower 从 ArrGet/ArrSet/ArrLen
	// 搬运，codegen 据此跳过内联的判空分支与 `.len()` 的判空 phi。
	NullProven bool
	// HoistArrLoad: 该调用是数组访问且 MAL §3.7.4「区间静止」已证明——
	// 数组句柄在本循环内不变。codegen 用 preheader 缓存的指针，零解析。
	// 由 nir/opt/directload.go 置位，lower 从 ArrGetInst/ArrSetInst 搬运。
	HoistArrLoad bool
	// HandleProven: MAL §3.3 / §5.1「句柄有效性」已由编译器静态证明——
	// 句柄指向的对象所在 region 在使用点必然存活（本函数内分配 + 未逃逸
	// + 使用点前无作用域回退）。codegen 据此走 §3.7.1 的 release 后端形态，
	// 省掉逐层判空。
	//
	// 由 nir/opt/handleproof.go 置位。证不出来保持 false，codegen 继续用
	// 带检查的 debug 后端——语义完全一致，只是多几条指令。
	HandleProven bool
	// Tail: 该调用处于尾位置（结果立即被 return）。codegen 发射 `tail` 前缀，
	// LLVM 保证它不增长栈帧——尾递归因此可以跑到任意深度，不再依赖
	// clang -O2 是否愿意做 TRE（见 nir/opt/tailcall.go）。
	Tail bool
	// AutoPromote 该 clone 调用是编译器为「region 值跨宿主存储」自动插入的
	// 深拷贝（promoteArenaArg / promoteArenaArgForMut）。§9.2 纯 region 模型
	// 下这类位置应改为区间包含证明，证不出则编译错误；`NSOAR_PERSIST`
	// 用这两个字段做迁移清单/严格诊断。普通值语义拷贝不置位。
	AutoPromote bool
	PromotePos  core.SourcePos
	// PromoteKind 自动晋升的原因分类（持久化 store / 跨边界 / mut 实参 / 返回）。
	PromoteKind PromoteKind
	// PromoteSrcRegion 自动晋升值的源 region 编号（翻译期记录：被调方帧值
	// 在本函数当前词法作用域内分配/移交；0 = 未知）。§9.2 包含证明据此
	// 判断能否直接存句柄而省略深拷贝。仅 AutoPromote 时有意义。
	PromoteSrcRegion int
}

// CancelDrop 取消清理时对单个局部变量的释放描述（与 DropInst 语义一致）。
type CancelDrop struct {
	Name string
	// DropType 结构化描述（§8 D3）。
	DropType  *core.DropType
	ArenaElem bool
	Kind      string
	DropperFn string
	// DropFn 编译期生成的槽级析构函数名（S2-E3）：取消清理时以变量槽地址
	// 调用它。非空时 codegen 不再走 desc 解释路径。
	DropFn     string
	PooledFree bool
}

func (i *CallInst) Defs() []Value {
	if i.Result != nil {
		return []Value{i.Result}
	}
	return nil
}
func (i *CallInst) Uses() []Value { return i.Args }
func (i *CallInst) String() string {
	args := ""
	for j, arg := range i.Args {
		if j > 0 {
			args += ", "
		}
		args += arg.String()
	}
	return fmt.Sprintf("%s = call %s @%s(%s)", i.Result, i.RetType, i.Func, args)
}

// CallIndirectInst 通过函数指针间接调用
type CallIndirectInst struct {
	Result   *VirtualRegister
	FnPtr    Value    // 函数指针值
	Args     []Value  // 参数列表
	RetType  string   // 返回类型
	ArgTypes []string // 参数类型列表（用于 LLVM 类型签名）
}

func (i *CallIndirectInst) Defs() []Value {
	if i.Result != nil {
		return []Value{i.Result}
	}
	return nil
}
func (i *CallIndirectInst) Uses() []Value { return append([]Value{i.FnPtr}, i.Args...) }
func (i *CallIndirectInst) String() string {
	args := ""
	for j, arg := range i.Args {
		if j > 0 {
			args += ", "
		}
		args += arg.String()
	}
	return fmt.Sprintf("%s = call %s %s(%s)", i.Result, i.RetType, i.FnPtr, args)
}

// ============================================================================
// ESC 无栈状态机指令（backend=states；由 nir/state pass 生成）
// ============================================================================

// StateCallInst 调用另一个状态机函数（resume ABI）：
//
//	frame[8] = call i32 @callee__resume(i8* %frame, i32 0)
//	result   = load i64, frame + 8
//
// 调用方在第一次执行前用 FrameAllocInst 取得子帧；挂起恢复后重新执行本指令
// （参数从调用方帧槽重新加载，帧指针保持不变）。
type StateCallInst struct {
	Result    *VirtualRegister // 被调函数返回值（void 时为 nil）
	Status    *VirtualRegister // resume 返回状态（0=DONE 1=SUSPENDED 2=CANCELLED）
	Func      string
	Args      []Value
	RetType   string
	ArgTypes  []string
	Frame     Value // i8* 子帧（FrameAllocInst 的结果）
	FrameSize int64 // 子帧字节数（诊断用）
}

func (i *StateCallInst) Defs() []Value {
	var out []Value
	if i.Result != nil {
		out = append(out, i.Result)
	}
	if i.Status != nil {
		out = append(out, i.Status)
	}
	return out
}
func (i *StateCallInst) Uses() []Value { return append([]Value{i.Frame}, i.Args...) }
func (i *StateCallInst) String() string {
	return fmt.Sprintf("%s, %s = state_call %s", i.Result, i.Status, i.Func)
}

// SuspendInst 挂起返回：保存 pc 并让 resume 返回 SUSPENDED(1)
type SuspendInst struct{ State int64 }

func (i *SuspendInst) Defs() []Value  { return nil }
func (i *SuspendInst) Uses() []Value  { return nil }
func (i *SuspendInst) String() string { return fmt.Sprintf("suspend state=%d", i.State) }

// StateReturnInst 状态机正常返回：结果写入帧头并返回 DONE(0)
type StateReturnInst struct{ Val Value }

func (i *StateReturnInst) Defs() []Value { return nil }
func (i *StateReturnInst) Uses() []Value {
	if i.Val != nil {
		return []Value{i.Val}
	}
	return nil
}
func (i *StateReturnInst) String() string { return "state_ret" }

// FrameAllocInst 分配状态机子帧（首次执行；恢复路径不重新分配）
type FrameAllocInst struct {
	Result *VirtualRegister
	Size   int64
}

func (i *FrameAllocInst) Defs() []Value { return []Value{i.Result} }
func (i *FrameAllocInst) Uses() []Value { return nil }
func (i *FrameAllocInst) String() string {
	return fmt.Sprintf("%s = frame_alloc %d", i.Result, i.Size)
}

// StateDispatchInst 状态机入口派发：读取帧头 pc 并跳转到恢复块。
// pc==0 → Start（函数体第一条语句所在的块）；pc==Resumes[i].ID → 对应恢复块。
// status==2（CANCELLED）→ CancelTargets[pc]（该挂起点的编译期清理链）。
type StateDispatchInst struct {
	Start         *BasicBlock
	Resumes       []*BasicBlock
	CancelTargets map[int64]*BasicBlock
}

func (i *StateDispatchInst) Defs() []Value { return nil }
func (i *StateDispatchInst) Uses() []Value { return nil }
func (i *StateDispatchInst) String() string {
	return fmt.Sprintf("state_dispatch start=bb%d resumes=%d", i.Start.ID, len(i.Resumes))
}

// CancelDefer 取消时要执行的一次 defer 调用（纯数据，可跨 pass 传递）。
//
// 实参已经在 defer 语句处求值并存进隐藏变量（见 translateDefer），
// 这里只记「调哪个函数、传哪些槽」，取消时按原样发射即可。
type CancelDefer struct {
	// Func: NIR 层的函数名（已解析为可调用的符号名，如 "fmt_Println"）。
	Func string
	// Args: 实参名（隐藏变量的名字，如 "__defer_arg_3"）。
	Args []string
	// ArgTypes: 与 Args 一一对应的 NIR 类型名。
	ArgTypes []string
	// RetType: 被调函数返回类型（取消路径要丢弃返回值）。
	RetType string
}

// CancelDeferInst 取消清理：执行一次 defer 调用（清理链中发射）。
type CancelDeferInst struct {
	Defer CancelDefer
}

func (i *CancelDeferInst) Defs() []Value  { return nil }
func (i *CancelDeferInst) Uses() []Value  { return nil }
func (i *CancelDeferInst) String() string { return "cancel_defer " + i.Defer.Func }

// CancelDropsInst 取消清理：释放一个局部变量（清理链中发射）。
// 语义与 DropInst 降级后的序列一致（load 变量槽 → 调用对应释放函数）。
type CancelDropsInst struct {
	Drop CancelDrop
}

func (i *CancelDropsInst) Defs() []Value { return nil }
func (i *CancelDropsInst) Uses() []Value { return nil }
func (i *CancelDropsInst) String() string {
	return fmt.Sprintf("cancel_drop %%%s (%s)", i.Drop.Name, i.Drop.Kind)
}

// CancelStateCallInst 取消清理：以 CANCELLED 状态恢复被调状态机，让它执行
// 自己的清理链（返回后被调帧由随后 FrameFreeInst 释放）。
type CancelStateCallInst struct {
	Func  string
	Frame Value
}

func (i *CancelStateCallInst) Defs() []Value  { return nil }
func (i *CancelStateCallInst) Uses() []Value  { return []Value{i.Frame} }
func (i *CancelStateCallInst) String() string { return "cancel_state_call " + i.Func }

// CancelReturnInst 清理链终点：resume 返回 CANCELLED(2)
type CancelReturnInst struct{}

func (i *CancelReturnInst) Defs() []Value  { return nil }
func (i *CancelReturnInst) Uses() []Value  { return nil }
func (i *CancelReturnInst) String() string { return "cancel_ret" }

// FrameFreeInst 释放状态机子帧（被调方 DONE 之后）
type FrameFreeInst struct{ Frame Value }

func (i *FrameFreeInst) Defs() []Value  { return nil }
func (i *FrameFreeInst) Uses() []Value  { return []Value{i.Frame} }
func (i *FrameFreeInst) String() string { return fmt.Sprintf("frame_free %s", i.Frame) }

// PtrToIntInst 指针转整数（用于存储函数指针）
type PtrToIntInst struct {
	Result *VirtualRegister
	Ptr    Value
	Typ    string
}

func (i *PtrToIntInst) Defs() []Value { return []Value{i.Result} }
func (i *PtrToIntInst) Uses() []Value { return []Value{i.Ptr} }
func (i *PtrToIntInst) String() string {
	return fmt.Sprintf("%s = ptrtoint %s to %s", i.Result, i.Ptr, i.Typ)
}

// AtomicInst 原子读改写（unsafe 的 mem.atomic*，文档 19_unsafe.md §5.4）。
// 后端直接发射硬件原子指令（x86: lock xadd / lock cmpxchg / xchg）。
//
//	Op: "load" | "store" | "add" | "sub" | "cas" | "fence"
//	Ptr: 目标 int64 槽（8 字节对齐）
//	A/B: 操作数（store=值；add/sub=增量；cas=A 为 expected、B 为 new）
//
// 返回值为 int64：load/store/fence 无结果（Result=nil）；add/sub 返回新值；
// cas 返回读到的旧值（与 expected 相等即成功）。
type AtomicInst struct {
	Op     string
	Result *VirtualRegister
	Ptr    Value
	A      Value
	B      Value
}

func (i *AtomicInst) Defs() []Value {
	if i.Result == nil {
		return nil
	}
	return []Value{i.Result}
}

func (i *AtomicInst) Uses() []Value {
	var uses []Value
	if i.Ptr != nil {
		uses = append(uses, i.Ptr)
	}
	if i.A != nil {
		uses = append(uses, i.A)
	}
	if i.B != nil {
		uses = append(uses, i.B)
	}
	return uses
}

func (i *AtomicInst) String() string {
	return fmt.Sprintf("atomic.%s %s", i.Op, i.Ptr)
}

// ValAddrInst 取变量的存储地址（unsafe 的 mem.addressOf，文档 19_unsafe.md §5）。
// 结果是该变量 alloca 槽的指针（i8*）：变量离开作用域后即悬垂，由使用者负责。
type ValAddrInst struct {
	Result *VirtualRegister
	Name   string
	// AsMutArg 为 mut 参数调用点取址（D309）：结果类型是 `T**`（调用方槽的
	// 地址，按引用传递），而不是常规的 `i8*`。
	AsMutArg bool
}

func (i *ValAddrInst) Defs() []Value  { return []Value{i.Result} }
func (i *ValAddrInst) Uses() []Value  { return nil }
func (i *ValAddrInst) String() string { return fmt.Sprintf("%s = val_addr %%%s", i.Result, i.Name) }

// ElemAddrInst 取「子对象的存储地址」：结构体字段、数组元素、全局变量。
//
// 为什么需要独立指令：`mut` 参数按引用传递（D309），调用点必须交出**实参
// 自身的槽地址**。ValAddrInst 只覆盖裸标识符——结构体字段（`bump(w.s, 1)`）、
// 数组元素（`bump(xs[0], 1)`）、全局变量（`bump(G, 1)`）此前都退化成「传值」，
// 被调方把值当指针写：前两者段错误，后者生成非法 IR `call void @bump(* %G)`。
//
// 统一用「基地址 + 字节偏移」表达子对象位置：
//   - Base 为 nil 表示全局变量，Symbol 是 LLVM 全局符号名；
//   - Index 非 nil 表示数组元素，偏移 = Index × ElemSize；
//   - 否则偏移为常量 Offset（结构体字段恒 8 字节）。
//
// 结果是 i8*（指向子对象本体）。NIR 内部不区分指针的 pointee 类型，
// codegen 按 AsMutArg 决定写不写 `T**`——运行期都是同一个机器字。
type ElemAddrInst struct {
	Result *VirtualRegister
	// Base 基对象指针（结构体本体 / 数组本体）；nil 表示全局变量。
	Base Value
	// Symbol 全局符号名（Base 为 nil 时有效）。
	Symbol string
	// Offset 相对 Base 的字节偏移（常量；Index 为 nil 时使用）。
	Offset int64
	// Index 数组元素下标（非 nil 时按 Index × ElemSize 计算偏移）。
	Index Value
	// ElemSize 数组元素字节宽度（恒 8：Nsoar 容器统一 8 字节槽）。
	ElemSize int64
	// AsMutArg 为 mut 参数调用点取址：结果按 `T**` 处理。
	AsMutArg bool
	// InlineBody 取址目标本身是内联值结构体本体（P2b-2）：mut 参数 ABI
	// 仍要 `T**`，codegen 需把本体地址放进临时槽再传槽地址。
	InlineBody bool
}

func (i *ElemAddrInst) Defs() []Value { return []Value{i.Result} }
func (i *ElemAddrInst) Uses() []Value {
	var uses []Value
	if i.Base != nil {
		uses = append(uses, i.Base)
	}
	if i.Index != nil {
		uses = append(uses, i.Index)
	}
	return uses
}
func (i *ElemAddrInst) String() string {
	if i.Base == nil {
		return fmt.Sprintf("%s = elem_addr @%s", i.Result, i.Symbol)
	}
	if i.Index != nil {
		return fmt.Sprintf("%s = elem_addr %s[%s]", i.Result, i.Base, i.Index)
	}
	return fmt.Sprintf("%s = elem_addr %s+%d", i.Result, i.Base, i.Offset)
}

// GlobalAddrInst 取全局变量的地址（mem.addressOf 作用于全局值）。
// 全局变量在 LLVM 里是模块级符号，其名字本身就是地址，不需要 alloca 槽——
// 局部变量的 ValAddrInst 在 codegen 里找不到槽时会退化为空指针，因此全局
// 必须走这条指令（D225）。
type GlobalAddrInst struct {
	Result *VirtualRegister
	Name   string
	Typ    string
}

func (i *GlobalAddrInst) Defs() []Value { return []Value{i.Result} }
func (i *GlobalAddrInst) Uses() []Value { return nil }
func (i *GlobalAddrInst) String() string {
	return fmt.Sprintf("%s = global_addr @%s", i.Result, i.Name)
}

// StackAllocInst 栈上分配原始字节块（逃逸分析判定为局部的结构体本体）
// 由 codegen 提升到入口块（跨迭代复用同一槽），分配点发射清零
type StackAllocInst struct {
	Result *VirtualRegister
	Size   int64 // 字节数（字段数×8）
	// NoZero 所有字段随后都会被写（字面量提供全部字段）：入口清零可省。
	// 栈槽提升到函数入口、跨迭代复用，未覆盖的字段会残留上一轮指针——
	// 只有「字段全覆盖」的路径才能安全跳过清零（trees 热路径每节点省两次
	// memset 调用）。
	NoZero bool
}

func (i *StackAllocInst) Defs() []Value  { return []Value{i.Result} }
func (i *StackAllocInst) Uses() []Value  { return nil }
func (i *StackAllocInst) String() string { return fmt.Sprintf("%s = stackalloc %d", i.Result, i.Size) }

// InlineCopyInst 把可内联值结构体按字段复制到已分配的目的槽（ARC 感知：
// string / 函数值字段 retain，嵌套值结构体递归复制）。Result 是目的槽
// （i8*，通常由 StackAllocInst 分配），Src 是源本体（i8*）。
//
// 语义层/翻译层决定值表示；lower 在此展开为预生成的
// InlineCopyFuncs[Type] 调用，保证 Map 值/数组元素的独立所有权。
type InlineCopyInst struct {
	Result, Src Value
	Type        string
}

func (i *InlineCopyInst) Defs() []Value { return []Value{i.Result} }
func (i *InlineCopyInst) Uses() []Value { return []Value{i.Src} }
func (i *InlineCopyInst) String() string {
	return fmt.Sprintf("inline_copy %s <- %s : %s", i.Result, i.Src, i.Type)
}

// TupleSetInst 多返回值 sret 缓冲写入：buffer[Offset] = Val
// Offset 由翻译层按各返回值真实槽宽累加（i128 占 16 字节，
// 内联值结构体占本体大小），不能再用 8*Index。
type TupleSetInst struct {
	Buffer Value
	Index  int
	Offset int64
	Val    Value
	Typ    string
}

func (i *TupleSetInst) Defs() []Value { return nil }
func (i *TupleSetInst) Uses() []Value { return []Value{i.Buffer, i.Val} }
func (i *TupleSetInst) String() string {
	return fmt.Sprintf("tuple.set %s[%d], %s : %s", i.Buffer, i.Index, i.Val, i.Typ)
}

// TupleGetInst 多返回值 sret 缓冲读取：Result = buffer[Offset]
type TupleGetInst struct {
	Result *VirtualRegister
	Buffer Value
	Index  int
	Offset int64
	Typ    string
}

func (i *TupleGetInst) Defs() []Value { return []Value{i.Result} }
func (i *TupleGetInst) Uses() []Value { return []Value{i.Buffer} }
func (i *TupleGetInst) String() string {
	return fmt.Sprintf("%s = tuple.get %s[%d] : %s", i.Result, i.Buffer, i.Index, i.Typ)
}

// BitcastInst 位级重解释（double ↔ i64；任务结果跨 i64 边界用）
type BitcastInst struct {
	Result   *VirtualRegister
	Val      Value
	From, To string
}

func (i *BitcastInst) Defs() []Value { return []Value{i.Result} }
func (i *BitcastInst) Uses() []Value { return []Value{i.Val} }
func (i *BitcastInst) String() string {
	return fmt.Sprintf("%s = bitcast %s to %s", i.Result, i.From, i.To)
}

// TruncInst 整数截断（i64 → i1/i8/i16/i32；任务结果跨 i64 边界用）
type TruncInst struct {
	Result *VirtualRegister
	Val    Value
	To     string
}

func (i *TruncInst) Defs() []Value  { return []Value{i.Result} }
func (i *TruncInst) Uses() []Value  { return []Value{i.Val} }
func (i *TruncInst) String() string { return fmt.Sprintf("%s = trunc %s", i.Result, i.To) }

// SExtInst 有符号整数拓宽（int8 → int16/32/64/128 的隐式转换）
type SExtInst struct {
	Result *VirtualRegister
	Val    Value
	To     string
}

func (i *SExtInst) Defs() []Value  { return []Value{i.Result} }
func (i *SExtInst) Uses() []Value  { return []Value{i.Val} }
func (i *SExtInst) String() string { return fmt.Sprintf("%s = sext %s", i.Result, i.To) }

// ZExtInst 无符号整数拓宽（uint8 → uint16/32/64/128 的隐式转换）
type ZExtInst struct {
	Result *VirtualRegister
	Val    Value
	To     string
}

func (i *ZExtInst) Defs() []Value  { return []Value{i.Result} }
func (i *ZExtInst) Uses() []Value  { return []Value{i.Val} }
func (i *ZExtInst) String() string { return fmt.Sprintf("%s = zext %s", i.Result, i.To) }

// SitToFpInst 整数转浮点（float(x)）。From/To 为空时沿用历史默认 i64 → double
type SitToFpInst struct {
	Result   *VirtualRegister
	Val      Value
	From, To string
}

func (i *SitToFpInst) Defs() []Value { return []Value{i.Result} }
func (i *SitToFpInst) Uses() []Value { return []Value{i.Val} }
func (i *SitToFpInst) String() string {
	return fmt.Sprintf("%s = sitofp %s to %s", i.Result, i.Val, i.To)
}

// FPToSiInst 浮点转整数（int(f)，向零截断）。From/To 为空时沿用历史默认 double → i64
type FPToSiInst struct {
	Result   *VirtualRegister
	Val      Value
	From, To string
}

func (i *FPToSiInst) Defs() []Value { return []Value{i.Result} }
func (i *FPToSiInst) Uses() []Value { return []Value{i.Val} }
func (i *FPToSiInst) String() string {
	return fmt.Sprintf("%s = fptosi %s to %s", i.Result, i.Val, i.To)
}

// FPExtInst 浮点拓宽（float32 → float64）
type FPExtInst struct {
	Result *VirtualRegister
	Val    Value
	To     string
}

func (i *FPExtInst) Defs() []Value  { return []Value{i.Result} }
func (i *FPExtInst) Uses() []Value  { return []Value{i.Val} }
func (i *FPExtInst) String() string { return fmt.Sprintf("%s = fpext %s", i.Result, i.To) }

// FPTruncInst 浮点收窄（float64 → float32）：仅由显式 float32(...) 转换
// 或「f64 表达式初始化 float32 变量」产生（语义层已禁止变量间的隐式收窄）
type FPTruncInst struct {
	Result *VirtualRegister
	Val    Value
	To     string
}

func (i *FPTruncInst) Defs() []Value  { return []Value{i.Result} }
func (i *FPTruncInst) Uses() []Value  { return []Value{i.Val} }
func (i *FPTruncInst) String() string { return fmt.Sprintf("%s = fptrunc %s", i.Result, i.To) }

// IntToPtrInst 整数转指针（用于调用存储的函数指针）
type IntToPtrInst struct {
	Result *VirtualRegister
	IntVal Value
	Typ    string
}

func (i *IntToPtrInst) Defs() []Value { return []Value{i.Result} }
func (i *IntToPtrInst) Uses() []Value { return []Value{i.IntVal} }
func (i *IntToPtrInst) String() string {
	return fmt.Sprintf("%s = inttoptr %s to %s", i.Result, i.IntVal, i.Typ)
}

// ============================================================================
// 高级语义指令（Codegen 前降级）
// ============================================================================

// --- 数组 ---

type ArrNewInst struct {
	Result   *VirtualRegister
	ElemType string
	Size     Value
	// RegionID >0：作用域 arena 分配；0：静态/堆（MAL §8：region 归属隐含在句柄里）
	RegionID int
}

func (i *ArrNewInst) Defs() []Value { return []Value{i.Result} }
func (i *ArrNewInst) Uses() []Value {
	if i.Size != nil {
		return []Value{i.Size}
	}
	return nil
}
func (i *ArrNewInst) String() string { return fmt.Sprintf("%s = arr.new %s", i.Result, i.ElemType) }

type ArrGetInst struct {
	Result     *VirtualRegister
	Arr, Index Value
	ElemType   string
	// BoundsProven：编译器已静态证明「0 <= Index < len(Arr)」（BCE）。
	// 为真时 codegen 跳过内联边界检查（省 null 检查 + 读长度 + 比较 + 2 分支）。
	// 由 nir/opt 的边界检查消除 pass 置位；证不出来就保持 false（照旧检查）。
	BoundsProven bool
	// RawArr：同 ArrSetInst——Arr 是裸数组布局对象（i8*）而非句柄。
	RawArr bool
	// HoistArrLoad：MAL §3.7.4「区间静止」已证明——该数组的句柄在本循环
	// 内不变（无 push/remove/reserve/重绑定/释放、无 safe point）。
	// codegen 据此在 preheader 缓存一次数据段指针，循环体内零解析。
	// 由 nir/opt 的 direct_load pass 置位；证不出来就保持 false。
	HoistArrLoad bool
	// NullProven：编译器已静态证明「该数组**不是 nil」**（句柄非 0）。
	// 为真时 codegen 跳过内联的判空分支（nil 数组语义为「空数组」，
	// 非 nil 时该分支恒走 true 侧）。
	//
	// 证明来源：运行时契约「分配失败即 panic，绝不返回空句柄」→
	// `arr.new` / `arr.push` 的结果恒非零；变量只要**所有**定义都来自
	// 这两者（或来自同类变量），它在其整个生命周期内就非 nil。
	// 由 nir/opt 的 nonnil pass 置位；证不出来保持 false（照旧判空）。
	NullProven bool
}

func (i *ArrGetInst) Defs() []Value { return []Value{i.Result} }
func (i *ArrGetInst) Uses() []Value { return []Value{i.Arr, i.Index} }
func (i *ArrGetInst) String() string {
	return fmt.Sprintf("%s = arr.get %s, %s", i.Result, i.Arr, i.Index)
}

type ArrSetInst struct {
	Arr, Index, Val Value
	// ElemType：元素类型（决定元素槽宽 SlotBytes；空 = 一字槽）。
	// 128 位元素占两字，降级时必须传真实的 elemSize 给运行时（D378）。
	ElemType string
	// BoundsProven：同 ArrGetInst，编译器已证明下标在界内（BCE）。
	BoundsProven bool
	// RawArr：Arr 是「裸数组布局对象」（i8*，如闭包对象本体）而非句柄。
	// MAL 句柄编码后，普通数组是句柄 i64；闭包对象 [dropfn][rc][len][cap]
	// 与数组同构但仍是 i8*（堆分配）。lowerer 据此选旧版/句柄版运行时函数。
	RawArr bool
	// HoistArrLoad：同 ArrGetInst——该数组句柄在本循环内不变（MAL §3.7.4）。
	HoistArrLoad bool
	// NullProven：同 ArrGetInst——已静态证明该数组非 nil，可跳过判空。
	NullProven bool
}

func (i *ArrSetInst) Defs() []Value  { return nil }
func (i *ArrSetInst) Uses() []Value  { return []Value{i.Arr, i.Index, i.Val} }
func (i *ArrSetInst) String() string { return fmt.Sprintf("arr.set %s, %s, %s", i.Arr, i.Index, i.Val) }

type ArrLenInst struct {
	Result *VirtualRegister
	Arr    Value
	// HandleProven MAL §3.3 句柄有效性已证明（见 nir/opt/handleproof.go）。
	HandleProven bool
	// NullProven：同 ArrGetInst——已静态证明该数组非 nil，`.len()` 可免判空。
	NullProven bool
}

func (i *ArrLenInst) Defs() []Value  { return []Value{i.Result} }
func (i *ArrLenInst) Uses() []Value  { return []Value{i.Arr} }
func (i *ArrLenInst) String() string { return fmt.Sprintf("%s = arr.len %s", i.Result, i.Arr) }

// ArrDerefInst 把数组句柄解析成数据段指针（MAL §3.7.3 direct_load）。
//
// 这是 direct_load pass 的产物：当「区间静止」证明成立时，pass 在循环的
// preheader 插入一条本指令，循环体内的 ArrGet/ArrSet 用它的结果代替
// 「每次访问重新解析句柄」。结果是纯 SSA 值、不写任何槽，因此不逃逸
// （MAL §3.7.4 义务③），LLVM 也自然把它当作循环不变量。
//
// 语义等价于 `nsoar_handle_to_ptr(句柄)`。单独成指令而不是复用 CallInst：
//   - 它在 NIR 层是**可分析**的（能追踪「这个指针来自哪个数组」）；
//   - codegen 可对它做特化（release 后端 = 一次地址计算；debug 后端 = 查表）；
//   - 它没有运行时 ABI 形态的副作用假设（readonly/无 park），pass 之间不会
//     因为「CallInst 可能挂起」被误判。
type ArrDerefInst struct {
	Result *VirtualRegister
	Arr    Value
}

func (i *ArrDerefInst) Defs() []Value { return []Value{i.Result} }
func (i *ArrDerefInst) Uses() []Value { return []Value{i.Arr} }
func (i *ArrDerefInst) String() string {
	return fmt.Sprintf("%s = arr.deref %s", i.Result, i.Arr)
}

type ArrPushInst struct {
	Result   *VirtualRegister
	Arr, Val Value
	// ElemType：元素类型（决定元素槽宽；128 位元素占两字，D378）。
	ElemType string
	// RegionID >0：目标数组在作用域 arena 中
	RegionID int
	// HandleProven MAL §3.3 / §5.1「句柄有效性」已由编译器静态证明。
	// this 指令内部要先 deref 数组句柄，置位后 codegen 走 release 后端
	// （无逐层判空）。由 nir/opt/handleproof.go 置位；证不出来保持 false。
	HandleProven bool
	// MoveInline 内联值结构体元素的实参所有权随 push 转移（实参是新建
	// 字面量或翻译器刚克隆的独立本体）。codegen 可直接搬字节，无需
	// 先做字段级 retain 复制。
	MoveInline bool
	// Cell 非空：数组句柄槽的地址（局部变量/结构体字段/数组元素/全局）。
	// 零值数组（句柄 0）首次 push 会在运行时分配新数组；codegen 只在慢
	// 路径把新句柄写回该槽，因此不再需要独立的 WriteInst 回写。
	Cell Value
}

func (i *ArrPushInst) Defs() []Value { return []Value{i.Result} }
func (i *ArrPushInst) Uses() []Value {
	if i.Cell != nil {
		return []Value{i.Arr, i.Val, i.Cell}
	}
	return []Value{i.Arr, i.Val}
}
func (i *ArrPushInst) String() string {
	return fmt.Sprintf("%s = arr.push %s, %s", i.Result, i.Arr, i.Val)
}

// ArrAppendInst 批量追加循环的循环体写入（设计见
// docs/开发流程/内存管理/设计-批量追加.md）。
//
// Base 是 nsoar_array_append_prepare_h 在循环前返回的**元素区起始指针**
// （不透明 i8*），Index 是相对 Base 的元素下标。与 ArrSetInst 的区别：
//   - 不做判空、边界检查、句柄解析——安全性由 pass 的准入证明保证；
//   - 不更新长度——长度由循环出口的 nsoar_array_append_commit_h 一次发布。
//
// 单独成指令而不是复用 ArrSetInst：两者语义不同（长度是否已发布、
// 下标是否相对基线），复用会让同一指令有两种隐式模式。
type ArrAppendInst struct {
	Base, Index, Val Value
	// ElemType：元素类型（决定元素槽宽，与 push 的槽语义一致）。
	ElemType string
	// MoveInline 见 ArrPushInst.MoveInline。
	MoveInline bool
}

func (i *ArrAppendInst) Defs() []Value { return nil }
func (i *ArrAppendInst) Uses() []Value { return []Value{i.Base, i.Index, i.Val} }
func (i *ArrAppendInst) String() string {
	return fmt.Sprintf("arr.append %s, %s, %s", i.Base, i.Index, i.Val)
}

// ArrReserveInst 预分配数组容量（D374）：保证 cap >= N，不改 len。
// 与 push 一样可能 realloc，调用方必须把结果写回接收者。
type ArrReserveInst struct {
	Result *VirtualRegister
	Arr    Value
	N      Value
	// ElemType：元素类型（决定元素槽宽，D378）。空 = 一字槽。
	ElemType string
	// RegionID >0：目标数组在作用域 arena 中（不能 realloc）。
	RegionID int
}

func (i *ArrReserveInst) Defs() []Value { return []Value{i.Result} }
func (i *ArrReserveInst) Uses() []Value { return []Value{i.Arr, i.N} }
func (i *ArrReserveInst) String() string {
	return fmt.Sprintf("%s = arr.reserve %s, %s", i.Result, i.Arr, i.N)
}

type ArrPopInst struct {
	Result *VirtualRegister
	Arr    Value
	// ElemType：元素类型（决定按何种宽度 load 弹出值；空则按 i8* 处理）
	ElemType string
	// HandleProven MAL §3.3 句柄有效性已证明（见 nir/opt/handleproof.go）。
	HandleProven bool
}

func (i *ArrPopInst) Defs() []Value  { return []Value{i.Result} }
func (i *ArrPopInst) Uses() []Value  { return []Value{i.Arr} }
func (i *ArrPopInst) String() string { return fmt.Sprintf("%s = arr.pop %s", i.Result, i.Arr) }

type ArrRemoveInst struct {
	Result     *VirtualRegister
	Arr, Index Value
	// ElemType：元素类型（决定元素槽宽，D378）。空 = 一字槽。
	ElemType string
}

func (i *ArrRemoveInst) Defs() []Value { return []Value{i.Result} }
func (i *ArrRemoveInst) Uses() []Value { return []Value{i.Arr, i.Index} }
func (i *ArrRemoveInst) String() string {
	return fmt.Sprintf("%s = arr.remove %s, %s", i.Result, i.Arr, i.Index)
}

// --- Map ---

type MapNewInst struct {
	Result           *VirtualRegister
	KeyType, ValType string
}

func (i *MapNewInst) Defs() []Value { return []Value{i.Result} }
func (i *MapNewInst) Uses() []Value { return nil }
func (i *MapNewInst) String() string {
	return fmt.Sprintf("%s = map.new %s, %s", i.Result, i.KeyType, i.ValType)
}

type MapGetInst struct {
	Result   *VirtualRegister
	Map, Key Value
	// KeyType Map 的键类型（NIR 类型串）。
	//
	// 用于选单态化入口：字符串键走 `_s`（DJB2），其余走 `_i`（值混合）。
	// 这是把「按键类型分派」从运行时移到编译期的关键——每个 get 省掉
	// 一次 keyKind 内存加载 + 一次分支。
	KeyType string
	// ValType Map 的值类型（NIR 类型串）。
	//
	// 运行时把值统一按 i8*（机器字）存取，但**使用者需要的是值本身**：
	// `map[int]int` 的 get 结果要当 i64 用，`map[string]string` 才是 i8*。
	// 这个转换必须在**编译期**按静态类型决定，不能留到运行时判断——
	// 每个 get 都多一次类型分支是不可接受的热路径开销。
	ValType string
}

func (i *MapGetInst) Defs() []Value { return []Value{i.Result} }
func (i *MapGetInst) Uses() []Value { return []Value{i.Map, i.Key} }
func (i *MapGetInst) String() string {
	return fmt.Sprintf("%s = map.get %s, %s", i.Result, i.Map, i.Key)
}

type MapSetInst struct {
	Map, Key, Val Value
	// KeyType 键类型（NIR 串），用于选单态化入口
	KeyType string
	// ValType 值类型（NIR 串），用于把值按正确位宽传给运行时
	ValType string
}

func (i *MapSetInst) Defs() []Value  { return nil }
func (i *MapSetInst) Uses() []Value  { return []Value{i.Map, i.Key, i.Val} }
func (i *MapSetInst) String() string { return fmt.Sprintf("map.set %s, %s, %s", i.Map, i.Key, i.Val) }

type MapDelInst struct {
	Map, Key Value
	// KeyType 键类型（NIR 串），用于选单态化入口
	KeyType string
	// ValType 值类型（NIR 串）：决定节点 next 偏移（8+valSize，D378）。
	ValType string
	// DropType 结构化描述（§8 D3）：决定删除前如何释放旧值。
	DropType *core.DropType
	// DropFn 编译期生成的槽级析构函数名（S2-E3）：非空时删除前调用它释放
	// 旧值；空串 = 惰性/无需释放。降级期由 desc 规划填入，codegen 直接发
	// `ptrtoint @DropFn`——运行时不再解释 desc。
	DropFn string
}

func (i *MapDelInst) Defs() []Value  { return nil }
func (i *MapDelInst) Uses() []Value  { return []Value{i.Map, i.Key} }
func (i *MapDelInst) String() string { return fmt.Sprintf("map.del %s, %s", i.Map, i.Key) }

type MapHasInst struct {
	Result   *VirtualRegister
	Map, Key Value
	// KeyType 键类型（NIR 串），用于选单态化入口
	KeyType string
	// ValType 值类型（NIR 串）：决定节点 next 偏移（8+valSize，D378）。
	ValType string
}

func (i *MapHasInst) Defs() []Value { return []Value{i.Result} }
func (i *MapHasInst) Uses() []Value { return []Value{i.Map, i.Key} }
func (i *MapHasInst) String() string {
	return fmt.Sprintf("%s = map.has %s, %s", i.Result, i.Map, i.Key)
}

type MapLenInst struct {
	Result *VirtualRegister
	Map    Value
}

func (i *MapLenInst) Defs() []Value  { return []Value{i.Result} }
func (i *MapLenInst) Uses() []Value  { return []Value{i.Map} }
func (i *MapLenInst) String() string { return fmt.Sprintf("%s = map.len %s", i.Result, i.Map) }

type MapKeysInst struct {
	Result *VirtualRegister
	Map    Value
	// ValType Map 值类型（NIR 串）：决定节点 next 偏移（8+valSize，D378）。
	ValType string
	// KeyType Map 键类型（NIR 串）：非 string 键的快照不 retain 键（键是值），
	// 走 nsoar_map_keys_int；string 键走 nsoar_map_keys（retain 键字符串）。
	KeyType string
}

func (i *MapKeysInst) Defs() []Value  { return []Value{i.Result} }
func (i *MapKeysInst) Uses() []Value  { return []Value{i.Map} }
func (i *MapKeysInst) String() string { return fmt.Sprintf("%s = map.keys %s", i.Result, i.Map) }

type MapValuesInst struct {
	Result *VirtualRegister
	Map    Value
	// ValType Map 值类型（NIR 串）：决定节点 next 偏移与快照元素槽宽（D378）。
	ValType string
}

func (i *MapValuesInst) Defs() []Value  { return []Value{i.Result} }
func (i *MapValuesInst) Uses() []Value  { return []Value{i.Map} }
func (i *MapValuesInst) String() string { return fmt.Sprintf("%s = map.values %s", i.Result, i.Map) }

// --- 结构体 ---

type StructNewInst struct {
	Result *VirtualRegister
	Name   string
	Fields []Value
	// FieldTypes：与 Fields 一一对应的 NIR 类型名。
	// 结构体本体大小 = Σ SlotBytes(FieldTypes[i])（D378）。
	// 缺了它，含 128 位字段的结构体只按「字段数 × 8」分配 → 越界写。
	// 为空时回退「字段数 × 8」（旧行为，用于无类型信息的构造路径）。
	FieldTypes []string
	// RegionID >0：作用域 arena 分配（区域继承）
	RegionID int
	// AllFieldsSet 字面量**显式提供了全部声明字段**（字段数 == 声明字段数）。
	// 此时后续的 struct.set 会写满整块，分配阶段不必先清零——
	// `nsoar_struct_arena` 的 memZero 可以省掉。
	//
	// 语义要求「未提供的字段取零值」（07_struct.md §2），所以只要有一个
	// 字段缺省就必须清零。只有全提供才安全跳过。
	AllFieldsSet bool
}

func (i *StructNewInst) Defs() []Value  { return []Value{i.Result} }
func (i *StructNewInst) Uses() []Value  { return i.Fields }
func (i *StructNewInst) String() string { return fmt.Sprintf("%s = struct.new %s", i.Result, i.Name) }

type StructGetInst struct {
	Result    *VirtualRegister
	Obj       Value
	Field     string
	FieldType string
	// ObjType 对象的结构体类型（用于区分用户 struct 与 Option/tuple/tagged
	// 等专用布局；空 = 用户结构体）。P2b-2 值内联判定。
	ObjType    string
	FieldIndex int
	// FieldOffset：字段的字节偏移（编译期按「前面各字段槽宽之和」算好，D378）。
	// **<= 0 表示未设置/未知**，此时回退 FieldIndex*8。这不产生歧义：
	// 第 0 个字段偏移恒为 0，与 0*8 一致；index>0 且无宽槽前序字段时
	// 真实偏移恰好等于 index*8，用不用都一样；只有 index>0 且前序含
	// 128 位字段时真实偏移才与 index*8 不同（此时必然 > 0，会被采用）。
	FieldOffset int64
}

func (i *StructGetInst) Defs() []Value { return []Value{i.Result} }
func (i *StructGetInst) Uses() []Value { return []Value{i.Obj} }
func (i *StructGetInst) String() string {
	return fmt.Sprintf("%s = struct.get %s, %s", i.Result, i.Obj, i.Field)
}

type StructSetInst struct {
	Obj       Value
	Field     string
	Val       Value
	FieldType string
	// ObjType 同 StructGetInst：专用布局（Option/tuple/tagged/闭包）不内联。
	ObjType string
	// FieldDrop 字段类型的结构化描述（P2b-2）：内联值结构体字段写入时
	// lower 据此生成 ARC 感知的字段级复制；nil = 普通指针/标量存储。
	FieldDrop  *core.DropType
	FieldIndex int
	// FieldOffset：同 StructGetInst，字段字节偏移（D378），-1 = 未提供。
	FieldOffset int64
}

func (i *StructSetInst) Defs() []Value { return nil }
func (i *StructSetInst) Uses() []Value { return []Value{i.Obj, i.Val} }
func (i *StructSetInst) String() string {
	return fmt.Sprintf("struct.set %s, %s : %s, %s", i.Obj, i.Field, i.FieldType, i.Val)
}

// --- 字符串 ---

type StrNewInst struct {
	Result *VirtualRegister
	Lit    string
}

func (i *StrNewInst) Defs() []Value  { return []Value{i.Result} }
func (i *StrNewInst) Uses() []Value  { return nil }
func (i *StrNewInst) String() string { return fmt.Sprintf("%s = str.new \"%s\"", i.Result, i.Lit) }

type StrConcatInst struct {
	Result   *VirtualRegister
	LHS, RHS Value
}

func (i *StrConcatInst) Defs() []Value { return []Value{i.Result} }
func (i *StrConcatInst) Uses() []Value { return []Value{i.LHS, i.RHS} }
func (i *StrConcatInst) String() string {
	return fmt.Sprintf("%s = str.concat %s, %s", i.Result, i.LHS, i.RHS)
}

type StrLenInst struct {
	Result *VirtualRegister
	Str    Value
}

func (i *StrLenInst) Defs() []Value  { return []Value{i.Result} }
func (i *StrLenInst) Uses() []Value  { return []Value{i.Str} }
func (i *StrLenInst) String() string { return fmt.Sprintf("%s = str.len %s", i.Result, i.Str) }

// --- 所有权 ---

type DropInst struct {
	Val     Value
	VarName string
	Kind    string /* 释放方式（core.Drop* 常量） */
	// DropType 结构化描述（§8 D3）：lower 直接消费结构树。
	DropType *core.DropType
	// ArenaElem 数组元素本体也在 arena 里：元素本体不 free，只释放元素的堆字段。
	ArenaElem bool
	// DropperFn 非空时改用用户自定义析构函数（约定 impl 的 fn drop）
	DropperFn string
	// PooledFree：内建 Option<T> 本体，释放走 nsoar_option_free（池化回收）
	PooledFree bool
	// HeapBody 本体是**独立堆分配**（OwnOnHeap），用户析构之后必须 free；
	// 帧/arena 本体（OwnOnStack）不能 free。仅 DropperFn 路径使用。
	HeapBody bool
}

func (i *DropInst) Defs() []Value { return nil }
func (i *DropInst) Uses() []Value { return []Value{i.Val} }
func (i *DropInst) String() string {
	return fmt.Sprintf("drop %%%s : %s", i.VarName, i.Kind)
}

// --- 作用域 ---

// CompactInst 编译器插入的 region 压实**提示**（MAL §3.6/§9.10）。
// 纯提示：运行时可以忽略；真实物理压实需要 compaction-safe 的 mark 表示
// （S6-5b）。安全点之外运行时会拒绝执行。
type CompactInst struct {
	RegionID int
}

func (i *CompactInst) Defs() []Value  { return nil }
func (i *CompactInst) Uses() []Value  { return nil }
func (i *CompactInst) String() string { return fmt.Sprintf("compact region=%d", i.RegionID) }

type ScopeBeginInst struct {
	Label string
	// RegionID 该作用域对应的 region 编译期编号（MAL §3）。
	// 0 = 无 arena 分量（不发射 mark）；>0 = 该作用域的 region 编号。
	// MAL §8：不再有独立的 Arena bool，region 归属即分配策略。
	RegionID int
	// MarkSlot 保存 region.mark 结果的**具名局部变量**（S3 阶段 2）。
	// 具名变量在状态机里映射到帧槽，跨挂起点仍然有效；普通 alloca 会在
	// 每次 resume 的新栈帧里丢失。空串 = 不保存（仅调用 mark）。
	MarkSlot string
}

func (i *ScopeBeginInst) Defs() []Value { return nil }
func (i *ScopeBeginInst) Uses() []Value { return nil }
func (i *ScopeBeginInst) String() string {
	if i.RegionID <= 0 {
		return fmt.Sprintf("scope_begin %%%s (no-arena)", i.Label)
	}
	return fmt.Sprintf("scope_begin %%%s region=%d", i.Label, i.RegionID)
}

type ScopeEndInst struct {
	Label string   // 作用域标签（fn_exit / loop_exit / if_exit）
	Vars  []string // 该词法作用域内声明的变量（injector 据此展开 drop）
	Pops  int      // 此退出点需发射的 region.release 数量（编译期延迟回填：
	// 提前退出点无法预知路径上会经过几个已 mark 的作用域，
	// enclosing 作用域 mark 决策定型后回填，运行时零簿记）
	// MarkSlots 对应每个 release 的 marker 变量名（S3 阶段 2，按内→外顺序）。
	// 与 Pops 一对一：退出点使用**最外层**（最后一个）标记回退到目标水位。
	MarkSlots []string
	// NoRelease 尾部移交的退出点（S4）：只执行 drops，**不**发射
	// region.release。整段尾区由随后的 `region.transfer(fn_marker)` 移交给
	// 调用方（返回值的所有权转移）；marks 由 transfer 统一裁剪。
	NoRelease bool
}

func (i *ScopeEndInst) Defs() []Value { return nil }
func (i *ScopeEndInst) Uses() []Value { return nil }
func (i *ScopeEndInst) String() string {
	return fmt.Sprintf("scope_end %%%s pops=%d vars=%v", i.Label, i.Pops, i.Vars)
}

// --- 绑定声明 ---

type ValDeclInst struct {
	Name, Typ string
	Init      Value
	IsMut     bool
	// Line 声明所在的源码行（D315 变量调试信息用；0 = 未知）。
	Line int
	// RegionBody 值本体在本函数/调用方帧的 region 中（OwnInRegion /
	// OwnInCalleeRegion）。纯编译期元数据，供 region 收割分析使用。
	RegionBody bool
	// RegionBodySticky 该 region 值不可提前收割（本函数字面量 / 已 move /
	// 被闭包捕获）：其内存可能在收割点之后仍被引用。
	RegionBodySticky bool
	// InlineSlot 变量槽**直接存放纯值结构体本体字节**（P2b-2c，MAL §6.1）。
	// 仅对 OwnOnStack（不逃逸）的值结构体成立；读取变量得到本体地址，
	// 初始化/赋值按 InlineSize 字节整块写入。
	InlineSlot bool
	// InlineSize 内联本体字节数（InlineSlot 为真时有效）。
	InlineSize int64
	// DeclOrder 词法声明序号（同函数内单调递增；0 = 编译器内部合成槽）。
	// §5.3 析构段按此逆序执行/验证（不依赖基本块物理顺序）。
	DeclOrder int
	// Linear 内部线性核心：该变量类型是资源/区域所有者（唯一所有者、
	// 恰好一次消费）。纯编译期证明元数据，不进入运行时。
	Linear bool
	// BorrowSlot 该变量是借用视图（不拥有对象，不参与消费计数）。
	BorrowSlot bool
	// ConsumedByMove 所有权已 move 给接收方（不再需要 drop）。
	ConsumedByMove bool
	// NeedsDrop 语义层判定该变量有析构段（编译器插入 drop）。
	NeedsDrop bool
	// NoRelease 类型无可释放字段（region 回滚/栈帧回收即消费）。
	NoRelease bool
}

func (i *ValDeclInst) Defs() []Value { return nil }
func (i *ValDeclInst) Uses() []Value {
	if i.Init != nil {
		return []Value{i.Init}
	}
	return nil
}
func (i *ValDeclInst) String() string {
	mut := ""
	if i.IsMut {
		mut = "mut "
	}
	if i.Init != nil {
		return fmt.Sprintf("%%%s = val_decl %s%s, %s", i.Name, mut, i.Typ, i.Init)
	}
	return fmt.Sprintf("%%%s = val_decl %s%s", i.Name, mut, i.Typ)
}

type ValRefInst struct {
	Result    *VirtualRegister
	Name, Typ string
}

func (i *ValRefInst) Defs() []Value  { return []Value{i.Result} }
func (i *ValRefInst) Uses() []Value  { return nil }
func (i *ValRefInst) String() string { return fmt.Sprintf("%s = val_ref %%%s", i.Result, i.Name) }

type WriteInst struct {
	Name string
	Val  Value
}

func (i *WriteInst) Defs() []Value  { return nil }
func (i *WriteInst) Uses() []Value  { return []Value{i.Val} }
func (i *WriteInst) String() string { return fmt.Sprintf("write %%%s, %s", i.Name, i.Val) }

// --- 全局变量访问 ---

// GlobalLoadInst 读取模块级全局变量。
type GlobalLoadInst struct {
	Result *VirtualRegister
	Name   string
	Typ    string
	// OldValue 为真：该 load 只用于在写入前释放旧值（storeGlobalValue），
	// 不是程序语义上的“读取”。全局初始化依赖分析（D414）必须忽略它，
	// 否则只写不读的辅助函数会被误加依赖边。
	OldValue bool
}

func (i *GlobalLoadInst) Defs() []Value { return []Value{i.Result} }
func (i *GlobalLoadInst) Uses() []Value { return nil }
func (i *GlobalLoadInst) String() string {
	return fmt.Sprintf("%s = global_load @%s : %s", i.Result, i.Name, i.Typ)
}

// GlobalStoreInst 写入模块级全局变量。
type GlobalStoreInst struct {
	Name string
	Typ  string
	Val  Value
}

func (i *GlobalStoreInst) Defs() []Value { return nil }
func (i *GlobalStoreInst) Uses() []Value { return []Value{i.Val} }
func (i *GlobalStoreInst) String() string {
	return fmt.Sprintf("global_store @%s = %s : %s", i.Name, i.Val, i.Typ)
}

// AssumeInst 编译期契约 `assume(cond)`（08_array.md §3.1 / MAL §3.9）。
//
// 条件由程序员保证为真，编译器只把它当作**静态证明事实**使用，
// 不生成任何运行期检查。条件为假时程序行为未定义（程序错误）。
type AssumeInst struct {
	Cond Value
}

func (i *AssumeInst) Defs() []Value  { return nil }
func (i *AssumeInst) Uses() []Value  { return []Value{i.Cond} }
func (i *AssumeInst) String() string { return "assume " + i.Cond.String() }
