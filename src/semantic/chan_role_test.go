package semantic

import (
	"Nsoar/lexer"
	"Nsoar/parser"
	"testing"
)

// 通道端点角色推导（08_并发生命周期模型 §5.2.2）
func chanRoleOf(t *testing.T, src, fnName, varName string) ChanRole {
	t.Helper()
	tokens := lexer.Tokenize(src, "test.nsr")
	program, _ := parser.Parse(tokens, "test.nsr")
	a := NewAnalyzer("test.nsr")
	// 先收集声明（设置 fnAsts），再逐函数分析。
	a.collectDeclarations(program)
	for _, stmt := range program.Stmts {
		if fn, ok := stmt.(*parser.FnStmt); ok && fn.Name != nil && fn.Name.Value == fnName {
			a.currentFnStmt = fn
			r := a.chanRole(varName)
			a.currentFnStmt = nil
			return r
		}
	}
	t.Fatalf("函数 %s 未找到", fnName)
	return ChanRoleBoth
}

func TestChanRoleReceiver(t *testing.T) {
	src := `package test
fn main()
{
	val ch Chan<i64> = chan.new(4)
	val r := ch.recv()!
}
`
	if got := chanRoleOf(t, src, "main", "ch"); got != ChanRoleReceiver {
		t.Fatalf("只 recv 应为 Receiver，得到 %v", got)
	}
}

func TestChanRoleSender(t *testing.T) {
	src := `package test
fn main()
{
	val ch Chan<i64> = chan.new(4)
	ch.send(1)!
}
`
	if got := chanRoleOf(t, src, "main", "ch"); got != ChanRoleSender {
		t.Fatalf("只 send 应为 Sender，得到 %v", got)
	}
}

func TestChanRoleBothWhenCloned(t *testing.T) {
	// **clone 必须算发送方向**（2026-11-19 修正）。
	//
	// 旧行为把 clone 归为「不决定角色」，于是这条会判成 Receiver →
	// 走 `new_recvonly`（sender_refs 从 0 起）。但克隆出的句柄会被生产者
	// 拿去 send，主线程此时**还在 spawn 循环里**：只要有先启动的任务
	// 跑完并 drop，sender_refs 就归零 → 通道提前关闭 → 后续任务
	// 「向已关闭的通道发送」（实测 spawn_join 20 万任务约一半失败）。
	//
	// 判成 Both 后走普通 `chan.new`（sender_refs=1），由 translator 在
	// 「此后只 recv」的位置插入 `nsoar_chan_release_sender` 放弃这个身份，
	// 自动关闭语义仍然成立（见 esc/113_chan_auto_close_no_close）。
	src := `package test
fn main()
{
	val ch Chan<i64> = chan.new(4)
	spawn worker(ch.clone())
	val r := ch.recv()!
}
`
	if got := chanRoleOf(t, src, "main", "ch"); got != ChanRoleBoth {
		t.Fatalf("clone 过 + recv 应为 Both（clone 可能承载发送端），得到 %v", got)
	}
}

func TestChanRoleBothWhenBarePassed(t *testing.T) {
	src := `package test
fn main()
{
	val ch Chan<i64> = chan.new(4)
	consume(ch)
	val r := ch.recv()!
}
`
	if got := chanRoleOf(t, src, "main", "ch"); got != ChanRoleBoth {
		t.Fatalf("裸传参应为 Both，得到 %v", got)
	}
}
