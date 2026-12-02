// Package constexpr 实现 Nsoar 编译期常量表达式求值。
//
// 仅依赖 core 与 parser，供语义层（类型检查/循环检测）和翻译器（常量物化）
// 共用，避免 import cycle。
package constexpr

import (
	"Nsoar/core"
	"Nsoar/parser"
	"fmt"
	"strings"
)

// Kind 常量值的种类。
type Kind int

const (
	KindInt Kind = iota
	KindFloat
	KindBool
	KindString
	KindArray
	KindMap
	KindStruct
)

// FieldValue 结构体常量字段（按声明顺序）。
type FieldValue struct {
	Name  string
	Value Value
}

// Value 一个带类型的编译期常量值。
type Value struct {
	Kind Kind
	Type *core.Type

	Int   int64   // KindInt：按 Type 的位宽/符号解释
	// Big 超出 int64 范围的整数字面量原始十进制串（D377）：
	// 128 位常量（如 i128 全局常量）装不进 int64，用该字段保真传递，
	// 空表示用 Int。否则全局 128 位常量会静默丢值成 0。
	Big   string
	Float float64 // KindFloat
	Bool  bool    // KindBool
	Str   string  // KindString

	Elems  []Value      // KindArray
	Keys   []Value      // KindMap（字符串键）
	Vals   []Value      // KindMap
	Name   string       // KindStruct：结构体类型名
	Fields []FieldValue // KindStruct：按声明顺序
}

// Error 常量表达式诊断（带源码位置）。
type Error struct {
	Pos core.SourcePos
	Msg string
}

// EvalConstant 区分「不是常量表达式」（isConst=false，不是错误）与
// 「常量表达式本身非法」（isConst=true 且 err != nil）。
// 语义层只应报告后者：前者是普通运行时表达式，按常规类型检查处理。
func EvalConstant(e parser.Expr, env Env) (v Value, isConst bool, err error) {
	v, err = Eval(e, env)
	if err == nil {
		return v, true, nil
	}
	if ce, ok := err.(*Error); ok && strings.Contains(ce.Msg, "不是编译期常量") {
		return Value{}, false, nil
	}
	return Value{}, true, err
}

func (e *Error) Error() string { return e.Msg }

// Errorf 构造带位置的诊断。
func Errorf(pos core.SourcePos, format string, args ...interface{}) error {
	return &Error{Pos: pos, Msg: fmt.Sprintf(format, args...)}
}

// Env 常量求值所需的符号环境（由语义层实现）。
type Env interface {
	// LookupConst 查找当前作用域可见的常量。
	// found=false 表示名字不是常量（可能是变量/函数/未定义）。
	LookupConst(name string) (Value, bool, error)
	// LookupQualifiedConst 查找 pkg.Name 形式的常量。
	LookupQualifiedConst(pkg, name string) (Value, bool, error)
	// ResolveType 解析类型名（用于转换、复合字面量、空数组提示）。
	ResolveType(name string) *core.Type
}

// Pos 取表达式位置（nil 安全）。
func Pos(e parser.Expr) core.SourcePos {
	if e == nil {
		return core.SourcePos{}
	}
	return e.GetPos()
}
