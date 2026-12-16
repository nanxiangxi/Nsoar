package nir

import (
	"Nsoar/core"
	"strings"
)

// ============================================================================
// NIR Module — 编译单元容器
// ============================================================================

// Module NIR 模块
type Module struct {
	Name             string
	File             string // 主源文件路径（调试信息）
	Functions        []*Function
	Globals          []*GlobalVar
	Strings          []*StringConst
	PrecompiledFiles []string            // 预编译的 .ll 文件路径
	DebugInfo        bool                // 是否生成调试信息（行号映射）
	Lines            map[Instruction]int // 指令 → 源码行号（语句级）

	// OwnerStructs MAL §6.1 单一判据的 NIR 视图：类型名 → 是否区域所有者。
	// 语义层 `core.IsRegionOwner` 求值一次后随模块传递，lower/codegen 只查表。
	OwnerStructs map[string]bool
	// StructHandles 区域所有者结构体在运行时用 64 位句柄表示（MAL §6.1/§6.3.1）。
	// 纯值结构体仍走指针表示（P2b 分阶段：先收敛所有者，再内联值类型）。
	StructHandles bool
	// ValueInline P2b-2：纯值结构体在**结构体字段**位置内联（MAL §6.1）。
	// （当前层：仅全标量字段的值结构体；数组元素/参数/返回仍按指针 blob。）
	ValueInline bool
	// ValueSizes 可内联值结构体的字节大小（字段按索引顺序、递归求和）。
	ValueSizes map[string]int64
	// StructLayouts 值结构体的字段类型按声明顺序排列（lower 生成内联 copy 用）。
	StructLayouts map[string][]string
	// InlineCopyFuncs 值结构体类型 → 生成的字段级复制函数名（P2b-2）。
	InlineCopyFuncs map[string]string
	// InlineReleaseFuncs 值结构体类型 → 生成的字段级释放函数名（P2b-2c）。
	// 内联变量槽重新赋值前需先释放旧字段（ARC 平衡）；纯标量类型为空。
	InlineReleaseFuncs map[string]string
	// ClosureMarkerNames 闭包 AST 节点 ID → 生成的 NIR 闭包函数名。
	// 语义层把闭包局部变量的 marker.ClosureNodeID 设为该节点；注入器在
	// 展开 drop 前按本表改写 marker.FuncName（闭包局部变量必须落在闭包函数里）。
	ClosureMarkerNames map[core.NodeID]string
	// MarkerFuncNames NIR 函数名 → 语义层 marker 使用的函数名。
	//
	// 泛型单态化/函数值特化会把同一个 AST 体翻译成多个 NIR 函数
	// （`Map_i64_i64`、`Map_i64_i64_dyn`），而语义 marker 只按源码名
	// （`Map`）记录一次。注入器与所有权复核必须按键映射把 marker 归到
	// 每个特化体上，否则特化体内的拥有型局部永远不展开 drop（泄漏）。
	MarkerFuncNames map[string]string

	// HandlesProven MAL §3.3 / §5.1 的模块级证书：为真表示本模块内**每一条**
	// deref 的句柄有效性都已被编译器静态证明，因此可以按 §3.7.1 选择
	// release 后端（`REGION_DIRECT = true`，deref 不做逐层判空）。
	//
	// 由 nir/opt/handleproof.go 置位。只要有一条证不出来就保持 false——
	// 保守方向：宁可多几条运行时检查，也不能让未证明的句柄走无检查路径。
	HandlesProven bool

	// DropperFuncs 用户析构函数 ID（FNV-1a，16 位十六进制）→ 函数名。
	// 语义层提供、NIR 降级消费：把 desc 里的 `D<id><cloneId><inner>` 直接
	// 变成函数调用，不再走运行时的登记表查找（MAL §9.7 析构段）。
	DropperFuncs map[string]string

	// ClonerFuncs 用户克隆函数 ID（FNV-1a，16 位十六进制）→ 函数名。
	// 与 DropperFuncs 对称：desc 的 `D<dropID><cloneID><inner>` 让克隆
	// 编译期直接调用用户 clone（S2-E2），不再查运行时登记表。
	ClonerFuncs map[string]string

	// fnIndex 函数名 → 下标。GetFunction 在类型推断里是热路径
	// （`inferCallReturnType` 递归推断时每个调用点查一次），线性扫描会
	// 让「同一函数内 N 个自我调用点」变成 O(N·F) 再乘上递归推断次数，
	// 实测 26 个调用点要 45 秒。缓存按 AddFunction / RemoveFunction
	// 增量维护；直接从 Functions 字段改写的旧代码会因 len 不符而自动失效。
	fnIndex    map[string]int
	fnIndexLen int
}

// SetLine 记录指令的源码行号（已记录则保留更早的：内层语句优先）
func (m *Module) SetLine(inst Instruction, line int) {
	if m.Lines == nil {
		m.Lines = make(map[Instruction]int)
	}
	if line <= 0 {
		return
	}
	if _, exists := m.Lines[inst]; !exists {
		m.Lines[inst] = line
	}
}

// GetLine 获取指令的源码行号（0 表示未知）
func (m *Module) GetLine(inst Instruction) int {
	if m.Lines == nil {
		return 0
	}
	return m.Lines[inst]
}

// ForceLine 强制覆盖指令行号（用于降级传播等场景）
func (m *Module) ForceLine(inst Instruction, line int) {
	if m.Lines == nil {
		m.Lines = make(map[Instruction]int)
	}
	if line > 0 {
		m.Lines[inst] = line
	}
}

// Function NIR 函数
type Function struct {
	Name        string
	Params      []Param
	ReturnType  string
	ErrorType   string // 错误类型（!XXX 语法）
	Blocks      []*BasicBlock
	IsExport    bool
	IsIntrinsic bool // intrinsic 函数：由编译器实现，调用 libc 运行时
	// AlwaysInline 发 LLVM alwaysinline + inlinehint 属性：强制在调用点
	// 展开。用于运行时热路径（arenaAllocIn / handleToPtr / arrayPushH 等）——
	// 它们体积超过 ThinLTO 的默认 import 阈值，跨模块不内联，导致每次
	// 调用都付真实 call 开销（trees 7000 万节点实测慢 1.6x）。
	AlwaysInline bool
	// LinkName 非空：链接符号名固定为该字符串（linkname 函数）。
	LinkName string
	// Weak 为真时该函数发 LLVM `weak` 链接属性：多个编译单元里同名的
	// 等价定义可以共存，链接器任选其一（D242）。
	// 用于编译器自动合成的内置方法转发器（如 i64_toString）：它们每个
	// 编译单元各生成一份、实现完全相同，标 weak 后标准库各包与主程序
	// 可以同时链接而不冲突。
	Weak bool
	Line int    // 源码起始行号（调试信息）
	File string // 源文件路径（调试信息）

	// --- ESC 无栈状态机 lowering ---
	// TaskEntry 标记由 spawn 合成出来的任务入口闭包（运行时从这里启动任务）
	TaskEntry bool
	// IsStateMachine: 该函数被改写成 `i32 fn__resume(i8* frame, i32 status)`
	// 状态机（另生成同名普通 ABI 包装供非任务上下文调用）
	IsStateMachine bool
	// FrameSize: 状态机帧字节数（含 pc/result 头 + 参数 + 跨挂起点槽）
	FrameSize int64
	// MultiRetTypes 非空：多返回值函数（sret ABI）。第一个参数固定为
	// __retptr i8*，ReturnType 为 void；调用方负责提供 8*N 字节缓冲。
	MultiRetTypes []string
	// FrameSpill: 需要经帧槽传递的虚拟寄存器（跨基本块存活 / 被恢复块重复定义）。
	// 未列入的 VR 在状态机内保持 SSA 形式（仅限单块内使用），免去内存往返。
	FrameSpill map[int]bool
	// RegionPlan S6-1：该函数的编译期 region 表（作用域 [Born,Dies]）。
	// 纯元数据，运行时零状态（MAL §9.6）。
	RegionPlan []RegionInfo
	// Inherited 区域继承函数（返回值的 arena 尾段移交给调用方）。
	// §8：region 收割分析用它判断「被调方是否可能把值留在调用方帧」。
	Inherited bool
	// VarRegion S6-1：变量名 → 对象 origin region。
	// >0 = 本函数该作用域；0 = 静态 region；-1 = 未知（形参/无法追溯）。
	VarRegion map[string]int
	// VarScope S6-3：变量**声明所在作用域**的 RegionID（0 = 未知）。
	// 与 VarRegion 的区别：借用视图的 origin 是宿主（可能是外层/静态），
	// 而视图变量的使用区间在本声明作用域内——区间包含证明比较的是
	// VarRegion(宿主) 与 VarScope(视图变量)。
	VarScope map[string]int
}

// Param 函数参数
type Param struct {
	Name string
	Type string
	// IsMut 可变借用参数（D309）：**按引用传递**——LLVM 里类型变成 `T**`
	// （指向调用方槽的指针），函数入口把它 alloca 到本地槽并 store 进去，
	// 于是函数体内所有访问（ValRefInst/WriteInst）自然走 load/store，
	// 调用方的修改也就可见了。
	IsMut bool
	// IsReadOnly 只读借用参数（19_unsafe.md §6 / MAL §3.7.4「区间静止」）：
	// 函数体内不写入、不转移所有权。这是 `direct_load` 的静态前提——
	// 数组/Map 参数满足该条件时，codegen 可在函数入口解析一次句柄得到
	// 数据段指针并缓存到局部槽，函数体内所有 a[i] 直接用缓存指针，
	// 不必每次重新 deref（消掉热循环/递归里最大的固定开销）。
	IsReadOnly bool
	// DirectArr 只读数组形参按 **direct_load ABI** 传递（MAL §3.7.4）：
	// 调用点解析句柄一次，函数收到的是 `(数据段指针 i8*, 长度 i64)` 两个
	// 物理参数，而不是一个句柄 i64。
	//
	// 为什么必须这样：句柄 ABI 下**每个递归帧**都要重新
	// `nsoar_handle_to_ptr` + 读 len（MAL 的句柄是逻辑坐标，无法跨帧缓存）。
	// Go 的切片正是 `(ptr,len,cap)` 三元组，所以它的递归遍历没有这笔开销。
	// 实测 trees 的 walk()：句柄 ABI 1766ms，ptr ABI 版本省掉每帧解析。
	//
	// 只有 IsReadOnly 为真时才可能置位（区间静止保证 len 不变，
	// 因此把 len 作为独立参数传递是安全的）。
	DirectArr bool
	// CellFor 非空表示这是一个**身份单元伴生参数**（MAL §3.2 扩展）：
	// 该参数是 i8*，值是名为 CellFor 的 `mut []T` 形参的数组身份单元。
	//
	// 为什么：`mut` 数组形参按引用传递（`i64*` 指向调用方槽），函数体内
	// 每次数组访问都要 `load 句柄 → handleToPtr`（查 arena 表 + 查块表，
	// 约 10 条指令）。而**身份单元地址在数组生命周期内恒定**（扩容只改写
	// 单元内容，不改单元地址，§3.2），因此可以像只读数组的 `(dp,len)`
	// ABI 一样由调用点解析一次、按值传递，递归链零解析。
	//
	// 与只读数组 `(dp,len)` ABI 的唯一差异：可变数组的数据指针会随扩容
	// 变化，所以锚定的是**单元**而不是数据指针。
	//
	// 语义等价性：arrayDataFromCell(cellOf(h)) ≡ arrayDataH(h)，含 nil
	// （句柄 0 → 空单元 → 空数据指针，与今天完全一致）。
	CellFor string
	// Owned S8-A：该形参是**拥有型形参**——调用方把值的所有权交给被调方，
	// 被调方必须在每条退出路径上消费它（drop / 转移 / 返回）。
	//
	// 与 IsReadOnly / IsMut 互斥：后两者是借用（调用方保所有权），被调方
	// 不得消费或再交出。判定与 ABI 同源：非只读、非 mut、类型是拥有型
	// （数组/Map/区域所有者结构体/带载荷枚举/Option/Task/Chan/Shared）。
	//
	// 字符串是 ARC 引用，不进入「独占令牌」集合（由 R1–R4 的 retain/release
	// 覆盖），这里恒为 false。
	Owned bool
}

// GlobalVar 全局变量
type GlobalVar struct {
	Name    string
	Type    string
	Init    interface{}
	IsConst bool
	// IsThreadLocal 线程局部存储（thread_local，规范 01_语法/19_unsafe.md §5.5）。
	// codegen 发 `@g = thread_local global <type> zeroinitializer`。
	IsThreadLocal bool
	// IsExternal 只发 `@g = external global <type>`（不定义）。用于
	// 「该全局的定义在预编译 .ll 里」的包——避免重复符号（D240）。
	IsExternal bool
}

// StringConst 字符串常量
type StringConst struct {
	ID    int
	Value string
}

// BasicBlock 基本块
type BasicBlock struct {
	ID         int
	Label      string
	Instrs     []Instruction
	Terminator Instruction
}

// NewModule 创建新模块
func NewModule(name string) *Module {
	return &Module{Name: name}
}

// AddFunction 添加函数
func (m *Module) AddFunction(fn *Function) {
	m.Functions = append(m.Functions, fn)
	if m.fnIndex != nil {
		// 同名函数允许存在（linkname 用 RemoveFunction 替换），
		// 索引只记第一个，与线性扫描的语义一致。
		if _, exists := m.fnIndex[fn.Name]; !exists {
			m.fnIndex[fn.Name] = len(m.Functions) - 1
		}
	}
	m.fnIndexLen = len(m.Functions)
}

// SetMarkerFuncName 记录 NIR 函数名对应的语义层（源码）函数名。
//
// 泛型单态化/函数值特化把同一 AST 体翻译成多个 NIR 函数，语义 marker
// 只按源码名记录一次；注入器与所有权复核据此把 marker 归到每个特化体。
func (m *Module) SetMarkerFuncName(nirName, markerName string) {
	if m == nil || nirName == "" || markerName == "" || nirName == markerName {
		return
	}
	if m.MarkerFuncNames == nil {
		m.MarkerFuncNames = make(map[string]string)
	}
	m.MarkerFuncNames[nirName] = markerName
}

// MarkerFuncNameOf 返回 NIR 函数名对应的语义层函数名（未登记返回原名）。
func (m *Module) MarkerFuncNameOf(nirName string) string {
	if m != nil && m.MarkerFuncNames != nil {
		if v, ok := m.MarkerFuncNames[nirName]; ok && v != "" {
			return v
		}
	}
	return nirName
}

// AddGlobal 添加全局变量
func (m *Module) AddGlobal(name, typ string, init interface{}, isConst bool) {	m.Globals = append(m.Globals, &GlobalVar{
		Name:    name,
		Type:    typ,
		Init:    init,
		IsConst: isConst,
	})
}

// HasGlobal 判断模块里是否已登记同名全局变量。
func (m *Module) HasGlobal(name string) bool {
	for _, g := range m.Globals {
		if g.Name == name {
			return true
		}
	}
	return false
}

// DeclareExternalGlobal 只声明一个外部全局（定义在别处，通常是预编译 .ll）。
func (m *Module) DeclareExternalGlobal(name, typ string) {
	m.Globals = append(m.Globals, &GlobalVar{
		Name:       name,
		Type:       typ,
		IsExternal: true,
	})
}

// AddThreadLocalGlobalWithABI 添加带显式链接符号名的线程局部全局变量。
func (m *Module) AddThreadLocalGlobalWithABI(name, abiName, typ string) {
	m.Globals = append(m.Globals, &GlobalVar{
		Name:          abiName,
		Type:          typ,
		IsThreadLocal: true,
	})
}

// AddThreadLocalGlobal 添加线程局部全局变量（thread_local，规范 §5.5）。
func (m *Module) AddThreadLocalGlobal(name, typ string) {
	m.Globals = append(m.Globals, &GlobalVar{
		Name:          name,
		Type:          typ,
		IsThreadLocal: true,
	})
}

// AddString 添加字符串常量
func (m *Module) AddString(value string) int {
	for _, s := range m.Strings {
		if s.Value == value {
			return s.ID
		}
	}
	id := len(m.Strings)
	m.Strings = append(m.Strings, &StringConst{ID: id, Value: value})
	return id
}

// NewFunction 创建新函数
func NewFunction(name string, retType string) *Function {
	return &Function{
		Name:       name,
		ReturnType: retType,
	}
}

// AddParam 添加参数
// InstrCount 函数体（全部基本块）的指令总数。用于「小函数强制内联」判据。
func (f *Function) InstrCount() int {
	n := 0
	for _, b := range f.Blocks {
		n += len(b.Instrs)
	}
	return n
}

func (f *Function) AddParam(name, typ string) {
	f.Params = append(f.Params, Param{Name: name, Type: typ})
}

// AddMutParam 追加一个可变借用参数（D309）：按引用传递，见 Param.IsMut。
func (f *Function) AddMutParam(name, typ string) {
	f.Params = append(f.Params, Param{Name: name, Type: typ, IsMut: true})
}

// NewBlock 创建新基本块
func (f *Function) NewBlock(label string) *BasicBlock {
	bb := &BasicBlock{
		ID:    len(f.Blocks),
		Label: label,
	}
	f.Blocks = append(f.Blocks, bb)
	return bb
}

// AddInst 添加指令
func (bb *BasicBlock) AddInst(inst Instruction) {
	bb.Instrs = append(bb.Instrs, inst)
}

// SetTerminator 设置终结指令
func (bb *BasicBlock) SetTerminator(inst Instruction) {
	bb.Terminator = inst
}

// GetFunction 获取函数
//
// 走名字索引（见 Module.fnIndex）。索引失效（函数数变化）时重建一次。
func (m *Module) GetFunction(name string) *Function {
	if m.fnIndex == nil || m.fnIndexLen != len(m.Functions) {
		m.fnIndex = make(map[string]int, len(m.Functions))
		for i, fn := range m.Functions {
			if _, exists := m.fnIndex[fn.Name]; !exists {
				m.fnIndex[fn.Name] = i
			}
		}
		m.fnIndexLen = len(m.Functions)
	}
	if i, ok := m.fnIndex[name]; ok && i < len(m.Functions) && m.Functions[i].Name == name {
		return m.Functions[i]
	}
	// 索引与数组不同步（函数被改名或整体替换）：退回线性扫描并重建索引。
	for i, fn := range m.Functions {
		if fn.Name == name {
			m.fnIndex[name] = i
			return fn
		}
	}
	return nil
}

// RemoveFunction 移除同名函数（linkname 函数在 translateFunction 中
// 用定义替换注册阶段留下的空骨架，避免 ABI 符号上只有 declare）。
func (m *Module) RemoveFunction(name string) {
	for i, fn := range m.Functions {
		if fn.Name == name {
			m.Functions = append(m.Functions[:i], m.Functions[i+1:]...)
			m.fnIndex = nil
			return
		}
	}
}

// IsHandleType 判断一个 NIR 类型名在运行时是否以 64 位句柄表示
// （MAL §6.1：区域所有者占句柄）。仅在 StructHandles 开启时对结构体/
// 带载荷枚举生效；数组/Map 本来就在 MapTypeToLLVM 中映射为 i64。
func (m *Module) IsHandleType(typ string) bool {
	if m == nil || !m.StructHandles || typ == "" {
		return false
	}
	// 内建 Option 本体/错误元组由运行时专用布局管理，保持指针表示。
	if strings.HasPrefix(typ, "Option_") || strings.HasPrefix(typ, "__tuple_") {
		return false
	}
	if strings.Contains(typ, "<") {
		return true // 泛型实例化结构体：规范规定一律是区域所有者
	}
	// 带载荷枚举的翻译层布局名（`Xxx_tagged`，含泛型实例）一定是句柄。
	if strings.HasSuffix(typ, "_tagged") {
		return true
	}
	if v, ok := m.OwnerStructs[typ]; ok {
		return v
	}
	return false
}

// InlineValueSize 纯值结构体在字段位置的内联字节数。
// ok=false 表示不走内联（非值结构体 / 未启用 / 不满足当前层的全标量条件）。
func (m *Module) InlineValueSize(typ string) (int64, bool) {
	if m == nil || !m.ValueInline {
		return 0, false
	}
	sz, ok := m.ValueSizes[typ]
	return sz, ok
}

// TypeStorageSize 类型在结构体字段/临时槽中的实际宽度：
// 可内联值结构体取递归大小，其余沿用 SlotBytes（8/16）。
func (m *Module) TypeStorageSize(typ string) int64 {
	if sz, ok := m.InlineValueSize(typ); ok {
		return sz
	}
	return SlotBytes(typ)
}

// ElemStorageSize 数组元素/Map 值在数据段的物理宽度：可内联值结构体取
// 递归大小；其余沿用 ElemBytes（密集标量宽度）。
func (m *Module) ElemStorageSize(typ string) int64 {
	if sz, ok := m.InlineValueSize(typ); ok {
		return sz
	}
	return ElemBytes(typ)
}
