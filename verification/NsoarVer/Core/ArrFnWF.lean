import NsoarVer.Core.ArrFn

/-!
# B6：数组层的堆引理、静态长度引理与所有权良构关系

`ArrWF c s` 把检查器状态 `c : ACState` 与运行状态 `s : AState` 联系起来：

- `owned`/`arrays` 中的变量各持有一个互异的存活对象/数组；
- 数组中每个元素都是存活对象，且元素地址与所有根地址、其它数组的元素地址互异；
- 静态长度 `alen` 等于数组运行时的元素个数（用于证明无越界）；
- 每个存活对象要么是某个根，要么是某个数组的元素（无泄漏、无游离对象）；
- 每个存活数组对象都恰好由一个数组变量持有。

本文件先给堆与列表引理，再逐指令证明良构保持。
-/

namespace NsoarVer.CoreArr

open NsoarVer.Core

/-! ## 堆操作的计算引理 -/

@[simp] theorem allocObj_fst (h : AHeap) (v : Nat) : (h.allocObj v).1 = h.next := rfl

@[simp] theorem allocObj_snd_objs (h : AHeap) (v a : Nat) :
    (h.allocObj v).2.objs a = if a = h.next then some v else h.objs a := rfl

@[simp] theorem allocObj_snd_arrs (h : AHeap) (v a : Nat) :
    (h.allocObj v).2.arrs a = h.arrs a := rfl

@[simp] theorem allocObj_snd_next (h : AHeap) (v : Nat) :
    (h.allocObj v).2.next = h.next + 1 := rfl

theorem allocObj_objs_self (h : AHeap) (v : Nat) :
    (h.allocObj v).2.objs h.next = some v := by simp

theorem allocObj_objs_ne (h : AHeap) (v a : Nat) (ha : a ≠ h.next) :
    (h.allocObj v).2.objs a = h.objs a := by simp [ha]

theorem allocObj_objs_some (h : AHeap) (v a w : Nat) (ha : a ≠ h.next)
    (hw : (h.allocObj v).2.objs a = some w) : h.objs a = some w := by
  rw [allocObj_objs_ne h v a ha] at hw
  exact hw

@[simp] theorem allocArr_fst (h : AHeap) (cap : Nat) : (h.allocArr cap).1 = h.next := rfl

@[simp] theorem allocArr_snd_objs (h : AHeap) (cap a : Nat) :
    (h.allocArr cap).2.objs a = h.objs a := rfl

@[simp] theorem allocArr_snd_arrs (h : AHeap) (cap a : Nat) :
    (h.allocArr cap).2.arrs a =
      if a = h.next then some { cap := cap, elems := [] } else h.arrs a := rfl

@[simp] theorem allocArr_snd_next (h : AHeap) (cap : Nat) :
    (h.allocArr cap).2.next = h.next + 1 := rfl

theorem allocArr_arrs_self (h : AHeap) (cap : Nat) :
    (h.allocArr cap).2.arrs h.next = some { cap := cap, elems := [] } := by simp

theorem allocArr_arrs_ne (h : AHeap) (cap a : Nat) (ha : a ≠ h.next) :
    (h.allocArr cap).2.arrs a = h.arrs a := by simp [ha]

theorem allocArr_arrs_some (h : AHeap) (cap a : Nat) (o : ArrObj)
    (ho : (h.allocArr cap).2.arrs a = some o) :
    a = h.next ∨ h.arrs a = some o := by
  by_cases ha : a = h.next
  · exact Or.inl ha
  · refine Or.inr ?_
    rw [allocArr_arrs_ne h cap a ha] at ho
    exact ho

@[simp] theorem freeObj_objs (h : AHeap) (a b : Nat) :
    (h.freeObj a).objs b = if b = a then none else h.objs b := rfl

@[simp] theorem freeObj_arrs (h : AHeap) (a : Nat) : (h.freeObj a).arrs = h.arrs := rfl

@[simp] theorem freeObj_next (h : AHeap) (a : Nat) : (h.freeObj a).next = h.next := rfl

theorem freeObj_objs_self (h : AHeap) (a : Nat) : (h.freeObj a).objs a = none := by simp

theorem freeObj_objs_ne (h : AHeap) (a b : Nat) (hb : b ≠ a) :
    (h.freeObj a).objs b = h.objs b := by simp [hb]

theorem freeObj_objs_some (h : AHeap) (a b v : Nat) (hv : (h.freeObj a).objs b = some v) :
    b ≠ a ∧ h.objs b = some v := by
  by_cases hb : b = a
  · subst hb; simp at hv
  · refine ⟨hb, ?_⟩
    rw [freeObj_objs_ne h a b hb] at hv
    exact hv

@[simp] theorem setArr_arrs (h : AHeap) (a : Nat) (o : ArrObj) (b : Nat) :
    (h.setArr a o).arrs b = if b = a then some o else h.arrs b := rfl

@[simp] theorem setArr_objs (h : AHeap) (a : Nat) (o : ArrObj) (b : Nat) :
    (h.setArr a o).objs b = h.objs b := rfl

@[simp] theorem setArr_next (h : AHeap) (a : Nat) (o : ArrObj) : (h.setArr a o).next = h.next := rfl

theorem setArr_arrs_self (h : AHeap) (a : Nat) (o : ArrObj) : (h.setArr a o).arrs a = some o := by simp

theorem setArr_arrs_ne (h : AHeap) (a : Nat) (o : ArrObj) (b : Nat) (hb : b ≠ a) :
    (h.setArr a o).arrs b = h.arrs b := by simp [hb]

@[simp] theorem freeArrMeta_arrs (h : AHeap) (a b : Nat) :
    (h.freeArrMeta a).arrs b = if b = a then none else h.arrs b := rfl

@[simp] theorem freeArrMeta_objs (h : AHeap) (a b : Nat) :
    (h.freeArrMeta a).objs b = h.objs b := rfl

@[simp] theorem freeArrMeta_next (h : AHeap) (a : Nat) : (h.freeArrMeta a).next = h.next := rfl

theorem freeArrMeta_arrs_self (h : AHeap) (a : Nat) : (h.freeArrMeta a).arrs a = none := by simp

theorem freeArrMeta_arrs_ne (h : AHeap) (a b : Nat) (hb : b ≠ a) :
    (h.freeArrMeta a).arrs b = h.arrs b := by simp [hb]

@[simp] theorem freeElems_arrs (h : AHeap) (l : List Nat) : (h.freeElems l).arrs = h.arrs := by
  induction l generalizing h with
  | nil => rfl
  | cons e es ih => simp [AHeap.freeElems, ih]

@[simp] theorem freeElems_next (h : AHeap) (l : List Nat) : (h.freeElems l).next = h.next := by
  induction l generalizing h with
  | nil => rfl
  | cons e es ih => simp [AHeap.freeElems, ih]


theorem freeElems_objs_of (h : AHeap) (l : List Nat) (a v : Nat)
    (ha : h.objs a = some v) (hn : a ∉ l) : (h.freeElems l).objs a = some v := by
  induction l generalizing h with
  | nil => simpa [AHeap.freeElems] using ha
  | cons e es ih =>
      simp only [List.mem_cons, not_or] at hn
      simp only [AHeap.freeElems]
      have hfe : (h.freeObj e).objs a = some v := by
        rw [freeObj_objs_ne h e a hn.1]
        exact ha
      exact ih (h.freeObj e) hfe hn.2

theorem freeElems_objs_some (h : AHeap) (l : List Nat) (a v : Nat)
    (hv : (h.freeElems l).objs a = some v) : h.objs a = some v ∧ a ∉ l := by
  induction l generalizing h with
  | nil => simpa [AHeap.freeElems] using hv
  | cons e es ih =>
      simp only [AHeap.freeElems] at hv
      obtain ⟨h1, h2⟩ := ih (h.freeObj e) hv
      obtain ⟨hne, hold⟩ := freeObj_objs_some h e a v h1
      exact ⟨hold, by simp [hne, h2]⟩

/-! ## 静态长度引理 -/

theorem lenOf_setLen_self (l : List (Nat × Nat)) (x n : Nat) :
    lenOf (setLen l x n) x = n := by
  induction l with
  | nil => simp [setLen, lenOf]
  | cons p rest ih =>
      obtain ⟨p1, p2⟩ := p
      by_cases h : p1 = x
      · simp [setLen, lenOf, h]
      · simp [setLen, lenOf, h, ih]

theorem lenOf_setLen_ne (l : List (Nat × Nat)) (x y n : Nat) (hy : y ≠ x) :
    lenOf (setLen l x n) y = lenOf l y := by
  induction l with
  | nil =>
      have hxy : ¬ x = y := fun h => hy h.symm
      simp [setLen, lenOf, hxy]
  | cons p rest ih =>
      obtain ⟨p1, p2⟩ := p
      have hxy : ¬ x = y := fun h => hy h.symm
      by_cases h : p1 = x
      · simp [setLen, lenOf, h, hxy]
      · by_cases hp : p1 = y
        · simp [setLen, lenOf, h, hp, hy]
        · simp [setLen, lenOf, h, hp, ih]

/-! ## 借用表引理 -/

theorem map_fst_filter_ne (l : List (Nat × Nat)) (x : Nat) :
    List.map Prod.fst (List.filter (fun p : Nat × Nat => !decide (p.1 = x)) l)
      = List.filter (fun y => !decide (y = x)) (List.map Prod.fst l) := by
  induction l with
  | nil => rfl
  | cons p rest ih =>
      obtain ⟨p1, p2⟩ := p
      by_cases h : p1 = x
      · subst h
        simpa using ih
      · simp only [List.filter, List.map_cons, h, decide_false, Bool.not_false, if_true]
        rw [ih]

theorem mem_eraseBorrowVar {l : List (Nat × Nat)} {x y a : Nat} :
    (y, a) ∈ eraseBorrowVar l x ↔ (y, a) ∈ l ∧ y ≠ x := by
  unfold eraseBorrowVar
  simp [List.mem_filter]

theorem nodup_eraseBorrowVar {l : List (Nat × Nat)} {x : Nat}
    (h : (borrowVars l).Nodup) : (borrowVars (eraseBorrowVar l x)).Nodup := by
  rw [show borrowVars (eraseBorrowVar l x)
        = List.map Prod.fst (List.filter (fun p : Nat × Nat => !decide (p.1 = x)) l) from rfl]
  rw [map_fst_filter_ne]
  exact h.filter _

/-! ## 元素表更新所需的列表引理 -/

theorem mem_set_or {l : List Nat} {i e b : Nat} (h : b ∈ l.set i e) :
    b = e ∨ b ∈ l := by
  induction l generalizing i with
  | nil => simp at h
  | cons a as ih =>
      cases i with
      | zero =>
          simp only [List.set_cons_zero, List.mem_cons] at h
          rcases h with rfl | h
          · exact Or.inl rfl
          · exact Or.inr (List.mem_cons_of_mem a h)
      | succ k =>
          simp only [List.set_cons_succ, List.mem_cons] at h
          rcases h with rfl | h
          · exact Or.inr (List.mem_cons_self)
          · rcases ih h with rfl | h'
            · exact Or.inl rfl
            · exact Or.inr (List.mem_cons_of_mem a h')

theorem mem_set_of_mem_ne {l : List Nat} {i e b old : Nat}
    (hget : l[i]? = some old) (hb : b ∈ l) (hne : b ≠ old) : b ∈ l.set i e := by
  rw [List.mem_iff_getElem?] at hb ⊢
  obtain ⟨j, hj⟩ := hb
  by_cases hji : i = j
  · subst hji
    rw [hget] at hj
    exact absurd (by simpa using hj.symm) hne
  · exact ⟨j, by rw [List.getElem?_set_ne hji]; exact hj⟩

theorem nodup_set {l : List Nat} {i e : Nat} (hl : l.Nodup) (he : e ∉ l) :
    (l.set i e).Nodup := by
  induction l generalizing i with
  | nil => simp
  | cons a as ih =>
      have heas : e ∉ as := fun h => he (List.mem_cons_of_mem a h)
      cases i with
      | zero =>
          simp only [List.set_cons_zero]
          rw [List.nodup_cons] at hl ⊢
          exact ⟨heas, hl.2⟩
      | succ k =>
          simp only [List.set_cons_succ]
          rw [List.nodup_cons] at hl ⊢
          obtain ⟨ha, has⟩ := hl
          refine ⟨?_, ih has heas⟩
          intro hmem
          rcases mem_set_or hmem with rfl | hmem'
          · exact he (by simp)
          · exact ha hmem'

theorem nodup_append_singleton {l : List Nat} {e : Nat} (hl : l.Nodup) (he : e ∉ l) :
    (l ++ [e]).Nodup := by
  induction l with
  | nil => simp
  | cons a as ih =>
      simp only [List.cons_append]
      rw [List.nodup_cons] at hl ⊢
      obtain ⟨ha, has⟩ := hl
      have heas : e ∉ as := fun h => he (List.mem_cons_of_mem a h)
      refine ⟨?_, ih has heas⟩
      intro hmem
      rcases List.mem_append.mp hmem with h | h
      · exact ha h
      · have hae : a = e := by simpa using h
        exact he (by simp [hae])

/-! ## 元素/根谓词与良构关系 -/

/-- 数组地址 `a` 的运行期元素表。 -/
def arrElemsAt (s : AState) (a : Nat) : List Nat :=
  match s.heap.arrs a with
  | some o => o.elems
  | none => []

theorem arrElemsAt_some {s : AState} {a : Nat} {o : ArrObj} (h : s.heap.arrs a = some o) :
    arrElemsAt s a = o.elems := by simp [arrElemsAt, h]

theorem arrElemsAt_none {s : AState} {a : Nat} (h : s.heap.arrs a = none) :
    arrElemsAt s a = [] := by simp [arrElemsAt, h]

/-- `e` 是某个存活数组的元素地址。 -/
def isElem (c : ACState) (s : AState) (e : Nat) : Prop :=
  ∃ y, y ∈ c.arrays ∧ e ∈ arrElemsAt s (s.env y)

/-- `a` 是某个拥有型对象或数组变量的地址。 -/
def isRoot (c : ACState) (s : AState) (a : Nat) : Prop :=
  (∃ x, x ∈ c.owned ∧ s.env x = a) ∨ (∃ y, y ∈ c.arrays ∧ s.env y = a)

theorem isElem_of_mem {c : ACState} {s : AState} {y e : Nat}
    (hy : y ∈ c.arrays) (he : e ∈ arrElemsAt s (s.env y)) : isElem c s e :=
  ⟨y, hy, he⟩

theorem isRoot_owned {c : ACState} {s : AState} {x : Nat}
    (hx : x ∈ c.owned) : isRoot c s (s.env x) :=
  Or.inl ⟨x, hx, rfl⟩

theorem isRoot_array {c : ACState} {s : AState} {y : Nat}
    (hy : y ∈ c.arrays) : isRoot c s (s.env y) :=
  Or.inr ⟨y, hy, rfl⟩

/-- 所有权良构关系。 -/
structure ArrWF (c : ACState) (s : AState) : Prop where
  owned_nodup : c.owned.Nodup
  arrays_nodup : c.arrays.Nodup
  borrowV_nodup : (borrowVars c.borrow).Nodup
  owned_not_arrays : ∀ x, x ∈ c.owned → x ∉ c.arrays
  owned_not_borrowV : ∀ x, x ∈ c.owned → x ∉ borrowVars c.borrow
  arrays_not_borrowV : ∀ x, x ∈ c.arrays → x ∉ borrowVars c.borrow
  owned_live : ∀ x, x ∈ c.owned → ∃ v, s.heap.objs (s.env x) = some v
  array_live : ∀ a, a ∈ c.arrays → ∃ o, s.heap.arrs (s.env a) = some o
  borrow_elem : ∀ x a, (x, a) ∈ c.borrow →
      a ∈ c.arrays ∧ ∃ o, s.heap.arrs (s.env a) = some o ∧ s.env x ∈ o.elems
  elems_live : ∀ e, isElem c s e → ∃ v, s.heap.objs e = some v
  len_spec : ∀ a, a ∈ c.arrays → (arrElemsAt s (s.env a)).length = lenOf c.alen a
  root_inj : ∀ x y, (x ∈ c.owned ∨ x ∈ c.arrays) → (y ∈ c.owned ∨ y ∈ c.arrays) →
      s.env x = s.env y → x = y
  elem_list_nodup : ∀ y, y ∈ c.arrays → (arrElemsAt s (s.env y)).Nodup
  elem_owner : ∀ y z e, y ∈ c.arrays → z ∈ c.arrays →
      e ∈ arrElemsAt s (s.env y) → e ∈ arrElemsAt s (s.env z) → y = z
  elems_not_root : ∀ e, isElem c s e → ¬ isRoot c s e
  obj_lt_next : ∀ a v, s.heap.objs a = some v → a < s.heap.next
  arr_lt_next : ∀ a o, s.heap.arrs a = some o → a < s.heap.next
  obj_not_arr : ∀ a v o, s.heap.objs a = some v → s.heap.arrs a = some o → False
  obj_cover : ∀ a v, s.heap.objs a = some v → isRoot c s a ∨ isElem c s a
  arr_cover : ∀ a o, s.heap.arrs a = some o → ∃ y, y ∈ c.arrays ∧ s.env y = a

/-- 初始状态良构。 -/
theorem ArrWF.initial : ArrWF ACState.empty initA := by
  constructor <;> simp [ACState.empty, initA, borrowVars, isElem, isRoot, arrElemsAt]

end NsoarVer.CoreArr
