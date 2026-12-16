package cli

import (
	"errors"
	"fmt"
)

// 退出码约定（docs/语言文档/08_工具链/README.md）
const (
	ExitGeneral    = 1 // 通用错误 / 编译失败
	ExitUsage      = 2 // 用法错误
	ExitDependency = 3 // 依赖未找到 / 无法解析
	ExitLock       = 4 // 锁文件校验失败
	ExitVerify     = 5 // verify 检查未通过
	ExitInternal   = 6 // 编译器内部错误（ICE：未预期的 panic）
)

// CodedError 带退出码的错误
type CodedError struct {
	Code int
	Err  error
}

func (e *CodedError) Error() string { return e.Err.Error() }
func (e *CodedError) Unwrap() error { return e.Err }

// Coded 包装为带码错误（已有码错误保持不变）
func Coded(code int, err error) error {
	if err == nil {
		return nil
	}
	var ce *CodedError
	if errors.As(err, &ce) {
		return err
	}
	return &CodedError{Code: code, Err: err}
}

// Errorf 创建带码错误
func Errorf(code int, format string, args ...interface{}) error {
	return &CodedError{Code: code, Err: fmt.Errorf(format, args...)}
}

// UsageError 用法错误（退出码 2）
func UsageError(format string, args ...interface{}) error {
	return Errorf(ExitUsage, format, args...)
}

// ExitCode 提取退出码（默认 1）
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var se *StatusError
	if errors.As(err, &se) && se.Code > 0 {
		return se.Code
	}
	var ce *CodedError
	if errors.As(err, &ce) && ce.Code > 0 {
		return ce.Code
	}
	return ExitGeneral
}

// StatusError 表示被运行程序以非零状态退出；run 命令用它传递退出码
type StatusError struct {
	Code int
}

func (e *StatusError) Error() string { return fmt.Sprintf("程序退出码 %d", e.Code) }
func (e *StatusError) Silent() bool  { return true }
