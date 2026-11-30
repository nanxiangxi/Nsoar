import NsoarVer.Core.OwnFn
import NsoarVer.Core.WF

/-!
# B5：所有权帧的良构关系与操作保持

`OwnWF keep c s` 描述一个运行帧的所有权不变量：

- `c.owned` 中的变量各持有一个互异的存活对象，且这些对象不属于外层（`keep`）；
- `c.borrow` 中的变量指向外层对象（`keep` 成立），只读；
- 堆中所有不属于 `keep` 的对象都恰好由 `c.owned` 的某个变量持有（无泄漏）；
- 所有存活地址都 `< heap.next`，因此新分配不会与任何存活对象重叠。

`keep` 是「外层/调用方保留地址」谓词。被调函数入口的 `keep` 包含调用方
保留的对象与更外层对象；被调函数不得释放这些地址。
-/

namespace NsoarVer.CoreOwn

open NsoarVer.Core

structure OwnWF (keep : Nat → Prop) (c : OState) (s : State) : Prop where
  owned_nodup : c.owned.Nodup
  borrow_nodup : c.borrow.Nodup
  scal_nodup : c.scal.Nodup
  owned_not_borrow : ∀ x, x ∈ c.owned → x ∉ c.borrow
  owned_not_scal : ∀ x, x ∈ c.owned → x ∉ c.scal
  borrow_not_scal : ∀ x, x ∈ c.borrow → x ∉ c.scal
  owned_alloc : ∀ x, x ∈ c.owned → ∃ n, s.heap.size (s.env x) = some n ∧ 0 < n
  borrow_alloc : ∀ x, x ∈ c.borrow → ∃ n, s.heap.size (s.env x) = some n ∧ 0 < n
  inj_all : ∀ x y, (x ∈ c.owned ∨ x ∈ c.borrow) → (y ∈ c.owned ∨ y ∈ c.borrow) →
      s.env x = s.env y → x = y
  owned_lt_next : ∀ x, x ∈ c.owned → s.env x < s.heap.next
  borrow_lt_next : ∀ x, x ∈ c.borrow → s.env x < s.heap.next
  heap_lt_next : ∀ a n, s.heap.size a = some n → a < s.heap.next
  owned_not_keep : ∀ x, x ∈ c.owned → ¬ keep (s.env x)
  borrow_keep : ∀ x, x ∈ c.borrow → keep (s.env x)
  keep_lt_next : ∀ a, keep a → a < s.heap.next
  heap_cover : ∀ a n, ¬ keep a → s.heap.size a = some n → ∃ x, x ∈ c.owned ∧ s.env x = a

/-! ## 静态类型查询 -/

theorem ty_owned {c : OState} {x : Nat} (h : x ∈ c.owned) : c.ty x = some .ptr := by
  unfold OState.ty
  have hh : has c.owned x = true := has_eq_true.mpr h
  simp [hh]

theorem ty_borrow {c : OState} {x : Nat} (h : x ∈ c.borrow) (hn : x ∉ c.owned) :
    c.ty x = some .ptr := by
  unfold OState.ty
  have ho : has c.owned x = false := has_eq_false.mpr hn
  have hh : has c.borrow x = true := has_eq_true.mpr h
  simp [ho, hh]

theorem ty_scal {c : OState} {x : Nat} (h : x ∈ c.scal) (ho : x ∉ c.owned) (hb : x ∉ c.borrow) :
    c.ty x = some .i64 := by
  unfold OState.ty
  have hof : has c.owned x = false := has_eq_false.mpr ho
  have hbf : has c.borrow x = false := has_eq_false.mpr hb
  have hh : has c.scal x = true := has_eq_true.mpr h
  simp [hof, hbf, hh]

theorem mem_owned_or_borrow_of_ty_ptr {c : OState} {x : Nat} (h : c.ty x = some .ptr) :
    x ∈ c.owned ∨ x ∈ c.borrow := by
  unfold OState.ty at h
  by_cases ho : has c.owned x
  · exact Or.inl (has_eq_true.mp ho)
  · rw [if_neg ho] at h
    by_cases hb : has c.borrow x
    · exact Or.inr (has_eq_true.mp hb)
    · rw [if_neg hb] at h
      simp at h

theorem mem_scal_of_ty_i64 {c : OState} {x : Nat} (h : c.ty x = some .i64) :
    x ∈ c.scal ∧ x ∉ c.owned ∧ x ∉ c.borrow := by
  unfold OState.ty at h
  by_cases ho : has c.owned x
  · rw [if_pos ho] at h; simp at h
  · rw [if_neg ho] at h
    by_cases hb : has c.borrow x
    · rw [if_pos hb] at h; simp at h
    · rw [if_neg hb] at h
      by_cases hs : has c.scal x
      · rw [if_pos hs] at h
        exact ⟨has_eq_true.mp hs, (fun hm => ho (has_eq_true.mpr hm)),
          (fun hm => hb (has_eq_true.mpr hm))⟩
      · rw [if_neg hs] at h; simp at h

/-! ## 表达式的检查器 ⇒ 不分配、不改堆 -/

theorem checkExprO_eval {keep : Nat → Prop} {c : OState} {s : State} {e : Expr} {t : Ty}
    (h : checkExprO c e = some t) (hw : OwnWF keep c s) :
    ∃ v, eval s e = some (v, s) := by
  induction e generalizing t with
  | const n => exact ⟨n, rfl⟩
  | var x => exact ⟨s.env x, rfl⟩
  | add a b iha ihb =>
      simp only [checkExprO] at h
      split at h
      · rename_i hc
        have hc' := hc
        simp only [Bool.and_eq_true, decide_eq_true_eq] at hc'
        obtain ⟨va, hva⟩ := iha hc'.1
        obtain ⟨vb, hvb⟩ := ihb hc'.2
        exact ⟨va + vb, by simp [eval, hva, hvb]⟩
      · simp at h
  | load p ih =>
      simp only [checkExprO] at h
      split at h
      · rename_i hc
        have hp : checkExprO c p = some .ptr := by simpa using hc
        cases p with
        | var x =>
            have hpx : c.ty x = some .ptr := by simpa [checkExprO] using hp
            rcases mem_owned_or_borrow_of_ty_ptr hpx with ho | hb
            · obtain ⟨n, hn, hpos⟩ := hw.owned_alloc x ho
              exact ⟨s.heap.mem (s.env x), by simp [eval, hn, hpos]⟩
            · obtain ⟨n, hn, hpos⟩ := hw.borrow_alloc x hb
              exact ⟨s.heap.mem (s.env x), by simp [eval, hn, hpos]⟩
        | const n => simp [checkExprO] at hp
        | add a b => simp [checkExprO] at hp
        | load q => simp [checkExprO] at hp
        | alloc n => simp [checkExprO] at hp
      · simp at h
  | alloc n ih => simp [checkExprO] at h

/-! ## 操作保持 -/

/-- 标量赋值：x 不是 owned；只是在标量集合中加入 x。 -/
theorem OwnWF.setScalar {keep : Nat → Prop} {c : OState} {s : State}
    (hw : OwnWF keep c s) {x v : Nat} (hx : x ∉ c.owned) :
    OwnWF keep
      { owned := eraseVar c.owned x, borrow := eraseVar c.borrow x,
        scal := addVar (eraseVar c.scal x) x }
      (s.setVar x v) := by
  have hxErase : x ∉ eraseVar c.owned x := not_mem_eraseVar_self
  have henv : ∀ y, y ≠ x → (s.setVar x v).env y = s.env y :=
    fun y hy => State.setVar_env_ne s x v y hy
  constructor
  · exact nodup_eraseVar hw.owned_nodup
  · exact nodup_eraseVar hw.borrow_nodup
  · exact nodup_addVar (nodup_eraseVar hw.scal_nodup)
  · intro y hy hb
    rw [mem_eraseVar] at hy hb
    exact hw.owned_not_borrow y hy.1 hb.1
  · intro y hy hs
    rw [mem_eraseVar] at hy
    rw [mem_addVar] at hs
    rcases hs with rfl | hs
    · exact hy.2 rfl
    · rw [mem_eraseVar] at hs
      exact hw.owned_not_scal y hy.1 hs.1
  · intro y hy hs
    rw [mem_eraseVar] at hy
    rw [mem_addVar] at hs
    rcases hs with rfl | hs
    · exact hy.2 rfl
    · rw [mem_eraseVar] at hs
      exact hw.borrow_not_scal y hy.1 hs.1
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨n, hn, hpos⟩ := hw.owned_alloc y hy.1
    refine ⟨n, ?_, hpos⟩
    simpa [henv y hy.2] using hn
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨n, hn, hpos⟩ := hw.borrow_alloc y hy.1
    refine ⟨n, ?_, hpos⟩
    simpa [henv y hy.2] using hn
  · intro y z hy hz heq
    rcases hy with hy | hy <;> rcases hz with hz | hz
    · rw [mem_eraseVar] at hy hz
      exact hw.inj_all y z (Or.inl hy.1) (Or.inl hz.1)
        (by simpa [henv y hy.2, henv z hz.2] using heq)
    · rw [mem_eraseVar] at hy hz
      exact hw.inj_all y z (Or.inl hy.1) (Or.inr hz.1)
        (by simpa [henv y hy.2, henv z hz.2] using heq)
    · rw [mem_eraseVar] at hy hz
      exact hw.inj_all y z (Or.inr hy.1) (Or.inl hz.1)
        (by simpa [henv y hy.2, henv z hz.2] using heq)
    · rw [mem_eraseVar] at hy hz
      exact hw.inj_all y z (Or.inr hy.1) (Or.inr hz.1)
        (by simpa [henv y hy.2, henv z hz.2] using heq)
  · intro y hy
    rw [mem_eraseVar] at hy
    have hg := hw.owned_lt_next y hy.1
    simpa [henv y hy.2] using hg
  · intro y hy
    rw [mem_eraseVar] at hy
    have hl := hw.borrow_lt_next y hy.1
    simpa [henv y hy.2] using hl
  · exact hw.heap_lt_next
  · intro y hy
    rw [mem_eraseVar] at hy
    have hg := hw.owned_not_keep y hy.1
    simpa [henv y hy.2] using hg
  · intro y hy
    rw [mem_eraseVar] at hy
    have hg := hw.borrow_keep y hy.1
    simpa [henv y hy.2] using hg
  · exact hw.keep_lt_next
  · intro a n hnk hn
    have hnOld : s.heap.size a = some n := by simpa using hn
    obtain ⟨y, hy, hyenv⟩ := hw.heap_cover a n hnk hnOld
    have hyne : y ≠ x := by intro h; subst h; exact hx hy
    refine ⟨y, ?_, ?_⟩
    · rw [mem_eraseVar]; exact ⟨hy, hyne⟩
    · simpa [henv y hyne] using hyenv

/-- 给 x 分配：新的 owned 指针位于 `heap.next`（不属于 keep）。 -/
theorem OwnWF.setAlloc {keep : Nat → Prop} {c : OState} {s : State}
    (hw : OwnWF keep c s) {x k : Nat} (hx : x ∉ c.owned) (hk : 0 < k) :
    OwnWF keep
      { owned := addVar (eraseVar c.owned x) x, borrow := eraseVar c.borrow x,
        scal := eraseVar c.scal x }
      { heap := (s.heap.alloc k).2, env := (s.setVar x s.heap.next).env } := by
  let a := s.heap.next
  let env' := (s.setVar x a).env
  have henvx : env' x = a := by simp [env', State.setVar]
  have henvne : ∀ y, y ≠ x → env' y = s.env y := by
    intro y hy; simp [env', State.setVar, hy]
  have hlt : ∀ y, y ∈ c.owned → s.env y < a := by
    intro y hy; exact hw.owned_lt_next y hy
  show OwnWF keep
      { owned := addVar (eraseVar c.owned x) x, borrow := eraseVar c.borrow x,
        scal := eraseVar c.scal x }
      { heap := (s.heap.alloc k).2, env := env' }
  constructor
  · exact nodup_addVar (nodup_eraseVar hw.owned_nodup)
  · exact nodup_eraseVar hw.borrow_nodup
  · exact nodup_eraseVar hw.scal_nodup
  · intro y hy hb
    rw [mem_addVar] at hy
    rw [mem_eraseVar] at hb
    rcases hy with rfl | hyOld
    · exact hb.2 rfl
    · rw [mem_eraseVar] at hyOld
      exact hw.owned_not_borrow y hyOld.1 hb.1
  · intro y hy hs
    rw [mem_addVar] at hy
    rw [mem_eraseVar] at hs
    rcases hy with rfl | hyOld
    · exact hs.2 rfl
    · rw [mem_eraseVar] at hyOld
      exact hw.owned_not_scal y hyOld.1 hs.1
  · intro y hy hs
    rw [mem_eraseVar] at hy hs
    exact hw.borrow_not_scal y hy.1 hs.1
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · refine ⟨k, ?_, hk⟩
      simp [env', State.setVar, Heap.alloc_size, a]
    · rw [mem_eraseVar] at hyOld
      obtain ⟨m, hm, hmpos⟩ := hw.owned_alloc y hyOld.1
      have hneq : s.env y ≠ a := by
        intro heq; have := hlt y hyOld.1; omega
      refine ⟨m, ?_, hmpos⟩
      simp [env', State.setVar, hyOld.2, Heap.alloc_size, hneq, a, hm]
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨m, hm, hmpos⟩ := hw.borrow_alloc y hy.1
    have hneq : s.env y ≠ a := by
      intro heq; have := hw.borrow_lt_next y hy.1; omega
    refine ⟨m, ?_, hmpos⟩
    simp [env', State.setVar, hy.2, Heap.alloc_size, hneq, a, hm]
  · intro y z hy hz heq
    rcases hy with hy | hy <;> rcases hz with hz | hz
    · -- owned / owned
      rw [mem_addVar] at hy hz
      rcases hy with rfl | hyOld <;> rcases hz with rfl | hzOld
      · rfl
      · rw [mem_eraseVar] at hzOld
        exfalso
        have hzv : env' z = s.env z := henvne z hzOld.2
        have hEq : a = s.env z := by simpa [henvx, hzv] using heq
        have := hlt z hzOld.1
        omega
      · rw [mem_eraseVar] at hyOld
        exfalso
        have hyv : env' y = s.env y := henvne y hyOld.2
        have hEq : s.env y = a := by simpa [hyv, henvx] using heq
        have := hlt y hyOld.1
        omega
      · rw [mem_eraseVar] at hyOld hzOld
        exact hw.inj_all y z (Or.inl hyOld.1) (Or.inl hzOld.1)
          (by simpa [henvne y hyOld.2, henvne z hzOld.2] using heq)
    · -- owned / borrow
      rw [mem_addVar] at hy
      rw [mem_eraseVar] at hz
      rcases hy with rfl | hyOld
      · exfalso
        have hzv : env' z = s.env z := henvne z hz.2
        have hEq : a = s.env z := by simpa [henvx, hzv] using heq
        have := hw.borrow_lt_next z hz.1
        omega
      · rw [mem_eraseVar] at hyOld
        exact hw.inj_all y z (Or.inl hyOld.1) (Or.inr hz.1)
          (by simpa [henvne y hyOld.2, henvne z hz.2] using heq)
    · -- borrow / owned
      rw [mem_eraseVar] at hy
      rw [mem_addVar] at hz
      rcases hz with rfl | hzOld
      · exfalso
        have hyv : env' y = s.env y := henvne y hy.2
        have hEq : s.env y = a := by simpa [hyv, henvx] using heq
        have := hw.borrow_lt_next y hy.1
        omega
      · rw [mem_eraseVar] at hzOld
        exact hw.inj_all y z (Or.inr hy.1) (Or.inl hzOld.1)
          (by simpa [henvne y hy.2, henvne z hzOld.2] using heq)
    · -- borrow / borrow
      rw [mem_eraseVar] at hy hz
      exact hw.inj_all y z (Or.inr hy.1) (Or.inr hz.1)
        (by simpa [henvne y hy.2, henvne z hz.2] using heq)
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · show env' y < (s.heap.alloc k).2.next
      rw [henvx]
      simp [a, Heap.alloc_next]
    · rw [mem_eraseVar] at hyOld
      have hl' : env' y < a := by simpa [henvne y hyOld.2] using hlt y hyOld.1
      show env' y < (s.heap.alloc k).2.next
      rw [Heap.alloc_next]
      omega
  · intro y hy
    rw [mem_eraseVar] at hy
    have hl' : env' y < a := by simpa [henvne y hy.2] using hw.borrow_lt_next y hy.1
    show env' y < (s.heap.alloc k).2.next
    rw [Heap.alloc_next]
    omega
  · intro b n hn
    dsimp only at hn
    by_cases hb : b = a
    · subst hb; simp [a, Heap.alloc_size, Heap.alloc_next]
    · have hnOld : s.heap.size b = some n := by
        simpa [Heap.alloc_size, hb, a] using hn
      have := hw.heap_lt_next b n hnOld
      simp [Heap.alloc_next]
      omega
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · intro hk'
      have hnext : keep a := by simpa [henvx] using hk'
      exact Nat.lt_irrefl a (hw.keep_lt_next a hnext)
    · rw [mem_eraseVar] at hyOld
      have hyv : env' y = s.env y := henvne y hyOld.2
      have hnk := hw.owned_not_keep y hyOld.1
      simpa [hyv] using hnk
  · intro y hy
    rw [mem_eraseVar] at hy
    have hyv : env' y = s.env y := henvne y hy.2
    have hk' := hw.borrow_keep y hy.1
    simpa [hyv] using hk'
  · intro b hkb
    have hlt' := hw.keep_lt_next b hkb
    simp [Heap.alloc_next]
    omega
  · intro b n hnk hn
    dsimp only at hn
    by_cases hb : b = a
    · subst hb
      refine ⟨x, ?_, ?_⟩
      · rw [mem_addVar]; exact Or.inl rfl
      · simp [env', State.setVar]
    · have hnOld : s.heap.size b = some n := by simpa [Heap.alloc_size, hb, a] using hn
      obtain ⟨y, hy, hyenv⟩ := hw.heap_cover b n hnk hnOld
      have hyne : y ≠ x := by intro h; subst h; exact hx hy
      refine ⟨y, ?_, ?_⟩
      · rw [mem_addVar]; right; rw [mem_eraseVar]; exact ⟨hy, hyne⟩
      · have hyv : env' y = s.env y := henvne y hyne
        simpa [hyv] using hyenv

/-- 释放一个 owned 指针：只从 owned 集合移除，并释放其地址。borrow 地址
    由 `inj_all` 保证与之不同，因此不受影响。 -/
theorem OwnWF.freeOwned {keep : Nat → Prop} {c : OState} {s : State}
    (hw : OwnWF keep c s) {x : Nat} (hx : x ∈ c.owned) :
    OwnWF keep
      { owned := eraseVar c.owned x, borrow := c.borrow, scal := eraseVar c.scal x }
      { s with heap := s.heap.free (s.env x) } := by
  obtain ⟨n, hn, hpos⟩ := hw.owned_alloc x hx
  constructor
  · exact nodup_eraseVar hw.owned_nodup
  · exact hw.borrow_nodup
  · exact nodup_eraseVar hw.scal_nodup
  · intro y hy hb
    rw [mem_eraseVar] at hy
    exact hw.owned_not_borrow y hy.1 hb
  · intro y hy hs
    rw [mem_eraseVar] at hy hs
    exact hw.owned_not_scal y hy.1 hs.1
  · intro y hy hs
    rw [mem_eraseVar] at hs
    exact hw.borrow_not_scal y hy hs.1
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨m, hm, hmpos⟩ := hw.owned_alloc y hy.1
    have hne : s.env y ≠ s.env x := by
      intro heq
      have : y = x := hw.inj_all y x (Or.inl hy.1) (Or.inl hx) heq
      exact hy.2 this
    refine ⟨m, ?_, hmpos⟩
    simp [Heap.free_size, hne, hm]
  · intro y hy
    obtain ⟨m, hm, hmpos⟩ := hw.borrow_alloc y hy
    have hne : s.env y ≠ s.env x := by
      intro heq
      have : y = x := hw.inj_all y x (Or.inr hy) (Or.inl hx) heq
      exact hw.owned_not_borrow x hx (this ▸ hy)
    refine ⟨m, ?_, hmpos⟩
    simp [Heap.free_size, hne, hm]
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
  · intro a m hm
    by_cases ha : a = s.env x
    · exfalso
      subst ha
      simp [Heap.free_size, hn] at hm
    · have hmOld : s.heap.size a = some m := by simpa [Heap.free_size, ha] using hm
      exact hw.heap_lt_next a m hmOld
  · intro y hy
    rw [mem_eraseVar] at hy
    exact hw.owned_not_keep y hy.1
  · intro y hy
    exact hw.borrow_keep y hy
  · exact hw.keep_lt_next
  · intro a m hnk hm
    have hne : a ≠ s.env x := by
      intro heq
      subst heq
      simp [Heap.free_size, hn] at hm
    have hmOld : s.heap.size a = some m := by simpa [Heap.free_size, hne] using hm
    obtain ⟨y, hy, hyenv⟩ := hw.heap_cover a m hnk hmOld
    have hyne : y ≠ x := by intro h; subst h; exact hne hyenv.symm
    refine ⟨y, ?_, hyenv⟩
    rw [mem_eraseVar]; exact ⟨hy, hyne⟩

/-- 写堆：只改 mem，所有 size/地址关系不变。 -/
theorem OwnWF.storeHeap {keep : Nat → Prop} {c : OState} {s : State}
    (hw : OwnWF keep c s) {a v : Nat} :
    OwnWF keep c { s with heap := s.heap.store a v } := by
  constructor
  · exact hw.owned_nodup
  · exact hw.borrow_nodup
  · exact hw.scal_nodup
  · exact hw.owned_not_borrow
  · exact hw.owned_not_scal
  · exact hw.borrow_not_scal
  · intro x hx; exact hw.owned_alloc x hx
  · intro x hx; exact hw.borrow_alloc x hx
  · intro x y hx hy h; exact hw.inj_all x y hx hy h
  · intro x hx; exact hw.owned_lt_next x hx
  · intro x hx; exact hw.borrow_lt_next x hx
  · intro b n hn; exact hw.heap_lt_next b n hn
  · intro x hx; exact hw.owned_not_keep x hx
  · intro x hx; exact hw.borrow_keep x hx
  · exact hw.keep_lt_next
  · intro b n hnk hn; exact hw.heap_cover b n hnk hn

/-- 空的初始状态在「无外层对象」的 `keep` 下良构。 -/
theorem OwnWF.initial :
    OwnWF (fun _ => False) OState.empty (NsoarVer.CoreFn.initialState) := by
  constructor <;> simp [OState.empty, NsoarVer.CoreFn.initialState]

end NsoarVer.CoreOwn
