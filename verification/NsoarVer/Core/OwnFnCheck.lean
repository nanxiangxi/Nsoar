import NsoarVer.Core.OwnFnEntry

/-!
# B5：调用检查器的静态事实

- `checkCArg`/`checkCArgs` 对 `owned` 集合的精确作用：只删除 owned 实参变量；
- `checkCArgs` 保持 `owned` 的无重复性；
- `addResultO` 的成员刻画（owned/borrow/scal）。
-/

namespace NsoarVer.CoreOwn

open NsoarVer.Core

/-! ## `checkCArg` 对 owned 的作用 -/

theorem checkCArg_owned_mem {c : OState} {p : Param} {a : CArg} {c1 : OState}
    (h : checkCArg c p a = some c1) :
    ∀ y, y ∈ c1.owned ↔ y ∈ c.owned ∧ y ∉ argHeadOwned p a := by
  intro y
  rcases p with ⟨pn, pm⟩
  cases pm with
  | scalar =>
      cases a with
      | var z =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h
            subst h
            simp [argHeadOwned]
          · simp at h
      | alloc k => simp only [checkCArg] at h; simp at h
  | borrowPtr =>
      cases a with
      | var z =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h
            subst h
            simp [argHeadOwned]
          · simp at h
      | alloc k => simp only [checkCArg] at h; simp at h
  | ownedPtr =>
      cases a with
      | var z =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h
            subst h
            simp [argHeadOwned, mem_eraseVar]
          · simp at h
      | alloc k =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h
            subst h
            simp [argHeadOwned]
          · simp at h

theorem checkCArg_owned_nodup {c : OState} {p : Param} {a : CArg} {c1 : OState}
    (h : checkCArg c p a = some c1) (hn : c.owned.Nodup) : c1.owned.Nodup := by
  rcases p with ⟨pn, pm⟩
  cases pm with
  | scalar =>
      cases a with
      | var z =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h; subst h; exact hn
          · simp at h
      | alloc k => simp only [checkCArg] at h; simp at h
  | borrowPtr =>
      cases a with
      | var z =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h; subst h; exact hn
          · simp at h
      | alloc k => simp only [checkCArg] at h; simp at h
  | ownedPtr =>
      cases a with
      | var z =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h; subst h
            exact nodup_eraseVar hn
          · simp at h
      | alloc k =>
          simp only [checkCArg] at h
          split at h
          · simp only [Option.some.injEq] at h; subst h; exact hn
          · simp at h

theorem checkCArgs_owned_mem : ∀ (ps : List Param) (args : List CArg) (c cMid : OState),
    checkCArgs c ps args = some cMid →
    ∀ y, y ∈ cMid.owned ↔ y ∈ c.owned ∧ y ∉ ownedArgVars ps args := by
  intro ps
  induction ps with
  | nil =>
      intro args c cMid h y
      cases args with
      | nil =>
          simp only [checkCArgs, Option.some.injEq] at h
          subst h
          simp [ownedArgVars]
      | cons a as => simp [checkCArgs] at h
  | cons p ps ih =>
      intro args c cMid h y
      cases args with
      | nil => simp [checkCArgs] at h
      | cons a as =>
          simp only [checkCArgs] at h
          cases hc : checkCArg c p a with
          | none => rw [hc] at h; simp at h
          | some c1 =>
              rw [hc] at h
              have h1 := ih as c1 cMid h y
              have h0 := checkCArg_owned_mem hc y
              rw [ownedArgVars, h1, h0]
              simp only [List.mem_append, not_or]
              constructor
              · rintro ⟨⟨ha, hb⟩, hc'⟩
                exact ⟨ha, hb, hc'⟩
              · rintro ⟨ha, hb, hc'⟩
                exact ⟨⟨ha, hb⟩, hc'⟩

theorem checkCArgs_owned_nodup : ∀ (ps : List Param) (args : List CArg) (c cMid : OState),
    checkCArgs c ps args = some cMid → c.owned.Nodup → cMid.owned.Nodup := by
  intro ps
  induction ps with
  | nil =>
      intro args c cMid h hn
      cases args with
      | nil =>
          simp only [checkCArgs, Option.some.injEq] at h
          subst h
          exact hn
      | cons a as => simp [checkCArgs] at h
  | cons p ps ih =>
      intro args c cMid h hn
      cases args with
      | nil => simp [checkCArgs] at h
      | cons a as =>
          simp only [checkCArgs] at h
          cases hc : checkCArg c p a with
          | none => rw [hc] at h; simp at h
          | some c1 =>
              rw [hc] at h
              exact ih as c1 cMid h (checkCArg_owned_nodup hc hn)

/-! ## `addResultO` 的成员刻画 -/

theorem addResultO_owned_mem (rm : RMode) (c : OState) (x y : Nat) :
    y ∈ (addResultO rm c x).owned ↔ (y ∈ c.owned ∧ y ≠ x) ∨ (rm = .ownedPtr ∧ y = x) := by
  cases rm with
  | ownedPtr =>
      simp [addResultO, mem_addVar, mem_eraseVar]
      exact Or.comm
  | scalar =>
      simp [addResultO, mem_eraseVar]

theorem addResultO_borrow_mem (rm : RMode) (c : OState) (x y : Nat) :
    y ∈ (addResultO rm c x).borrow ↔ y ∈ c.borrow ∧ y ≠ x := by
  cases rm <;> simp [addResultO, mem_eraseVar]

theorem addResultO_scal_mem (rm : RMode) (c : OState) (x y : Nat) :
    y ∈ (addResultO rm c x).scal ↔ (y ∈ c.scal ∧ y ≠ x) ∨ (rm = .scalar ∧ y = x) := by
  cases rm with
  | ownedPtr => simp [addResultO, mem_eraseVar]
  | scalar =>
      simp [addResultO, mem_addVar, mem_eraseVar]
      exact Or.comm

end NsoarVer.CoreOwn
