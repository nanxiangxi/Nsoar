package nirgen

import (
	"Nsoar/core"
	"Nsoar/module"
	"Nsoar/nir"
	"Nsoar/parser"
	"Nsoar/semantic"
	"sort"
	"strings"
)

// ============================================================================
// 阶段1：语义翻译（AST → NIR1）
// 机械式转化，1:1 忠实翻译，不包含内存管理指令
// ============================================================================
// ifResultCtx if 表达式的结果槽：分支内的 y> 写入该隐藏变量，
// 整个 if 表达式求值后从槽中读出（支持 else-if 链）。
type ifResultCtx struct {
	Name string
	Typ  string
}

// Translator 语义翻译器
type Translator struct {
	module  *nir.Module
	builder *nir.Builder
	strings map[string]int
	errors  []string
	// clonedChans 本函数内被 `.clone()` 过的通道变量名（按变量名，函数级）。
	// 克隆出的句柄可能被拿去发送，因此该变量不能判为「纯接收」。
	clonedChans map[string]bool
	// releasedChans 已经发射过 `nsoar_chan_release_sender` 的通道变量名，
	// 保证「放弃发送端身份」只发一次。
	releasedChans map[string]bool
	// 循环上下文栈（用于 break/continue）
	loopExitStack   []*nir.BasicBlock // break 目标块（循环 + switch 共用）
	breakFloorStack []int             // 与 loopExitStack 对齐：break 回填的 declScopes 下界
	// break 时要执行 defer 的最低（含）defer 作用域索引；
	// 与 loopExitStack 对齐（循环=循环体层，switch=外层+1）。
	breakDeferFloorStack []int
	loopCondStack        []*nir.BasicBlock // 循环条件块
	loopContinueStack    []*nir.BasicBlock // continue 目标块（三段式 → update；for-in → 索引递增）
	loopBodyVarsStack    [][]string        // 每层循环体声明的变量名（break/continue 时释放）
	// 每层**词法块**的延迟调用表达式（块作用域 defer）；与 declScopes 同层进出
	deferStack [][]parser.Expr
	// deferDescStack 与 deferStack 平行：每层记录对应的 CancelDefer 描述
	// （取消路径执行用，D255）。非调用形式的 defer 没有描述（记空位占位）。
	deferDescStack [][]*nir.CancelDefer
	ifResultStack  []ifResultCtx // if 表达式的结果槽（y> 写入；支持嵌套）
	// 顶层常量的类型（值本身由全局变量承载，不再内联）
	globalConstTypes map[string]string
	// 全局常量/变量（语义层输出）
	globals   *semantic.GlobalEnv
	globalNIR map[*semantic.GlobalInfo]string
	// >0 时读取全局容器不深拷贝（用于直接修改全局本体）
	noCloneGlobal int
	currentFile   string
	// 正在翻译合成的全局初始化函数
	inGlobalInit bool
	initGlobals  map[string]*semantic.GlobalInfo
	// 编译期常量函数表（零参调用直接折成立即数；见 WithConstFns）。
	constFns map[string]int64
	// 变量类型追踪（变量名 → NIR 类型字符串）
	varTypes map[string]string
	// 类型名映射（类型名 → NIR 类型字符串，用于结构体等自定义类型）
	typeNames map[string]string
	// 结构体字段类型（结构体名 → 字段名 → NIR 类型字符串）
	structFields map[string]map[string]string
	// 结构体字段索引（结构体名 → 字段名 → 声明顺序索引）
	structFieldIndices map[string]map[string]int
	// 带载荷枚举（D331）：枚举名 → 变体名 → 载荷槽名序列。
	// 构造 `Shape.Circle(3)` 与 match 解构 `Shape.Circle(r)` 都按它取槽。
	enumPayloadSlots map[string]map[string][]string
	// 带载荷枚举：枚举名 → 变体名 → 变体序号（写 tag 用）
	enumVariantOrder map[string]map[string]int
	// 带载荷枚举：枚举名 → 本体槽数（1 + 最大变体字段数，D337）
	enumBodySlots map[string]int
	// 带载荷枚举：枚举名 → 槽名 → 字节偏移（D378）。
	// 偏移 = 8(tag) + 同变体内前序字段槽宽和。所有枚举 StructGet/Set 用它
	// 填 FieldOffset，codegen 只认 FieldOffset（不再用 FieldIndex×8）。
	enumFieldOffsets map[string]map[string]int64
	// 带载荷枚举：枚举名 → 变体声明（生成 'T' 描述串用）
	enumDecls map[string][]*parser.EnumVariantDecl
	// 已注册函数的形参名（NIR 函数名 → 按声明顺序的参数名）。
	// 返回结构体字段容器时据此判断根标识符是哪个形参（只读/拥有）。
	fnParamNames map[string][]string
	// NIR 函数名 → 源码函数名（泛型特化/重载后缀时不同）：
	// 只读参数效果表按源码名注册。
	fnSourceNames map[string]string
	// NIR 函数名 → 声明该函数的源文件路径。
	//
	// 泛型特化（specializeFunction）在**调用点**递归进入翻译，而调用点可能
	// 在另一个文件/包的窗口里。特化体的函数名是 `pkg.Name_T`，但体内以
	// **短名**调用同文件的私有辅助函数（`partition3By(...)`）。限定短名时
	// `qualifySourceFuncName` 依赖 `currentFile` 才能把私有名映射到
	// `pkg._f<hash>_name`；不还原声明文件就只能拼出 `pkg.name`，
	// 得到一个从未注册过的符号 → IR 里只剩 declare、链接期 undefined。
	fnFiles map[string]string
	// NIR 函数名 → 声明该函数的包名（"main" 为空串）。
	// 与 fnFiles 同因：特化/延迟翻译发生在调用点窗口，必须还原声明处包名。
	fnPkgs map[string]string
	// NIR 函数名 → 源码形参类型名（按形参顺序，含 self 偏移前的顺序）。
	// 用于调用实参位置的泛型枚举上下文推断（D381）：`f(Box.Wrap(x))` 时
	// 拿形参的源码类型 `Box<Box<i64>>` 作 enumInstanceHint 往下传。
	fnParamSrcTypes map[string][]string
	// closureOwnedParams 保留历史名字：闭包形参按**借用**语义（15_generics
	// §8），不再按拥有型处理；见 closureBorrowParams。
	closureOwnedParams map[string]map[string]bool
	// closureBorrowParams 当前正在翻译的闭包体的形参名：这些变量是调用方
	// 值的借用——在转移位置（存容器/字段/返回/拥有型实参）必须物化副本，
	// 不能把调用方的对象交出去。
	closureBorrowParams map[string]bool
	// 结构体字面量翻译后的实例类型名（节点 → 规范名）。
	// 泛型函数的 Body AST 被所有单态化版本共享：直接改写 expr.Name 会把
	// 第一个实例（Box<int>）泄漏给后续实例（Box<string>）→ 字段类型错乱。
	// 用旁路表记录本次翻译的类型名，AST 保持源码原样。
	structLitTypeNames map[*parser.StructLit]string
	// 当前翻译的包名（用于解析标准库中的未限定函数调用）
	currentPkg string
	// 循环 safepoint：仅有任务可达函数（含 spawn 的函数及其被调者）才插入，
	// 主线热点循环保持零额外开销（见 safepoint_analysis.go）
	safepointFuncs map[string]bool
	emitSafepoint  bool
	// loopNest 当前函数内的循环嵌套深度（1 = 最外层）。协程公平性的
	// safepoint 只发在最外层循环：内层热循环（64 次/外层）每次都发会让
	// longlived 这类嵌套循环慢一倍以上；最外层一次/轮的粒度已足够取消。
	loopNest int
	// 泛型特化回调：单态化生成特化函数时通知外部（补语义分析/drop 标记）
	// 参数：特化函数 AST（Name/参数已替换为具体类型）、类型参数映射、源码名
	onSpecialize func(fn *parser.FnStmt, typeParams map[string]string, sourceName string)
	// 只读参数判定（限定名 + 参数序号）：借用视图数组传参时决定是否深克隆
	// （只读被调方无需克隆；nil 视为非只读 → 克隆，安全方向）
	isReadOnlyParam func(funcName string, index int) bool
	// isMutParam 判断形参是否声明为 `mut` 可变借用（D309）。与只读参数的
	// 区别：mut 参数允许被修改，但**所有权仍在调用方**。
	isMutParam func(funcName string, index int) bool
	// isMutParamEscape 判断 mut 形参是否会逃出被调方（false = 只在函数内原地
	// 读写 → 调用点不插晋升克隆；nil 视为 true 保守）。
	isMutParamEscape func(funcName string, index int) bool
	// 语义标记表：Ownership/逃逸判定（结构体栈本体/arena）；nil 则全部走堆
	markers *semantic.MemoryMarkers
	// 泛型特化体的内存标记表：特化函数名 → 该特化专属的 marker 表。
	//
	// 为什么必须有：泛型函数体在 pass1 **被跳过**，其节点在 markers 主表里
	// 一条记录都没有（onSpecialize 的 AnalyzeSpecializedFunc 把结果放在
	// 独立表，避免多个特化共享同一 NodeID 互相覆盖）。翻译器只持有主表 →
	// 特化体内 `t.markers.Get(nodeID)` 全部返回 nil → 逃逸/Ownership 判定
	// 退化成「堆」：`val mut seg := Bound{...}` 该走栈本体（OwnOnStack →
	// stackalloc + 覆盖写）却分配成 `struct.new` 堆本体，令牌无归宿 →
	// S8-A 报「重绑覆盖仍存活的令牌」（实测 sort.sortBy_i64_dyn）。
	// 翻译特化函数体期间必须切到这张表（见 translateFunction）。
	specMarkers map[string]*semantic.MemoryMarkers
	// 区域继承判定（semantic 终判）：返回 arena 字面量的函数退出不回收帧
	isFuncInherited func(funcName string) bool
	// P5：返回来源摘要（Static/Fresh/Param(i)/Unknown）。调用结果深度与
	// 晋升判定由它派生，不再按函数名猜测。
	returnOrigin func(funcName string) (semantic.ReturnKind, int, bool)
	// stringReturnFresh 函数返回的字符串是否为新构造引用（存储时免 retain）。
	stringReturnFresh func(funcName string) bool
	// structDropper 取结构体的用户自定义析构名（约定 impl 的 fn drop）：
	// 跨边界克隆与任务捕获释放需要它（nil 表示语义层未提供）
	structDropper func(structName string) string
	// structCloner 取结构体的用户克隆名（仅有自定义析构的类型允许）：
	// 释放描述串的 D token 携带它，运行时深克隆容器时优先调用
	structCloner func(structName string) string
	// regionOwners 语义层预计算的「NIR 类型名 → 区域所有者」表（MAL §6.1）。
	// 单一判据：翻译层只查表，不再自己递归推导（见 WithRegionOwnerTable）。
	regionOwners map[string]bool
	// structHandles P2b：区域所有者结构体以 64 位句柄表示（MAL §6.1）。
	// 关闭时保持指针表示；翻译层的栈字面量/克隆路径据此选择表示。
	structHandles bool
	// valueInline P2b-2：纯值结构体在字段位置内联（当前层为全标量字段）。
	valueInline bool
	// valueSizeCache / valueSizeBad 值结构体内联大小递归缓存。
	valueSizeCache map[string]int64
	valueSizeBad   map[string]bool
	// 继承函数返回类型的结构化描述：未知形态的 return 值据此克隆到堆，
	// 之后即可安全回卷全部内层作用域（不留下无法配对的 mark）
	inheritedReturnTypes map[string]*core.DropType
	// pending arena：下一个字面量分配进作用域 arena（由 val 初始化/return 设置）
	pendingArena bool
	// lastValueNIRType 最近一次「构造类表达式」的 NIR 结果类型（枚举/结构体），
	// 供 Option.Some 等上下文在源码推断退化（i8*/空）时恢复真实表示。
	lastValueNIRType string
	// inExplicitClone 正在翻译显式 `.clone()` 的接收者（§9.1 唯一复制入口）。
	// 该上下文中不自动晋升：接收者本身可以是借用视图/arena 值，clone 函数
	// 会把它复制成独立所有权。
	inExplicitClone bool
	// 本作用域栈上声明的 arena 数组变量（push 需用 arena 扩容路径）
	varRegion map[string]bool
	// arena 数组变量名 → 其**声明作用域**的 region 编号。push/reserve 必须
	// 把新存储分配在数组自己的 region 里：若用当前（内层）作用域 region，
	// 内层块退出时存储被回收，外层变量留下悬垂句柄（循环内 push 后返回
	// 数组时实测读到全 0/上一轮的值）。
	varRegionIDs map[string]int
	// freshEnumRegion >=0：下一次「新建枚举本体」强制分配到该 region
	// （0 = 堆）。容器 push 用它把实参本体放到与容器同寿命的 region；
	// -1 = 未指定（沿用旧规则：区域继承函数用当前作用域 region）。
	freshEnumRegion int
	// 当前函数的 `mut` 数组形参名。
	//
	// 与 varRegion 的区别：mut 形参也进 varRegion（让函数体内 push 走
	// push_arena），但它**不是**「实参由本函数 arena 分配」的证据——调用方
	// 可能传堆数组、另一个 mut 形参或真正的局部 arena。晋升判定
	// （promoteArenaArgForMut）必须排除它们，否则递归函数的每层调用都会
	// 深克隆整个数组 → O(n²)（trees 实测 depth=14 从 <10ms 劣化到 44s）。
	mutParamNames map[string]bool
	// arena 值描述符表：变量名 → 结构化克隆描述。
	// 声明被调方帧值（OwnInCalleeRegion）（继承函数返回的 arena 值）时填充。
	// 所有权转移点（push/set/assign）检测到 arena 值流入宿主时，
	// 用它调 nsoar_clone_desc 深克隆到堆——编译器自动晋升，用户无感。
	// 描述来自语义层 dropTypeOf（DAG，递归类型以指针共享表达）。
	arenaDescs map[string]arenaDesc
	// directArrByFunc 被调方 NIR 函数名 → 「源码形参下标 → 形参名」，
	// 只含按 (ptr,len) ABI 拆分的只读数组形参。registerFunction 填，
	// 调用点据此把 1 个句柄实参展开成 2 个（dp, ln）。
	directArrByFunc map[string]map[int]string
	// directArrAlias 当前函数内「数组形参名 → (dp 参数名, ln 参数名)」。
	// translateFunction 期间有效；translateExpr 的 Identifier 分支据此
	// 把对该形参的 val_ref 直接指向 dp。
	directArrAlias map[string][2]string
	// cellByFunc 被调方 NIR 函数名 → 「源码形参下标 → 形参名」，
	// 只含启用了**身份单元伴生参数**的 `mut` 数组形参。registerFunction 填，
	// 调用点据此额外追加一个 cell 实参（见 Param.CellFor）。
	cellByFunc map[string]map[int]string
	// cellAlias 当前函数内「mut 数组形参名 → cell 参数名」。
	// translateFunction 期间有效；调用点遇到「实参就是本函数的同名形参」
	// 时直接传 cell 参数，递归链零解析（与 directArrAlias 同构）。
	cellAlias map[string]string
	// noCellParam 关闭身份单元伴生参数 ABI（回滚开关，见 WithCellParamDisabled）。
	noCellParam bool
	// arena 值分配作用域深度：变量名 → 声明时 declScopes 深度（fn 层 = 0）。
	// 继承函数提前 return 时，只需回卷「比返回值分配点更深」的作用域：
	// 更深层的 arena 分配与返回值无关，可安全 pop；包含返回值的层必须保留
	// （否则返回值所在 arena 块被回滚 → 悬垂）。未知形态保守不回卷。
	arenaValDepth map[string]int
	// arrayLens 不可变绑定（val）用数组字面量初始化时，其长度在作用域内恒定
	// （规范：val 数组的元素赋值与 push 都不允许）。S5 常量下标证明用它：
	// `val a := [1,2]; a[5]` 可以编译期判定越界。
	arrayLens map[string]int64
	// 当前 return 值的 arena 分配深度：-1 = 非 arena（可全回卷），
	// -2 = 未知/保守（不回卷），>=0 = 分配所在作用域深度（回卷更深层）
	retArenaDepth int
	// declOrder 当前函数的词法声明序号（§5.3 析构段逆序验证）。
	declOrder int
	// declOrders 当前函数 变量名 → 词法声明序号（recordDecl 登记；
	// 函数结束时回填到对应 ValDeclInst.DeclOrder）。
	declOrders map[string]int
	// curFnName 当前翻译的函数名（线性核心按函数+变量名查语义 marker）。
	curFnName string
	// varMarkerCache 函数名+变量名 → 语义 marker（避免每次使用点线性扫描）。
	varMarkerCache map[string]*semantic.NodeMarker
	// stackVarNames 当前函数内「本体在栈上的纯值结构体变量」名。
	// 赋值/返回等**使用点**只能拿到变量名（使用节点没有语义 marker），
	// 且 curFnName 在函数体翻译阶段被置空（函数级隔离），varMarker 查不到；
	// 声明点按 `markers.Get(name.GetID())` 定型时记录到这里。
	stackVarNames map[string]bool
	// curFnInherited 当前翻译的函数是区域继承函数（返回值本体在调用方 arena
	// 帧）。其局部容器字面量必须分配进本函数 arena，随 region_transfer 移交
	// 调用方并随调用方作用域回收；否则堆本体无人释放（leak 套件
	// path_return 实测 1M 次调用 OOM）。
	curFnInherited bool
	// varMarkers 当前函数内「变量名 → 声明点语义 marker」。curFnName 在函数体
	// 翻译阶段被置空（函数级隔离），varMarker 按函数名扫描会全部落空；声明点
	// 用节点 ID 查到的 marker 记录在这里，使用点按变量名精确取回（视图
	// ForceCopy、Ownership 等判定都依赖它）。
	varMarkers map[string]*semantic.NodeMarker
	// noRegionMark：当前翻译的是运行时 region 原语本身（region.mark/release/
	// transfer/…）。这些函数不能在体内发射隐式 region.mark——原语若调用自己
	// 就会在运行时无限递归（表现为进程启动即栈溢出）。
	noRegionMark bool
	// noImplicitRegions：整个编译单元是运行时内核（src/runtime/nsr/）。
	//
	// 运行时内核**实现** region 机制，不能在自身函数里走用户级隐式作用域：
	//   · region.mark 的函数入口 mark → 调回自己 → 无限递归；
	//   · 其它运行时函数（如 arrayArenaH）若在返回时回卷 mark，会把刚返回给
	//     调用方的 arena 对象一起释放。
	// 因此运行时单元的所有函数都不发射隐式 ScopeBegin/ScopeEnd 区域记账；
	// 它内部的临时对象由显式 mark/release 或 C 分配器管理。
	noImplicitRegions bool
	// chan.new 的元素类型提示（由 val 声明的 Chan<T> 注解提供）
	chanElemHint string
	// Option.None 的元素类型提示（D303）：由 val 注解 / 函数返回类型 /
	// 形参类型提供。空串表示当前上下文拿不到，翻译 Option.None 时报错。
	optionElemHint string
	// Option<T> 元素类型的**源码名**（如 `Box<i64>`），供 Option.Some 实参位置
	// 的泛型枚举上下文推断（D381）。optionElemHint 是 NIR 类型（`i8*`），
	// 丢失了泛型实参信息，故另存源码名。
	optionElemSrcHint string
	// 当前 val 初始化是语义层证明过「单发送者 + 单接收者」的 chan.new
	// （→ 发射 nsoar_chan_new_spsc）。判定见 semantic/spsc_detect.go。
	chanAutoSpsc bool
	// 当前 val 初始化的 chan.new 句柄只用于接收（§5.2.2 端点角色推导）
	// → 发射不计发送端计数的构造器，使自动关闭生效（§5.2.1）。
	chanRecvOnly bool
	// 只接收的通道变量名（§5.2.2 端点角色推导结果）。
	// recv 翻译时据此在首次接收前放弃发送端身份（§5.2.3）。
	// 已放弃发送端身份的通道变量（避免重复释放）。
	// 数组字面量的目标元素类型（由 val 声明的 []T 注解提供）
	arrayElemHint string
	// intExprHint 显式 i128/u128 标量注解提供的目标类型：常量算术
	// （maxi64 + 1 等）在 128 位目标下必须按 i128 计算，否则先按 i64
	// 回绕再符号扩展 → 错误的 128 位值。
	intExprHint string
	// constExprTyp 最近一次按 128 位目标强制计算的常量表达式类型。
	// translateVal 的后置数值转换据此跳过二次转换（值已经是目标类型，
	// 按源码推断的 i64 再 sext 会生成 `sext i128 to i128` 非法 IR）。
	constExprTyp string
	// enumInstanceHint 泛型枚举变体值的上下文实例类型（D380）：声明
	// `val b Maybe<i64> = Maybe.None` 时，RHS 的 `Maybe.None` 无类型实参，
	// 靠本 hint 推断 T→归一化名 `Maybe<i64>`。
	enumInstanceHint string
	// Map 字面量的目标值类型（由 val 声明的 map[K]V 注解提供）
	mapValueHint string
	// mapKeyHint 声明标注给出的 Map **键类型**（NIR 类型串）。
	// `map[int]string = {}` 的空字面量必须靠它拿到 int 键，
	// 否则会退回默认的 string（运行时按字符串哈希整数键 → 崩）。
	mapKeyHint string
	// 多返回值调用（sret）：当前调用应把该缓冲指针作为隐式首参传入
	pendingRetPtr nir.Value
	// 多值解包的顶层调用表达式：闭包/函数值调用需要据此识别 sret ABI
	//（具名函数可直接查 NIR 函数的 MultiRetTypes）。
	pendingMultiCall *parser.CallExpr
	// 当前函数/闭包的隐式根 scope token 栈（仅含 spawn 的函数发射）
	scopeTokens []string
	// 当前函数等待「带错误类型任务」的错误槽（i16 alloca，惰性创建）
	taskErrSlot *nir.VirtualRegister
	// 闭包对象参数：函数限定名 → 参数名集合。
	// 这些 fn_ 参数不参与「延迟翻译等静态映射」（它们运行时接收闭包对象）。
	objectFnParams map[string]map[string]bool
	// 当前函数限定名（用于 marker 的 FuncName 匹配）
	// 模块信息
	modName string // 当前模块名（来自 nsoar.mod）
	// 已加载的包（避免重复加载）
	loadedPkgs     map[string]bool
	// ownStructs 本程序（当前正在编译的包）声明的结构体短名。
	// 析构/克隆查找必须先认这个集合：导入包里可能有同名结构体（net.Conn），
	// 裸名遍历会把本包 `Conn` 的析构错绑到导入包上（实测 exit 段错误）。
	ownStructs map[string]bool
	// structPkg NIR 结构体短名 → 定义包（用于把裸类型名还原成
	// `pkg.Type` 查析构/克隆表；同名时后注册者胜）。
	structPkg map[string]string
	loadedPkgNames map[string]bool

	// extern 函数声明（文档 01_语法/20_extern.md）：源码名 → 链接符号名。
	// extern 声明不走包限定/名字改写，符号名就是声明名；本表用于让
	// 调用点（含包内调用）还原到真实符号，不被 qualifySourceFuncName 改写。
	externFuncs map[string]bool
	// externTypeNames `extern type NAME` 的名字集合（NIR 类型名 = C 类型名）。
	// 用于 builtin 方法判定（.isNull()）与「类型名是不是 extern 句柄」。
	externTypeNames map[string]bool
	// externBytesParams extern 函数名 → 「哪些形参是 []u8 密集字节缓冲」。
	// 这类形参在 C 侧是 `uint8_t*`（数据段指针）：调用点要先把数组句柄
	// 解析成数据指针（ArrDerefInst）。文档 20_extern.md §13。
	externBytesParams map[string]map[int]bool
	// externCallbackParams extern 函数名 → 「哪些形参是 C 回调函数指针」。
	// 这类形参在 C 侧是裸函数指针（i8*）：调用点把具名函数取**代码地址**
	// （PtrToIntInst/FuncRef）传，而不是走闭包对象 ABI。文档 20_extern.md §14。
	externCallbackParams map[string]map[int]bool
	// externOutParams extern 函数名 → 「哪些形参是 out 出参」（`out db sqlite3`）。
	// C 侧是 `T**`；调用点把实参变量的槽地址传过去（与 mut 同形），
	// C 往槽里写句柄，调用后该变量就持有值。文档 20_extern.md §15。
	externOutParams map[string]map[int]bool
	// 包加载器（build 注入；nil 时使用兼容解析路径）
	pkgLoader *module.Loader
	// 文件路径 → 语义分析阶段已解析的包 AST。
	//
	// 必须复用同一份实例：MemoryMarkers 按 NodeID 索引，重新 Parse 会产生
	// 全新 ID，跨包函数体里的标记全部失配（详见 semantic/analyzer.go）。
	pkgFileASTs map[string]*parser.Program
	// 可见包名（别名）→ 规范包名；用于别名限定调用解析
	pkgAliasTargets map[string]string
	// 导入路径 → 解析结果（别名重复导入时复用）
	pkgResolved map[string]*module.ResolvedPackage
	// 规范包名 → 已解析的包文件（用于同一包多别名重复登记类型别名）
	pkgFiles map[string][]packageFileAST
	// switch 合并块（switch 之后的代码插入点）
	switchMergeBlock *nir.BasicBlock
	// for 循环出口块（for 之后的代码插入点）
	forExitBlock *nir.BasicBlock
	// loopReturnDrops 当前打开的循环「循环独占资源」释放动作（for-in 的
	// keys/values 快照、快照克隆、临时迭代源数组），按嵌套层压栈。
	// 正常退出/break 由 exitBlock 释放；**return 提前退出**必须由
	// setFnReturn 逐层补发（否则循环内 `r>` 泄漏快照数组，http.hasHeaderCI
	// 实测）。闭包/独立函数体翻译时压空栈隔离。
	loopReturnDrops [][]func(*nir.BasicBlock)
	// fnOwnedParamSlots 本函数里「拥有自己引用」的按值字符串形参槽。
	// 非 mut 的字符串形参被重新赋值时翻译器会建 __mut_param_ 槽；槽的
	// 初值是调用方的借用引用。为了让 ARC 闭合，这类槽在入口 retain 一份、
	// 赋值时释放旧值、出口释放当前值（除非被 move 移走）。
	fnOwnedParamSlots map[string]bool
	// fnExitSlotReleases 出口需要释放的拥有型形参槽（setFnReturn 统一发射）。
	fnExitSlotReleases []string
	// try_scope 字符串结果槽：正常求值后引用**移交给消费者**（不在此释放）；
	// 提前 return 离开块（含错误路径）前消费者尚未取得它 → setFnReturn 释放。
	fnTrySlots []string
	fnTryMoved map[string]bool
	// 泛型支持
	genericFuncs      map[string]*parser.FnStmt     // 泛型函数定义（函数名 → AST）
	genericStructs    map[string]*parser.StructStmt // 泛型结构体定义（结构体名 → AST）
	genericImpls      map[string]*parser.ImplStmt   // 泛型 impl 块定义（结构体名 → 最后一块 AST）
	genericImplBlocks map[string][]*parser.ImplStmt // 泛型 impl 块列表（同名结构体可分多个块）
	specializedFuncs  map[string]bool               // 已特化的函数（避免重复生成）
	// 泛型枚举定义（枚举名 → AST，D380）：使用处按具体实参单态化。
	genericEnums      map[string]*parser.EnumStmt
	currentTypeParams map[string]string // 当前特化函数的类型参数映射（T → int）
	// 错误处理支持
	errorTagIndex   map[string]int // 错误标签索引（GroupName.TagName → u16 索引）
	nextErrorIndex  int            // 下一个可用的错误索引
	usesErrorString bool           // 有 !> { ... } 处理器需要 error 字符串（即使本程序未出现 Name::Tag）
	// 处理块的 r> 目标（含嵌套分支）：写入结果槽后跳到汇合块，
	// 而不是结束外层函数。空字符串 = 不在处理块内。
	errHandlerResult string
	errHandlerJoin   *nir.BasicBlock
	errHandlerType   string
	// 处理块出口的清理块之后的真正汇合块：只有把 `error` 字符串 move 走的
	// 路径才直达（所有权已转移，不能再释放）。
	errHandlerRealJoin *nir.BasicBlock
	// 多返回值 !> 处理块的 r> 目标：直接写入调用的 sret 缓冲。
	errHandlerMultiBuf   nir.Value
	errHandlerMultiTypes []string
	// 接口系统
	interfaceDefs  map[string][]parser.MethodSig // 接口名 → 方法签名列表
	typeImplements map[string]map[string]bool    // 类型名 → 已实现的接口集合
	// 闭包支持
	closureFuncs    map[string]string   // 闭包变量名 → 函数名
	closureCaptures map[string][]string // 闭包函数名 → 捕获的变量列表
	lastClosureName string              // 最近生成的闭包函数名
	// 任务入口闭包的标量结果：闭包函数名 → 结果源码类型（f64/i1/i8…）。
	// 任务结果槽是 i64，闭包必须按位模式（浮点）/符号扩展（窄整数）打包，
	// 等待侧对称还原；不能走函数返回的类型转换（f64→i64 会变成 fptosi）。
	closurePackResults map[string]string
	// 任务入口闭包的 **128 位结果**：闭包函数名 → true。
	// 这些闭包把值写进当前任务对象的 16 字节结果槽并返回 0（D378）。
	closureWideResults map[string]bool
	// 闭包槽宽（D378）：闭包函数名 → 是否 16 字节槽（含 128 位捕获）。
	// 为 true 时捕获槽按 16 字节排布，读写用字节偏移而非数组索引步长。
	slotWideClosures map[string]bool
	// 下一个生成的闭包按此源码类型打包 i64 返回值（translateSpawn 设置）
	pendingPackResult string
	// 下一个生成的闭包是否为 128 位结果（translateSpawn 设置）
	pendingWideResult bool
	// 多返回值调用翻译时捕获的 i16 错误索引（错误型 spawn 隐藏结构体用）
	lastMultiErrVR nir.Value
	// 错误型 spawn 的隐藏结果结构体名 → true（wait 侧需读 err 字段返回 i16）
	taskResultErrStructs map[string]bool
	// 当前正在翻译的表达式是否处于「结果被丢弃」位置（如独立的 spawn 语句）。
	// translateSpawn 据此判定自由任务（detached），避免结果句柄无人使用时仍
	// 让任务对象滞留到 scope 收尾（many 基准 1M 任务的 400MB 无法复用问题）。
	discardExprResult  bool
	closureVarCaptures map[string]int // 闭包变量名 → 捕获变量数量（通过函数返回的闭包）
	funcReturnCaptures map[string]int // 函数名 → 返回闭包的捕获数量
	// 函数指针支持
	funcPtrMapping  map[string]string         // 函数指针参数名 → 实际函数名（编译时内联）
	funcPtrRetTypes map[string]string         // 函数指针参数名 → 返回类型
	delayedFuncDefs map[string]*parser.FnStmt // 延迟翻译的函数（高阶函数）
	// 具名函数作为一等值：NIR 函数名 → 生成的转发 thunk 名。
	// thunk 使用闭包 ABI（首参 __closure），内部直接调用原函数；
	// 值本身是 [thunk 指针] 的单槽闭包对象（无捕获）。
	fnValueThunks map[string]string
	// 变量名别名（原始名 → 唯一名）
	varAliases map[string]string
	// 变量实际类型（当 varTypes 存储的是变量名映射时，这里存储实际类型）
	varActualTypes map[string]string
	// 变量 → 枚举名（纯标签枚举的 NIR 类型是 i64，方法解析需要源码类型名）
	varEnumNames map[string]string
	// matchBindings 记录「match 载荷绑定变量」的内部名（D381）：这些变量是
	// subject 载荷的**借用视图**（不拥有堆本体），把它们装进新枚举/容器时
	// 必须深拷贝，否则新值与 subject 共享同一块 → 双重释放（ASan double-free）。
	matchBindings map[string]bool
	// heapMovedValueStructs 纯值结构体变量（不内联槽、堆本体）且语义层已
	// move：源本体不再由作用域 drop，调用点把按值副本交给被调方后必须
	// 由调用方释放这份堆本体。键为实际变量槽名。
	heapMovedValueStructs map[string]string
	// 函数 NIR 名 → 源码枚举返回类型名（纯标签枚举的 NIR 返回类型是 i64，
	// `val d := e.flip()` 需要还原成源码枚举名，D332）
	fnEnumReturns map[string]string
	// 元素借用型数组变量（m.keys()/m.values()/非标识符源切片）：
	// 元素由 Map/源数组持有，覆盖写入不得释放旧元素（否则释放他人所有权 → 双重释放）
	borrowedElemArr map[string]bool
	// 词法作用域声明栈（每层记录声明变量 + push 决策 + 待回填的提前退出点）
	// 配对契约（纯编译期，运行时零簿记）：提前退出（break/continue/return）无法
	// 在退出点预知路径上会经过几个已 push 的作用域（退出点可能位于声明之前）。
	// 因此退出点先发 Pops=0 的 ScopeEnd 占位并注册到 [floor..栈顶] 的所有层；
	// 每层作用域翻译完成、push 决策定型后，若 push 则给注册的退出点 Pops+1。
	// injector 最终发射数量准确的 region.release 序列。
	declScopes []declScope
	// regionCounter region 编译期编号分配器（MAL §3）。每个词法作用域分配
	// 一个**函数内** DFS 前序编号（1..N），写入 declScope.regionID 与
	// ScopeBeginInst.RegionID。函数边界重置（S6-1），保证区间可比较且确定。
	regionCounter int
	// --- S6-1 region 元数据（编译期；运行时零状态）---
	// fnRegionPlan 当前函数的 region 表；translateFunction 结束时挂到
	// nir.Function.RegionPlan。嵌套翻译（闭包/泛型特化）保存/恢复。
	fnRegionPlan []nir.RegionInfo
	// fnVarRegion 当前函数的「变量名 → 对象 origin region」。
	// >0 = 本函数作用域；0 = 静态 region；-1 = 未知（形参）。
	fnVarRegion map[string]int
	// fnVarScope 当前函数的「变量名 → 声明作用域 RegionID」（S6-3）。
	fnVarScope map[string]int
	// regionBornClock 作用域区间括号编号（单一计数：enter/exit 都 ++，
	// 保证区间只嵌套或不相交）。函数边界重置。
	regionBornClock int
	// lastPoppedRegionID 最近一次 popDeclScope 的 region 编号（与
	// lastPoppedMarkSlot 同生命周期），供 try_scope 等「pop 后发射 begin」
	// 的路径回填 RegionID。
	lastPoppedRegionID int
	// markSeq marker 变量名分配器（S3 阶段 2）：每个 arena 作用域一个具名
	// 局部变量 `__nsoar_rmark_<n>` 保存 region.mark 的结果。具名变量在
	// 状态机里落进帧槽，跨挂起点仍然有效（普通 alloca 会在 resume 的新
	// 栈帧里丢失）。
	markSeq int
	// lastPoppedMarkSlot 最近一次 popDeclScope 的 marker 变量名。
	// closeScopePush / emitScopeBeginHead 与 pop 配对调用，用它把同一
	// 作用域的 mark 槽接到 begin/end 上。
	lastPoppedMarkSlot string
	// 函数边界栈：与当前函数（含闭包/特化）对齐——
	// fnFloor = return 注册下界（闭包 return 绝不能弹外层函数的 mark）；
	// fnInherited = 该帧是否区域继承（S4 起继承函数也有自己的 fn mark：
	// 返回路径用 region.transfer 移交尾段；闭包边界没有 fn mark，
	// 见 fnMarkStack，返回仍按 retArenaDepth 判定回卷范围）。
	fnFloorStack     []int
	fnInheritedStack []bool
	// fnMarkStack 当前翻译帧**自己的** fn region mark 变量名（S4）。
	// 真函数 = declScopes[0].markSlot；闭包边界 = ""（闭包体在调用方
	// 上下文中翻译，没有自己的 fn mark，返回不能 transfer 外层标记）。
	fnMarkStack []string
	// 每层循环体在 declScopes 中的索引（break/continue 的注册下界，
	// 与 loopExitStack 对齐；break 只弹到本循环体层，不越过外层循环）
	loopBodyFloorStack []int
	// statesBackend：ESC 无栈状态机后端（--backend=states）。
	// spawn 改为 nsoar_task_spawn_st（携带入口 resume 函数与帧大小）；
	// 其余状态机改写由 nir/state pass 完成。

	statesBackend bool
}

// arenaDesc arena 值的克隆描述（§8 D3：只有结构树，不再有描述串）。
// Type 为空 = 无需克隆（惰性值）。
type arenaDesc struct {
	Type *core.DropType
	// Promote 该克隆是自动晋升（§9.2 迁移诊断用，见 CallInst.AutoPromote）。
	Promote bool
	Pos     core.SourcePos
	// SrcRegion 自动晋升值的源 region（>0；0 = 未知）。
	SrcRegion int
	// PromoteKind 晋升原因（持久化 store / call-arg / boundary / mut-arg / return）。
	PromoteKind nir.PromoteKind
}

// declScope 单层词法作用域的翻译期状态
type declScope struct {
	names       []string            // 该层声明的变量名（作用域结束 drop 展开用）
	arenaNeeded bool                // SADA：该作用域是否含 arena 分量（决定是否发射 push）
	pending     []*nir.ScopeEndInst // 注册于此层内的提前退出点（push 定型时回填 Pops+1）
	// regionID 该词法作用域对应的 region 编译期编号（MAL §3：编译器为每个
	// 词法作用域自动创建 region）。0 = 未分配（无 arena 分量时省编号）。
	// 由 Translator 的 regionCounter 递增分配，fn 层 = 1。
	regionID int
	// markSlot 保存本层 region.mark 结果的具名局部变量（S3 阶段 2）。
	// 状态机里它是帧槽；普通函数里它是入口 alloca。
	markSlot string
}

// Translate 将 AST 翻译为 NIR 模块
// onSpecialize/isReadOnlyParam/markers 可为 nil：
//   - onSpecialize：每次泛型单态化后回调（补语义分析/drop 标记）
//   - isReadOnlyParam：借用视图传参克隆决策（nil 视为非只读 → 一律克隆）
//   - markers：语义输出（Ownership/逃逸判定 → 结构体栈本体；nil 则全部走堆）
//
// TranslateOption 翻译选项（可变参数，现有调用点无需改动）
type TranslateOption func(*Translator)

// WithConstFns 注入「零参调用 → 编译期常量」映射。
//
// 运行时用 `intrinsic fn __task_off_block_kind() : int` 读取 C 结构体字段
// 偏移。这些偏移是 offsetof 的结果，**本就是编译期常量**；若当作普通函数
// 调用，热路径上每个任务几十次真实调用。
//
// 发布构建的 ThinLTO 会跨单元折叠它们，但 debug / ASan / 跨架构构建禁用
// LTO（见 cmd/build.canLTO），那时调用真实存在。构建期探针把偏移算出来
// 注入这里，于是**任何构建配置**下都是立即数，与 LTO 无关。
func WithConstFns(m map[string]int64) TranslateOption {
	return func(t *Translator) { t.constFns = m }
}

// WithCellParamDisabled 关闭「`mut []T` 形参的身份单元伴生参数」ABI
// （回滚开关 `nsoar build --no-cell-param`）。
//
// 关闭后 `mut` 数组形参回到「只传句柄槽」，函数体内每次数组访问重新
// 解析句柄 —— 语义完全一致，只是慢。用于出现问题时快速定位/回退，
// 不需要回滚整棵代码树。
func WithCellParamDisabled() TranslateOption {
	return func(t *Translator) { t.noCellParam = true }
}

// WithPackageLoader 注入包加载器（与语义分析共用同一解析/过滤规则）
func WithPackageLoader(l *module.Loader) TranslateOption {
	return func(t *Translator) { t.pkgLoader = l }
}

// WithRuntimeKernel 声明本编译单元是运行时内核（src/runtime/nsr/）。
// 见 Translator.noImplicitRegions：内核函数不参与隐式 region 作用域记账。
func WithRuntimeKernel(on bool) TranslateOption {
	return func(t *Translator) { t.noImplicitRegions = on }
}

// WithPackageFileASTs 注入语义分析阶段已解析的包 AST（按文件路径索引）。//
// 复用同一份实例是**正确性要求**，不只是优化：MemoryMarkers 以 NodeID 为键，
// 而 NodeID 在每次 parser.Parse 时重新分配。翻译器若自行重新解析包源码，
// 拿到的节点 ID 与标记完全对不上 → 跨包函数体内的 arena/OwnInCalleeRegion 判定失效
// （实测：跨包构造结构体后 push 进数组，元素全部指向被 arena 复用的内存）。
func WithPackageFileASTs(asts map[string]*parser.Program) TranslateOption {
	return func(t *Translator) { t.pkgFileASTs = asts }
}

// WithRegionOwnerTable 注入语义层预计算的「区域所有者」表（MAL §6.1 单一判据）。
//
// 判据唯一实现在 `core.IsRegionOwner`；翻译层若自己再递归推导字段类型，
// 两处会在 string/泛型实例化等边界上分叉（`string` 在一处是 move、另一处
// 不是 → 字段复制行为错乱）。这里只做查表。
func WithRegionOwnerTable(tbl map[string]bool) TranslateOption {
	return func(t *Translator) { t.regionOwners = tbl }
}

// WithStructHandles P2b：区域所有者结构体用 64 位句柄表示（MAL §6.1）。
// 关闭时保持迁移期指针表示；两种模式下语义层的所有权判据不变。
func WithStructHandles(on bool) TranslateOption {
	return func(t *Translator) { t.structHandles = on }
}

// WithValueInline P2b-2：纯值结构体在字段位置内联（MAL §6.1）。
func WithValueInline(on bool) TranslateOption {
	return func(t *Translator) { t.valueInline = on }
}

// WithSpecMarkers 注入泛型特化体的内存标记表（特化函数名 → marker 表）。
//
// 泛型函数体在主分析中跳过，特化体在调用点由 AnalyzeSpecializedFunc 补分析，
// 结果放在独立表里（同一份 AST 的多个实例 NodeID 相同，不能合并进主表）。
// 翻译器在翻译特化函数体期间必须切到对应表，否则内部的逃逸/Ownership 判定
// 全部落空（见 Translator.specMarkers）。
func WithSpecMarkers(m map[string]*semantic.MemoryMarkers) TranslateOption {
	return func(t *Translator) { t.specMarkers = m }
}

// specMarkerOf 取某 NIR 特化函数名对应的 marker 表（无则 nil）。
// 特化名可能是 `pkg.Name_T`、`pkg.Name_T_dyn`、`pkg.Name_T_fnArg` 等：
// 逐级按 `_` 前缀回退，取最长命中（类型实参本身可能含下划线）。
func (t *Translator) specMarkerOf(name string) *semantic.MemoryMarkers {
	if t.specMarkers == nil || name == "" {
		return nil
	}
	if m, ok := t.specMarkers[name]; ok {
		return m
	}
	for i := len(name) - 1; i > 0; i-- {
		if name[i] != '_' {
			continue
		}
		if m, ok := t.specMarkers[name[:i]]; ok {
			return m
		}
	}
	return nil
}

// isTypeNamespace 标识符是否是**类型名**（结构体 / 枚举 / 类型别名），
// 而不是值空间的变量或全局。
//
// 用途：区分 `obj.field`（字段视图）与 `Type.Variant` / `Enum.Tag`（值构造）。
// 前者要按借用视图处理（克隆/提升），后者是新建值，任何「读全局」「字段链」
// 分支都不应介入（否则会凭空多克隆一份，克隆被 drop、源本体泄漏）。
func (t *Translator) isTypeNamespace(name string) bool {
	if name == "" {
		return false
	}
	if _, ok := t.structFields[name]; ok {
		return true
	}
	if _, ok := t.structFieldIndices[name]; ok {
		return true
	}
	if _, ok := t.typeNames[name]; ok {
		return true
	}
	return false
}

// isHandleType 翻译层布局判据：句柄模式 + 区域所有者。
// 与 nir.Module.IsHandleType 保持同一规则（tagged 枚举/泛型实例/所有者表）。
func (t *Translator) isHandleType(typ string) bool {
	if !t.structHandles || typ == "" {
		return false
	}
	if strings.HasPrefix(typ, "Option_") || strings.HasPrefix(typ, "__tuple_") {
		return false
	}
	if strings.Contains(typ, "<") || strings.HasSuffix(typ, "_tagged") {
		return true
	}
	// 已登记布局的枚举（含泛型实例的规范化名 `Box_i64`）都是带载荷枚举
	// → 区域所有者，值为句柄。
	if _, ok := t.enumDecls[typ]; ok {
		return true
	}
	if owner, ok := t.regionOwners[typ]; ok {
		return owner
	}
	return false
}

// valueStructSize 值结构体的内联字节大小；ok=false 表示不满足当前层条件
// （非值结构体、含字符串/容器/固定数组等非纯标量字段）。
//
// 当前层只内联「全标量字段（可嵌套同层值结构体）」——ARC 字段需要
// retain/release 的字段级复制，留到下一层。
func (t *Translator) valueStructSize(typ string) (int64, bool) {
	if !t.valueInline || typ == "" {
		return 0, false
	}
	if t.valueSizeCache == nil {
		t.valueSizeCache = make(map[string]int64)
		t.valueSizeBad = make(map[string]bool)
	}
	if sz, ok := t.valueSizeCache[typ]; ok {
		return sz, true
	}
	if t.valueSizeBad[typ] {
		return 0, false
	}
	// 专用布局的类型不是内联本体：Option/错误元组的值是池对象指针，
	// 带载荷枚举是区域句柄。它们虽登记在 structFields（字段偏移查询用），
	// 但若参与 ValueSizes，数组/Map 会按本体宽度开槽并按字段复制，
	// 而运行期按指针存取 → 越界/错误释放（`[]Option<i64>` 字面量实测崩溃）。
	if strings.HasPrefix(typ, "Option_") || strings.HasPrefix(typ, "__tuple_") ||
		strings.HasSuffix(typ, "_tagged") {
		t.valueSizeBad[typ] = true
		return 0, false
	}
	fields, ok := t.structFields[typ]
	if !ok || t.isMoveStructNIR(typ) {
		t.valueSizeBad[typ] = true
		return 0, false
	}
	// 有用户析构/克隆的类型不能按字节内联复制：复制必须调用用户语义。
	if (t.structDropper != nil && t.structDropper(typ) != "") ||
		(t.structCloner != nil && t.structCloner(typ) != "") {
		t.valueSizeBad[typ] = true
		return 0, false
	}
	indices := t.structFieldIndices[typ]
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return indices[names[i]] < indices[names[j]] })
	// 先标记为坏（防自引用递归）；成功后再覆盖。
	t.valueSizeBad[typ] = true
	var size int64
	for _, name := range names {
		fs, ok := t.inlineFieldSize(fields[name])
		if !ok {
			return 0, false
		}
		size += fs
	}
	delete(t.valueSizeBad, typ)
	t.valueSizeCache[typ] = size
	return size, true
}

// multiRetSlotSize 多返回值 sret 缓冲中单个值的占用字节数：
// 内联值结构体取本体大小，其余按机器字槽（i128 16 字节，其余 8）。
func (t *Translator) multiRetSlotSize(nirType string) int64 {
	if sz, ok := t.valueStructSize(nirType); ok {
		return sz
	}
	return nir.SlotBytes(nirType)
}

// multiRetOffsets 按声明顺序累加各返回值的槽偏移。
func (t *Translator) multiRetOffsets(types []string) []int64 {
	offs := make([]int64, len(types))
	var off int64
	for i, typ := range types {
		offs[i] = off
		off += t.multiRetSlotSize(typ)
	}
	return offs
}

// multiRetBufferSize 多返回值 sret 缓冲总字节数。
func (t *Translator) multiRetBufferSize(types []string) int64 {
	var off int64
	for _, typ := range types {
		off += t.multiRetSlotSize(typ)
	}
	// 多留一个机器字：task.wait() 的多返回值解包会把任务结果的 err 字
	// （`__TaskResult_*` 的最后一个字段）也写进 sret 缓冲。缓冲按返回
	// 值个数分配时会少这一格，越界 8 字节——ARM64 上实测覆盖 main 保存的
	// x30，函数返回时跳到 0。多出的字对普通多返回值函数无害（只写不读）。
	return off + 8
}

// inlineFieldSize 字段在**内联布局**中的宽度。// 标量一律按机器字槽（8；i128 16）；嵌套值结构体递归；其余不支持本层内联。
func (t *Translator) inlineFieldSize(ft string) (int64, bool) {
	switch ft {
	case "i128", "u128":
		return 16, true
	case "i1", "bool", "i8", "u8", "i16", "u16", "i32", "u32", "i64", "u64", "f32", "f64", "isize", "usize":
		return 8, true
	case "string":
		return 8, true // ARC 指针：内联复制需 retain（在 inline copy 中处理）
	}
	if strings.HasPrefix(ft, "fn_") {
		return 8, true // 闭包对象：ARC retain/release
	}
	if _, ok := t.structFields[ft]; ok {
		return t.valueStructSize(ft)
	}
	return 0, false
}

// valueStructNeedsRelease 值结构体是否含需要 ARC 释放的字段（string/fn）。
// 内联布局只允许标量/string/fn/嵌套值结构体，因此该判定是递归可终止的。
func (t *Translator) valueStructNeedsRelease(typ string) bool {
	fields, ok := t.structFields[typ]
	if !ok {
		return false
	}
	for _, ft := range fields {
		if ft == "string" || strings.HasPrefix(ft, "fn_") {
			return true
		}
		if _, nested := t.structFields[ft]; nested && t.valueStructNeedsRelease(ft) {
			return true
		}
	}
	return false
}

// rootInlineVarSize 判断局部变量槽能否**直接存放纯值结构体本体**（P2b-2c）。
//
// 条件（全部满足才内联）：
//   - 纯值结构体且可内联（valueStructSize 成功，≤512B）；
//   - 语义层判定 OwnOnStack（不逃逸：不进容器、不传可变/非只读参数、
//     不被闭包捕获、不 move 出帧）；
//   - 非 move 类型（move 类型返回走所有权转移，不能返回帧槽地址）；
//   - 拥有型（NeedDrop）；借用/非拥有值继续用指针视图，避免误释放宿主字段。
//
// 非逃逸保证：变量读取得到的本体地址只在帧存活期内使用；容器写入走
// 内联复制、返回走既有深克隆，都不会把帧槽地址带出函数。
func (t *Translator) rootInlineVarSize(name *parser.Identifier, typ string) (int64, bool) {
	if !t.valueInline || name == nil || typ == "" {
		return 0, false
	}
	if t.isHandleType(typ) || t.isMoveStructNIR(typ) {
		return 0, false
	}
	if t.markers == nil {
		return 0, false
	}
	m := t.markers.Get(name.GetID())
	if m == nil || m.Ownership != semantic.OwnOnStack || !m.NeedDrop {
		return 0, false
	}
	sz, ok := t.valueStructSize(typ)
	if !ok || sz <= 0 || sz > 512 {
		return 0, false
	}
	return sz, true
}

// fieldStorageSize 字段在结构体本体中的实际宽度（内联值结构体取大小）。
func (t *Translator) fieldStorageSize(ft string) int64 {
	if sz, ok := t.valueStructSize(ft); ok {
		return sz
	}
	return nir.SlotBytes(ft)
}

func Translate(program *parser.Program, sourceFile string,
	onSpecialize func(fn *parser.FnStmt, typeParams map[string]string, sourceName string),
	isReadOnlyParam func(funcName string, index int) bool,
	isMutParam func(funcName string, index int) bool,
	isMutParamEscape func(funcName string, index int) bool,
	markers *semantic.MemoryMarkers,
	isFuncInherited func(funcName string) bool,
	returnOrigin func(funcName string) (semantic.ReturnKind, int, bool),
	stringReturnFresh func(funcName string) bool,
	inheritedReturnTypes map[string]*core.DropType,
	structDropper func(structName string) string,
	structCloner func(structName string) string,
	statesBackend bool,
	globals *semantic.GlobalEnv,
	opts ...TranslateOption) (*nir.Module, []string) {
	t := &Translator{
		statesBackend:         statesBackend,
		onSpecialize:          onSpecialize,
		isReadOnlyParam:       isReadOnlyParam,
		isMutParam:            isMutParam,
		isMutParamEscape:      isMutParamEscape,
		markers:               markers,
		varRegion:             make(map[string]bool),
		varRegionIDs:          make(map[string]int),
		freshEnumRegion:       -1,
		clonedChans:           make(map[string]bool),
		releasedChans:         make(map[string]bool),
		mutParamNames:         make(map[string]bool),
		arenaDescs:            make(map[string]arenaDesc),
		objectFnParams:        make(map[string]map[string]bool),
		arenaValDepth:         make(map[string]int),
		declOrders:            make(map[string]int),
		varMarkerCache:        make(map[string]*semantic.NodeMarker),
		stackVarNames:         make(map[string]bool),
		varMarkers:            make(map[string]*semantic.NodeMarker),
		arrayLens:             make(map[string]int64),
		retArenaDepth:         -2,
		isFuncInherited:       isFuncInherited,
		returnOrigin:          returnOrigin,
		stringReturnFresh:     stringReturnFresh,
		inheritedReturnTypes:  inheritedReturnTypes,
		structDropper:         structDropper,
		structCloner:          structCloner,
		module:                nir.NewModule(program.PackageName),
		builder:               nir.NewBuilder(),
		strings:               make(map[string]int),
		varTypes:              make(map[string]string),
		typeNames:             make(map[string]string),
		globalConstTypes:      make(map[string]string),
		globals:               globals,
		globalNIR:             make(map[*semantic.GlobalInfo]string),
		currentFile:           sourceFile,
		structFields:          make(map[string]map[string]string),
		structFieldIndices:    make(map[string]map[string]int),
		fnParamNames:          make(map[string][]string),
		fnSourceNames:         make(map[string]string),
		fnFiles:               make(map[string]string),
		fnPkgs:                make(map[string]string),
		fnParamSrcTypes:       make(map[string][]string),
		closureOwnedParams:    make(map[string]map[string]bool),
		closureBorrowParams:   make(map[string]bool),
		structLitTypeNames:    make(map[*parser.StructLit]string),
		loadedPkgs:            make(map[string]bool),
		ownStructs:            make(map[string]bool),
		structPkg:             make(map[string]string),
		loadedPkgNames:        make(map[string]bool),
		externFuncs:           make(map[string]bool),
		externTypeNames:       make(map[string]bool),
		externBytesParams:     make(map[string]map[int]bool),
		externCallbackParams:  make(map[string]map[int]bool),
		externOutParams:       make(map[string]map[int]bool),
		pkgAliasTargets:       make(map[string]string),
		pkgResolved:           make(map[string]*module.ResolvedPackage),
		pkgFiles:              make(map[string][]packageFileAST),
		genericFuncs:          make(map[string]*parser.FnStmt),
		genericStructs:        make(map[string]*parser.StructStmt),
		genericEnums:          make(map[string]*parser.EnumStmt),
		genericImpls:          make(map[string]*parser.ImplStmt),
		genericImplBlocks:     make(map[string][]*parser.ImplStmt),
		specializedFuncs:      make(map[string]bool),
		currentTypeParams:     make(map[string]string),
		errorTagIndex:         make(map[string]int),
		nextErrorIndex:        1, // 从 1 开始，0 保留给"无错误"
		interfaceDefs:         make(map[string][]parser.MethodSig),
		typeImplements:        make(map[string]map[string]bool),
		closureFuncs:          make(map[string]string),
		closureCaptures:       make(map[string][]string),
		closurePackResults:    make(map[string]string),
		closureWideResults:    make(map[string]bool),
		taskResultErrStructs:  make(map[string]bool),
		slotWideClosures:      make(map[string]bool),
		closureVarCaptures:    make(map[string]int),
		funcReturnCaptures:    make(map[string]int),
		funcPtrMapping:        make(map[string]string),
		funcPtrRetTypes:       make(map[string]string),
		delayedFuncDefs:       make(map[string]*parser.FnStmt),
		fnValueThunks:         make(map[string]string),
		varAliases:            make(map[string]string),
		varActualTypes:        make(map[string]string),
		varEnumNames:          make(map[string]string),
		matchBindings:         make(map[string]bool),
		heapMovedValueStructs: make(map[string]string),
		fnEnumReturns:         make(map[string]string),
		borrowedElemArr:       make(map[string]bool),
		safepointFuncs:        safepointReachable(program),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	// 语义层的析构/克隆表按 pkg.Type 登记；NIR 类型串是裸短名，
	// 回调前先还原包限定 key（跨包同名结构体必须区分）。
	if t.structDropper != nil {
		orig := t.structDropper
		t.structDropper = func(name string) string { return orig(t.structKeyOf(name)) }
	}
	if t.structCloner != nil {
		orig := t.structCloner
		t.structCloner = func(name string) string { return orig(t.structKeyOf(name)) }
	}

	// 主源文件路径（调试信息）
	t.module.File = sourceFile

	// 程序自身就是包（nsoar std 把包源文件当主程序翻译）：
	// 函数按 "pkg.Name" 注册，未限定调用/名字解析需要包前缀，否则回退 void
	if program.PackageName != "main" && program.PackageName != "" {
		t.currentPkg = program.PackageName
	}

	// 注册内置类型（D358：每个类型只有一个写法，不再有别名）
	t.typeNames["i8"] = "i8"
	t.typeNames["i16"] = "i16"
	t.typeNames["i32"] = "i32"
	t.typeNames["i64"] = "i64"
	t.typeNames["i128"] = "i128"
	t.typeNames["u8"] = "u8"
	t.typeNames["u16"] = "u16"
	t.typeNames["u32"] = "u32"
	t.typeNames["u64"] = "u64"
	t.typeNames["u128"] = "u128"
	t.typeNames["f32"] = "f32"
	t.typeNames["f64"] = "f64"
	t.typeNames["bool"] = "i1"
	t.typeNames["string"] = "string"
	t.typeNames["cstr"] = "cstr"

	// 内置类型自动实现 Display 接口（无需用户手写 impl）。
	builtinTypes := []string{
		"i8", "i16", "i32", "i64", "i128",
		"u8", "u16", "u32", "u64", "u128",
		"f32", "f64", "i1", "bool", "string",
	}
	for _, typeName := range builtinTypes {
		t.typeImplements[typeName] = map[string]bool{"Display": true}
	}

	// 注册内置类型的 toString 方法（自动生成）
	t.registerBuiltinToString()

	// 读取 nsoar.mod 获取模块名（优先使用已注入的加载器，保证与语义层一致）
	if t.pkgLoader != nil && t.pkgLoader.Mod() != nil {
		t.modName = t.pkgLoader.Mod().Name
	} else if modFile, err := module.FindModFileFromSource(sourceFile); err == nil {
		if mod, err := module.ParseModFile(modFile); err == nil {
			t.modName = mod.Name
		}
	}

	// 全局值必须先登记（包函数体在加载阶段翻译，会读取全局）
	t.registerGlobals()

	// 第零步：加载导入的包
	for _, imp := range program.Imports {
		visible := packageNameFromPath(imp.Path)
		if imp.Alias != nil {
			visible = imp.Alias.Value
		}
		t.loadPackage(imp.Path, visible, sourceFile)
	}

	// 第一遍：收集类型定义和函数签名
	for _, stmt := range program.Stmts {
		switch s := stmt.(type) {
		case *parser.StructStmt:
			// 检查是否是泛型结构体
			if len(s.TypeParams) > 0 {
				// 存储泛型结构体定义，不立即注册
				t.genericStructs[s.Name.Value] = s
			} else {
				// 非泛型结构体：直接注册
				t.typeNames[s.Name.Value] = s.Name.Value
				fields := make(map[string]string)
				fieldIndices := make(map[string]int)
				for i, f := range s.Fields {
					fieldType := "i64"
					if f.Type != nil {
						// 包限定字段类型（sync.Atomic）统一映射到包内短名，
						// 与包结构体注册表/方法解析（Atomic.Acquire）对齐。
						fieldType = t.qualifyTolerant(f.Type.Value)
					}
					fields[f.Name.Value] = fieldType
					fieldIndices[f.Name.Value] = i
				}
				t.structFields[s.Name.Value] = fields
				t.structFieldIndices[s.Name.Value] = fieldIndices
				t.ownStructs[s.Name.Value] = true
				t.structPkg[s.Name.Value] = t.methodPkg()
			}
		case *parser.EnumStmt:
			// 泛型枚举（D380）：登记为模板（genericEnums），不在此处用未替换的
			// T 直接建布局——使用处按具体类型实参单态化。
			if len(s.TypeParams) > 0 {
				base := s.Name.Value
				t.genericEnums[base] = s
				t.typeNames[base] = base
				for i, v := range s.Variants {
					_ = i
					_ = v
				}
				break
			}
			// 收集枚举类型名
			t.typeNames[s.Name.Value] = s.Name.Value
			// 收集枚举变体（存储为 字段名→索引 映射）
			variantIndices := make(map[string]int)
			for i, v := range s.Variants {
				variantIndices[v.Value] = i
			}
			t.structFieldIndices[s.Name.Value] = variantIndices
			// 带载荷的枚举（D331）：整体按「标签 + 载荷」结构体表示。
			// 布局：{ tag: i64, f0: T0, f1: T1, ... }，字段是所有变体载荷字段
			// 按「最大元数」取并集（各变体字段名在同一枚举内唯一即可）。
			t.registerEnumPayloadLayout(s)
		case *parser.ErrorStmt:
			// 收集错误类型名（与枚举类似）
			t.typeNames[s.Name.Value] = s.Name.Value
			// 收集错误标签（存储为 字段名→索引 映射）
			tagIndices := make(map[string]int)
			for i, tag := range s.Tags {
				tagIndices[tag.Value] = i
			}
			t.structFieldIndices[s.Name.Value] = tagIndices
		case *parser.TypeAliasStmt:
			// 收集类型别名
			t.typeNames[s.Name.Value] = s.Target.Value
		case *parser.ExternTypeStmt:
			// 不透明外部句柄：NIR 类型名就是 C 类型名（如 FILE）。
			if s.Name != nil && s.Name.Value != "" {
				t.typeNames[s.Name.Value] = s.Name.Value
				t.externTypeNames[s.Name.Value] = true
			}
		case *parser.InterfaceStmt:
			// 收集接口定义
			t.interfaceDefs[s.Name.Value] = s.Methods
		}
	}

	// 第一遍收尾：结构体字段类型归一化。枚举/类型别名可能在结构体之后声明，
	// 因此不能边收集边映射（nirTypeOfSource 依赖完整的类型表）。
	for _, fields := range t.structFields {
		for name, ft := range fields {
			fields[name] = t.nirTypeOfSource(ft)
		}
	}

	// 第二遍：收集函数签名
	for _, stmt := range program.Stmts {
		switch s := stmt.(type) {
		case *parser.FnStmt:
			// extern 声明：符号名就是声明名，**不做包限定**（文档 01_语法/20_extern.md §2）。
			if s.IsExtern {
				t.registerExternFunction(s)
				continue
			}
			// 非 main 包的函数需要包限定名（如 fmt.Println）；
			// 本文件私有名（小写开头）再加文件哈希——同一个包内不同 .nsr
			// 文件各自编译成独立目标文件，同名私有函数必须区分，否则
			// 链接期 duplicate symbol（D243：arena.nsr 与 sched.nsr 的
			// panicMsg 等，在启用预编译 .ll 后暴露）。
			if program.PackageName != "main" && program.PackageName != "" {
				qualifiedName := program.PackageName + "." + s.Name.Value
				if core.IsFilePrivateName(s.Name.Value) && sourceFile != "" {
					qualifiedName = core.FilePrivateQualifiedName(
						program.PackageName, sourceFile, s.Name.Value)
				}
				origName := s.Name.Value
				s.Name = &parser.Identifier{Value: qualifiedName}
				t.registerFunction(s)
				// 注意：不恢复泛型函数的名称，因为 genericFuncs 存储的是指针
				if len(s.TypeParams) == 0 {
					s.Name = &parser.Identifier{Value: origName}
				}
			} else {
				t.registerFunction(s)
			}
		case *parser.ImplStmt:
			// 注册接口实现
			if s.Interface != nil && s.StructName != nil {
				typeName := s.StructName.Value
				ifaceName := s.Interface.Value
				if t.typeImplements[typeName] == nil {
					t.typeImplements[typeName] = make(map[string]bool)
				}
				for _, key := range interfaceNameAliases(ifaceName) {
					t.typeImplements[typeName][key] = true
				}
			}

			// 泛型 impl：方法在调用点单态化时注册（规范 generics.md §3.3/§5）
			if len(s.TypeParams) > 0 || strings.Contains(s.StructName.Value, "<") {
				baseName, _ := parseGenericName(s.StructName.Value)
				t.genericImpls[baseName] = s
				t.genericImplBlocks[baseName] = append(t.genericImplBlocks[baseName], s)
				continue
			}

			// 注册 impl 块中的方法（全名：NIR 类型名.方法）
			structName := s.StructName.Value
			baseName, _ := parseGenericName(structName)
			for _, method := range s.Methods {
				fullName := t.methodPkg() + "." + baseName + "." + method.Name.Value
				origName := method.Name.Value
				method.Name = &parser.Identifier{Value: fullName}
				// 修正接收者类型：self → 实际结构体类型
				origRecvType := ""
				if method.Receiver != nil && method.Receiver.TypeName != nil && method.Receiver.TypeName.Value == "self" {
					origRecvType = method.Receiver.TypeName.Value
					method.Receiver.TypeName = &parser.Identifier{Value: structName}
				}
				t.registerFunction(method)
				method.Name = &parser.Identifier{Value: origName}
				// 恢复接收者类型
				if origRecvType != "" && method.Receiver != nil && method.Receiver.TypeName != nil {
					method.Receiver.TypeName = &parser.Identifier{Value: origRecvType}
				}
			}
			// 如果是泛型 impl 块，存储定义（使用基础名称）
			if len(s.TypeParams) > 0 {
				t.genericImpls[baseName] = s
				t.genericImplBlocks[baseName] = append(t.genericImplBlocks[baseName], s)
			}
		}
	}

	// 第三遍：翻译函数体
	for _, stmt := range program.Stmts {
		switch s := stmt.(type) {
		case *parser.FnStmt:
			// extern 声明没有函数体（translateFunction 会直接返回），
			// 且不能进入包限定路径（符号名即声明名）。
			if s.IsExtern {
				continue
			}
			// 非 main 包的函数需要包限定名；文件私有名加文件哈希（同上）
			if program.PackageName != "main" && program.PackageName != "" {
				qualifiedName := program.PackageName + "." + s.Name.Value
				if core.IsFilePrivateName(s.Name.Value) && sourceFile != "" {
					qualifiedName = core.FilePrivateQualifiedName(
						program.PackageName, sourceFile, s.Name.Value)
				}
				origName := s.Name.Value
				s.Name = &parser.Identifier{Value: qualifiedName}
				t.translateFunction(s)
				s.Name = &parser.Identifier{Value: origName}
			} else {
				t.translateFunction(s)
			}
		case *parser.ImplStmt:
			// 泛型 impl：方法在单态化时翻译
			if len(s.TypeParams) > 0 || strings.Contains(s.StructName.Value, "<") {
				continue
			}
			// 翻译 impl 块中的方法（全名：pkg.Type.method）
			for _, method := range s.Methods {
				fullName := t.methodPkg() + "." + s.StructName.Value + "." + method.Name.Value
				origName := method.Name.Value
				method.Name = &parser.Identifier{Value: fullName}
				// 修正接收者类型：self → 实际结构体类型
				origRecvType := ""
				if method.Receiver != nil && method.Receiver.TypeName != nil && method.Receiver.TypeName.Value == "self" {
					origRecvType = method.Receiver.TypeName.Value
					method.Receiver.TypeName = &parser.Identifier{Value: s.StructName.Value}
				}
				t.translateFunction(method)
				method.Name = &parser.Identifier{Value: origName}
				// 恢复接收者类型
				if origRecvType != "" && method.Receiver != nil && method.Receiver.TypeName != nil {
					method.Receiver.TypeName = &parser.Identifier{Value: origRecvType}
				}
			}
		}
	}

	// 全局初始化函数（常量物化 + 变量初始化表达式）
	t.buildGlobalInitFunctions()

	// 生成错误标签字符串映射函数（有错误标签，或有处理器需要 error 字符串）
	if len(t.errorTagIndex) > 0 || t.usesErrorString {
		t.generateErrorToString()
	}

	// P2b-2：导出可内联值结构体大小表（lower/codegen 的布局唯一来源）。
	if t.valueInline {
		t.module.ValueInline = true
		sizes := make(map[string]int64, len(t.structFields))
		layouts := make(map[string][]string)
		for name := range t.structFields {
			if sz, ok := t.valueStructSize(name); ok {
				sizes[name] = sz
				fields := t.structFields[name]
				indices := t.structFieldIndices[name]
				ordered := make([]string, 0, len(fields))
				for fn := range fields {
					ordered = append(ordered, fn)
				}
				sort.Slice(ordered, func(i, j int) bool { return indices[ordered[i]] < indices[ordered[j]] })
				ftypes := make([]string, len(ordered))
				for i, fn := range ordered {
					ftypes[i] = fields[fn]
				}
				layouts[name] = ftypes
			}
		}
		t.module.ValueSizes = sizes
		t.module.StructLayouts = layouts
	}

	return t.module, t.errors
}

// isRegionPrimitiveLink 判断 linkname 符号是否是 arena 的 region 管理原语。
//
// 这些函数**实现**作用域区域机制，自身不能再走用户级的隐式作用域记账：
// 否则 `nsoar_region_mark` 的函数入口 mark 会调用它自己，进程启动即无限
// 递归（栈溢出）。抑制它们的 ScopeBegin/ScopeEnd 不影响其内部逻辑——
// 原语只操作 mark 栈与元数据，不分配 arena 用户对象。
func isRegionPrimitiveLink(name string) bool {
	switch name {
	case "nsoar_region_mark",
		"nsoar_region_release",
		"nsoar_region_transfer",
		"nsoar_region_compact",
		"nsoar_region_ptr_to_handle",
		"nsoar_arena_rewind":
		return true
	}
	return false
}
