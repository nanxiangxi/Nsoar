package parser

import "Nsoar/core"

// ============================================================================
// AST 节点定义 — 纯语法结构，带 NodeID 用于关联分析结果
// ============================================================================

// NodeID 类型别名
type NodeID = core.NodeID

// SourcePos 类型别名
type SourcePos = core.SourcePos

// --- 基础接口 ---

// Node 所有 AST 节点的基础接口
type Node interface {
	GetID() NodeID
	GetPos() SourcePos
}

// Stmt 语句节点
type Stmt interface {
	Node
	stmtNode()
}

// Expr 表达式节点
type Expr interface {
	Node
	exprNode()
}

// nodeBase 所有节点的公共基础字段
type nodeBase struct {
	ID  NodeID
	Pos SourcePos
}

func (n nodeBase) GetID() NodeID     { return n.ID }
func (n nodeBase) GetPos() SourcePos { return n.Pos }

// --- 程序根节点 ---

// Program 程序根节点
type Program struct {
	nodeBase
	PackageName string
	Imports     []*ImportStmt
	Stmts       []Stmt
}

// --- 语句节点 ---

// ImportStmt 导入语句
type ImportStmt struct {
	nodeBase
	Path  string      // 导入路径，如 "fmt"
	Alias *Identifier // 可选别名
}

// PackageStmt 包声明
type PackageStmt struct {
	nodeBase
	Name string
}

// ValStmt 值声明语句
type ValStmt struct {
	nodeBase
	Names  []*Identifier
	Types  []*Identifier // 可选类型标注（字符串形式）
	Values []Expr
	IsMut  bool
	// IsThreadLocal 包级 thread_local 声明：变量按线程隔离（TLS）。
	// 只能出现在包级，必须 mut，类型不得有堆所有者语义（规范 19_unsafe.md §5.5）。
	IsThreadLocal bool
	// ThreadLocalABIName 非空时：thread_local_as("符号") 的显式链接符号名。
	// 用于让 C 代码以固定 extern 名读写该线程局部变量（迁移期共享状态，
	// 规范 19_unsafe.md §5.5.1）。只允许标准库使用。
	ThreadLocalABIName string
	// MultiRetTypes 非空：多值解包 `val a, b := f()`。值为被调函数的
	// 返回类型（源码类型名，与 Names 一一对应），由语义层回填。
	MultiRetTypes []string
	// IsExtern 外部全局变量声明（文档 01_语法/20_extern.md §9）：
	// `extern val stdout ptr` / `extern mut errno i64` —— 由 C 定义，
	// 无初始化器，声明名即链接符号名。读写须在 unsafe 块内。
	IsExtern bool
	// EmbedPattern 非空表示 `embed("pat") val X := T` 编译期文件嵌入
	// （文档 01_语法/21_embed.md）：初始化器为空，内容是文件字节；
	// 语义层读文件并按 Types 决定结果形态（string / []u8 / []T）。
	EmbedPattern string
}

// FnStmt 函数声明
type FnStmt struct {
	nodeBase
	Name        *Identifier
	Receiver    *Receiver    // impl 方法的接收者
	TypeParams  []*TypeParam // 泛型类型参数列表 <T: Display, U>
	Params      []Param
	ReturnTypes []*Identifier // 返回类型列表（支持多返回值）
	ErrorType   Expr          // 错误类型（!XXX 或 !(A | B) 语法）
	Body        *BlockStmt
	IsIntrinsic bool
	// IsExtern 外部函数声明（文档 01_语法/20_extern.md）：
	// `extern fn strlen(s ptr) : int64` —— 无函数体，声明名即链接符号名。
	// 与 IsIntrinsic 互斥（intrinsic 是标准库的内部运行时入口）。
	IsExtern bool
	// LinkName 非空：把本函数的链接符号名固定为该字符串（文档 20_extern.md §6.1）。
	// 用于「Nsoar 实现、但编译器生成的 IR 按既有 ABI 名调用」的运行时函数。
	LinkName string
}

// Receiver 函数接收者（impl 方法）
type Receiver struct {
	Name     *Identifier
	TypeName *Identifier
	IsMut    bool
}

// Param 函数参数
//
// IsMut 表示**可变借用**参数（`fn f(mut xs []int)`，D309）：
//   - 被调函数可以修改它（push / 整体重新赋值 / 字段赋值）；
//   - 但**所有权仍在调用方**——调用后源变量照常可用，不按移动处理。
//
// 与既有两个概念的对照：
//   - `fn self mut Method()`：同样的「借用 + 可修改」，只是作用在接收者上；
//   - 普通参数（无 mut）：函数体内不修改 → 只读借用；修改 → **移动**。
//
// 加 mut 的意义正是把「修改」从「必须移动」里拆出来。
type Param struct {
	Name  *Identifier
	Type  *Identifier
	IsMut bool
	// IsTake 参数为**消耗性**（`take f FILE`）：仅用于 extern fn 声明——
	// 调用方把该实参的所有权交出去（与「普通参数在变更时移动」同义），
	// 调用后原变量不可再用。默认（无 take）对 extern fn 为**借用**：
	// 调用后源变量仍可用。见 docs/语言文档/01_语法/20_extern.md。
	IsTake bool
	// IsOut 参数为**出参**（`out db sqlite3`）：仅用于 extern fn 声明——
	// C 侧是 `sqlite3**`（指向一个指针槽），C 往那个地址写一个句柄。
	// 调用点：把实参变量（`extern type` 或标量/`cstr`）的**槽地址**传过去，
	// 调用后从槽里读出值并回填给变量（`db = <从槽里读出>`）。
	// 文档 20_extern.md §15。
	IsOut bool
}

// TypeParam 泛型类型参数（支持约束）
// <T: Display, U>
type TypeParam struct {
	Name       *Identifier // 类型参数名（如 T）
	Constraint *Identifier // 约束接口名（如 Display），可选
}

// StructStmt 结构体声明
type StructStmt struct {
	nodeBase
	Name       *Identifier
	TypeParams []*TypeParam // 泛型类型参数列表 <T: Display, U>
	Fields     []StructFieldDef
	// IsExtern 该结构体是 `extern struct NAME { ... }`：**C 布局结构体**
	// （文档 20_extern.md §16）。字段限 8 字节槽标量 / extern type /
	// 嵌套 extern struct → 布局与 C 一致、可跨 extern 边界（按指针传）。
	IsExtern bool
}

// StructFieldDef 结构体字段定义
type StructFieldDef struct {
	Name *Identifier
	Type *Identifier
}

// ImplStmt impl 块
type ImplStmt struct {
	nodeBase
	StructName *Identifier
	Interface  *Identifier  // 实现的接口名（可选），如 impl int : Display
	TypeParams []*TypeParam // 泛型类型参数列表 <T: Display, U>
	Methods    []*FnStmt
}

// TypeAliasStmt 类型别名声明
type TypeAliasStmt struct {
	nodeBase
	Name   *Identifier // 别名名称
	Target *Identifier // 目标类型
}

// ExternTypeStmt 不透明外部句柄声明（`extern type NAME`，FFI 边界类型）。
//
// 它是一个 **C 侧类型**（如 FILE、sqlite3）：Nsoar 侧只持有句柄本身，
// 不解引用、不算术、不转整数；只能比较相等、传回 extern fn、存进
// 字段/容器。名字即 C 类型名（与 extern fn 一致，不做包限定改名）。
type ExternTypeStmt struct {
	nodeBase
	Name *Identifier // C 侧类型名
}

// InterfaceStmt 接口声明
type InterfaceStmt struct {
	nodeBase
	Name    *Identifier // 接口名称
	Methods []MethodSig // 方法签名列表
}

// MethodSig 方法签名（接口中的方法声明）
type MethodSig struct {
	Name       *Identifier
	Params     []Param
	ReturnType *Identifier // 返回类型（可选）
}

// EnumStmt 枚举声明
//
// 变体可以**携带载荷**（D331）：
//
//	enum Shape
//	{
//	    Circle(radius int)      // 带载荷
//	    Empty                   // 不带载荷
//	}
//
// 带载荷的枚举是「标签 + 载荷」结构体，不带载荷的仍是纯标签 i64。
type EnumStmt struct {
	nodeBase
	Name     *Identifier   // 枚举名称
	Variants []*Identifier // 变体列表（仅名称，兼容既有代码）
	// Decls 变体完整声明（含载荷），与 Variants 一一对应且同序。
	// Variants 保留是为了不改动既有遍历代码；新代码应读 Decls。
	Decls []*EnumVariantDecl
	// TypeParams 泛型类型参数（D380）：`enum Tree<T> { Leaf(v T) Node(l Tree<T>, r Tree<T>) }`。
	// 非空表示泛型枚举，需在每次使用处以具体类型实参单态化。
	TypeParams []*TypeParam
}

// EnumVariantDecl 枚举变体声明（名称 + 可选载荷字段）
type EnumVariantDecl struct {
	Name *Identifier
	// Fields 非空表示该变体携带载荷：`Circle(radius int, label string)`。
	// 字段写法与结构体字段一致（名称 + 空格分隔的类型）。
	Fields []StructFieldDef
}

// HasPayload 变体是否携带载荷
func (v *EnumVariantDecl) HasPayload() bool {
	return v != nil && len(v.Fields) > 0
}

// ErrorStmt 错误类型声明
type ErrorStmt struct {
	nodeBase
	Name *Identifier   // 错误类型名称
	Tags []*Identifier // 错误标签列表
}

// IfStmt if 语句 / if 表达式
type IfStmt struct {
	nodeBase
	Condition   Expr
	Consequence *BlockStmt
	Alternative Stmt // *BlockStmt 或 *IfStmt
	// ValueType 由语义分析回填（仅值位置）：各分支顶层 y> 的统一类型。
	//  translator 据此声明结果槽——分支内声明的局部变量（`val mut out []Node<M> = []`
	//  + `y> out`）在翻译阶段已不在作用域里，按 AST 重新推断会得到 void/nil，
	//  于是结果槽被声明成 i64（match 的 ValueType 回填同理，见 D333）。
	ValueType *core.Type
}

// MatchStmt match 语句（枚举匹配）
type MatchStmt struct {
	nodeBase
	Subject  Expr        // 匹配表达式
	Cases    []MatchCase // 匹配分支
	Wildcard *BlockStmt  // 通配分支 _ => { }
	// WildcardShorthand 表示通配分支写成 `_ => 表达式`（无块简写）。
	WildcardShorthand bool
	// Exhaustive 由语义分析回填：无通配分支时是否已覆盖枚举全部变体
	// （用于返回值完整性分析：穷尽 match 的每个分支都 r> 即保证函数返回）
	Exhaustive bool
	// ValueType 由语义分析回填（仅值位置）：分支 y> 的统一类型。
	// 翻译器据此声明结果槽；分支内局部变量的类型只在语义作用域内可见，
	// 翻译阶段按 AST 重新推断会得到错误类型。
	ValueType *core.Type
}

// MatchCase match 分支
type MatchCase struct {
	Pattern Expr       // 匹配模式（如 Direction.Up）
	Body    *BlockStmt // 分支体
	// Shorthand 表示分支写成 `模式 => 表达式`（无块简写）。
	// Body 是合成的 `{ y> 表达式 }`，仅用于值位置；语句位置报错。
	Shorthand bool
	// Bindings 载荷绑定变量（D331）：`Shape.Circle(r, n) => { ... }` 时
	// r/n 是分支体内可见的局部变量，与变体声明的载荷字段一一对应。
	// 名为 "_" 的槽表示该位置不绑定。空表示模式没写实参列表。
	Bindings []*Identifier
	// HasBindingArgs 模式写了实参列表 `Variant(...)`（哪怕全是占位符）。
	// 用于区分 `Variant` 与 `Variant()` 两种写法。
	HasBindingArgs bool
}

// ForStmt for 循环
type ForStmt struct {
	nodeBase
	// 标准三段式 for
	Init      Stmt
	Condition Expr
	Update    Stmt
	// for-in 形式
	IndexVar *Identifier // for i, x in expr 的索引变量（可空）
	IterVar  *Identifier
	IterExpr Expr
	Body     *BlockStmt
}

// ReturnStmt return 语句
type ReturnStmt struct {
	nodeBase
	Values []Expr
}

// BreakStmt break 语句
type BreakStmt struct {
	nodeBase
}

// ContinueStmt continue 语句
type ContinueStmt struct {
	nodeBase
}

// DeferStmt defer 语句（函数退出时执行）
type DeferStmt struct {
	nodeBase
	Expr Expr // 延迟执行的表达式
}

// BlockStmt 代码块
type BlockStmt struct {
	nodeBase
	Stmts []Stmt
}

// ExprStmt 表达式语句
type ExprStmt struct {
	nodeBase
	Expr Expr
}

// UnsafeStmt unsafe 词法块（文档 01_语法/19_unsafe.md §3）：
// 只放宽块内指针解引用/指针算术/内存原语检查，不改变所有权语义。
// 翻译期零成本（与普通词法块一致）。
type UnsafeStmt struct {
	nodeBase
	Body *BlockStmt
}

// --- 表达式节点 ---

// Identifier 标识符
type Identifier struct {
	nodeBase
	Value string
}

// IntLit 整数字面量
type IntLit struct {
	nodeBase
	Value int64
	// BigValue 超出 int64 范围的整数字面量的**原始十进制串**（D377）。
	// 空串表示 Value 有效；非空时 Value 无意义，由翻译器按目标类型
	// （i128/u128）解析。字面量的类型由上下文决定（`val x i128 = <大数>`），
	// 所以这里只保留文本，不做无上下文的解析。
	BigValue string
}

// FloatLit 浮点数字面量
type FloatLit struct {
	nodeBase
	Value float64
}

// StringLit 字符串字面量
type StringLit struct {
	nodeBase
	Value string
}

// BoolLit 布尔字面量
type BoolLit struct {
	nodeBase
	Value bool
}

// NilLit nil 字面量
type NilLit struct {
	nodeBase
}

// InfixExpr 中缀表达式 (a + b, a == b, a.b)
type InfixExpr struct {
	nodeBase
	Left     Expr
	Operator string
	Right    Expr
}

// PrefixExpr 前缀表达式 (!a, -a)
type PrefixExpr struct {
	nodeBase
	Operator string
	Right    Expr
}

// CallExpr 函数调用
type CallExpr struct {
	nodeBase
	Func     Expr
	Args     []Expr
	TypeArgs []string // 调用处显式类型实参（`identity<int>(...)`），由语义层归一化时填写
	// MultiReturns 由语义层回填：多返回值调用的各位置源码类型名。
	// 与 !E 组合时同样填写，供翻译器区分 sret + 错误索引 ABI。
	MultiReturns []string
	// MultiError 由语义层回填：该多返回值调用同时声明了错误组。
	MultiError bool
	// ResolvedFunc 由语义层回填：方法调用解析到的**包限定**目标名
	// （`pkg.Type.method`）。跨包同名类型的方法必须靠它区分；
	// NIR 翻译优先使用，避免仅凭裸类型名再次解析到别的包。
	ResolvedFunc string
}

// ClosureExpr 闭包/lambda 表达式
// 形式: fn(x int) : int { r> x * 2 }
// 形式: fn(x) { r> x * 2 }（省略类型）
type ClosureExpr struct {
	nodeBase
	Params      []Param
	ReturnTypes []*Identifier
	Body        *BlockStmt
}

// IndexExpr 索引表达式 (arr[i])
type IndexExpr struct {
	nodeBase
	Left  Expr
	Index Expr
}

// SliceExpr 切片表达式 (arr[lo:hi])
type SliceExpr struct {
	nodeBase
	Left Expr
	Low  Expr
	High Expr
}

// CastExpr 类型转换: float(x) / int(f)（数值类型之间）
type CastExpr struct {
	nodeBase
	Target *Identifier // 目标类型名（如 float / int）
	Value  Expr        // 被转换的表达式
}

// ArrayLit 数组字面量
type ArrayLit struct {
	nodeBase
	Elems    []Expr
	TypeHint *Identifier // 空数组的元素类型提示: []int{} / []string{}
}

// MapLit Map 字面量
type MapLit struct {
	nodeBase
	Keys []Expr
	Vals []Expr
}

// StructLit 结构体字面量
type StructLit struct {
	nodeBase
	Name   *Identifier
	Fields map[string]Expr
}

// YieldExpr y> 表达式（用于 if 表达式产出值）
type YieldExpr struct {
	nodeBase
	Value Expr
}

// SpawnExpr 派生并发任务：spawn call_expr → Task<T>
type SpawnExpr struct {
	nodeBase
	Call Expr
}

// SuspendExpr 挂起标记：expr!（值/类型不变，语义层据此检查挂起点）
type SuspendExpr struct {
	nodeBase
	Value Expr
}

// ScopeExpr 结构化并发作用域：scope { ... } / try_scope { ... }
type ScopeExpr struct {
	nodeBase
	Body  *BlockStmt
	IsTry bool
	// ValueType try_scope 块值的源码类型名，由语义层在块作用域内回填
	// （块值通过 `y>` 或最后表达式产出；并发规范 §2.6）。
	ValueType string
}

// ErrorHandlerExpr !> 错误处理表达式
// 形式1: expr !> { handler_block }
// 形式2: expr !> （传播形态）
type ErrorHandlerExpr struct {
	nodeBase
	Expr    Expr // 可能失败的表达式
	Handler Expr // 处理逻辑（BlockExpr，可选）
}

// ErrorTagExpr Name::Tag 错误值表达式
// 例如: AppError::InvalidInput
type ErrorTagExpr struct {
	nodeBase
	GroupName *Identifier // 错误组名（如 AppError）
	TagName   *Identifier // 标签名（如 InvalidInput）
}

// BlockExpr 块表达式（将 BlockStmt 包装为表达式）
type BlockExpr struct {
	nodeBase
	Block *BlockStmt
}

// UnionTypeExpr 联合类型表达式（A | B）
type UnionTypeExpr struct {
	nodeBase
	Types []*Identifier // 联合的类型列表
}

// SwitchStmt switch 语句
type SwitchStmt struct {
	nodeBase
	Subject Expr          // switch 的表达式（可为 nil，表示 switch true）
	Cases   []*CaseClause // case 子句列表
	Default *BlockStmt    // default 子句（可选）
}

// CaseClause case 子句
type CaseClause struct {
	nodeBase
	Values []Expr     // case 值列表（支持 case 1, 2:）
	Body   *BlockStmt // case 分支体
}

// SelectStmt select 多路通道等待（v2）
// 语法：
//
//	select {
//	    case msg := ch.recv():
//	        ...
//	    default:
//	        ...
//	}
//
// 每个分支绑定 chan.recv() 的结果（Option<T>）；任一通道就绪即执行对应分支，
// 多个就绪时按源码顺序取第一个；所有通道都未就绪且有 default 时执行 default，
// 否则挂起等待。
type SelectStmt struct {
	nodeBase
	Arms    []*SelectArm // case 分支
	Default *BlockStmt   // default 分支（可选）
}

// SelectArm select 的 case 分支
type SelectArm struct {
	nodeBase
	Var  *Identifier // 绑定变量（Option<T>）；send 分支为 nil
	Chan Expr        // 通道表达式（Chan<T>）
	// SendValue 非 nil：send 分支 `case ch.send(v): {...}`。
	// 值为懒求值（真正选中该分支后才求值/发送），接收分支为 nil。
	SendValue Expr
	Body      *BlockStmt // 分支体
	OptTyp    string     // 语义阶段回填：Option<T> 的 NIR 类型名
}

// AssignExpr 赋值表达式（a = b, a := b）
type AssignExpr struct {
	nodeBase
	Left     Expr
	Operator string // "=" 或 ":="
	Right    Expr
}

// ============================================================================
// 接口实现声明 — 让编译器验证所有节点都正确实现了接口
// ============================================================================

// 语句节点
func (*ImportStmt) stmtNode()    {}
func (*PackageStmt) stmtNode()   {}
func (*ValStmt) stmtNode()       {}
func (*FnStmt) stmtNode()        {}
func (*StructStmt) stmtNode()    {}
func (*EnumStmt) stmtNode()      {}
func (*ErrorStmt) stmtNode()     {}
func (*ImplStmt) stmtNode()      {}
func (*TypeAliasStmt) stmtNode()   {}
func (*ExternTypeStmt) stmtNode()  {}
func (*DeferStmt) stmtNode()     {}
func (*InterfaceStmt) stmtNode() {}
func (*IfStmt) stmtNode()        {}
func (*MatchStmt) stmtNode()     {}
func (*ForStmt) stmtNode()       {}
func (*ReturnStmt) stmtNode()    {}
func (*BreakStmt) stmtNode()     {}
func (*ContinueStmt) stmtNode()  {}
func (*BlockStmt) stmtNode()     {}
func (*UnsafeStmt) stmtNode()    {}
func (*ExprStmt) stmtNode()      {}
func (*SwitchStmt) stmtNode()    {}
func (*SwitchStmt) exprNode()    {}
func (*SelectStmt) stmtNode()    {}

// 表达式节点
func (*Identifier) exprNode()       {}
func (*IntLit) exprNode()           {}
func (*FloatLit) exprNode()         {}
func (*StringLit) exprNode()        {}
func (*BoolLit) exprNode()          {}
func (*NilLit) exprNode()           {}
func (*InfixExpr) exprNode()        {}
func (*PrefixExpr) exprNode()       {}
func (*CallExpr) exprNode()         {}
func (*ClosureExpr) exprNode()      {}
func (*IndexExpr) exprNode()        {}
func (*SliceExpr) exprNode()        {}
func (*CastExpr) exprNode()         {}
func (*ArrayLit) exprNode()         {}
func (*MapLit) exprNode()           {}
func (*StructLit) exprNode()        {}
func (*YieldExpr) exprNode()        {}
func (*SpawnExpr) exprNode()        {}
func (*SuspendExpr) exprNode()      {}
func (*ScopeExpr) exprNode()        {}
func (*AssignExpr) exprNode()       {}
func (*ErrorHandlerExpr) exprNode() {}
func (*BlockExpr) exprNode()        {}
func (*UnionTypeExpr) exprNode()    {}
func (*ErrorTagExpr) exprNode()     {}

// IfStmt 同时实现 Stmt 和 Expr（if 表达式）
func (*IfStmt) exprNode() {}

// MatchStmt 同时实现 Stmt 和 Expr（match 表达式）
func (*MatchStmt) exprNode() {}
