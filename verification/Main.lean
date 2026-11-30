import NsoarVer.Backend.Compile
import NsoarVer.Backend.EmitX64

open NsoarVer.Core
open NsoarVer.Backend

/-- Demo：分配 2 字、写入、释放。发射 Linux x86-64 汇编到 stdout。 -/
def demo : Program := [
  .set 0 (.alloc (.const 2)),
  .store (.var 0) (.const 42),
  .free (.var 0)
]

def main : IO Unit := do
  match compileProgram demo with
  | some q => IO.print (emitProgram q)
  | none => IO.eprintln "compile failed"
