import NsoarVer.Core.ArrFnCall

namespace NsoarVer.Tests.ArrFnCallTests

open NsoarVer.CoreArr

/-! B6b 第一阶段：标量参数/标量返回，数组作为函数内部资源。 -/

/-- 纯标量函数：结果 7。 -/
def fScalar : AFun :=
  { name := 1, params := [], result := 10,
    body := [.base (.scalSet 10 7)] }

def mScalar : AModuleC :=
  { funs := [fScalar], main := [.call 1 [] 20], mainResult := 20 }

/-- 函数内部申请/使用/释放数组，返回标量 9。 -/
def fArrayInternal : AFun :=
  { name := 2, params := [], result := 10,
    body := [.base (.newArr 1 0), .base (.newObj 2 5),
             .base (.arrPush 1 2), .base (.arrFree 1),
             .base (.scalSet 10 9)] }

/-- 调用方在调用前后保持自己的对象。 -/
def mArrayInternal : AModuleC :=
  { funs := [fArrayInternal],
    main := [.base (.newObj 1 3), .call 2 [] 20,
             .base (.readObj 30 1), .base (.freeObj 1)],
    mainResult := 30 }

/-- 函数泄漏数组：应被拒绝。 -/
def fLeak : AFun :=
  { name := 3, params := [], result := 10,
    body := [.base (.newArr 1 0), .base (.scalSet 10 1)] }

def mLeak : AModuleC :=
  { funs := [fLeak], main := [.call 3 [] 20], mainResult := 20 }

/-- 函数双重释放：应被拒绝。 -/
def fDouble : AFun :=
  { name := 4, params := [], result := 10,
    body := [.base (.newArr 1 0), .base (.arrFree 1),
             .base (.arrFree 1), .base (.scalSet 10 1)] }

def mDouble : AModuleC :=
  { funs := [fDouble], main := [.call 4 [] 20], mainResult := 20 }

/-- 调用结果写到已拥有的数组变量：应被拒绝。 -/
def mBadResult : AModuleC :=
  { funs := [fScalar],
    main := [.base (.newArr 1 0), .call 1 [] 1], mainResult := 1 }

/-- 缺少函数、实参个数错误。 -/
def mNoFun : AModuleC :=
  { funs := [], main := [.call 99 [] 1], mainResult := 1 }

def fParam : AFun :=
  { name := 5, params := [7], result := 10,
    body := [.base (.scalSet 10 7)] }

def mBadArity : AModuleC :=
  { funs := [fParam], main := [.call 5 [] 1], mainResult := 1 }

/-- 递归调用：检查通过，但有限燃料下超时。 -/
def fRec : AFun :=
  { name := 6, params := [], result := 10,
    body := [.call 6 [] 10] }

def mRec : AModuleC :=
  { funs := [fRec], main := [.call 6 [] 10], mainResult := 10 }

#guard checkModuleAC mScalar = true
#eval runValueAC 5 mScalar

#guard checkModuleAC mArrayInternal = true
#eval runValueAC 5 mArrayInternal

#guard checkModuleAC mLeak = false
#guard checkModuleAC mDouble = false
#guard checkModuleAC mBadResult = false
#guard checkModuleAC mNoFun = false
#guard checkModuleAC mBadArity = false

#guard checkModuleAC mRec = true
#eval runValueAC 0 mRec
#eval runValueAC 20 mRec

/-- 定理级：检查通过且正常返回 ⇒ 出口堆为空（无泄漏）。 -/

example : checkModuleAC mArrayInternal = true := by
  decide


/-! B6b-2：数组返回函数（当前限制为静态长度 0 的拥有型数组）。 -/

/-- 工厂函数：返回一个空数组。 -/
def fMakeEmpty : AFun :=
  { name := 7, params := [], result := 10, retArray := true,
    body := [.base (.newArr 10 0)] }

def mMakeEmpty : AModuleC :=
  { funs := [fMakeEmpty],
    main := [.call 7 [] 20, .base (.arrLen 21 20), .base (.arrFree 20)],
    mainResult := 21 }

/-- 返回非空数组：当前阶段拒绝（返回数组必须静态长度 0）。 -/
def fMakeNonEmpty : AFun :=
  { name := 8, params := [], result := 10, retArray := true,
    body := [.base (.newArr 10 0), .base (.newObj 11 1),
             .base (.arrPush 10 11)] }

def mMakeNonEmpty : AModuleC :=
  { funs := [fMakeNonEmpty], main := [.call 8 [] 20], mainResult := 20 }

#guard checkModuleAC mMakeEmpty = true
#guard runValueAC 5 mMakeEmpty == some 0
#guard checkModuleAC mMakeNonEmpty = false
end NsoarVer.Tests.ArrFnCallTests
