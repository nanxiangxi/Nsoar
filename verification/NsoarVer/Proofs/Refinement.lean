import NsoarVer.Backend.Compile

namespace NsoarVer.Backend

open NsoarVer.Core

/-- 表达式求值不改变变量环境。 -/
theorem eval_env {s s' : State} {e : Expr} {v : Nat}
    (h : eval s e = some (v, s')) : s'.env = s.env := by
  induction e generalizing v s' s with
  | const n => simp [eval] at h; cases h; subst s'; rfl
  | var x => simp [eval] at h; cases h; subst s'; rfl
  | add a b iha ihb =>
      simp only [eval] at h
      cases hva : eval s a with
      | none => simp [hva] at h
      | some pa =>
          rcases pa with ⟨va, s1⟩
          have h1 := iha hva
          cases hvb : eval s1 b with
          | none => simp [hva, hvb] at h
          | some pb =>
              rcases pb with ⟨vb, s2⟩
              have h2 := ihb hvb
              simp [hva, hvb] at h
              cases h
              subst s'
              rw [h2, h1]
  | load p ih =>
      simp only [eval] at h
      cases hp : eval s p with
      | none => simp [hp] at h
      | some pa =>
          rcases pa with ⟨a, s1⟩
          have h1 := ih hp
          cases hsz : s1.heap.size a with
          | none => simp [hp, hsz] at h
          | some n =>
              by_cases hpos : n > 0
              · simp [hp, hsz, hpos] at h
                cases h
                subst s'
                exact h1
              · simp [hp, hsz, hpos] at h
  | alloc n ih =>
      simp only [eval] at h
      cases hn : eval s n with
      | none => simp [hn] at h
      | some pn =>
          rcases pn with ⟨sz, s1⟩
          simp [hn] at h
          cases h
          subst s'
          exact ih (s' := s1) hn

/-- 栈机顺序连接：先跑 p，再跑 q。 -/
theorem runA_append (p q : AProg) (s : AState) :
    runA (p.append q) s =
      match runA p s with
      | .ok s' => runA q s'
      | .err => .err := by
  induction p generalizing s with
  | nil => simp [AProg.append, runA]
  | seq i rest ih =>
      simp only [AProg.append, runA]
      cases h : astep i s with
      | ok s1 => simp [h, ih]
      | err => simp [h]
  | ifZero t e iht ihe =>
      simp only [AProg.append, runA]
      cases hs : s.stack with
      | nil => simp [hs]
      | cons c tl =>
          by_cases hc : c = 0
          · simp [hs, hc, ihe]
          · simp [hs, hc, iht]


/-- 表达式编译正确性（仅 ok 方向；检查通过的表达式在 WF 下必有值）。 -/
theorem compileExpr_correct (e : Expr) :
    ∀ (s : State) (as : AState) (v : Nat) (s' : State),
      as.env = s.env → as.heap = s.heap → eval s e = some (v, s') →
      runA (compileExpr e) as =
        .ok { as with heap := s'.heap, stack := v :: as.stack } := by
  induction e with
  | const n =>
      intro s as v s' henv hheap h
      simp [eval] at h
      cases h
      subst s'
      subst v
      simp [compileExpr, runA, astep]
      exact hheap
  | var x =>
      intro s as v s' henv hheap h
      simp [eval] at h
      obtain ⟨hv, hs⟩ := h
      subst s'
      subst v
      simp [compileExpr, runA, astep, henv]
      exact hheap
  | add a b iha ihb =>
      intro s as v s' henv hheap h
      simp only [eval] at h
      cases hva : eval s a with
      | none => simp [hva] at h
      | some pa =>
          rcases pa with ⟨va, s1⟩
          have hA := iha s as va s1 henv hheap hva
          have henv1 : s1.env = s.env := eval_env hva
          have hAs1 : ({ as with heap := s1.heap, stack := va :: as.stack } : AState).env = s1.env := by
            simp [henv, henv1]
          have hHs1 : ({ as with heap := s1.heap, stack := va :: as.stack } : AState).heap = s1.heap := rfl
          cases hvb : eval s1 b with
          | none => simp [hva, hvb] at h
          | some pb =>
              rcases pb with ⟨vb, s2⟩
              have hB := ihb s1 ({ as with heap := s1.heap, stack := va :: as.stack })
                vb s2 hAs1 hHs1 hvb
              simp [hva, hvb] at h
              cases h
              subst s'
              subst v
              simp only [compileExpr]
              rw [runA_append]
              simp only [hA]
              rw [runA_append]
              simp only [hB]
              simp [runA, astep]
  | load p ih =>
      intro s as v s' henv hheap h
      simp only [eval] at h
      cases hp : eval s p with
      | none => simp [hp] at h
      | some pa =>
          rcases pa with ⟨a, s1⟩
          have hP := ih s as a s1 henv hheap hp
          have henv1 : s1.env = s.env := eval_env hp
          have hAs1 : ({ as with heap := s1.heap, stack := a :: as.stack } : AState).env = s1.env := by
            simp [henv, henv1]
          have hHs1 : ({ as with heap := s1.heap, stack := a :: as.stack } : AState).heap = s1.heap := rfl
          cases hsz : s1.heap.size a with
          | none => simp [hp, hsz] at h
          | some m =>
              by_cases hpos : m > 0
              · simp [hp, hsz, hpos] at h
                cases h
                subst s'
                subst v
                simp only [compileExpr]
                rw [runA_append]
                simp only [hP]
                simp [runA, astep, hsz, hpos]
              · simp [hp, hsz, hpos] at h
  | alloc n ih =>
      intro s as v s' henv hheap h
      simp only [eval] at h
      cases hn : eval s n with
      | none => simp [hn] at h
      | some pn =>
          rcases pn with ⟨sz, s1⟩
          have hN := ih s as sz s1 henv hheap hn
          have henv1 : s1.env = s.env := eval_env hn
          have hAs1 : ({ as with heap := s1.heap, stack := sz :: as.stack } : AState).env = s1.env := by
            simp [henv, henv1]
          have hHs1 : ({ as with heap := s1.heap, stack := sz :: as.stack } : AState).heap = s1.heap := rfl
          simp [hn] at h
          cases h
          subst s'
          subst v
          simp only [compileExpr]
          rw [runA_append]
          simp only [hN]
          simp [runA, astep]

end NsoarVer.Backend
