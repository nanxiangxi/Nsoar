import NsoarVer.Core.StrFn

/-!
# B7：字符串 ARC 的良构关系与引用计数引理

`SStrWF c s` 把检查器的 `live`/`slen` 与运行时堆/环境联系起来：

- 每个 live 变量持有一个存活引用；
- 每个堆字符串的 `rc` 恰好等于指向它的 live 变量个数（逐引用 ARC 账本）；
- 静态长度等于运行期字节长度；
- 所有地址 `< next`。

因此出口 `live = []` 时所有 `rc = 0`，堆必为空（无泄漏）。
-/

namespace NsoarVer.CoreStr

open NsoarVer.Core

/-! ## 静态长度引理 -/

theorem lenOfS_setLenS_self (l : List (Nat × Nat)) (x n : Nat) :
    lenOfS (setLenS l x n) x = n := by
  induction l with
  | nil => simp [setLenS, lenOfS]
  | cons p rest ih =>
      obtain ⟨p1, p2⟩ := p
      by_cases h : p1 = x
      · simp [setLenS, lenOfS, h]
      · simp [setLenS, lenOfS, h, ih]

theorem lenOfS_setLenS_ne (l : List (Nat × Nat)) (x y n : Nat) (hy : y ≠ x) :
    lenOfS (setLenS l x n) y = lenOfS l y := by
  induction l with
  | nil =>
      have hxy : ¬ x = y := fun h => hy h.symm
      simp [setLenS, lenOfS, hxy]
  | cons p rest ih =>
      obtain ⟨p1, p2⟩ := p
      have hxy : ¬ x = y := fun h => hy h.symm
      by_cases h : p1 = x
      · simp [setLenS, lenOfS, h, hxy]
      · by_cases hp : p1 = y
        · simp [setLenS, lenOfS, h, hp, hy]
        · simp [setLenS, lenOfS, h, hp, ih]

theorem lenOfS_removeLen_ne (l : List (Nat × Nat)) (x y : Nat) (hy : y ≠ x) :
    lenOfS (removeLen l x) y = lenOfS l y := by
  induction l with
  | nil => simp [removeLen, lenOfS]
  | cons p rest ih =>
      obtain ⟨p1, p2⟩ := p
      by_cases h : p1 = x
      · subst h
        have hpy : ¬ p1 = y := fun hh => hy hh.symm
        simp [removeLen, lenOfS, hpy]
      · by_cases hp : p1 = y
        · subst hp
          simp [removeLen, lenOfS, h, hy]
        · simp [removeLen, lenOfS, h, hp, ih]

/-! ## 引用计数 -/

/-- 指向地址 `a` 的 live 变量个数。 -/
def refCount (l : Vars) (env : Nat → Nat) (a : Nat) : Nat :=
  l.countP (fun x => env x == a)

@[simp] theorem refCount_nil (env : Nat → Nat) (a : Nat) : refCount [] env a = 0 := rfl

theorem refCount_congr {l : Vars} {env1 env2 : Nat → Nat} {a : Nat}
    (h : ∀ x ∈ l, env1 x = env2 x) : refCount l env1 a = refCount l env2 a := by
  unfold refCount
  apply List.countP_congr
  intro x hx
  rw [h x hx]

theorem refCount_setVar_other {l : Vars} {env : Nat → Nat} {x a b : Nat}
    (hx : x ∉ l) :
    refCount l (fun y => if y = x then b else env y) a = refCount l env a := by
  apply refCount_congr
  intro y hy
  have hyx : y ≠ x := fun h => hx (h ▸ hy)
  simp [hyx]

theorem refCount_addVar_self {l : Vars} {env : Nat → Nat} {x a : Nat}
    (hx : x ∉ l) :
    refCount (addVar l x) (fun y => if y = x then a else env y) a =
      refCount l env a + 1 := by
  unfold refCount addVar
  have hhas : has l x = false := has_eq_false.mpr hx
  have hnot : ¬ (has l x = true) := by rw [hhas]; simp
  rw [if_neg hnot]
  rw [List.countP_cons]
  have hbeq : ((if x = x then a else env x) == a) = true := by simp
  rw [hbeq]
  simp only [Bool.true_and, Nat.add_comm]
  congr 1
  apply List.countP_congr
  intro y hy
  have hyx : y ≠ x := fun h => hx (h ▸ hy)
  simp [hyx]

theorem refCount_addVar_ne {l : Vars} {env : Nat → Nat} {x a b : Nat}
    (hx : x ∉ l) (hab : b ≠ a) :
    refCount (addVar l x) (fun y => if y = x then a else env y) b =
      refCount l env b := by
  unfold refCount addVar
  have hhas : has l x = false := has_eq_false.mpr hx
  have hnot : ¬ (has l x = true) := by rw [hhas]; simp
  rw [if_neg hnot]
  rw [List.countP_cons]
  have hbeq : ((if x = x then a else env x) == b) = false := by
    simp [show ¬ a = b from fun h => hab h.symm]
  rw [hbeq]
  simp only [Bool.false_and]
  apply List.countP_congr
  intro y hy
  have hyx : y ≠ x := fun h => hx (h ▸ hy)
  simp [hyx]

/-- 在 nodup 表里删掉一个元素，计数减一（谓词在 x 处为真）。 -/
theorem countP_erase_eq {l : Vars} (p : Nat → Bool) {x : Nat}
    (hn : l.Nodup) (hx : x ∈ l) (hp : p x = true) :
    (eraseVar l x).countP p = l.countP p - 1 := by
  induction l with
  | nil => simp at hx
  | cons z zs ih =>
      rw [List.nodup_cons] at hn
      obtain ⟨hz, hns⟩ := hn
      by_cases hzx : z = x
      · subst hzx
        have hf1 : eraseVar (z :: zs) z = eraseVar zs z := by
          simp [eraseVar, hz]
        have hf2 : eraseVar zs z = zs := by
          apply List.filter_eq_self.mpr
          intro y hy
          exact decide_eq_true (fun h => hz (h ▸ hy))
        rw [hf1, hf2, List.countP_cons_of_pos hp]
        omega
      · have hxzs : x ∈ zs := by
          rcases List.mem_cons.mp hx with rfl | h
          · exact absurd rfl hzx
          · exact h
        have hf1 : eraseVar (z :: zs) x = z :: eraseVar zs x := by
          simp [eraseVar, hzx]
        rw [hf1, List.countP_cons, List.countP_cons]
        have hih := ih hns hxzs
        rw [hih]
        by_cases hzP : p z = true
        · simp [hzP]
          have hpos : 0 < List.countP p zs := by
            rw [List.countP_pos_iff]
            exact ⟨x, hxzs, hp⟩
          omega
        · simp [hzP]

/-- 从 nodup 的 live 表里删掉一个指向 `a` 的变量，计数恰好减一。 -/
theorem refCount_removeLive {l : Vars} {env : Nat → Nat} {x a : Nat}
    (hn : l.Nodup) (hx : x ∈ l) (hxa : env x = a) :
    refCount (eraseVar l x) env a = refCount l env a - 1 := by
  unfold refCount
  exact countP_erase_eq (fun y => env y == a) hn hx (by simp [hxa])

/-- 删除一个指向别处的变量不影响地址 `b` 的计数。 -/
theorem refCount_removeLive_ne {l : Vars} {env : Nat → Nat} {x a b : Nat}
    (hab : env x ≠ b) :
    refCount (eraseVar l x) env b = refCount l env b := by
  unfold refCount eraseVar
  rw [List.countP_filter]
  apply List.countP_congr
  intro y hy
  by_cases hyx : y = x
  · rw [hyx]
    simp [hab]
  · simp [hyx]

/-- 计数为 1 且 x 指向 a、live 无重复 ⇒ 任何指向 a 的 live 变量就是 x。 -/
theorem refCount_one_unique {l : Vars} {env : Nat → Nat} {x a : Nat}
    (hn : l.Nodup) (hx : x ∈ l) (hxa : env x = a)
    (hc : refCount l env a = 1) :
    ∀ y ∈ l, env y = a → y = x := by
  intro y hy hya
  by_cases hyx : y = x
  · exact hyx
  · -- 删除 x 后 y 仍指向 a，因此剩余计数至少 1；
    -- 但 remove 引理给出剩余计数 = 1 - 1 = 0。
    have hrem := refCount_removeLive hn hx hxa
    rw [hc] at hrem
    have hy' : y ∈ eraseVar l x := by
      rw [mem_eraseVar]
      exact ⟨hy, hyx⟩
    have hpos : 0 < refCount (eraseVar l x) env a := by
      unfold refCount
      rw [List.countP_pos_iff]
      exact ⟨y, hy', by simp [hya]⟩
    omega

/-! ## 良构关系 -/

structure SStrWF (c : SCState) (s : SState) : Prop where
  live_nodup : c.live.Nodup
  live_obj : ∀ x, x ∈ c.live →
    ∃ o, s.heap.strs (s.env x) = some o ∧ o.bytes.length = lenOfS c.slen x
  rc_spec : ∀ a o, s.heap.strs a = some o → o.rc = refCount c.live s.env a
  rc_pos : ∀ a o, s.heap.strs a = some o → 0 < o.rc
  addr_lt_next : ∀ a o, s.heap.strs a = some o → a < s.heap.next

theorem SStrWF.initial : SStrWF SCState.empty initS := by
  constructor <;> simp [SCState.empty, initS, refCount]


/-! ## 堆操作与环境的计算引理 -/

@[simp] theorem allocStr_fst (h : SHeap) (bs : List Nat) : (h.allocStr bs).1 = h.next := rfl

@[simp] theorem allocStr_snd_strs (h : SHeap) (bs : List Nat) (a : Nat) :
    (h.allocStr bs).2.strs a =
      if a = h.next then some { rc := 1, bytes := bs } else h.strs a := rfl

@[simp] theorem allocStr_snd_next (h : SHeap) (bs : List Nat) :
    (h.allocStr bs).2.next = h.next + 1 := rfl

theorem allocStr_strs_self (h : SHeap) (bs : List Nat) :
    (h.allocStr bs).2.strs h.next = some { rc := 1, bytes := bs } := by simp

theorem allocStr_strs_ne (h : SHeap) (bs : List Nat) (a : Nat) (ha : a ≠ h.next) :
    (h.allocStr bs).2.strs a = h.strs a := by simp [ha]

@[simp] theorem freeStr_strs (h : SHeap) (a b : Nat) :
    (h.freeStr a).strs b = if b = a then none else h.strs b := rfl

@[simp] theorem freeStr_next (h : SHeap) (a : Nat) : (h.freeStr a).next = h.next := rfl

@[simp] theorem setStr_strs (h : SHeap) (a : Nat) (o : SObj) (b : Nat) :
    (h.setStr a o).strs b = if b = a then some o else h.strs b := rfl

@[simp] theorem setStr_next (h : SHeap) (a : Nat) (o : SObj) : (h.setStr a o).next = h.next := rfl

@[simp] theorem setVar_env_self (s : SState) (x v : Nat) : (s.setVar x v).env x = v := by
  simp [SState.setVar]

theorem setVar_env_ne (s : SState) (x v y : Nat) (hy : y ≠ x) :
    (s.setVar x v).env y = s.env y := by
  simp [SState.setVar, hy]

theorem refCount_zero_of_lt {l : Vars} {env : Nat → Nat} {a : Nat}
    (h : ∀ x ∈ l, env x < a) : refCount l env a = 0 := by
  induction l with
  | nil => rfl
  | cons x xs ih =>
      unfold refCount
      rw [List.countP_cons]
      have hxa : env x ≠ a := by
        have := h x List.mem_cons_self
        omega
      have hb : (env x == a) = false := by
        by_cases hh : env x = a
        · exact absurd hh hxa
        · simp [hh]
      rw [hb]
      simp only [Bool.false_eq_true, if_false, Nat.add_zero]
      exact ih (fun y hy => h y (List.mem_cons_of_mem x hy))

theorem live_addr_lt_next {c : SCState} {s : SState} (hw : SStrWF c s) :
    ∀ x ∈ c.live, s.env x < s.heap.next := by
  intro x hx
  obtain ⟨o, ho, _⟩ := hw.live_obj x hx
  exact hw.addr_lt_next (s.env x) o ho
end NsoarVer.CoreStr
