package nir

import (
	"fmt"

	"Nsoar/core"
)

// ============================================================================
// NIR Value 系统
// ============================================================================

// VirtualRegister 虚拟寄存器（SSA 临时值）
type VirtualRegister struct {
	ID  int
	typ string
}

func (vr *VirtualRegister) String() string { return fmt.Sprintf("%%v%d", vr.ID) }

// ConstInt 整数常量
type ConstInt struct {
	Val int64
	// BigVal 超出 int64 的 128 位常量（D377）：十进制原始文本，空=用 Val。
	// LLVM 的 i128 常量直接接受十进制字面量，所以保留文本即可。
	BigVal string
}

func (c *ConstInt) String() string {
	if c.BigVal != "" {
		return c.BigVal
	}
	return fmt.Sprintf("%d", c.Val)
}

// ConstFloat 浮点常量
type ConstFloat struct{ Val float64 }

// String 调试/日志表示。用 %g 保留量级（`%f` 会把 1e-7 显示成 0.000000，
// 排查浮点问题时会被误导）；IR 发射不经过这里，见 codegen.llvmFPLit。
func (c *ConstFloat) String() string { return fmt.Sprintf("%g", c.Val) }

// ConstBool 布尔常量
type ConstBool struct{ Val bool }

func (c *ConstBool) String() string {
	if c.Val {
		return "true"
	}
	return "false"
}

// ConstString 字符串常量
type ConstString struct {
	Val string
	ID  int
}

func (c *ConstString) String() string { return fmt.Sprintf("@.str.%d", c.ID) }

// ConstCString 原始 C 字符串常量（只读指针，不经过 nsoar_string_new 堆分配）
// 用于向运行时函数传递只读描述串等元数据
type ConstCString struct{ Val string }

func (c *ConstCString) String() string { return fmt.Sprintf("c%q", c.Val) }

// ConstDesc 结构化析构/克隆描述（§8 D2）。
//
// 只承载编译期元数据：clone/map 等运行时 intrinsic 的 desc 实参由它携带
// 结构树，lower 直接转换，不再解析描述串。不进入 LLVM 发射。
type ConstDesc struct{ Type *core.DropType }

func (c *ConstDesc) String() string { return "desc" }

// VarRef 变量引用
type VarRef struct {
	Name string
	typ  string
}

func (v *VarRef) String() string { return fmt.Sprintf("%%%s", v.Name) }

// FunctionRef 函数引用（函数指针）
type FunctionRef struct{ Name string }

func (f *FunctionRef) String() string { return fmt.Sprintf("@%s", f.Name) }

// NewVR 创建虚拟寄存器
func NewVR(id int) *VirtualRegister { return &VirtualRegister{ID: id} }
