import NsoarVer.Backend.X64
import NsoarVer.Proofs.EndToEnd

namespace NsoarVer.Backend

open NsoarVer.Core

/-- AState 与 XState 的对应：栈、变量槽、堆一致；寄存器任意。 -/
structure ARel (a : AState) (x : XState) : Prop where
  stack : x.stack = a.stack
  slots : x.slots = a.env
  heap : x.heap = a.heap

theorem xrun_seqs_nil (s : XState) : xrun (XProg.seqs []) s = .ok s := rfl

theorem xrun_seqs_cons (i : XI) (rest : List XI) (s : XState) :
    xrun (XProg.seqs (i :: rest)) s =
      match xstep i s with
      | .ok s1 => xrun (XProg.seqs rest) s1
      | .err => .err := rfl

/-- 单条 AI 的 lowering 正确性。 -/
theorem lowerAI_correct (ai : AI) (a : AState) (x : XState) (h : ARel a x) :
    (match astep ai a with
     | .ok a' => ∃ x', xrun (lowerAI ai) x = .ok x' ∧ ARel a' x'
     | .err => xrun (lowerAI ai) x = .err) := by
  cases ai with
  | pushConst n =>
      simp [astep, lowerAI, XProg.seqs, xrun, xstep, h.stack, h.slots, h.heap, ARel]
      exact ⟨rfl, rfl, rfl⟩
  | pushVar v =>
      simp [astep, lowerAI, XProg.seqs, xrun, xstep, h.stack, h.slots, h.heap, ARel]
      exact ⟨rfl, rfl, rfl⟩
  | popVar v =>
      cases hs : a.stack with
      | nil =>
          simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack]
      | cons top tl =>
          simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack, h.slots, h.heap, ARel]
          exact ⟨rfl, rfl, rfl⟩
  | add =>
      cases hs : a.stack with
      | nil => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack]
      | cons b rest =>
          cases hr : rest with
          | nil => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hr, h.stack]
          | cons aa tl =>
              simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hr, h.stack, h.slots, h.heap, ARel]
              exact ⟨rfl, rfl, rfl⟩
  | load =>
      cases hs : a.stack with
      | nil => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack]
      | cons p tl =>
          cases hsz : a.heap.size p with
          | none => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hsz, h.stack, h.heap]
          | some n =>
              by_cases hpos : n > 0
              · simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hsz, hpos,
                  h.stack, h.slots, h.heap, ARel]
                exact ⟨rfl, rfl, rfl⟩
              · simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hsz, hpos, h.stack, h.heap]
  | alloc =>
      cases hs : a.stack with
      | nil => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack]
      | cons sz tl =>
          simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack, h.slots, h.heap, ARel]
          exact ⟨rfl, rfl, rfl⟩
  | free =>
      cases hs : a.stack with
      | nil => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack]
      | cons p tl =>
          cases hsz : a.heap.size p with
          | none => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hsz, h.stack, h.heap]
          | some n =>
              simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hsz, h.stack, h.slots, h.heap, ARel]
              exact ⟨rfl, rfl, rfl⟩
  | store =>
      cases hs : a.stack with
      | nil => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, h.stack]
      | cons v rest =>
          cases hr : rest with
          | nil => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hr, h.stack]
          | cons p tl =>
              cases hsz : a.heap.size p with
              | none => simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hr, hsz, h.stack, h.heap]
              | some n =>
                  by_cases hpos : n > 0
                  · simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hr, hsz, hpos,
                      h.stack, h.slots, h.heap, ARel]
                    exact ⟨rfl, rfl, rfl⟩
                  · simp [astep, lowerAI, XProg.seqs, xrun, xstep, hs, hr, hsz, hpos, h.stack, h.heap]

/-- XProg 顺序连接。 -/
theorem xrun_append (p q : XProg) (s : XState) :
    xrun (p.append q) s =
      match xrun p s with
      | .ok s' => xrun q s'
      | .err => .err := by
  induction p generalizing s with
  | nil => simp [XProg.append, xrun]
  | seq i rest ih =>
      simp only [XProg.append, xrun]
      cases h : xstep i s with
      | ok s1 => simp [h, ih]
      | err => simp [h]
  | ifZero t e iht ihe =>
      simp only [XProg.append, xrun]
      cases hs : s.stack with
      | nil => simp [hs]
      | cons c tl =>
          by_cases hc : c = 0
          · simp [hs, hc, ihe]
          · simp [hs, hc, iht]

/-- 整个栈式 LIR 程序的 lowering 正确性。 -/
theorem lowerProg_correct (p : AProg) (a : AState) (x : XState) (h : ARel a x) :
    (match runA p a with
     | .ok a' => ∃ x', xrun (lowerProg p) x = .ok x' ∧ ARel a' x'
     | .err => xrun (lowerProg p) x = .err) := by
  induction p generalizing a x with
  | nil =>
      simp [runA, lowerProg, xrun, h]
  | seq i rest ih =>
      simp only [runA, lowerProg]
      cases hi : astep i a with
      | err =>
          have hx := lowerAI_correct i a x h
          simp [hi] at hx
          rw [xrun_append]
          simp [hx]
      | ok a1 =>
          have hx := lowerAI_correct i a x h
          simp [hi] at hx
          obtain ⟨x1, hxrun, hrel⟩ := hx
          have hrest := ih a1 x1 hrel
          rw [xrun_append]
          simp [hxrun]
          exact hrest
  | ifZero t e iht ihe =>
      simp only [runA, lowerProg, xrun]
      cases hs : a.stack with
      | nil => simp [hs, h.stack]
      | cons c tl =>
          have hstackx : x.stack = c :: tl := by rw [h.stack, hs]
          by_cases hc : c = 0
          · simp [hs, hstackx, hc]
            have hrel : ARel { a with stack := tl } { x with stack := tl } :=
              ⟨rfl, h.slots, h.heap⟩
            exact ihe { a with stack := tl } { x with stack := tl } hrel
          · simp [hs, hstackx, hc]
            have hrel : ARel { a with stack := tl } { x with stack := tl } :=
              ⟨rfl, h.slots, h.heap⟩
            exact iht { a with stack := tl } { x with stack := tl } hrel

/-- 组合：检查通过 ⇒ 栈机与 x86 子集机器都正常结束，x86 堆为空。 -/
theorem x64_safe (p : Program) (hcheck : check p = true)
    (hnw : noWhile p = true) (env : Nat → Nat) (gas : Nat) :
    ∃ (q : AProg) (x' : XState),
      compileProgram p = some q ∧
      xrun (lowerProg q)
        (XState.ofAState (AState.ofState (State.initial env))) = .ok x' ∧
      (∀ a, x'.heap.size a = none) := by
  obtain ⟨q, s', hq, _hrun, hcorr, hleak⟩ :=
    compile_safe p hcheck hnw env gas
  have hrel0 : ARel (AState.ofState (State.initial env))
      (XState.ofAState (AState.ofState (State.initial env))) :=
    ⟨rfl, rfl, rfl⟩
  have hlow := lowerProg_correct q (AState.ofState (State.initial env))
    (XState.ofAState (AState.ofState (State.initial env))) hrel0
  rw [hcorr] at hlow
  obtain ⟨x', hxrun, hxrel⟩ := hlow
  refine ⟨q, x', hq, hxrun, ?_⟩
  intro a
  have hh : x'.heap = s'.heap := by simpa [AState.ofState] using hxrel.heap
  rw [hh]
  exact hleak a

end NsoarVer.Backend
