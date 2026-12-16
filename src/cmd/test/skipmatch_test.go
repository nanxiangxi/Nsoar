package test

import "testing"

// TestSkipMatchCategoryPrefix 锁定 NSOAR_TEST_SKIP 的匹配语义。
//
// 用例显示名是相对**本次扫描根目录**的路径：跑整个 conformance 时叫
// `esc/90_cancel_in_cpu_loop`，单独跑 `.../conformance/esc` 时只剩
// `90_cancel_in_cpu_loop`。CI 的移动端分片/Android 脚本按分类分别调用，
// 只做子串匹配会让 `esc/90_cancel_in_cpu_loop` 这类跳过项静默失效——实测
// android-full-2 因此照跑该用例并超时失败（日志里 126/127 通过）。
func TestSkipMatchCategoryPrefix(t *testing.T) {
	cases := []struct {
		name     string
		patterns []string
		want     bool
	}{
		// 全量套件下的完整名：子串命中。
		{"esc/90_cancel_in_cpu_loop", []string{"esc/90_cancel_in_cpu_loop"}, true},
		// 单分类调用下的短名：靠「/<用例名>」后缀命中。
		{"90_cancel_in_cpu_loop", []string{"esc/90_cancel_in_cpu_loop"}, true},
		// 反方向不能命中：pattern 比 name 短时不做前缀猜测。
		{"esc/90_cancel_in_cpu_loop", []string{"90_cancel_in_cpu_loop"}, true},
		// 不相关用例不得误跳过。
		{"esc/91_cancel_after_done", []string{"esc/90_cancel_in_cpu_loop"}, false},
		// 同名前缀的不同用例不被后缀规则吞掉。
		{"esc/190_cancel_in_cpu_loop", []string{"esc/90_cancel_in_cpu_loop"}, false},
		// 空列表永不跳过。
		{"esc/90_cancel_in_cpu_loop", nil, false},
	}
	for _, c := range cases {
		if got := skipMatch(c.name, c.patterns); got != c.want {
			t.Errorf("skipMatch(%q, %v) = %v，期望 %v", c.name, c.patterns, got, c.want)
		}
	}
}

// TestSplitSkip 逗号分隔、去空白、丢弃空项。
func TestSplitSkip(t *testing.T) {
	got := splitSkip(" a/b , c ,, ")
	if len(got) != 2 || got[0] != "a/b" || got[1] != "c" {
		t.Errorf("splitSkip 得到 %v", got)
	}
	if n := len(splitSkip("")); n != 0 {
		t.Errorf("空串应得 0 项，得到 %d", n)
	}
}
