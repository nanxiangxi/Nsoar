package test

import "testing"

// TestMemoryUnsoundness 固化「受控 panic vs 内存不安全」的判定逻辑。
//
// 这是「编译通过 ⇒ 安全」这条性质在测试门禁里的落点：panic 用例只允许
// 定义良好的终止，任何 ASan 报告或信号退出都必须判为 soundness 违例。
// 判定逻辑本身必须被测试，否则门禁可能在某个真实内存错误上静默放行。
func TestMemoryUnsoundness(t *testing.T) {
	unsound := []string{
		"==12345==ERROR: AddressSanitizer: heap-use-after-free on address 0x...",
		"AddressSanitizer: heap-buffer-overflow",
		"AddressSanitizer: stack-buffer-overflow",
		"AddressSanitizer: global-buffer-overflow",
		"AddressSanitizer: double-free",
		"AddressSanitizer: attempting free on address which was not malloc()-ed",
		"AddressSanitizer: SEGV on unknown address",
		"AddressSanitizer: stack-overflow",
		"LeakSanitizer: detected memory leaks",
		"EXCEPTION_ACCESS_VIOLATION at 0x0",
		"process exited with 0xC0000005",
		"Segmentation fault (core dumped)",
	}
	for _, s := range unsound {
		if got := memoryUnsoundness(s); got == "" {
			t.Errorf("应判定为内存不安全，却返回空: %q", s)
		}
	}

	// 受控 panic 与正常输出都不能被判成内存错误。
	sound := []string{
		"[Nsoar Panic] 整数除以零\n  位置: main.nsr:5",
		"unhandled error: E.Bad",
		"数组 pop 失败",
		"向已关闭的通道发送",
		"2\n",
		"",
	}
	for _, s := range sound {
		if got := memoryUnsoundness(s); got != "" {
			t.Errorf("误判为内存不安全（%s）: %q", got, s)
		}
	}
}

// TestMemoryUnsoundnessRealAsanFormat 用真实 ASan 报告格式验证判定。
// 这些字符串取自 ASan 实际输出（含运行库前缀、地址、栈帧），确保判定
// 不是只在理想化文本上成立。
func TestMemoryUnsoundnessRealAsanFormat(t *testing.T) {
	realReports := []string{
		"=================================================================\n" +
			"==12345==ERROR: AddressSanitizer: heap-use-after-free on address 0x607000000018 at pc 0x7ff\n" +
			"READ of size 8 at 0x607000000018 thread T0\n" +
			"    #0 0x7ff... in main C:/proj/main.nsr:12\n",
		"==6789==ERROR: AddressSanitizer: heap-buffer-overflow on address 0x602000000010\n",
		"==42==ERROR: AddressSanitizer: attempting free on address which was not malloc()-ed: 0x7f\n",
		"==7==ERROR: AddressSanitizer: SEGV on unknown address 0x000000000000\n",
	}
	for i, s := range realReports {
		if got := memoryUnsoundness(s); got == "" {
			t.Errorf("真实 ASan 报告 #%d 未被判定为内存不安全", i)
		}
	}
}
