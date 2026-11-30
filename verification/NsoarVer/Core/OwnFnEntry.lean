import NsoarVer.Core.OwnFnWF
import NsoarVer.Core.OwnFnArgs

/-!
# B5：调用入口的所有权帧

本文件建立跨函数调用所需的静态事实：

- `CArgOk`：逐实参的检查器契约（owned 实参必须来自 owned 变量或正容量分配；
  borrow 实参来自 owned/borrow 变量；scalar 实参来自标量）；
- `checkCArgs` 的规格：逐位置契约，且只删除 owned 实参涉及的变量；
- `ownedArgVars`、`retainedVars`、`keepExt`、`retKeep`；
- 被调函数入口 `entryState` 在 `keepExt` 下 `OwnWF`。

所有权在运行时就是地址/堆；`keepExt` 把调用方保留下来的地址（未被转移的
owned、borrow）与更外层 `keepC` 一起交给被调函数，被调函数只能释放其余对象。
-/

namespace NsoarVer.CoreOwn

open NsoarVer.Core
open NsoarVer.CoreFn (bindParams lookupParam)

/-! ## 逐实参契约 -/

def CArgOk (c : OState) (p : Param) (a : CArg) : Prop :=
  match p.mode, a with
  | .scalar, .var y => y ∈ c.scal
  | .scalar, .alloc _ => False
  | .borrowPtr, .var y => y ∈ c.owned ∨ y ∈ c.borrow
  | .borrowPtr, .alloc _ => False
  | .ownedPtr, .var y => y ∈ c.owned
  | .ownedPtr, .alloc k => 0 < k

/-- 逐位置契约（对齐两列）。 -/
def CArgsOk (c : OState) : List Param → List CArg → Prop
  | [], [] => True
  | p :: ps, a :: as => CArgOk c p a ∧ CArgsOk c ps as
  | _, _ => False

/-- 检查器状态相对原调用方状态的细化关系：borrow/scal 不变，owned 只减不增。 -/
def SubState (c st : OState) : Prop :=
  st.borrow = c.borrow ∧ st.scal = c.scal ∧ ∀ y, y ∈ st.owned → y ∈ c.owned

theorem SubState.refl (c : OState) : SubState c c :=
  ⟨rfl, rfl, fun _ h => h⟩

theorem SubState.trans {c st st' : OState} (h1 : SubState c st) (h2 : SubState st st') :
    SubState c st' := by
  obtain ⟨hb1, hs1, ho1⟩ := h1
  obtain ⟨hb2, hs2, ho2⟩ := h2
  exact ⟨hb2.trans hb1, hs2.trans hs1, fun y hy => ho1 y (ho2 y hy)⟩

theorem bool_or_true {a b : Bool} (h : (a || b) = true) : a = true ∨ b = true := by
  cases a <;> cases b <;> simp_all

theorem checkCArg_sound {c st : OState} {p : Param} {a : CArg} {st' : OState}
    (hs : SubState c st) (h : checkCArg st p a = some st') :
    CArgOk c p a ∧ SubState c st' := by
  obtain ⟨hb, hsc, ho⟩ := hs
  rcases p with ⟨name, mode⟩
  cases mode with
  | scalar =>
      cases a with
      | var y =>
          simp only [checkCArg] at h
          split at h
          · rename_i hy
            have hy' : y ∈ st.scal := has_eq_true.mp hy
            have hyc : y ∈ c.scal := by rw [← hsc]; exact hy'
            have heq : st' = st := by simpa using h.symm
            subst heq
            exact ⟨hyc, ⟨hb, hsc, ho⟩⟩
          · simp at h
      | alloc k => simp [checkCArg] at h
  | borrowPtr =>
      cases a with
      | var y =>
          simp only [checkCArg] at h
          split at h
          · rename_i hy
            have hmem : y ∈ c.owned ∨ y ∈ c.borrow := by
              rcases bool_or_true hy with ho' | hb'
              · exact Or.inl (ho y (has_eq_true.mp ho'))
              · exact Or.inr (by rw [← hb]; exact has_eq_true.mp hb')
            have heq : st' = st := by simpa using h.symm
            subst heq
            exact ⟨hmem, ⟨hb, hsc, ho⟩⟩
          · simp at h
      | alloc k => simp [checkCArg] at h
  | ownedPtr =>
      cases a with
      | var y =>
          simp only [checkCArg] at h
          split at h
          · rename_i hy
            have hymem : y ∈ st.owned := has_eq_true.mp hy
            have hyc : y ∈ c.owned := ho y hymem
            have hst' : st' = { st with owned := eraseVar st.owned y } := by simpa using h.symm
            subst hst'
            exact ⟨hyc, hb, hsc, fun z hz => by
              rw [mem_eraseVar] at hz; exact ho z hz.1⟩
          · simp at h
      | alloc k =>
          simp only [checkCArg] at h
          split at h
          · rename_i hk
            have heq : st' = st := by simpa using h.symm
            subst heq
            exact ⟨hk, ⟨hb, hsc, ho⟩⟩
          · simp at h

/-! ## `checkCArgs` 的规格 -/

theorem checkCArgs_aux (ps : List Param) :
    ∀ {args : List CArg} {c st cMid : OState},
      SubState c st → checkCArgs st ps args = some cMid →
      CArgsOk c ps args ∧ SubState c cMid := by
  induction ps with
  | nil =>
      intro args c st cMid hs h
      cases args with
      | nil =>
          simp only [checkCArgs, Option.some.injEq] at h
          subst h
          exact ⟨trivial, hs⟩
      | cons a as => simp [checkCArgs] at h
  | cons p ps ih =>
      intro args c st cMid hs h
      cases args with
      | nil => simp [checkCArgs] at h
      | cons a as =>
          simp only [checkCArgs] at h
          cases hc : checkCArg st p a with
          | none => rw [hc] at h; simp at h
          | some st1 =>
              rw [hc] at h
              obtain ⟨hok, hs1⟩ := checkCArg_sound hs hc
              obtain ⟨ihF, ihS⟩ := ih hs1 h
              exact ⟨⟨hok, ihF⟩, ihS⟩

theorem checkCArgs_ok {c ps args cMid}
    (h : checkCArgs c ps args = some cMid) : CArgsOk c ps args :=
  (checkCArgs_aux ps (SubState.refl c) h).1

theorem checkCArgs_substate {c ps args cMid}
    (h : checkCArgs c ps args = some cMid) : SubState c cMid :=
  (checkCArgs_aux ps (SubState.refl c) h).2

/-- 从对齐的契约取逐位置事实。 -/
theorem CArgsOk_get {c : OState} {ps : List Param} {args : List CArg}
    (i : Nat) (p : Param) (a : CArg)
    (h : CArgsOk c ps args) (hp : ps[i]? = some p) (ha : args[i]? = some a) :
    CArgOk c p a := by
  induction ps generalizing args i with
  | nil => simp at hp
  | cons q qs ih =>
      cases args with
      | nil => simp at ha
      | cons b bs =>
          simp only [CArgsOk] at h
          obtain ⟨hb, hrest⟩ := h
          cases i with
          | zero =>
              simp only [List.getElem?_cons_zero, Option.some.injEq] at hp ha
              subst hp; subst ha; exact hb
          | succ j =>
              simp only [List.getElem?_cons_succ] at hp ha
              exact ih j hrest hp ha

/-- 对齐表中的长度相等。 -/
theorem CArgsOk_length {c ps args} (h : CArgsOk c ps args) : args.length = ps.length := by
  induction ps generalizing args with
  | nil => cases args with | nil => rfl | cons a as => simp [CArgsOk] at h
  | cons p ps ih =>
      cases args with
      | nil => simp [CArgsOk] at h
      | cons a as =>
          simp only [CArgsOk] at h
          have hh := ih h.2
          simp only [List.length_cons]
          omega

/-! ## owned 实参变量集合与保留集合 -/

/-- 位置 p/a 贡献的 owned 实参变量（仅 `ownedPtr` 变量实参）。 -/
def argHeadOwned (p : Param) (a : CArg) : Vars :=
  match p.mode, a with
  | .ownedPtr, .var y => [y]
  | _, _ => []

def ownedArgVars : List Param → List CArg → Vars
  | [], _ => []
  | _, [] => []
  | p :: ps, a :: as => argHeadOwned p a ++ ownedArgVars ps as

/-- owned 实参变量都出现在某个 owned 位置。 -/
theorem mem_ownedArgVars_forward {ps args y} (h : y ∈ ownedArgVars ps args) :
    ∃ (i : Nat) (p : Param) (a : CArg),
      ps[i]? = some p ∧ args[i]? = some a ∧ a = .var y ∧ p.mode = .ownedPtr := by
  induction ps generalizing args with
  | nil => simp [ownedArgVars] at h
  | cons p ps ih =>
      cases args with
      | nil => simp [ownedArgVars] at h
      | cons a as =>
          simp only [ownedArgVars, List.mem_append] at h
          rcases h with hh | ht
          · rcases p with ⟨pn, pm⟩
            cases pm with
            | ownedPtr =>
                cases a with
                | var z =>
                    simp only [argHeadOwned, List.mem_singleton] at hh
                    subst hh
                    exact ⟨0, ⟨pn, PMode.ownedPtr⟩, .var y, rfl, rfl, rfl, rfl⟩
                | alloc k => simp [argHeadOwned] at hh
            | borrowPtr => simp [argHeadOwned] at hh
            | scalar => simp [argHeadOwned] at hh
          · obtain ⟨i, q, b, hpq, hab, hb, hq⟩ := ih ht
            exact ⟨i + 1, q, b, by simp [hpq], by simp [hab], hb, hq⟩

/-- owned 位置贡献的变量确实属于 `ownedArgVars`。 -/
theorem mem_ownedArgVars_forward_pos {ps : List Param} {args : List CArg} :
    ∀ (i : Nat) (p : Param) (a : CArg) (y : Nat),
      ps[i]? = some p → args[i]? = some a → a = .var y → p.mode = .ownedPtr →
      y ∈ ownedArgVars ps args := by
  induction ps generalizing args with
  | nil => intro i p a y hp; simp at hp
  | cons q qs ih =>
      intro i p a y hp ha hav hm
      cases args with
      | nil => simp at ha
      | cons b bs =>
          cases i with
          | zero =>
              simp only [List.getElem?_cons_zero, Option.some.injEq] at hp ha
              subst hp; subst ha
              cases hav
              simp [ownedArgVars, argHeadOwned, hm]
          | succ j =>
              simp only [List.getElem?_cons_succ] at hp ha
              have := ih j p a y hp ha hav hm
              simp only [ownedArgVars]
              exact List.mem_append_right _ this

/-! ## 调用入口的保留地址 -/

/-- 调用方保留的变量：未被转移的 owned，加上全部 borrow。 -/
def retainedVars (c : OState) (ps : List Param) (args : List CArg) : Vars :=
  c.owned.filter (fun y => !(has (ownedArgVars ps args) y)) ++ c.borrow

/-- 被调函数视角的 `keep`：外层 `keepC` 或调用方保留变量的地址。 -/
def keepExt (keepC : Nat → Prop) (c : OState) (ps : List Param) (args : List CArg)
    (s : State) : Nat → Prop :=
  fun a => keepC a ∨ ∃ y, y ∈ retainedVars c ps args ∧ s.env y = a

/-- 返回模式扩展 `keep`：ownedPtr 返回把返回地址也视为保留（交给调用方）。 -/
def retKeep (rm : RMode) (keep : Nat → Prop) (v : Nat) : Nat → Prop :=
  match rm with
  | .ownedPtr => fun a => keep a ∨ a = v
  | .scalar => keep

theorem mem_retainedVars {c : OState} {ps : List Param} {args : List CArg} {y : Nat} :
    y ∈ retainedVars c ps args ↔ (y ∈ c.owned ∧ y ∉ ownedArgVars ps args) ∨ y ∈ c.borrow := by
  unfold retainedVars
  rw [List.mem_append, List.mem_filter]
  simp [has_eq_false]

/-! ## 形参集合的良构 -/

theorem nodup_map_inj {α β : Type} {l : List α} {f : α → β} (h : (l.map f).Nodup) :
    ∀ a, a ∈ l → ∀ b, b ∈ l → f a = f b → a = b := by
  induction l with
  | nil => intro a ha; simp at ha
  | cons c cs ih =>
      rw [List.map_cons, List.nodup_cons] at h
      obtain ⟨hnotin, hnd⟩ := h
      intro a ha b hb he
      rcases List.mem_cons.mp ha with rfl | ha'
      · rcases List.mem_cons.mp hb with rfl | hb'
        · rfl
        · exfalso
          exact hnotin (List.mem_map.mpr ⟨b, hb', he.symm⟩)
      · rcases List.mem_cons.mp hb with rfl | hb'
        · exfalso
          exact hnotin (List.mem_map.mpr ⟨a, ha', he⟩)
        · exact ih hnd a ha' b hb' he

theorem ownedParams_sub {ps : List Param} {x : Nat} (h : x ∈ ownedParams ps) :
    x ∈ paramNames ps := by
  simp only [ownedParams, paramNames, List.mem_map] at h ⊢
  obtain ⟨p, hp, hx⟩ := h
  exact ⟨p, (List.mem_filter.mp hp).1, hx⟩

theorem borrowParams_sub {ps : List Param} {x : Nat} (h : x ∈ borrowParams ps) :
    x ∈ paramNames ps := by
  simp only [borrowParams, paramNames, List.mem_map] at h ⊢
  obtain ⟨p, hp, hx⟩ := h
  exact ⟨p, (List.mem_filter.mp hp).1, hx⟩

theorem scalarParams_sub {ps : List Param} {x : Nat} (h : x ∈ scalarParams ps) :
    x ∈ paramNames ps := by
  simp only [scalarParams, paramNames, List.mem_map] at h ⊢
  obtain ⟨p, hp, hx⟩ := h
  exact ⟨p, (List.mem_filter.mp hp).1, hx⟩

theorem mem_ownedParams {ps : List Param} {x : Nat} :
    x ∈ ownedParams ps ↔ ∃ p, p ∈ ps ∧ p.mode = PMode.ownedPtr ∧ p.name = x := by
  simp only [ownedParams, List.mem_map, List.mem_filter]
  constructor
  · rintro ⟨p, ⟨hp, hm⟩, hx⟩
    exact ⟨p, hp, by simpa using hm, hx⟩
  · rintro ⟨p, hp, hm, hx⟩
    exact ⟨p, ⟨hp, by simpa using hm⟩, hx⟩

theorem mem_borrowParams {ps : List Param} {x : Nat} :
    x ∈ borrowParams ps ↔ ∃ p, p ∈ ps ∧ p.mode = PMode.borrowPtr ∧ p.name = x := by
  simp only [borrowParams, List.mem_map, List.mem_filter]
  constructor
  · rintro ⟨p, ⟨hp, hm⟩, hx⟩
    exact ⟨p, hp, by simpa using hm, hx⟩
  · rintro ⟨p, hp, hm, hx⟩
    exact ⟨p, ⟨hp, by simpa using hm⟩, hx⟩

theorem mem_scalarParams {ps : List Param} {x : Nat} :
    x ∈ scalarParams ps ↔ ∃ p, p ∈ ps ∧ p.mode = PMode.scalar ∧ p.name = x := by
  simp only [scalarParams, List.mem_map, List.mem_filter]
  constructor
  · rintro ⟨p, ⟨hp, hm⟩, hx⟩
    exact ⟨p, hp, by simpa using hm, hx⟩
  · rintro ⟨p, hp, hm, hx⟩
    exact ⟨p, ⟨hp, by simpa using hm⟩, hx⟩

theorem ownedParams_nodup {ps : List Param} (h : (paramNames ps).Nodup) :
    (ownedParams ps).Nodup := by
  induction ps with
  | nil => simp [ownedParams]
  | cons p ps ih =>
      have h' : (p.name :: ps.map Param.name).Nodup := by simpa [paramNames] using h
      rw [List.nodup_cons] at h'
      obtain ⟨hnotin, htail⟩ := h'
      simp only [ownedParams, List.filter_cons]
      split
      · rename_i hq
        rw [List.map_cons, List.nodup_cons]
        refine ⟨?_, ih (by simpa [paramNames] using htail)⟩
        intro hmem
        rw [List.mem_map] at hmem
        obtain ⟨b, hb, hbn⟩ := hmem
        apply hnotin
        rw [List.mem_map]
        exact ⟨b, (List.mem_filter.mp hb).1, hbn⟩
      · rename_i hq
        exact ih (by simpa [paramNames] using htail)

theorem borrowParams_nodup {ps : List Param} (h : (paramNames ps).Nodup) :
    (borrowParams ps).Nodup := by
  induction ps with
  | nil => simp [borrowParams]
  | cons p ps ih =>
      have h' : (p.name :: ps.map Param.name).Nodup := by simpa [paramNames] using h
      rw [List.nodup_cons] at h'
      obtain ⟨hnotin, htail⟩ := h'
      simp only [borrowParams, List.filter_cons]
      split
      · rename_i hq
        rw [List.map_cons, List.nodup_cons]
        refine ⟨?_, ih (by simpa [paramNames] using htail)⟩
        intro hmem
        rw [List.mem_map] at hmem
        obtain ⟨b, hb, hbn⟩ := hmem
        apply hnotin
        rw [List.mem_map]
        exact ⟨b, (List.mem_filter.mp hb).1, hbn⟩
      · rename_i hq
        exact ih (by simpa [paramNames] using htail)

theorem scalarParams_nodup {ps : List Param} (h : (paramNames ps).Nodup) :
    (scalarParams ps).Nodup := by
  induction ps with
  | nil => simp [scalarParams]
  | cons p ps ih =>
      have h' : (p.name :: ps.map Param.name).Nodup := by simpa [paramNames] using h
      rw [List.nodup_cons] at h'
      obtain ⟨hnotin, htail⟩ := h'
      simp only [scalarParams, List.filter_cons]
      split
      · rename_i hq
        rw [List.map_cons, List.nodup_cons]
        refine ⟨?_, ih (by simpa [paramNames] using htail)⟩
        intro hmem
        rw [List.mem_map] at hmem
        obtain ⟨b, hb, hbn⟩ := hmem
        apply hnotin
        rw [List.mem_map]
        exact ⟨b, (List.mem_filter.mp hb).1, hbn⟩
      · rename_i hq
        exact ih (by simpa [paramNames] using htail)

theorem owned_borrow_disjoint {ps : List Param} {x : Nat} (hnd : (paramNames ps).Nodup)
    (ho : x ∈ ownedParams ps) (hb : x ∈ borrowParams ps) : False := by
  obtain ⟨p, hp, hpm, hpn⟩ := mem_ownedParams.mp ho
  obtain ⟨q, hq, hqm, hqn⟩ := mem_borrowParams.mp hb
  have hpq : p = q := nodup_map_inj hnd p hp q hq (by rw [hpn, hqn])
  rw [hpq] at hpm
  rw [hpm] at hqm
  cases hqm

theorem owned_scalar_disjoint {ps : List Param} {x : Nat} (hnd : (paramNames ps).Nodup)
    (ho : x ∈ ownedParams ps) (hs : x ∈ scalarParams ps) : False := by
  obtain ⟨p, hp, hpm, hpn⟩ := mem_ownedParams.mp ho
  obtain ⟨q, hq, hqm, hqn⟩ := mem_scalarParams.mp hs
  have hpq : p = q := nodup_map_inj hnd p hp q hq (by rw [hpn, hqn])
  rw [hpq] at hpm
  rw [hpm] at hqm
  cases hqm

theorem borrow_scalar_disjoint {ps : List Param} {x : Nat} (hnd : (paramNames ps).Nodup)
    (hb : x ∈ borrowParams ps) (hs : x ∈ scalarParams ps) : False := by
  obtain ⟨p, hp, hpm, hpn⟩ := mem_borrowParams.mp hb
  obtain ⟨q, hq, hqm, hqn⟩ := mem_scalarParams.mp hs
  have hpq : p = q := nodup_map_inj hnd p hp q hq (by rw [hpn, hqn])
  rw [hpq] at hpm
  rw [hpm] at hqm
  cases hqm

/-! ## 形参名与按位置绑定 -/

theorem paramNames_get? {ps : List Param} {i : Nat} {p : Param} (h : ps[i]? = some p) :
    (paramNames ps)[i]? = some p.name := by
  induction ps generalizing i with
  | nil => simp at h
  | cons q qs ih =>
      cases i with
      | zero =>
          simp only [List.getElem?_cons_zero, Option.some.injEq] at h
          subst h
          rfl
      | succ j =>
          simp only [List.getElem?_cons_succ] at h
          simpa [paramNames] using ih h

theorem nodup_getElem?_inj {α : Type} : ∀ (l : List α), l.Nodup →
    ∀ (i j : Nat) (a : α), l[i]? = some a → l[j]? = some a → i = j := by
  intro l
  induction l with
  | nil => intro h i j a hi; simp at hi
  | cons c cs ih =>
      intro h i j a hi hj
      rw [List.nodup_cons] at h
      obtain ⟨hcnot, hcs⟩ := h
      cases i with
      | zero =>
          cases j with
          | zero => rfl
          | succ j' =>
              simp only [List.getElem?_cons_zero, Option.some.injEq] at hi
              simp only [List.getElem?_cons_succ] at hj
              subst hi
              exact absurd (List.mem_iff_getElem?.mpr ⟨j', hj⟩) hcnot
      | succ i' =>
          cases j with
          | zero =>
              simp only [List.getElem?_cons_zero, Option.some.injEq] at hj
              simp only [List.getElem?_cons_succ] at hi
              subst hj
              exact absurd (List.mem_iff_getElem?.mpr ⟨i', hi⟩) hcnot
          | succ j' =>
              simp only [List.getElem?_cons_succ] at hi hj
              exact congrArg Nat.succ (ih hcs i' j' a hi hj)

theorem lookupParam_get? (names vals : List Nat) :
    ∀ (i : Nat) (p v : Nat), names[i]? = some p → vals[i]? = some v →
      (∀ j, j < i → names[j]? ≠ some p) → lookupParam names vals p = some v := by
  intro i
  induction i generalizing names vals with
  | zero =>
      intro p v hp hv hlt
      cases names with
      | nil => simp at hp
      | cons n ns =>
          cases vals with
          | nil => simp at hv
          | cons w ws =>
              simp only [List.getElem?_cons_zero, Option.some.injEq] at hp hv
              subst hp; subst hv
              simp [lookupParam]
  | succ i ih =>
      intro p v hp hv hlt
      cases names with
      | nil => simp at hp
      | cons n ns =>
          cases vals with
          | nil => simp at hv
          | cons w ws =>
              simp only [List.getElem?_cons_succ] at hp hv
              have hpn : p ≠ n := by
                intro he
                have h0 := hlt 0 (Nat.succ_pos i)
                simp only [List.getElem?_cons_zero] at h0
                exact h0 (by simp [he])
              simp only [lookupParam]
              rw [if_neg hpn]
              exact ih ns ws p v hp hv (fun j hj => by
                have hh := hlt (j + 1) (Nat.succ_lt_succ hj)
                simpa using hh)

theorem bindParams_param {ps : List Param} {vals : List Nat} {i : Nat} {p : Param} {v : Nat}
    (hnd : (paramNames ps).Nodup) (hp : ps[i]? = some p) (hv : vals[i]? = some v) :
    bindParams (paramNames ps) vals p.name = v := by
  have hname : (paramNames ps)[i]? = some p.name := paramNames_get? hp
  have hbefore : ∀ j, j < i → (paramNames ps)[j]? ≠ some p.name := by
    intro j hj heq
    have hji : j = i := nodup_getElem?_inj (paramNames ps) hnd j i p.name heq hname
    omega
  have hl := lookupParam_get? (paramNames ps) vals i p.name v hname hv hbefore
  unfold bindParams
  rw [hl]
  rfl

/-! ## 实参分配的地址次序 -/

theorem evalCArgs_alloc_ge_next {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) :
    ∀ (i k v : Nat), args[i]? = some (.alloc k) → vals[i]? = some v → s.heap.next ≤ v := by
  induction args generalizing s vals s1 with
  | nil => intro i k v ha; simp at ha
  | cons a as ih =>
      intro i k v ha hv
      cases a with
      | var x =>
          obtain ⟨vs, htail, rfl⟩ := evalCArgs_cons_var h
          cases i with
          | zero => simp at ha
          | succ j =>
              simp only [List.getElem?_cons_succ] at ha hv
              exact ih htail j k v ha hv
      | alloc k0 =>
          obtain ⟨vs, s', htail, rfl, hs'⟩ := evalCArgs_cons_alloc h
          cases i with
          | zero =>
              simp only [List.getElem?_cons_zero, Option.some.injEq] at ha hv
              subst hv
              show s.heap.next ≤ (s.heap.alloc k0).1
              exact Nat.le_refl _
          | succ j =>
              simp only [List.getElem?_cons_succ] at ha hv
              have := ih htail j k v ha hv
              rw [hs'] at this
              simp only [Heap.alloc_next] at this
              omega

theorem evalCArgs_alloc_lt_of_lt {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) :
    ∀ (i j k l vi vj : Nat), i < j →
      args[i]? = some (.alloc k) → args[j]? = some (.alloc l) →
      vals[i]? = some vi → vals[j]? = some vj → vi < vj := by
  induction args generalizing s vals s1 with
  | nil => intro i j k l vi vj hij ha; simp at ha
  | cons a as ih =>
      intro i j k l vi vj hij ha hb hvi hvj
      cases a with
      | var x =>
          obtain ⟨vs, htail, rfl⟩ := evalCArgs_cons_var h
          cases i with
          | zero => simp at ha
          | succ i' =>
              cases j with
              | zero => omega
              | succ j' =>
                  simp only [List.getElem?_cons_succ] at ha hb hvi hvj
                  exact ih htail i' j' k l vi vj (by omega) ha hb hvi hvj
      | alloc k0 =>
          obtain ⟨vs, s', htail, rfl, hs'⟩ := evalCArgs_cons_alloc h
          cases i with
          | zero =>
              cases j with
              | zero => omega
              | succ j' =>
                  simp only [List.getElem?_cons_zero, Option.some.injEq] at ha hvi
                  simp only [List.getElem?_cons_succ] at hb hvj
                  subst hvi
                  have hge := evalCArgs_alloc_ge_next htail j' l vj hb hvj
                  rw [hs'] at hge
                  simp only [Heap.alloc_next] at hge
                  show (s.heap.alloc k0).1 < vj
                  rw [show (s.heap.alloc k0).1 = s.heap.next from rfl]
                  omega
          | succ i' =>
              cases j with
              | zero => omega
              | succ j' =>
                  simp only [List.getElem?_cons_succ] at ha hb hvi hvj
                  exact ih htail i' j' k l vi vj (by omega) ha hb hvi hvj

theorem evalCArgs_heap_size {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) :
    ∀ (a n : Nat), s1.heap.size a = some n →
      (s.heap.size a = some n) ∨
        ∃ (i k v : Nat), args[i]? = some (.alloc k) ∧ vals[i]? = some v ∧
          v = a ∧ k = n := by
  induction args generalizing s vals s1 with
  | nil =>
      intro a n hn
      simp only [evalCArgs, Option.some.injEq, Prod.mk.injEq] at h
      obtain ⟨rfl, rfl⟩ := h
      exact Or.inl hn
  | cons x xs ih =>
      intro a n hn
      cases x with
      | var y =>
          obtain ⟨vs, htail, rfl⟩ := evalCArgs_cons_var h
          rcases ih htail a n hn with ho | ⟨i, k, v, ha, hv, hva, hkn⟩
          · exact Or.inl ho
          · exact Or.inr ⟨i + 1, k, v, by simp [ha], by simp [hv], hva, hkn⟩
      | alloc k0 =>
          obtain ⟨vs, s', htail, rfl, hs'⟩ := evalCArgs_cons_alloc h
          rcases ih htail a n hn with ho | ⟨i, k, v, ha, hv, hva, hkn⟩
          · rw [hs'] at ho
            simp only [Heap.alloc_size] at ho
            by_cases hb : a = s.heap.next
            · subst hb
              right
              refine ⟨0, k0, s.heap.next, rfl, rfl, rfl, ?_⟩
              rw [if_pos rfl] at ho
              exact Option.some.inj ho
            · left
              simpa [Heap.alloc_size, hb] using ho
          · right
            exact ⟨i + 1, k, v, by simp [ha], by simp [hv], hva, hkn⟩

/-! ## 参数位置提取 -/

theorem mem_ownedParams_get {ps : List Param} {x : Nat} (h : x ∈ ownedParams ps) :
    ∃ (i : Nat) (p : Param), ps[i]? = some p ∧ p.mode = .ownedPtr ∧ p.name = x := by
  obtain ⟨p, hp, hpm, hpn⟩ := mem_ownedParams.mp h
  obtain ⟨i, hi⟩ := List.mem_iff_getElem?.mp hp
  exact ⟨i, p, hi, hpm, hpn⟩

theorem mem_borrowParams_get {ps : List Param} {x : Nat} (h : x ∈ borrowParams ps) :
    ∃ (i : Nat) (p : Param), ps[i]? = some p ∧ p.mode = .borrowPtr ∧ p.name = x := by
  obtain ⟨p, hp, hpm, hpn⟩ := mem_borrowParams.mp h
  obtain ⟨i, hi⟩ := List.mem_iff_getElem?.mp hp
  exact ⟨i, p, hi, hpm, hpn⟩

theorem mem_scalarParams_get {ps : List Param} {x : Nat} (h : x ∈ scalarParams ps) :
    ∃ (i : Nat) (p : Param), ps[i]? = some p ∧ p.mode = .scalar ∧ p.name = x := by
  obtain ⟨p, hp, hpm, hpn⟩ := mem_scalarParams.mp h
  obtain ⟨i, hi⟩ := List.mem_iff_getElem?.mp hp
  exact ⟨i, p, hi, hpm, hpn⟩

/-! ## 契约的实参形状 -/

theorem CArgOk_owned {c : OState} {p : Param} {a : CArg} (h : CArgOk c p a)
    (hm : p.mode = .ownedPtr) :
    (∃ y, a = .var y ∧ y ∈ c.owned) ∨ (∃ k, a = .alloc k ∧ 0 < k) := by
  unfold CArgOk at h
  rw [hm] at h
  cases a with
  | var y => exact Or.inl ⟨y, rfl, h⟩
  | alloc k => exact Or.inr ⟨k, rfl, h⟩

theorem CArgOk_borrow {c : OState} {p : Param} {a : CArg} (h : CArgOk c p a)
    (hm : p.mode = .borrowPtr) :
    ∃ y, a = .var y ∧ (y ∈ c.owned ∨ y ∈ c.borrow) := by
  unfold CArgOk at h
  rw [hm] at h
  cases a with
  | var y => exact ⟨y, rfl, h⟩
  | alloc k => simp at h

theorem CArgOk_scalar {c : OState} {p : Param} {a : CArg} (h : CArgOk c p a)
    (hm : p.mode = .scalar) :
    ∃ y, a = .var y ∧ y ∈ c.scal := by
  unfold CArgOk at h
  rw [hm] at h
  cases a with
  | var y => exact ⟨y, rfl, h⟩
  | alloc k => simp at h

/-! ## `ptrArgVarsC` 的分解与位置性质 -/

theorem ptrArgVarsC_nil_param (args : List CArg) : ptrArgVarsC [] args = [] := by
  cases args <;> rfl

theorem ptrArgVarsC_nil_arg (ps : List Param) : ptrArgVarsC ps [] = [] := by
  cases ps <;> rfl

theorem ptrArgVarsC_cons (p : Param) (ps : List Param) (a : CArg) (as : List CArg) :
    ptrArgVarsC (p :: ps) (a :: as) =
      (match p.mode, a with
       | .scalar, _ => []
       | .ownedPtr, .var y => [y]
       | .borrowPtr, .var y => [y]
       | _, .alloc _ => []) ++ ptrArgVarsC ps as := rfl

theorem mem_ptrHead {p : Param} {a : CArg} {y : Nat}
    (hm : p.mode = .ownedPtr ∨ p.mode = .borrowPtr) (hay : a = .var y) :
    y ∈ (match p.mode, a with
         | .scalar, _ => []
         | .ownedPtr, .var y => [y]
         | .borrowPtr, .var y => [y]
         | _, .alloc _ => []) := by
  rw [hay]
  rcases hm with h | h <;> rw [h] <;> simp

theorem nodup_append_left {α : Type} : ∀ (l1 l2 : List α), (l1 ++ l2).Nodup → l1.Nodup := by
  intro l1 l2 h
  induction l1 with
  | nil => simp
  | cons a as ih =>
      rw [List.cons_append, List.nodup_cons] at h
      exact List.nodup_cons.mpr ⟨fun hm => h.1 (List.mem_append_left _ hm), ih h.2⟩

theorem nodup_append_right {α : Type} : ∀ (l1 l2 : List α), (l1 ++ l2).Nodup → l2.Nodup := by
  intro l1 l2 h
  induction l1 with
  | nil => simpa using h
  | cons a as ih =>
      rw [List.cons_append, List.nodup_cons] at h
      exact ih h.2

theorem nodup_append_disjoint {α : Type} : ∀ (l1 l2 : List α), (l1 ++ l2).Nodup →
    ∀ x, x ∈ l1 → x ∈ l2 → False := by
  intro l1
  induction l1 with
  | nil => intro l2 h x hx; simp at hx
  | cons a as ih =>
      intro l2 h x hx1 hx2
      rw [List.cons_append, List.nodup_cons] at h
      rcases List.mem_cons.mp hx1 with rfl | hx1'
      · exact h.1 (List.mem_append_right _ hx2)
      · exact ih l2 h.2 x hx1' hx2

theorem mem_ptrArgVarsC_of_pos : ∀ (ps : List Param) (args : List CArg) (i : Nat)
    (p : Param) (a : CArg) (y : Nat),
    ps[i]? = some p → args[i]? = some a →
    (p.mode = .ownedPtr ∨ p.mode = .borrowPtr) → a = .var y →
    y ∈ ptrArgVarsC ps args := by
  intro ps
  induction ps with
  | nil => intro args i p a y hp; simp at hp
  | cons p0 ps ih =>
      intro args i p a y hp ha hpm hay
      cases args with
      | nil => simp at ha
      | cons a0 as =>
          cases i with
          | zero =>
              simp only [List.getElem?_cons_zero, Option.some.injEq] at hp ha
              subst hp
              have ha0y : a0 = .var y := by rw [ha, hay]
              rw [ptrArgVarsC_cons]
              exact List.mem_append_left _ (mem_ptrHead hpm ha0y)
          | succ j =>
              simp only [List.getElem?_cons_succ] at hp ha
              rw [ptrArgVarsC_cons]
              exact List.mem_append_right _ (ih as j p a y hp ha hpm hay)

theorem ptrArgVarsC_pos_inj : ∀ (ps : List Param) (args : List CArg),
    (ptrArgVarsC ps args).Nodup →
    ∀ (i j : Nat) (p q : Param) (a b : CArg) (y : Nat), i < j →
      ps[i]? = some p → ps[j]? = some q →
      args[i]? = some a → args[j]? = some b →
      (p.mode = .ownedPtr ∨ p.mode = .borrowPtr) →
      (q.mode = .ownedPtr ∨ q.mode = .borrowPtr) →
      a = .var y → b = .var y → False := by
  intro ps
  induction ps with
  | nil => intro args hnd i j p q a b y hij hp; simp at hp
  | cons p0 ps ih =>
      intro args hnd i j p q a b y hij hp hq ha hb hpm hqm hay hby
      cases args with
      | nil => simp at ha
      | cons a0 as =>
          cases i with
          | zero =>
              cases j with
              | zero => omega
              | succ j' =>
                  simp only [List.getElem?_cons_zero, Option.some.injEq] at hp ha
                  simp only [List.getElem?_cons_succ] at hq hb
                  have hp0m : p0.mode = .ownedPtr ∨ p0.mode = .borrowPtr := by
                    rw [hp]; exact hpm
                  have ha0y : a0 = .var y := by rw [ha, hay]
                  rw [ptrArgVarsC_cons] at hnd
                  exact nodup_append_disjoint _ _ hnd y
                    (mem_ptrHead hp0m ha0y)
                    (mem_ptrArgVarsC_of_pos ps as j' q b y hq hb hqm hby)
          | succ i' =>
              cases j with
              | zero => omega
              | succ j' =>
                  simp only [List.getElem?_cons_succ] at hp hq ha hb
                  rw [ptrArgVarsC_cons] at hnd
                  exact ih as (nodup_append_right _ _ hnd) i' j' p q a b y
                    (by omega) hp hq ha hb hpm hqm hay hby

/-! ## 指针实参地址互异 -/

theorem getElem?_some_of_lt_length {α : Type} : ∀ (l : List α) (i : Nat), i < l.length →
    ∃ a, l[i]? = some a := by
  intro l
  induction l with
  | nil => intro i h; simp at h
  | cons x xs ih =>
      intro i h
      cases i with
      | zero => exact ⟨x, rfl⟩
      | succ j =>
          have hj : j < xs.length := by simpa using h
          obtain ⟨a, ha⟩ := ih j hj
          exact ⟨a, by simpa using ha⟩

theorem getElem?_lt_length {α : Type} : ∀ (l : List α) (i : Nat) (a : α),
    l[i]? = some a → i < l.length := by
  intro l
  induction l with
  | nil => intro i a h; simp at h
  | cons x xs ih =>
      intro i a h
      cases i with
      | zero => simp
      | succ j =>
          simp only [List.getElem?_cons_succ] at h
          simp only [List.length_cons]
          have := ih j a h
          omega

theorem CArgOk_ptr_var {c : OState} {p : Param} {y : Nat} (h : CArgOk c p (.var y))
    (hm : p.mode = .ownedPtr ∨ p.mode = .borrowPtr) :
    y ∈ c.owned ∨ y ∈ c.borrow := by
  unfold CArgOk at h
  rcases hm with h1 | h1
  · rw [h1] at h; exact Or.inl h
  · rw [h1] at h; exact h

theorem CArgOk_ptr_alloc {c : OState} {p : Param} {k : Nat} (h : CArgOk c p (.alloc k))
    (hm : p.mode = .ownedPtr ∨ p.mode = .borrowPtr) :
    0 < k := by
  unfold CArgOk at h
  rcases hm with h1 | h1
  · rw [h1] at h; exact h
  · rw [h1] at h; exact h.elim

theorem env_lt_next_of_ptr {keep : Nat → Prop} {c : OState} {s : State} {y : Nat}
    (hw : OwnWF keep c s) (hy : y ∈ c.owned ∨ y ∈ c.borrow) :
    s.env y < s.heap.next := by
  rcases hy with h | h
  · exact hw.owned_lt_next y h
  · exact hw.borrow_lt_next y h

theorem evalCArgs_ptr_inj {keepC : Nat → Prop} {c : OState}
    {ps : List Param} {args : List CArg} {vals : List Nat} {s s1 : State}
    (hnd : (ptrArgVarsC ps args).Nodup) (hok : CArgsOk c ps args)
    (hv : evalCArgs args s = some (vals, s1)) (hw : OwnWF keepC c s)
    {i j : Nat} {p q : Param} (hij : i ≠ j)
    (hp : ps[i]? = some p) (hq : ps[j]? = some q)
    (hpm : p.mode = .ownedPtr ∨ p.mode = .borrowPtr)
    (hqm : q.mode = .ownedPtr ∨ q.mode = .borrowPtr) :
    vals[i]? ≠ vals[j]? := by
  have hlen : args.length = ps.length := CArgsOk_length hok
  have hi : i < args.length := by
    have := getElem?_lt_length ps i p hp
    omega
  have hj : j < args.length := by
    have := getElem?_lt_length ps j q hq
    omega
  obtain ⟨a, ha⟩ := getElem?_some_of_lt_length args i hi
  obtain ⟨b, hb⟩ := getElem?_some_of_lt_length args j hj
  have hoka := CArgsOk_get i p a hok hp ha
  have hokb := CArgsOk_get j q b hok hq hb
  intro heq
  cases a with
  | var y =>
      have hy : y ∈ c.owned ∨ y ∈ c.borrow := CArgOk_ptr_var hoka hpm
      have hvi := evalCArgs_get?_var hv i y ha
      cases b with
      | var z =>
          have hz : z ∈ c.owned ∨ z ∈ c.borrow := CArgOk_ptr_var hokb hqm
          have hvj := evalCArgs_get?_var hv j z hb
          rw [hvi, hvj] at heq
          have hEq : s.env y = s.env z := Option.some.inj heq
          by_cases hyz : y = z
          · subst z
            by_cases hlt : i < j
            · exact ptrArgVarsC_pos_inj ps args hnd i j p q (.var y) (.var y) y hlt hp hq
                ha hb hpm hqm rfl rfl
            · have hgt : j < i := by omega
              exact ptrArgVarsC_pos_inj ps args hnd j i q p (.var y) (.var y) y hgt hq hp
                hb ha hqm hpm rfl rfl
          · exact hyz (hw.inj_all y z hy hz hEq)
      | alloc k =>
          have hk : 0 < k := CArgOk_ptr_alloc hokb hqm
          obtain ⟨vj, hvj, _, _, hge⟩ := evalCArgs_get?_alloc hv hw.heap_lt_next j k hb
          rw [hvi, hvj] at heq
          have hEq : s.env y = vj := Option.some.inj heq
          have hlt : s.env y < s.heap.next := env_lt_next_of_ptr hw hy
          omega
  | alloc k =>
      have hk : 0 < k := CArgOk_ptr_alloc hoka hpm
      obtain ⟨vi, hvi, _, _, hgei⟩ := evalCArgs_get?_alloc hv hw.heap_lt_next i k ha
      cases b with
      | var z =>
          have hz : z ∈ c.owned ∨ z ∈ c.borrow := CArgOk_ptr_var hokb hqm
          have hvj := evalCArgs_get?_var hv j z hb
          rw [hvi, hvj] at heq
          have hEq : vi = s.env z := Option.some.inj heq
          have hlt : s.env z < s.heap.next := env_lt_next_of_ptr hw hz
          omega
      | alloc l =>
          have hl : 0 < l := CArgOk_ptr_alloc hokb hqm
          obtain ⟨vj, hvj, _, _, hgej⟩ := evalCArgs_get?_alloc hv hw.heap_lt_next j l hb
          rw [hvi, hvj] at heq
          have hEq : vi = vj := Option.some.inj heq
          by_cases hlt : i < j
          · have hltv := evalCArgs_alloc_lt_of_lt hv i j k l vi vj hlt ha hb hvi hvj
            omega
          · have hgt : j < i := by omega
            have hltv := evalCArgs_alloc_lt_of_lt hv j i l k vj vi hgt hb ha hvj hvi
            omega

/-! ## 被调函数入口的组件事实 -/

def bindState (ps : List Param) (vals : List Nat) (s1 : State) : State :=
  { s1 with env := bindParams (paramNames ps) vals }

@[simp] theorem bindState_heap (ps : List Param) (vals : List Nat) (s1 : State) :
    (bindState ps vals s1).heap = s1.heap := rfl

@[simp] theorem bindState_env (ps : List Param) (vals : List Nat) (s1 : State) (x : Nat) :
    (bindState ps vals s1).env x = bindParams (paramNames ps) vals x := rfl

theorem bindState_env_param {ps : List Param} {vals : List Nat} {s1 : State} {i : Nat}
    {p : Param} {v : Nat} (hnd : (paramNames ps).Nodup) (hp : ps[i]? = some p)
    (hvi : vals[i]? = some v) : (bindState ps vals s1).env p.name = v := by
  simpa [bindState] using bindParams_param hnd hp hvi

structure CalleeHyp (keepC : Nat → Prop) (c : OState) (ps : List Param) (args : List CArg)
    (vals : List Nat) (s s1 : State) where
  hnd : (paramNames ps).Nodup
  hndp : (ptrArgVarsC ps args).Nodup
  hok : CArgsOk c ps args
  hv : evalCArgs args s = some (vals, s1)
  hw : OwnWF keepC c s

theorem CalleeHyp.lenArgs {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    args.length = ps.length := CArgsOk_length H.hok

theorem CalleeHyp.argAt {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1)
    {i : Nat} {p : Param} (hp : ps[i]? = some p) : ∃ a, args[i]? = some a := by
  have hlt := getElem?_lt_length ps i p hp
  have hlen := H.lenArgs
  exact getElem?_some_of_lt_length args i (by omega)

theorem CalleeHyp.valAt {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1)
    {i : Nat} (hi : i < ps.length) : ∃ v, vals[i]? = some v := by
  have h1 := evalCArgs_length H.hv
  have h2 := H.lenArgs
  exact getElem?_some_of_lt_length vals i (by omega)

/-- 指针形参对应的实参地址存活且容量为正（入口堆中）。 -/
theorem CalleeHyp.ptr_val_alive {keepC c ps args vals s s1}
    (H : CalleeHyp keepC c ps args vals s s1) {i : Nat} {p : Param} {v : Nat}
    (hp : ps[i]? = some p) (hvi : vals[i]? = some v)
    (hpm : p.mode = .ownedPtr ∨ p.mode = .borrowPtr) :
    ∃ n, s1.heap.size v = some n ∧ 0 < n := by
  obtain ⟨a, ha⟩ := H.argAt hp
  have hoki := CArgsOk_get i p a H.hok hp ha
  cases a with
  | var y =>
      have hy : y ∈ c.owned ∨ y ∈ c.borrow := CArgOk_ptr_var hoki hpm
      have hvar := evalCArgs_get?_var H.hv i y ha
      have hv_eq : v = s.env y := by
        have : some v = some (s.env y) := by rw [← hvi]; exact hvar
        exact Option.some.inj this
      rcases hy with ho | hb
      · obtain ⟨n, hn, hpos⟩ := H.hw.owned_alloc y ho
        refine ⟨n, ?_, hpos⟩
        rw [hv_eq]
        simpa [bindState] using evalCArgs_old_size H.hv H.hw.heap_lt_next (s.env y) n hn
      · obtain ⟨n, hn, hpos⟩ := H.hw.borrow_alloc y hb
        refine ⟨n, ?_, hpos⟩
        rw [hv_eq]
        simpa [bindState] using evalCArgs_old_size H.hv H.hw.heap_lt_next (s.env y) n hn
  | alloc k =>
      have hk : 0 < k := CArgOk_ptr_alloc hoki hpm
      obtain ⟨vf, hvi2, hsz, _, _⟩ := evalCArgs_get?_alloc H.hv H.hw.heap_lt_next i k ha
      have hv_eq : v = vf := by
        have : some v = some vf := by rw [← hvi]; exact hvi2
        exact Option.some.inj this
      refine ⟨k, ?_, hk⟩
      rw [hv_eq]
      simpa [bindState] using hsz

/-- 指针形参对应的实参地址 `< heap.next`（入口堆中）。 -/
theorem CalleeHyp.ptr_val_lt_next {keepC c ps args vals s s1}
    (H : CalleeHyp keepC c ps args vals s s1) {i : Nat} {p : Param} {v : Nat}
    (hp : ps[i]? = some p) (hvi : vals[i]? = some v)
    (hpm : p.mode = .ownedPtr ∨ p.mode = .borrowPtr) :
    v < s1.heap.next := by
  obtain ⟨a, ha⟩ := H.argAt hp
  have hoki := CArgsOk_get i p a H.hok hp ha
  cases a with
  | var y =>
      have hy : y ∈ c.owned ∨ y ∈ c.borrow := CArgOk_ptr_var hoki hpm
      have hvar := evalCArgs_get?_var H.hv i y ha
      have hv_eq : v = s.env y := by
        have : some v = some (s.env y) := by rw [← hvi]; exact hvar
        exact Option.some.inj this
      rw [hv_eq]
      have hlt := env_lt_next_of_ptr H.hw hy
      have hge := evalCArgs_next_ge H.hv
      omega
  | alloc k =>
      have hk : 0 < k := CArgOk_ptr_alloc hoki hpm
      obtain ⟨vf, hvi2, hsz, _, _⟩ := evalCArgs_get?_alloc H.hv H.hw.heap_lt_next i k ha
      have hv_eq : v = vf := by
        have : some v = some vf := by rw [← hvi]; exact hvi2
        exact Option.some.inj this
      rw [hv_eq]
      exact evalCArgs_heap_lt_next H.hv H.hw.heap_lt_next vf k hsz

theorem ceOwnedNodup {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    (entryState ps).owned.Nodup := ownedParams_nodup H.hnd

theorem ceBorrowNodup {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    (entryState ps).borrow.Nodup := borrowParams_nodup H.hnd

theorem ceScalNodup {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    (entryState ps).scal.Nodup := scalarParams_nodup H.hnd

theorem ceOwnedNotBorrow {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).owned → x ∉ (entryState ps).borrow := by
  intro x hx hb
  exact owned_borrow_disjoint H.hnd hx hb

theorem ceOwnedNotScal {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).owned → x ∉ (entryState ps).scal := by
  intro x hx hs
  exact owned_scalar_disjoint H.hnd hx hs

theorem ceBorrowNotScal {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).borrow → x ∉ (entryState ps).scal := by
  intro x hx hs
  exact borrow_scalar_disjoint H.hnd hx hs

theorem ceHeapLtNext {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ a n, (bindState ps vals s1).heap.size a = some n → a < (bindState ps vals s1).heap.next := by
  intro a n hn
  exact evalCArgs_heap_lt_next H.hv H.hw.heap_lt_next a n (by simpa using hn)

theorem ceOwnedAlloc {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).owned →
      ∃ n, (bindState ps vals s1).heap.size ((bindState ps vals s1).env x) = some n ∧ 0 < n := by
  intro x hx
  obtain ⟨i, p, hp, hpm, hpn⟩ := mem_ownedParams_get hx
  obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
  obtain ⟨n, hn, hpos⟩ := H.ptr_val_alive hp hvi (Or.inl hpm)
  have heq : (bindState ps vals s1).env x = v := by
    rw [← hpn]
    exact bindState_env_param H.hnd hp hvi
  refine ⟨n, ?_, hpos⟩
  rw [heq]
  simpa [bindState] using hn

theorem ceBorrowAlloc {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).borrow →
      ∃ n, (bindState ps vals s1).heap.size ((bindState ps vals s1).env x) = some n ∧ 0 < n := by
  intro x hx
  obtain ⟨i, p, hp, hpm, hpn⟩ := mem_borrowParams_get hx
  obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
  obtain ⟨n, hn, hpos⟩ := H.ptr_val_alive hp hvi (Or.inr hpm)
  have heq : (bindState ps vals s1).env x = v := by
    rw [← hpn]
    exact bindState_env_param H.hnd hp hvi
  refine ⟨n, ?_, hpos⟩
  rw [heq]
  simpa [bindState] using hn

theorem ceOwnedLtNext {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).owned → (bindState ps vals s1).env x < (bindState ps vals s1).heap.next := by
  intro x hx
  obtain ⟨i, p, hp, hpm, hpn⟩ := mem_ownedParams_get hx
  obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
  have hlt := H.ptr_val_lt_next hp hvi (Or.inl hpm)
  have heq : (bindState ps vals s1).env x = v := by
    rw [← hpn]
    exact bindState_env_param H.hnd hp hvi
  rw [heq]
  simpa [bindState] using hlt

theorem ceBorrowLtNext {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).borrow → (bindState ps vals s1).env x < (bindState ps vals s1).heap.next := by
  intro x hx
  obtain ⟨i, p, hp, hpm, hpn⟩ := mem_borrowParams_get hx
  obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
  have hlt := H.ptr_val_lt_next hp hvi (Or.inr hpm)
  have heq : (bindState ps vals s1).env x = v := by
    rw [← hpn]
    exact bindState_env_param H.hnd hp hvi
  rw [heq]
  simpa [bindState] using hlt

theorem ceInjAll {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x y, (x ∈ (entryState ps).owned ∨ x ∈ (entryState ps).borrow) →
      (y ∈ (entryState ps).owned ∨ y ∈ (entryState ps).borrow) →
      (bindState ps vals s1).env x = (bindState ps vals s1).env y → x = y := by
  have getPos : ∀ (z : Nat), z ∈ (entryState ps).owned ∨ z ∈ (entryState ps).borrow →
      ∃ (i : Nat) (p : Param) (vz : Nat), ps[i]? = some p ∧
        (p.mode = .ownedPtr ∨ p.mode = .borrowPtr) ∧ vals[i]? = some vz ∧
        (bindState ps vals s1).env z = vz ∧ p.name = z := by
    intro z hz
    rcases hz with hzo | hzb
    · obtain ⟨i, p, hp, hpm, hpn⟩ := mem_ownedParams_get hzo
      obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
      refine ⟨i, p, v, hp, Or.inl hpm, hvi, ?_, hpn⟩
      rw [← hpn]
      exact bindState_env_param H.hnd hp hvi
    · obtain ⟨i, p, hp, hpm, hpn⟩ := mem_borrowParams_get hzb
      obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
      refine ⟨i, p, v, hp, Or.inr hpm, hvi, ?_, hpn⟩
      rw [← hpn]
      exact bindState_env_param H.hnd hp hvi
  intro x y hx hy heq
  obtain ⟨i, p, vx, hpx, hpmx, hvix, henvx, hpnx⟩ := getPos x hx
  obtain ⟨j, q, vy, hpq, hpmq, hvij, henvy, hpnq⟩ := getPos y hy
  by_cases hij : i = j
  · subst j
    have hpq' : p = q := by
      have h1 : some p = some q := by rw [← hpx, ← hpq]
      exact Option.some.inj h1
    rw [← hpnx, hpq', hpnq]
  · have hne := evalCArgs_ptr_inj H.hndp H.hok H.hv H.hw hij hpx hpq hpmx hpmq
    exfalso
    apply hne
    rw [hvix, hvij]
    have hvxy : vx = vy := by rw [← henvx, heq, henvy]
    rw [hvxy]

theorem ceOwnedNotKeep {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).owned →
      ¬ keepExt keepC c ps args s ((bindState ps vals s1).env x) := by
  intro x hx hkeep
  obtain ⟨i, p, hp, hpm, hpn⟩ := mem_ownedParams_get hx
  obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
  have henv : (bindState ps vals s1).env x = v := by
    rw [← hpn]
    exact bindState_env_param H.hnd hp hvi
  obtain ⟨a, ha⟩ := H.argAt hp
  have hoki := CArgsOk_get i p a H.hok hp ha
  have hkeepv : keepExt keepC c ps args s v := by rwa [henv] at hkeep
  unfold keepExt at hkeepv
  have hnkc : ¬ keepC v := by
    cases a with
    | var z =>
        have hz : z ∈ c.owned := by
          unfold CArgOk at hoki
          rw [hpm] at hoki
          exact hoki
        have hvar := evalCArgs_get?_var H.hv i z ha
        have hv_eq : v = s.env z := by
          have : some v = some (s.env z) := by rw [← hvi]; exact hvar
          exact Option.some.inj this
        rw [hv_eq]
        exact H.hw.owned_not_keep z hz
    | alloc k =>
        intro hkc
        have hk : 0 < k := CArgOk_ptr_alloc hoki (Or.inl hpm)
        obtain ⟨vf, hvi2, hsz, _, hge⟩ := evalCArgs_get?_alloc H.hv H.hw.heap_lt_next i k ha
        have hv_eq : v = vf := by
          have : some v = some vf := by rw [← hvi]; exact hvi2
          exact Option.some.inj this
        have hlt := H.hw.keep_lt_next v hkc
        omega
  rcases hkeepv with hkc | ⟨y, hyret, hyenv⟩
  · exact hnkc hkc
  · rcases mem_retainedVars.mp hyret with ⟨hyown, hynotarg⟩ | hybor
    · cases a with
      | var z =>
          have hz : z ∈ c.owned := by
            unfold CArgOk at hoki
            rw [hpm] at hoki
            exact hoki
          have hvar := evalCArgs_get?_var H.hv i z ha
          have hv_eq : v = s.env z := by
            have : some v = some (s.env z) := by rw [← hvi]; exact hvar
            exact Option.some.inj this
          have hEq : s.env y = s.env z := by rw [hyenv, hv_eq]
          have hyz : y = z := H.hw.inj_all y z (Or.inl hyown) (Or.inl hz) hEq
          apply hynotarg
          have hay' : args[i]? = some (.var y) := by rw [hyz]; exact ha
          exact mem_ownedArgVars_forward_pos i p (.var y) y hp hay' rfl hpm
      | alloc k =>
          have hk : 0 < k := CArgOk_ptr_alloc hoki (Or.inl hpm)
          obtain ⟨vf, hvi2, hsz, _, hge⟩ := evalCArgs_get?_alloc H.hv H.hw.heap_lt_next i k ha
          have hv_eq : v = vf := by
            have : some v = some vf := by rw [← hvi]; exact hvi2
            exact Option.some.inj this
          have hlt := H.hw.owned_lt_next y hyown
          omega
    · exact hnkc (by rw [← hyenv]; exact H.hw.borrow_keep y hybor)

theorem ceBorrowKeep {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ x, x ∈ (entryState ps).borrow →
      keepExt keepC c ps args s ((bindState ps vals s1).env x) := by
  intro x hx
  obtain ⟨i, p, hp, hpm, hpn⟩ := mem_borrowParams_get hx
  obtain ⟨v, hvi⟩ := H.valAt (getElem?_lt_length ps i p hp)
  have henv : (bindState ps vals s1).env x = v := by
    rw [← hpn]
    exact bindState_env_param H.hnd hp hvi
  obtain ⟨a, ha⟩ := H.argAt hp
  have hoki := CArgsOk_get i p a H.hok hp ha
  obtain ⟨y, hay', hyunion⟩ := CArgOk_borrow hoki hpm
  have hayi : args[i]? = some (.var y) := by rw [hay'] at ha; exact ha
  have hvar := evalCArgs_get?_var H.hv i y hayi
  have hv_eq : v = s.env y := by
    have : some v = some (s.env y) := by rw [← hvi]; exact hvar
    exact Option.some.inj this
  have hyret : y ∈ retainedVars c ps args := by
    rw [mem_retainedVars]
    rcases hyunion with ho | hb
    · left
      refine ⟨ho, ?_⟩
      intro hyarg
      obtain ⟨j, q, b, hq, hbargs, hby, hqm⟩ := mem_ownedArgVars_forward hyarg
      have hbj : args[j]? = some (.var y) := by rw [hby] at hbargs; exact hbargs
      have hij : i ≠ j := by
        intro he
        subst he
        have hpj : p = q := by
          have h1 : some p = some q := by rw [← hp, ← hq]
          exact Option.some.inj h1
        rw [hpj] at hpm
        rw [hqm] at hpm
        cases hpm
      by_cases hlt : i < j
      · exact ptrArgVarsC_pos_inj ps args H.hndp i j p q (.var y) (.var y) y hlt hp hq
          hayi hbj (Or.inr hpm) (Or.inl hqm) rfl rfl
      · have hgt : j < i := by omega
        exact ptrArgVarsC_pos_inj ps args H.hndp j i q p (.var y) (.var y) y hgt hq hp
          hbj hayi (Or.inl hqm) (Or.inr hpm) rfl rfl
    · right; exact hb
  rw [henv]
  unfold keepExt
  exact Or.inr ⟨y, hyret, hv_eq.symm⟩

theorem ceKeepLtNext {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ a, keepExt keepC c ps args s a → a < (bindState ps vals s1).heap.next := by
  intro a ha
  have hge := evalCArgs_next_ge H.hv
  unfold keepExt at ha
  rcases ha with hkc | ⟨y, hyret, hyenv⟩
  · have hlt := H.hw.keep_lt_next a hkc
    show a < s1.heap.next
    omega
  · rw [← hyenv]
    rcases mem_retainedVars.mp hyret with ⟨ho, _⟩ | hb
    · have hlt := H.hw.owned_lt_next y ho
      show s.env y < s1.heap.next
      omega
    · have hlt := H.hw.borrow_lt_next y hb
      show s.env y < s1.heap.next
      omega

theorem ceHeapCover {keepC c ps args vals s s1} (H : CalleeHyp keepC c ps args vals s s1) :
    ∀ a n, ¬ keepExt keepC c ps args s a → (bindState ps vals s1).heap.size a = some n →
      ∃ x, x ∈ (entryState ps).owned ∧ (bindState ps vals s1).env x = a := by
  intro a n hnk hn
  have hn' : s1.heap.size a = some n := by simpa using hn
  rcases evalCArgs_heap_size H.hv a n hn' with hold | ⟨i, k, v, hargk, hvvi, hva, hkn⟩
  · obtain ⟨y, hyown, hyenv⟩ := H.hw.heap_cover a n
      (fun hc => hnk (by unfold keepExt; exact Or.inl hc)) hold
    have hyarg : y ∈ ownedArgVars ps args := by
      by_cases hnot : y ∈ ownedArgVars ps args
      · exact hnot
      · exfalso
        apply hnk
        unfold keepExt
        exact Or.inr ⟨y, (mem_retainedVars.mpr (Or.inl ⟨hyown, hnot⟩)), hyenv⟩
    obtain ⟨j, q, b, hq, hbargs, hby, hqm⟩ := mem_ownedArgVars_forward hyarg
    obtain ⟨vj, hvj⟩ := H.valAt (getElem?_lt_length ps j q hq)
    have hvar : vals[j]? = some (s.env y) := by
      have hbj : args[j]? = some (.var y) := by rw [hby] at hbargs; exact hbargs
      exact evalCArgs_get?_var H.hv j y hbj
    have hvj_eq : vj = s.env y := by
      have : some vj = some (s.env y) := by rw [← hvj]; exact hvar
      exact Option.some.inj this
    refine ⟨q.name, ?_, ?_⟩
    · show q.name ∈ ownedParams ps
      rw [mem_ownedParams]
      exact ⟨q, List.mem_iff_getElem?.mpr ⟨j, hq⟩, hqm, rfl⟩
    · rw [bindState_env_param H.hnd hq hvj, hvj_eq, hyenv]
  · have hlt_i : i < ps.length := by
      have h1 := getElem?_lt_length args i (.alloc k) hargk
      have h2 := H.lenArgs
      omega
    obtain ⟨p, hp⟩ := getElem?_some_of_lt_length ps i hlt_i
    have hoki := CArgsOk_get i p (.alloc k) H.hok hp hargk
    have hpm : p.mode = .ownedPtr := by
      unfold CArgOk at hoki
      cases hm : p.mode with
      | ownedPtr => rfl
      | borrowPtr => rw [hm] at hoki; exact hoki.elim
      | scalar => rw [hm] at hoki; exact hoki.elim
    obtain ⟨vj, hvj⟩ := H.valAt hlt_i
    have hvj_eq : vj = a := by
      have hv_eq : vj = v := by
        have hh : some vj = some v := by rw [← hvj]; exact hvvi
        exact Option.some.inj hh
      rw [hv_eq, hva]
    refine ⟨p.name, ?_, ?_⟩
    · show p.name ∈ ownedParams ps
      rw [mem_ownedParams]
      exact ⟨p, List.mem_iff_getElem?.mpr ⟨i, hp⟩, hpm, rfl⟩
    · rw [bindState_env_param H.hnd hp hvj, hvj_eq]

theorem calleeEntryO_of_hyp {keepC c ps args vals s s1}
    (H : CalleeHyp keepC c ps args vals s s1) :
    OwnWF (keepExt keepC c ps args s) (entryState ps) (bindState ps vals s1) :=
  { owned_nodup := ceOwnedNodup H
    borrow_nodup := ceBorrowNodup H
    scal_nodup := ceScalNodup H
    owned_not_borrow := ceOwnedNotBorrow H
    owned_not_scal := ceOwnedNotScal H
    borrow_not_scal := ceBorrowNotScal H
    owned_alloc := ceOwnedAlloc H
    borrow_alloc := ceBorrowAlloc H
    inj_all := ceInjAll H
    owned_lt_next := ceOwnedLtNext H
    borrow_lt_next := ceBorrowLtNext H
    heap_lt_next := ceHeapLtNext H
    owned_not_keep := ceOwnedNotKeep H
    borrow_keep := ceBorrowKeep H
    keep_lt_next := ceKeepLtNext H
    heap_cover := ceHeapCover H }

theorem calleeEntryO {keepC c ps args vals s s1}
    (hnd : (paramNames ps).Nodup) (hndp : (ptrArgVarsC ps args).Nodup)
    (hok : CArgsOk c ps args) (hv : evalCArgs args s = some (vals, s1))
    (hw : OwnWF keepC c s) :
    OwnWF (keepExt keepC c ps args s) (entryState ps) (bindState ps vals s1) :=
  calleeEntryO_of_hyp ⟨hnd, hndp, hok, hv, hw⟩

end NsoarVer.CoreOwn
