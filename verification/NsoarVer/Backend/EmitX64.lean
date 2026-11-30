import NsoarVer.Backend.X64

namespace NsoarVer.Backend

/-- 变量名到栈槽偏移（8 字节槽）。 -/
def slotOff (x : Nat) : String :=
  s!"[rbp - {8 * (x + 1)}]"

def maxVarAI : AI → Nat
  | .pushVar x => x
  | .popVar x => x
  | _ => 0

def maxVarProg : AProg → Nat
  | .nil => 0
  | .seq i rest => max (maxVarAI i) (maxVarProg rest)
  | .ifZero t e => max (maxVarProg t) (maxVarProg e)

structure EState where
  next : Nat

def XReg.name : XReg → String
  | .rax => "rax"
  | .rcx => "rcx"
  | .rdi => "rdi"
  | .rbp => "rbp"
  | .rsp => "rsp"

/-- 单条 x86 子集指令到 Intel 语法文本。
    `alloc`/`free` 是运行时调用宏（demo 用 bump arena，free 空操作）。 -/
def emitXI : XI → String
  | .pushImm n => s!"  push {n}\n"
  | .pushSlot x => s!"  push qword ptr {slotOff x}\n"
  | .popSlot x => s!"  pop qword ptr {slotOff x}\n"
  | .popReg r => s!"  pop {r.name}\n"
  | .pushReg r => s!"  push {r.name}\n"
  | .addReg dst src => s!"  add {dst.name}, {src.name}\n"
  | .loadR r => s!"  mov {r.name}, qword ptr [{r.name}]\n"
  | .storeR p v => s!"  mov qword ptr [{p.name}], {v.name}\n"
  | .alloc =>
      "  pop rdi\n  shl rdi, 3\n  mov rax, qword ptr [heap_ptr]\n" ++
      "  add qword ptr [heap_ptr], rdi\n  push rax\n"
  | .free => "  pop rdi\n" -- bump arena：demo 中 free 为空操作

def XProg.emitFlat : XProg → String
  | .nil => ""
  | .seq i rest => emitXI i ++ rest.emitFlat
  | .ifZero _ _ => ""

/-- 单条栈机指令的文本 = 其形式化 lowering 后逐条发射。 -/
def emitAI (ai : AI) : String :=
  (lowerAI ai).emitFlat

/-- 结构化栈机 → x86 文本；if 用局部标签。 -/
def emitA : AProg → EState → String × EState
  | .nil, s => ("", s)
  | .seq i rest, s =>
      let (r, s1) := emitA rest s
      (emitAI i ++ r, s1)
  | .ifZero t e, s =>
      let lElse := s.next
      let lEnd := s.next + 1
      let s0 : EState := { next := s.next + 2 }
      let (rt, s1) := emitA t s0
      let (re, s2) := emitA e s1
      ("  pop rax\n  test rax, rax\n  jz .L" ++ toString lElse ++ "\n" ++
       rt ++ "  jmp .L" ++ toString lEnd ++ "\n.L" ++ toString lElse ++ ":\n" ++
       re ++ ".L" ++ toString lEnd ++ ":\n", s2)

/-- 发射一个 Linux x86-64 静态可执行入口 `_start`。 -/
def emitProgram (p : AProg) : String :=
  let frame := 8 * (maxVarProg p + 1)
  let frameAligned := ((frame + 15) / 16) * 16
  let (body, _) := emitA p { next := 0 }
  ".intel_syntax noprefix\n" ++
  ".text\n" ++
  ".globl _start\n" ++
  "_start:\n" ++
  "  push rbp\n  mov rbp, rsp\n" ++
  s!"  sub rsp, {frameAligned}\n" ++
  body ++
  "  mov rax, 60\n  xor rdi, rdi\n  syscall\n" ++
  ".data\n.align 8\nheap_ptr: .quad heap\n" ++
  ".bss\n.align 16\nheap: .skip 1048576\n"

end NsoarVer.Backend
