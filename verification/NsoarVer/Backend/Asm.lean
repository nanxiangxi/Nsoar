import NsoarVer.Core.Semantics

namespace NsoarVer.Backend

open NsoarVer.Core

/-- 低层栈机指令。堆操作仍是语言级原语；后续 x86-64 后端再映射到
    真实指令/运行时调用。 -/
inductive AI where
  | pushConst (n : Nat)
  | pushVar (x : Nat)
  | popVar (x : Nat)
  | add
  | load
  | alloc
  | free
  | store

/-- 结构化栈机程序：顺序、条件分支。表达式编译只产生 `seq`。 -/
inductive AProg where
  | nil
  | seq (i : AI) (rest : AProg)
  | ifZero (t e : AProg)

namespace AProg

/-- 顺序连接两个程序。 -/
def append : AProg → AProg → AProg
  | .nil, q => q
  | .seq i r, q => .seq i (r.append q)
  | .ifZero t e, q => .ifZero (t.append q) (e.append q)

end AProg

structure AState where
  stack : List Nat
  env : Nat → Nat
  heap : Heap

def AState.ofState (s : State) : AState :=
  { stack := [], env := s.env, heap := s.heap }

inductive AOutcome where
  | ok (s : AState)
  | err

/-- 单条指令。栈顶约定：
    - `store` 期望 `v :: p :: rest`（p 在 v 下面）；
    - `add` 期望 `b :: a :: rest`，计算 a+b。 -/
def astep : AI → AState → AOutcome
  | .pushConst n, s => .ok { s with stack := n :: s.stack }
  | .pushVar x, s => .ok { s with stack := s.env x :: s.stack }
  | .popVar x, s =>
      match s.stack with
      | v :: tl => .ok { s with stack := tl, env := fun y => if y = x then v else s.env y }
      | [] => .err
  | .add, s =>
      match s.stack with
      | b :: a :: tl => .ok { s with stack := (a + b) :: tl }
      | _ => .err
  | .load, s =>
      match s.stack with
      | p :: tl =>
          match s.heap.size p with
          | some n => if n > 0 then .ok { s with stack := s.heap.mem p :: tl } else .err
          | none => .err
      | [] => .err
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
  | .store, s =>
      match s.stack with
      | v :: p :: tl =>
          match s.heap.size p with
          | some n =>
              if n > 0 then .ok { s with heap := s.heap.store p v, stack := tl }
              else .err
          | none => .err
      | _ => .err

/-- 栈机执行（结构化递归，无 fuel；循环在后续里程碑加入）。 -/
def runA : AProg → AState → AOutcome
  | .nil, s => .ok s
  | .seq i rest, s =>
      match astep i s with
      | .ok s1 => runA rest s1
      | .err => .err
  | .ifZero t e, s =>
      match s.stack with
      | c :: tl =>
          if c = 0 then runA e { s with stack := tl } else runA t { s with stack := tl }
      | [] => .err

end NsoarVer.Backend
