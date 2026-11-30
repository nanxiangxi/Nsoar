import NsoarVer.Core.WF

namespace NsoarVer.Core

/-! ## WF 在检查器允许的语句下的保持 -/

/-- 标量赋值：不改变 live 集合（x 不存活），只把 x 标为标量。 -/
theorem WF.setScalar {c : CState} {s : State} (hw : WF c s)
    {x v : Nat} (hx : x ∉ c.live) :
    WF { live := eraseVar c.live x, scal := addVar (eraseVar c.scal x) x }
       (s.setVar x v) := by
  have hxErase : x ∉ eraseVar c.live x := not_mem_eraseVar_self
  constructor
  · exact nodup_eraseVar hw.live_nodup
  · exact nodup_addVar (nodup_eraseVar hw.scal_nodup)
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · exact hxErase
    · rw [mem_eraseVar] at hyOld
      intro hyLive
      rw [mem_eraseVar] at hyLive
      exact hw.scal_not_live y hyOld.1 hyLive.1
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨n, hn, hpos⟩ := hw.live_pos y hy.1
    have hyne : y ≠ x := hy.2
    refine ⟨n, ?_, hpos⟩
    have heny := State.setVar_env_ne s x v y hyne
    simpa [heny] using hn
  · intro y z hy hz heq
    rw [mem_eraseVar] at hy hz
    apply hw.live_inj y z hy.1 hz.1
    have hyne : y ≠ x := hy.2
    have hzne : z ≠ x := hz.2
    simpa [State.setVar_env_ne s x v y hyne, State.setVar_env_ne s x v z hzne] using heq
  · intro b
    constructor
    · rintro ⟨y, hy, hyeq⟩
      rw [mem_eraseVar] at hy
      have hyne : y ≠ x := hy.2
      have heny := State.setVar_env_ne s x v y hyne
      obtain ⟨n, hn⟩ := (hw.heap_image b).1 ⟨y, hy.1, by simpa [heny] using hyeq⟩
      exact ⟨n, hn⟩
    · rintro ⟨n, hn⟩
      obtain ⟨y, hy, hyeq⟩ := (hw.heap_image b).2 ⟨n, hn⟩
      have hyne : y ≠ x := by
        intro h; subst h; exact hx hy
      refine ⟨y, ?_, ?_⟩
      · rw [mem_eraseVar]; exact ⟨hy, hyne⟩
      · have heny := State.setVar_env_ne s x v y hyne
        simpa [heny] using hyeq
  · intro y hy
    rw [mem_eraseVar] at hy
    have hyne : y ≠ x := hy.2
    have heny := State.setVar_env_ne s x v y hyne
    have hlt := hw.live_lt_next y hy.1
    simpa [heny] using hlt

theorem WF.freeVar {c : CState} {s : State} (hw : WF c s)
    {x : Nat} (hx : x ∈ c.live) :
    WF { live := eraseVar c.live x, scal := eraseVar c.scal x }
       { s with heap := s.heap.free (s.env x) } := by
  have haPos := hw.live_pos x hx
  obtain ⟨n, hn, hpos⟩ := haPos
  constructor
  · exact nodup_eraseVar hw.live_nodup
  · exact nodup_eraseVar hw.scal_nodup
  · intro y hy
    rw [mem_eraseVar] at hy
    intro hyLive
    rw [mem_eraseVar] at hyLive
    exact hw.scal_not_live y hy.1 hyLive.1
  · intro y hy
    rw [mem_eraseVar] at hy
    obtain ⟨m, hm, hmpos⟩ := hw.live_pos y hy.1
    have hne : s.env y ≠ s.env x := by
      intro heq
      have : y = x := hw.live_inj y x hy.1 hx heq
      exact hy.2 this
    refine ⟨m, ?_, hmpos⟩
    simp [Heap.free, hne, hm]
  · intro y z hy hz heq
    rw [mem_eraseVar] at hy hz
    exact hw.live_inj y z hy.1 hz.1 heq
  · intro a
    constructor
    · rintro ⟨y, hy, rfl⟩
      rw [mem_eraseVar] at hy
      obtain ⟨m, hm, _⟩ := hw.live_pos y hy.1
      have hne : s.env y ≠ s.env x := by
        intro heq
        have : y = x := hw.live_inj y x hy.1 hx heq
        exact hy.2 this
      refine ⟨m, ?_⟩
      simp [Heap.free, hne, hm]
    · rintro ⟨m, hm⟩
      have hneA : a ≠ s.env x := by
        intro heq
        subst a
        simp [Heap.free, hn] at hm
      have hmOld : s.heap.size a = some m := by
        simpa [Heap.free, hneA] using hm
      obtain ⟨y, hy, hyeq⟩ := (hw.heap_image a).2 ⟨m, hmOld⟩
      refine ⟨y, ?_, hyeq⟩
      rw [mem_eraseVar]
      refine ⟨hy, ?_⟩
      intro hyx
      subst hyx
      exact hneA hyeq.symm
  · intro y hy
    rw [mem_eraseVar] at hy
    have hlt := hw.live_lt_next y hy.1
    simp [Heap.free]
    exact hlt

/-- 写入一个存活对象：只改 mem，对象集合/大小/地址不变。 -/
theorem WF.storeHeap {c : CState} {s : State} (hw : WF c s) {a v : Nat} :
    WF c { s with heap := s.heap.store a v } := by
  constructor
  · exact hw.live_nodup
  · exact hw.scal_nodup
  · exact hw.scal_not_live
  · intro x hx
    exact hw.live_pos x hx
  · intro x y hx hy heq
    exact hw.live_inj x y hx hy heq
  · intro b
    exact hw.heap_image b
  · intro x hx
    exact hw.live_lt_next x hx

/-- 给 x 分配一个新对象（x 不存活）。新对象地址是 `s.heap.next`，
    因此与所有现存对象互不相同。 -/
theorem WF.setAlloc {c : CState} {s : State} (hw : WF c s)
    {x k : Nat} (hx : x ∉ c.live) (hk : 0 < k) :
    WF { live := addVar (eraseVar c.live x) x, scal := eraseVar c.scal x }
       { heap := (s.heap.alloc k).2, env := (s.setVar x s.heap.next).env } := by
  let a := s.heap.next
  let env' := (s.setVar x a).env
  have henvx : env' x = a := by simp [env', State.setVar]
  have henvne : ∀ y, y ≠ x → env' y = s.env y := by
    intro y hy; simp [env', State.setVar, hy]
  have hlt : ∀ y, y ∈ c.live → s.env y < a := by
    intro y hy; exact hw.live_lt_next y hy
  have hxErase : x ∉ eraseVar c.live x := not_mem_eraseVar_self
  show WF { live := addVar (eraseVar c.live x) x, scal := eraseVar c.scal x }
       { heap := (s.heap.alloc k).2, env := env' }
  constructor
  · exact nodup_addVar (nodup_eraseVar hw.live_nodup)
  · exact nodup_eraseVar hw.scal_nodup
  · intro y hy
    rw [mem_eraseVar] at hy
    rw [mem_addVar]
    rintro (hyx | hyOld)
    · exact hy.2 hyx
    · rw [mem_eraseVar] at hyOld
      exact hw.scal_not_live y hy.1 hyOld.1
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · refine ⟨k, ?_, hk⟩
      simp [env', State.setVar, Heap.alloc_size, a]
    · rw [mem_eraseVar] at hyOld
      obtain ⟨n, hn, hpos⟩ := hw.live_pos y hyOld.1
      have hneq : s.env y ≠ a := by
        intro heq; have := hlt y hyOld.1; omega
      have hyne : y ≠ x := hyOld.2
      refine ⟨n, ?_, hpos⟩
      simp [env', State.setVar, hyne, Heap.alloc_size, hneq, a, hn]
  · intro y z hy hz heq
    rw [mem_addVar] at hy hz
    rcases hy with rfl | hyOld <;> rcases hz with rfl | hzOld
    · rfl
    · rw [mem_eraseVar] at hzOld
      exfalso
      have hyv : env' y = a := henvx
      have hzv : env' z = s.env z := henvne z hzOld.2
      have hEq : a = s.env z := by simpa [hyv, hzv] using heq
      have := hlt z hzOld.1
      omega
    · rw [mem_eraseVar] at hyOld
      exfalso
      have hyv : env' y = s.env y := henvne y hyOld.2
      have hzv : env' z = a := henvx
      have hEq : s.env y = a := by simpa [hyv, hzv] using heq
      have := hlt y hyOld.1
      omega
    · rw [mem_eraseVar] at hyOld hzOld
      have hyv : env' y = s.env y := henvne y hyOld.2
      have hzv : env' z = s.env z := henvne z hzOld.2
      exact hw.live_inj y z hyOld.1 hzOld.1 (by simpa [hyv, hzv] using heq)
  · intro b
    constructor
    · rintro ⟨y, hy, hyeq⟩
      rw [mem_addVar] at hy
      rcases hy with rfl | hyOld
      · have hb : b = a := by simpa [henvx] using hyeq.symm
        subst hb
        exact ⟨k, by simp [Heap.alloc_size, a]⟩
      · rw [mem_eraseVar] at hyOld
        have hyenv : env' y = s.env y := henvne y hyOld.2
        have hb : b = s.env y := by simpa [hyenv] using hyeq.symm
        subst hb
        obtain ⟨n, hn⟩ := (hw.heap_image (s.env y)).1 ⟨y, hyOld.1, rfl⟩
        have hneq : s.env y ≠ a := by
          intro heq; have := hlt y hyOld.1; omega
        exact ⟨n, by simp [Heap.alloc_size, hneq, a, hn]⟩
    · rintro ⟨n, hn⟩
      by_cases hb : b = a
      · subst hb
        refine ⟨x, ?_, henvx⟩
        rw [mem_addVar]; exact Or.inl rfl
      · have hbNext : b ≠ s.heap.next := by
          intro h; exact hb (by simpa [a] using h)
        have hnOld : s.heap.size b = some n := by
          simpa [Heap.alloc_size, hbNext] using hn
        obtain ⟨y, hy, hyeq⟩ := (hw.heap_image b).2 ⟨n, hnOld⟩
        have hyne : y ≠ x := by
          intro h; subst h; exact hx hy
        refine ⟨y, ?_, ?_⟩
        · rw [mem_addVar]; right; rw [mem_eraseVar]; exact ⟨hy, hyne⟩
        · have hyenv : env' y = s.env y := henvne y hyne
          simpa [hyenv] using hyeq
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · simp [env', State.setVar, a, Heap.alloc_next]
    · rw [mem_eraseVar] at hyOld
      have hlt' := hlt y hyOld.1
      have hyenv : env' y = s.env y := henvne y hyOld.2
      simp [hyenv, Heap.alloc_next]
      omega
end NsoarVer.Core
