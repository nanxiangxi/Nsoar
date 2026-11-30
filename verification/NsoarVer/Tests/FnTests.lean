import NsoarVer.Core.FnSoundness

namespace NsoarVer.Tests

open NsoarVer.Core
open NsoarVer.CoreFn

/-! ## 正例：单函数 -/

/-- 函数 add1(x) = x + 1；main 调用它并返回。 -/
def addOne : Fun := {
  name := 1
  params := [0]
  result := 1
  body := [.ret (.add (.var 0) (.const 1))]
}

def m1 : Module := {
  funs := [addOne]
  main := [.call 1 [.const 41] 0, .ret (.var 0)]
  mainResult := 0
}

example : checkModule m1 = true := by decide

/-! 编译期求值检查：add1(41) = 42。
    `runBody` 用良基递归定义，`decide`/内核无法归约，但 `#guard` 走
    编译后的求值器，能在构建期真正执行并校验结果。 -/
#guard runValue 10 m1 == some 42

/-- 由 B1 主定理：检查通过 ⇒ 不会进入 err。 -/
example : runModule 10 m1 ≠ .err := checkModule_sound (by decide)

/-- 正常返回时堆为空（无泄漏），且返回值来自 mainResult。 -/
example (s : State) (h : runModule 10 m1 = .ret 42 s) :
    (∀ a, s.heap.size a = none) ∧ (42 : Nat) = s.env m1.mainResult :=
  checkModule_ret_no_leak (by decide) h

/-! ## 正例：函数间调用 -/

def gFun : Fun := { name := 2, params := [], result := 1, body := [.ret (.const 7)] }

def fFun : Fun := { name := 1, params := [0], result := 1, body := [.call 2 [] 5, .ret (.var 5)] }

def mMutual : Module := {
  funs := [fFun, gFun]
  main := [.call 1 [.const 3] 0, .ret (.var 0)]
  mainResult := 0
}

example : checkModule mMutual = true := by decide
#guard runValue 10 mMutual == some 7
example : runModule 10 mMutual ≠ .err := checkModule_sound (by decide)

/-! ## 正例：递归（自调用）与燃料 -/

/-- 无终止条件的自递归；检查器接受（结构与契约正确），
    运行由燃料约束为 timeout（不是 err）。 -/
def recFun : Fun := { name := 1, params := [0], result := 1, body := [.call 1 [.var 0] 2, .ret (.var 2)] }

def mRec : Module := {
  funs := [recFun]
  main := [.call 1 [.const 0] 0, .ret (.var 0)]
  mainResult := 0
}

example : checkModule mRec = true := by decide
/-! 无终止递归在燃料耗尽时返回 timeout（不是 err）。 -/
#guard (match runModule 10 mRec with | .timeout => true | _ => false)
example : runModule 10 mRec ≠ .err := checkModule_sound (by decide)

/-! ## 负例：检查器拒绝的模块 -/

/-- 错误实参数目。 -/
def mBadArity : Module := {
  funs := [addOne]
  main := [.call 1 [.const 1, .const 2] 0, .ret (.var 0)]
  mainResult := 0
}

example : checkModule mBadArity = false := by decide

/-- 调用不存在的函数。 -/
def mMissing : Module := {
  funs := [addOne]
  main := [.call 9 [] 0, .ret (.var 0)]
  mainResult := 0
}

example : checkModule mMissing = false := by decide

/-- 被调函数自身未通过检查（其函数体调用实参数目错误）⇒ 整个模块被拒绝，
    即使 main 对它的调用本身形式正确。 -/
def badCallee : Fun := { name := 2, params := [0], result := 1, body := [.call 1 [.const 1, .const 2] 3, .ret (.var 3)] }

def mBadCallee : Module := {
  funs := [addOne, badCallee]
  main := [.call 2 [.const 5] 0, .ret (.var 0)]
  mainResult := 0
}

example : checkModule mBadCallee = false := by decide

/-- 函数体 alloc 后不 free（泄漏）⇒ 出口仍有存活指针，拒绝。 -/
def leakFun : Fun := { name := 1, params := [], result := 1, body := [.base (.set 0 (.alloc (.const 1))), .ret (.const 0)] }

def mLeakFun : Module := {
  funs := [leakFun]
  main := [.ret (.const 0)]
  mainResult := 0
}

example : checkModule mLeakFun = false := by decide

/-- 空函数体（无返回）被拒绝。 -/
def emptyFun : Fun := { name := 1, params := [], result := 1, body := [] }

def mEmptyFun : Module := {
  funs := [emptyFun]
  main := [.ret (.const 0)]
  mainResult := 0
}

example : checkModule mEmptyFun = false := by decide

/-- main 不以 ret 结束被拒绝。 -/
def mNoRet : Module := {
  funs := []
  main := [.base .skip]
  mainResult := 0
}

example : checkModule mNoRet = false := by decide

/-- 空的 main 被拒绝。 -/
def mEmptyMain : Module := { funs := [], main := [], mainResult := 0 }

example : checkModule mEmptyMain = false := by decide

/-- 形参重复被拒绝。 -/
def dupParamFun : Fun := { name := 1, params := [0, 0], result := 1, body := [.ret (.var 0)] }

def mDupParam : Module := {
  funs := [dupParamFun]
  main := [.ret (.const 0)]
  mainResult := 0
}

example : checkModule mDupParam = false := by decide

/-- 结果变量出现在形参中被拒绝。 -/
def resInParamsFun : Fun := { name := 1, params := [0], result := 0, body := [.ret (.var 0)] }

def mResInParams : Module := {
  funs := [resInParamsFun]
  main := [.ret (.const 0)]
  mainResult := 0
}

example : checkModule mResInParams = false := by decide

end NsoarVer.Tests
