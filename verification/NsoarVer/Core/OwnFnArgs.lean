import NsoarVer.Core.OwnFnWF

/-!
# B5：调用实参求值的性质

本文件证明 `evalCArgs`（从左到右求值实参）的运行时性质，供调用入口
`OwnWF` 的构造使用：

- 不改变环境；
- 不改变已有对象的容量（只可能在 `heap.next` 处新增）；
- `heap.next` 单调不减；
- 存活地址仍 `< heap.next`；
- 按位置的实参值性质：`var` 实参的值是原环境值；`alloc k` 实参的值是
  新鲜地址（原堆无该对象、地址 `≥` 原 `heap.next`、最终容量为 `k`）。
-/

namespace NsoarVer.CoreOwn

open NsoarVer.Core

/-! ## 方程/分解 -/

@[simp] theorem evalCArg_var (s : State) (x : Nat) :
    evalCArg s (.var x) = some (s.env x, s) := rfl

@[simp] theorem evalCArg_alloc (s : State) (k : Nat) :
    evalCArg s (.alloc k) =
      some ((s.heap.alloc k).1, { s with heap := (s.heap.alloc k).2 }) := rfl

@[simp] theorem evalCArgs_nil (s : State) : evalCArgs [] s = some ([], s) := rfl

theorem evalCArgs_cons_var {x : Nat} {as : List CArg} {s : State} {vals : List Nat}
    {s1 : State} (h : evalCArgs (.var x :: as) s = some (vals, s1)) :
    ∃ vs, evalCArgs as s = some (vs, s1) ∧ vals = s.env x :: vs := by
  simp only [evalCArgs, evalCArg] at h
  cases hr : evalCArgs as s with
  | none => rw [hr] at h; simp at h
  | some p =>
      obtain ⟨vs, s2⟩ := p
      rw [hr] at h
      simp only [Option.some.injEq, Prod.mk.injEq] at h
      exact ⟨vs, by simpa [h.2] using hr, h.1.symm⟩

theorem evalCArgs_cons_alloc {k : Nat} {as : List CArg} {s : State} {vals : List Nat}
    {s1 : State} (h : evalCArgs (.alloc k :: as) s = some (vals, s1)) :
    ∃ vs s', evalCArgs as s' = some (vs, s1) ∧
      vals = (s.heap.alloc k).1 :: vs ∧
      s' = { s with heap := (s.heap.alloc k).2 } := by
  simp only [evalCArgs, evalCArg] at h
  cases hr : evalCArgs as { s with heap := (s.heap.alloc k).2 } with
  | none => rw [hr] at h; simp at h
  | some p =>
      obtain ⟨vs, s2⟩ := p
      rw [hr] at h
      simp only [Option.some.injEq, Prod.mk.injEq] at h
      exact ⟨vs, { s with heap := (s.heap.alloc k).2 }, by simpa [h.2] using hr,
        h.1.symm, rfl⟩

/-! ## 长度与环境 -/

theorem evalCArgs_length {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) : vals.length = args.length := by
  induction args generalizing s vals s1 with
  | nil =>
      simp only [evalCArgs, Option.some.injEq, Prod.mk.injEq] at h
      obtain ⟨rfl, rfl⟩ := h
      rfl
  | cons a as ih =>
      cases a with
      | var x =>
          obtain ⟨vs, htail, rfl⟩ := evalCArgs_cons_var h
          simp [ih htail]
      | alloc k =>
          obtain ⟨vs, s', htail, rfl, _⟩ := evalCArgs_cons_alloc h
          simp [ih htail]

theorem evalCArgs_env {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) : s1.env = s.env := by
  induction args generalizing s vals s1 with
  | nil =>
      simp only [evalCArgs, Option.some.injEq, Prod.mk.injEq] at h
      obtain ⟨rfl, rfl⟩ := h
      rfl
  | cons a as ih =>
      cases a with
      | var x =>
          obtain ⟨vs, htail, _⟩ := evalCArgs_cons_var h
          exact ih htail
      | alloc k =>
          obtain ⟨vs, s', htail, _, rfl⟩ := evalCArgs_cons_alloc h
          simpa using ih htail

theorem evalCArgs_env_apply {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) (y : Nat) : s1.env y = s.env y :=
  congrFun (evalCArgs_env h) y

/-! ## 堆的保持性质 -/

theorem evalCArgs_old_size {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1))
    (hlt : ∀ a n, s.heap.size a = some n → a < s.heap.next) :
    ∀ a n, s.heap.size a = some n → s1.heap.size a = some n := by
  induction args generalizing s vals s1 with
  | nil =>
      simp only [evalCArgs, Option.some.injEq, Prod.mk.injEq] at h
      obtain ⟨rfl, rfl⟩ := h
      intro a n hn; exact hn
  | cons a as ih =>
      cases a with
      | var x =>
          obtain ⟨vs, htail, _⟩ := evalCArgs_cons_var h
          exact ih htail hlt
      | alloc k =>
          obtain ⟨vs, s', htail, _, hs'⟩ := evalCArgs_cons_alloc h
          have hlt' : ∀ a n, s'.heap.size a = some n → a < s'.heap.next := by
            intro a n hn
            by_cases ha : a = s.heap.next
            · subst ha
              rw [hs'] at hn ⊢
              simp only [Heap.alloc_size, if_pos, Heap.alloc_next]
              omega
            · have hnOld : s.heap.size a = some n := by
                rw [hs'] at hn
                simpa [Heap.alloc_size, ha] using hn
              have hge := hlt a n hnOld
              rw [hs']
              simp only [Heap.alloc_next]
              omega
          have htailOld := ih htail hlt'
          intro a n hn
          have hane : a ≠ s.heap.next := Nat.ne_of_lt (hlt a n hn)
          have hs'a : s'.heap.size a = some n := by
            rw [hs']
            simp [Heap.alloc_size, hane, hn]
          exact htailOld a n hs'a

theorem evalCArgs_heap_lt_next {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1))
    (hlt : ∀ a n, s.heap.size a = some n → a < s.heap.next) :
    ∀ a n, s1.heap.size a = some n → a < s1.heap.next := by
  induction args generalizing s vals s1 with
  | nil =>
      simp only [evalCArgs, Option.some.injEq, Prod.mk.injEq] at h
      obtain ⟨rfl, rfl⟩ := h
      exact hlt
  | cons a as ih =>
      cases a with
      | var x =>
          obtain ⟨vs, htail, _⟩ := evalCArgs_cons_var h
          exact ih htail hlt
      | alloc k =>
          obtain ⟨vs, s', htail, _, hs'⟩ := evalCArgs_cons_alloc h
          have hlt' : ∀ a n, s'.heap.size a = some n → a < s'.heap.next := by
            intro a n hn
            by_cases ha : a = s.heap.next
            · subst ha
              rw [hs'] at hn ⊢
              simp only [Heap.alloc_size, if_pos, Heap.alloc_next]
              omega
            · have hnOld : s.heap.size a = some n := by
                rw [hs'] at hn
                simpa [Heap.alloc_size, ha] using hn
              have hge := hlt a n hnOld
              rw [hs']
              simp only [Heap.alloc_next]
              omega
          exact ih htail hlt'

theorem evalCArgs_next_ge {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) : s.heap.next ≤ s1.heap.next := by
  induction args generalizing s vals s1 with
  | nil =>
      simp only [evalCArgs, Option.some.injEq, Prod.mk.injEq] at h
      obtain ⟨rfl, rfl⟩ := h
      exact Nat.le_refl _
  | cons a as ih =>
      cases a with
      | var x =>
          obtain ⟨vs, htail, _⟩ := evalCArgs_cons_var h
          exact ih htail
      | alloc k =>
          obtain ⟨vs, s', htail, _, hs'⟩ := evalCArgs_cons_alloc h
          have h1 : s.heap.next ≤ s'.heap.next := by
            rw [hs']; simp [Heap.alloc_next]
          exact Nat.le_trans h1 (ih htail)

/-! ## 按位置的实参值 -/

theorem evalCArgs_get?_var {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1)) (i : Nat) (x : Nat)
    (hh : args[i]? = some (.var x)) : vals[i]? = some (s.env x) := by
  revert h i x hh
  induction args generalizing s vals s1 with
  | nil =>
      intro h i x hh
      simp at hh
  | cons a as ih =>
      intro h i x hh
      cases a with
      | var x0 =>
          obtain ⟨vs, htail, rfl⟩ := evalCArgs_cons_var h
          cases i with
          | zero =>
              simp only [List.getElem?_cons_zero, Option.some.injEq, CArg.var.injEq] at hh
              subst x0
              rfl
          | succ j =>
              simp only [List.getElem?_cons_succ] at hh ⊢
              exact ih htail j x hh
      | alloc k =>
          obtain ⟨vs, s', htail, rfl, hs'⟩ := evalCArgs_cons_alloc h
          cases i with
          | zero => simp at hh
          | succ j =>
              simp only [List.getElem?_cons_succ] at hh ⊢
              have := ih htail j x hh
              simpa [hs'] using this

theorem evalCArgs_get?_alloc {args : List CArg} {vals : List Nat} {s s1 : State}
    (h : evalCArgs args s = some (vals, s1))
    (hlt : ∀ a n, s.heap.size a = some n → a < s.heap.next)
    (i : Nat) (k : Nat) (hh : args[i]? = some (.alloc k)) :
    ∃ v, vals[i]? = some v ∧ s1.heap.size v = some k ∧
      s.heap.size v = none ∧ s.heap.next ≤ v := by
  revert h hlt i k hh
  induction args generalizing s vals s1 with
  | nil =>
      intro h hlt i k hh
      simp at hh
  | cons a as ih =>
      intro h hlt i k hh
      cases a with
      | var x0 =>
          obtain ⟨vs, htail, rfl⟩ := evalCArgs_cons_var h
          cases i with
          | zero => simp at hh
          | succ j =>
              simp only [List.getElem?_cons_succ] at hh ⊢
              exact ih htail hlt j k hh
      | alloc k0 =>
          obtain ⟨vs, s', htail, rfl, hs'⟩ := evalCArgs_cons_alloc h
          have hlt' : ∀ a n, s'.heap.size a = some n → a < s'.heap.next := by
            intro a n hn
            by_cases ha : a = s.heap.next
            · subst ha
              rw [hs'] at hn ⊢
              simp only [Heap.alloc_size, if_pos, Heap.alloc_next]
              omega
            · have hnOld : s.heap.size a = some n := by
                rw [hs'] at hn
                simpa [Heap.alloc_size, ha] using hn
              have hge := hlt a n hnOld
              rw [hs']
              simp only [Heap.alloc_next]
              omega
          cases i with
          | zero =>
              simp only [List.getElem?_cons_zero, Option.some.injEq, CArg.alloc.injEq] at hh
              subst k0
              refine ⟨(s.heap.alloc k).1, rfl, ?_, ?_, ?_⟩
              · have htailOld := evalCArgs_old_size htail hlt'
                have hnext : (s.heap.alloc k).1 = s.heap.next := rfl
                rw [hnext]
                have hs'size : s'.heap.size s.heap.next = some k := by
                  rw [hs']; simp [Heap.alloc_size]
                exact htailOld s.heap.next k hs'size
              · rw [show (s.heap.alloc k).1 = s.heap.next from rfl]
                cases hs : s.heap.size s.heap.next with
                | none => rfl
                | some n => exact absurd (hlt s.heap.next n hs) (Nat.lt_irrefl _)
              · rw [show (s.heap.alloc k).1 = s.heap.next from rfl]
                exact Nat.le_refl _
          | succ j =>
              simp only [List.getElem?_cons_succ] at hh ⊢
              obtain ⟨v, hv, hsize, hnone, hge⟩ := ih htail hlt' j k hh
              refine ⟨v, hv, hsize, ?_, ?_⟩
              · have hvne : v ≠ s.heap.next := by
                  intro hveq
                  subst hveq
                  have hs'head : s'.heap.size s.heap.next = some k0 := by
                    rw [hs']; simp [Heap.alloc_size]
                  rw [hs'head] at hnone
                  simp at hnone
                rw [hs'] at hnone
                simpa [Heap.alloc_size, hvne] using hnone
              · have h1 : s.heap.next ≤ s'.heap.next := by
                  rw [hs']; simp [Heap.alloc_next]
                omega

end NsoarVer.CoreOwn
