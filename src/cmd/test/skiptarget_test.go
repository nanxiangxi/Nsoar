package test

import "testing"

// TestSkipTargetMatch 锁定 <base>.skip_target 的匹配语义：子串命中任一
// 目标键即跳过（用例断言依赖某个平台后端、而该后端在目标平台不存在时用）。
func TestSkipTargetMatch(t *testing.T) {
	patterns := []string{"harmonyos", "android", "linux-musl"}
	cases := []struct {
		keys []string
		want bool
	}{
		{[]string{"windows", "linux"}, false},         // 桌面原生：不跳过
		{[]string{"linux", "linux-musl-amd64"}, true}, // 静态 musl 目标
		{[]string{"linux", "harmonyos-arm64"}, true},  // 鸿蒙
		{[]string{"linux", "android-arm64"}, true},    // 安卓
	}
	for _, c := range cases {
		got, why := skipTargetMatch(patterns, c.keys)
		if got != c.want {
			t.Errorf("keys=%v: got %v (%q)，期望 %v", c.keys, got, why, c.want)
		}
	}
	// 空跳过表：永不跳过。
	if got, _ := skipTargetMatch(nil, []string{"harmonyos-arm64"}); got {
		t.Error("空 skip_target 不应跳过")
	}
}
