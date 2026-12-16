package nirlower

import "testing"

// S2-E2：克隆生成器的规划（与 descfunc_test.go 共用 descNode 构造）。

func TestPlanNestedMapClone(t *testing.T) {
	l := newTestLowerer()
	name, ok := l.ensureStructClone(testMapRoot())
	if !ok || name == "" {
		t.Fatalf("ensureStructClone failed (name=%q ok=%v)", name, ok)
	}
	// structclone + mapclone（字段 Map）+ mapcbs（值克隆回调）+ arrclone（[]Map）
	if got := len(l.module.Functions); got != 4 {
		t.Fatalf("generated %d functions, want 4", got)
	}
}

func TestPlanRecursiveEnumClone(t *testing.T) {
	l := newTestLowerer()
	name, ok := l.ensureEnumClone(testRecEnumRoot())
	if !ok || name == "" {
		t.Fatalf("ensureEnumClone failed (name=%q ok=%v)", name, ok)
	}
	// enumclone + 自递归 fragclone
	if got := len(l.module.Functions); got != 2 {
		t.Fatalf("generated %d functions, want 2", got)
	}
}

// 无用户 clone 的 'D'：转发到内层结构体克隆（与运行时 nClone 回退一致）。
func TestPlanUserCloneFallback(t *testing.T) {
	l := newTestLowerer()
	root := testDropRoot(testDropFunc)
	if root.fields[0].kind != 'D' || root.fields[0].cloner != "" {
		t.Fatalf("field = %+v, want D without cloner", root.fields[0])
	}
	name, ok := l.ensureUserClone(root.fields[0])
	if !ok || name == "" {
		t.Fatalf("ensureUserClone failed (name=%q ok=%v)", name, ok)
	}
}

// 字符串/闭包根：cloneSupported 为真（retain 语义），但根形态不生成函数
// （翻译器对纯标量/字符串直接按值复制，不会发 clone 调用）。
func TestCloneSupportedScalarRoots(t *testing.T) {
	l := newTestLowerer()
	if !l.cloneSupported(descNode{kind: 's'}) || !l.cloneSupported(descNode{kind: 'f'}) {
		t.Fatal("string/closure must be clone-supported")
	}
	if _, _, ok := l.planClone(descNode{kind: 's'}); ok {
		t.Fatal("string root must not plan a clone function")
	}
}
