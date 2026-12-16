package niropt

import (
	"Nsoar/nir"
	"testing"
)

func TestDCEPreservesUnusedIndirectCalls(t *testing.T) {
	for _, result := range []*nir.VirtualRegister{nil, {ID: 2}} {
		block := nir.NewFunction("test", "void").NewBlock("entry")
		call := &nir.CallIndirectInst{Result: result, FnPtr: &nir.VirtualRegister{ID: 1}, RetType: "i64"}
		if result == nil {
			call.RetType = "void"
		}
		block.AddInst(call)
		(&optimizer{}).removeUnusedInstructions(block, map[int]bool{})
		if len(block.Instrs) != 1 || block.Instrs[0] != call {
			t.Fatalf("discarded %s call", call.RetType)
		}
	}
}
