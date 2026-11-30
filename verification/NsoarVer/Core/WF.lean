import NsoarVer.Core.Lemmas

namespace NsoarVer.Core

/-- 运行时状态与静态检查器状态的良构关系。
    - `live` 中的变量持有互不相同的、容量为正的存活对象；
    - 堆中存在的对象恰好是这些变量持有的对象（无额外分配/无泄漏）；
    - 标量变量不在 `live` 中。 -/
structure WF (c : CState) (s : State) : Prop where
  live_nodup : c.live.Nodup
  scal_nodup : c.scal.Nodup
  scal_not_live : ∀ x, x ∈ c.scal → x ∉ c.live
  live_pos : ∀ x, x ∈ c.live → ∃ n, s.heap.size (s.env x) = some n ∧ 0 < n
  live_inj : ∀ x y, x ∈ c.live → y ∈ c.live → s.env x = s.env y → x = y
  heap_image : ∀ a, (∃ x, x ∈ c.live ∧ s.env x = a) ↔ ∃ n, s.heap.size a = some n
  live_lt_next : ∀ x, x ∈ c.live → s.env x < s.heap.next

def State.initial (env : Nat → Nat) : State :=
  { heap := { size := fun _ => none, mem := fun _ => 0, next := 0 }, env := env }

theorem WF.empty (env : Nat → Nat) : WF CState.empty (State.initial env) := by
  constructor <;> simp [CState.empty, State.initial]

/-! ## 堆操作引理 -/

@[simp] theorem Heap.alloc_size (h : Heap) (n a : Nat) :
    (h.alloc n).2.size a = if a = h.next then some n else h.size a := rfl

@[simp] theorem Heap.alloc_next (h : Heap) (n : Nat) : (h.alloc n).2.next = h.next + 1 := rfl

@[simp] theorem Heap.alloc_mem (h : Heap) (n a : Nat) : (h.alloc n).2.mem a = h.mem a := rfl

@[simp] theorem Heap.free_size (h : Heap) (a b : Nat) :
    (h.free a).size b = if b = a then none else h.size b := rfl

@[simp] theorem Heap.free_next (h : Heap) (a : Nat) : (h.free a).next = h.next := rfl

@[simp] theorem Heap.store_size (h : Heap) (a v b : Nat) :
    (h.store a v).size b = h.size b := rfl

@[simp] theorem Heap.store_next (h : Heap) (a v : Nat) : (h.store a v).next = h.next := rfl

@[simp] theorem State.setVar_env_self (s : State) (x v : Nat) : (s.setVar x v).env x = v := by
  simp [State.setVar]

theorem State.setVar_env_ne (s : State) (x v y : Nat) (h : y ≠ x) :
    (s.setVar x v).env y = s.env y := by
  simp [State.setVar, h]

@[simp] theorem State.setVar_heap (s : State) (x v : Nat) : (s.setVar x v).heap = s.heap := rfl

/-! ## 表达式：检查通过 ⇒ 求值不分配、不改堆 -/

theorem checkExpr_eval {c : CState} {s : State} {e : Expr} {t : Ty}
    (h : checkExpr c e = some t) (hw : WF c s) :
    ∃ v, eval s e = some (v, s) := by
  induction e generalizing t with
  | const n => exact ⟨n, rfl⟩
  | var x => exact ⟨s.env x, rfl⟩
  | add a b iha ihb =>
      simp only [checkExpr] at h
      split at h
      · rename_i hc
        have hc' := hc
        simp only [Bool.and_eq_true, decide_eq_true_eq] at hc'
        have ha : checkExpr c a = some .i64 := hc'.1
        have hb : checkExpr c b = some .i64 := hc'.2
        obtain ⟨va, hva⟩ := iha ha
        obtain ⟨vb, hvb⟩ := ihb hb
        exact ⟨va + vb, by simp [eval, hva, hvb]⟩
      · simp at h
  | load p ih =>
      simp only [checkExpr] at h
      split at h
      · rename_i hc
        have hp : checkExpr c p = some .ptr := by simpa using hc
        cases p with
        | var x =>
            have hx : x ∈ c.live := mem_live_of_ty_ptr hp
            obtain ⟨n, hn, hpos⟩ := hw.live_pos x hx
            exact ⟨s.heap.mem (s.env x), by simp [eval, hn, hpos]⟩
        | const n => simp [checkExpr] at hp
        | add a b => simp [checkExpr] at hp
        | load q => simp [checkExpr] at hp
        | alloc n => simp [checkExpr] at hp
      · simp at h
  | alloc n ih => simp [checkExpr] at h

theorem positiveConst_eval {e : Expr} (h : positiveConst e = true) (s : State) :
    ∃ k, 0 < k ∧ eval s e = some (k, s) := by
  cases e with
  | const n =>
      simp [positiveConst] at h
      exact ⟨n, h, rfl⟩
  | var x => simp [positiveConst] at h
  | add a b => simp [positiveConst] at h
  | load p => simp [positiveConst] at h
  | alloc n => simp [positiveConst] at h

end NsoarVer.Core
