import NsoarVer.Core.ArrFnPreserve

/-!
# B6：数组层逐指令的良构保持

每条检查器合法的指令执行后仍满足 `ArrWF`。覆盖：

- `scalSet`/`arrLen`/`readObj`（只写标量，`addScalar`）；
- `newObj`/`newArr`（分配新根）；
- `arrGet`（建立借用视图）；
- `arrPush`/`arrSet`（转移拥有型元素进数组）；
- `arrFree`（释放数组与全部元素）；
- `freeObj`（释放单个拥有型对象）。
-/

namespace NsoarVer.CoreArr

open NsoarVer.Core

/-! ## 检查器条件辅助 -/

theorem bindable_not_owned {c : ACState} {x : Nat} (h : bindable c x = true) :
    x ∉ c.owned := by
  unfold bindable at h
  intro hx
  have ht : has c.owned x = true := has_eq_true.mpr hx
  rw [ht] at h
  simp at h

theorem bindable_not_arrays {c : ACState} {x : Nat} (h : bindable c x = true) :
    x ∉ c.arrays := by
  unfold bindable at h
  intro hx
  have ht : has c.arrays x = true := has_eq_true.mpr hx
  rw [ht] at h
  simp at h

theorem mem_borrowSrcs {l : List (Nat × Nat)} {a : Nat} :
    a ∈ borrowSrcs l ↔ ∃ x, (x, a) ∈ l := by
  unfold borrowSrcs
  rw [List.mem_map]
  constructor
  · rintro ⟨p, hp, hpa⟩
    obtain ⟨p1, p2⟩ := p
    exact ⟨p1, by rw [← hpa]; exact hp⟩
  · rintro ⟨x, hx⟩
    exact ⟨(x, a), hx, rfl⟩

theorem not_borrow_of_not_srcs {l : List (Nat × Nat)} {a x : Nat}
    (h : has (borrowSrcs l) a = false) (hb : (x, a) ∈ l) : False := by
  have hmem : a ∈ borrowSrcs l := mem_borrowSrcs.mpr ⟨x, hb⟩
  have : has (borrowSrcs l) a = true := has_eq_true.mpr hmem
  rw [h] at this
  exact Bool.noConfusion this

/-! ## 只写标量的指令 -/

theorem step_addScalar {c : ACState} {s : AState} {x v : Nat}
    (hw : ArrWF c s) (hb : bindable c x = true) :
    ArrWF (c.addScalar x) (s.setVar x v) := by
  have ho : x ∉ c.owned := bindable_not_owned hb
  have ha : x ∉ c.arrays := bindable_not_arrays hb
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa [ACState.addScalar] using hw.owned_nodup
  · simpa [ACState.addScalar] using hw.arrays_nodup
  · exact nodup_eraseBorrowVar hw.borrowV_nodup
  · intro y hy hya
    exact hw.owned_not_arrays y (by simpa [ACState.addScalar] using hy)
      (by simpa [ACState.addScalar] using hya)
  · intro y hy hbv
    exact hw.owned_not_borrowV y (by simpa [ACState.addScalar] using hy)
      (mem_borrowVars_erase_imp hbv)
  · intro y hy hbv
    exact hw.arrays_not_borrowV y (by simpa [ACState.addScalar] using hy)
      (mem_borrowVars_erase_imp hbv)
  · intro y hy
    have hyx : y ≠ x := fun h => ho (h ▸ hy)
    obtain ⟨w, hwv⟩ := hw.owned_live y hy
    refine ⟨w, ?_⟩
    rw [setVar_env_ne s x v y hyx]
    exact hwv
  · intro y hy
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    obtain ⟨o, ho'⟩ := hw.array_live y hy
    refine ⟨o, ?_⟩
    rw [setVar_env_ne s x v y hyx]
    exact ho'
  · intro y a hb'
    obtain ⟨hbel, hyx⟩ := mem_eraseBorrowVar.mp hb'
    obtain ⟨harr, o, harrs, helem⟩ := hw.borrow_elem y a hbel
    have hax : a ≠ x := fun h => ha (h ▸ harr)
    refine ⟨by simpa [ACState.addScalar] using harr, o, ?_, ?_⟩
    · rw [setVar_env_ne s x v a hax]; exact harrs
    · rw [setVar_env_ne s x v y hyx]; exact helem
  · intro e he
    rw [isElem_addScalar_iff, isElem_setVar_iff ha] at he
    obtain ⟨w, hwv⟩ := hw.elems_live e he
    exact ⟨w, by simpa using hwv⟩
  · intro a ha'
    have ha' : a ∈ c.arrays := by simpa [ACState.addScalar] using ha'
    have hax : a ≠ x := fun h => ha (h ▸ ha')
    rw [setVar_env_ne s x v a hax]
    simpa [ACState.addScalar] using hw.len_spec a ha'
  · intro y z hy hz he
    have hyx : y ≠ x := by
      rintro rfl
      rcases hy with hy | hy
      · exact ho (by simpa [ACState.addScalar] using hy)
      · exact ha (by simpa [ACState.addScalar] using hy)
    have hzx : z ≠ x := by
      rintro rfl
      rcases hz with hz | hz
      · exact ho (by simpa [ACState.addScalar] using hz)
      · exact ha (by simpa [ACState.addScalar] using hz)
    apply hw.root_inj y z
    · simpa [ACState.addScalar] using hy
    · simpa [ACState.addScalar] using hz
    · rwa [setVar_env_ne s x v y hyx, setVar_env_ne s x v z hzx] at he
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.addScalar] using hy
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    rw [setVar_env_ne s x v y hyx]
    simpa using hw.elem_list_nodup y hy'
  · intro y z e hy hz hm1 hm2
    have hy' : y ∈ c.arrays := by simpa [ACState.addScalar] using hy
    have hz' : z ∈ c.arrays := by simpa [ACState.addScalar] using hz
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    have hzx : z ≠ x := fun h => ha (h ▸ hz')
    rw [setVar_env_ne s x v y hyx] at hm1
    rw [setVar_env_ne s x v z hzx] at hm2
    exact hw.elem_owner y z e hy' hz' hm1 hm2
  · intro e he hr
    rw [isElem_addScalar_iff, isElem_setVar_iff ha] at he
    rw [isRoot_addScalar_iff, isRoot_setVar_iff ho ha] at hr
    exact hw.elems_not_root e he hr
  · intro a v hv
    simpa using hw.obj_lt_next a v hv
  · intro a o ho'
    simpa using hw.arr_lt_next a o ho'
  · intro a v o hv ho'
    exact hw.obj_not_arr a v o hv ho'
  · intro a v hv
    rcases hw.obj_cover a v hv with h | h
    · left
      rwa [isRoot_addScalar_iff, isRoot_setVar_iff ho ha]
    · right
      rwa [isElem_addScalar_iff, isElem_setVar_iff ha]
  · intro a o ho'
    obtain ⟨y, hy, henv⟩ := hw.arr_cover a o ho'
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    refine ⟨y, by simpa [ACState.addScalar] using hy, ?_⟩
    rw [setVar_env_ne s x v y hyx]
    exact henv

/-! ## 新对象/新数组：根与元素谓词的搬运引理 -/

theorem isElem_allocObjTo_iff {c : ACState} {s : AState} {x v e : Nat}
    (ha : x ∉ c.arrays) :
    isElem (c.addOwned x) (s.allocObjTo x v) e ↔ isElem c s e := by
  constructor
  · rintro ⟨y, hy, hmem⟩
    have hy' : y ∈ c.arrays := by simpa [ACState.addOwned] using hy
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    refine ⟨y, hy', ?_⟩
    rw [allocObjTo_env_ne s x v y hyx] at hmem
    simpa using hmem
  · rintro ⟨y, hy, hmem⟩
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    refine ⟨y, by simpa [ACState.addOwned] using hy, ?_⟩
    rw [allocObjTo_env_ne s x v y hyx]
    simpa using hmem

theorem isRoot_allocObjTo_iff {c : ACState} {s : AState} {x v a : Nat}
    (ho : x ∉ c.owned) (ha : x ∉ c.arrays) :
    isRoot (c.addOwned x) (s.allocObjTo x v) a ↔ isRoot c s a ∨ a = s.heap.next := by
  constructor
  · rintro (⟨y, hy, hya⟩ | ⟨y, hy, hya⟩)
    · rw [ACState.addOwned, mem_addVar] at hy
      rcases hy with rfl | hy
      · right
        rw [allocObjTo_env_self] at hya
        exact hya.symm
      · left; refine Or.inl ⟨y, hy, ?_⟩
        rwa [allocObjTo_env_ne s x v y (fun h => ho (h ▸ hy))] at hya
    · left; refine Or.inr ⟨y, ?_, ?_⟩
      · simpa [ACState.addOwned] using hy
      · rwa [allocObjTo_env_ne s x v y (fun h => ha (h ▸ (by simpa [ACState.addOwned] using hy)))] at hya
  · rintro (h | h)
    · rcases h with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
      · refine Or.inl ⟨y, ?_, ?_⟩
        · rw [ACState.addOwned, mem_addVar]; exact Or.inr hy
        · rw [allocObjTo_env_ne s x v y (fun hh => ho (hh ▸ hy))]; exact hya
      · refine Or.inr ⟨y, ?_, ?_⟩
        · simpa [ACState.addOwned] using hy
        · rw [allocObjTo_env_ne s x v y (fun hh => ha (hh ▸ hy))]; exact hya
    · subst h
      exact Or.inl ⟨x, by rw [ACState.addOwned, mem_addVar]; exact Or.inl rfl,
        allocObjTo_env_self s x v⟩

theorem isElem_allocArrTo_iff {c : ACState} {s : AState} {x cap e : Nat}
    (hw : ArrWF c s) (ha : x ∉ c.arrays) :
    isElem (c.addArray x) (s.allocArrTo x cap) e ↔ isElem c s e := by
  constructor
  · rintro ⟨y, hy, hmem⟩
    rw [ACState.addArray, mem_addVar] at hy
    rcases hy with rfl | hy
    · rw [allocArrTo_env_self, arrElemsAt_allocArrTo] at hmem
      simp at hmem
    · have hyx : y ≠ x := fun h => ha (h ▸ hy)
      obtain ⟨o, ho⟩ := hw.array_live y hy
      have hlt := hw.arr_lt_next (s.env y) o ho
      have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt hlt
      refine ⟨y, hy, ?_⟩
      rw [allocArrTo_env_ne s x cap y hyx, arrElemsAt_allocArrTo] at hmem
      simpa [hne] using hmem
  · rintro ⟨y, hy, hmem⟩
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    obtain ⟨o, ho⟩ := hw.array_live y hy
    have hlt := hw.arr_lt_next (s.env y) o ho
    have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt hlt
    refine ⟨y, ?_, ?_⟩
    · rw [ACState.addArray, mem_addVar]; exact Or.inr hy
    · rw [allocArrTo_env_ne s x cap y hyx, arrElemsAt_allocArrTo]
      simp [hne]
      exact hmem

theorem isRoot_allocArrTo_iff {c : ACState} {s : AState} {x cap a : Nat}
    (hw : ArrWF c s) (ho : x ∉ c.owned) (ha : x ∉ c.arrays) :
    isRoot (c.addArray x) (s.allocArrTo x cap) a ↔ isRoot c s a ∨ a = s.heap.next := by
  constructor
  · rintro (⟨y, hy, hya⟩ | ⟨y, hy, hya⟩)
    · left; refine Or.inl ⟨y, ?_, ?_⟩
      · simpa [ACState.addArray] using hy
      · rwa [allocArrTo_env_ne s x cap y (fun h => ho (h ▸ hy))] at hya
    · rw [ACState.addArray, mem_addVar] at hy
      rcases hy with rfl | hy
      · right
        rw [allocArrTo_env_self] at hya
        exact hya.symm
      · left; refine Or.inr ⟨y, hy, ?_⟩
        rwa [allocArrTo_env_ne s x cap y (fun h => ha (h ▸ hy))] at hya
  · rintro (h | h)
    · rcases h with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
      · refine Or.inl ⟨y, ?_, ?_⟩
        · simpa [ACState.addArray] using hy
        · rw [allocArrTo_env_ne s x cap y (fun hh => ho (hh ▸ hy))]; exact hya
      · refine Or.inr ⟨y, ?_, ?_⟩
        · rw [ACState.addArray, mem_addVar]; exact Or.inr hy
        · rw [allocArrTo_env_ne s x cap y (fun hh => ha (hh ▸ hy))]; exact hya
    · subst h
      exact Or.inr ⟨x, by rw [ACState.addArray, mem_addVar]; exact Or.inl rfl,
        allocArrTo_env_self s x cap⟩

/-! ## `newObj` -/

theorem step_newObj {c : ACState} {s : AState} {x v : Nat}
    (hw : ArrWF c s) (hb : bindable c x = true) :
    ArrWF (c.addOwned x) (s.allocObjTo x v) := by
  have ho : x ∉ c.owned := bindable_not_owned hb
  have ha : x ∉ c.arrays := bindable_not_arrays hb
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa [ACState.addOwned] using nodup_addVar hw.owned_nodup
  · simpa [ACState.addOwned] using hw.arrays_nodup
  · exact nodup_eraseBorrowVar hw.borrowV_nodup
  · intro y hy hya
    rw [ACState.addOwned, mem_addVar] at hy
    have hya' : y ∈ c.arrays := by simpa [ACState.addOwned] using hya
    rcases hy with rfl | hy
    · exact ha hya'
    · exact hw.owned_not_arrays y hy hya'
  · intro y hy hbv
    rw [ACState.addOwned, mem_addVar] at hy
    rcases hy with rfl | hy
    · exact not_mem_borrowVars_erase_self c.borrow y hbv
    · exact hw.owned_not_borrowV y hy (mem_borrowVars_erase_imp hbv)
  · intro y hy hbv
    exact hw.arrays_not_borrowV y (by simpa [ACState.addOwned] using hy)
      (mem_borrowVars_erase_imp hbv)
  · intro y hy
    rw [ACState.addOwned, mem_addVar] at hy
    rcases hy with rfl | hy
    · exact ⟨v, by simp⟩
    · have hyx : y ≠ x := fun h => ho (h ▸ hy)
      obtain ⟨w, hwv⟩ := hw.owned_live y hy
      have hlt := hw.obj_lt_next (s.env y) w hwv
      have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt hlt
      refine ⟨w, ?_⟩
      rw [allocObjTo_env_ne s x v y hyx, allocObjTo_objs]
      simp [hne, hwv]
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.addOwned] using hy
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    obtain ⟨o, ho'⟩ := hw.array_live y hy'
    refine ⟨o, ?_⟩
    rw [allocObjTo_env_ne s x v y hyx]
    simpa using ho'
  · intro y a hb'
    obtain ⟨hbel, hyx⟩ := mem_eraseBorrowVar.mp hb'
    obtain ⟨harr, o, harrs, helem⟩ := hw.borrow_elem y a hbel
    have hax : a ≠ x := fun h => ha (h ▸ harr)
    refine ⟨by simpa [ACState.addOwned] using harr, o, ?_, ?_⟩
    · rw [allocObjTo_env_ne s x v a hax]; simpa using harrs
    · rw [allocObjTo_env_ne s x v y hyx]; exact helem
  · intro e he
    have he' : isElem c s e := (isElem_allocObjTo_iff ha).mp he
    obtain ⟨w, hwv⟩ := hw.elems_live e he'
    have hlt := hw.obj_lt_next e w hwv
    have hne : e ≠ s.heap.next := Nat.ne_of_lt hlt
    refine ⟨w, ?_⟩
    rw [allocObjTo_objs]; simp [hne, hwv]
  · intro a ha'
    have ha' : a ∈ c.arrays := by simpa [ACState.addOwned] using ha'
    have hax : a ≠ x := fun h => ha (h ▸ ha')
    rw [allocObjTo_env_ne s x v a hax]
    simpa [ACState.addOwned] using hw.len_spec a ha'
  · intro y z hy hz he
    have rootOf : ∀ y, (y ∈ (c.addOwned x).owned ∨ y ∈ (c.addOwned x).arrays) → y ≠ x →
        y ∈ c.owned ∨ y ∈ c.arrays := by
      intro y hy hyx
      rcases hy with hy | hy
      · rw [ACState.addOwned, mem_addVar] at hy
        rcases hy with h | h
        · exact absurd h hyx
        · exact Or.inl h
      · exact Or.inr (by simpa [ACState.addOwned] using hy)
    by_cases hyx : y = x
    · subst y
      by_cases hzx : z = x
      · subst z; rfl
      · exfalso
        rw [allocObjTo_env_self, allocObjTo_env_ne s x v z hzx] at he
        have hzroot := rootOf z hz hzx
        rcases hzroot with h | h
        · obtain ⟨w, hwv⟩ := hw.owned_live z h
          have hlt := hw.obj_lt_next (s.env z) w hwv
          exact Nat.lt_irrefl _ (he ▸ hlt)
        · obtain ⟨o, ho'⟩ := hw.array_live z h
          have hlt := hw.arr_lt_next (s.env z) o ho'
          exact Nat.lt_irrefl _ (he ▸ hlt)
    · by_cases hzx : z = x
      · subst z
        exfalso
        rw [allocObjTo_env_ne s x v y hyx, allocObjTo_env_self] at he
        have hyroot := rootOf y hy hyx
        rcases hyroot with h | h
        · obtain ⟨w, hwv⟩ := hw.owned_live y h
          have hlt := hw.obj_lt_next (s.env y) w hwv
          exact Nat.lt_irrefl _ (he ▸ hlt)
        · obtain ⟨o, ho'⟩ := hw.array_live y h
          have hlt := hw.arr_lt_next (s.env y) o ho'
          exact Nat.lt_irrefl _ (he ▸ hlt)
      · apply hw.root_inj y z (rootOf y hy hyx) (rootOf z hz hzx)
        rwa [allocObjTo_env_ne s x v y hyx, allocObjTo_env_ne s x v z hzx] at he
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.addOwned] using hy
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    rw [allocObjTo_env_ne s x v y hyx]
    simpa using hw.elem_list_nodup y hy'
  · intro y z e hy hz hm1 hm2
    have hy' : y ∈ c.arrays := by simpa [ACState.addOwned] using hy
    have hz' : z ∈ c.arrays := by simpa [ACState.addOwned] using hz
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    have hzx : z ≠ x := fun h => ha (h ▸ hz')
    rw [allocObjTo_env_ne s x v y hyx] at hm1
    rw [allocObjTo_env_ne s x v z hzx] at hm2
    exact hw.elem_owner y z e hy' hz' hm1 hm2
  · intro e he hr
    have he' : isElem c s e := (isElem_allocObjTo_iff ha).mp he
    have hr' : isRoot c s e ∨ e = s.heap.next := (isRoot_allocObjTo_iff ho ha).mp hr
    rcases hr' with h | h
    · exact hw.elems_not_root e he' h
    · obtain ⟨w, hwv⟩ := hw.elems_live e he'
      have hlt := hw.obj_lt_next e w hwv
      exact (Nat.ne_of_lt hlt) h
  · intro a w hwv
    rw [allocObjTo_objs] at hwv
    by_cases h : a = s.heap.next
    · subst h
      rw [allocObjTo_next]
      exact Nat.lt_succ_self _
    · rw [if_neg h] at hwv
      have hlt := hw.obj_lt_next a w hwv
      rw [allocObjTo_next]
      exact Nat.lt_succ_of_lt hlt
  · intro a o ho'
    rw [allocObjTo_arrs] at ho'
    have hlt := hw.arr_lt_next a o ho'
    rw [allocObjTo_next]
    exact Nat.lt_succ_of_lt hlt
  · intro a w o hwv ho'
    rw [allocObjTo_objs] at hwv
    rw [allocObjTo_arrs] at ho'
    by_cases h : a = s.heap.next
    · have hlt := hw.arr_lt_next a o ho'
      rw [h] at hlt
      exact Nat.lt_irrefl _ hlt
    · rw [if_neg h] at hwv
      exact hw.obj_not_arr a w o hwv ho'
  · intro a w hwv
    rw [allocObjTo_objs] at hwv
    by_cases h : a = s.heap.next
    · subst h
      exact Or.inl (Or.inl ⟨x, by rw [ACState.addOwned, mem_addVar]; exact Or.inl rfl,
        allocObjTo_env_self s x v⟩)
    · rw [if_neg h] at hwv
      rcases hw.obj_cover a w hwv with h1 | h1
      · exact Or.inl ((isRoot_allocObjTo_iff ho ha).mpr (Or.inl h1))
      · exact Or.inr ((isElem_allocObjTo_iff ha).mpr h1)
  · intro a o ho'
    obtain ⟨y, hy, henv⟩ := hw.arr_cover a o (by simpa [allocObjTo_arrs] using ho')
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    refine ⟨y, by simpa [ACState.addOwned] using hy, ?_⟩
    rw [allocObjTo_env_ne s x v y hyx]; exact henv

/-! ## `newArr` -/

theorem step_newArr {c : ACState} {s : AState} {x cap : Nat}
    (hw : ArrWF c s) (hb : bindable c x = true) :
    ArrWF (c.addArray x) (s.allocArrTo x cap) := by
  have ho : x ∉ c.owned := bindable_not_owned hb
  have ha : x ∉ c.arrays := bindable_not_arrays hb
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa [ACState.addArray] using hw.owned_nodup
  · simpa [ACState.addArray] using nodup_addVar hw.arrays_nodup
  · exact nodup_eraseBorrowVar hw.borrowV_nodup
  · intro y hy hya
    have hyo : y ∈ c.owned := by simpa [ACState.addArray] using hy
    have hya' : y ∈ addVar c.arrays x := by simpa [ACState.addArray] using hya
    rw [mem_addVar] at hya'
    rcases hya' with rfl | hya'
    · exact ho hyo
    · exact hw.owned_not_arrays y hyo hya'
  · intro y hy hbv
    have hyo : y ∈ c.owned := by simpa [ACState.addArray] using hy
    exact hw.owned_not_borrowV y hyo (mem_borrowVars_erase_imp hbv)
  · intro y hy hbv
    have hya' : y ∈ addVar c.arrays x := by simpa [ACState.addArray] using hy
    rw [mem_addVar] at hya'
    rcases hya' with rfl | hya'
    · exact not_mem_borrowVars_erase_self c.borrow y hbv
    · exact hw.arrays_not_borrowV y hya' (mem_borrowVars_erase_imp hbv)
  · intro y hy
    have hyo : y ∈ c.owned := by simpa [ACState.addArray] using hy
    obtain ⟨w, hwv⟩ := hw.owned_live y hyo
    have hyx : y ≠ x := fun h => ho (h ▸ hyo)
    refine ⟨w, ?_⟩
    rw [allocArrTo_env_ne s x cap y hyx]
    simpa using hwv
  · intro y hy
    have hya' : y ∈ addVar c.arrays x := by simpa [ACState.addArray] using hy
    rw [mem_addVar] at hya'
    rcases hya' with rfl | hya'
    · refine ⟨{ cap := cap, elems := [] }, ?_⟩
      rw [allocArrTo_env_self]
      simp
    · have hyx : y ≠ x := fun h => ha (h ▸ hya')
      obtain ⟨o, ho'⟩ := hw.array_live y hya'
      have hlt := hw.arr_lt_next (s.env y) o ho'
      have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt hlt
      refine ⟨o, ?_⟩
      rw [allocArrTo_env_ne s x cap y hyx, allocArrTo_arrs]
      simp [hne]
      exact ho'
  · intro y a hb'
    obtain ⟨hbel, hyx⟩ := mem_eraseBorrowVar.mp hb'
    obtain ⟨harr, o, harrs, helem⟩ := hw.borrow_elem y a hbel
    have hax : a ≠ x := fun h => ha (h ▸ harr)
    obtain ⟨oA, hoA⟩ := hw.array_live a harr
    have hlt := hw.arr_lt_next (s.env a) oA hoA
    have hne : s.env a ≠ s.heap.next := Nat.ne_of_lt hlt
    refine ⟨by rw [ACState.addArray, mem_addVar]; exact Or.inr harr, o, ?_, ?_⟩
    · rw [allocArrTo_env_ne s x cap a hax, allocArrTo_arrs]
      simp [hne]
      exact harrs
    · rw [allocArrTo_env_ne s x cap y hyx]; exact helem
  · intro e he
    have he' : isElem c s e := (isElem_allocArrTo_iff hw ha).mp he
    obtain ⟨w, hwv⟩ := hw.elems_live e he'
    exact ⟨w, by simpa using hwv⟩
  · intro a ha'
    have hya' : a ∈ addVar c.arrays x := by simpa [ACState.addArray] using ha'
    rw [mem_addVar] at hya'
    rcases hya' with rfl | hya'
    · simp [arrElemsAt_allocArrTo, ACState.addArray, lenOf_setLen_self]
    · have hax : a ≠ x := fun h => ha (h ▸ hya')
      obtain ⟨oA, hoA⟩ := hw.array_live a hya'
      have hlt := hw.arr_lt_next (s.env a) oA hoA
      have hne : s.env a ≠ s.heap.next := Nat.ne_of_lt hlt
      rw [allocArrTo_env_ne s x cap a hax, arrElemsAt_allocArrTo]
      simp only [if_neg hne, ACState.addArray]
      rw [lenOf_setLen_ne c.alen x a 0 hax]
      exact hw.len_spec a hya'
  · intro y z hy hz he
    have rootOf : ∀ y, (y ∈ (c.addArray x).owned ∨ y ∈ (c.addArray x).arrays) → y ≠ x →
        y ∈ c.owned ∨ y ∈ c.arrays := by
      intro y hy hyx
      rcases hy with hy | hy
      · exact Or.inl (by simpa [ACState.addArray] using hy)
      · rw [ACState.addArray, mem_addVar] at hy
        rcases hy with h | h
        · exact absurd h hyx
        · exact Or.inr h
    by_cases hyx : y = x
    · subst y
      by_cases hzx : z = x
      · subst z; rfl
      · exfalso
        rw [allocArrTo_env_self, allocArrTo_env_ne s x cap z hzx] at he
        have hzroot := rootOf z hz hzx
        rcases hzroot with h | h
        · obtain ⟨w, hwv⟩ := hw.owned_live z h
          have hlt := hw.obj_lt_next (s.env z) w hwv
          exact Nat.lt_irrefl _ (he ▸ hlt)
        · obtain ⟨o, ho'⟩ := hw.array_live z h
          have hlt := hw.arr_lt_next (s.env z) o ho'
          exact Nat.lt_irrefl _ (he ▸ hlt)
    · by_cases hzx : z = x
      · subst z
        exfalso
        rw [allocArrTo_env_ne s x cap y hyx, allocArrTo_env_self] at he
        have hyroot := rootOf y hy hyx
        rcases hyroot with h | h
        · obtain ⟨w, hwv⟩ := hw.owned_live y h
          have hlt := hw.obj_lt_next (s.env y) w hwv
          exact Nat.lt_irrefl _ (he ▸ hlt)
        · obtain ⟨o, ho'⟩ := hw.array_live y h
          have hlt := hw.arr_lt_next (s.env y) o ho'
          exact Nat.lt_irrefl _ (he ▸ hlt)
      · apply hw.root_inj y z (rootOf y hy hyx) (rootOf z hz hzx)
        rwa [allocArrTo_env_ne s x cap y hyx, allocArrTo_env_ne s x cap z hzx] at he
  · intro y hy
    have hya' : y ∈ addVar c.arrays x := by simpa [ACState.addArray] using hy
    rw [mem_addVar] at hya'
    rcases hya' with rfl | hya'
    · simp [arrElemsAt_allocArrTo]
    · have hyx : y ≠ x := fun h => ha (h ▸ hya')
      obtain ⟨oA, hoA⟩ := hw.array_live y hya'
      have hlt := hw.arr_lt_next (s.env y) oA hoA
      have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt hlt
      rw [allocArrTo_env_ne s x cap y hyx, arrElemsAt_allocArrTo]
      simp only [if_neg hne]
      exact hw.elem_list_nodup y hya'
  · intro y z e hy hz hm1 hm2
    have hya' : y ∈ addVar c.arrays x := by simpa [ACState.addArray] using hy
    have hza' : z ∈ addVar c.arrays x := by simpa [ACState.addArray] using hz
    rw [mem_addVar] at hya' hza'
    rcases hya' with rfl | hya'
    · simp [arrElemsAt_allocArrTo] at hm1
    · rcases hza' with rfl | hza'
      · simp [arrElemsAt_allocArrTo] at hm2
      · have hyx : y ≠ x := fun h => ha (h ▸ hya')
        have hzx : z ≠ x := fun h => ha (h ▸ hza')
        obtain ⟨oy, hoy⟩ := hw.array_live y hya'
        obtain ⟨oz, hoz⟩ := hw.array_live z hza'
        have hneY : s.env y ≠ s.heap.next := Nat.ne_of_lt (hw.arr_lt_next (s.env y) oy hoy)
        have hneZ : s.env z ≠ s.heap.next := Nat.ne_of_lt (hw.arr_lt_next (s.env z) oz hoz)
        rw [allocArrTo_env_ne s x cap y hyx, arrElemsAt_allocArrTo] at hm1
        rw [allocArrTo_env_ne s x cap z hzx, arrElemsAt_allocArrTo] at hm2
        simp only [if_neg hneY] at hm1
        simp only [if_neg hneZ] at hm2
        exact hw.elem_owner y z e hya' hza' hm1 hm2
  · intro e he hr
    have he' : isElem c s e := (isElem_allocArrTo_iff hw ha).mp he
    have hr' : isRoot c s e ∨ e = s.heap.next := (isRoot_allocArrTo_iff hw ho ha).mp hr
    rcases hr' with h | h
    · exact hw.elems_not_root e he' h
    · obtain ⟨w, hwv⟩ := hw.elems_live e he'
      have hlt := hw.obj_lt_next e w hwv
      exact (Nat.ne_of_lt hlt) h
  · intro a w hwv
    rw [allocArrTo_objs] at hwv
    have hlt := hw.obj_lt_next a w hwv
    rw [allocArrTo_next]
    exact Nat.lt_succ_of_lt hlt
  · intro a o ho'
    rw [allocArrTo_arrs] at ho'
    by_cases h : a = s.heap.next
    · subst a
      rw [allocArrTo_next]
      exact Nat.lt_succ_self _
    · rw [if_neg h] at ho'
      have hlt := hw.arr_lt_next a o ho'
      rw [allocArrTo_next]
      exact Nat.lt_succ_of_lt hlt
  · intro a w o hwv ho'
    rw [allocArrTo_objs] at hwv
    rw [allocArrTo_arrs] at ho'
    by_cases h : a = s.heap.next
    · have hlt := hw.obj_lt_next a w hwv
      rw [h] at hlt
      exact Nat.lt_irrefl _ hlt
    · rw [if_neg h] at ho'
      exact hw.obj_not_arr a w o hwv ho'
  · intro a w hwv
    rw [allocArrTo_objs] at hwv
    rcases hw.obj_cover a w hwv with h1 | h1
    · rcases h1 with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
      · refine Or.inl (Or.inl ⟨y, ?_, ?_⟩)
        · simpa [ACState.addArray] using hy
        · rw [allocArrTo_env_ne s x cap y (fun hh => ho (hh ▸ hy))]; exact hya
      · refine Or.inl (Or.inr ⟨y, ?_, ?_⟩)
        · rw [ACState.addArray, mem_addVar]; exact Or.inr hy
        · rw [allocArrTo_env_ne s x cap y (fun hh => ha (hh ▸ hy))]; exact hya
    · exact Or.inr ((isElem_allocArrTo_iff hw ha).mpr h1)
  · intro a o ho'
    rw [allocArrTo_arrs] at ho'
    by_cases h : a = s.heap.next
    · subst a
      exact ⟨x, by rw [ACState.addArray, mem_addVar]; exact Or.inl rfl, allocArrTo_env_self s x cap⟩
    · rw [if_neg h] at ho'
      obtain ⟨y, hy, henv⟩ := hw.arr_cover a o ho'
      have hyx : y ≠ x := fun hh => ha (hh ▸ hy)
      exact ⟨y, by rw [ACState.addArray, mem_addVar]; exact Or.inr hy,
        by rw [allocArrTo_env_ne s x cap y hyx]; exact henv⟩

/-! ## `arrGet`（建立借用视图） -/

theorem step_arrGet {c : ACState} {s : AState} {x arr i e : Nat} {o : ArrObj}
    (hw : ArrWF c s) (harr : arr ∈ c.arrays) (hb : bindable c x = true)
    (hi : i < lenOf c.alen arr) (harro : s.heap.arrs (s.env arr) = some o)
    (hel : o.elems[i]? = some e) :
    ArrWF (c.addBorrow x arr) (s.setVar x e) := by
  have ho : x ∉ c.owned := bindable_not_owned hb
  have ha : x ∉ c.arrays := bindable_not_arrays hb
  have hemem : e ∈ o.elems := by
    rw [List.mem_iff_getElem?]; exact ⟨i, hel⟩
  have hax : arr ≠ x := fun h => ha (h ▸ harr)
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa [ACState.addBorrow] using hw.owned_nodup
  · simpa [ACState.addBorrow] using hw.arrays_nodup
  · change (x :: borrowVars (eraseBorrowVar c.borrow x)).Nodup
    rw [List.nodup_cons]
    exact ⟨not_mem_borrowVars_erase_self c.borrow x, nodup_eraseBorrowVar hw.borrowV_nodup⟩
  · intro y hy hya
    exact hw.owned_not_arrays y (by simpa [ACState.addBorrow] using hy)
      (by simpa [ACState.addBorrow] using hya)
  · intro y hy hbv
    have hyx : y ≠ x := fun h => ho (h ▸ hy)
    change y ∈ x :: borrowVars (eraseBorrowVar c.borrow x) at hbv
    rw [List.mem_cons] at hbv
    rcases hbv with h | h
    · exact hyx h
    · exact hw.owned_not_borrowV y hy (mem_borrowVars_erase_imp h)
  · intro y hy hbv
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    change y ∈ x :: borrowVars (eraseBorrowVar c.borrow x) at hbv
    rw [List.mem_cons] at hbv
    rcases hbv with h | h
    · exact hyx h
    · exact hw.arrays_not_borrowV y hy (mem_borrowVars_erase_imp h)
  · intro y hy
    have hyx : y ≠ x := fun h => ho (h ▸ hy)
    obtain ⟨w, hwv⟩ := hw.owned_live y hy
    refine ⟨w, ?_⟩
    rw [setVar_env_ne s x e y hyx]
    exact hwv
  · intro y hy
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    obtain ⟨o', ho'⟩ := hw.array_live y hy
    refine ⟨o', ?_⟩
    rw [setVar_env_ne s x e y hyx]
    exact ho'
  · intro y a0 hb'
    change (y, a0) ∈ (x, arr) :: eraseBorrowVar c.borrow x at hb'
    rw [List.mem_cons] at hb'
    rcases hb' with heq | hb'
    · have hyx : y = x := congrArg Prod.fst heq
      have harr2 : a0 = arr := congrArg Prod.snd heq
      subst y; subst a0
      refine ⟨harr, o, ?_, ?_⟩
      · rw [setVar_heap, setVar_env_ne s x e arr hax]; exact harro
      · rw [setVar_env_self]; exact hemem
    · obtain ⟨hbel, hyx⟩ := mem_eraseBorrowVar.mp hb'
      obtain ⟨harr3, o', harrs, helem⟩ := hw.borrow_elem y a0 hbel
      have ha0x : a0 ≠ x := fun h => ha (h ▸ harr3)
      refine ⟨harr3, o', ?_, ?_⟩
      · rw [setVar_heap, setVar_env_ne s x e a0 ha0x]; exact harrs
      · rw [setVar_env_ne s x e y hyx]; exact helem
  · intro e0 he
    rw [isElem_addBorrow_iff, isElem_setVar_iff ha] at he
    obtain ⟨w, hwv⟩ := hw.elems_live e0 he
    exact ⟨w, by simpa using hwv⟩
  · intro a0 ha'
    have ha' : a0 ∈ c.arrays := by simpa [ACState.addBorrow] using ha'
    have ha0x : a0 ≠ x := fun h => ha (h ▸ ha')
    rw [setVar_env_ne s x e a0 ha0x]
    simpa [ACState.addBorrow] using hw.len_spec a0 ha'
  · intro y z hy hz he
    have hyx : y ≠ x := by
      rintro rfl
      rcases hy with hy | hy
      · exact ho (by simpa [ACState.addBorrow] using hy)
      · exact ha (by simpa [ACState.addBorrow] using hy)
    have hzx : z ≠ x := by
      rintro rfl
      rcases hz with hz | hz
      · exact ho (by simpa [ACState.addBorrow] using hz)
      · exact ha (by simpa [ACState.addBorrow] using hz)
    apply hw.root_inj y z
    · simpa [ACState.addBorrow] using hy
    · simpa [ACState.addBorrow] using hz
    · rwa [setVar_env_ne s x e y hyx, setVar_env_ne s x e z hzx] at he
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.addBorrow] using hy
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    rw [setVar_env_ne s x e y hyx]
    simpa using hw.elem_list_nodup y hy'
  · intro y z e0 hy hz hm1 hm2
    have hy' : y ∈ c.arrays := by simpa [ACState.addBorrow] using hy
    have hz' : z ∈ c.arrays := by simpa [ACState.addBorrow] using hz
    have hyx : y ≠ x := fun h => ha (h ▸ hy')
    have hzx : z ≠ x := fun h => ha (h ▸ hz')
    rw [setVar_env_ne s x e y hyx] at hm1
    rw [setVar_env_ne s x e z hzx] at hm2
    exact hw.elem_owner y z e0 hy' hz' hm1 hm2
  · intro e0 he hr
    rw [isElem_addBorrow_iff, isElem_setVar_iff ha] at he
    rw [isRoot_addBorrow_iff, isRoot_setVar_iff ho ha] at hr
    exact hw.elems_not_root e0 he hr
  · intro a0 v hv
    simpa using hw.obj_lt_next a0 v hv
  · intro a0 o' ho'
    simpa using hw.arr_lt_next a0 o' ho'
  · intro a0 v o' hv ho'
    exact hw.obj_not_arr a0 v o' hv ho'
  · intro a0 v hv
    rcases hw.obj_cover a0 v hv with h | h
    · refine Or.inl ?_
      rw [isRoot_addBorrow_iff, isRoot_setVar_iff ho ha]
      exact h
    · refine Or.inr ?_
      rw [isElem_addBorrow_iff, isElem_setVar_iff ha]
      exact h
  · intro a0 o' ho'
    obtain ⟨y, hy, henv⟩ := hw.arr_cover a0 o' ho'
    have hyx : y ≠ x := fun h => ha (h ▸ hy)
    refine ⟨y, by simpa [ACState.addBorrow] using hy, ?_⟩
    rw [setVar_env_ne s x e y hyx]; exact henv

/-! ## `arrPush`（转移拥有型元素进数组） -/

theorem isElem_push_iff {c : ACState} {s : AState} {arr e : Nat} {o : ArrObj} {e0 : Nat}
    (hw : ArrWF c s) (harr : arr ∈ c.arrays) (heo : e ∈ c.owned)
    (harro : s.heap.arrs (s.env arr) = some o) :
    isElem ((c.transfer e).pushLen arr)
        (s.setArrObj (s.env arr) { o with elems := o.elems ++ [s.env e] }) e0
      ↔ isElem c s e0 ∨ e0 = s.env e := by
  have hself : ∀ oNew : ArrObj,
      arrElemsAt (s.setArrObj (s.env arr) oNew) (s.env arr) = oNew.elems := by
    intro oNew
    rw [arrElemsAt_setArrObj]
    exact if_pos rfl
  constructor
  · rintro ⟨y, hy, hmem⟩
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer, ACState.pushLen] using hy
    by_cases hyA : y = arr
    · subst y
      have hmem' : e0 ∈ o.elems ++ [s.env e] := by
        rw [setArrObj_env, arrElemsAt_setArrObj] at hmem
        simpa using hmem
      rcases List.mem_append.mp hmem' with hin | hin
      · left; refine ⟨arr, harr, ?_⟩
        rwa [arrElemsAt_some harro]
      · right; simpa using hin
    · have hne : s.env y ≠ s.env arr :=
        fun h => hyA (hw.root_inj y arr (Or.inr hy') (Or.inr harr) h)
      left; refine ⟨y, hy', ?_⟩
      rw [setArrObj_env, arrElemsAt_setArrObj] at hmem
      simp only [if_neg hne] at hmem
      exact hmem
  · rintro (h | h)
    · rcases h with ⟨y, hy, hmem⟩
      refine ⟨y, by simpa [ACState.transfer, ACState.pushLen] using hy, ?_⟩
      by_cases hyA : y = arr
      · subst y
        have hmem' : e0 ∈ o.elems := by rwa [arrElemsAt_some harro] at hmem
        rw [setArrObj_env, hself, List.mem_append]
        exact Or.inl hmem'
      · have hne : s.env y ≠ s.env arr :=
          fun hh => hyA (hw.root_inj y arr (Or.inr hy) (Or.inr harr) hh)
        rw [setArrObj_env, arrElemsAt_setArrObj]
        simp only [if_neg hne]
        exact hmem
    · refine ⟨arr, by simpa [ACState.transfer, ACState.pushLen] using harr, ?_⟩
      rw [setArrObj_env, hself, List.mem_append]
      exact Or.inr (by simp [h])

theorem step_arrPush {c : ACState} {s : AState} {arr e : Nat} {o : ArrObj}
    (hw : ArrWF c s) (harr : arr ∈ c.arrays) (heo : e ∈ c.owned)
    (harro : s.heap.arrs (s.env arr) = some o) :
    ArrWF ((c.transfer e).pushLen arr)
      (s.setArrObj (s.env arr) { o with elems := o.elems ++ [s.env e] }) := by
  have hmemarr : arrElemsAt s (s.env arr) = o.elems := arrElemsAt_some harro
  have hpRoot : isRoot c s (s.env e) := Or.inl ⟨e, heo, rfl⟩
  have hpNotElem : ¬ isElem c s (s.env e) := fun h => hw.elems_not_root (s.env e) h hpRoot
  have hpNotMem : s.env e ∉ o.elems := by
    intro hmem
    have : isElem c s (s.env e) := ⟨arr, harr, by rw [hmemarr]; exact hmem⟩
    exact hpNotElem this
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa [ACState.transfer, ACState.pushLen] using nodup_eraseVar hw.owned_nodup
  · simpa [ACState.transfer, ACState.pushLen] using hw.arrays_nodup
  · simpa [ACState.transfer, ACState.pushLen] using hw.borrowV_nodup
  · intro y hy hya
    have hyo : y ∈ c.owned := (mem_eraseVar.mp (by simpa [ACState.transfer, ACState.pushLen] using hy)).1
    exact hw.owned_not_arrays y hyo (by simpa [ACState.transfer, ACState.pushLen] using hya)
  · intro y hy hbv
    have hyo : y ∈ c.owned := (mem_eraseVar.mp (by simpa [ACState.transfer, ACState.pushLen] using hy)).1
    exact hw.owned_not_borrowV y hyo (by simpa [ACState.transfer, ACState.pushLen] using hbv)
  · intro y hy hbv
    exact hw.arrays_not_borrowV y (by simpa [ACState.transfer, ACState.pushLen] using hy)
      (by simpa [ACState.transfer, ACState.pushLen] using hbv)
  · intro y hy
    have hyo : y ∈ c.owned := (mem_eraseVar.mp (by simpa [ACState.transfer, ACState.pushLen] using hy)).1
    obtain ⟨w, hwv⟩ := hw.owned_live y hyo
    exact ⟨w, by simpa using hwv⟩
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer, ACState.pushLen] using hy
    by_cases hyA : y = arr
    · subst y
      refine ⟨{ o with elems := o.elems ++ [s.env e] }, ?_⟩
      rw [setArrObj_env, setArrObj_arrs]
      simp
    · have hne : s.env y ≠ s.env arr :=
        fun h => hyA (hw.root_inj y arr (Or.inr hy') (Or.inr harr) h)
      obtain ⟨o', ho'⟩ := hw.array_live y hy'
      refine ⟨o', ?_⟩
      rw [setArrObj_env, setArrObj_arrs]
      simp [hne]
      exact ho'
  · intro y a0 hb'
    obtain ⟨harr0, oa, harrs0, helem0⟩ := hw.borrow_elem y a0 hb'
    refine ⟨by simpa [ACState.transfer, ACState.pushLen] using harr0, ?_⟩
    by_cases hA : a0 = arr
    · subst a0
      have hoaeq : oa = o := by
        have h : some o = some oa := by rw [harro] at harrs0; exact harrs0
        exact (Option.some.inj h).symm
      rw [hoaeq] at helem0
      refine ⟨{ o with elems := o.elems ++ [s.env e] }, ?_, ?_⟩
      · rw [setArrObj_env, setArrObj_arrs]; simp
      · exact List.mem_append.mpr (Or.inl helem0)
    · have hne : s.env a0 ≠ s.env arr :=
        fun h => hA (hw.root_inj a0 arr (Or.inr harr0) (Or.inr harr) h)
      refine ⟨oa, ?_, helem0⟩
      rw [setArrObj_env, setArrObj_arrs]
      simp [hne]
      exact harrs0
  · intro e0 he
    rcases (isElem_push_iff hw harr heo harro).mp he with hin | hin
    · obtain ⟨w, hwv⟩ := hw.elems_live e0 hin
      exact ⟨w, by simpa using hwv⟩
    · obtain ⟨w, hwv⟩ := hw.owned_live e heo
      refine ⟨w, ?_⟩
      rw [hin]
      simpa using hwv
  · intro a0 ha'
    have ha' : a0 ∈ c.arrays := by simpa [ACState.transfer, ACState.pushLen] using ha'
    by_cases hAa : a0 = arr
    · subst a0
      rw [setArrObj_env]
      have hArrs : arrElemsAt (s.setArrObj (s.env arr) { o with elems := o.elems ++ [s.env e] }) (s.env arr)
          = o.elems ++ [s.env e] := by
        rw [arrElemsAt_setArrObj]; exact if_pos rfl
      rw [hArrs, List.length_append, List.length_singleton, ← hmemarr, hw.len_spec arr harr]
      rw [show ((c.transfer e).pushLen arr).alen = setLen c.alen arr (lenOf c.alen arr + 1) from rfl,
        lenOf_setLen_self]
    · have hne : s.env a0 ≠ s.env arr :=
        fun h => hAa (hw.root_inj a0 arr (Or.inr ha') (Or.inr harr) h)
      rw [setArrObj_env, arrElemsAt_setArrObj, if_neg hne]
      change (arrElemsAt s (s.env a0)).length
        = lenOf (setLen c.alen arr (lenOf c.alen arr + 1)) a0
      rw [lenOf_setLen_ne c.alen arr a0 (lenOf c.alen arr + 1) hAa]
      exact hw.len_spec a0 ha'
  · intro y z hy hz he
    apply hw.root_inj y z
    · rcases hy with hy | hy
      · exact Or.inl (mem_eraseVar.mp (by simpa [ACState.transfer, ACState.pushLen] using hy)).1
      · exact Or.inr (by simpa [ACState.transfer, ACState.pushLen] using hy)
    · rcases hz with hz | hz
      · exact Or.inl (mem_eraseVar.mp (by simpa [ACState.transfer, ACState.pushLen] using hz)).1
      · exact Or.inr (by simpa [ACState.transfer, ACState.pushLen] using hz)
    · simpa using he
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer, ACState.pushLen] using hy
    by_cases hyA : y = arr
    · subst y
      have hnod : o.elems.Nodup := by
        have := hw.elem_list_nodup arr harr
        rwa [hmemarr] at this
      rw [setArrObj_env, arrElemsAt_setArrObj]
      simp only [if_pos rfl]
      exact nodup_append_singleton hnod hpNotMem
    · have hne : s.env y ≠ s.env arr :=
        fun h => hyA (hw.root_inj y arr (Or.inr hy') (Or.inr harr) h)
      rw [setArrObj_env, arrElemsAt_setArrObj]
      simp only [if_neg hne]
      exact hw.elem_list_nodup y hy'
  · intro y z e0 hy hz hm1 hm2
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer, ACState.pushLen] using hy
    have hz' : z ∈ c.arrays := by simpa [ACState.transfer, ACState.pushLen] using hz
    have old_of_ne : ∀ w, w ∈ c.arrays → w ≠ arr → e0 ∈ arrElemsAt
        (s.setArrObj (s.env arr) { o with elems := o.elems ++ [s.env e] }) ((s.setArrObj (s.env arr) { o with elems := o.elems ++ [s.env e] }).env w) →
        e0 ∈ arrElemsAt s (s.env w) := by
      intro w hw' hwA hmem
      have hne : s.env w ≠ s.env arr :=
        fun h => hwA (hw.root_inj w arr (Or.inr hw') (Or.inr harr) h)
      rw [setArrObj_env, arrElemsAt_setArrObj] at hmem
      simp only [if_neg hne] at hmem
      exact hmem
    have newArr : e0 ∈ arrElemsAt
        (s.setArrObj (s.env arr) { o with elems := o.elems ++ [s.env e] })
        ((s.setArrObj (s.env arr) { o with elems := o.elems ++ [s.env e] }).env arr) →
        e0 ∈ o.elems ∨ e0 = s.env e := by
      intro hmem
      rw [setArrObj_env, arrElemsAt_setArrObj] at hmem
      simpa using hmem
    by_cases hyA : y = arr
    · subst y
      by_cases hzA : z = arr
      · subst z; rfl
      · exfalso
        have hZ : e0 ∈ arrElemsAt s (s.env z) := old_of_ne z hz' hzA hm2
        rcases newArr hm1 with hin | hin
        · have hinA : e0 ∈ arrElemsAt s (s.env arr) := by rw [hmemarr]; exact hin
          have heq := hw.elem_owner arr z e0 harr hz' hinA hZ
          exact hzA heq.symm
        · have hZroot : isRoot c s e0 := by rw [hin]; exact Or.inl ⟨e, heo, rfl⟩
          exact hw.elems_not_root e0 ⟨z, hz', hZ⟩ hZroot
    · by_cases hzA : z = arr
      · subst z
        exfalso
        have hY : e0 ∈ arrElemsAt s (s.env y) := old_of_ne y hy' hyA hm1
        rcases newArr hm2 with hin | hin
        · have hinA : e0 ∈ arrElemsAt s (s.env arr) := by rw [hmemarr]; exact hin
          have heq := hw.elem_owner y arr e0 hy' harr hY hinA
          exact hyA heq
        · have hYroot : isRoot c s e0 := by rw [hin]; exact Or.inl ⟨e, heo, rfl⟩
          exact hw.elems_not_root e0 ⟨y, hy', hY⟩ hYroot
      · exact hw.elem_owner y z e0 hy' hz' (old_of_ne y hy' hyA hm1) (old_of_ne z hz' hzA hm2)
  · intro e0 he hr
    rcases (isElem_push_iff hw harr heo harro).mp he with hin | hin
    · have hrC : isRoot c s e0 := by
        rcases hr with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
        · refine Or.inl ⟨y, (mem_eraseVar.mp (by simpa [ACState.transfer, ACState.pushLen] using hy)).1, ?_⟩
          simpa using hya
        · refine Or.inr ⟨y, by simpa [ACState.transfer, ACState.pushLen] using hy, ?_⟩
          simpa using hya
      exact hw.elems_not_root e0 hin hrC
    · rcases hr with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
      · obtain ⟨hyo, hyne⟩ := mem_eraseVar.mp (by simpa [ACState.transfer, ACState.pushLen] using hy)
        have hyenv : s.env y = e0 := by simpa using hya
        exact hyne (hw.root_inj y e (Or.inl hyo) (Or.inl heo) (by rw [hyenv, hin]))
      · have hyo : y ∈ c.arrays := by simpa [ACState.transfer, ACState.pushLen] using hy
        have hyenv : s.env y = e0 := by simpa using hya
        have hE := hw.root_inj y e (Or.inr hyo) (Or.inl heo) (by rw [hyenv, hin])
        exact hw.owned_not_arrays e heo (hE ▸ hyo)
  · intro a0 v hv
    simpa using hw.obj_lt_next a0 v hv
  · intro a0 o0 ho'
    rw [setArrObj_arrs] at ho'
    by_cases h : a0 = s.env arr
    · rw [h]
      have hlt := hw.arr_lt_next (s.env arr) o harro
      simpa using hlt
    · simp [h] at ho'
      exact hw.arr_lt_next a0 o0 ho'
  · intro a0 v o0 hv ho'
    by_cases h : a0 = s.env arr
    · subst a0
      rw [setArrObj_objs] at hv
      exact hw.obj_not_arr (s.env arr) v o hv harro
    · rw [setArrObj_arrs] at ho'
      simp [h] at ho'
      exact hw.obj_not_arr a0 v o0 hv ho'
  · intro a0 v hv
    rcases hw.obj_cover a0 v hv with h | h
    · rcases h with ⟨x, hx, hxa⟩ | ⟨y, hy, hya⟩
      · by_cases hxe : x = e
        · subst x
          right
          refine ⟨arr, by simpa [ACState.transfer, ACState.pushLen] using harr, ?_⟩
          rw [setArrObj_env, arrElemsAt_setArrObj]
          simp only [if_pos rfl]
          exact List.mem_append.mpr (Or.inr (by rw [← hxa]; exact List.mem_singleton_self _))
        · left
          refine Or.inl ⟨x, ?_, ?_⟩
          · exact mem_eraseVar.mpr ⟨hx, hxe⟩
          · simpa using hxa
      · left
        refine Or.inr ⟨y, by simpa [ACState.transfer, ACState.pushLen] using hy, ?_⟩
        simpa using hya
    · right
      exact (isElem_push_iff hw harr heo harro).mpr (Or.inl h)
  · intro a0 o0 ho'
    rw [setArrObj_arrs] at ho'
    by_cases h : a0 = s.env arr
    · refine ⟨arr, by simpa [ACState.transfer, ACState.pushLen] using harr, ?_⟩
      rw [setArrObj_env]; exact h.symm
    · simp [h] at ho'
      obtain ⟨y, hy, henv⟩ := hw.arr_cover a0 o0 ho'
      exact ⟨y, by simpa [ACState.transfer, ACState.pushLen] using hy, by simpa using henv⟩

/-! ## 被覆盖元素在下标写入后消失 -/

theorem not_mem_set_of_get {l : List Nat} {i old p : Nat}
    (hnd : l.Nodup) (hget : l[i]? = some old) (hpo : old ≠ p) :
    old ∉ l.set i p := by
  induction l generalizing i with
  | nil => simp at hget
  | cons a as ih =>
      cases i with
      | zero =>
          simp only [List.getElem?_cons_zero, Option.some.injEq] at hget
          subst hget
          rw [List.nodup_cons] at hnd
          simp only [List.set_cons_zero, List.mem_cons]
          rintro (h | h)
          · exact hpo h
          · exact hnd.1 h
      | succ k =>
          simp only [List.getElem?_cons_succ] at hget
          rw [List.nodup_cons] at hnd
          simp only [List.set_cons_succ, List.mem_cons]
          rintro (h | h)
          · have hold : old ∈ as := by
              rw [List.mem_iff_getElem?]; exact ⟨k, hget⟩
            exact hnd.1 (h ▸ hold)
          · exact ih hnd.2 hget h

/-! ## `arrSet`（覆盖并转移拥有型元素） -/

theorem step_arrSet {c : ACState} {s : AState} {arr i e old : Nat} {o : ArrObj}
    (hw : ArrWF c s) (harr : arr ∈ c.arrays) (heo : e ∈ c.owned)
    (hi : i < lenOf c.alen arr) (hbs : has (borrowSrcs c.borrow) arr = false)
    (harro : s.heap.arrs (s.env arr) = some o) (hel : o.elems[i]? = some old) :
    ArrWF (c.transfer e)
      (s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) }) := by
  have hmemarr : arrElemsAt s (s.env arr) = o.elems := arrElemsAt_some harro
  have hndO : o.elems.Nodup := by
    have := hw.elem_list_nodup arr harr
    rwa [hmemarr] at this
  have oldmem : old ∈ o.elems := by
    rw [List.mem_iff_getElem?]; exact ⟨i, hel⟩
  have holdElem : isElem c s old := ⟨arr, harr, by rw [hmemarr]; exact oldmem⟩
  have holdNotRoot : ¬ isRoot c s old := hw.elems_not_root old holdElem
  have hpRoot : isRoot c s (s.env e) := Or.inl ⟨e, heo, rfl⟩
  have hpNotElem : ¬ isElem c s (s.env e) := fun h => hw.elems_not_root (s.env e) h hpRoot
  have hpNotMem : s.env e ∉ o.elems := by
    intro hmem
    exact hpNotElem ⟨arr, harr, by rw [hmemarr]; exact hmem⟩
  have hpo : old ≠ s.env e := by
    intro h
    exact holdNotRoot (h ▸ hpRoot)
  have hpo' : s.env e ≠ old := fun h => hpo h.symm
  have holdNotMemSet : old ∉ o.elems.set i (s.env e) := not_mem_set_of_get hndO hel hpo
  have hnewSelf : arrElemsAt
      (s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) })
      (s.env arr) = o.elems.set i (s.env e) := by
    rw [arrElemsAt_setArrFreeObj]; exact if_pos rfl
  have set_split : ∀ e0, e0 ∈ o.elems.set i (s.env e) →
      e0 = s.env e ∨ (e0 ∈ o.elems ∧ e0 ≠ old) := by
    intro e0 hmem
    rcases mem_set_or hmem with h | h
    · exact Or.inl h
    · refine Or.inr ⟨h, ?_⟩
      intro hEq
      exact holdNotMemSet (hEq ▸ hmem)
  have old_not_in_other : ∀ y, y ∈ c.arrays → y ≠ arr → old ∉ arrElemsAt s (s.env y) := by
    intro y hy hyA hmem
    have := hw.elem_owner arr y old harr hy (by rw [hmemarr]; exact oldmem) hmem
    exact hyA this.symm
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa [ACState.transfer] using nodup_eraseVar hw.owned_nodup
  · simpa [ACState.transfer] using hw.arrays_nodup
  · simpa [ACState.transfer] using hw.borrowV_nodup
  · intro y hy hya
    have hyo : y ∈ c.owned := (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1
    exact hw.owned_not_arrays y hyo (by simpa [ACState.transfer] using hya)
  · intro y hy hbv
    have hyo : y ∈ c.owned := (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1
    exact hw.owned_not_borrowV y hyo (by simpa [ACState.transfer] using hbv)
  · intro y hy hbv
    exact hw.arrays_not_borrowV y (by simpa [ACState.transfer] using hy)
      (by simpa [ACState.transfer] using hbv)
  · intro y hy
    obtain ⟨hyo, hyne⟩ := mem_eraseVar.mp (by simpa [ACState.transfer] using hy)
    obtain ⟨w, hwv⟩ := hw.owned_live y hyo
    have hne : s.env y ≠ old := fun h => holdNotRoot (Or.inl ⟨y, hyo, h⟩)
    refine ⟨w, ?_⟩
    rw [setArrFreeObj_objs]
    simp [hne, hwv]
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer] using hy
    by_cases hyA : y = arr
    · subst y
      refine ⟨{ o with elems := o.elems.set i (s.env e) }, ?_⟩
      rw [setArrFreeObj_arrs]; simp
    · have hne : s.env y ≠ s.env arr :=
        fun h => hyA (hw.root_inj y arr (Or.inr hy') (Or.inr harr) h)
      obtain ⟨o', ho'⟩ := hw.array_live y hy'
      refine ⟨o', ?_⟩
      rw [setArrFreeObj_arrs]; simp [hne]; exact ho'
  · intro y a0 hb'
    obtain ⟨harr0, oa, harrs0, helem0⟩ := hw.borrow_elem y a0 hb'
    have ha0arr : a0 ≠ arr := fun h => not_borrow_of_not_srcs hbs (h ▸ hb')
    have hne : s.env a0 ≠ s.env arr :=
      fun h => ha0arr (hw.root_inj a0 arr (Or.inr harr0) (Or.inr harr) h)
    refine ⟨by simpa [ACState.transfer] using harr0, oa, ?_, ?_⟩
    · rw [setArrFreeObj_arrs]; simp [hne]; exact harrs0
    · simpa using helem0
  · intro e0 he
    obtain ⟨y, hy, hmem⟩ := he
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer] using hy
    by_cases hyA : y = arr
    · subst y
      have hm' : e0 ∈ o.elems.set i (s.env e) := by
        rw [setArrFreeObj_env, hnewSelf] at hmem; exact hmem
      rcases set_split e0 hm' with hEq | ⟨hin, hne⟩
      · obtain ⟨w, hwv⟩ := hw.owned_live e heo
        refine ⟨w, ?_⟩
        rw [setArrFreeObj_objs]
        simp [hEq, hpo', hwv]
      · obtain ⟨w, hwv⟩ := hw.elems_live e0 ⟨arr, harr, by rw [hmemarr]; exact hin⟩
        refine ⟨w, ?_⟩
        rw [setArrFreeObj_objs]
        simp [hne, hwv]
    · have hneAddr : s.env y ≠ s.env arr :=
        fun h => hyA (hw.root_inj y arr (Or.inr hy') (Or.inr harr) h)
      have hmem' : e0 ∈ arrElemsAt s (s.env y) := by
        rw [setArrFreeObj_env, arrElemsAt_setArrFreeObj] at hmem
        simp only [if_neg hneAddr] at hmem
        exact hmem
      have hneOld : e0 ≠ old := fun h => old_not_in_other y hy' hyA (h ▸ hmem')
      obtain ⟨w, hwv⟩ := hw.elems_live e0 ⟨y, hy', hmem'⟩
      refine ⟨w, ?_⟩
      rw [setArrFreeObj_objs]
      simp [hneOld, hwv]
  · intro a0 ha'
    have ha' : a0 ∈ c.arrays := by simpa [ACState.transfer] using ha'
    by_cases hAa : a0 = arr
    · subst a0
      rw [setArrFreeObj_env, hnewSelf, List.length_set, ← hmemarr, hw.len_spec arr harr]
      rfl
    · have hne : s.env a0 ≠ s.env arr :=
        fun h => hAa (hw.root_inj a0 arr (Or.inr ha') (Or.inr harr) h)
      rw [setArrFreeObj_env, arrElemsAt_setArrFreeObj, if_neg hne]
      exact hw.len_spec a0 ha'
  · intro y z hy hz he
    apply hw.root_inj y z
    · rcases hy with hy | hy
      · exact Or.inl (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1
      · exact Or.inr (by simpa [ACState.transfer] using hy)
    · rcases hz with hz | hz
      · exact Or.inl (mem_eraseVar.mp (by simpa [ACState.transfer] using hz)).1
      · exact Or.inr (by simpa [ACState.transfer] using hz)
    · simpa using he
  · intro y hy
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer] using hy
    by_cases hyA : y = arr
    · subst y
      rw [setArrFreeObj_env, hnewSelf]
      exact nodup_set hndO hpNotMem
    · have hne : s.env y ≠ s.env arr :=
        fun h => hyA (hw.root_inj y arr (Or.inr hy') (Or.inr harr) h)
      rw [setArrFreeObj_env, arrElemsAt_setArrFreeObj]
      simp only [if_neg hne]
      exact hw.elem_list_nodup y hy'
  · intro y z e0 hy hz hm1 hm2
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer] using hy
    have hz' : z ∈ c.arrays := by simpa [ACState.transfer] using hz
    have old_of_ne : ∀ w, w ∈ c.arrays → w ≠ arr →
        e0 ∈ arrElemsAt (s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) })
          ((s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) }).env w) →
        e0 ∈ arrElemsAt s (s.env w) := by
      intro w hw' hwA hmem
      have hne : s.env w ≠ s.env arr :=
        fun h => hwA (hw.root_inj w arr (Or.inr hw') (Or.inr harr) h)
      rw [setArrFreeObj_env, arrElemsAt_setArrFreeObj] at hmem
      simp only [if_neg hne] at hmem
      exact hmem
    have newOfArr : e0 ∈ arrElemsAt
        (s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) })
        ((s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) }).env arr) →
        e0 ∈ o.elems.set i (s.env e) := by
      intro hmem
      rw [setArrFreeObj_env, hnewSelf] at hmem
      exact hmem
    by_cases hyA : y = arr
    · subst y
      by_cases hzA : z = arr
      · subst z; rfl
      · exfalso
        have hZ : e0 ∈ arrElemsAt s (s.env z) := old_of_ne z hz' hzA hm2
        rcases set_split e0 (newOfArr hm1) with hEq | ⟨hin, hne⟩
        · exact hpNotElem (hEq ▸ ⟨z, hz', hZ⟩)
        · have hArrE : e0 ∈ arrElemsAt s (s.env arr) := by rw [hmemarr]; exact hin
          have heq := hw.elem_owner arr z e0 harr hz' hArrE hZ
          exact hzA heq.symm
    · by_cases hzA : z = arr
      · subst z
        exfalso
        have hY : e0 ∈ arrElemsAt s (s.env y) := old_of_ne y hy' hyA hm1
        rcases set_split e0 (newOfArr hm2) with hEq | ⟨hin, hne⟩
        · exact hpNotElem (hEq ▸ ⟨y, hy', hY⟩)
        · have hArrE : e0 ∈ arrElemsAt s (s.env arr) := by rw [hmemarr]; exact hin
          have heq := hw.elem_owner y arr e0 hy' harr hY hArrE
          exact hyA heq
      · exact hw.elem_owner y z e0 hy' hz' (old_of_ne y hy' hyA hm1) (old_of_ne z hz' hzA hm2)
  · intro e0 he hr
    have rootToC : isRoot c s e0 := by
      rcases hr with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
      · refine Or.inl ⟨y, (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1, ?_⟩
        simpa using hya
      · refine Or.inr ⟨y, by simpa [ACState.transfer] using hy, ?_⟩
        simpa using hya
    obtain ⟨y, hy, hmem⟩ := he
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer] using hy
    by_cases hyA : y = arr
    · subst y
      have hm' : e0 ∈ o.elems.set i (s.env e) := by
        rw [setArrFreeObj_env, hnewSelf] at hmem; exact hmem
      rcases set_split e0 hm' with hEq | ⟨hin, hne⟩
      · rcases hr with ⟨x, hx, hxa⟩ | ⟨x, hx, hxa⟩
        · obtain ⟨hxo, hxne⟩ := mem_eraseVar.mp (by simpa [ACState.transfer] using hx)
          have hxenv : s.env x = e0 := by simpa using hxa
          have heq : s.env x = s.env e := by rw [hxenv, hEq]
          exact hxne (hw.root_inj x e (Or.inl hxo) (Or.inl heo) heq)
        · have hxo : x ∈ c.arrays := by simpa [ACState.transfer] using hx
          have hxenv : s.env x = e0 := by simpa using hxa
          have heq : s.env x = s.env e := by rw [hxenv, hEq]
          have hxe := hw.root_inj x e (Or.inr hxo) (Or.inl heo) heq
          exact hw.owned_not_arrays e heo (hxe ▸ hxo)
      · have hElemC : isElem c s e0 := ⟨arr, harr, by rw [hmemarr]; exact hin⟩
        exact hw.elems_not_root e0 hElemC rootToC
    · have hneAddr : s.env y ≠ s.env arr :=
        fun h => hyA (hw.root_inj y arr (Or.inr hy') (Or.inr harr) h)
      have hmem' : e0 ∈ arrElemsAt s (s.env y) := by
        rw [setArrFreeObj_env, arrElemsAt_setArrFreeObj] at hmem
        simp only [if_neg hneAddr] at hmem
        exact hmem
      have hneOld : e0 ≠ old := fun h => old_not_in_other y hy' hyA (h ▸ hmem')
      exact hw.elems_not_root e0 ⟨y, hy', hmem'⟩ rootToC
  · intro a0 v hv
    rw [setArrFreeObj_objs] at hv
    by_cases h : a0 = old
    · rw [if_pos h] at hv; simp at hv
    · rw [if_neg h] at hv
      have hlt := hw.obj_lt_next a0 v hv
      simpa using hlt
  · intro a0 o0 ho'
    rw [setArrFreeObj_arrs] at ho'
    by_cases h : a0 = s.env arr
    · rw [h]
      exact hw.arr_lt_next (s.env arr) o harro
    · rw [if_neg h] at ho'
      exact hw.arr_lt_next a0 o0 ho'
  · intro a0 v o0 hv ho'
    rw [setArrFreeObj_objs] at hv
    rw [setArrFreeObj_arrs] at ho'
    by_cases h : a0 = s.env arr
    · rw [h] at ho'
      simp at ho'
      have hne : s.env arr ≠ old := fun hh => holdNotRoot (hh ▸ Or.inr ⟨arr, harr, rfl⟩)
      rw [h] at hv
      rw [if_neg hne] at hv
      exact hw.obj_not_arr (s.env arr) v o hv harro
    · rw [if_neg h] at ho'
      by_cases h2 : a0 = old
      · rw [if_pos h2] at hv; simp at hv
      · rw [if_neg h2] at hv
        exact hw.obj_not_arr a0 v o0 hv ho'
  · intro a0 v hv
    rw [setArrFreeObj_objs] at hv
    have hneOld : a0 ≠ old := by
      intro h; rw [if_pos h] at hv; simp at hv
    rw [if_neg hneOld] at hv
    have hnewArr : ∀ e0, e0 ∈ arrElemsAt
        (s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) })
        ((s.setArrFreeObj old (s.env arr) { o with elems := o.elems.set i (s.env e) }).env arr) →
        e0 = s.env e ∨ (e0 ∈ o.elems ∧ e0 ≠ old) := by
      intro e0 hmem
      rw [setArrFreeObj_env, hnewSelf] at hmem
      exact set_split e0 hmem
    rcases hw.obj_cover a0 v hv with h | h
    · rcases h with ⟨x, hx, hxa⟩ | ⟨y, hy, hya⟩
      · by_cases hxe : x = e
        · subst x
          right
          refine ⟨arr, by simpa [ACState.transfer] using harr, ?_⟩
          rw [setArrFreeObj_env, hnewSelf]
          rw [List.mem_iff_getElem?]
          exact ⟨i, by
            rw [← hxa]
            exact List.getElem?_set_self (by rw [← hmemarr, hw.len_spec arr harr]; exact hi)⟩
        · left
          refine Or.inl ⟨x, ?_, ?_⟩
          · exact mem_eraseVar.mpr ⟨hx, hxe⟩
          · simpa using hxa
      · left
        refine Or.inr ⟨y, by simpa [ACState.transfer] using hy, ?_⟩
        simpa using hya
    · right
      obtain ⟨y, hy, hmem⟩ := h
      have hy' : y ∈ c.arrays := hy
      by_cases hyA : y = arr
      · subst y
        have hin : a0 ∈ o.elems := by rw [hmemarr] at hmem; exact hmem
        refine ⟨arr, by simpa [ACState.transfer] using harr, ?_⟩
        rw [setArrFreeObj_env, hnewSelf]
        exact mem_set_of_mem_ne hel hin hneOld
      · have hneAddr : s.env y ≠ s.env arr :=
          fun hh => hyA (hw.root_inj y arr (Or.inr hy) (Or.inr harr) hh)
        refine ⟨y, by simpa [ACState.transfer] using hy', ?_⟩
        rw [setArrFreeObj_env, arrElemsAt_setArrFreeObj]
        simp only [if_neg hneAddr]
        exact hmem
  · intro a0 o0 ho'
    rw [setArrFreeObj_arrs] at ho'
    by_cases h : a0 = s.env arr
    · refine ⟨arr, by simpa [ACState.transfer] using harr, ?_⟩
      rw [setArrFreeObj_env]; exact h.symm
    · rw [if_neg h] at ho'
      obtain ⟨y, hy, henv⟩ := hw.arr_cover a0 o0 ho'
      exact ⟨y, by simpa [ACState.transfer] using hy, by simpa using henv⟩

/-! ## `freeObj`（释放单个拥有型对象） -/

theorem step_freeObj {c : ACState} {s : AState} {e v : Nat}
    (hw : ArrWF c s) (heo : e ∈ c.owned) (hvo : s.heap.objs (s.env e) = some v) :
    ArrWF (c.transfer e) (s.freeObjAt (s.env e)) := by
  have hroot : isRoot c s (s.env e) := Or.inl ⟨e, heo, rfl⟩
  have hnotElemAny : ∀ y, y ∈ c.arrays → s.env e ∉ arrElemsAt s (s.env y) := by
    intro y hy hmem
    exact hw.elems_not_root (s.env e) ⟨y, hy, hmem⟩ hroot
  have hobj : ∀ b, b ≠ s.env e →
      (s.freeObjAt (s.env e)).heap.objs b = s.heap.objs b := by
    intro b hb
    rw [freeObjAt_objs]
    simp [hb]
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa [ACState.transfer] using nodup_eraseVar hw.owned_nodup
  · simpa [ACState.transfer] using hw.arrays_nodup
  · simpa [ACState.transfer] using hw.borrowV_nodup
  · intro y hy hya
    have hyo : y ∈ c.owned := (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1
    exact hw.owned_not_arrays y hyo (by simpa [ACState.transfer] using hya)
  · intro y hy hbv
    have hyo : y ∈ c.owned := (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1
    exact hw.owned_not_borrowV y hyo (by simpa [ACState.transfer] using hbv)
  · intro y hy hbv
    exact hw.arrays_not_borrowV y (by simpa [ACState.transfer] using hy)
      (by simpa [ACState.transfer] using hbv)
  · intro y hy
    obtain ⟨hyo, hyne⟩ := mem_eraseVar.mp (by simpa [ACState.transfer] using hy)
    obtain ⟨w, hwv⟩ := hw.owned_live y hyo
    have hne : s.env y ≠ s.env e :=
      fun h => hyne (hw.root_inj y e (Or.inl hyo) (Or.inl heo) h)
    refine ⟨w, ?_⟩
    rw [freeObjAt_env, hobj (s.env y) hne]
    exact hwv
  · intro y hy
    obtain ⟨o', ho'⟩ := hw.array_live y (by simpa [ACState.transfer] using hy)
    exact ⟨o', by simpa [freeObjAt_arrs] using ho'⟩
  · intro y a0 hb
    obtain ⟨harr0, o', harrs0, helem0⟩ := hw.borrow_elem y a0 (by simpa [ACState.transfer] using hb)
    exact ⟨by simpa [ACState.transfer] using harr0, o', by simpa [freeObjAt_arrs] using harrs0,
      by simpa using helem0⟩
  · intro e0 he
    obtain ⟨y, hy, hmem⟩ := he
    have hy' : y ∈ c.arrays := by simpa [ACState.transfer] using hy
    have hmem' : e0 ∈ arrElemsAt s (s.env y) := by simpa [freeObjAt_arrs] using hmem
    obtain ⟨w, hwv⟩ := hw.elems_live e0 ⟨y, hy', hmem'⟩
    have hne : e0 ≠ s.env e := by
      intro h
      exact hw.elems_not_root (s.env e) ⟨y, hy', by rw [h] at hmem'; exact hmem'⟩ hroot
    exact ⟨w, by rw [hobj e0 hne]; exact hwv⟩
  · intro a0 ha'
    exact hw.len_spec a0 (by simpa [ACState.transfer] using ha')
  · intro y z hy hz he
    apply hw.root_inj y z
    · rcases hy with hy | hy
      · exact Or.inl (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1
      · exact Or.inr (by simpa [ACState.transfer] using hy)
    · rcases hz with hz | hz
      · exact Or.inl (mem_eraseVar.mp (by simpa [ACState.transfer] using hz)).1
      · exact Or.inr (by simpa [ACState.transfer] using hz)
    · simpa using he
  · intro y hy
    exact hw.elem_list_nodup y (by simpa [ACState.transfer] using hy)
  · intro y z e0 hy hz hm1 hm2
    exact hw.elem_owner y z e0 (by simpa [ACState.transfer] using hy)
      (by simpa [ACState.transfer] using hz) (by simpa using hm1) (by simpa using hm2)
  · intro e0 he hr
    apply hw.elems_not_root e0 (by simpa using he)
    rcases hr with ⟨y, hy, hya⟩ | ⟨y, hy, hya⟩
    · exact Or.inl ⟨y, (mem_eraseVar.mp (by simpa [ACState.transfer] using hy)).1, by simpa using hya⟩
    · exact Or.inr ⟨y, by simpa [ACState.transfer] using hy, by simpa using hya⟩
  · intro a0 v0 hv
    rw [freeObjAt_objs] at hv
    by_cases h : a0 = s.env e
    · rw [if_pos h] at hv; simp at hv
    · rw [if_neg h] at hv
      have := hw.obj_lt_next a0 v0 hv
      simpa [freeObjAt_next] using this
  · intro a0 o0 ho'
    have := hw.arr_lt_next a0 o0 (by simpa [freeObjAt_arrs] using ho')
    simpa [freeObjAt_next] using this
  · intro a0 v0 o0 hv ho'
    rw [freeObjAt_objs] at hv
    by_cases h : a0 = s.env e
    · rw [if_pos h] at hv; simp at hv
    · rw [if_neg h] at hv
      exact hw.obj_not_arr a0 v0 o0 hv (by simpa [freeObjAt_arrs] using ho')
  · intro a0 v0 hv
    rw [freeObjAt_objs] at hv
    by_cases h : a0 = s.env e
    · rw [if_pos h] at hv; simp at hv
    · rw [if_neg h] at hv
      rcases hw.obj_cover a0 v0 hv with hc | hc
      · rcases hc with ⟨x, hx, hxa⟩ | ⟨y, hy, hya⟩
        · by_cases hxe : x = e
          · subst x
            exact absurd hxa.symm h
          · left
            exact Or.inl ⟨x, mem_eraseVar.mpr ⟨hx, hxe⟩, hxa⟩
        · exact Or.inl (Or.inr ⟨y, by simpa [ACState.transfer] using hy, hya⟩)
      · right
        rcases hc with ⟨y, hy, hmem⟩
        exact ⟨y, by simpa [ACState.transfer] using hy,
          by simpa [freeObjAt_arrs] using hmem⟩
  · intro a0 o0 ho'
    obtain ⟨y, hy, henv⟩ := hw.arr_cover a0 o0 (by simpa [freeObjAt_arrs] using ho')
    exact ⟨y, by simpa [ACState.transfer] using hy, henv⟩

/-! ## `arrFree`（释放数组及其全部元素） -/

theorem step_arrFree {c : ACState} {s : AState} {a : Nat} {o : ArrObj}
    (hw : ArrWF c s) (ha : a ∈ c.arrays) (hbs : has (borrowSrcs c.borrow) a = false)
    (harro : s.heap.arrs (s.env a) = some o) :
    ArrWF { c with arrays := eraseVar c.arrays a } (s.freeArrObj (s.env a) o) := by
  have hmemarr : arrElemsAt s (s.env a) = o.elems := arrElemsAt_some harro
  have hbsrc : a ∉ borrowSrcs c.borrow := (has_eq_false).mp hbs
  have hnoBorrow : ∀ x, (x, a) ∈ c.borrow → False := by
    intro x hx
    exact hbsrc ((mem_borrowSrcs).mpr ⟨x, hx⟩)
  have hNotElemRoot : ∀ e, e ∈ o.elems → ¬ isRoot c s e := by
    intro e he hr
    exact hw.elems_not_root e ⟨a, ha, by rw [hmemarr]; exact he⟩ hr
  have hownNotElems : ∀ y, y ∈ c.owned → s.env y ∉ o.elems := by
    intro y hy hmem
    exact hNotElemRoot (s.env y) hmem (Or.inl ⟨y, hy, rfl⟩)
  have hpres : ∀ b v, b ∉ o.elems → s.heap.objs b = some v →
      (s.freeArrObj (s.env a) o).heap.objs b = some v := by
    intro b v hb hv
    rw [freeArrObj_objs]
    exact freeElems_objs_of s.heap o.elems b v hv hb
  have harrs_of : ∀ b, b ≠ s.env a →
      (s.freeArrObj (s.env a) o).heap.arrs b = s.heap.arrs b := by
    intro b hb
    rw [freeArrObj_arrs]
    simp [hb]
  have hElemsAt_of : ∀ b, b ≠ s.env a →
      arrElemsAt (s.freeArrObj (s.env a) o) b = arrElemsAt s b := by
    intro b hb
    unfold arrElemsAt
    rw [harrs_of b hb]
  refine ⟨?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_, ?_⟩
  · simpa using hw.owned_nodup
  · simpa using nodup_eraseVar hw.arrays_nodup
  · simpa using hw.borrowV_nodup
  · intro x hx hxa
    exact hw.owned_not_arrays x hx (mem_eraseVar.mp hxa).1
  · intro x hx hbv
    exact hw.owned_not_borrowV x hx hbv
  · intro x hx hbv
    exact hw.arrays_not_borrowV x (mem_eraseVar.mp hx).1 hbv
  · intro y hy
    obtain ⟨w, hwv⟩ := hw.owned_live y hy
    exact ⟨w, hpres (s.env y) w (hownNotElems y hy) hwv⟩
  · intro y hy
    obtain ⟨hy', hya⟩ := mem_eraseVar.mp hy
    obtain ⟨o', ho'⟩ := hw.array_live y hy'
    have hne : s.env y ≠ s.env a :=
      fun h => hya (hw.root_inj y a (Or.inr hy') (Or.inr ha) h)
    exact ⟨o', by rw [freeArrObj_env, harrs_of (s.env y) hne]; exact ho'⟩
  · intro x a0 hb
    obtain ⟨harr0, o', harrs0, helem0⟩ := hw.borrow_elem x a0 hb
    have ha0 : a0 ≠ a := fun h => hnoBorrow x (h ▸ hb)
    have hne : s.env a0 ≠ s.env a :=
      fun h => ha0 (hw.root_inj a0 a (Or.inr harr0) (Or.inr ha) h)
    exact ⟨mem_eraseVar.mpr ⟨harr0, ha0⟩,
      o', by rw [freeArrObj_env, harrs_of (s.env a0) hne]; exact harrs0,
      by simpa using helem0⟩
  · intro e0 he
    obtain ⟨y, hy, hmem⟩ := he
    obtain ⟨hy', hya⟩ := mem_eraseVar.mp hy
    have hne : s.env y ≠ s.env a :=
      fun h => hya (hw.root_inj y a (Or.inr hy') (Or.inr ha) h)
    have hmem' : e0 ∈ arrElemsAt s (s.env y) := by
      rw [freeArrObj_env, hElemsAt_of (s.env y) hne] at hmem
      exact hmem
    have hnot : e0 ∉ o.elems := by
      intro hmemO
      have hEq := hw.elem_owner a y e0 ha hy' (by rw [hmemarr]; exact hmemO) hmem'
      exact hya hEq.symm
    obtain ⟨w, hwv⟩ := hw.elems_live e0 ⟨y, hy', hmem'⟩
    exact ⟨w, hpres e0 w hnot hwv⟩
  · intro a0 ha'
    obtain ⟨ha0', ha0a⟩ := mem_eraseVar.mp ha'
    have hne : s.env a0 ≠ s.env a :=
      fun h => ha0a (hw.root_inj a0 a (Or.inr ha0') (Or.inr ha) h)
    rw [freeArrObj_env, hElemsAt_of (s.env a0) hne]
    exact hw.len_spec a0 ha0'
  · intro y z hy hz he
    apply hw.root_inj y z
    · rcases hy with hy | hy
      · exact Or.inl hy
      · exact Or.inr (mem_eraseVar.mp hy).1
    · rcases hz with hz | hz
      · exact Or.inl hz
      · exact Or.inr (mem_eraseVar.mp hz).1
    · simpa using he
  · intro y hy
    obtain ⟨hy', hya⟩ := mem_eraseVar.mp hy
    have hne : s.env y ≠ s.env a :=
      fun h => hya (hw.root_inj y a (Or.inr hy') (Or.inr ha) h)
    rw [freeArrObj_env, hElemsAt_of (s.env y) hne]
    exact hw.elem_list_nodup y hy'
  · intro y z e0 hy hz hm1 hm2
    obtain ⟨hy', hya⟩ := mem_eraseVar.mp hy
    obtain ⟨hz', hza⟩ := mem_eraseVar.mp hz
    have hneY : s.env y ≠ s.env a :=
      fun h => hya (hw.root_inj y a (Or.inr hy') (Or.inr ha) h)
    have hneZ : s.env z ≠ s.env a :=
      fun h => hza (hw.root_inj z a (Or.inr hz') (Or.inr ha) h)
    rw [freeArrObj_env] at hm1 hm2
    rw [hElemsAt_of (s.env y) hneY] at hm1
    rw [hElemsAt_of (s.env z) hneZ] at hm2
    exact hw.elem_owner y z e0 hy' hz' hm1 hm2
  · intro e0 he hr
    obtain ⟨y, hy, hmem⟩ := he
    obtain ⟨hy', hya⟩ := mem_eraseVar.mp hy
    have hne : s.env y ≠ s.env a :=
      fun h => hya (hw.root_inj y a (Or.inr hy') (Or.inr ha) h)
    have hmem' : e0 ∈ arrElemsAt s (s.env y) := by
      rw [freeArrObj_env, hElemsAt_of (s.env y) hne] at hmem
      exact hmem
    apply hw.elems_not_root e0 ⟨y, hy', hmem'⟩
    rcases hr with ⟨x, hx, hxa⟩ | ⟨x, hx, hxa⟩
    · exact Or.inl ⟨x, hx, hxa⟩
    · exact Or.inr ⟨x, (mem_eraseVar.mp hx).1, hxa⟩
  · intro a0 v hv
    rw [freeArrObj_objs] at hv
    obtain ⟨hold, _⟩ := freeElems_objs_some s.heap o.elems a0 v hv
    have := hw.obj_lt_next a0 v hold
    simpa [freeArrObj_next] using this
  · intro a0 o0 ho'
    rw [freeArrObj_arrs] at ho'
    by_cases h : a0 = s.env a
    · rw [if_pos h] at ho'; simp at ho'
    · rw [if_neg h] at ho'
      have := hw.arr_lt_next a0 o0 ho'
      simpa [freeArrObj_next] using this
  · intro a0 v o0 hv ho'
    rw [freeArrObj_objs] at hv
    obtain ⟨hold, _⟩ := freeElems_objs_some s.heap o.elems a0 v hv
    rw [freeArrObj_arrs] at ho'
    by_cases h : a0 = s.env a
    · rw [if_pos h] at ho'; simp at ho'
    · rw [if_neg h] at ho'
      exact hw.obj_not_arr a0 v o0 hold ho'
  · intro a0 v hv
    rw [freeArrObj_objs] at hv
    obtain ⟨hold, hnot⟩ := freeElems_objs_some s.heap o.elems a0 v hv
    rcases hw.obj_cover a0 v hold with hc | hc
    · rcases hc with ⟨x, hx, hxa⟩ | ⟨y, hy, hya⟩
      · exact Or.inl (Or.inl ⟨x, hx, hxa⟩)
      · by_cases hya' : y = a
        · subst y
          exfalso
          exact hw.obj_not_arr a0 v o hold (by rw [← hya]; exact harro)
        · exact Or.inl (Or.inr ⟨y, mem_eraseVar.mpr ⟨hy, hya'⟩, hya⟩)
    · right
      obtain ⟨y, hy, hmem⟩ := hc
      have hya : y ≠ a := by
        intro hyA
        subst y
        exact hnot (by rw [hmemarr] at hmem; exact hmem)
      have hne : s.env y ≠ s.env a :=
        fun h => hya (hw.root_inj y a (Or.inr hy) (Or.inr ha) h)
      exact ⟨y, mem_eraseVar.mpr ⟨hy, hya⟩,
        by rw [freeArrObj_env, hElemsAt_of (s.env y) hne]; exact hmem⟩
  · intro a0 o0 ho'
    rw [freeArrObj_arrs] at ho'
    by_cases h : a0 = s.env a
    · rw [if_pos h] at ho'; simp at ho'
    · rw [if_neg h] at ho'
      obtain ⟨y, hy, henv⟩ := hw.arr_cover a0 o0 ho'
      have hya : y ≠ a := by
        intro hyA
        subst y
        exact h (by rw [← henv])
      exact ⟨y, mem_eraseVar.mpr ⟨hy, hya⟩, henv⟩

end NsoarVer.CoreArr
