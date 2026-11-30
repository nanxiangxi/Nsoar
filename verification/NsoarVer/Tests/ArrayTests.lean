import NsoarVer.Core.ArrFnSoundness

namespace NsoarVer.Tests

open NsoarVer.CoreArr

/-- 正例：newArr/newObj/push/len/get（借用）/free。 -/
def mOk : AModule := {
  main := [
    .newArr 0 2,
    .newObj 1 42,
    .arrPush 0 1,
    .arrLen 2 0,
    .arrGet 3 0 0,
    .readObj 4 3,
    .scalSet 3 0,
    .arrFree 0
  ]
  mainResult := 2
}

example : checkModuleA mOk = true := by decide
#guard runValueA mOk == some 1

/-- 定理级：检查通过 ⇒ 执行成功且无残留对象/数组。 -/
example : ∃ s, runModuleA mOk = some (s.env mOk.mainResult, s) ∧
    (∀ a v, s.heap.objs a = some v → False) ∧
    (∀ a o, s.heap.arrs a = some o → False) :=
  checkModuleA_sound (by decide)

/-- 负例：越界读取。 -/
def mOOB : AModule := {
  main := [.newArr 0 0, .arrGet 1 0 0, .arrFree 0]
  mainResult := 1
}
example : checkModuleA mOOB = false := by decide

/-- 负例：数组泄漏（未 arrFree）。 -/
def mLeak : AModule := { main := [.newArr 0 1], mainResult := 0 }
example : checkModuleA mLeak = false := by decide

/-- 负例：双重释放。 -/
def mDouble : AModule := { main := [.newArr 0 1, .arrFree 0, .arrFree 0], mainResult := 0 }
example : checkModuleA mDouble = false := by decide

/-- 负例：push 标量/借用变量（不是 owned）。 -/
def mBadPush : AModule := {
  main := [.newArr 0 1, .scalSet 1 9, .arrPush 0 1, .arrFree 0]
  mainResult := 0
}
example : checkModuleA mBadPush = false := by decide

/-- 负例：元素泄漏（newObj 后不转移/不释放）。 -/
def mElemLeak : AModule := { main := [.newArr 0 1, .newObj 1 42, .arrFree 0], mainResult := 0 }
example : checkModuleA mElemLeak = false := by decide

end NsoarVer.Tests
