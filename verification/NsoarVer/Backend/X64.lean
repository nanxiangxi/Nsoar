import NsoarVer.Backend.Asm

namespace NsoarVer.Backend

open NsoarVer.Core

/-- 目标寄存器子集。 -/
inductive XReg where
  | rax | rcx | rdi | rbp | rsp
  deriving DecidableEq, Repr

/-- x86-64 子集指令（堆操作 `alloc`/`free` 是运行时调用宏；
    `loadR`/`storeR` 对应 `mov` 访存）。 -/
inductive XI where
  | pushImm (n : Nat)
  | pushSlot (x : Nat)
  | popSlot (x : Nat)
  | popReg (r : XReg)
  | pushReg (r : XReg)
  | addReg (dst src : XReg)
  | loadR (r : XReg)
  | storeR (p v : XReg)
  | alloc
  | free

/-- 目标程序：顺序 + 结构化条件（ifZero 语义与 AProg 一致：0 走 else）。 -/
inductive XProg where
  | nil
  | seq (i : XI) (rest : XProg)
  | ifZero (t e : XProg)

structure XState where
  regs : XReg → Nat
  stack : List Nat
  slots : Nat → Nat
  heap : Heap

def XState.ofAState (s : AState) : XState :=
  { regs := fun _ => 0, stack := s.stack, slots := s.env, heap := s.heap }

inductive XOutcome where
  | ok (s : XState)
  | err

def xstep : XI → XState → XOutcome
  | .pushImm n, s => .ok { s with stack := n :: s.stack }
  | .pushSlot x, s => .ok { s with stack := s.slots x :: s.stack }
  | .popSlot x, s =>
      match s.stack with
      | v :: tl => .ok { s with stack := tl, slots := fun y => if y = x then v else s.slots y }
      | [] => .err
  | .popReg r, s =>
      match s.stack with
      | v :: tl => .ok { s with stack := tl, regs := fun y => if y = r then v else s.regs y }
      | [] => .err
  | .pushReg r, s => .ok { s with stack := s.regs r :: s.stack }
  | .addReg dst src, s =>
      .ok { s with regs := fun y => if y = dst then s.regs dst + s.regs src else s.regs y }
  | .loadR r, s =>
      match s.heap.size (s.regs r) with
      | some n =>
          if n > 0 then
            .ok { s with regs := fun y => if y = r then s.heap.mem (s.regs r) else s.regs y }
          else .err
      | none => .err
  | .storeR p v, s =>
      match s.heap.size (s.regs p) with
      | some n =>
          if n > 0 then .ok { s with heap := s.heap.store (s.regs p) (s.regs v) }
          else .err
      | none => .err
  | .alloc, s =>
      match s.stack with
      | sz :: tl =>
          let (a, h) := s.heap.alloc sz
          .ok { s with heap := h, stack := a :: tl }
      | [] => .err
  | .free, s =>
      match s.stack with
      | p :: tl =>
          match s.heap.size p with
          | some _ => .ok { s with heap := s.heap.free p, stack := tl }
          | none => .err
      | [] => .err

def xrun : XProg → XState → XOutcome
  | .nil, s => .ok s
  | .seq i rest, s =>
      match xstep i s with
      | .ok s1 => xrun rest s1
      | .err => .err
  | .ifZero t e, s =>
      match s.stack with
      | c :: tl =>
          if c = 0 then xrun e { s with stack := tl } else xrun t { s with stack := tl }
      | [] => .err

/-- 指令序列连接。 -/
def XProg.seqs : List XI → XProg
  | [] => .nil
  | i :: rest => .seq i (seqs rest)

/-- 栈式 LIR 单条指令 → x86 子集指令序列。 -/
def lowerAI : AI → XProg
  | .pushConst n => .seqs [.pushImm n]
  | .pushVar x => .seqs [.pushSlot x]
  | .popVar x => .seqs [.popSlot x]
  | .add => .seqs [.popReg .rcx, .popReg .rax, .addReg .rax .rcx, .pushReg .rax]
  | .load => .seqs [.popReg .rax, .loadR .rax, .pushReg .rax]
  | .alloc => .seqs [.alloc]
  | .free => .seqs [.free]
  | .store => .seqs [.popReg .rcx, .popReg .rax, .storeR .rax .rcx]

/-- 目标程序顺序连接。 -/
def XProg.append : XProg → XProg → XProg
  | .nil, q => q
  | .seq i r, q => .seq i (r.append q)
  | .ifZero t e, q => .ifZero (t.append q) (e.append q)

/-- 栈式 LIR 程序 → x86 子集程序。 -/
def lowerProg : AProg → XProg
  | .nil => .nil
  | .seq i rest => (lowerAI i).append (lowerProg rest)
  | .ifZero t e => .ifZero (lowerProg t) (lowerProg e)

end NsoarVer.Backend
