package cli

import (
	"fmt"
)

// Color 定义终端颜色
type Color string

// 颜色常量定义
const (
	Reset   Color = "\033[0m"
	Red     Color = "\033[31m"
	Green   Color = "\033[32m"
	Yellow  Color = "\033[33m"
	Blue    Color = "\033[34m"
	Magenta Color = "\033[35m"
	Cyan    Color = "\033[36m"
	White   Color = "\033[37m"
	Bold    Color = "\033[1m"
)

// PrintColored 打印带颜色的文本
func PrintColored(color Color, format string, a ...interface{}) {
	fmt.Printf("%s%s%s", color, fmt.Sprintf(format, a...), Reset)
}

// PrintSuccess 打印成功信息（绿色）
func PrintSuccess(format string, a ...interface{}) {
	PrintColored(Green, format, a...)
}

// PrintError 打印错误信息（红色）
func PrintError(format string, a ...interface{}) {
	PrintColored(Red, format, a...)
}

// PrintWarning 打印警告信息（黄色）
func PrintWarning(format string, a ...interface{}) {
	PrintColored(Yellow, format, a...)
}

// PrintInfo 打印信息（蓝色）
func PrintInfo(format string, a ...interface{}) {
	PrintColored(Blue, format, a...)
}
