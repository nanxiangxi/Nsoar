package core

import "fmt"

// ============================================================================
// 统一诊断系统
// 所有阶段（Lexer / Parser / Semantic / NIR）共用此诊断格式
// ============================================================================

// Severity 诊断严重级别
type Severity int

const (
	SevError   Severity = iota // 编译错误，必须修复
	SevWarning                 // 警告，不阻止编译但建议修复
	SevInfo                    // 信息提示
	SevHint                    // 优化建议
)

// Diagnostic 单条诊断信息
type Diagnostic struct {
	Severity Severity
	Pos      SourcePos
	Message  string
}

// String 返回可读的诊断字符串
func (d Diagnostic) String() string {
	prefix := ""
	switch d.Severity {
	case SevError:
		prefix = "错误"
	case SevWarning:
		prefix = "警告"
	case SevInfo:
		prefix = "信息"
	case SevHint:
		prefix = "提示"
	}
	return fmt.Sprintf("%s: %s %s", prefix, d.Pos.String(), d.Message)
}

// Diagnostics 诊断结果集合
type Diagnostics struct {
	items []Diagnostic
}

// NewDiagnostics 创建空的诊断集合
func NewDiagnostics() *Diagnostics {
	return &Diagnostics{}
}

// Error 添加错误
func (d *Diagnostics) Error(pos SourcePos, format string, args ...interface{}) {
	d.items = append(d.items, Diagnostic{
		Severity: SevError,
		Pos:      pos,
		Message:  fmt.Sprintf(format, args...),
	})
}

// HasErrors 是否有错误
func (d *Diagnostics) HasErrors() bool {
	for _, item := range d.items {
		if item.Severity == SevError {
			return true
		}
	}
	return false
}

// Errors 获取所有错误
func (d *Diagnostics) Errors() []Diagnostic {
	var result []Diagnostic
	for _, item := range d.items {
		if item.Severity == SevError {
			result = append(result, item)
		}
	}
	return result
}

// All 获取所有诊断
func (d *Diagnostics) All() []Diagnostic {
	return d.items
}

// Count 获取诊断数量
func (d *Diagnostics) Count() int {
	return len(d.items)
}

// Merge 合并另一个诊断集合
func (d *Diagnostics) Merge(other *Diagnostics) {
	if other != nil {
		d.items = append(d.items, other.items...)
	}
}
