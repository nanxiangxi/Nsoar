package nirlower

import (
	"Nsoar/core"
	"Nsoar/nir"
	"strings"
	"testing"
)

func newValTestLowerer(m *nir.Module) *lowerer {
	l := &lowerer{module: m, vrCounter: 100,
		dropperFuncs: map[string]string{}, clonerFuncs: map[string]string{}}
	l.arrayDrops = map[string]string{}
	l.structDrops = map[string]string{}
	l.enumDrops = map[string]string{}
	l.mapDrops = map[string]string{}
	l.mapCbs = map[string]string{}
	l.userDrops = map[string]string{}
	l.fragDrops = map[string]string{}
	l.arrayClones = map[string]string{}
	l.structClones = map[string]string{}
	l.enumClones = map[string]string{}
	l.mapClones = map[string]string{}
	l.mapCloneCbs = map[string]string{}
	l.userClones = map[string]string{}
	l.fragClones = map[string]string{}
	l.slotDrops = map[string]string{}
	l.slotClones = map[string]string{}
	l.valDrops = map[string]string{}
	return l
}

func callInstrs(fn *nir.Function) []*nir.CallInst {
	var out []*nir.CallInst
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if c, ok := inst.(*nir.CallInst); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

func hasFuncPrefix(m *nir.Module, prefix string) bool {
	for _, fn := range m.Functions {
		if strings.HasPrefix(fn.Name, prefix) {
			return true
		}
	}
	return false
}

// nsoar_shared_new(value, desc, table) → (value, slotdrop 函数指针)
func TestRewriteSharedNew(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	val := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: val, Name: "v", Typ: "i8*"})
	b.AddInst(&nir.CallInst{Result: &nir.VirtualRegister{ID: 2},
		Func:    "nsoar_shared_new",
		Args:    []nir.Value{val, &nir.ConstDesc{Type: &core.DropType{Kind: core.DescString, FragID: -1}}, &nir.ConstCString{Val: ""}},
		RetType: "i8*"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)

	l := newValTestLowerer(m)
	l.generateValueFuncs()

	calls := callInstrs(fn)
	var call *nir.CallInst
	for _, c := range calls {
		if c.Func == "nsoar_shared_new" {
			call = c
		}
	}
	if call == nil {
		t.Fatal("shared_new call missing")
	}
	if len(call.Args) != 2 {
		t.Fatalf("args = %d, want 2（value + slotdrop）", len(call.Args))
	}
	if !hasFuncPrefix(m, "slotdrop_") {
		t.Fatal("slotdrop function not generated")
	}
}

// nsoar_chan_new(cap, desc, table) → (cap, slotdrop)
func TestRewriteChanNew(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	cap := &nir.VirtualRegister{ID: 1}
	b.AddInst(&nir.ValRefInst{Result: cap, Name: "n", Typ: "i64"})
	structDT := &core.DropType{Kind: core.DescStruct, FragID: 0,
		Fields: []*core.DropType{{Kind: core.DescString, FragID: -1}}}
	b.AddInst(&nir.CallInst{Result: &nir.VirtualRegister{ID: 2},
		Func:    "nsoar_chan_new",
		Args:    []nir.Value{cap, &nir.ConstDesc{Type: structDT}, &nir.ConstCString{Val: ""}},
		RetType: "i64"})
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	l := newValTestLowerer(m)
	l.generateValueFuncs()
	var call *nir.CallInst
	for _, c := range callInstrs(fn) {
		if c.Func == "nsoar_chan_new" {
			call = c
		}
	}
	if call == nil {
		t.Fatal("chan_new call missing")
	}
	if got := len(call.Args); got != 2 {
		t.Fatalf("chan_new args = %d, want 2", got)
	}
}

// Map 删除伪指令：有 desc 时规划 DropFn；惰性 desc 不规划。
func TestPlanMapDelDropFn(t *testing.T) {
	m := nir.NewModule("t")
	fn := nir.NewFunction("f", "void")
	b := fn.NewBlock("entry")
	del := &nir.MapDelInst{Map: &nir.VirtualRegister{ID: 1},
		Key: &nir.ConstInt{Val: 0}, KeyType: "i64", ValType: "string",
		DropType: &core.DropType{Kind: core.DescString, FragID: -1}}
	b.AddInst(del)
	idle := &nir.MapDelInst{Map: &nir.VirtualRegister{ID: 1},
		Key: &nir.ConstInt{Val: 0}, KeyType: "i64", ValType: "i64",
		DropType: &core.DropType{Kind: core.DescScalar, FragID: -1}}
	b.AddInst(idle)
	b.SetTerminator(&nir.ReturnInst{})
	m.AddFunction(fn)
	l := newValTestLowerer(m)
	l.generateValueFuncs()
	if del.DropFn == "" {
		t.Fatal("string value del must get a slotdrop")
	}
	if idle.DropFn != "" {
		t.Fatal("lazy value del must not get a slotdrop")
	}
}

// 惰性类型的槽级原语：析构 no-op、克隆按位（返回空名）。
func TestSlotPrimitivesLazy(t *testing.T) {
	l := newValTestLowerer(nir.NewModule("t"))
	l.slotDrops = map[string]string{}
	l.slotClones = map[string]string{}
	if name, ok := l.ensureSlotDrop(descNode{kind: 'i'}); !ok || name != "" {
		t.Fatalf("slotdrop(i) = %q,%v, want \"\",true", name, ok)
	}
	if name, ok := l.ensureSlotClone(descNode{kind: 'w'}); !ok || name != "" {
		t.Fatalf("slotclone(w) = %q,%v, want \"\",true", name, ok)
	}
}
