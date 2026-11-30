package niropt

import (
	"strings"
	"testing"

	"Nsoar/nir"
)

func gsCountCalls(m *nir.Module, name string) int {
	n := 0
	for _, fn := range m.Functions {
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if c, ok := inst.(*nir.CallInst); ok && c.Func == name {
					n++
				}
			}
		}
	}
	return n
}

func gsAddGlobal(m *nir.Module, name, typ string) {
	m.AddGlobal(name, typ, nil, false)
}

func TestGlobalSyncNoTaskNoLock(t *testing.T) {
	m := nir.NewModule("m")
	gsAddGlobal(m, "g", "i64")
	fn := nir.NewFunction("main", "void")
	b := fn.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.GlobalLoadInst{Result: v, Name: "g", Typ: "i64"})
	b.AddInst(&nir.GlobalStoreInst{Name: "g", Typ: "i64", Val: v})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	if n, err := ApplyGlobalSync(m, GlobalSyncOptions{}); err != nil || n != 0 {
		t.Fatalf("无任务时不应加锁：n=%d err=%v", n, err)
	}
}

func TestGlobalSyncTaskAndMain(t *testing.T) {
	m := nir.NewModule("m")
	gsAddGlobal(m, "g", "i64")

	bump := nir.NewFunction("bump", "void")
	bump.TaskEntry = true
	b := bump.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.GlobalLoadInst{Result: v, Name: "g", Typ: "i64"})
	a := &nir.VirtualRegister{ID: 2}
	b.AddInst(&nir.AddInst{Result: a, LHS: v, RHS: &nir.ConstInt{Val: 1}})
	b.AddInst(&nir.GlobalStoreInst{Name: "g", Typ: "i64", Val: a})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(bump)

	main := nir.NewFunction("main", "void")
	mb := main.NewBlock("entry")
	r := &nir.VirtualRegister{ID: 3}
	mb.AddInst(&nir.GlobalLoadInst{Result: r, Name: "g", Typ: "i64"})
	mb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(main)

	if n, err := ApplyGlobalSync(m, GlobalSyncOptions{}); err != nil {
		t.Fatal(err)
	} else if n != 2 {
		t.Fatalf("bump 与 main 各一个事务，期望 2，得到 %d", n)
	}
	if gsCountCalls(m, "nsoar_global_state_lock") != 2 ||
		gsCountCalls(m, "nsoar_global_state_unlock") != 2 {
		t.Fatalf("锁调用数量不对：lock=%d unlock=%d",
			gsCountCalls(m, "nsoar_global_state_lock"), gsCountCalls(m, "nsoar_global_state_unlock"))
	}
}

func TestGlobalSyncConservativeExported(t *testing.T) {
	m := nir.NewModule("m")
	gsAddGlobal(m, "g", "i64")
	fn := nir.NewFunction("lib.Read", "void")
	b := fn.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.GlobalLoadInst{Result: v, Name: "g", Typ: "i64"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	if n, err := ApplyGlobalSync(m, GlobalSyncOptions{Conservative: true}); err != nil || n != 1 {
		t.Fatalf("导出函数应被保守视为任务可达：n=%d err=%v", n, err)
	}
}

func TestGlobalSyncSuspendOnGlobalRejected(t *testing.T) {
	m := nir.NewModule("m")
	gsAddGlobal(m, "g", "S")

	work := nir.NewFunction("S.work", "void")
	work.AddParam("self", "S")
	wb := work.NewBlock("entry")
	wb.AddInst(&nir.CallInst{Func: "nsoar_sleep_ms", Suspend: true, RetType: "void"})
	wb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(work)

	run := nir.NewFunction("run", "void")
	run.TaskEntry = true
	rb := run.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	rb.AddInst(&nir.GlobalLoadInst{Result: v, Name: "g", Typ: "S"})
	rb.AddInst(&nir.CallInst{Func: "S.work", Args: []nir.Value{v}, RetType: "void"})
	rb.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(run)

	_, err := ApplyGlobalSync(m, GlobalSyncOptions{})
	if err == nil || !strings.Contains(err.Error(), "跨越挂起点") {
		t.Fatalf("共享全局上的挂起方法应报错，得到 %v", err)
	}
}

// 锁覆盖自校验：共享全局访问必须在一对 nsoar_global_state_lock/unlock 内。
func TestGlobalLockCoverageRejectsUnlockedAccess(t *testing.T) {
	m := nir.NewModule("m")
	gsAddGlobal(m, "g", "i64")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	v := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.GlobalLoadInst{Result: v, Name: "g", Typ: "i64"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	if err := VerifyGlobalLockCoverage(m, map[string]bool{"g": true}); err == nil {
		t.Fatal("未持锁的共享全局访问应被拒绝")
	}
}

func TestGlobalLockCoverageAcceptsLockedAccess(t *testing.T) {
	m := nir.NewModule("m")
	gsAddGlobal(m, "g", "i64")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	b.AddInst(&nir.CallInst{Func: "nsoar_global_state_lock", RetType: "void"})
	v := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.GlobalLoadInst{Result: v, Name: "g", Typ: "i64"})
	b.AddInst(&nir.GlobalStoreInst{Name: "g", Typ: "i64", Val: v})
	b.AddInst(&nir.CallInst{Func: "nsoar_global_state_unlock", RetType: "void"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	if err := VerifyGlobalLockCoverage(m, map[string]bool{"g": true}); err != nil {
		t.Fatalf("锁内访问不应被拒绝：%v", err)
	}
}

// 分支汇合后未持锁的访问必须被拒绝（must-lock 汇合）。
func TestGlobalLockCoverageRejectsUnlockedJoin(t *testing.T) {
	m := nir.NewModule("m")
	gsAddGlobal(m, "g", "i64")
	fn := nir.NewFunction("f", "void")
	entry := fn.NewBlock("entry")
	locked := fn.NewBlock("locked")
	join := fn.NewBlock("join")
	entry.SetTerminator(&nir.CondBranchInst{Cond: &nir.ConstInt{Val: 1}, ThenBlock: locked, ElseBlock: join})
	locked.AddInst(&nir.CallInst{Func: "nsoar_global_state_lock", RetType: "void"})
	locked.SetTerminator(&nir.BranchInst{Target: join})
	v := &nir.VirtualRegister{ID: 1}
	join.AddInst(&nir.GlobalLoadInst{Result: v, Name: "g", Typ: "i64"})
	join.AddInst(&nir.CallInst{Func: "nsoar_global_state_unlock", RetType: "void"})
	join.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	if err := VerifyGlobalLockCoverage(m, map[string]bool{"g": true}); err == nil {
		t.Fatal("分支汇合后未持锁的访问应被拒绝")
	}
}
