import NsoarVer.Core.WF
import NsoarVer.Core.Fn

namespace NsoarVer.CoreFn

open NsoarVer.Core

/-- 函数帧的良构关系：当前函数拥有的 live 地址都在 `floor` 之上；
    堆里可以存在调用方的对象（地址 < floor），因此不要求「堆对象恰好等于
    live 集合」。`floor` 在跨调用时取调用前的 `heap.next`。 -/
structure FnWF (floor : Nat) (c : CState) (s : State) : Prop where
  live_nodup : c.live.Nodup
  scal_nodup : c.scal.Nodup
  scal_not_live : ∀ x, x ∈ c.scal → x ∉ c.live
  live_alloc : ∀ x, x ∈ c.live → ∃ n, s.heap.size (s.env x) = some n ∧ 0 < n
  live_inj : ∀ x y, x ∈ c.live → y ∈ c.live → s.env x = s.env y → x = y
  live_ge_floor : ∀ x, x ∈ c.live → floor ≤ s.env x
  live_lt_next : ∀ x, x ∈ c.live → s.env x < s.heap.next
  heap_lt_next : ∀ a n, s.heap.size a = some n → a < s.heap.next
  floor_le_next : floor ≤ s.heap.next
  heap_high_owned : ∀ a n, floor ≤ a → s.heap.size a = some n → ∃ x, x ∈ c.live ∧ s.env x = a

/-- 被调函数入口：live 为空，标量集合为形参/结果；堆沿用调用方。
    `params.Nodup` 由模块检查器保证（M1-A 后续补证明）。 -/
theorem FnWF.calleeEntry {floor : Nat} {s : State} {params : List Nat}
    (hnd : params.Nodup) (hfloor : floor = s.heap.next)
    (hheap : ∀ a n, s.heap.size a = some n → a < s.heap.next) :
    FnWF floor { live := [], scal := params } s := by
  constructor
  · simp
  · exact hnd
  · intro x hx; simp
  · intro x hx; simp at hx
  · intro x y hx hy heq; simp at hx
  · intro x hx; simp at hx
  · intro x hx; simp at hx
  · exact hheap
  · omega
  · intro a n hge hn
    exfalso
    have := hheap a n hn
    omega

/-- 标量赋值：live 不变（x 不存活），只把 x 标为标量。 -/
theorem FnWF.setScalar {floor : Nat} {c : CState} {s : State}
    (hw : FnWF floor c s) {x v : Nat} (hx : x ∉ c.live) :
    FnWF floor
      { live := eraseVar c.live x, scal := addVar (eraseVar c.scal x) x }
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
    obtain ⟨n, hn, hpos⟩ := hw.live_alloc y hy.1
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
  · intro y hy
    rw [mem_eraseVar] at hy
    have hyne : y ≠ x := hy.2
    have heny := State.setVar_env_ne s x v y hyne
    have hg := hw.live_ge_floor y hy.1
    simpa [heny] using hg
  · intro y hy
    rw [mem_eraseVar] at hy
    have hyne : y ≠ x := hy.2
    have heny := State.setVar_env_ne s x v y hyne
    have hl := hw.live_lt_next y hy.1
    simpa [heny] using hl
  · exact hw.heap_lt_next
  · exact hw.floor_le_next
  · intro a n hge hn
    obtain ⟨y, hy, hyenv⟩ := hw.heap_high_owned a n hge hn
    have hyne : y ≠ x := by intro h; subst h; exact hx hy
    refine ⟨y, ?_, ?_⟩
    · rw [mem_eraseVar]; exact ⟨hy, hyne⟩
    · have heny := State.setVar_env_ne s x v y hyne
      simpa [heny] using hyenv

/-- 释放一个 live 指针（地址 ≥ floor）。调用方对象地址 < floor，不受影响。 -/
theorem FnWF.freeVar {floor : Nat} {c : CState} {s : State}
    (hw : FnWF floor c s) {x : Nat} (hx : x ∈ c.live) :
    FnWF floor
      { live := eraseVar c.live x, scal := eraseVar c.scal x }
      { s with heap := s.heap.free (s.env x) } := by
  obtain ⟨n, hn, hpos⟩ := hw.live_alloc x hx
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
    obtain ⟨m, hm, hmpos⟩ := hw.live_alloc y hy.1
    have hne : s.env y ≠ s.env x := by
      intro heq
      have : y = x := hw.live_inj y x hy.1 hx heq
      exact hy.2 this
    refine ⟨m, ?_, hmpos⟩
    simp [Heap.free, hne, hm]
  · intro y z hy hz heq
    rw [mem_eraseVar] at hy hz
    exact hw.live_inj y z hy.1 hz.1 heq
  · intro y hy
    rw [mem_eraseVar] at hy
    exact hw.live_ge_floor y hy.1
  · intro y hy
    rw [mem_eraseVar] at hy
    have hl := hw.live_lt_next y hy.1
    simp [Heap.free]
    exact hl
  · intro a m hm
    have hne : a ≠ s.env x := by
      intro heq
      subst a
      simp [Heap.free, hn] at hm
    have hmOld : s.heap.size a = some m := by
      simpa [Heap.free, hne] using hm
    exact hw.heap_lt_next a m hmOld
  · exact hw.floor_le_next
  · intro a n hge hn
    by_cases ha : a = s.env x
    · subst ha
      simp [Heap.free, hn] at hn
    · have hnOld : s.heap.size a = some n := by simpa [Heap.free, ha] using hn
      obtain ⟨y, hy, hyenv⟩ := hw.heap_high_owned a n hge hnOld
      have hyne : y ≠ x := by intro h; subst h; exact ha hyenv.symm
      refine ⟨y, ?_, hyenv⟩
      rw [mem_eraseVar]; exact ⟨hy, hyne⟩

/-- 写入 live 对象：只改 mem。 -/
theorem FnWF.storeHeap {floor : Nat} {c : CState} {s : State}
    (hw : FnWF floor c s) {a v : Nat} :
    FnWF floor c { s with heap := s.heap.store a v } := by
  constructor
  · exact hw.live_nodup
  · exact hw.scal_nodup
  · exact hw.scal_not_live
  · intro x hx; exact hw.live_alloc x hx
  · intro x y hx hy h; exact hw.live_inj x y hx hy h
  · intro x hx; exact hw.live_ge_floor x hx
  · intro x hx; exact hw.live_lt_next x hx
  · intro b n hn; exact hw.heap_lt_next b n hn
  · exact hw.floor_le_next
  · intro a n hge hn; exact hw.heap_high_owned a n hge hn

/-- 给 x 分配：新地址是 `heap.next`（≥ floor），与调用方对象不重叠。 -/
theorem FnWF.setAlloc {floor : Nat} {c : CState} {s : State}
    (hw : FnWF floor c s) {x k : Nat} (hx : x ∉ c.live) (hk : 0 < k) :
    FnWF floor
      { live := addVar (eraseVar c.live x) x, scal := eraseVar c.scal x }
      { heap := (s.heap.alloc k).2, env := (s.setVar x s.heap.next).env } := by
  let a := s.heap.next
  let env' := (s.setVar x a).env
  have henvx : env' x = a := by simp [env', State.setVar]
  have henvne : ∀ y, y ≠ x → env' y = s.env y := by
    intro y hy; simp [env', State.setVar, hy]
  have hlt : ∀ y, y ∈ c.live → s.env y < a := by
    intro y hy; exact hw.live_lt_next y hy
  show FnWF floor
      { live := addVar (eraseVar c.live x) x, scal := eraseVar c.scal x }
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
      obtain ⟨m, hm, hmpos⟩ := hw.live_alloc y hyOld.1
      have hneq : s.env y ≠ a := by
        intro heq; have := hlt y hyOld.1; omega
      have hyne : y ≠ x := hyOld.2
      refine ⟨m, ?_, hmpos⟩
      simp [env', State.setVar, hyne, Heap.alloc_size, hneq, a, hm]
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
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · simpa [env', State.setVar, a] using hw.floor_le_next
    · rw [mem_eraseVar] at hyOld
      have hyv : env' y = s.env y := henvne y hyOld.2
      simpa [hyv] using hw.live_ge_floor y hyOld.1
  · intro y hy
    rw [mem_addVar] at hy
    rcases hy with rfl | hyOld
    · simp [env', State.setVar, a, Heap.alloc_next]
    · rw [mem_eraseVar] at hyOld
      have hlt' := hlt y hyOld.1
      have hyv : env' y = s.env y := henvne y hyOld.2
      simp [hyv, Heap.alloc_next]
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
  · have h := hw.floor_le_next
    simp [Heap.alloc_next]
    omega
  · intro b n hbge hn
    dsimp only at hn
    by_cases hb : b = a
    · subst hb
      refine ⟨x, ?_, ?_⟩
      · rw [mem_addVar]; exact Or.inl rfl
      · simp [env', State.setVar]
    · have hnOld : s.heap.size b = some n := by simpa [Heap.alloc_size, hb, a] using hn
      obtain ⟨y, hy, hyenv⟩ := hw.heap_high_owned b n hbge hnOld
      have hyne : y ≠ x := by intro h; subst h; exact hx hy
      refine ⟨y, ?_, ?_⟩
      · rw [mem_addVar]; right; rw [mem_eraseVar]; exact ⟨hy, hyne⟩
      · have hyv : env' y = s.env y := henvne y hyne
        simpa [hyv] using hyenv

end NsoarVer.CoreFn
