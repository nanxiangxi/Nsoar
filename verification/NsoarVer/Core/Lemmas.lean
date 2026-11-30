import NsoarVer.Core.Checker

namespace NsoarVer.Core

/-! ## 检查器集合操作的引理 -/

@[simp] theorem has_eq_true {xs : Vars} {x : Nat} : has xs x = true ↔ x ∈ xs :=
  memB_eq_true

theorem has_eq_false {xs : Vars} {x : Nat} : has xs x = false ↔ x ∉ xs := by
  constructor
  · intro h hx
    have ht : has xs x = true := has_eq_true.mpr hx
    rw [h] at ht
    exact Bool.noConfusion ht
  · intro hx
    cases hb : has xs x with
    | false => rfl
    | true =>
        exfalso
        exact absurd (has_eq_true.mp hb) hx

theorem mem_addVar {xs : Vars} {x y : Nat} : y ∈ addVar xs x ↔ y = x ∨ y ∈ xs := by
  unfold addVar
  by_cases hx : x ∈ xs
  · have h : has xs x = true := has_eq_true.mpr hx
    rw [if_pos h]
    constructor
    · intro hy; exact Or.inr hy
    · rintro (rfl | hy)
      · exact hx
      · exact hy
  · have h : has xs x = false := has_eq_false.mpr hx
    simp [h, hx]

theorem mem_eraseVar {xs : Vars} {x y : Nat} :
    y ∈ eraseVar xs x ↔ y ∈ xs ∧ y ≠ x := by
  unfold eraseVar
  simp [List.mem_filter]

theorem nodup_addVar {xs : Vars} {x : Nat} (h : xs.Nodup) : (addVar xs x).Nodup := by
  unfold addVar
  by_cases hx : x ∈ xs
  · have hh : has xs x = true := has_eq_true.mpr hx
    simp [hh, h]
  · have hh : has xs x = false := has_eq_false.mpr hx
    simp [hh, List.nodup_cons, hx, h]

theorem nodup_eraseVar {xs : Vars} {x : Nat} (h : xs.Nodup) : (eraseVar xs x).Nodup := by
  unfold eraseVar
  exact h.filter _

theorem not_mem_eraseVar_self {xs : Vars} {x : Nat} : x ∉ eraseVar xs x := by
  simp [mem_eraseVar]

/-! ## 静态类型查询 -/

theorem ty_ptr_of_mem {c : CState} {x : Nat} (h : x ∈ c.live) : c.ty x = some .ptr := by
  unfold CState.ty
  simp [has, h]

theorem ty_scal_of_mem {c : CState} {x : Nat} (h : x ∈ c.scal) (hp : x ∉ c.live) :
    c.ty x = some .i64 := by
  unfold CState.ty
  simp [has, h, hp]

theorem mem_live_of_ty_ptr {c : CState} {x : Nat} (h : c.ty x = some .ptr) : x ∈ c.live := by
  unfold CState.ty at h
  by_cases hp : x ∈ c.live
  · exact hp
  · simp [has, hp] at h

theorem mem_scal_of_ty_i64 {c : CState} {x : Nat} (h : c.ty x = some .i64) :
    x ∈ c.scal ∧ x ∉ c.live := by
  unfold CState.ty at h
  by_cases hp : x ∈ c.live
  · simp [has, hp] at h
  · simp [has, hp] at h
    exact ⟨h, hp⟩

theorem ty_none_of_not_mem {c : CState} {x : Nat} (hp : x ∉ c.live) (hs : x ∉ c.scal) :
    c.ty x = none := by
  unfold CState.ty
  simp [has, hp, hs]

end NsoarVer.Core
