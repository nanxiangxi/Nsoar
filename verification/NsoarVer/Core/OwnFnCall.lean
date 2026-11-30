import NsoarVer.Core.OwnFnEntry
import NsoarVer.Core.OwnFnCheck
import NsoarVer.Core.OwnFnSoundness

/-!
# B5：跨函数调用的所有权 soundness

- 两个 `OwnWF` 变换：owned 返回值（转移出 `owned`，成为 `keep`）与
  新鲜分配作为 owned 返回值（加入 `keep`）；
- 跨调用恢复：调用方在调用后重新获得 `OwnWF`（保留的 owned/borrow 不变，
  owned 实参被消费，owned 返回交给调用方变量）；
- `BodyOkO` 与 `runBodyO` 的强归纳 soundness；
- `checkModuleO_sound`（不 err）与 `checkModuleO_ret_no_leak`（出口堆空）。
-/

set_option maxHeartbeats 1200000

namespace NsoarVer.CoreOwn

open NsoarVer.Core

/-! ## `OwnWF` 变换：return 指令 -/

/-- owned 返回一个 owned 变量：该变量不再是 owned，其地址成为 `keep` 的一部分
    （所有权交回调用方）。 -/
theorem OwnWF.releaseOwned {keep : Nat → Prop} {c : OState} {s : State}
    (hw : OwnWF keep c s) {x : Nat} (hx : x ∈ c.owned) :
    OwnWF (fun a => keep a ∨ a = s.env x)
      { owned := eraseVar c.owned x, borrow := c.borrow, scal := c.scal } s := by
  have hxne : ∀ y, y ∈ eraseVar c.owned x → y ≠ x := by
    intro y hy; rw [mem_eraseVar] at hy; exact hy.2
  constructor
  · exact nodup_eraseVar hw.owned_nodup
  · exact hw.borrow_nodup
  · exact hw.scal_nodup
  · intro y hy hb
    rw [mem_eraseVar] at hy
    exact hw.owned_not_borrow y hy.1 hb
  · intro y hy hs
    rw [mem_eraseVar] at hy
    exact hw.owned_not_scal y hy.1 hs
  · intro y hy hs
    exact hw.borrow_not_scal y hy hs
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨n, hn, hpos⟩ := hw.owned_alloc y hy.1
    exact ⟨n, hn, hpos⟩
  · intro y hy
    exact hw.borrow_alloc y hy
  · intro y z hy hz heq
    rcases hy with hy | hy <;> rcases hz with hz | hz
    · rw [mem_eraseVar] at hy hz
      exact hw.inj_all y z (Or.inl hy.1) (Or.inl hz.1) heq
    · rw [mem_eraseVar] at hy
      exact hw.inj_all y z (Or.inl hy.1) (Or.inr hz) heq
    · rw [mem_eraseVar] at hz
      exact hw.inj_all y z (Or.inr hy) (Or.inl hz.1) heq
    · exact hw.inj_all y z (Or.inr hy) (Or.inr hz) heq
  · intro y hy
    rw [mem_eraseVar] at hy
    exact hw.owned_lt_next y hy.1
  · intro y hy
    exact hw.borrow_lt_next y hy
  · exact hw.heap_lt_next
  · intro y hy
    rw [mem_eraseVar] at hy
    have hnk := hw.owned_not_keep y hy.1
    have hne : s.env y ≠ s.env x := by
      intro heq
      have : y = x := hw.inj_all y x (Or.inl hy.1) (Or.inl hx) heq
      exact hy.2 this
    intro hk'
    rcases hk' with hk | hav
    · exact hnk hk
    · exact hne hav
  · intro y hy
    exact Or.inl (hw.borrow_keep y hy)
  · intro a hka
    rcases hka with hk | hav
    · exact hw.keep_lt_next a hk
    · rw [hav]; exact hw.owned_lt_next x hx
  · intro a n hnk hn
    obtain ⟨y, hy, hyenv⟩ := hw.heap_cover a n (fun hk => hnk (Or.inl hk)) hn
    have hyne : y ≠ x := by
      intro h; subst h
      exact hnk (Or.inr hyenv.symm)
    exact ⟨y, by rw [mem_eraseVar]; exact ⟨hy, hyne⟩, hyenv⟩

/-- owned 返回一个新鲜分配：返回值不属于 `owned`，其地址成为 `keep` 的一部分。 -/
theorem OwnWF.allocToKeep {keep : Nat → Prop} {c : OState} {s : State}
    (hw : OwnWF keep c s) {k : Nat} (_hk : 0 < k) :
    OwnWF (fun a => keep a ∨ a = s.heap.next) c
      { s with heap := (s.heap.alloc k).2 } := by
  constructor
  · exact hw.owned_nodup
  · exact hw.borrow_nodup
  · exact hw.scal_nodup
  · exact hw.owned_not_borrow
  · exact hw.owned_not_scal
  · exact hw.borrow_not_scal
  · intro y hy
    obtain ⟨n, hn, hpos⟩ := hw.owned_alloc y hy
    have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt (hw.owned_lt_next y hy)
    exact ⟨n, by rw [Heap.alloc_size]; simp [hne, hn], hpos⟩
  · intro y hy
    obtain ⟨n, hn, hpos⟩ := hw.borrow_alloc y hy
    have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt (hw.borrow_lt_next y hy)
    exact ⟨n, by rw [Heap.alloc_size]; simp [hne, hn], hpos⟩
  · intro y z hy hz heq
    exact hw.inj_all y z hy hz heq
  · intro y hy
    have := hw.owned_lt_next y hy
    simp [Heap.alloc_next]; omega
  · intro y hy
    have := hw.borrow_lt_next y hy
    simp [Heap.alloc_next]; omega
  · intro a n hn
    by_cases ha : a = s.heap.next
    · subst ha
      simp [Heap.alloc_next]
    · have hnOld : s.heap.size a = some n := by simpa [Heap.alloc_size, ha] using hn
      have := hw.heap_lt_next a n hnOld
      simp [Heap.alloc_next]; omega
  · intro y hy
    obtain ⟨n, hn, hpos⟩ := hw.owned_alloc y hy
    have hne : s.env y ≠ s.heap.next := Nat.ne_of_lt (hw.owned_lt_next y hy)
    intro hk'
    rcases hk' with hk | hav
    · exact hw.owned_not_keep y hy hk
    · exact hne hav
  · intro y hy
    exact Or.inl (hw.borrow_keep y hy)
  · intro a hka
    rcases hka with hk | hav
    · have := hw.keep_lt_next a hk; simp [Heap.alloc_next]; omega
    · subst hav; simp [Heap.alloc_next]
  · intro a n hnk hn
    by_cases ha : a = s.heap.next
    · subst ha
      exact absurd (Or.inr rfl) hnk
    · have hnOld : s.heap.size a = some n := by simpa [Heap.alloc_size, ha] using hn
      exact hw.heap_cover a n (fun hk => hnk (Or.inl hk)) hnOld

/-! ## 调用方恢复的辅助事实 -/

theorem keepExt_of_mid_owned {keep : Nat → Prop} {c cMid : OState} {ps : List Param}
    {args : List CArg} {s : State} {y : Nat}
    (hoSub : ∀ z, z ∈ cMid.owned → z ∈ c.owned)
    (hCM : ∀ z, z ∈ cMid.owned ↔ z ∈ c.owned ∧ z ∉ ownedArgVars ps args)
    (hy : y ∈ cMid.owned) : keepExt keep c ps args s (s.env y) := by
  have hyc : y ∈ c.owned := hoSub y hy
  have hynot : y ∉ ownedArgVars ps args := ((hCM y).mp hy).2
  exact Or.inr ⟨y, mem_retainedVars.mpr (Or.inl ⟨hyc, hynot⟩), rfl⟩

theorem keepExt_of_mid_borrow {keep : Nat → Prop} {c cMid : OState} {ps : List Param}
    {args : List CArg} {s : State} {y : Nat}
    (hbEq : cMid.borrow = c.borrow) (hw : OwnWF keep c s) (hy : y ∈ cMid.borrow) :
    keepExt keep c ps args s (s.env y) := by
  have hyb : y ∈ c.borrow := by rw [hbEq] at hy; exact hy
  exact Or.inl (hw.borrow_keep y hyb)

theorem midOwned_preserved {keep : Nat → Prop} {c cMid : OState} {ps : List Param}
    {args : List CArg} {s s1 s2 : State} {vals : List Nat} {y : Nat}
    (hw : OwnWF keep c s) (hvals : evalCArgs args s = some (vals, s1))
    (hpres : ∀ a n, keepExt keep c ps args s a → s1.heap.size a = some n →
      s2.heap.size a = some n)
    (hoSub : ∀ z, z ∈ cMid.owned → z ∈ c.owned)
    (hCM : ∀ z, z ∈ cMid.owned ↔ z ∈ c.owned ∧ z ∉ ownedArgVars ps args)
    (hy : y ∈ cMid.owned) :
    ∃ n, s2.heap.size (s.env y) = some n ∧ 0 < n := by
  obtain ⟨n, hn, hpos⟩ := hw.owned_alloc y (hoSub y hy)
  have hn1 := evalCArgs_old_size hvals hw.heap_lt_next (s.env y) n hn
  exact ⟨n, hpres (s.env y) n (keepExt_of_mid_owned hoSub hCM hy) hn1, hpos⟩

theorem midBorrow_preserved {keep : Nat → Prop} {c cMid : OState} {ps : List Param}
    {args : List CArg} {s s1 s2 : State} {vals : List Nat} {y : Nat}
    (hw : OwnWF keep c s) (hvals : evalCArgs args s = some (vals, s1))
    (hpres : ∀ a n, keepExt keep c ps args s a → s1.heap.size a = some n →
      s2.heap.size a = some n)
    (hbEq : cMid.borrow = c.borrow) (hy : y ∈ cMid.borrow) :
    ∃ n, s2.heap.size (s.env y) = some n ∧ 0 < n := by
  have hyb : y ∈ c.borrow := by rw [hbEq] at hy; exact hy
  obtain ⟨n, hn, hpos⟩ := hw.borrow_alloc y hyb
  have hn1 := evalCArgs_old_size hvals hw.heap_lt_next (s.env y) n hn
  exact ⟨n, hpres (s.env y) n (keepExt_of_mid_borrow hbEq hw hy) hn1, hpos⟩

/-! ## 调用方恢复：owned 返回 -/

theorem callerRestoreOwned
    {keep : Nat → Prop} {c cMid cCal' : OState} {ps : List Param} {args : List CArg}
    {vals : List Nat} {s s1 s2 : State} {x v : Nat}
    (hw : OwnWF keep c s) (hx : x ∉ c.owned)
    (hcargs : checkCArgs c ps args = some cMid)
    (hvals : evalCArgs args s = some (vals, s1))
    (hw2 : OwnWF (fun a => keepExt keep c ps args s a ∨ a = v) cCal' s2)
    (hcal : cCal'.owned = [])
    (hpres : ∀ a n, keepExt keep c ps args s a → s1.heap.size a = some n →
      s2.heap.size a = some n)
    (halive : ∃ n, s2.heap.size v = some n ∧ 0 < n ∧ ¬ keepExt keep c ps args s v) :
    OwnWF keep
      { owned := addVar (eraseVar cMid.owned x) x,
        borrow := eraseVar cMid.borrow x,
        scal := eraseVar cMid.scal x }
      { s2 with env := fun y => if y = x then v else s.env y } ∧
    (∀ a n, keep a → s.heap.size a = some n →
      ({ s2 with env := fun y => if y = x then v else s.env y }).heap.size a = some n) := by
  let s3 : State := { s2 with env := fun y => if y = x then v else s.env y }
  obtain ⟨hbEq, hsEq, hoSub⟩ := checkCArgs_substate hcargs
  have hCM := checkCArgs_owned_mem ps args c cMid hcargs
  have hmidnd := checkCArgs_owned_nodup ps args c cMid hcargs hw.owned_nodup
  have hmidbnd : cMid.borrow.Nodup := by rw [hbEq]; exact hw.borrow_nodup
  have hmidSnd : cMid.scal.Nodup := by rw [hsEq]; exact hw.scal_nodup
  have hxmid : x ∉ cMid.owned := fun hm => hx (hoSub x hm)
  have henvx : s3.env x = v := by simp [s3]
  have henvne : ∀ y, y ≠ x → s3.env y = s.env y := by
    intro y hy; simp [s3, hy]
  obtain ⟨nv, hszv, hposv, hnkE⟩ := halive
  have hsub3 : ∀ y, y ∈ addVar (eraseVar cMid.owned x) x ∨
      y ∈ eraseVar cMid.borrow x → y ≠ x → y ∈ cMid.owned ∨ y ∈ cMid.borrow := by
    intro y hy hyx
    rcases hy with hy | hy
    · rw [mem_addVar] at hy
      rcases hy with rfl | he
      · exact absurd rfl hyx
      · rw [mem_eraseVar] at he; exact Or.inl he.1
    · rw [mem_eraseVar] at hy; exact Or.inr hy.1
  have toC : ∀ y, y ∈ cMid.owned ∨ y ∈ cMid.borrow → y ∈ c.owned ∨ y ∈ c.borrow := by
    intro y h
    rcases h with h | h
    · exact Or.inl (hoSub y h)
    · exact Or.inr (by rw [hbEq] at h; exact h)
  refine ⟨?_, ?_⟩
  · refine
      { owned_nodup := nodup_addVar (nodup_eraseVar hmidnd)
        borrow_nodup := nodup_eraseVar hmidbnd
        scal_nodup := nodup_eraseVar hmidSnd
        owned_not_borrow := ?_
        owned_not_scal := ?_
        borrow_not_scal := ?_
        owned_alloc := ?_
        borrow_alloc := ?_
        inj_all := ?_
        owned_lt_next := ?_
        borrow_lt_next := ?_
        heap_lt_next := ?_
        owned_not_keep := ?_
        borrow_keep := ?_
        keep_lt_next := ?_
        heap_cover := ?_ }
    · intro y hy hb
      rw [mem_addVar] at hy
      rw [mem_eraseVar] at hb
      rcases hy with rfl | he
      · exact hb.2 rfl
      · rw [mem_eraseVar] at he
        have hyb : y ∈ c.borrow := by rw [← hbEq]; exact hb.1
        exact hw.owned_not_borrow y (hoSub y he.1) hyb
    · intro y hy hs
      rw [mem_addVar] at hy
      rw [mem_eraseVar] at hs
      rcases hy with rfl | he
      · exact hs.2 rfl
      · rw [mem_eraseVar] at he
        have hys : y ∈ c.scal := by rw [← hsEq]; exact hs.1
        exact hw.owned_not_scal y (hoSub y he.1) hys
    · intro y hy hs
      rw [mem_eraseVar] at hy hs
      have hyb : y ∈ c.borrow := by rw [← hbEq]; exact hy.1
      have hys : y ∈ c.scal := by rw [← hsEq]; exact hs.1
      exact hw.borrow_not_scal y hyb hys
    · intro y hy
      rw [mem_addVar] at hy
      rcases hy with rfl | he
      · exact ⟨nv, by rw [henvx]; exact hszv, hposv⟩
      · rw [mem_eraseVar] at he
        obtain ⟨n, hn, hpos⟩ := midOwned_preserved hw hvals hpres hoSub hCM he.1
        exact ⟨n, by rw [henvne y he.2]; exact hn, hpos⟩
    · intro y hy
      rw [mem_eraseVar] at hy
      obtain ⟨n, hn, hpos⟩ := midBorrow_preserved hw hvals hpres hbEq hy.1
      exact ⟨n, by rw [henvne y hy.2]; exact hn, hpos⟩
    · intro y z hy hz heq
      by_cases hyx : y = x
      · by_cases hzx : z = x
        · rw [hyx, hzx]
        · exfalso
          have hzm : z ∈ cMid.owned ∨ z ∈ cMid.borrow := hsub3 z hz hzx
          have heq' : v = s.env z := by
            have hh : s3.env x = s3.env z := by
              rw [← hyx]; exact heq
            rw [henvx, henvne z hzx] at hh
            exact hh
          rcases hzm with hzo | hzb
          · exact hnkE (by rw [heq']; exact keepExt_of_mid_owned hoSub hCM hzo)
          · exact hnkE (by rw [heq']; exact keepExt_of_mid_borrow hbEq hw hzb)
      · by_cases hzx : z = x
        · exfalso
          have hym : y ∈ cMid.owned ∨ y ∈ cMid.borrow := hsub3 y hy hyx
          have heq' : s.env y = v := by
            have hh : s3.env y = s3.env x := by
              rw [← hzx]; exact heq
            rw [henvne y hyx, henvx] at hh
            exact hh
          rcases hym with hyo | hyb
          · exact hnkE (by rw [← heq']; exact keepExt_of_mid_owned hoSub hCM hyo)
          · exact hnkE (by rw [← heq']; exact keepExt_of_mid_borrow hbEq hw hyb)
        · have heq' : s.env y = s.env z := by
            have hh : s3.env y = s3.env z := heq
            rw [henvne y hyx, henvne z hzx] at hh
            exact hh
          exact hw.inj_all y z (toC y (hsub3 y hy hyx)) (toC z (hsub3 z hz hzx)) heq'
    · intro y hy
      rw [mem_addVar] at hy
      rcases hy with rfl | he
      · rw [henvx]
        exact hw2.heap_lt_next v nv hszv
      · rw [mem_eraseVar] at he
        rw [henvne y he.2]
        exact hw2.keep_lt_next (s.env y)
          (Or.inl (keepExt_of_mid_owned hoSub hCM he.1))
    · intro y hy
      rw [mem_eraseVar] at hy
      rw [henvne y hy.2]
      exact hw2.keep_lt_next (s.env y) (Or.inl (keepExt_of_mid_borrow hbEq hw hy.1))
    · exact hw2.heap_lt_next
    · intro y hy
      rw [mem_addVar] at hy
      rcases hy with rfl | he
      · rw [henvx]; exact fun hk => hnkE (Or.inl hk)
      · rw [mem_eraseVar] at he
        rw [henvne y he.2]
        exact hw.owned_not_keep y (hoSub y he.1)
    · intro y hy
      rw [mem_eraseVar] at hy
      rw [henvne y hy.2]
      exact hw.borrow_keep y (by rw [← hbEq]; exact hy.1)
    · intro a hka
      exact hw2.keep_lt_next a (Or.inl (Or.inl hka))
    · intro a n hnk hn
      have hn2 : s2.heap.size a = some n := by simpa [s3] using hn
      have hkeep' : keepExt keep c ps args s a ∨ a = v := by
        by_cases hb : ∃ y, y ∈ retainedVars c ps args ∧ s.env y = a
        · exact Or.inl (Or.inr hb)
        · by_cases hav : a = v
          · exact Or.inr hav
          · exfalso
            have hnk' : ¬ (keepExt keep c ps args s a ∨ a = v) := by
              rintro (hke | hv)
              · rcases hke with hk | hb'
                · exact hnk hk
                · exact hb hb'
              · exact hav hv
            obtain ⟨y, hy, _⟩ := hw2.heap_cover a n hnk' hn2
            rw [hcal] at hy
            exact List.not_mem_nil hy
      rcases hkeep' with hke | hav
      · rcases hke with hk | hret
        · exact absurd hk hnk
        · rcases hret with ⟨y, hyret, hyenv⟩
          rcases mem_retainedVars.mp hyret with ⟨hyown, hynot⟩ | hybor
          · have hmid : y ∈ cMid.owned := (hCM y).mpr ⟨hyown, hynot⟩
            have hyx : y ≠ x := fun h => hx (h ▸ hoSub y hmid)
            refine ⟨y, ?_, ?_⟩
            · rw [mem_addVar]; exact Or.inr (by rw [mem_eraseVar]; exact ⟨hmid, hyx⟩)
            · rw [henvne y hyx]; exact hyenv
          · exact absurd (by rw [← hyenv]; exact hw.borrow_keep y hybor) hnk
      · subst hav
        exact ⟨x, by rw [mem_addVar]; exact Or.inl rfl, by rw [henvx]⟩
  · intro a n hka hn
    have hke : keepExt keep c ps args s a := Or.inl hka
    have hn1 := evalCArgs_old_size hvals hw.heap_lt_next a n hn
    exact hpres a n hke hn1

/-! ## 调用方恢复：scalar 返回 -/

theorem callerRestoreScalar
    {keep : Nat → Prop} {c cMid cCal' : OState} {ps : List Param} {args : List CArg}
    {vals : List Nat} {s s1 s2 : State} {x v : Nat}
    (hw : OwnWF keep c s) (hx : x ∉ c.owned)
    (hcargs : checkCArgs c ps args = some cMid)
    (hvals : evalCArgs args s = some (vals, s1))
    (hw2 : OwnWF (keepExt keep c ps args s) cCal' s2)
    (hcal : cCal'.owned = [])
    (hpres : ∀ a n, keepExt keep c ps args s a → s1.heap.size a = some n →
      s2.heap.size a = some n) :
    OwnWF keep
      { owned := eraseVar cMid.owned x,
        borrow := eraseVar cMid.borrow x,
        scal := addVar (eraseVar cMid.scal x) x }
      { s2 with env := fun y => if y = x then v else s.env y } ∧
    (∀ a n, keep a → s.heap.size a = some n →
      ({ s2 with env := fun y => if y = x then v else s.env y }).heap.size a = some n) := by
  let s3 : State := { s2 with env := fun y => if y = x then v else s.env y }
  obtain ⟨hbEq, hsEq, hoSub⟩ := checkCArgs_substate hcargs
  have hCM := checkCArgs_owned_mem ps args c cMid hcargs
  have hmidnd := checkCArgs_owned_nodup ps args c cMid hcargs hw.owned_nodup
  have hmidbnd : cMid.borrow.Nodup := by rw [hbEq]; exact hw.borrow_nodup
  have hmidSnd : cMid.scal.Nodup := by rw [hsEq]; exact hw.scal_nodup
  have henvne : ∀ y, y ≠ x → s3.env y = s.env y := by
    intro y hy; simp [s3, hy]
  have hsub3 : ∀ y, y ∈ eraseVar cMid.owned x ∨ y ∈ eraseVar cMid.borrow x →
      y ∈ cMid.owned ∨ y ∈ cMid.borrow := by
    intro y hy
    rcases hy with h | h
    · rw [mem_eraseVar] at h; exact Or.inl h.1
    · rw [mem_eraseVar] at h; exact Or.inr h.1
  have toC : ∀ y, y ∈ cMid.owned ∨ y ∈ cMid.borrow → y ∈ c.owned ∨ y ∈ c.borrow := by
    intro y h
    rcases h with h | h
    · exact Or.inl (hoSub y h)
    · exact Or.inr (by rw [hbEq] at h; exact h)
  refine ⟨?_, ?_⟩
  · refine
      { owned_nodup := nodup_eraseVar hmidnd
        borrow_nodup := nodup_eraseVar hmidbnd
        scal_nodup := nodup_addVar (nodup_eraseVar hmidSnd)
        owned_not_borrow := ?_
        owned_not_scal := ?_
        borrow_not_scal := ?_
        owned_alloc := ?_
        borrow_alloc := ?_
        inj_all := ?_
        owned_lt_next := ?_
        borrow_lt_next := ?_
        heap_lt_next := ?_
        owned_not_keep := ?_
        borrow_keep := ?_
        keep_lt_next := ?_
        heap_cover := ?_ }
    · intro y hy hb
      rw [mem_eraseVar] at hy hb
      have hyb : y ∈ c.borrow := by rw [← hbEq]; exact hb.1
      exact hw.owned_not_borrow y (hoSub y hy.1) hyb
    · intro y hy hs
      rw [mem_eraseVar] at hy
      rw [mem_addVar] at hs
      rcases hs with rfl | hs
      · exact hy.2 rfl
      · rw [mem_eraseVar] at hs
        have hys : y ∈ c.scal := by rw [← hsEq]; exact hs.1
        exact hw.owned_not_scal y (hoSub y hy.1) hys
    · intro y hy hs
      rw [mem_eraseVar] at hy
      rw [mem_addVar] at hs
      rcases hs with rfl | hs
      · exact hy.2 rfl
      · rw [mem_eraseVar] at hs
        have hyb : y ∈ c.borrow := by rw [← hbEq]; exact hy.1
        have hys : y ∈ c.scal := by rw [← hsEq]; exact hs.1
        exact hw.borrow_not_scal y hyb hys
    · intro y hy
      rw [mem_eraseVar] at hy
      obtain ⟨n, hn, hpos⟩ := midOwned_preserved hw hvals hpres hoSub hCM hy.1
      exact ⟨n, by rw [henvne y hy.2]; exact hn, hpos⟩
    · intro y hy
      rw [mem_eraseVar] at hy
      obtain ⟨n, hn, hpos⟩ := midBorrow_preserved hw hvals hpres hbEq hy.1
      exact ⟨n, by rw [henvne y hy.2]; exact hn, hpos⟩
    · intro y z hy hz heq
      have hyne : y ≠ x := by
        rcases hy with h | h
        · rw [mem_eraseVar] at h; exact h.2
        · rw [mem_eraseVar] at h; exact h.2
      have hzne : z ≠ x := by
        rcases hz with h | h
        · rw [mem_eraseVar] at h; exact h.2
        · rw [mem_eraseVar] at h; exact h.2
      have hh : s3.env y = s3.env z := heq
      rw [henvne y hyne, henvne z hzne] at hh
      exact hw.inj_all y z (toC y (hsub3 y hy)) (toC z (hsub3 z hz)) hh
    · intro y hy
      rw [mem_eraseVar] at hy
      rw [henvne y hy.2]
      exact hw2.keep_lt_next (s.env y) (keepExt_of_mid_owned hoSub hCM hy.1)
    · intro y hy
      rw [mem_eraseVar] at hy
      rw [henvne y hy.2]
      exact hw2.keep_lt_next (s.env y) (keepExt_of_mid_borrow hbEq hw hy.1)
    · exact hw2.heap_lt_next
    · intro y hy
      rw [mem_eraseVar] at hy
      rw [henvne y hy.2]
      exact hw.owned_not_keep y (hoSub y hy.1)
    · intro y hy
      rw [mem_eraseVar] at hy
      rw [henvne y hy.2]
      exact hw.borrow_keep y (by rw [← hbEq]; exact hy.1)
    · intro a hka
      exact hw2.keep_lt_next a (Or.inl hka)
    · intro a n hnk hn
      have hn2 : s2.heap.size a = some n := by simpa [s3] using hn
      have hkeepE : keepExt keep c ps args s a := by
        by_cases hb : ∃ y, y ∈ retainedVars c ps args ∧ s.env y = a
        · exact Or.inr hb
        · exfalso
          have hnk' : ¬ keepExt keep c ps args s a := by
            rintro (hk | hb')
            · exact hnk hk
            · exact hb hb'
          obtain ⟨y, hy, _⟩ := hw2.heap_cover a n hnk' hn2
          rw [hcal] at hy
          exact List.not_mem_nil hy
      rcases hkeepE with hk | hret
      · exact absurd hk hnk
      · rcases hret with ⟨y, hyret, hyenv⟩
        rcases mem_retainedVars.mp hyret with ⟨hyown, hynot⟩ | hybor
        · have hmid : y ∈ cMid.owned := (hCM y).mpr ⟨hyown, hynot⟩
          have hyx : y ≠ x := fun h => hx (h ▸ hoSub y hmid)
          refine ⟨y, ?_, ?_⟩
          · rw [mem_eraseVar]; exact ⟨hmid, hyx⟩
          · rw [henvne y hyx]; exact hyenv
        · have := hw.borrow_keep y hybor
          rw [hyenv] at this
          exact absurd this hnk
  · intro a n hka hn
    have hke : keepExt keep c ps args s a := Or.inl hka
    have hn1 := evalCArgs_old_size hvals hw.heap_lt_next a n hn
    exact hpres a n hke hn1

/-! ## 函数体大步语义的 soundness -/

theorem evalCArgs_total : ∀ (args : List CArg) (s : State),
    ∃ vals s1, evalCArgs args s = some (vals, s1) := by
  intro args
  induction args with
  | nil => intro s; exact ⟨[], s, rfl⟩
  | cons a as ih =>
      intro s
      cases a with
      | var y =>
          obtain ⟨vs, s1, h⟩ := ih s
          exact ⟨s.env y :: vs, s1, by simp [evalCArgs, evalCArg, h]⟩
      | alloc k =>
          obtain ⟨vs, s1, h⟩ := ih { s with heap := (s.heap.alloc k).2 }
          exact ⟨(s.heap.alloc k).1 :: vs, s1, by simp [evalCArgs, evalCArg, h]⟩

/-- 函数体运行结果的安全性。 -/
def BodyOkO (gas : Nat) (m : OModule) (keep : Nat → Prop) (rm : RMode) (c' : OState)
    (s : State) (prog : List OInstr) : Prop :=
  runBodyO gas m s prog ≠ .err ∧
    ∀ v s', runBodyO gas m s prog = .ret v s' →
      OwnWF (retKeep rm keep v) c' s' ∧
      (∀ a n, keep a → s.heap.size a = some n → s'.heap.size a = some n) ∧
      (match rm with
       | .ownedPtr => ∃ n, s'.heap.size v = some n ∧ 0 < n ∧ ¬ keep v
       | .scalar => True)

theorem runBodyO_safe_aux (gas : Nat)
    (ihGas : ∀ gas' : Nat, gas' < gas → ∀ (m : OModule), checkModuleO m = true →
      ∀ (keep : Nat → Prop) (rm : RMode) (c : OState) (s : State)
        (prog : List OInstr) (c' : OState),
        checkFBodyO m rm c prog = some c' → OwnWF keep c s →
        BodyOkO gas' m keep rm c' s prog) :
    ∀ (m : OModule), checkModuleO m = true →
    ∀ (n : Nat) (keep : Nat → Prop) (rm : RMode) (c : OState) (s : State)
      (prog : List OInstr) (c' : OState),
      sizeOf prog ≤ n → checkFBodyO m rm c prog = some c' → OwnWF keep c s →
      BodyOkO gas m keep rm c' s prog := by
  intro m hmod n
  have hfuns : ∀ fn ∈ m.funs, checkFunO m fn = true := (checkModuleO_spec hmod).1
  induction n using Nat.strongRecOn with
  | _ n ih =>
    intro keep rm c s prog c' hsize hc hw
    cases prog with
    | nil => simp [checkFBodyO] at hc
    | cons instr rest =>
      cases instr with
      | ret e =>
        cases rest with
        | nil =>
          rw [checkFBodyO_ret_single] at hc
          simp only [checkOInstr] at hc
          cases rm with
          | scalar =>
            simp only [checkRetO] at hc
            by_cases hty : checkExprO c e = some .i64
            · rw [if_pos hty] at hc
              have hcc : c = c' := by
                have := hc; simp only [Option.some.injEq] at this; exact this
              subst hcc
              obtain ⟨v, hv⟩ := checkExprO_eval hty hw
              have hrun : runBodyO gas m s [.ret e] = .ret v s := by simp [runBodyO, hv]
              refine ⟨?_, ?_⟩
              · rw [hrun]; simp
              · intro v' s' heq; rw [hrun] at heq; cases heq
                refine ⟨?_, ?_, trivial⟩
                · simpa using hw
                · intro a nn _ hn; exact hn
            · rw [if_neg hty] at hc; simp at hc
          | ownedPtr =>
            cases e with
            | var x =>
              rw [checkRetO_ownedPtr_var] at hc
              by_cases hx : has c.owned x
              · rw [if_pos hx] at hc
                have hxmem : x ∈ c.owned := has_eq_true.mp hx
                have hcc : c' = { owned := eraseVar c.owned x, borrow := c.borrow,
                                   scal := c.scal } := by
                  have := hc; simp only [Option.some.injEq] at this; exact this.symm
                have hrun : runBodyO gas m s [.ret (.var x)] = .ret (s.env x) s := by
                  simp [runBodyO, eval]
                refine ⟨?_, ?_⟩
                · rw [hrun]; simp
                · intro v' s' heq; rw [hrun] at heq; cases heq
                  refine ⟨?_, ?_, ?_⟩
                  · rw [hcc]; simpa [retKeep] using OwnWF.releaseOwned hw hxmem
                  · intro a nn _ hn; exact hn
                  · obtain ⟨nn, hn, hpos⟩ := hw.owned_alloc x hxmem
                    exact ⟨nn, hn, hpos, hw.owned_not_keep x hxmem⟩
              · rw [if_neg hx] at hc; simp at hc
            | alloc n =>
              rw [checkRetO_ownedPtr_alloc] at hc
              by_cases hcnd : checkExprO c n = some .i64 && positiveConst n
              · rw [if_pos hcnd] at hc
                have hcc : c' = c := by
                  have := hc; simp only [Option.some.injEq] at this; exact this.symm
                have hp : positiveConst n = true := by
                  simp only [Bool.and_eq_true, decide_eq_true_eq] at hcnd; exact hcnd.2
                obtain ⟨k, hk, heval⟩ := positiveConst_eval hp s
                have hrun : runBodyO gas m s [.ret (.alloc n)] =
                    .ret (s.heap.alloc k).1 { s with heap := (s.heap.alloc k).2 } := by
                  simp [runBodyO, eval, heval]
                refine ⟨?_, ?_⟩
                · rw [hrun]; simp
                · intro v' s' heq; rw [hrun] at heq; cases heq
                  refine ⟨?_, ?_, ?_⟩
                  · rw [hcc]
                    have hv : (s.heap.alloc k).1 = s.heap.next := rfl
                    rw [hv]
                    exact OwnWF.allocToKeep hw hk
                  · intro a nn hka hn
                    have hne : a ≠ s.heap.next := Nat.ne_of_lt (hw.keep_lt_next a hka)
                    simp [Heap.alloc_size, hne, hn]
                  · have hv : (s.heap.alloc k).1 = s.heap.next := rfl
                    refine ⟨k, ?_, hk, ?_⟩
                    · rw [hv]; simp [Heap.alloc_size]
                    · rw [hv]; intro hk'
                      exact Nat.lt_irrefl _ (hw.keep_lt_next _ hk')
              · rw [if_neg hcnd] at hc; simp at hc
            | const k => simp [checkRetO] at hc
            | add a b => simp [checkRetO] at hc
            | load p => simp [checkRetO] at hc
        | cons j rest' =>
          rw [checkFBodyO_ret_cons] at hc
          simp at hc
      | base i =>
        rw [checkFBodyO_cons_base] at hc
        cases hci : checkInstrO c i with
        | none => rw [hci] at hc; simp at hc
        | some c1 =>
          simp only [hci] at hc
          have hrestSize : sizeOf rest < n := by
            have : sizeOf rest < sizeOf (OInstr.base i :: rest) := by simp +arith
            omega
          cases hexec : exec gas s i with
          | ok s1 =>
            have hsafe := exec_safeO keep gas c s i c1 hci hw
            rw [hexec] at hsafe
            obtain ⟨hw1, hpres1⟩ := hsafe
            have hbody := ih (sizeOf rest) hrestSize keep rm c1 s1 rest c'
              (Nat.le_refl _) hc hw1
            have hrun : runBodyO gas m s (.base i :: rest) = runBodyO gas m s1 rest := by
              simp [runBodyO, hexec]
            refine ⟨?_, ?_⟩
            · rw [hrun]; exact hbody.1
            · intro v' s' heq; rw [hrun] at heq
              obtain ⟨hwf, hpresR, haliveR⟩ := hbody.2 v' s' heq
              exact ⟨hwf, fun a nn hka hn => hpresR a nn hka (hpres1 a nn hka hn), haliveR⟩
          | err =>
            exfalso
            have hsafe := exec_safeO keep gas c s i c1 hci hw
            rw [hexec] at hsafe
            exact hsafe
          | timeout =>
            have hrun : runBodyO gas m s (.base i :: rest) = .timeout := by
              simp [runBodyO, hexec]
            refine ⟨?_, ?_⟩
            · rw [hrun]; simp
            · intro v' s' heq; rw [hrun] at heq; simp at heq
      | call f args x =>
        rw [checkFBodyO_cons_call] at hc
        cases hci : checkCallO m c f args x with
        | none => rw [hci] at hc; simp at hc
        | some cNew =>
          simp only [hci] at hc
          obtain ⟨hx, fn, hlook, hlen, hndT, cMid, hcargs, hceq⟩ := checkCallO_spec hci
          have hfn : checkFunO m fn = true := hfuns fn (lookupFunO_mem hlook)
          obtain ⟨hnd, cCal', hcCal, hcalOwned⟩ := checkFunO_spec hfn
          have hrestSize : sizeOf rest < n := by
            have : sizeOf rest < sizeOf (OInstr.call f args x :: rest) := by simp +arith
            omega
          by_cases hg0 : gas = 0
          · have hrun : runBodyO gas m s (.call f args x :: rest) = .timeout := by
              simp [runBodyO, hg0]
            refine ⟨?_, ?_⟩
            · rw [hrun]; simp
            · intro v' s' heq; rw [hrun] at heq; simp at heq
          · obtain ⟨vals, s1, hvals⟩ := evalCArgs_total args s
            have hok : CArgsOk c fn.params args := checkCArgs_ok hcargs
            have hndp : (ptrArgVarsC fn.params args).Nodup :=
              (NsoarVer.CoreFn.nodupB_eq_true).mp hndT
            have hvalLen : vals.length = fn.params.length := by
              rw [evalCArgs_length hvals, hlen]
            let keepE : Nat → Prop := keepExt keep c fn.params args s
            let sc : State :=
              { s1 with env := NsoarVer.CoreFn.bindParams (paramNames fn.params) vals }
            have hwEntry : OwnWF keepE (entryState fn.params) sc := by
              have := calleeEntryO (keepC := keep) (c := c) (ps := fn.params) (args := args)
                (vals := vals) (s := s) (s1 := s1) hnd hndp hok hvals hw
              simpa [keepE, sc, bindState] using this
            have hcalSafe := ihGas (gas - 1) (by omega) m hmod keepE fn.retMode
              (entryState fn.params) sc fn.body cCal' hcCal hwEntry
            cases hcr : runBodyO (gas - 1) m sc fn.body with
            | err => exact absurd hcr hcalSafe.1
            | timeout =>
              have hrun : runBodyO gas m s (.call f args x :: rest) = .timeout := by
                simp [runBodyO, hg0, hvals, hlook, hvalLen, sc, hcr]
              refine ⟨?_, ?_⟩
              · rw [hrun]; simp
              · intro v' s' heq; rw [hrun] at heq; simp at heq
            | ret v s2 =>
              obtain ⟨hw2, hpresRaw, haliveRaw⟩ := hcalSafe.2 v s2 hcr
              have hpres : ∀ a nn, keepE a → s1.heap.size a = some nn →
                  s2.heap.size a = some nn := by
                intro a nn hk hn
                exact hpresRaw a nn hk (by simpa [sc] using hn)
              let s3 : State := { s2 with env := fun y => if y = x then v else s.env y }
              have hrestore : OwnWF keep cNew s3 ∧
                  (∀ a nn, keep a → s.heap.size a = some nn → s3.heap.size a = some nn) := by
                rw [hceq]
                cases hrm : fn.retMode with
                | ownedPtr =>
                  have hw2' : OwnWF (fun a => keepE a ∨ a = v) cCal' s2 := by
                    have := hw2; rw [hrm] at this; simpa [retKeep] using this
                  have hal : ∃ nn, s2.heap.size v = some nn ∧ 0 < nn ∧ ¬ keepE v := by
                    have := haliveRaw; rw [hrm] at this; simpa using this
                  exact callerRestoreOwned (keep := keep) (c := c) (cMid := cMid)
                    (cCal' := cCal') (ps := fn.params) (args := args) (vals := vals)
                    (s := s) (s1 := s1) (s2 := s2) (x := x) (v := v)
                    hw hx hcargs hvals hw2' hcalOwned hpres hal
                | scalar =>
                  have hw2' : OwnWF keepE cCal' s2 := by
                    have := hw2; rw [hrm] at this; simpa [retKeep] using this
                  exact callerRestoreScalar (keep := keep) (c := c) (cMid := cMid)
                    (cCal' := cCal') (ps := fn.params) (args := args) (vals := vals)
                    (s := s) (s1 := s1) (s2 := s2) (x := x) (v := v)
                    hw hx hcargs hvals hw2' hcalOwned hpres
              obtain ⟨hw3, hpresCall⟩ := hrestore
              have hbody := ih (sizeOf rest) hrestSize keep rm cNew s3 rest c'
                (Nat.le_refl _) hc hw3
              have hrun : runBodyO gas m s (.call f args x :: rest) =
                  runBodyO gas m s3 rest := by
                simp [runBodyO, hg0, hvals, hlook, hvalLen, sc, s3, hcr]
              refine ⟨?_, ?_⟩
              · rw [hrun]; exact hbody.1
              · intro v' s' heq; rw [hrun] at heq
                obtain ⟨hwf, hpresR, haliveR⟩ := hbody.2 v' s' heq
                exact ⟨hwf, fun a nn hka hn => hpresR a nn hka (hpresCall a nn hka hn), haliveR⟩

/-- 所有通过检查的函数体在任意燃料下都不 err；正常返回保持 `OwnWF`（出口
    按返回模式扩展 `keep`），并保持原 `keep` 对象的容量。 -/
theorem runBodyO_safe (gas : Nat) :
    ∀ (m : OModule), checkModuleO m = true →
    ∀ (keep : Nat → Prop) (rm : RMode) (c : OState) (s : State)
      (prog : List OInstr) (c' : OState),
      checkFBodyO m rm c prog = some c' → OwnWF keep c s →
      BodyOkO gas m keep rm c' s prog := by
  induction gas using Nat.strongRecOn with
  | _ gas ihGas =>
    intro m hmod keep rm c s prog c' hc hw
    exact runBodyO_safe_aux gas (fun gas' hlt => ihGas gas' hlt) m hmod
      (sizeOf prog) keep rm c s prog c' (Nat.le_refl _) hc hw

/-! ## 模块 soundness -/

theorem checkModuleO_sound {m : OModule} {gas : Nat} (h : checkModuleO m = true) :
    runModuleO gas m ≠ .err := by
  obtain ⟨_, c', hc, _⟩ := checkModuleO_spec h
  have hbody := runBodyO_safe gas m h (fun _ => False) .scalar OState.empty initialStateO m.main c' hc
    (by simpa [initialStateO] using OwnWF.initial)
  intro herr
  cases hrun : runBodyO gas m initialStateO m.main with
  | err => exact hbody.1 hrun
  | ret v s => simp [runModuleO, hrun] at herr
  | timeout => simp [runModuleO, hrun] at herr

/-- 主函数正常返回时：堆为空（无泄漏），且返回值是 `mainResult` 的最终值。 -/
theorem checkModuleO_ret_no_leak {m : OModule} {gas : Nat} (h : checkModuleO m = true)
    {v : Nat} {s : State} (hrun : runModuleO gas m = .ret v s) :
    (∀ a, s.heap.size a = none) ∧ v = s.env m.mainResult := by
  obtain ⟨_, c', hc, hcal⟩ := checkModuleO_spec h
  have hbody := runBodyO_safe gas m h (fun _ => False) .scalar OState.empty initialStateO m.main c' hc
    (by simpa [initialStateO] using OwnWF.initial)
  cases hrunB : runBodyO gas m initialStateO m.main with
  | err => exact absurd hrunB hbody.1
  | timeout => simp [runModuleO, hrunB] at hrun
  | ret v0 s0 =>
    have hrm : runModuleO gas m = .ret (s0.env m.mainResult) s0 := by
      simp [runModuleO, hrunB]
    rw [hrm] at hrun
    cases hrun
    obtain ⟨hw0, _, _⟩ := hbody.2 v0 s hrunB
    have hnk : ∀ a n, s.heap.size a = some n → False := by
      intro a n hn
      obtain ⟨y, hy, _⟩ := hw0.heap_cover a n (fun hf => hf) hn
      rw [hcal] at hy
      exact List.not_mem_nil hy
    refine ⟨fun a => ?_, rfl⟩
    cases hs : s.heap.size a with
    | none => rfl
    | some n => exact absurd hs (hnk a n)

end NsoarVer.CoreOwn
