import NsoarVer.Core.StrFnSteps

namespace NsoarVer.Tests.StrTests

open NsoarVer.CoreStr

/-- 正例：new/dup/len/get/concat/release 全部配对。 -/
def mOk : SModule :=
  { main := [.newStr 1 [1, 2, 3],
             .dupStr 2 1,
             .strLen 3 1,
             .strGet 4 1 1,
             .concatStr 5 1 2,
             .releaseStr 1,
             .releaseStr 2,
             .releaseStr 5],
    mainResult := 4 }

/-- 泄漏：new 后不 release。 -/
def mLeak : SModule :=
  { main := [.newStr 1 [9]], mainResult := 1 }

/-- 双重释放。 -/
def mDouble : SModule :=
  { main := [.newStr 1 [9], .releaseStr 1, .releaseStr 1], mainResult := 1 }

/-- 释放后使用。 -/
def mUAF : SModule :=
  { main := [.newStr 1 [9], .releaseStr 1, .strLen 2 1], mainResult := 2 }

/-- 覆盖 live 引用（未释放）。 -/
def mOverwrite : SModule :=
  { main := [.newStr 1 [9], .scalSet 1 0], mainResult := 1 }

/-- 越界读取。 -/
def mOOB : SModule :=
  { main := [.newStr 1 [9], .strGet 2 1 1,
             .releaseStr 1], mainResult := 2 }

/-- 对已释放引用做 retain。 -/
def mDupDead : SModule :=
  { main := [.newStr 1 [9], .releaseStr 1, .dupStr 2 1],
    mainResult := 2 }

#guard checkModuleS mOk = true
#guard runValueS mOk == some 2
#guard checkModuleS mLeak = false
#guard checkModuleS mDouble = false
#guard checkModuleS mUAF = false
#guard checkModuleS mOverwrite = false
#guard checkModuleS mOOB = false
#guard checkModuleS mDupDead = false

example : checkModuleS mOk = true := by decide
example : runValueS mOk = some 2 := by decide

/-- 定理接口：检查通过的模块正常返回时堆中没有字符串对象。 -/
example : ∃ s, runModuleS mOk = some (s.env mOk.mainResult, s) ∧
    (∀ a o, s.heap.strs a = some o → False) :=
  checkModuleS_sound (by decide)


/-- clone 按值复制：两个引用独立释放。 -/
def mClone : SModule :=
  { main := [.newStr 1 [1, 2], .cloneStr 2 1,
             .strLen 3 2, .releaseStr 1, .releaseStr 2],
    mainResult := 3 }

/-- 内容相等返回 1；不等返回 0。 -/
def mEq : SModule :=
  { main := [.newStr 1 [1, 2], .cloneStr 2 1, .strEq 3 1 2,
             .releaseStr 1, .releaseStr 2], mainResult := 3 }

def mNe : SModule :=
  { main := [.newStr 1 [1], .newStr 2 [2], .strEq 3 1 2,
             .releaseStr 1, .releaseStr 2], mainResult := 3 }

/-- clone 已释放引用 / 比较已释放引用：拒绝。 -/
def mCloneDead : SModule :=
  { main := [.newStr 1 [1], .releaseStr 1, .cloneStr 2 1], mainResult := 2 }

def mEqDead : SModule :=
  { main := [.newStr 1 [1], .releaseStr 1, .strEq 2 1 1], mainResult := 2 }

#guard checkModuleS mClone = true
#guard runValueS mClone == some 2
#guard checkModuleS mEq = true
#guard runValueS mEq == some 1
#guard checkModuleS mNe = true
#guard runValueS mNe == some 0
#guard checkModuleS mCloneDead = false
#guard checkModuleS mEqDead = false


/-- strIsEmpty：空串返回 1，非空返回 0；不改变引用。 -/
def mEmpty : SModule :=
  { main := [.newStr 1 [], .strIsEmpty 2 1, .releaseStr 1], mainResult := 2 }

def mNonEmpty : SModule :=
  { main := [.newStr 1 [7], .strIsEmpty 2 1, .releaseStr 1], mainResult := 2 }

def mEmptyDead : SModule :=
  { main := [.newStr 1 [], .releaseStr 1, .strIsEmpty 2 1], mainResult := 2 }

#guard checkModuleS mEmpty = true
#guard runValueS mEmpty == some 1
#guard checkModuleS mNonEmpty = true
#guard runValueS mNonEmpty == some 0
#guard checkModuleS mEmptyDead = false


/-- repeatStr 按值重复；长度 = n * 原长度。 -/
def mRepeat : SModule :=
  { main := [.newStr 1 [1, 2], .repeatStr 2 1 3, .strLen 3 2,
             .releaseStr 1, .releaseStr 2], mainResult := 3 }

def mRepeat0 : SModule :=
  { main := [.newStr 1 [1, 2], .repeatStr 2 1 0, .strLen 3 2,
             .releaseStr 1, .releaseStr 2], mainResult := 3 }

def mRepeatDead : SModule :=
  { main := [.newStr 1 [1], .releaseStr 1, .repeatStr 2 1 2], mainResult := 2 }

#guard checkModuleS mRepeat = true
#guard runValueS mRepeat == some 6
#guard checkModuleS mRepeat0 = true
#guard runValueS mRepeat0 == some 0
#guard checkModuleS mRepeatDead = false

end NsoarVer.Tests.StrTests
