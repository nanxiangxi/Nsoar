import NsoarVer.Backend.FnLIR
import NsoarVer.Core.OwnFnCall

/-!
# B5b：CoreOwn → FnLIR（owned/borrowed 参数与返回的 ABI）

本文件把 B5 的独立所有权层 `NsoarVer.CoreOwn` 接入 B2 的栈式 LIR。

## 思路：擦除到 CoreFn，再复用 B2

CoreOwn 的**运行时语义**（`runBodyO`/`runModuleO`）与 CoreFn 的标量调用语义
`runBody`/`runModule` 是同一台机器：owned/borrowed 是**静态契约**，在运行时
只是一个指针值。二者的唯一结构差别是：

* 调用实参 `CArg`（`var x` / `alloc k`）对普通 `Expr`；
* 形参 `Param`（名字+模式）对名字表；
* 函数表 `lookupFunO` 对 `lookupFun`。

因此我们定义**擦除** `eraseOModule : OModule → CoreFn.Module`：

* `CArg.var x ↦ Expr.var x`，`CArg.alloc k ↦ Expr.alloc (.const k)`
  （`evalCArg` 的 `alloc k` 与 `eval (.alloc (.const k))` 定义相同）；
* `Param.name` 组成 `Fun.params`；`Param.mode`/`RMode` 与运行时无关，删除；
* `OInstr.base/call/ret ↦ FInstr.base/call/ret`（call 的实参逐个擦除）。

再证明 `runBodyO gas m s body = runBody gas (eraseOModule m) s (body.map eraseOInstr)`
（gas/语法尺寸两级强归纳，结构同 B2 的 `runFL_sim`），于是：

* `compileOModule m := compileModule (eraseOModule m)`，直接复用 B2 的
  `runFL_sim`/`runFLModule_ret`/`timeout`；
* 安全/无泄漏来自 B5 的 `checkModuleO_sound` / `checkModuleO_ret_no_leak`，
  **不**需要擦除后的 CoreFn 检查器通过（它会把指针形参当标量，通常拒绝）。

## 覆盖边界

本文件只证明到 **LIR**（`FLProg`/`runFLModule`）。`FnX64` 的 `runFX_sim`
当前把源层写死为 `Module`+`checkFBody`+`FnWF`，其结构化 lowering 证明依赖
CoreFn 检查器；把它推广到 `OModule`+`checkFBodyO`+`OwnWF` 属于另一批工作，
本文件**不**宣称 x86 子集层的所有权 ABI 已被证明（见 `Tests/OwnershipBackendTests`
中 FX 层仅为具体求值的 `#guard`，不是定理）。
-/

namespace NsoarVer.Backend

open NsoarVer.Core
open NsoarVer.CoreFn
open NsoarVer.CoreOwn

/-! ## 擦除：CoreOwn → CoreFn -/

/-- 调用实参擦除为表达式。`alloc k` 对应 `alloc (.const k)`：两者都在
    `heap.next` 处分配 `k` 个字的对象并返回新地址。 -/
def cArgToExpr : CArg → Expr
  | .var x => .var x
  | .alloc k => .alloc (.const k)

/-- 所有权指令擦除为标量函数层指令。 -/
def eraseOInstr : OInstr → FInstr
  | .base i => .base i
  | .call f args x => .call f (args.map cArgToExpr) x
  | .ret e => .ret e

/-- 所有权函数擦除为标量函数。结果槽 `result` 在运行时不用，填 0；
    返回模式 `retMode` 在运行时不用，擦除。 -/
def eraseOFun (fn : OFun) : Fun :=
  { name := fn.name, params := paramNames fn.params, result := 0,
    body := fn.body.map eraseOInstr }

/-- 所有权模块擦除为标量函数模块。 -/
def eraseOModule (m : OModule) : Module :=
  { funs := m.funs.map eraseOFun, main := m.main.map eraseOInstr,
    mainResult := m.mainResult }

@[simp] theorem eraseOFun_name (fn : OFun) : (eraseOFun fn).name = fn.name := rfl
@[simp] theorem eraseOFun_params (fn : OFun) :
    (eraseOFun fn).params = paramNames fn.params := rfl
@[simp] theorem eraseOFun_body (fn : OFun) :
    (eraseOFun fn).body = fn.body.map eraseOInstr := rfl

@[simp] theorem eraseOModule_funs (m : OModule) :
    (eraseOModule m).funs = m.funs.map eraseOFun := rfl
@[simp] theorem eraseOModule_mainResult (m : OModule) :
    (eraseOModule m).mainResult = m.mainResult := rfl
@[simp] theorem eraseOModule_main (m : OModule) :
    (eraseOModule m).main = m.main.map eraseOInstr := rfl

/-! ## 实参求值对应 -/

/-- 单个实参擦除后求值一致。 -/
theorem eval_cArgToExpr (s : State) (a : CArg) :
    evalCArg s a = eval s (cArgToExpr a) := by
  cases a with
  | var x => rfl
  | alloc k =>
      -- `evalCArg (alloc k)` 与 `eval (.alloc (.const k))` 定义相同。
      simp [evalCArg, cArgToExpr, eval]

/-- 实参表擦除后求值一致（左到右，堆变化一致）。 -/
theorem evalCArgs_map_cArgToExpr (args : List CArg) (s : State) :
    evalCArgs args s = evalArgs (args.map cArgToExpr) s := by
  induction args generalizing s with
  | nil => rfl
  | cons a as ih =>
      cases h : eval s (cArgToExpr a) with
      | none =>
          simp [evalCArgs, evalArgs, eval_cArgToExpr, h]
      | some p =>
          rcases p with ⟨v, s1⟩
          simp only [evalCArgs, evalArgs, eval_cArgToExpr, h, List.map]
          rw [ih s1]
          rfl

/-! ## 函数表查找对应 -/

/-- `lookupFunO` 与擦除后的 `lookupFun` 一致。 -/
theorem lookupFun_eraseOFun (fs : List OFun) (f : Nat) :
    lookupFun (fs.map eraseOFun) f = (lookupFunO fs f).map eraseOFun := by
  induction fs with
  | nil => rfl
  | cons g gs ih =>
      simp only [List.map, lookupFun, lookupFunO, eraseOFun]
      by_cases hg : g.name = f
      · rw [← hg]; simp [eraseOFun]
      · simp [hg, ih]

/-! ## 语义擦除：`runBodyO` = `runBody`（擦除后） -/

/-- 内层：以函数体语法尺寸为秩的强归纳；跨调用用 `ihGas`（燃料递减）。 -/
theorem runBodyO_erase_aux (m : OModule) (gas : Nat)
    (ihGas : ∀ gas' : Nat, gas' < gas →
      ∀ (s : State) (body : List OInstr),
        runBodyO gas' m s body =
          runBody gas' (eraseOModule m) s (body.map eraseOInstr)) :
    ∀ (n : Nat) (s : State) (body : List OInstr), sizeOf body ≤ n →
      runBodyO gas m s body =
        runBody gas (eraseOModule m) s (body.map eraseOInstr) := by
  intro n
  induction n using Nat.strongRecOn with
  | _ n ih =>
    intro s body hsize
    cases body with
    | nil => simp [runBodyO, runBody]
    | cons i rest =>
      cases i with
      | ret e =>
        simp only [runBodyO, runBody, List.map, eraseOInstr]
        cases h : eval s e with
        | none => simp [h]
        | some p => rcases p with ⟨v, s1⟩; simp [h]
      | base i =>
        simp only [runBodyO, runBody, List.map, eraseOInstr]
        have hsize' : sizeOf rest < n := by
          have hlt : sizeOf rest < sizeOf (OInstr.base i :: rest) := by simp +arith
          omega
        cases hexec : exec gas s i with
        | ok s1 =>
            simp only [hexec]
            exact ih (sizeOf rest) hsize' s1 rest (Nat.le_refl _)
        | err => simp [hexec]
        | timeout => simp [hexec]
      | call f args x =>
        simp only [runBodyO, runBody, List.map, eraseOInstr,
          evalCArgs_map_cArgToExpr]
        by_cases hg0 : gas = 0
        · simp [hg0]
        · simp only [if_neg hg0]
          cases hargs : evalArgs (args.map cArgToExpr) s with
          | none => simp [hargs]
          | some p =>
            rcases p with ⟨vals, s1⟩
            simp only [hargs]
            rw [eraseOModule_funs]
            cases hlook : lookupFunO m.funs f with
            | none =>
                rw [lookupFun_eraseOFun, hlook]
                simp
            | some fn =>
              have hmap : lookupFun (m.funs.map eraseOFun) f = some (eraseOFun fn) := by
                rw [lookupFun_eraseOFun, hlook]; rfl
              rw [hmap]
              simp only [eraseOFun, paramNames, List.length_map]
              by_cases hne : vals.length ≠ fn.params.length
              · have hne' : vals.length ≠ (fn.params.map Param.name).length := by
                  simpa using hne
                simp only [if_pos hne, if_pos hne']
              · have hne' : ¬ vals.length ≠ (fn.params.map Param.name).length := by
                  simpa using hne
                simp only [if_neg hne, if_neg hne']
                -- 被调体：燃料递减，用外层强归纳
                rw [ihGas (gas - 1) (by omega)]
                have hsize' : sizeOf rest < n := by
                  have hlt : sizeOf rest < sizeOf (OInstr.call f args x :: rest) := by
                    simp +arith
                  omega
                cases hcr : runBody (gas - 1) (eraseOModule m)
                    { s1 with env := bindParams (fn.params.map Param.name) vals }
                    (fn.body.map eraseOInstr) with
                | err => simp [hcr]
                | timeout => simp [hcr]
                | ret v s2 =>
                    simp only [hcr]
                    exact ih (sizeOf rest) hsize'
                      { s2 with env := fun y => if y = x then v else s.env y }
                      rest (Nat.le_refl _)

/-- 外层：对 gas 强归纳，`runBodyO` 精确复现擦除后的 `runBody`。 -/
theorem runBodyO_erase (m : OModule) (gas : Nat) :
    ∀ (s : State) (body : List OInstr),
      runBodyO gas m s body =
        runBody gas (eraseOModule m) s (body.map eraseOInstr) := by
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro s body
    exact runBodyO_erase_aux m gas (fun gas' hlt => ihGas gas' hlt)
      (sizeOf body) s body (Nat.le_refl _)

/-- 模块级擦除：`runModuleO` 与擦除后的 `runModule` 完全一致。 -/
theorem runModuleO_erase (m : OModule) (gas : Nat) :
    runModuleO gas m = runModule gas (eraseOModule m) := by
  unfold runModuleO runModule
  rw [runBodyO_erase]
  rfl

/-! ## 编译：`OModule → FLProg` -/

/-- 所有权指令到 LIR 的编译：先擦除，再复用 `compileFInstr`。 -/
def compileOInstr (i : OInstr) : FLInstr := compileFInstr (eraseOInstr i)

/-- 所有权函数到 LIR 函数的编译。 -/
def compileOFun (fn : OFun) : FLFun := compileFun (eraseOFun fn)

/-- **B5b 的编译函数**：`OModule → FLProg`。 -/
def compileOModule (m : OModule) : FLProg := compileModule (eraseOModule m)

/-! ## LIR 层正确性 -/

/-- 正常返回：CoreOwn 与编译后的 LIR 同值、同堆（`State` 相等）。 -/
theorem runFLModule_compileO_ret {m : OModule} {gas : Nat} {v : Nat} {s : State}
    (hrun : runModuleO gas m = .ret v s) :
    runFLModule gas (compileOModule m) = .ret v s := by
  have heq : runModule gas (eraseOModule m) = .ret v s := by
    rw [← runModuleO_erase]; exact hrun
  simpa [compileOModule] using
    (runFLModule_ret (m := eraseOModule m) (gas := gas) heq)

/-- 超时映射：CoreOwn 超时 ⇒ LIR 超时。 -/
theorem runFLModule_compileO_timeout {m : OModule} {gas : Nat}
    (hrun : runModuleO gas m = .timeout) :
    runFLModule gas (compileOModule m) = .timeout := by
  have heq : runModule gas (eraseOModule m) = .timeout := by
    rw [← runModuleO_erase]; exact hrun
  simpa [compileOModule] using
    (runFLModule_timeout (m := eraseOModule m) (gas := gas) heq)

/-- 检查通过的 CoreOwn 模块，编译后 LIR 永不 `err`。 -/
theorem runFLModule_compileO_no_err {m : OModule} {gas : Nat}
    (hcheck : checkModuleO m = true) :
    runFLModule gas (compileOModule m) ≠ .err := by
  intro herr
  cases hrun : runModuleO gas m with
  | err => exact checkModuleO_sound hcheck hrun
  | ret v s =>
      have hfl := runFLModule_compileO_ret hrun
      rw [hfl] at herr
      simp at herr
  | timeout =>
      have hfl := runFLModule_compileO_timeout hrun
      rw [hfl] at herr
      simp at herr

/-- 编译后 LIR 正常返回时堆为空（无泄漏）。 -/
theorem runFLModule_compileO_no_leak {m : OModule} {gas : Nat}
    (hcheck : checkModuleO m = true) {v : Nat} {s : State}
    (hfl : runFLModule gas (compileOModule m) = .ret v s) :
    ∀ a, s.heap.size a = none := by
  cases hrun : runModuleO gas m with
  | err => exact absurd hrun (checkModuleO_sound hcheck)
  | timeout =>
      have hto := runFLModule_compileO_timeout hrun
      rw [hto] at hfl
      simp at hfl
  | ret v' s' =>
      have hret := runFLModule_compileO_ret hrun
      rw [hret] at hfl
      injection hfl with hv hs
      subst v
      subst s
      exact (checkModuleO_ret_no_leak hcheck hrun).1

/-- **B5b 主定理（LIR）**：检查通过的 CoreOwn 模块，CoreOwn 正常返回 ⇒
    编译后的 LIR 返回相同值、相同堆（同一 `State`），且出口堆为空；
    超时映射一致；永不 `err`。 -/
theorem compileO_correct {m : OModule} {gas : Nat} (hcheck : checkModuleO m = true) :
    (∀ (v : Nat) (s : State), runModuleO gas m = .ret v s →
        runFLModule gas (compileOModule m) = .ret v s ∧
          (∀ a, s.heap.size a = none)) ∧
      (runModuleO gas m = .timeout →
        runFLModule gas (compileOModule m) = .timeout) ∧
      runFLModule gas (compileOModule m) ≠ .err :=
  ⟨fun _ _ h => ⟨runFLModule_compileO_ret h, (checkModuleO_ret_no_leak hcheck h).1⟩,
   runFLModule_compileO_timeout,
   runFLModule_compileO_no_err hcheck⟩

/-- **B5b 安全性（LIR）**：检查通过 ⇒ LIR 不 `err`；正常返回时堆为空。 -/
theorem compileO_safe {m : OModule} {gas : Nat} (hcheck : checkModuleO m = true) :
    runFLModule gas (compileOModule m) ≠ .err ∧
      (∀ (v : Nat) (s : State),
        runFLModule gas (compileOModule m) = .ret v s →
          ∀ a, s.heap.size a = none) :=
  ⟨runFLModule_compileO_no_err hcheck,
   fun _ _ h => runFLModule_compileO_no_leak hcheck h⟩

end NsoarVer.Backend
