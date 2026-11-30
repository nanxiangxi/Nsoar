import NsoarVer.Core.Lemmas

namespace NsoarVer.CoreFn

open NsoarVer.Core

/-- 标量函数调用的指令集（M1-A 第一步）。 -/
inductive FInstr where
  | base (i : Instr)
  | call (f : Nat) (args : List Expr) (x : Nat)
  | ret (e : Expr)

/-- 一个函数：参数是标量名，`result` 是返回变量，函数体以 `ret` 结束。
    M1-A 第一步只处理标量参数/返回值；指针与所有权契约随后扩展。 -/
structure Fun where
  name : Nat
  params : List Nat
  result : Nat
  body : List FInstr

structure Module where
  funs : List Fun
  main : List FInstr
  mainResult : Nat

def lookupFun : List Fun → Nat → Option Fun
  | [], _ => none
  | g :: gs, f => if g.name = f then some g else lookupFun gs f

/-- 按位置绑定形参；未绑定的名字默认 0（检查器会拒绝未初始化使用）。 -/
def lookupParam : List Nat → List Nat → Nat → Option Nat
  | [], _, _ => none
  | p :: ps, v :: vs, y => if y = p then some v else lookupParam ps vs y
  | _ :: ps, [], y => lookupParam ps [] y

def bindParams (ps vs : List Nat) : Nat → Nat :=
  fun y => (lookupParam ps vs y).getD 0

def evalArgs : List Expr → State → Option (List Nat × State)
  | [], s => some ([], s)
  | e :: es, s =>
      match eval s e with
      | none => none
      | some (v, s1) =>
          match evalArgs es s1 with
          | none => none
          | some (vs, s2) => some (v :: vs, s2)

inductive FOutcome where
  | ret (v : Nat) (s : State)
  | err
  | timeout

/-- 大步调用语义。`gas` 同时约束循环和递归调用；调用消耗 1。 -/
def runBody (gas : Nat) (m : Module) : State → List FInstr → FOutcome
  | _, [] => .err
  | s, .ret e :: _ =>
      match eval s e with
      | none => .err
      | some (v, s1) => .ret v s1
  | s, .base i :: rest =>
      match exec gas s i with
      | .ok s1 => runBody gas m s1 rest
      | .err => .err
      | .timeout => .timeout
  | s, .call f args x :: rest =>
      if gas = 0 then .timeout
      else
        match evalArgs args s with
        | none => .err
        | some (vals, s1) =>
            match lookupFun m.funs f with
            | none => .err
            | some fn =>
                if vals.length ≠ fn.params.length then .err
                else
                  let calleeState : State :=
                    { s1 with env := bindParams fn.params vals }
                  match runBody (gas - 1) m calleeState fn.body with
                  | .ret v s2 =>
                      let callerEnv := s.env
                      let s3 : State :=
                        { s2 with env := fun y => if y = x then v else callerEnv y }
                      runBody gas m s3 rest
                  | .err => .err
                  | .timeout => .timeout
termination_by _ prog => (gas, sizeOf prog)

/-- 模块入口：空的堆、全 0 环境。 -/
def initialState : State :=
  { heap := { size := fun _ => none, mem := fun _ => 0, next := 0 },
    env := fun _ => 0 }

def runModule (gas : Nat) (m : Module) : FOutcome :=
  match runBody gas m initialState m.main with
  | .ret _ s => .ret (s.env m.mainResult) s
  | .err => .err
  | .timeout => .timeout

/-- 函数体检查：形参/结果变量为标量；基指令复用 Core 检查器；
    call 只接受标量实参，返回值写回标量变量。 -/
def checkFInstr (m : Module) (st : CState) : FInstr → Option CState
  | .base i => checkInstr st i
  | .call f args x =>
      if has st.live x then none
      else
        match lookupFun m.funs f with
        | none => none
        | some fn =>
            if args.length ≠ fn.params.length then none
            else if args.all (fun e => checkExpr st e = some .i64) then
              some { live := eraseVar st.live x,
                     scal := addVar (eraseVar st.scal x) x }
            else none
  | .ret e =>
      if checkExpr st e = some .i64 then some st else none

/-- 函数体检查：必须以 `.ret` 结束。空体、无返回、以及 `.ret` 之后仍有
    指令（中途返回）都被拒绝，因此检查结果的出口状态恰好是 `ret` 处的状态。
    其余指令按顺序检查。 -/
def checkFBody (m : Module) (st : CState) : List FInstr → Option CState
  | [] => none
  | [.ret e] => checkFInstr m st (.ret e)
  | .ret _ :: _ :: _ => none
  | i :: rest =>
      match checkFInstr m st i with
      | none => none
      | some st1 => checkFBody m st1 rest

/-- 可计算的 `Nodup`（供 `decide` 归约）。 -/
def nodupB : List Nat → Bool
  | [] => true
  | a :: as => !(has as a) && nodupB as

theorem nodupB_eq_true {l : List Nat} : nodupB l = true ↔ l.Nodup := by
  induction l with
  | nil => simp [nodupB]
  | cons a as ih =>
      simp only [nodupB, Bool.and_eq_true, List.nodup_cons, ih]
      constructor
      · rintro ⟨h, h2⟩
        have h' : has as a = false := by simpa using h
        exact ⟨has_eq_false.mp h', h2⟩
      · rintro ⟨h, h2⟩
        refine ⟨?_, h2⟩
        have h' : has as a = false := has_eq_false.mpr h
        rw [h']
        rfl

/-- 可计算的“是否为空表”。 -/
def isNilB : List Nat → Bool
  | [] => true
  | _ :: _ => false

theorem isNilB_eq_true {l : List Nat} : isNilB l = true ↔ l = [] := by
  cases l <;> simp [isNilB]

/-- 函数检查：形参无重复、结果变量不是形参、函数体以 `ret` 结束且出口无存活指针。 -/
def checkFun (m : Module) (fn : Fun) : Bool :=
  nodupB fn.params &&
  !(has fn.params fn.result) &&
  (match checkFBody m { live := [], scal := fn.params ++ [fn.result] } fn.body with
   | some st' => isNilB st'.live
   | none => false)

def checkModule (m : Module) : Bool :=
  m.funs.all (fun fn => checkFun m fn) &&
  (match checkFBody m CState.empty m.main with
   | some st => isNilB st.live
   | none => false)

/-! ## 函数层无循环判定（后端只覆盖无 `while` 的子集） -/

/-- 函数层指令不含 `while`：基指令交给 Core 的 `noWhileI`，调用/返回无循环。 -/
def noWhileFInstr : FInstr → Bool
  | .base i => noWhileI i
  | .call _ _ _ => true
  | .ret _ => true

/-- 函数体不含 `while`。 -/
def noWhileFBody : List FInstr → Bool
  | [] => true
  | i :: rest => noWhileFInstr i && noWhileFBody rest

def noWhileFun (fn : Fun) : Bool := noWhileFBody fn.body

/-- 整个模块不含 `while`：所有函数体与入口都不含 `while`。 -/
def noWhileModule (m : Module) : Bool :=
  m.funs.all noWhileFun && noWhileFBody m.main

@[simp] theorem noWhileFInstr_base (i : Instr) : noWhileFInstr (.base i) = noWhileI i := rfl
@[simp] theorem noWhileFInstr_call (f : Nat) (args : List Expr) (x : Nat) :
    noWhileFInstr (.call f args x) = true := rfl
@[simp] theorem noWhileFInstr_ret (e : Expr) : noWhileFInstr (.ret e) = true := rfl
@[simp] theorem noWhileFBody_nil : noWhileFBody [] = true := rfl
@[simp] theorem noWhileFBody_cons (i : FInstr) (rest : List FInstr) :
    noWhileFBody (i :: rest) = (noWhileFInstr i && noWhileFBody rest) := rfl
@[simp] theorem noWhileFun_eq (fn : Fun) : noWhileFun fn = noWhileFBody fn.body := rfl
@[simp] theorem noWhileModule_eq (m : Module) :
    noWhileModule m = (m.funs.all noWhileFun && noWhileFBody m.main) := rfl

theorem noWhileModule_spec {m : Module} (h : noWhileModule m = true) :
    (∀ fn ∈ m.funs, noWhileFBody fn.body = true) ∧ noWhileFBody m.main = true := by
  simp only [noWhileModule_eq, Bool.and_eq_true, List.all_eq_true] at h
  obtain ⟨hfuns, hmain⟩ := h
  refine ⟨?_, hmain⟩
  intro fn hfn
  simpa using hfuns fn hfn


/-- 提取返回值（丢弃最终堆/环境），便于测试。 -/
def runValue (gas : Nat) (m : Module) : Option Nat :=
  match runModule gas m with
  | .ret v _ => some v
  | .err => none
  | .timeout => none

end NsoarVer.CoreFn
