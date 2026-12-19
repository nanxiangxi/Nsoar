package core

import (
	"strconv"
	"strings"
)

// ============================================================================
// 统一类型系统 — Nsoar 编译器全局唯一的类型表示
// 所有阶段（Semantic / NIR / Codegen）共用此类型，消除层层转换
// ============================================================================

// TypeKind 类型种类
type TypeKind int

const (
	// 原始类型
	TypeI8 TypeKind = iota
	TypeI16
	TypeI32
	TypeI64
	TypeI128
	TypeU8
	TypeU16
	TypeU32
	TypeU64
	TypeU128
	TypeF32
	TypeF64
	TypeBool
	TypeString
	TypeVoid
	TypeNever // 不可到达类型（如无限循环）
	TypePtr   // 裸指针：ElemType 有效（ptr<T>；裸 `ptr` 等价 ptr<u8>）

	// 复合类型（通过 Type 的子字段区分）
	TypeArray  // 数组/切片：ElemType 有效；FixedLen > 0 表示定长数组
	TypeMap    // Map：KeyType + ValueType 有效
	TypeStruct // 结构体：Name + Fields 有效
	TypeEnum   // 枚举：Name + Variants 有效
	TypeFunc   // 函数：ReturnType + ParamTypes 有效
	TypeTask   // 任务句柄：ElemType 有效（Task<T>）
	TypeChan   // 通道句柄：ElemType 有效（Chan<T>）
	TypeShared // 只读共享值：ElemType 有效（Shared<T>）

	// TypeExtern 不透明外部句柄（`extern type NAME`，FFI 边界类型）。
	// 值是一个机器字（C 的指针宽度），由 C 侧提供；Nsoar 侧**不可解引用、
	// 不可算术、不可转整数**——只能持有、比较相等、传回 extern fn、
	// 存进字段/容器。Name 是 C 侧类型名（如 FILE / sqlite3），参与类型
	// 身份（不同类型的句柄不能互换）。
	TypeExtern

	// TypeCStr C 侧裸 `char*`（NUL 终止的字节串）——**FFI 回程类型**。
	// 用于 `extern fn getenv(name string) : cstr` 这类「C 返回字符串」的
	// 声明：值是一个 i8*，Nsoar 侧只能 (a) 与 nil 比较、(b) 用 `.toString()`
	// 复制成 Nsoar string（strlen + 复制一次）、(c) 原样传回 extern fn。
	// 它**不可解引用、不可算术**；生命周期是借用（只在当次调用/表达式有效），
	// 要留住就必须 `.toString()`。
	TypeCStr
)

// Type 统一类型表示
// 设计原则：Semantic 是唯一的"类型翻译官"，Parser 存字符串，NIR/Codegen 消费 Type
type Type struct {
	Kind     TypeKind
	Name     string // 结构体名 / 枚举名 / 函数名（复合类型时使用）
	ElemType *Type  // 数组元素类型
	// FixedLen > 0：定长数组 [N]T（值类型）。0 表示动态切片 []T（移动类型）。
	FixedLen   int
	KeyType    *Type         // Map 键类型
	ValueType  *Type         // Map 值类型
	Fields     []StructField // 结构体字段
	Variants   []EnumVariant // 枚举变体
	ReturnType *Type         // 函数返回类型
	ParamTypes []*Type       // 函数参数类型
	// MultiReturns 非空表示该函数值声明了多个返回值（此时 ReturnType 为 void，
	// 调用使用 sret ABI）。仅闭包/函数值类型会用到。
	MultiReturns []*Type
	HeapBody     bool // 结构体本体恒为堆分配（内建 Option<T>；见 NewOptionType）
	// CStruct 该结构体是 `extern struct NAME { ... }`（C 布局结构体，
	// 文档 20_extern.md §16）。字段被限为 8 字节槽标量 / `extern type` /
	// 嵌套 `extern struct`，因此它的内存布局天然与 C 结构体一致
	// （无 padding 差异）。可跨 extern 边界（按**指针**传：C 的 `X*`）。
	CStruct bool
	// Pkg 声明该类型的包名（跨包同名类型的 desc 表 key 必须区分，
	// 否则 `parser.Case` 与用户 `Case` 共用同一个 @N 索引 → 释放错描述）。
	Pkg string
}

// EnumVariant 枚举变体
type EnumVariant struct {
	Name  string // 变体名称
	Index int    // 变体索引（从 0 开始）
	// Fields 非空表示该变体携带载荷（D331）。
	// 载荷在运行期与标签一起放在同一个堆块里；空表示纯标签变体。
	Fields []StructField
}

// HasPayload 变体是否携带载荷
func (v EnumVariant) HasPayload() bool { return len(v.Fields) > 0 }

// EnumHasPayload 该枚举是否有任一变体携带载荷。
// 有载荷的枚举整体按「标签 + 载荷」表示（所有变体统一），
// 因此存储/传参/克隆/释放都走结构体路径。
func (t *Type) EnumHasPayload() bool {
	if t == nil || t.Kind != TypeEnum {
		return false
	}
	for _, v := range t.Variants {
		if v.HasPayload() {
			return true
		}
	}
	return false
}

// EnumVariantByName 按名字查变体
func (t *Type) EnumVariantByName(name string) (EnumVariant, bool) {
	if t == nil || t.Kind != TypeEnum {
		return EnumVariant{}, false
	}
	for _, v := range t.Variants {
		if v.Name == name {
			return v, true
		}
	}
	return EnumVariant{}, false
}

// StructField 结构体字段
type StructField struct {
	Name        string
	Type        *Type
	ExportLevel ExportLevel
	Index       int // 字段索引（用于 GEP）
}

// ExportLevel 导出级别
type ExportLevel int

const (
	ExportNone    ExportLevel = iota // 全小写：私有
	ExportPackage                    // 首字母大写：本包共享
	ExportAll                        // 全大写：全局导出
)

// ============================================================================
// 预定义原始类型（全局单例，避免重复分配）
// ============================================================================

var (
	I8Type     = &Type{Kind: TypeI8}
	I16Type    = &Type{Kind: TypeI16}
	I32Type    = &Type{Kind: TypeI32}
	I64Type    = &Type{Kind: TypeI64}
	I128Type   = &Type{Kind: TypeI128}
	U8Type     = &Type{Kind: TypeU8}
	U16Type    = &Type{Kind: TypeU16}
	U32Type    = &Type{Kind: TypeU32}
	U64Type    = &Type{Kind: TypeU64}
	U128Type   = &Type{Kind: TypeU128}
	F32Type    = &Type{Kind: TypeF32}
	F64Type    = &Type{Kind: TypeF64}
	BoolType   = &Type{Kind: TypeBool}
	StringType = &Type{Kind: TypeString}
	VoidType   = &Type{Kind: TypeVoid}
	NeverType  = &Type{Kind: TypeNever}
	PtrType    = &Type{Kind: TypePtr}
	CStrType   = &Type{Kind: TypeCStr}
)

// ============================================================================
// 类型构造函数
// ============================================================================

// NewArrayType 创建动态数组/切片类型
func NewArrayType(elem *Type) *Type {
	return &Type{Kind: TypeArray, ElemType: elem}
}

// NewFixedArrayType 创建定长数组类型 [n]elem（值语义，n >= 0）
func NewFixedArrayType(n int, elem *Type) *Type {
	return &Type{Kind: TypeArray, ElemType: elem, FixedLen: n}
}

// IsFixedArray 判断是否为定长数组 [N]T
func (t *Type) IsFixedArray() bool {
	return t != nil && t.Kind == TypeArray && t.FixedLen > 0
}

// ParseFixedArrayType 解析类型串前缀 [N]（N 为正整数）。
// 成功返回长度与剩余元素类型串；`[]T` 返回 ok=false。
func ParseFixedArrayType(name string) (n int, elem string, ok bool) {
	if len(name) < 4 || name[0] != '[' {
		return 0, "", false
	}
	closeIdx := strings.IndexByte(name, ']')
	if closeIdx <= 1 {
		return 0, "", false
	}
	inner := name[1:closeIdx]
	v, err := strconv.Atoi(inner)
	if err != nil || v <= 0 {
		return 0, "", false
	}
	rest := name[closeIdx+1:]
	if rest == "" {
		return 0, "", false
	}
	return v, rest, true
}

// NewMapType 创建 Map 类型
func NewMapType(key, val *Type) *Type {
	return &Type{Kind: TypeMap, KeyType: key, ValueType: val}
}

// NewStructType 创建结构体类型
func NewStructType(name string, fields []StructField) *Type {
	return &Type{Kind: TypeStruct, Name: name, Fields: fields}
}

// NewEnumType 创建枚举类型
func NewEnumType(name string, variants []EnumVariant) *Type {
	return &Type{Kind: TypeEnum, Name: name, Variants: variants}
}

// NewFuncType 创建函数类型
func NewFuncType(params []*Type, ret *Type) *Type {
	return &Type{Kind: TypeFunc, ParamTypes: params, ReturnType: ret}
}

// NewTaskType 创建 Task<T> 类型
func NewTaskType(elem *Type) *Type {
	return &Type{Kind: TypeTask, ElemType: elem}
}

// NewChanType 创建 Chan<T> 类型
func NewChanType(elem *Type) *Type {
	return &Type{Kind: TypeChan, ElemType: elem}
}

// NewSharedType 创建 Shared<T> 类型
func NewSharedType(elem *Type) *Type {
	return &Type{Kind: TypeShared, ElemType: elem}
}

// NewPtrType 创建裸指针类型 ptr<T>。elem 为 nil 表示裸 `ptr`（按字节指针
// 处理，等价 ptr<u8>，但保留"未指定元素类型"以维持源码写法往返一致）。
// 裸指针是位拷贝的值类型：不参与 move/drop，仅携带解引用时的元素类型。
func NewPtrType(elem *Type) *Type {
	return &Type{Kind: TypePtr, ElemType: elem}
}

// NewExternType 创建不透明外部句柄类型（`extern type NAME`）。
// name 是 C 侧类型名（如 FILE / sqlite3），参与类型身份。
func NewExternType(name string) *Type {
	return &Type{Kind: TypeExtern, Name: name}
}

// IsExternType 判断是否为不透明外部句柄类型。
func (t *Type) IsExternType() bool {
	return t != nil && t.Kind == TypeExtern
}

// PtrElem 返回裸指针的元素类型（裸 `ptr` 视为按字节的 u8）。
func (t *Type) PtrElem() *Type {
	if t == nil || t.Kind != TypePtr {
		return nil
	}
	if t.ElemType == nil {
		return U8Type
	}
	return t.ElemType
}

// OptionTypeName 返回 Option<T> 的实例化结构体名（与 NIR 类型串一致）
func OptionTypeName(elem *Type) string {
	if elem == nil {
		return "Option_i64"
	}
	switch elem.Kind {
	case TypeI8, TypeI16, TypeI32, TypeI64, TypeI128,
		TypeU8, TypeU16, TypeU32, TypeU64, TypeU128:
		return "Option_i64"
	case TypeF32, TypeF64:
		return "Option_f64"
	case TypeBool:
		return "Option_i1"
	case TypeString:
		return "Option_string"
	case TypeStruct:
		return "Option_" + elem.Name
	case TypeEnum:
		// 泛型枚举作 Option 元素（D381）：`Option<Box<i64>>` 必须保留元素名，
		// 否则退化到 default 的 Option_i64 → recv/Some 的元素类型丢失、
		// 后续 match 报「枚举 '' 未定义」。用与结构体一致的 "Option_"+Name。
		return "Option_" + elem.Name
	case TypeNever:
		// Option.None 的占位类型（D303）：元素类型由上下文决定。
		// 必须与 Option_i64 区分开，否则占位值会被当成真·Option<int>。
		return "Option_never"
	default:
		return "Option_i64"
	}
}

// NewOptionType 创建 Option<T> 结构体类型：{ ok bool, value T }
func NewOptionType(elem *Type) *Type {
	if elem == nil {
		elem = I64Type
	}
	t := NewStructType(OptionTypeName(elem), []StructField{
		{Name: "ok", Type: BoolType, Index: 0},
		{Name: "value", Type: elem, Index: 1},
	})
	// 内建 Option 由运行时 calloc 返回（chan.recv），本体归接收方所有：
	// 作用域结束必须整体释放，不能当栈本体处理（否则每次 recv 泄漏 16B）。
	t.HeapBody = true
	return t
}

// ============================================================================
// 类型操作方法
// ============================================================================

// IsInteger 是否为整数类型
func (t *Type) IsInteger() bool {
	return t.Kind >= TypeI8 && t.Kind <= TypeU128
}

// IsFloat 是否为浮点类型
func (t *Type) IsFloat() bool {
	return t.Kind == TypeF32 || t.Kind == TypeF64
}

// IsNumeric 是否为数值类型（整数或浮点）
func (t *Type) IsNumeric() bool {
	return t.IsInteger() || t.IsFloat()
}

// IsSigned 是否为有符号整数
func (t *Type) IsSigned() bool {
	return t.Kind >= TypeI8 && t.Kind <= TypeI128
}

// SlotBytes 返回该类型在**容器槽 / 结构体字段 / 帧槽**中占用的字节数。
//
// 这是全编译器唯一的「槽宽」事实来源（D378）。历史上这些位置一律硬编码
// 8 字节（`elemSize=8`、`FieldIndex*8`、帧槽 `add(..., 8)`），导致 128 位
// 整数进入容器/结构体/帧槽后**静默截断成低 64 位**——不是报错，是算错。
//
// **值模型约定：一切值按「机器字槽」存放。**
//   - 窄于等于机器字的类型（i8…i64 / u8…u64 / f32 / f64 / bool / 所有句柄）
//     一律占**一个** 8 字节字槽。窄整数在 NIR 里本就按 i64 存放，容器元素
//     与结构体字段也沿用同一约定——不为 i8 做 1 字节紧凑布局，那会让
//     整个运行时/NIR 的元素宽度不再统一，收益远小于风险。
//   - 宽于机器字的类型（i128 / u128）占**两个**字槽（16 字节），
//     即「跨字槽」，读写需两字搬运。
//
// 因此槽宽只有两档：8（一字）与 16（两字）。复合类型（结构体/枚举/定长
// 数组）在本函数按「指针或不定长」返回 8，其真实布局由调用方按字段递归。
func (t *Type) SlotBytes() int64 {
	if t == nil {
		return 8
	}
	switch t.Kind {
	case TypeI128, TypeU128:
		return 16
	}
	return 8
}

// IsWideSlot 是否为「跨字槽」类型（占用超过一个机器字的槽）。
// 目前只有 128 位整数；容器/结构体/帧槽需要为它做多字布局。
func (t *Type) IsWideSlot() bool {
	return t.SlotBytes() > 8
}

// String 返回类型的可读字符串表示
func (t *Type) String() string {
	if t == nil {
		return "<nil>"
	}
	switch t.Kind {
	case TypeI8:
		return "i8"
	case TypeI16:
		return "i16"
	case TypeI32:
		return "i32"
	case TypeI64:
		return "i64"
	case TypeI128:
		return "i128"
	case TypeU8:
		return "u8"
	case TypeU16:
		return "u16"
	case TypeU32:
		return "u32"
	case TypeU64:
		return "u64"
	case TypeU128:
		return "u128"
	case TypeF32:
		return "f32"
	case TypeF64:
		return "f64"
	case TypeBool:
		return "bool"
	case TypeString:
		return "string"
	case TypeVoid:
		return "void"
	case TypeNever:
		return "!"
	case TypePtr:
		if t.ElemType == nil {
			return "ptr"
		}
		return "ptr<" + t.ElemType.String() + ">"
	case TypeArray:
		if t.FixedLen > 0 {
			return "[" + strconv.Itoa(t.FixedLen) + "]" + t.ElemType.String()
		}
		return "[" + t.ElemType.String() + "]"
	case TypeMap:
		return "{" + t.KeyType.String() + ": " + t.ValueType.String() + "}"
	case TypeStruct:
		return "struct " + t.Name
	case TypeEnum:
		return "enum " + t.Name
	case TypeTask:
		return "Task<" + t.ElemType.String() + ">"
	case TypeChan:
		return "Chan<" + t.ElemType.String() + ">"
	case TypeShared:
		return "Shared<" + t.ElemType.String() + ">"
	case TypeExtern:
		return "extern " + t.Name
	case TypeCStr:
		return "cstr"
	case TypeFunc:
		params := ""
		for i, p := range t.ParamTypes {
			if i > 0 {
				params += ", "
			}
			params += p.String()
		}
		ret := "void"
		if len(t.MultiReturns) > 0 {
			parts := make([]string, len(t.MultiReturns))
			for i, r := range t.MultiReturns {
				parts[i] = r.String()
			}
			ret = "(" + strings.Join(parts, ", ") + ")"
		} else if t.ReturnType != nil {
			ret = t.ReturnType.String()
		}
		return "fn(" + params + "): " + ret
	default:
		return "<unknown>"
	}
}

// Equals 类型相等性判断
// sameTypeNameTolerant 比较两个类型名，容忍「包前缀有无」的差异（D380）。
// 仅当短名（去掉包前缀与泛型实参前缀）完全相同、且包前缀相同或一方为空时
// 相等。用于跨包泛型枚举/结构体的实例名比较（推断退化可能不带包前缀）。
func sameTypeNameTolerant(a, b string) bool {
	if a == b {
		return true
	}
	// 拆 基础名（含泛型实参）与包前缀：`lib.Tree<i64>` → pkg=lib, rest=Tree<i64>
	split := func(s string) (string, string) {
		// 只看基础名里的包前缀（泛型实参里的点号不在此列：取首个 '<' 前的最后一段）
		head := s
		if i := strings.IndexByte(head, '<'); i >= 0 {
			head = head[:i]
		}
		if i := strings.LastIndexByte(head, '.'); i >= 0 {
			pkg := head[:i]
			// rest 保留原 s 去掉 pkg. 前缀（含泛型实参部分）
			return pkg, s[i+1:]
		}
		return "", s
	}
	pa, ra := split(a)
	pb, rb := split(b)
	if ra != rb {
		return false
	}
	return pa == "" || pb == "" || pa == pb
}

func (t *Type) Equals(other *Type) bool {
	if t == nil || other == nil {
		return t == other
	}
	if t.Kind != other.Kind {
		return false
	}
	switch t.Kind {
	case TypeArray:
		return t.FixedLen == other.FixedLen && t.ElemType.Equals(other.ElemType)
	case TypeMap:
		return t.KeyType.Equals(other.KeyType) && t.ValueType.Equals(other.ValueType)
	case TypeStruct:
		return t.Name == other.Name || sameTypeNameTolerant(t.Name, other.Name)
	case TypeEnum:
		// 枚举类型之间互不兼容：同名才算同一类型（枚举规范 §6.2）。
		// 泛型枚举跨包（D380）：实例名可能一侧带包前缀（`lib.Tree<i64>`）一侧
		// 不带（`Tree<i64>`）——包前缀是位置相关的修饰，短名相同且包前缀相同
		// 或一方缺省时视为同一类型（否则跨包递归泛型解构的类型比较失败）。
		return t.Name == other.Name || sameTypeNameTolerant(t.Name, other.Name)
	case TypeTask, TypeChan, TypeShared:
		return t.ElemType.Equals(other.ElemType)
	case TypeExtern:
		// 不透明外部句柄按名字比较（FILE 与 sqlite3 是不同类型）。
		return t.Name == other.Name
	case TypePtr:
		// ptr<T> 的元素类型参与类型身份（ptr<int> 与 ptr<string> 是不同类型）；
		// 裸 `ptr` 与 `ptr<u8>` 视为同一类型。
		if t.ElemType == nil && other.ElemType == nil {
			return true
		}
		return t.PtrElem().Equals(other.PtrElem())
	case TypeFunc:
		if len(t.ParamTypes) != len(other.ParamTypes) {
			return false
		}
		for i := range t.ParamTypes {
			if !t.ParamTypes[i].Equals(other.ParamTypes[i]) {
				return false
			}
		}
		if len(t.MultiReturns) != len(other.MultiReturns) {
			return false
		}
		for i := range t.MultiReturns {
			if !t.MultiReturns[i].Equals(other.MultiReturns[i]) {
				return false
			}
		}
		if len(t.MultiReturns) > 0 {
			return true
		}
		return t.ReturnType.Equals(other.ReturnType)
	default:
		return true // 原始类型按 Kind 相等即可
	}
}

// ============================================================================
// 目标平台字长（D313）
//
// `isize` / `usize` 是**平台字长整数**（Rust 的 isize/usize 同义）：
// 64 位目标上是 64 位，32 位目标上是 32 位。用途是「与指针等宽的整数」——
// 指针运算、内存大小、数组下标上限这些场景，写 `int64` 在 32 位平台上会
// 多占一倍宽度且与 ptrToInt/intToPtr 的宽度不匹配。
//
// 为什么 `int` 不跟着变：`int` 恒为 64 位是已定稿的设计（类型系统 §2），
// 1195 个符合性用例 + 12 个标准库包 + 运行时 1.5 万行都基于它。改成平台相关
// 是破坏性变更，且 32 位目标目前连平台桩/sysroot 都没有，改了无法验证。
// 所以按 Rust 的做法：`int`/`int64` 恒定，另给平台字长类型。
//
// 实现为**编译期别名**：编译开始时由 cmd/build 按目标平台设一次，
// ResolveTypeName 据此返回 int64/int32 的具体类型。零运行时开销。
// ============================================================================

// TargetWordBits 目标平台的指针宽度（32 或 64）。默认 64。
var TargetWordBits = 64

// SetTargetWordBits 由构建流程按目标平台设置（`arm` 目标为 32，其余为 64）。
func SetTargetWordBits(bits int) {
	if bits != 32 {
		bits = 64
	}
	TargetWordBits = bits
}

// ResolveTypeName 将类型名称字符串解析为 Type（用于内置类型快速查找）
// LegacyTypeAlias 返回该名字是否是 D358 之前的类型别名（int/int64/uint8/float64/byte/char 等）。
// 语义层用它给出「已移除，请改用 i64/u8/f64」的明确诊断——否则旧名会被当成
// 用户自定义类型继续处理，报出「未实现约束接口 Display」这类指错方向的错误。
func LegacyTypeAlias(name string) (replacement string, ok bool) {
	switch name {
	case "int", "int64":
		return "i64", true
	case "int8":
		return "i8", true
	case "int16":
		return "i16", true
	case "int32":
		return "i32", true
	case "int128":
		return "i128", true
	case "uint", "uint64":
		return "u64", true
	case "uint8", "byte", "char":
		return "u8", true
	case "uint16":
		return "u16", true
	case "uint32":
		return "u32", true
	case "uint128":
		return "u128", true
	case "float", "float64":
		return "f64", true
	case "float32":
		return "f32", true
	}
	return "", false
}

// ResolveTypeName 解析内建类型名（D358：每个类型只有一个写法）。
//
// 历史别名 int/int64/uint8/float64/byte/char 等**已全部移除**：同一类型有两种
// 写法会让人误以为有差别，也让错误信息、文档、自举代码各写一套。现在只有
// i8…i128 / u8…u128 / f32 / f64，外加平台字长的 isize/usize。
func ResolveTypeName(name string) *Type {
	switch name {
	case "i8":
		return I8Type
	case "i16":
		return I16Type
	case "i32":
		return I32Type
	case "i64":
		return I64Type
	case "i128":
		return I128Type
	case "isize":
		// 平台字长有符号整数（D313）
		if TargetWordBits == 32 {
			return I32Type
		}
		return I64Type
	case "u8":
		return U8Type
	case "u16":
		return U16Type
	case "u32":
		return U32Type
	case "u64":
		return U64Type
	case "u128":
		return U128Type
	case "usize":
		// 平台字长无符号整数（D313）
		if TargetWordBits == 32 {
			return U32Type
		}
		return U64Type
	case "f32":
		return F32Type
	case "f64":
		return F64Type
	case "bool":
		return BoolType
	case "string":
		return StringType
	case "cstr":
		return CStrType
	case "void":
		return VoidType
	case "ptr":
		return PtrType
	default:
		return nil // 非内置类型，需要从符号表查找
	}
}

// ============================================================================
// 释放方式（DropKind）
//
// 这是语义层 → 注入器 → 降级 → codegen 全程传递的**单一协议**：
// 语义层按类型判定写进标记，codegen 按它选释放入口。
// 用具名常量而不是裸字符串——散落在四个包里的 "array"/"map"/... 一旦
// 拼错就是「静默不释放」（泄漏）或「按错方式释放」（堆损坏），
// 而字符串拼写错误编译器发现不了。
// ============================================================================

const (
	// DropNone 不自动释放（标量、纯标签枚举、函数值等）。
	DropNone = ""
	// DropArray 动态切片 []T：释放元素与本体。
	DropArray = "array"
	// DropMap Map：释放键值与桶，再释放本体。
	DropMap = "map"
	// DropStruct 结构体本体（含带载荷枚举）：按描述串深释放。
	DropStruct = "struct"
	// DropStack 本体不在堆上（栈/arena 帧）：只释放字段，不 free 本体。
	// 由注入器在确定分配方式后覆盖写入。
	DropStack = "stack"
	// DropChan 通道句柄：引用计数递减。
	DropChan = "chan"
	// DropShared Shared<T>：原子引用计数递减。
	DropShared = "shared"
	// DropString 字符串：ARC 引用计数递减。
	DropString = "string"
	// DropFunc 函数值/闭包：ARC 引用计数递减。
	DropFunc = "fn"
)

// ============================================================================
// 移动类型推导（05_内存管理/README.md §2.3 + MAL §6.1）
//
// MAL §6.1 权威判据：**句柄只用于「区域所有者」**。判据只有一个——
// **该类型是否可能包含区域外内容**（递归定义，即历史文档里的「堆内容」）。
// 区域所有者类型 = 移动类型：赋值/传参/返回转移所有权。
//
// 规范：数组、Map、含这类字段的结构体、Task<T>、Chan<T>、Shared<T>、
// 带载荷枚举都是区域所有者。标量、string（ARC 值）、定长数组、
// 纯标量结构体都是**值类型**：赋值即复制，不转移源所有权。
//
// 结构体必须**递归看字段**：
//
//	struct Point { x i64, y i64 }   → 值类型（16 字节，与 i128 同构）
//	struct Box   { xs []int64 }     → 区域所有者（含容器字段）
//	struct Wrap  { p Point }        → 值类型（字段都是值类型）
//
// 这样用户不需要思考「这个结构体要不要 clone」——没有区域外内容就没有
// 所有权可转移，编译器直接推导。
//
// **递归保护**：`struct Node { next []Node }` 这类自引用结构在 Type 里表现为
// 字段类型的指针链（`*Type`），理论上会无限递归。用 seen 集合按类型名+
// 层级剪枝：见过的名字直接返回「值类型」（自引用本身不引入区域外内容；
// 真正引入区域外内容的是 `[]Node` 这类容器，那个分支在结构体判断之前
// 就返回 true）。
// ============================================================================

// IsRegionOwner 判断类型是否为**区域所有者**（MAL §6.1 的权威判据）。
//
// 区域所有者 = 移动类型：占句柄，赋值/传参/返回转移所有权。
// 这是全编译器唯一的判据来源——语义层、NIR 侧都以此为权威定义，
// 各自的本地包装只做「信息不全时的保守近似」，语义不得分叉。
//
// seen 是递归保护集合（按「包名 + 结构体名」去重）；传 nil 表示新建。
func IsRegionOwner(t *Type, seen map[string]bool) bool {
	if t == nil {
		return false
	}
	// 定长数组 [N]T 是值类型：赋值/传参/返回复制，不转移源所有权。
	if t.IsFixedArray() {
		return false
	}
	switch t.Kind {
	case TypeArray, TypeMap, TypeTask, TypeChan, TypeShared:
		return true
	case TypeEnum:
		// 带载荷枚举本体在区域外：赋值/传参/存容器都转移所有权。
		// 纯标签枚举是标量 i64，按值复制。
		return t.EnumHasPayload()
	case TypeStruct:
		// **泛型实例化结构体一律是区域所有者**（15_generics.md §8：
		// 「泛型结构体与普通结构体一样是移动类型，赋值/传参转移所有权」）。
		//
		// 不能只按字段递归判定：`Box<i64> { value T }` 实例化后 `value` 是
		// 标量，递归会得出「值类型」的结论，与规范冲突。后果是
		// `val b := a` 不转移所有权、`a` 的本体仍留在栈上，而 `b` 经实参
		// 逃逸后按堆释放 → free 栈地址（实测
		// `generics/34_generic_struct_move` 的 ASan bad-free）。
		//
		// 实例化名形如 `Box<i64>`（含 '<'）；模板本身在翻译期已被特化，
		// 这里只需认名字。
		if strings.Contains(t.Name, "<") {
			return true
		}
		// 按名字去重，避免自引用结构无限递归（见上方说明）。
		if seen == nil {
			seen = make(map[string]bool)
		}
		key := t.Pkg + "\x00" + t.Name
		if seen[key] {
			return false
		}
		seen[key] = true
		defer delete(seen, key)
		for _, f := range t.Fields {
			if IsRegionOwner(f.Type, seen) {
				return true
			}
		}
		return false
	}
	return false
}

// IsLinearType 判断类型在**内部所有权核心**中是否必须满足线性约束
// （唯一所有者、恰好一次消费；编译器负责隐式 move/copy，不暴露给用户）。
//
// 与 IsRegionOwner 的区别：
//   - IsRegionOwner 回答「赋值/传参是否转移所有权」（MAL 资源判据）；
//   - IsLinearType 额外包含「持有 Linear 字段的定长数组 / 纯值结构体」，
//     以及 Shared<T> 的例外：Shared 是显式共享句柄，复制即共享，不属于线性。
//
// string 是 ARC 值；闭包/函数值是 ARC；标量/指针可复制——都不是线性。
func IsLinearType(t *Type, seen map[string]bool) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case TypeArray:
		if t.FixedLen > 0 {
			// 定长数组是值类型：只有元素线性时整体才需要按线性规则管理。
			return IsLinearType(t.ElemType, seen)
		}
		return true
	case TypeMap, TypeTask, TypeChan:
		return true
	case TypeShared, TypeString, TypeFunc, TypePtr:
		return false
	case TypeEnum:
		return t.EnumHasPayload()
	case TypeStruct:
		if strings.Contains(t.Name, "<") {
			return true
		}
		if seen == nil {
			seen = make(map[string]bool)
		}
		key := t.Pkg + "\x00" + t.Name
		if seen[key] {
			return true // 自引用结构体：保守按线性（它必然持有资源链）
		}
		seen[key] = true
		defer delete(seen, key)
		for _, f := range t.Fields {
			if IsLinearType(f.Type, seen) {
				return true
			}
		}
		return false
	}
	return false
}

// UsesHandle 判断该类型在运行时表示中是否**占句柄**（MAL §6.1）。
//
// 这是「区域所有者」的布局视角：区域所有者类型（[]T / map / 含堆字段的
// struct / Task<T> / 带载荷枚举）在槽位里存的是**句柄**（一个机器字），
// 对象本体在 region 的连续段里。值类型内联，不占句柄。
//
// 与 IsRegionOwner 的区别：语义完全相同，只是视角不同——
//   - IsRegionOwner 回答「赋值/传参是否转移所有权」（所有权视角）；
//   - UsesHandle      回答「槽里存的是不是句柄」（布局视角）。
//
// 两者必须永远同真同假（MAL §6.1 单一判据的推论），因此 UsesHandle 直接
// 委托，不允许独立实现。
func UsesHandle(t *Type) bool {
	return IsRegionOwner(t, nil)
}

// IsValueStruct 结构体是否是**纯值类型**（所有字段都是值类型）。
//
// 供需要区分「可按值传参」与「必须 move」的地方使用（如常量求值、
// 代码生成选择拷贝还是转移）。
func (t *Type) IsValueStruct() bool {
	return t != nil && t.Kind == TypeStruct && !IsRegionOwner(t, nil)
}
