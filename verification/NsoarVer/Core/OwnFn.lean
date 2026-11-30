import NsoarVer.Core.Fn

/-!
# B5：函数调用的所有权契约（语法、语义、检查器）

本文件独立于 `Core/Fn.lean` 的标量函数层，新增：

- 参数所有权模式 `PMode`：`ownedPtr`（被调方负责恰好消费一次）、
  `borrowPtr`（被调方只读，不得释放/转移）、`scalar`（按值标量）；
- 返回所有权模式 `RMode`：`ownedPtr`（把唯一引用交给调用方）或 `scalar`；
- 实参形状 `CArg`：`var x`（变量）或 `alloc k`（新鲜分配，`k > 0`）；
- 所有权检查器 `OState`/`checkInstrO`/`checkFunO`/`checkModuleO`。

语义层复用 `NsoarVer.Core` 的 `State`/`eval`/`exec`：所有权在运行时就是
指针值与堆，`owned` 传参后调用方不再持有，被调方释放后返回，`owned` 返回
把引用交给调用方。检查器拒绝所有未消费/误释放/别名/泄漏路径。

后端（FnLIR/FnX64）本次未覆盖所有权调用 ABI，见 README 的 B5 说明。
-/

namespace NsoarVer.CoreOwn

open NsoarVer.Core

/-! ## 参数/返回所有权模式 -/

/-- 形参所有权模式。 -/
inductive PMode where
  | ownedPtr
  | borrowPtr
  | scalar
  deriving DecidableEq, Repr

/-- 一个形参：名字 + 所有权模式。名字在函数内唯一。 -/
structure Param where
  name : Nat
  mode : PMode
  deriving DecidableEq, Repr

/-- 返回所有权模式。`ownedPtr` 交出唯一引用；`scalar` 返回值。 -/
inductive RMode where
  | ownedPtr
  | scalar
  deriving DecidableEq, Repr

/-- 调用实参：变量（可标量或指针）或新鲜正容量分配。 -/
inductive CArg where
  | var (x : Nat)
  | alloc (k : Nat)
  deriving DecidableEq, Repr

/-- 函数层指令（所有权版）。 -/
inductive OInstr where
  | base (i : Instr)
  | call (f : Nat) (args : List CArg) (x : Nat)
  | ret (e : Expr)

/-- 一个函数：形参模式表、返回模式、以 `.ret` 结束的函数体。 -/
structure OFun where
  name : Nat
  params : List Param
  retMode : RMode
  body : List OInstr

structure OModule where
  funs : List OFun
  main : List OInstr
  mainResult : Nat

def lookupFunO : List OFun → Nat → Option OFun
  | [], _ => none
  | g :: gs, f => if g.name = f then some g else lookupFunO gs f

/-! ## 形参辅助 -/

def paramNames (ps : List Param) : List Nat := ps.map Param.name

def ownedParams (ps : List Param) : List Nat :=
  (ps.filter (fun p => p.mode == PMode.ownedPtr)).map Param.name

def borrowParams (ps : List Param) : List Nat :=
  (ps.filter (fun p => p.mode == PMode.borrowPtr)).map Param.name

def scalarParams (ps : List Param) : List Nat :=
  (ps.filter (fun p => p.mode == PMode.scalar)).map Param.name

/-! ## 语义 -/

/-- 求值一个调用实参。`alloc k` 在 `heap.next` 处分配并返回新地址。 -/
def evalCArg (s : State) : CArg → Option (Nat × State)
  | .var x => some (s.env x, s)
  | .alloc k =>
      let p := s.heap.alloc k
      some (p.1, { s with heap := p.2 })

/-- 从左到右求值实参表。 -/
def evalCArgs : List CArg → State → Option (List Nat × State)
  | [], s => some ([], s)
  | a :: as, s =>
      match evalCArg s a with
      | none => none
      | some (v, s1) =>
          match evalCArgs as s1 with
          | none => none
          | some (vs, s2) => some (v :: vs, s2)

open NsoarVer.CoreFn (FOutcome)

/-- 大步调用语义（所有权版）。所有权是静态契约；运行时调用/返回与标量版
    同构：实参求值（可能分配）→ 绑定形参 → 运行体 → 返回值写回调用方变量。 -/
def runBodyO (gas : Nat) (m : OModule) : State → List OInstr → FOutcome
  | _, [] => .err
  | s, .ret e :: _ =>
      match eval s e with
      | none => .err
      | some (v, s1) => .ret v s1
  | s, .base i :: rest =>
      match exec gas s i with
      | .ok s1 => runBodyO gas m s1 rest
      | .err => .err
      | .timeout => .timeout
  | s, .call f args x :: rest =>
      if gas = 0 then .timeout
      else
        match evalCArgs args s with
        | none => .err
        | some (vals, s1) =>
            match lookupFunO m.funs f with
            | none => .err
            | some fn =>
                if vals.length ≠ fn.params.length then .err
                else
                  let calleeState : State :=
                    { s1 with env := NsoarVer.CoreFn.bindParams (paramNames fn.params) vals }
                  match runBodyO (gas - 1) m calleeState fn.body with
                  | .ret v s2 =>
                      let callerEnv := s.env
                      let s3 : State :=
                        { s2 with env := fun y => if y = x then v else callerEnv y }
                      runBodyO gas m s3 rest
                  | .err => .err
                  | .timeout => .timeout
termination_by _ prog => (gas, sizeOf prog)

/-- 模块入口：空的堆、全 0 环境。 -/
def initialStateO : State := NsoarVer.CoreFn.initialState

def runModuleO (gas : Nat) (m : OModule) : FOutcome :=
  match runBodyO gas m initialStateO m.main with
  | .ret _ s => .ret (s.env m.mainResult) s
  | .err => .err
  | .timeout => .timeout

/-! ## 所有权检查器状态 -/

/-- 检查器状态：`owned` 是本帧负责的拥有型指针（局部 + owned 形参），
    `borrow` 是借用指针（只读，不得释放/转移），`scal` 是标量。 -/
structure OState where
  owned : Vars
  borrow : Vars
  scal : Vars
  deriving DecidableEq, Repr

def OState.empty : OState := ⟨[], [], []⟩

/-- 静态类型：owned/borrow 都是 ptr，scal 是 i64。 -/
def OState.ty (st : OState) (x : Nat) : Option Ty :=
  if has st.owned x then some .ptr
  else if has st.borrow x then some .ptr
  else if has st.scal x then some .i64
  else none

/-- 表达式的静态类型（所有权版）。`alloc` 只允许在 `set` 右值、owned 实参
    或 owned 返回位置直接出现。 -/
def checkExprO (st : OState) : Expr → Option Ty
  | .const _ => some .i64
  | .var x => st.ty x
  | .add a b =>
      if checkExprO st a = some .i64 && checkExprO st b = some .i64 then some .i64 else none
  | .load p =>
      if checkExprO st p = some .ptr then some .i64 else none
  | .alloc _ => none

/-- 重新绑定：拥有型指针不能被覆盖；borrow 可以被覆盖（只是丢弃视图）；
    `alloc` 产生新的 owned 指针；标量右值产生 scalar。 -/
def checkSetO (st : OState) (x : Nat) (e : Expr) : Option OState :=
  if has st.owned x then none
  else
    match e with
    | .alloc n =>
        if checkExprO st n = some .i64 && positiveConst n then
          some { owned := addVar (eraseVar st.owned x) x
                 borrow := eraseVar st.borrow x
                 scal := eraseVar st.scal x }
        else none
    | _ =>
        if checkExprO st e = some .i64 then
          some { owned := eraseVar st.owned x
                 borrow := eraseVar st.borrow x
                 scal := addVar (eraseVar st.scal x) x }
        else none

/-- 只能释放 owned 指针；borrow 不得释放。 -/
def checkFreeO (st : OState) (e : Expr) : Option OState :=
  match e with
  | .var x =>
      if has st.owned x then
        some { owned := eraseVar st.owned x
               borrow := st.borrow
               scal := eraseVar st.scal x }
      else none
  | _ => none

/-- 读写指针：owned/borrow 都允许作为基址或读取。 -/
def checkStoreO (st : OState) (p v : Expr) : Option OState :=
  match p with
  | .var x =>
      if (has st.owned x || has st.borrow x) && checkExprO st v = some .i64 then some st else none
  | _ => none

mutual
  def checkInstrO (st : OState) : Instr → Option OState
    | .skip => some st
    | .set x e => checkSetO st x e
    | .free e => checkFreeO st e
    | .store p v => checkStoreO st p v
    | .ite c t e =>
        if checkExprO st c = some .i64 then
          match checkProgramO st t, checkProgramO st e with
          | some st1, some st2 => if st1 = st2 then some st1 else none
          | _, _ => none
        else none
    | .while c body =>
        if checkExprO st c = some .i64 then
          match checkProgramO st body with
          | some st' => if st' = st then some st else none
          | none => none
        else none

  def checkProgramO (st : OState) : Program → Option OState
    | [] => some st
    | i :: rest =>
        match checkInstrO st i with
        | none => none
        | some st1 => checkProgramO st1 rest
end

/-! ## 调用/返回检查 -/

/-- 检查一个实参是否符合形参模式，并把所有权转移反映到状态。 -/
def checkCArg (st : OState) (p : Param) (a : CArg) : Option OState :=
  match p.mode, a with
  | .scalar, .var y => if has st.scal y then some st else none
  | .scalar, .alloc _ => none
  | .borrowPtr, .var y =>
      if has st.owned y || has st.borrow y then some st else none
  | .borrowPtr, .alloc _ => none
  | .ownedPtr, .var y =>
      if has st.owned y then some { st with owned := eraseVar st.owned y } else none
  | .ownedPtr, .alloc k => if k > 0 then some st else none

/-- 左右顺序检查实参，同时转移 owned 实参。 -/
def checkCArgs (st : OState) : List Param → List CArg → Option OState
  | [], [] => some st
  | p :: ps, a :: as =>
      match checkCArg st p a with
      | none => none
      | some st1 => checkCArgs st1 ps as
  | _, _ => none

/-- 一次调用中所有指针实参的变量名（`alloc` 不贡献变量）。用于强制
    「指针实参变量两两不同」，排除 owned/borrow 别名。 -/
def ptrArgVarsC : List Param → List CArg → List Nat
  | [], _ => []
  | _, [] => []
  | p :: ps, a :: as =>
      (match p.mode, a with
       | .scalar, _ => []
       | .ownedPtr, .var y => [y]
       | .borrowPtr, .var y => [y]
       | _, .alloc _ => []) ++ ptrArgVarsC ps as

/-- 把结果写入调用方变量 `x`：owned 返回 ⇒ `x` 成为 owned；scalar 返回 ⇒
    `x` 成为标量。 -/
def addResultO (rm : RMode) (st : OState) (x : Nat) : OState :=
  match rm with
  | .ownedPtr =>
      { owned := addVar (eraseVar st.owned x) x
        borrow := eraseVar st.borrow x
        scal := eraseVar st.scal x }
  | .scalar =>
      { owned := eraseVar st.owned x
        borrow := eraseVar st.borrow x
        scal := addVar (eraseVar st.scal x) x }

/-- 调用检查：目标变量不得已是 owned；实参数目、指针实参变量唯一性、逐参
    模式全部通过；然后按返回模式更新目标变量。 -/
def checkCallO (m : OModule) (st : OState) (f : Nat) (args : List CArg) (x : Nat) :
    Option OState :=
  if has st.owned x then none
  else
    match lookupFunO m.funs f with
    | none => none
    | some fn =>
        if args.length ≠ fn.params.length then none
        else if NsoarVer.CoreFn.nodupB (ptrArgVarsC fn.params args) = false then none
        else
          match checkCArgs st fn.params args with
          | none => none
          | some st' => some (addResultO fn.retMode st' x)

/-- 返回检查：scalar 要求 i64；ownedPtr 要求来自 owned 变量（转移）或新鲜
    正容量分配。 -/
def checkRetO (rm : RMode) (st : OState) (e : Expr) : Option OState :=
  match rm with
  | .scalar => if checkExprO st e = some .i64 then some st else none
  | .ownedPtr =>
      match e with
      | .var x => if has st.owned x then some { st with owned := eraseVar st.owned x } else none
      | .alloc n =>
          if checkExprO st n = some .i64 && positiveConst n then some st else none
      | _ => none

/-- 函数级指令检查。 -/
def checkOInstr (m : OModule) (rm : RMode) (st : OState) : OInstr → Option OState
  | .base i => checkInstrO st i
  | .call f args x => checkCallO m st f args x
  | .ret e => checkRetO rm st e

/-- 函数体检查：必须以 `.ret` 结束（唯一返回点）。 -/
def checkFBodyO (m : OModule) (rm : RMode) (st : OState) : List OInstr → Option OState
  | [] => none
  | [.ret e] => checkOInstr m rm st (.ret e)
  | .ret _ :: _ :: _ => none
  | i :: rest =>
      match checkOInstr m rm st i with
      | none => none
      | some st1 => checkFBodyO m rm st1 rest

/-- 函数入口状态：形参按模式分入 owned/borrow/scal。 -/
def entryState (ps : List Param) : OState :=
  { owned := ownedParams ps
    borrow := borrowParams ps
    scal := scalarParams ps }

/-- 函数检查：形参名无重复；函数体以 `.ret` 结束；出口所有 owned 都被消费
    （free / 转移给别的 owned 调用 / 作为 owned 返回）。borrow 形参无需消费。 -/
def checkFunO (m : OModule) (fn : OFun) : Bool :=
  NsoarVer.CoreFn.nodupB (paramNames fn.params) &&
  (match checkFBodyO m fn.retMode (entryState fn.params) fn.body with
   | some st' => NsoarVer.CoreFn.isNilB st'.owned
   | none => false)

/-- 模块检查：所有函数 + 入口（scalar 返回、空形参、出口无 owned）。 -/
def checkModuleO (m : OModule) : Bool :=
  m.funs.all (fun fn => checkFunO m fn) &&
  (match checkFBodyO m .scalar OState.empty m.main with
   | some st => NsoarVer.CoreFn.isNilB st.owned
   | none => false)

/-- 提取返回值（丢弃最终堆/环境），便于测试。 -/
def runValueO (gas : Nat) (m : OModule) : Option Nat :=
  match runModuleO gas m with
  | .ret v _ => some v
  | .err => none
  | .timeout => none

end NsoarVer.CoreOwn
