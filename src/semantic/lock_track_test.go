package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"strings"
	"testing"
)

// 持锁跨挂起点检测（08_并发生命周期模型 §6.2）
func lockDiags(t *testing.T, src string) []string {
	t.Helper()
	tokens := lexer.Tokenize(src, "test.nsr")
	program, _ := parser.Parse(tokens, "test.nsr")
	a := NewAnalyzer("test.nsr")
	_, _, diags := a.Analyze(program)
	var out []string
	for _, d := range diags.Errors() {
		if strings.Contains(d.Message, "持锁跨挂起点") {
			out = append(out, d.Message)
		}
	}
	return out
}

func TestLockAcrossSuspendRejected(t *testing.T) {
	got := lockDiags(t, `package test
struct Locker
{
	v i64
}
impl Locker
{
	fn self Lock() { }
	fn self Unlock() { }
}
fn risky(ch Chan<i64>, l Locker)
{
	l.Lock()
	val m := ch.recv()!
	l.Unlock()
}
`)
	if len(got) != 1 {
		t.Fatalf("期望 1 条持锁挂起错误，得到 %d 条: %v", len(got), got)
	}
}

func TestLockReleasedBeforeSuspendOk(t *testing.T) {
	got := lockDiags(t, `package test
struct Locker
{
	v i64
}
impl Locker
{
	fn self Lock() { }
	fn self Unlock() { }
}
fn safe(ch Chan<i64>, l Locker)
{
	l.Lock()
	l.Unlock()
	val m := ch.recv()!
}
`)
	if len(got) != 0 {
		t.Fatalf("解锁后挂起应合法，得到: %v", got)
	}
}

func TestNoLockNoSuspendDiag(t *testing.T) {
	got := lockDiags(t, `package test
fn safe(ch Chan<i64>)
{
	val m := ch.recv()!
}
`)
	if len(got) != 0 {
		t.Fatalf("未持锁不应报错，得到: %v", got)
	}
}
