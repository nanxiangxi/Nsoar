import NsoarVer.Core.Lemmas

/-!
# B7（第一阶段）：字符串 ARC（语法、语义、检查器）

本层是自包含的字符串垂直切片：

- 字符串对象 `SObj` 保存引用计数 `rc` 与字节内容 `bytes`；
- 变量可以持有引用；`dupStr` 显式复制引用（retain），`releaseStr` 释放
  一个引用（rc 归零时回收对象）；
- 检查器按**逐引用**跟踪 `live` 变量表：每个 live 变量恰好持有一个引用，
  `dupStr` 新增一个 live 变量，`releaseStr` 消耗一个 live 变量；出口要求
  `live` 为空，因此所有引用都恰好释放一次；
- 静态长度 `slen` 用于 `strGet` 的无越界证明；`concatStr` 的长度是两段
  长度之和。

本层不含函数调用/结构体/Map/循环；这些是后续批次。**不**宣称 M1-B 或
M1 完成。
-/

namespace NsoarVer.CoreStr

open NsoarVer.Core

/-! ## 字符串对象与堆 -/

/-- 字符串对象：引用计数 + 字节内容。 -/
structure SObj where
  rc : Nat
  bytes : List Nat
  deriving DecidableEq, Repr

/-- 字符串堆：地址 → 字符串对象，单调分配指针。 -/
structure SHeap where
  strs : Nat → Option SObj
  next : Nat

def SHeap.allocStr (h : SHeap) (bs : List Nat) : Nat × SHeap :=
  (h.next, { strs := fun a => if a = h.next then some { rc := 1, bytes := bs } else h.strs a
             next := h.next + 1 })

def SHeap.freeStr (h : SHeap) (a : Nat) : SHeap :=
  { h with strs := fun b => if b = a then none else h.strs b }

def SHeap.setStr (h : SHeap) (a : Nat) (o : SObj) : SHeap :=
  { h with strs := fun b => if b = a then some o else h.strs b }

/-- 运行状态：堆 + 环境。 -/
structure SState where
  heap : SHeap
  env : Nat → Nat

def SState.setVar (s : SState) (x v : Nat) : SState :=
  { s with env := fun y => if y = x then v else s.env y }

def SState.withHeap (s : SState) (h : SHeap) : SState :=
  { s with heap := h }

def SState.allocStrTo (s : SState) (x : Nat) (bs : List Nat) : SState :=
  { heap := (s.heap.allocStr bs).2, env := (s.setVar x s.heap.next).env }

/-- 把字节串重复 `n` 次。 -/
def repeatBytes : Nat → List Nat → List Nat
  | 0, _ => []
  | n + 1, bs => bs ++ repeatBytes n bs

theorem repeatBytes_length (n : Nat) (bs : List Nat) :
    (repeatBytes n bs).length = n * bs.length := by
  induction n with
  | zero => simp [repeatBytes]
  | succ n ih =>
      simp [repeatBytes, ih, Nat.succ_mul]
      omega

/-! ## 指令 -/

inductive SInstr where
  | newStr (x : Nat) (bs : List Nat)
  | dupStr (x y : Nat)
  | releaseStr (x : Nat)
  | concatStr (x a b : Nat)
  | cloneStr (x a : Nat)
  | strEq (x a b : Nat)
  | strIsEmpty (x a : Nat)
  | repeatStr (x a n : Nat)
  | strLen (x a : Nat)
  | strGet (x a i : Nat)
  | scalSet (x v : Nat)

structure SModule where
  main : List SInstr
  mainResult : Nat

/-! ## 语义 -/

/-- 单步执行；缺失对象/越界/悬垂返回 `none`。 -/
def stepS (s : SState) : SInstr → Option SState
  | .newStr x bs => some (s.allocStrTo x bs)
  | .dupStr x y =>
      match s.heap.strs (s.env y) with
      | some o =>
          some { heap := s.heap.setStr (s.env y) { o with rc := o.rc + 1 },
                 env := (s.setVar x (s.env y)).env }
      | none => none
  | .releaseStr x =>
      match s.heap.strs (s.env x) with
      | some o =>
          if o.rc = 1 then
            some { s with heap := s.heap.freeStr (s.env x) }
          else
            some { s with heap := s.heap.setStr (s.env x) { o with rc := o.rc - 1 } }
      | none => none
  | .cloneStr x a =>
      match s.heap.strs (s.env a) with
      | some o => some (s.allocStrTo x o.bytes)
      | none => none
  | .strEq x a b =>
      match s.heap.strs (s.env a), s.heap.strs (s.env b) with
      | some oa, some ob =>
          some (s.setVar x (if oa.bytes = ob.bytes then 1 else 0))
      | _, _ => none
  | .strIsEmpty x a =>
      match s.heap.strs (s.env a) with
      | some o => some (s.setVar x (if o.bytes = [] then 1 else 0))
      | none => none
  | .repeatStr x a n =>
      match s.heap.strs (s.env a) with
      | some o => some (s.allocStrTo x (repeatBytes n o.bytes))
      | none => none
  | .concatStr x a b =>
      match s.heap.strs (s.env a), s.heap.strs (s.env b) with
      | some oa, some ob => some (s.allocStrTo x (oa.bytes ++ ob.bytes))
      | _, _ => none
  | .strLen x a =>
      match s.heap.strs (s.env a) with
      | some o => some (s.setVar x o.bytes.length)
      | none => none
  | .strGet x a i =>
      match s.heap.strs (s.env a) with
      | some o =>
          match o.bytes[i]? with
          | some v => some (s.setVar x v)
          | none => none
      | none => none
  | .scalSet x v => some (s.setVar x v)

def runProgS (s : SState) : List SInstr → Option SState
  | [] => some s
  | i :: rest =>
      match stepS s i with
      | none => none
      | some s1 => runProgS s1 rest

def initS : SState :=
  { heap := { strs := fun _ => none, next := 0 }, env := fun _ => 0 }

def runModuleS (m : SModule) : Option (Nat × SState) :=
  match runProgS initS m.main with
  | some s => some (s.env m.mainResult, s)
  | none => none

def runValueS (m : SModule) : Option Nat :=
  (runModuleS m).map Prod.fst

/-! ## 检查器 -/

/-- 静态长度查询。 -/
def lenOfS : List (Nat × Nat) → Nat → Nat
  | [], _ => 0
  | (p, n) :: rest, x => if p = x then n else lenOfS rest x

def setLenS : List (Nat × Nat) → Nat → Nat → List (Nat × Nat)
  | [], x, n => [(x, n)]
  | (p, m) :: rest, x, n =>
      if p = x then (x, n) :: rest else (p, m) :: setLenS rest x n

def removeLen : List (Nat × Nat) → Nat → List (Nat × Nat)
  | [], _ => []
  | (p, n) :: rest, x => if p = x then rest else (p, n) :: removeLen rest x

structure SCState where
  live : Vars
  slen : List (Nat × Nat)
  deriving DecidableEq, Repr

def SCState.empty : SCState := ⟨[], []⟩

def SCState.addLive (c : SCState) (x n : Nat) : SCState :=
  { c with live := addVar c.live x, slen := setLenS c.slen x n }

def SCState.removeLive (c : SCState) (x : Nat) : SCState :=
  { c with live := eraseVar c.live x, slen := removeLen c.slen x }

def bindableS (c : SCState) (x : Nat) : Bool :=
  !has c.live x

def checkInstrS (c : SCState) : SInstr → Option SCState
  | .newStr x bs =>
      if bindableS c x then some (c.addLive x bs.length) else none
  | .dupStr x y =>
      if has c.live y && bindableS c x then
        some (c.addLive x (lenOfS c.slen y))
      else none
  | .releaseStr x =>
      if has c.live x then some (c.removeLive x) else none
  | .cloneStr x a =>
      if has c.live a && bindableS c x then
        some (c.addLive x (lenOfS c.slen a))
      else none
  | .strEq x a b =>
      if has c.live a && has c.live b && bindableS c x then some c else none
  | .strIsEmpty x a =>
      if has c.live a && bindableS c x then some c else none
  | .repeatStr x a n =>
      if has c.live a && bindableS c x then
        some (c.addLive x (n * lenOfS c.slen a))
      else none
  | .concatStr x a b =>
      if has c.live a && has c.live b && bindableS c x then
        some (c.addLive x (lenOfS c.slen a + lenOfS c.slen b))
      else none
  | .strLen x a =>
      if has c.live a && bindableS c x then some c else none
  | .strGet x a i =>
      if has c.live a && bindableS c x && i < lenOfS c.slen a then some c else none
  | .scalSet x _ =>
      if bindableS c x then some c else none

def checkProgS (c : SCState) : List SInstr → Option SCState
  | [] => some c
  | i :: rest =>
      match checkInstrS c i with
      | none => none
      | some c1 => checkProgS c1 rest

def nilBS : List Nat → Bool
  | [] => true
  | _ :: _ => false

def checkModuleS (m : SModule) : Bool :=
  match checkProgS SCState.empty m.main with
  | some c => nilBS c.live
  | none => false

end NsoarVer.CoreStr
