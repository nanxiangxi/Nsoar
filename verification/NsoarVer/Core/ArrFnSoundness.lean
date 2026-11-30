import NsoarVer.Core.ArrFnSteps

namespace NsoarVer.CoreArr

open NsoarVer.Core

/-- 检查器合法的单条数组指令不会出错，并保持 ArrWF。 -/
theorem stepA_safe {c : ACState} {s : AState} {i : AInstr} {c' : ACState}
    (hc : checkInstrA c i = some c') (hw : ArrWF c s) :
    ∃ s', stepA s i = some s' ∧ ArrWF c' s' := by
  cases i with
  | newObj x v =>
      simp only [checkInstrA] at hc
      by_cases hb : bindable c x = true
      · simp [hb] at hc
        subst c'
        exact ⟨s.allocObjTo x v, rfl, step_newObj hw hb⟩
      · simp [hb] at hc
  | newArr x cap =>
      simp only [checkInstrA] at hc
      by_cases hb : bindable c x = true
      · simp [hb] at hc
        subst c'
        exact ⟨s.allocArrTo x cap, rfl, step_newArr hw hb⟩
      · simp [hb] at hc
  | arrLen x a =>
      simp only [checkInstrA] at hc
      by_cases ha : has c.arrays a = true
      · by_cases hb : bindable c x = true
        · simp [ha, hb] at hc
          subst c'
          obtain ⟨o, ho⟩ := hw.array_live a (has_eq_true.mp ha)
          exact ⟨s.setVar x o.elems.length, by simp [stepA, ho], step_addScalar hw hb⟩
        · simp [ha, hb] at hc
      · simp [ha] at hc
  | arrGet x a i =>
      simp only [checkInstrA] at hc
      by_cases ha : has c.arrays a = true
      · by_cases hb : bindable c x = true
        · by_cases hi : i < lenOf c.alen a
          · simp [ha, hb, hi] at hc
            subst c'
            have harr : a ∈ c.arrays := has_eq_true.mp ha
            obtain ⟨o, ho⟩ := hw.array_live a harr
            have hlen : o.elems.length = lenOf c.alen a := by
              have := hw.len_spec a harr
              rwa [arrElemsAt_some ho] at this
            have hi' : i < o.elems.length := by rw [hlen]; exact hi
            refine ⟨s.setVar x (o.elems[i]), ?_, ?_⟩
            · simp [stepA, ho, List.getElem?_eq_some_iff.mpr ⟨hi', rfl⟩]
            · exact step_arrGet hw harr hb hi ho (List.getElem?_eq_some_iff.mpr ⟨hi', rfl⟩)
          · simp [ha, hb, hi] at hc
        · simp [ha, hb] at hc
      · simp [ha] at hc
  | arrPush a e =>
      simp only [checkInstrA] at hc
      by_cases ha : has c.arrays a = true
      · by_cases he : has c.owned e = true
        · simp [ha, he] at hc
          subst c'
          have harr : a ∈ c.arrays := has_eq_true.mp ha
          obtain ⟨o, ho⟩ := hw.array_live a harr
          exact ⟨s.setArrObj (s.env a) { o with elems := o.elems ++ [s.env e] },
            by simp [stepA, ho], step_arrPush hw harr (has_eq_true.mp he) ho⟩
        · simp [ha, he] at hc
      · simp [ha] at hc
  | arrSet a i e =>
      simp only [checkInstrA] at hc
      by_cases ha : has c.arrays a = true
      · by_cases he : has c.owned e = true
        · by_cases hi : i < lenOf c.alen a
          · by_cases hbs : has (borrowSrcs c.borrow) a = false
            · simp [ha, he, hi, hbs] at hc
              subst c'
              have harr : a ∈ c.arrays := has_eq_true.mp ha
              obtain ⟨o, ho⟩ := hw.array_live a harr
              have hlen : o.elems.length = lenOf c.alen a := by
                have := hw.len_spec a harr
                rwa [arrElemsAt_some ho] at this
              have hi' : i < o.elems.length := by rw [hlen]; exact hi
              refine ⟨s.setArrFreeObj (o.elems[i]) (s.env a)
                { o with elems := o.elems.set i (s.env e) }, ?_, ?_⟩
              · simp [stepA, ho, List.getElem?_eq_some_iff.mpr ⟨hi', rfl⟩]
              · exact step_arrSet hw harr (has_eq_true.mp he) hi hbs ho
                  (List.getElem?_eq_some_iff.mpr ⟨hi', rfl⟩)
            · simp [ha, he, hi, hbs] at hc
          · simp [ha, he, hi] at hc
        · simp [ha, he] at hc
      · simp [ha] at hc
  | arrFree a =>
      simp only [checkInstrA] at hc
      by_cases ha : has c.arrays a = true
      · by_cases hbs : has (borrowSrcs c.borrow) a = false
        · simp [ha, hbs] at hc
          subst c'
          have harr : a ∈ c.arrays := has_eq_true.mp ha
          obtain ⟨o, ho⟩ := hw.array_live a harr
          exact ⟨s.freeArrObj (s.env a) o, by simp [stepA, ho], step_arrFree hw harr hbs ho⟩
        · simp [ha, hbs] at hc
      · simp [ha] at hc
  | freeObj e =>
      simp only [checkInstrA] at hc
      by_cases he : has c.owned e = true
      · simp [he] at hc
        subst c'
        obtain ⟨v, hv⟩ := hw.owned_live e (has_eq_true.mp he)
        exact ⟨s.freeObjAt (s.env e), by simp [stepA, hv], step_freeObj hw (has_eq_true.mp he) hv⟩
      · simp [he] at hc
  | readObj x p =>
      simp only [checkInstrA] at hc
      by_cases hp : (has c.owned p || has (borrowVars c.borrow) p) = true
      · by_cases hb : bindable c x = true
        · simp [hp, hb] at hc
          subst c'
          have hex : ∃ v, s.heap.objs (s.env p) = some v := by
            rcases Bool.or_eq_true_iff.mp hp with ho | hb'
            · exact hw.owned_live p (has_eq_true.mp ho)
            · have hmem : p ∈ borrowVars c.borrow := has_eq_true.mp hb'
              simp only [borrowVars, List.mem_map] at hmem
              obtain ⟨⟨q, a⟩, hq, rfl⟩ := hmem
              obtain ⟨_, o, ho, hel⟩ := hw.borrow_elem q a hq
              exact hw.elems_live (s.env q) ⟨a, (hw.borrow_elem q a hq).1, by
                simpa [arrElemsAt_some ho] using hel⟩
          obtain ⟨v, hv⟩ := hex
          exact ⟨s.setVar x v, by simp [stepA, hv], step_addScalar hw hb⟩
        · simp [hp, hb] at hc
      · simp [hp] at hc
  | scalSet x v =>
      simp only [checkInstrA] at hc
      by_cases hb : bindable c x = true
      · simp [hb] at hc
        subst c'
        exact ⟨s.setVar x v, rfl, step_addScalar hw hb⟩
      · simp [hb] at hc

/-- 检查器合法的数组程序不会出错，并保持 ArrWF。 -/
theorem runProgA_safe (c : ACState) (s : AState) :
    ∀ (prog : List AInstr) (c' : ACState),
      checkProgA c prog = some c' → ArrWF c s →
      ∃ s', runProgA s prog = some s' ∧ ArrWF c' s' := by
  intro prog
  induction prog generalizing c s with
  | nil =>
      intro c' hc hw
      simp [checkProgA] at hc
      subst c'
      exact ⟨s, rfl, hw⟩
  | cons i rest ih =>
      intro c' hc hw
      simp only [checkProgA] at hc
      cases hci : checkInstrA c i with
      | none => simp [hci] at hc
      | some c1 =>
          simp [hci] at hc
          obtain ⟨s1, hstep, hw1⟩ := stepA_safe hci hw
          obtain ⟨s2, hrun, hw2⟩ := ih c1 s1 c' hc hw1
          exact ⟨s2, by simp [runProgA, hstep, hrun], hw2⟩

theorem nilB_eq_true {l : List Nat} : nilB l = true ↔ l = [] := by
  cases l <;> simp [nilB]

/-- 模块 soundness：检查通过 ⇒ 执行成功，且出口没有任何对象/数组（无泄漏）。 -/
theorem checkModuleA_sound {m : AModule} (h : checkModuleA m = true) :
    ∃ s, runModuleA m = some (s.env m.mainResult, s) ∧
      (∀ a v, s.heap.objs a = some v → False) ∧
      (∀ a o, s.heap.arrs a = some o → False) := by
  simp only [checkModuleA] at h
  split at h
  · rename_i c hc
    have hh := h
    simp only [Bool.and_eq_true] at hh
    have hown : c.owned = [] := nilB_eq_true.mp hh.1.1
    have harr : c.arrays = [] := nilB_eq_true.mp hh.1.2
    obtain ⟨s, hrun, hw⟩ := runProgA_safe ACState.empty initA m.main c hc ArrWF.initial
    refine ⟨s, by simp [runModuleA, hrun], ?_, ?_⟩
    · intro a v hv
      rcases hw.obj_cover a v hv with hroot | helem
      · rcases hroot with ⟨x, hx, _⟩ | ⟨y, hy, _⟩
        · rw [hown] at hx; simp at hx
        · rw [harr] at hy; simp at hy
      · rcases helem with ⟨y, hy, _⟩
        rw [harr] at hy; simp at hy
    · intro a o ho
      obtain ⟨y, hy, _⟩ := hw.arr_cover a o ho
      rw [harr] at hy; simp at hy
  · simp at h

end NsoarVer.CoreArr
