import NsoarVer.Core.Lemmas

/-!
# B6（M1-B 第一批）：拥有型动态数组（语法、语义、检查器）

本层是自包含的数组垂直切片，不依赖 `Core/Fn.lean` 的标量函数层：

- 堆 `AHeap` 同时保存两类对象：普通拥有型对象（`objs : Nat → Option Nat`，
  地址 → 载荷）与数组对象（`arrs : Nat → Option ArrObj`，地址 → 容量/元素表）。
  所有分配共用一个 `next` 递增器，因此对象地址与数组地址天然互异。
- 数组元素是**拥有型指针**：数组持有一组元素地址；`ArrGet` 返回元素地址的
  **借用**视图；`ArrPush`/`ArrSet` 把拥有型变量转移进数组；`ArrFree` 释放数组
  及其全部元素。
- 语义 `stepA`/`runProgA` 在越界、使用已释放对象/数组、访问不存在元素时返回
  `none`（错误）。
- 检查器 `checkInstrA`/`checkProgA`/`checkModuleA` 维护所有权状态：
  `owned`（拥有型对象变量）、`arrays`（拥有型数组变量）、`borrow`（元素借用，
  带来源数组）、`scal`（标量）、`alen`（数组静态长度，用于证明无越界）。
  出口要求 `owned`、`arrays` 与借用变量全部为空。

本批不含循环/函数调用（见 README 的 B6 边界说明）；`push` 会自动增长容量。
-/

namespace NsoarVer.CoreArr

open NsoarVer.Core

/-! ## 数组对象与堆 -/

/-- 一个数组对象：容量 + 元素指针表。`elems` 的顺序即下标顺序。 -/
structure ArrObj where
  cap : Nat
  elems : List Nat
  deriving DecidableEq, Repr

/-- 数组层堆：普通对象表、数组表、全局分配指针。 -/
structure AHeap where
  objs : Nat → Option Nat
  arrs : Nat → Option ArrObj
  next : Nat

/-- 分配一个普通对象（载荷 `v`），返回地址与新堆。 -/
def AHeap.allocObj (h : AHeap) (v : Nat) : Nat × AHeap :=
  (h.next, { objs := fun a => if a = h.next then some v else h.objs a
             arrs := h.arrs
             next := h.next + 1 })

/-- 分配一个空数组（初始容量 `cap`），返回地址与新堆。 -/
def AHeap.allocArr (h : AHeap) (cap : Nat) : Nat × AHeap :=
  (h.next, { objs := h.objs
             arrs := fun a => if a = h.next then some { cap := cap, elems := [] } else h.arrs a
             next := h.next + 1 })

/-- 释放一个普通对象。 -/
def AHeap.freeObj (h : AHeap) (a : Nat) : AHeap :=
  { h with objs := fun b => if b = a then none else h.objs b }

/-- 覆盖一个数组对象（用于 push/set 更新元素表）。 -/
def AHeap.setArr (h : AHeap) (a : Nat) (o : ArrObj) : AHeap :=
  { h with arrs := fun b => if b = a then some o else h.arrs b }

/-- 清除数组元数据（释放数组本体）。 -/
def AHeap.freeArrMeta (h : AHeap) (a : Nat) : AHeap :=
  { h with arrs := fun b => if b = a then none else h.arrs b }

/-- 依次释放一组对象地址。 -/
def AHeap.freeElems (h : AHeap) : List Nat → AHeap
  | [] => h
  | e :: es => (h.freeObj e).freeElems es

/-- 运行状态：堆 + 环境。 -/
structure AState where
  heap : AHeap
  env : Nat → Nat

def AState.setVar (s : AState) (x v : Nat) : AState :=
  { s with env := fun y => if y = x then v else s.env y }

/-- 用新堆替换旧堆。 -/
def AState.withHeap (s : AState) (h : AHeap) : AState :=
  { s with heap := h }

/-- 分配一个对象并把地址绑定到 `x`。 -/
def AState.allocObjTo (s : AState) (x v : Nat) : AState :=
  { heap := (s.heap.allocObj v).2, env := (s.setVar x s.heap.next).env }

/-- 分配一个数组并把地址绑定到 `x`。 -/
def AState.allocArrTo (s : AState) (x cap : Nat) : AState :=
  { heap := (s.heap.allocArr cap).2, env := (s.setVar x s.heap.next).env }

/-- 更新数组对象（push/set 用）。 -/
def AState.setArrObj (s : AState) (a : Nat) (o : ArrObj) : AState :=
  { s with heap := s.heap.setArr a o }

/-- 先释放旧元素，再更新数组对象（set 用）。 -/
def AState.setArrFreeObj (s : AState) (old a : Nat) (o : ArrObj) : AState :=
  { s with heap := (s.heap.freeObj old).setArr a o }

/-- 释放数组及其全部元素。 -/
def AState.freeArrObj (s : AState) (a : Nat) (o : ArrObj) : AState :=
  { s with heap := (s.heap.freeElems o.elems).freeArrMeta a }

/-- 原地释放一个对象。 -/
def AState.freeObjAt (s : AState) (a : Nat) : AState :=
  { s with heap := s.heap.freeObj a }

/-! ## 指令 -/

/-- 数组层指令。

- `newObj x v`：分配携带载荷 `v` 的拥有型对象并绑定到 `x`；
- `newArr x cap`：分配空数组并绑定到 `x`（容量提示 `cap`）；
- `arrLen x a`：把数组 `a` 的当前长度写入标量 `x`；
- `arrGet x a i`：越界检查后把元素 `i` 的**借用**视图绑定到 `x`；
- `arrPush a e`：把拥有型对象变量 `e` 转移进数组末尾（自动扩容）；
- `arrSet a i e`：释放原元素并转移拥有型对象变量 `e` 到下标 `i`；
- `arrFree a`：释放数组及其全部元素（要求无来自 `a` 的借用）；
- `freeObj e`：释放一个拥有型对象变量；
- `readObj x p`：读取拥有/借用对象的载荷到标量 `x`；
- `scalSet x v`：标量赋值；
- `ret`：本层程序没有中途返回，正常跑完即为返回。
-/
inductive AInstr where
  | newObj (x : Nat) (v : Nat)
  | newArr (x : Nat) (cap : Nat)
  | arrLen (x : Nat) (a : Nat)
  | arrGet (x : Nat) (a : Nat) (i : Nat)
  | arrPush (a : Nat) (e : Nat)
  | arrSet (a : Nat) (i : Nat) (e : Nat)
  | arrFree (a : Nat)
  | freeObj (e : Nat)
  | readObj (x : Nat) (p : Nat)
  | scalSet (x : Nat) (v : Nat)
  deriving DecidableEq, Repr

structure AModule where
  main : List AInstr
  mainResult : Nat

/-! ## 语义 -/

/-- 单步执行。任何越界/悬垂/缺失都返回 `none`。 -/
def stepA (s : AState) : AInstr → Option AState
  | .newObj x v => some (s.allocObjTo x v)
  | .newArr x cap => some (s.allocArrTo x cap)
  | .arrLen x a =>
      match s.heap.arrs (s.env a) with
      | some o => some (s.setVar x o.elems.length)
      | none => none
  | .arrGet x a i =>
      match s.heap.arrs (s.env a) with
      | some o =>
          match o.elems[i]? with
          | some e => some (s.setVar x e)
          | none => none
      | none => none
  | .arrPush a e =>
      match s.heap.arrs (s.env a) with
      | some o =>
          some (s.setArrObj (s.env a) { o with elems := o.elems ++ [s.env e] })
      | none => none
  | .arrSet a i e =>
      match s.heap.arrs (s.env a) with
      | some o =>
          match o.elems[i]? with
          | some old =>
              some (s.setArrFreeObj old (s.env a)
                      { o with elems := o.elems.set i (s.env e) })
          | none => none
      | none => none
  | .arrFree a =>
      match s.heap.arrs (s.env a) with
      | some o => some (s.freeArrObj (s.env a) o)
      | none => none
  | .freeObj e =>
      match s.heap.objs (s.env e) with
      | some _ => some (s.freeObjAt (s.env e))
      | none => none
  | .readObj x p =>
      match s.heap.objs (s.env p) with
      | some v => some (s.setVar x v)
      | none => none
  | .scalSet x v => some (s.setVar x v)

/-- 顺序执行一段程序。 -/
def runProgA (s : AState) : List AInstr → Option AState
  | [] => some s
  | i :: rest =>
      match stepA s i with
      | none => none
      | some s1 => runProgA s1 rest

/-- 空堆、全 0 环境。 -/
def initA : AState :=
  { heap := { objs := fun _ => none, arrs := fun _ => none, next := 0 }
    env := fun _ => 0 }

/-- 模块入口：执行 `main`，读取 `mainResult`。 -/
def runModuleA (m : AModule) : Option (Nat × AState) :=
  match runProgA initA m.main with
  | some s => some (s.env m.mainResult, s)
  | none => none

def runValueA (m : AModule) : Option Nat :=
  (runModuleA m).map Prod.fst

/-! ## 检查器状态与辅助 -/

/-- 借用变量名表。 -/
def borrowVars (l : List (Nat × Nat)) : Vars := l.map (fun p => p.1)

/-- 借用来源数组名表。 -/
def borrowSrcs (l : List (Nat × Nat)) : Vars := l.map (fun p => p.2)

/-- 删除一个借用变量的全部借用项。 -/
def eraseBorrowVar (l : List (Nat × Nat)) (x : Nat) : List (Nat × Nat) :=
  l.filter (fun p => !decide (p.1 = x))

/-- 静态长度查询（缺省 0；只对 `arrays` 中的变量有语义）。 -/
def lenOf : List (Nat × Nat) → Nat → Nat
  | [], _ => 0
  | (p, n) :: rest, x => if p = x then n else lenOf rest x

/-- 更新/插入一个数组的静态长度。 -/
def setLen : List (Nat × Nat) → Nat → Nat → List (Nat × Nat)
  | [], x, n => [(x, n)]
  | (p, m) :: rest, x, n =>
      if p = x then (x, n) :: rest else (p, m) :: setLen rest x n

/-- 所有权检查器状态。标量不需要跟踪（无所有权语义），只需在借用视图被覆盖时
    从 `borrow` 中删除对应变量。 -/
structure ACState where
  owned : Vars
  arrays : Vars
  borrow : List (Nat × Nat)
  alen : List (Nat × Nat)
  deriving DecidableEq, Repr

def ACState.empty : ACState := ⟨[], [], [], []⟩

def ACState.addOwned (c : ACState) (x : Nat) : ACState :=
  { c with owned := addVar c.owned x
           borrow := eraseBorrowVar c.borrow x }

def ACState.addArray (c : ACState) (x : Nat) : ACState :=
  { c with arrays := addVar c.arrays x
           borrow := eraseBorrowVar c.borrow x
           alen := setLen c.alen x 0 }

def ACState.addScalar (c : ACState) (x : Nat) : ACState :=
  { c with borrow := eraseBorrowVar c.borrow x }

def ACState.addBorrow (c : ACState) (x a : Nat) : ACState :=
  { c with borrow := (x, a) :: eraseBorrowVar c.borrow x }

def ACState.transfer (c : ACState) (e : Nat) : ACState :=
  { c with owned := eraseVar c.owned e }

def ACState.pushLen (c : ACState) (a : Nat) : ACState :=
  { c with alen := setLen c.alen a (lenOf c.alen a + 1) }

/-- 是否可把 `x` 绑定成拥有型资源（对象或数组）：不得已是 owned 或数组。
    已有的标量/借用视图可直接丢弃。 -/
def bindable (c : ACState) (x : Nat) : Bool :=
  !has c.owned x && !has c.arrays x

/-- 单条指令的检查。 -/
def checkInstrA (c : ACState) : AInstr → Option ACState
  | .newObj x _ =>
      if bindable c x then some (c.addOwned x) else none
  | .newArr x _ =>
      if bindable c x then some (c.addArray x) else none
  | .arrLen x a =>
      if has c.arrays a && bindable c x then some (c.addScalar x) else none
  | .arrGet x a i =>
      if has c.arrays a && bindable c x && i < lenOf c.alen a then
        some (c.addBorrow x a)
      else none
  | .arrPush a e =>
      if has c.arrays a && has c.owned e then
        some ((c.transfer e).pushLen a)
      else none
  | .arrSet a i e =>
      if has c.arrays a && has c.owned e && i < lenOf c.alen a
          && !has (borrowSrcs c.borrow) a then
        some (c.transfer e)
      else none
  | .arrFree a =>
      if has c.arrays a && !has (borrowSrcs c.borrow) a then
        some { c with arrays := eraseVar c.arrays a }
      else none
  | .freeObj e =>
      if has c.owned e then some (c.transfer e) else none
  | .readObj x p =>
      if (has c.owned p || has (borrowVars c.borrow) p) && bindable c x then
        some (c.addScalar x)
      else none
  | .scalSet x _ =>
      if bindable c x then some (c.addScalar x) else none

/-- 顺序检查一段程序。 -/
def checkProgA (c : ACState) : List AInstr → Option ACState
  | [] => some c
  | i :: rest =>
      match checkInstrA c i with
      | none => none
      | some c1 => checkProgA c1 rest

/-- 可计算的“是否为空表”。 -/
def nilB : List Nat → Bool
  | [] => true
  | _ :: _ => false

/-- 模块检查：入口状态为空；正常退出时拥有型对象、数组、借用变量都为空。 -/
def checkModuleA (m : AModule) : Bool :=
  match checkProgA ACState.empty m.main with
  | some c => nilB c.owned && nilB c.arrays && nilB (borrowVars c.borrow)
  | none => false

end NsoarVer.CoreArr
