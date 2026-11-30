import NsoarVer.Tests.FnTests
import NsoarVer.Backend.FnX64

namespace NsoarVer.Tests.WhileBackend

open NsoarVer.Core
open NsoarVer.CoreFn
open NsoarVer.Backend
open NsoarVer.Tests

/-! # B4b 测试：`while` 在后端（FnLIR / FnX64）中的语义对齐

B4 只把 `while` 放进了 Core 检查器/语义；B4b 把 `while` 降到 FnLIR 与
x86-64 子集并证其语义保持。这里用含 `while` 的**模块**同时验证三层：

* `runModule`（Core）——参照语义；
* `runFLModule (compileModule ·)`（FnLIR）；
* `runFXModule (compileFLModule (compileModule ·))`（x86-64 子集）。

覆盖：循环内写、循环外 alloc/store/free；条件循环（`ite` 体）；非终止
循环（燃料耗尽 ⇒ `timeout` 而非 `err`）；函数体内含循环并由 `main` 调用
（走 `call` 路径）。运行结果只能用 `#guard`（内核 `decide` 无法归约良基
递归的求值器）；检查与定理仍用 `decide`/定理证明，全程无 `native_decide`。 -/

/-! ## 正例一：循环内写入，循环外分配/释放（返回值 7） -/

/-- `r:=7; a:=alloc 1; mem[a]:=2; while(load a){mem[a]:=0}; free a; return r`。 -/
def mA : Module := {
  funs := []
  main := [
    .base (.set 1 (.const 7)),
    .base (.set 0 (.alloc (.const 1))),
    .base (.store (.var 0) (.const 2)),
    .base (.while (.load (.var 0)) [.store (.var 0) (.const 0)]),
    .base (.free (.var 0)),
    .ret (.var 1)
  ]
  mainResult := 1
}

example : checkModule mA = true := by decide

/- Core 参照：返回 7。 -/
#guard runValue 10 mA == some 7
/- FnLIR 与 Core 一致。 -/
#guard (match runFLModule 10 (compileModule mA) with
        | .ret v _ => v == 7
        | _ => false)
/- x86-64 子集与 Core 一致。 -/
#guard (match runFXModule 10 (compileFLModule (compileModule mA)) with
        | .ret v _ => v == 7
        | _ => false)

/-- 定理级（B2）：LIR 与 Core 返回相同值/堆。 -/
example (s : State) (h : runModule 10 mA = .ret 7 s) :
    runFLModule 10 (compileModule mA) = .ret 7 s :=
  ((compileModule_correct (m := mA) (gas := 10) (by decide)).1 7 s h).1

/-- 定理级（B3）：x86-64 子集与 Core 返回相同值/堆。 -/
example (s : State) (h : runModule 10 mA = .ret 7 s) :
    runFXModule 10 (compileFLModule (compileModule mA)) = .ret 7 s :=
  ((compileFL_correct (m := mA) (gas := 10) (by decide)).1 7 s h).1

/-- 定理级（B3）：含 `while` 的模块编译后不进入 `err`。 -/
example : runFXModule 10 (compileFLModule (compileModule mA)) ≠ .err :=
  (compileFL_safe (m := mA) (gas := 10) (by decide)).1

/-! ## 正例二：条件循环（`ite` 体），返回值 9 -/

/-- 与 `mA` 同构，但循环体为 `if (load a) {store 0} else {store 0}`。 -/
def mCond : Module := {
  funs := []
  main := [
    .base (.set 1 (.const 9)),
    .base (.set 0 (.alloc (.const 1))),
    .base (.store (.var 0) (.const 2)),
    .base (.while (.load (.var 0))
      [.ite (.load (.var 0)) [.store (.var 0) (.const 0)] [.store (.var 0) (.const 0)]]),
    .base (.free (.var 0)),
    .ret (.var 1)
  ]
  mainResult := 1
}

example : checkModule mCond = true := by decide

#guard runValue 10 mCond == some 9
#guard (match runFLModule 10 (compileModule mCond) with
        | .ret v _ => v == 9
        | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileModule mCond)) with
        | .ret v _ => v == 9
        | _ => false)

/-! ## 正例三：非终止循环 ⇒ 燃料耗尽为 `timeout`（不是 `err`） -/

/-- `k:=0; while(1){}; return k`：条件恒非零、空体，永不终止。 -/
def mForever : Module := {
  funs := []
  main := [
    .base (.set 1 (.const 0)),
    .base (.while (.const 1) []),
    .ret (.var 1)
  ]
  mainResult := 1
}

example : checkModule mForever = true := by decide

/- 三层都只能 `timeout`，且都不 `err`。 -/
#guard (match runModule 10 mForever with | .timeout => true | _ => false)
#guard (match runFLModule 10 (compileModule mForever) with | .timeout => true | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileModule mForever)) with
        | .timeout => true
        | _ => false)

/-- 定理级：Core 超时 ⇒ x86-64 子集超时。 -/
example (h : runModule 10 mForever = .timeout) :
    runFXModule 10 (compileFLModule (compileModule mForever)) = .timeout :=
  (compileFL_correct (m := mForever) (gas := 10) (by decide)).2.1 h

/-! ## 正例四：函数体内含循环、由 `main` 调用（走 `call` 路径） -/

/-- 被调函数：`while(1){}; return 0`——自身永不终止。 -/
def loopFun : Fun := {
  name := 1
  params := []
  result := 1
  body := [.base (.while (.const 1) []), .ret (.const 0)]
}

def mCallLoop : Module := {
  funs := [loopFun]
  main := [.call 1 [] 0, .ret (.var 0)]
  mainResult := 0
}

example : checkModule mCallLoop = true := by decide

/- 调用含非终止循环的函数：三层都 `timeout`。 -/
#guard (match runModule 10 mCallLoop with | .timeout => true | _ => false)
#guard (match runFLModule 10 (compileModule mCallLoop) with | .timeout => true | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileModule mCallLoop)) with
        | .timeout => true
        | _ => false)

/-- 定理级：检查通过 ⇒ 含循环调用的 x86-64 子集绝不 `err`。 -/
example : runFXModule 10 (compileFLModule (compileModule mCallLoop)) ≠ .err :=
  (compileFL_safe (m := mCallLoop) (gas := 10) (by decide)).1

end NsoarVer.Tests.WhileBackend
