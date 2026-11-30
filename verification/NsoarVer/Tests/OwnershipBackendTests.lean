import NsoarVer.Backend.OwnLIR
import NsoarVer.Backend.FnX64
import NsoarVer.Tests.OwnershipTests

namespace NsoarVer.Tests.OwnershipBackend

open NsoarVer.Core
open NsoarVer.CoreOwn
open NsoarVer.Backend
open NsoarVer.Tests

/-! # B5b 测试：CoreOwn → FnLIR 的所有权 ABI

本文件验证 B5b 把 B5 的 `OModule` 编译到栈式 LIR，并（具体求值地）对照
x86 子集：

* `runModuleO`（CoreOwn 参照语义）；
* `runFLModule (compileOModule ·)`（FnLIR，**已证** `compileO_correct`）；
* `runFXModule (compileFLModule (compileOModule ·))`（x86 子集，**仅具体
  `#guard` 求值**；B5b 未证明 FX 层所有权 ABI，见 `Backend/OwnLIR.lean` 头注）。

正例覆盖：owned 分配后返回并由调用方释放、owned 形参被消费、owned 形参作为
owned 返回交回、borrowed 只读且调用方保留、标量调用、非终止循环超时。
负例沿用 B5 的 `Tests/OwnershipTests` 检查器负例（owned 未消费、释放 borrow、
owned 收标量、owned 返回无值、双重释放、返回泄漏、实参别名、borrow 转移）。
运行结果用 `#guard`；检查器/定理用 `decide`/证明；全程无 `native_decide`。 -/

/-! ## 正例一：owned 分配 → owned 返回 → 调用方释放（返回值 0） -/

def oAllocRet : OFun := {
  name := 1
  params := []
  retMode := .ownedPtr
  body := [.ret (.alloc (.const 1))]
}

def mOAllocRet : OModule := {
  funs := [oAllocRet]
  main := [.call 1 [] 0, .base (.free (.var 0)), .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mOAllocRet = true := by decide

#guard runValueO 10 mOAllocRet == some 0
#guard (match runFLModule 10 (compileOModule mOAllocRet) with
        | .ret v _ => v == 0
        | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileOModule mOAllocRet)) with
        | .ret v _ => v == 0
        | _ => false)

/-- 定理级（LIR）：CoreOwn 返回 ⇒ 编译后 LIR 同值同堆。 -/
example (s : State) (h : runModuleO 10 mOAllocRet = .ret 0 s) :
    runFLModule 10 (compileOModule mOAllocRet) = .ret 0 s :=
  ((compileO_correct (m := mOAllocRet) (gas := 10) (by decide)).1 0 s h).1

/-- 定理级（LIR）：编译后不 err。 -/
example : runFLModule 10 (compileOModule mOAllocRet) ≠ .err :=
  (compileO_safe (m := mOAllocRet) (gas := 10) (by decide)).1

/-- 定理级（LIR）：正常返回时堆为空（无泄漏）。 -/
example {s : State} (h : runFLModule 10 (compileOModule mOAllocRet) = .ret 0 s) :
    ∀ a, s.heap.size a = none :=
  (compileO_safe (m := mOAllocRet) (gas := 10) (by decide)).2 0 s h

/-! ## 正例二：owned 形参被消费（free），返回值 0 -/

def oConsume : OFun := {
  name := 2
  params := [{ name := 0, mode := .ownedPtr }]
  retMode := .scalar
  body := [.base (.free (.var 0)), .ret (.const 0)]
}

def mOConsume : OModule := {
  funs := [oConsume]
  main := [.base (.set 0 (.alloc (.const 1))), .call 2 [.var 0] 1, .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mOConsume = true := by decide

#guard runValueO 10 mOConsume == some 0
#guard (match runFLModule 10 (compileOModule mOConsume) with
        | .ret v _ => v == 0
        | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileOModule mOConsume)) with
        | .ret v _ => v == 0
        | _ => false)

example (s : State) (h : runModuleO 10 mOConsume = .ret 0 s) :
    runFLModule 10 (compileOModule mOConsume) = .ret 0 s :=
  ((compileO_correct (m := mOConsume) (gas := 10) (by decide)).1 0 s h).1

/-! ## 正例三：owned 形参作为 owned 返回交回，调用方释放 -/

def oIdOwned : OFun := {
  name := 4
  params := [{ name := 0, mode := .ownedPtr }]
  retMode := .ownedPtr
  body := [.ret (.var 0)]
}

def mOIdOwned : OModule := {
  funs := [oIdOwned]
  main := [.base (.set 0 (.alloc (.const 1))),
           .call 4 [.var 0] 1,
           .base (.free (.var 1)),
           .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mOIdOwned = true := by decide

#guard runValueO 10 mOIdOwned == some 0
#guard (match runFLModule 10 (compileOModule mOIdOwned) with
        | .ret v _ => v == 0
        | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileOModule mOIdOwned)) with
        | .ret v _ => v == 0
        | _ => false)

example (s : State) (h : runModuleO 10 mOIdOwned = .ret 0 s) :
    runFLModule 10 (compileOModule mOIdOwned) = .ret 0 s :=
  ((compileO_correct (m := mOIdOwned) (gas := 10) (by decide)).1 0 s h).1

/-! ## 正例四：borrowed 只读，调用方保留所有权并释放 -/

def oRead : OFun := {
  name := 3
  params := [{ name := 0, mode := .borrowPtr }]
  retMode := .scalar
  body := [.base (.store (.var 0) (.const 5)), .ret (.load (.var 0))]
}

def mORead : OModule := {
  funs := [oRead]
  main := [.base (.set 0 (.alloc (.const 1))),
           .call 3 [.var 0] 1,
           .base (.free (.var 0)),
           .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mORead = true := by decide

#guard runValueO 10 mORead == some 0
#guard (match runFLModule 10 (compileOModule mORead) with
        | .ret v _ => v == 0
        | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileOModule mORead)) with
        | .ret v _ => v == 0
        | _ => false)

example (s : State) (h : runModuleO 10 mORead = .ret 0 s) :
    runFLModule 10 (compileOModule mORead) = .ret 0 s :=
  ((compileO_correct (m := mORead) (gas := 10) (by decide)).1 0 s h).1

/-! ## 正例五：标量参数/返回（返回值 42） -/

def oAddOne : OFun := {
  name := 5
  params := [{ name := 0, mode := .scalar }]
  retMode := .scalar
  body := [.ret (.add (.var 0) (.const 1))]
}

def mOAddOne : OModule := {
  funs := [oAddOne]
  main := [.base (.set 0 (.const 41)), .call 5 [.var 0] 1, .ret (.var 1)]
  mainResult := 1
}

example : checkModuleO mOAddOne = true := by decide

#guard runValueO 10 mOAddOne == some 42
#guard (match runFLModule 10 (compileOModule mOAddOne) with
        | .ret v _ => v == 42
        | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileOModule mOAddOne)) with
        | .ret v _ => v == 42
        | _ => false)

example (s : State) (h : runModuleO 10 mOAddOne = .ret 42 s) :
    runFLModule 10 (compileOModule mOAddOne) = .ret 42 s :=
  ((compileO_correct (m := mOAddOne) (gas := 10) (by decide)).1 42 s h).1

/-! ## 正例六：非终止循环 ⇒ 三层均 `timeout`（不是 `err`） -/

def mOForever : OModule := {
  funs := []
  main := [.base (.while (.const 1) []), .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mOForever = true := by decide

#guard (match runModuleO 10 mOForever with | .timeout => true | _ => false)
#guard (match runFLModule 10 (compileOModule mOForever) with
        | .timeout => true
        | _ => false)
#guard (match runFXModule 10 (compileFLModule (compileOModule mOForever)) with
        | .timeout => true
        | _ => false)

/-- 定理级（LIR）：CoreOwn 超时 ⇒ LIR 超时。 -/
example (h : runModuleO 10 mOForever = .timeout) :
    runFLModule 10 (compileOModule mOForever) = .timeout :=
  (compileO_correct (m := mOForever) (gas := 10) (by decide)).2.1 h

/-! ## 负例：沿用 B5 检查器负例（编译前即拒绝） -/

example : checkModuleO mLeakParam = false := by decide
example : checkModuleO mFreeBorrow = false := by decide
example : checkModuleO mMisarg = false := by decide
example : checkModuleO mBadRet = false := by decide
example : checkModuleO mDblFree = false := by decide
example : checkModuleO mLeakReturn = false := by decide
example : checkModuleO mAlias = false := by decide
example : checkModuleO mTransferBorrow = false := by decide

end NsoarVer.Tests.OwnershipBackend
