namespace NsoarVer.Core

/-- Core 值的静态类型。M0 只区分标量与拥有型指针令牌。 -/
inductive Ty where
  | i64
  | ptr
  deriving DecidableEq, Repr

/-- 表达式。`alloc n` 产生一个新对象并返回拥有型指针。 -/
inductive Expr where
  | const (n : Nat)
  | var (x : Nat)
  | add (a b : Expr)
  | load (p : Expr)
  | alloc (n : Expr)
  deriving DecidableEq, Repr

/-- 语句。控制流是结构化的；循环在语义中消耗 fuel。 -/
inductive Instr where
  | set (x : Nat) (e : Expr)
  | free (e : Expr)
  | store (p v : Expr)
  | ite (c : Expr) (t e : List Instr)
  | while (c : Expr) (body : List Instr)
  | skip

abbrev Program := List Instr

end NsoarVer.Core
