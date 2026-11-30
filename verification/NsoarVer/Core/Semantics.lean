import NsoarVer.Core.Syntax

namespace NsoarVer.Core

/-- 词寻址的堆模型：`size a = some n` 表示地址 `a` 是存活对象且容量为 n 个字。 -/
structure Heap where
  size : Nat → Option Nat
  mem : Nat → Nat
  next : Nat

def Heap.alloc (h : Heap) (n : Nat) : Nat × Heap :=
  (h.next, {
    size := fun a => if a = h.next then some n else h.size a
    mem := h.mem
    next := h.next + 1
  })

def Heap.free (h : Heap) (a : Nat) : Heap :=
  { h with size := fun b => if b = a then none else h.size b }

def Heap.store (h : Heap) (a v : Nat) : Heap :=
  { h with mem := fun b => if b = a then v else h.mem b }

structure State where
  heap : Heap
  env : Nat → Nat

def State.setVar (s : State) (x v : Nat) : State :=
  { s with env := fun y => if y = x then v else s.env y }

inductive Outcome where
  | ok (s : State)
  | err
  | timeout

/-- 表达式求值。分配会改变堆并返回新地址。 -/
def eval (s : State) : Expr → Option (Nat × State)
  | .const n => some (n, s)
  | .var x => some (s.env x, s)
  | .add a b =>
      match eval s a with
      | none => none
      | some (va, s1) =>
          match eval s1 b with
          | none => none
          | some (vb, s2) => some (va + vb, s2)
  | .load p =>
      match eval s p with
      | none => none
      | some (a, s1) =>
          match s1.heap.size a with
          | none => none
          | some n => if n > 0 then some (s1.heap.mem a, s1) else none
  | .alloc n =>
      match eval s n with
      | none => none
      | some (sz, s1) =>
          let (a, h) := s1.heap.alloc sz
          some (a, { s1 with heap := h })

mutual
  /-- 执行一条语句；`gas` 只被循环消耗。 -/
  def exec (gas : Nat) (s : State) : Instr → Outcome
    | .skip => .ok s
    | .set x e =>
        match eval s e with
        | none => .err
        | some (v, s1) => .ok (s1.setVar x v)
    | .free e =>
        match eval s e with
        | none => .err
        | some (a, s1) =>
            match s1.heap.size a with
            | none => .err
            | some _ => .ok { s1 with heap := s1.heap.free a }
    | .store p v =>
        match eval s p with
        | none => .err
        | some (a, s1) =>
            match eval s1 v with
            | none => .err
            | some (bv, s2) =>
                match s2.heap.size a with
                | none => .err
                | some n =>
                    if n > 0 then .ok { s2 with heap := s2.heap.store a bv }
                    else .err
    | .ite c t e =>
        match eval s c with
        | none => .err
        | some (0, s1) => run gas s1 e
        | some (_, s1) => run gas s1 t
    | .while c body =>
        if gas = 0 then .timeout
        else
          match eval s c with
          | none => .err
          | some (0, s1) => .ok s1
          | some (_, s1) =>
              match run (gas - 1) s1 body with
              | .ok s2 => exec (gas - 1) s2 (.while c body)
              | .err => .err
              | .timeout => .timeout
  termination_by i => (gas, sizeOf i)

  /-- 顺序执行一个程序。 -/
  def run (gas : Nat) (s : State) : Program → Outcome
    | [] => .ok s
    | i :: rest =>
        match exec gas s i with
        | .ok s1 => run gas s1 rest
        | .err => .err
        | .timeout => .timeout
  termination_by p => (gas, sizeOf p)
end

/-- `exec` 在 `while` 指令上的单步展开（只展开一次，不递归展开内层循环）。
    用于在 soundness 证明中安全地推进一层 `while`，避免 `simp [exec]` 对
    递归的 `while` 分支无限展开。 -/
theorem exec_while_eq (gas : Nat) (s : State) (c : Expr) (body : Program) :
    exec gas s (.while c body) =
      (if gas = 0 then .timeout else
        match eval s c with
        | none => .err
        | some (0, s1) => .ok s1
        | some (_, s1) =>
            match run (gas - 1) s1 body with
            | .ok s2 => exec (gas - 1) s2 (.while c body)
            | .err => .err
            | .timeout => .timeout) := by
  rw [exec.eq_def]

end NsoarVer.Core
