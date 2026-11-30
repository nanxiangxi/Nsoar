import NsoarVer.Core.Semantics

namespace NsoarVer.Core

/-- 有限变量集合（允许重复的 list 表示；检查器保持无重复）。 -/
abbrev Vars := List Nat

/-- 可计算的成员测试（用于让 `decide` 能真正归约检查器）。 -/
def memB (x : Nat) : List Nat → Bool
  | [] => false
  | y :: ys => (x == y) || memB x ys

@[simp] theorem memB_eq_true {xs : Vars} {x : Nat} : memB x xs = true ↔ x ∈ xs := by
  induction xs with
  | nil => simp [memB]
  | cons y ys ih =>
      simp [memB, Bool.or_eq_true, beq_iff_eq, ih, List.mem_cons]

def has (xs : Vars) (x : Nat) : Bool := memB x xs

def addVar (xs : Vars) (x : Nat) : Vars :=
  if has xs x then xs else x :: xs

def eraseVar (xs : Vars) (x : Nat) : Vars :=
  xs.filter (fun y => decide (y ≠ x))

/-- `live` 同时是“拥有型指针集合”：本垂直切片禁止指针别名/拷贝，
    所以每个存活指针恰好是一个变量。`scal` 是标量变量。 -/
structure CState where
  live : Vars
  scal : Vars
  deriving DecidableEq, Repr

def CState.empty : CState := ⟨[], []⟩

def CState.ty (st : CState) (x : Nat) : Option Ty :=
  if has st.live x then some .ptr
  else if has st.scal x then some .i64
  else none

/-- 表达式的静态类型。`alloc` 只允许直接出现在 `set` 的右值位置。 -/
def checkExpr (st : CState) : Expr → Option Ty
  | .const _ => some .i64
  | .var x => st.ty x
  | .add a b =>
      if checkExpr st a = some .i64 && checkExpr st b = some .i64 then some .i64 else none
  | .load p =>
      if checkExpr st p = some .ptr then some .i64 else none
  | .alloc _ => none

def positiveConst : Expr → Bool
  | .const n => n > 0
  | _ => false

/-- 重新绑定一个变量。拥有型指针不能被覆盖（会泄漏）；指针只能由 alloc 产生。 -/
def checkSet (st : CState) (x : Nat) (e : Expr) : Option CState :=
  if has st.live x then none
  else
    match e with
    | .alloc n =>
        if checkExpr st n = some .i64 && positiveConst n then
          some {
            live := addVar (eraseVar st.live x) x
            scal := eraseVar st.scal x
          }
        else none
    | _ =>
        if checkExpr st e = some .i64 then
          some {
            live := eraseVar st.live x
            scal := addVar (eraseVar st.scal x) x
          }
        else none

def checkFree (st : CState) (e : Expr) : Option CState :=
  match e with
  | .var x =>
      if has st.live x then
        some {
          live := eraseVar st.live x
          scal := eraseVar st.scal x
        }
      else none
  | _ => none

def checkStore (st : CState) (p v : Expr) : Option CState :=
  match p with
  | .var x =>
      if has st.live x && checkExpr st v = some .i64 then some st else none
  | _ => none

mutual
  def checkInstr (st : CState) : Instr → Option CState
    | .skip => some st
    | .set x e => checkSet st x e
    | .free e => checkFree st e
    | .store p v => checkStore st p v
    | .ite c t e =>
        if checkExpr st c = some .i64 then
          match checkProgram st t, checkProgram st e with
          | some st1, some st2 => if st1 = st2 then some st1 else none
          | _, _ => none
        else none
    | .while c body =>
        -- 保守循环不变式：条件为标量，且循环体检查后状态**原地保持**。
        -- 这样每次迭代都从同一 CState 出发，堆/存活集合在每轮进出时一致；
        -- 出口状态就是入口状态，循环不改变静态类型约定。
        if checkExpr st c = some .i64 then
          match checkProgram st body with
          | some st' => if st' = st then some st else none
          | none => none
        else none

  def checkProgram (st : CState) : Program → Option CState
    | [] => some st
    | i :: rest =>
        match checkInstr st i with
        | none => none
        | some st1 => checkProgram st1 rest
end

/-- 程序通过检查：每条出口都没有仍存活的拥有型指针。 -/
def check (p : Program) : Bool :=
  match checkProgram CState.empty p with
  | some st => st.live.isEmpty
  | none => false

/-! ## 无循环判定（后端 LIR/x86 子集只覆盖无 `while` 的程序） -/

mutual
  /-- 可计算的“指令不含 `while`”判定。 -/
  def noWhileI : Instr → Bool
    | .while _ _ => false
    | .ite _ t e => noWhile t && noWhile e
    | _ => true

  /-- 可计算的“程序不含 `while`”判定。 -/
  def noWhile : Program → Bool
    | [] => true
    | i :: rest => noWhileI i && noWhile rest
end

@[simp] theorem noWhileI_while (c : Expr) (body : Program) :
    noWhileI (.while c body) = false := rfl
@[simp] theorem noWhileI_ite (c : Expr) (t e : Program) :
    noWhileI (.ite c t e) = (noWhile t && noWhile e) := rfl
@[simp] theorem noWhileI_skip : noWhileI .skip = true := rfl
@[simp] theorem noWhile_nil : noWhile [] = true := rfl
@[simp] theorem noWhile_cons (i : Instr) (rest : Program) :
    noWhile (i :: rest) = (noWhileI i && noWhile rest) := rfl

/-- 无循环程序在任意 fuel 下都不会超时：燃料只被 `while` 消耗。 -/
theorem noWhile_no_timeout (n : Nat) :
    (∀ (i : Instr), sizeOf i ≤ n → noWhileI i = true →
        ∀ (gas : Nat) (s : State), exec gas s i ≠ .timeout) ∧
    (∀ (p : Program), sizeOf p ≤ n → noWhile p = true →
        ∀ (gas : Nat) (s : State), run gas s p ≠ .timeout) := by
  induction n using Nat.strongRecOn with
  | _ n ih =>
    constructor
    · intro i hi hnw gas s hto
      cases i with
      | skip => simp [exec] at hto
      | set x e =>
          simp only [exec] at hto
          cases he : eval s e with
          | none => simp [he] at hto
          | some p =>
              rcases p with ⟨v, s1⟩
              simp [he] at hto
      | free e =>
          simp only [exec] at hto
          cases he : eval s e with
          | none => simp [he] at hto
          | some p =>
              rcases p with ⟨a, s1⟩
              cases hsz : s1.heap.size a with
              | none => simp [he, hsz] at hto
              | some m => simp [he, hsz] at hto
      | store p v =>
          simp only [exec] at hto
          cases hp : eval s p with
          | none => simp [hp] at hto
          | some pp =>
              rcases pp with ⟨a, s1⟩
              cases hv : eval s1 v with
              | none => simp [hp, hv] at hto
              | some pv =>
                  rcases pv with ⟨bv, s2⟩
                  cases hsz : s2.heap.size a with
                  | none => simp [hp, hv, hsz] at hto
                  | some m =>
                      by_cases hpos : m > 0 <;> simp [hp, hv, hsz, hpos] at hto
      | ite cond t e =>
          have hnw' := hnw
          simp only [noWhileI, Bool.and_eq_true] at hnw'
          obtain ⟨hnt, hne⟩ := hnw'
          have hts : sizeOf t < n := by
            have : sizeOf t < sizeOf (Instr.ite cond t e) := by simp +arith
            omega
          have hes : sizeOf e < n := by
            have : sizeOf e < sizeOf (Instr.ite cond t e) := by simp +arith
            omega
          simp only [exec] at hto
          cases hc : eval s cond with
          | none => simp [hc] at hto
          | some pc =>
              rcases pc with ⟨v, s1⟩
              cases v with
              | zero =>
                  simp [hc] at hto
                  exact (ih (sizeOf e) hes).2 e (Nat.le_refl _) hne gas s1 hto
              | succ v =>
                  simp [hc] at hto
                  exact (ih (sizeOf t) hts).2 t (Nat.le_refl _) hnt gas s1 hto
      | «while» cond body =>
          simp at hnw
    · intro p hp hnw gas s hto
      cases p with
      | nil => simp [run] at hto
      | cons i rest =>
          have hnw' := hnw
          simp only [noWhile, Bool.and_eq_true] at hnw'
          obtain ⟨hnwi, hnwr⟩ := hnw'
          have hisz : sizeOf i < n := by
            have : sizeOf i < sizeOf (i :: rest) := by simp +arith
            omega
          have hrsz : sizeOf rest < n := by
            have : sizeOf rest < sizeOf (i :: rest) := by simp +arith
            omega
          simp only [run] at hto
          cases he : exec gas s i with
          | err => simp [he] at hto
          | timeout =>
              exact (ih (sizeOf i) hisz).1 i (Nat.le_refl _) hnwi gas s he
          | ok s1 =>
              simp [he] at hto
              exact (ih (sizeOf rest) hrsz).2 rest (Nat.le_refl _) hnwr gas s1 hto

end NsoarVer.Core
