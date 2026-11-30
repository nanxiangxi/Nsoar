import NsoarVer.Core.OwnFnCall

namespace NsoarVer.Tests

open NsoarVer.Core
open NsoarVer.CoreOwn

/-! ## B5 所有权契约测试

正例覆盖：owned 分配后返回并释放、owned 形参被消费、borrow 只读且调用方保留
所有权、owned 形参作为 owned 返回交回。负例覆盖：owned 形参未消费、borrow 被
释放、owned 形参收到标量实参、owned 返回没有拥有值、双重释放、owned 返回泄漏、
同一 owned 实参别名、borrow 形参非法转移。
-/

/-! ### 正例：owned 分配 → 返回 → 调用方释放 -/

def mkFun : OFun := {
  name := 1
  params := []
  retMode := .ownedPtr
  body := [.ret (.alloc (.const 1))]
}

def mAllocRet : OModule := {
  funs := [mkFun]
  main := [.call 1 [] 0, .base (.free (.var 0)), .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mAllocRet = true := by decide
#guard runValueO 10 mAllocRet == some 0

example : runModuleO 10 mAllocRet ≠ .err := checkModuleO_sound (by decide)

example (s : State) (h : runModuleO 10 mAllocRet = .ret 0 s) :
    (∀ a, s.heap.size a = none) :=
  (checkModuleO_ret_no_leak (by decide) h).1

/-! ### 正例：owned 形参被消费（free） -/

def consumeFun : OFun := {
  name := 2
  params := [{ name := 0, mode := .ownedPtr }]
  retMode := .scalar
  body := [.base (.free (.var 0)), .ret (.const 0)]
}

def mConsume : OModule := {
  funs := [consumeFun]
  main := [.base (.set 0 (.alloc (.const 1))), .call 2 [.var 0] 1, .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mConsume = true := by decide
#guard runValueO 10 mConsume == some 0
example : runModuleO 10 mConsume ≠ .err := checkModuleO_sound (by decide)

/-! ### 正例：borrow 只读，调用方保留所有权 -/

def rdFun : OFun := {
  name := 3
  params := [{ name := 0, mode := .borrowPtr }]
  retMode := .scalar
  body := [.base (.store (.var 0) (.const 5)), .ret (.load (.var 0))]
}

def mBorrow : OModule := {
  funs := [rdFun]
  main := [.base (.set 0 (.alloc (.const 1))),
           .call 3 [.var 0] 1,
           .base (.free (.var 0)),
           .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mBorrow = true := by decide
#guard runValueO 10 mBorrow == some 0
example : runModuleO 10 mBorrow ≠ .err := checkModuleO_sound (by decide)

/-! ### 正例：owned 形参作为 owned 返回交回 -/

def idOwned : OFun := {
  name := 4
  params := [{ name := 0, mode := .ownedPtr }]
  retMode := .ownedPtr
  body := [.ret (.var 0)]
}

def mOwnedRound : OModule := {
  funs := [idOwned]
  main := [.base (.set 0 (.alloc (.const 1))),
           .call 4 [.var 0] 1,
           .base (.free (.var 1)),
           .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mOwnedRound = true := by decide
#guard runValueO 10 mOwnedRound == some 0
example : runModuleO 10 mOwnedRound ≠ .err := checkModuleO_sound (by decide)

/-! ### 负例：owned 形参未消费 -/

def leakParam : OFun := {
  name := 2
  params := [{ name := 0, mode := .ownedPtr }]
  retMode := .scalar
  body := [.ret (.const 0)]
}

def mLeakParam : OModule := {
  funs := [leakParam]
  main := [.base (.set 0 (.alloc (.const 1))), .call 2 [.var 0] 1, .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mLeakParam = false := by decide

/-! ### 负例：borrow 形参被释放 -/

def freeBorrow : OFun := {
  name := 2
  params := [{ name := 0, mode := .borrowPtr }]
  retMode := .scalar
  body := [.base (.free (.var 0)), .ret (.const 0)]
}

def mFreeBorrow : OModule := {
  funs := [freeBorrow]
  main := [.ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mFreeBorrow = false := by decide

/-! ### 负例：owned 形参收到标量实参 -/

def mMisarg : OModule := {
  funs := [consumeFun]
  main := [.base (.set 0 (.const 1)), .call 2 [.var 0] 1, .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mMisarg = false := by decide

/-! ### 负例：owned 返回没有拥有值 -/

def badRetFun : OFun := {
  name := 1
  params := []
  retMode := .ownedPtr
  body := [.ret (.const 7)]
}

def mBadRet : OModule := {
  funs := [badRetFun]
  main := [.ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mBadRet = false := by decide

/-! ### 负例：双重释放 -/

def dblFree : OFun := {
  name := 2
  params := [{ name := 0, mode := .ownedPtr }]
  retMode := .scalar
  body := [.base (.free (.var 0)), .base (.free (.var 0)), .ret (.const 0)]
}

def mDblFree : OModule := {
  funs := [dblFree]
  main := [.base (.set 0 (.alloc (.const 1))), .call 2 [.var 0] 1, .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mDblFree = false := by decide

/-! ### 负例：owned 返回被调用方泄漏 -/

def mLeakReturn : OModule := {
  funs := [mkFun]
  main := [.call 1 [] 0, .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mLeakReturn = false := by decide

/-! ### 负例：同一 owned 实参别名（双转移） -/

def twoOwned : OFun := {
  name := 2
  params := [{ name := 0, mode := .ownedPtr }, { name := 1, mode := .ownedPtr }]
  retMode := .scalar
  body := [.base (.free (.var 0)), .base (.free (.var 1)), .ret (.const 0)]
}

def mAlias : OModule := {
  funs := [twoOwned]
  main := [.base (.set 0 (.alloc (.const 1))),
           .call 2 [.var 0, .var 0] 1,
           .ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mAlias = false := by decide

/-! ### 负例：borrow 形参被转移成 owned -/

def transferBorrow : OFun := {
  name := 5
  params := [{ name := 0, mode := .borrowPtr }]
  retMode := .scalar
  body := [.call 2 [.var 0] 1, .ret (.const 0)]
}

def mTransferBorrow : OModule := {
  funs := [consumeFun, transferBorrow]
  main := [.ret (.const 0)]
  mainResult := 0
}

example : checkModuleO mTransferBorrow = false := by decide

end NsoarVer.Tests
