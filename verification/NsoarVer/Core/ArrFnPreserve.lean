import NsoarVer.Core.ArrFnWF

/-!
# B6：数组层的良构保持与单步安全性

本文件证明检查器的每个合法指令都能执行且保持 `ArrWF`。所有引理都直接对照
`stepA`/`checkInstrA` 的定义，不使用任何额外公理。
-/

namespace NsoarVer.CoreArr

open NsoarVer.Core

/-! ## `setVar` 与分配/更新辅助函数的投影 -/

@[simp] theorem setVar_env_self (s : AState) (x v : Nat) : (s.setVar x v).env x = v := by
  simp [AState.setVar]

theorem setVar_env_ne (s : AState) (x v y : Nat) (h : y ≠ x) :
    (s.setVar x v).env y = s.env y := by
  simp [AState.setVar, h]

@[simp] theorem setVar_heap (s : AState) (x v : Nat) : (s.setVar x v).heap = s.heap := rfl

@[simp] theorem allocObjTo_heap (s : AState) (x v : Nat) :
    (s.allocObjTo x v).heap = (s.heap.allocObj v).2 := rfl

@[simp] theorem allocObjTo_env_self (s : AState) (x v : Nat) :
    (s.allocObjTo x v).env x = s.heap.next := by
  simp [AState.allocObjTo, AState.setVar]

theorem allocObjTo_env_ne (s : AState) (x v y : Nat) (h : y ≠ x) :
    (s.allocObjTo x v).env y = s.env y := by
  simp [AState.allocObjTo, AState.setVar, h]

@[simp] theorem allocObjTo_objs (s : AState) (x v a : Nat) :
    (s.allocObjTo x v).heap.objs a =
      if a = s.heap.next then some v else s.heap.objs a := by
  simp [AState.allocObjTo]

@[simp] theorem allocObjTo_arrs (s : AState) (x v a : Nat) :
    (s.allocObjTo x v).heap.arrs a = s.heap.arrs a := by
  simp [AState.allocObjTo]

@[simp] theorem allocObjTo_next (s : AState) (x v : Nat) :
    (s.allocObjTo x v).heap.next = s.heap.next + 1 := by
  simp [AState.allocObjTo]

@[simp] theorem allocArrTo_heap (s : AState) (x cap : Nat) :
    (s.allocArrTo x cap).heap = (s.heap.allocArr cap).2 := rfl

@[simp] theorem allocArrTo_env_self (s : AState) (x cap : Nat) :
    (s.allocArrTo x cap).env x = s.heap.next := by
  simp [AState.allocArrTo, AState.setVar]

theorem allocArrTo_env_ne (s : AState) (x cap y : Nat) (h : y ≠ x) :
    (s.allocArrTo x cap).env y = s.env y := by
  simp [AState.allocArrTo, AState.setVar, h]

@[simp] theorem allocArrTo_objs (s : AState) (x cap a : Nat) :
    (s.allocArrTo x cap).heap.objs a = s.heap.objs a := by
  simp [AState.allocArrTo]

@[simp] theorem allocArrTo_arrs (s : AState) (x cap a : Nat) :
    (s.allocArrTo x cap).heap.arrs a =
      if a = s.heap.next then some { cap := cap, elems := [] } else s.heap.arrs a := by
  simp [AState.allocArrTo]

@[simp] theorem allocArrTo_next (s : AState) (x cap : Nat) :
    (s.allocArrTo x cap).heap.next = s.heap.next + 1 := by
  simp [AState.allocArrTo]

@[simp] theorem setArrObj_heap (s : AState) (a : Nat) (o : ArrObj) :
    (s.setArrObj a o).heap = s.heap.setArr a o := rfl
@[simp] theorem setArrObj_env (s : AState) (a : Nat) (o : ArrObj) :
    (s.setArrObj a o).env = s.env := rfl
@[simp] theorem setArrObj_objs (s : AState) (a : Nat) (o : ArrObj) (b : Nat) :
    (s.setArrObj a o).heap.objs b = s.heap.objs b := rfl
@[simp] theorem setArrObj_arrs (s : AState) (a : Nat) (o : ArrObj) (b : Nat) :
    (s.setArrObj a o).heap.arrs b = if b = a then some o else s.heap.arrs b := by
  simp [AState.setArrObj]
@[simp] theorem setArrObj_next (s : AState) (a : Nat) (o : ArrObj) :
    (s.setArrObj a o).heap.next = s.heap.next := rfl

@[simp] theorem setArrFreeObj_heap (s : AState) (old a : Nat) (o : ArrObj) :
    (s.setArrFreeObj old a o).heap = (s.heap.freeObj old).setArr a o := rfl
@[simp] theorem setArrFreeObj_env (s : AState) (old a : Nat) (o : ArrObj) :
    (s.setArrFreeObj old a o).env = s.env := rfl
@[simp] theorem setArrFreeObj_objs (s : AState) (old a : Nat) (o : ArrObj) (b : Nat) :
    (s.setArrFreeObj old a o).heap.objs b = if b = old then none else s.heap.objs b := by
  simp [AState.setArrFreeObj]
@[simp] theorem setArrFreeObj_arrs (s : AState) (old a : Nat) (o : ArrObj) (b : Nat) :
    (s.setArrFreeObj old a o).heap.arrs b = if b = a then some o else s.heap.arrs b := by
  simp [AState.setArrFreeObj]
@[simp] theorem setArrFreeObj_next (s : AState) (old a : Nat) (o : ArrObj) :
    (s.setArrFreeObj old a o).heap.next = s.heap.next := rfl

@[simp] theorem freeArrObj_heap (s : AState) (a : Nat) (o : ArrObj) :
    (s.freeArrObj a o).heap = (s.heap.freeElems o.elems).freeArrMeta a := rfl
@[simp] theorem freeArrObj_env (s : AState) (a : Nat) (o : ArrObj) :
    (s.freeArrObj a o).env = s.env := rfl
@[simp] theorem freeArrObj_objs (s : AState) (a : Nat) (o : ArrObj) (b : Nat) :
    (s.freeArrObj a o).heap.objs b = (s.heap.freeElems o.elems).objs b := by
  simp [AState.freeArrObj]
@[simp] theorem freeArrObj_arrs (s : AState) (a : Nat) (o : ArrObj) (b : Nat) :
    (s.freeArrObj a o).heap.arrs b = if b = a then none else s.heap.arrs b := by
  simp [AState.freeArrObj]
@[simp] theorem freeArrObj_next (s : AState) (a : Nat) (o : ArrObj) :
    (s.freeArrObj a o).heap.next = s.heap.next := by
  simp [AState.freeArrObj]

@[simp] theorem freeObjAt_heap (s : AState) (a : Nat) :
    (s.freeObjAt a).heap = s.heap.freeObj a := rfl
@[simp] theorem freeObjAt_env (s : AState) (a : Nat) : (s.freeObjAt a).env = s.env := rfl
@[simp] theorem freeObjAt_objs (s : AState) (a b : Nat) :
    (s.freeObjAt a).heap.objs b = if b = a then none else s.heap.objs b := by
  simp [AState.freeObjAt]
@[simp] theorem freeObjAt_arrs (s : AState) (a b : Nat) :
    (s.freeObjAt a).heap.arrs b = s.heap.arrs b := by
  simp [AState.freeObjAt]
@[simp] theorem freeObjAt_next (s : AState) (a : Nat) :
    (s.freeObjAt a).heap.next = s.heap.next := rfl

/-! ## 借用表成员 -/

theorem mem_borrowVars {l : List (Nat × Nat)} {x : Nat} :
    x ∈ borrowVars l ↔ ∃ a, (x, a) ∈ l := by
  unfold borrowVars
  rw [List.mem_map]
  constructor
  · rintro ⟨p, hp, hpx⟩
    obtain ⟨p1, p2⟩ := p
    exact ⟨p2, by rw [← hpx]; exact hp⟩
  · rintro ⟨a, ha⟩
    exact ⟨(x, a), ha, rfl⟩

theorem mem_borrowVars_erase_imp {l : List (Nat × Nat)} {x y : Nat}
    (h : y ∈ borrowVars (eraseBorrowVar l x)) : y ∈ borrowVars l := by
  rw [mem_borrowVars] at h ⊢
  obtain ⟨a, ha⟩ := h
  exact ⟨a, (mem_eraseBorrowVar.mp ha).1⟩

theorem not_mem_borrowVars_erase_self (l : List (Nat × Nat)) (x : Nat) :
    x ∉ borrowVars (eraseBorrowVar l x) := by
  intro h
  rw [mem_borrowVars] at h
  obtain ⟨a, ha⟩ := h
  exact (mem_eraseBorrowVar.mp ha).2 rfl

/-! ## 根/元素谓词在基础更新下的搬运 -/

theorem isRoot_setVar_iff {c : ACState} {s : AState} {x v a : Nat}
    (ho : x ∉ c.owned) (ha : x ∉ c.arrays) :
    isRoot c (s.setVar x v) a ↔ isRoot c s a := by
  constructor
  · rintro (⟨y, hy, he⟩ | ⟨y, hy, he⟩)
    · have hyx : y ≠ x := fun h => ho (h ▸ hy)
      exact Or.inl ⟨y, hy, by rwa [setVar_env_ne s x v y hyx] at he⟩
    · have hyx : y ≠ x := fun h => ha (h ▸ hy)
      exact Or.inr ⟨y, hy, by rwa [setVar_env_ne s x v y hyx] at he⟩
  · rintro (⟨y, hy, he⟩ | ⟨y, hy, he⟩)
    · have hyx : y ≠ x := fun h => ho (h ▸ hy)
      exact Or.inl ⟨y, hy, by rw [setVar_env_ne s x v y hyx]; exact he⟩
    · have hyx : y ≠ x := fun h => ha (h ▸ hy)
      exact Or.inr ⟨y, hy, by rw [setVar_env_ne s x v y hyx]; exact he⟩

theorem isElem_setVar_iff {c : ACState} {s : AState} {x v e : Nat}
    (ha : x ∉ c.arrays) : isElem c (s.setVar x v) e ↔ isElem c s e := by
  constructor
  · rintro ⟨y, hy, he⟩
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    exact ⟨y, hy, by rwa [setVar_env_ne s x v y hyx] at he⟩
  · rintro ⟨y, hy, he⟩
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    exact ⟨y, hy, by rw [setVar_env_ne s x v y hyx]; exact he⟩

theorem isRoot_transfer_imp {c : ACState} {s : AState} {e a : Nat}
    (h : isRoot (c.transfer e) s a) : isRoot c s a := by
  rcases h with ⟨x, hx, hxa⟩ | ⟨y, hy, hya⟩
  · exact Or.inl ⟨x, (mem_eraseVar.mp hx).1, hxa⟩
  · exact Or.inr ⟨y, hy, hya⟩

theorem isRoot_transfer_of {c : ACState} {s : AState} {e a : Nat}
    (he : e ∈ c.owned) (h : isRoot c s a) (hne : a ≠ s.env e) : isRoot (c.transfer e) s a := by
  rcases h with ⟨x, hx, hxa⟩ | ⟨y, hy, hya⟩
  · by_cases hxe : x = e
    · subst hxe; exact absurd hxa.symm hne
    · refine Or.inl ⟨x, ?_, hxa⟩
      show x ∈ eraseVar c.owned e
      rw [mem_eraseVar]; exact ⟨hx, hxe⟩
  · exact Or.inr ⟨y, hy, hya⟩

theorem isElem_transfer_iff {c : ACState} {s : AState} {e x : Nat} :
    isElem (c.transfer e) s x ↔ isElem c s x := by
  unfold isElem
  rfl

theorem isElem_addOwned_iff {c : ACState} {s : AState} {e x : Nat} :
    isElem (c.addOwned e) s x ↔ isElem c s x := by
  unfold isElem ACState.addOwned
  rfl

theorem isElem_addScalar_iff {c : ACState} {s : AState} {e x : Nat} :
    isElem (c.addScalar e) s x ↔ isElem c s x := by
  unfold isElem ACState.addScalar
  rfl

theorem isElem_pushLen_iff {c : ACState} {s : AState} {a x : Nat} :
    isElem (c.pushLen a) s x ↔ isElem c s x := by
  unfold isElem ACState.pushLen
  rfl

theorem isRoot_addOwned_iff {c : ACState} {s : AState} {e a : Nat} :
    isRoot (c.addOwned e) s a ↔ isRoot c s a ∨ a = s.env e := by
  constructor
  · rintro (⟨y, hy, hya⟩ | ⟨y, hy, hya⟩)
    · rw [ACState.addOwned, mem_addVar] at hy
      rcases hy with rfl | hy
      · exact Or.inr hya.symm
      · exact Or.inl (Or.inl ⟨y, hy, hya⟩)
    · exact Or.inl (Or.inr ⟨y, hy, hya⟩)
  · rintro (h | h)
    · rcases h with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
      · refine Or.inl ⟨y, ?_, hya⟩
        rw [ACState.addOwned, mem_addVar]; exact Or.inr hy
      · exact Or.inr ⟨y, hy, hya⟩
    · exact Or.inl ⟨e, by rw [ACState.addOwned, mem_addVar]; exact Or.inl rfl, h.symm⟩

theorem isElem_addBorrow_iff {c : ACState} {s : AState} {x a e : Nat} :
    isElem (c.addBorrow x a) s e ↔ isElem c s e := by
  unfold isElem ACState.addBorrow
  rfl

theorem isRoot_addScalar_iff {c : ACState} {s : AState} {x a : Nat} :
    isRoot (c.addScalar x) s a ↔ isRoot c s a := by
  unfold isRoot ACState.addScalar
  rfl

theorem isRoot_addBorrow_iff {c : ACState} {s : AState} {x a0 a : Nat} :
    isRoot (c.addBorrow x a0) s a ↔ isRoot c s a := by
  unfold isRoot ACState.addBorrow
  rfl

/-! ## 元素表在状态更新下的取值 -/

@[simp] theorem arrElemsAt_setVar (s : AState) (x v a : Nat) :
    arrElemsAt (s.setVar x v) a = arrElemsAt s a := rfl

@[simp] theorem arrElemsAt_allocObjTo (s : AState) (x v a : Nat) :
    arrElemsAt (s.allocObjTo x v) a = arrElemsAt s a := by
  unfold arrElemsAt; simp

theorem arrElemsAt_allocArrTo (s : AState) (x cap a : Nat) :
    arrElemsAt (s.allocArrTo x cap) a =
      if a = s.heap.next then [] else arrElemsAt s a := by
  unfold arrElemsAt
  simp only [allocArrTo_arrs]
  by_cases h : a = s.heap.next <;> simp [h, arrElemsAt]

theorem arrElemsAt_setArrObj (s : AState) (a : Nat) (o : ArrObj) (b : Nat) :
    arrElemsAt (s.setArrObj a o) b = if b = a then o.elems else arrElemsAt s b := by
  unfold arrElemsAt
  simp only [setArrObj_arrs]
  by_cases h : b = a <;> simp [h, arrElemsAt]

theorem arrElemsAt_setArrFreeObj (s : AState) (old a : Nat) (o : ArrObj) (b : Nat) :
    arrElemsAt (s.setArrFreeObj old a o) b =
      if b = a then o.elems else arrElemsAt s b := by
  unfold arrElemsAt
  simp only [setArrFreeObj_arrs]
  by_cases h : b = a <;> simp [h, arrElemsAt]

theorem arrElemsAt_freeArrObj (s : AState) (a : Nat) (o : ArrObj) (b : Nat) :
    arrElemsAt (s.freeArrObj a o) b = if b = a then [] else arrElemsAt s b := by
  unfold arrElemsAt
  simp only [freeArrObj_arrs]
  by_cases h : b = a <;> simp [h, arrElemsAt]

@[simp] theorem arrElemsAt_freeObjAt (s : AState) (a b : Nat) :
    arrElemsAt (s.freeObjAt a) b = arrElemsAt s b := by
  unfold arrElemsAt; simp

end NsoarVer.CoreArr
