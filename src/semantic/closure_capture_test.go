package semantic

import (
	"strings"
	"testing"
)

// ============================================================================
// 闭包捕获修改检查（02_function.md §6）
//
// 判据是**词法符号身份**：只有「在闭包外声明、在闭包内被引用」的局部变量
// 才是捕获。以下用例专门覆盖「按名字判定会误报/漏报」的边界：
//   - 闭包内同名局部变量遮蔽 → 不是捕获，可自由修改
//   - 内层块声明同名变量 → 不是捕获
//   - 全局变量 → 不是捕获
//   - 闭包参数 → 不是捕获
// ============================================================================

// closureCaptureDiagnostics 返回与捕获修改相关的诊断消息
func closureCaptureDiagnostics(t *testing.T, src string) []string {
	t.Helper()
	_, diags := analyzeHelperWithDiags(src)
	var out []string
	for _, d := range diags {
		if strings.Contains(d.Message, "闭包内不能修改捕获变量") ||
			strings.Contains(d.Message, "闭包内不能调用可变方法") ||
			strings.Contains(d.Message, "不能作用于被闭包捕获的变量") {
			out = append(out, d.Message)
		}
	}
	return out
}

func TestClosureCaptureAssignRejected(t *testing.T) {
	got := closureCaptureDiagnostics(t, `package test
fn main() {
	val mut count := 0
	val bump := fn () { count = count + 1 }
	bump()
}`)
	if len(got) != 1 {
		t.Fatalf("期望 1 条捕获修改错误，得到 %d 条: %v", len(got), got)
	}
}

func TestClosureLocalShadowAllowed(t *testing.T) {
	// 闭包内自己声明同名变量 → 不是捕获，修改合法
	got := closureCaptureDiagnostics(t, `package test
fn main() {
	val count := 0
	val f := fn () : i64 {
		val mut count := 5
		count = count + 1
		r> count
	}
	f()
}`)
	if len(got) != 0 {
		t.Fatalf("闭包内同名局部变量不应被视为捕获，得到: %v", got)
	}
}

func TestClosureInnerBlockShadowAllowed(t *testing.T) {
	// 内层块再声明同名变量，内层块内的修改作用于内层变量
	got := closureCaptureDiagnostics(t, `package test
fn main() {
	val x := 1
	val f := fn () : i64 {
		if true {
			val mut x := 2
			x = x + 1
		}
		r> x
	}
	f()
}`)
	if len(got) != 0 {
		t.Fatalf("内层块同名声明不应被视为捕获，得到: %v", got)
	}
}

func TestClosureParamNotCaptured(t *testing.T) {
	got := closureCaptureDiagnostics(t, `package test
fn main() {
	val f := fn (n i64) : i64 {
		val mut k := n
		k = k + 1
		r> k
	}
	f(1)
}`)
	if len(got) != 0 {
		t.Fatalf("闭包参数与局部变量不应被视为捕获，得到: %v", got)
	}
}

func TestClosureGlobalNotCaptured(t *testing.T) {
	got := closureCaptureDiagnostics(t, `package test
val mut G := 0
fn main() {
	val f := fn () { G = G + 1 }
	f()
}`)
	if len(got) != 0 {
		t.Fatalf("全局变量不是闭包捕获，得到: %v", got)
	}
}

func TestClosureCaptureFieldAssignRejected(t *testing.T) {
	got := closureCaptureDiagnostics(t, `package test
struct Pt
{
	x i64
}
fn main() {
	val mut p := Pt { x: 1 }
	val f := fn () { p.x = 2 }
	f()
}`)
	if len(got) != 1 {
		t.Fatalf("期望 1 条捕获字段赋值错误，得到 %d 条: %v", len(got), got)
	}
}

func TestClosureCaptureMutMethodRejected(t *testing.T) {
	got := closureCaptureDiagnostics(t, `package test
struct Counter
{
	n i64
}
impl Counter
{
	fn self mut inc()
	{
		self.n = self.n + 1
	}
}
fn main() {
	val mut c := Counter { n: 0 }
	val f := fn () { c.inc() }
	f()
}`)
	if len(got) != 1 {
		t.Fatalf("期望 1 条捕获可变方法错误，得到 %d 条: %v", len(got), got)
	}
}

func TestClosureCaptureMutArgRejected(t *testing.T) {
	got := closureCaptureDiagnostics(t, `package test
fn bump(mut p i64)
{
	p = p + 1
}
fn main() {
	val mut v := 1
	val f := fn () { bump(v) }
	f()
}`)
	if len(got) != 1 {
		t.Fatalf("期望 1 条捕获值作 mut 实参错误，得到 %d 条: %v", len(got), got)
	}
}

func TestClosureCaptureContainerPushRejected(t *testing.T) {
	got := closureCaptureDiagnostics(t, `package test
fn main() {
	val mut xs []i64 = []
	val f := fn () { xs.push(1) }
	f()
}`)
	if len(got) != 1 {
		t.Fatalf("期望 1 条捕获容器突变错误，得到 %d 条: %v", len(got), got)
	}
}
