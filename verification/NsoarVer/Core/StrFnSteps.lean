import NsoarVer.Core.StrFnWF

/-!
# B7：字符串 ARC 的逐指令良构保持
-/

namespace NsoarVer.CoreStr

open NsoarVer.Core

/-- `newStr` 保持良构。 -/
theorem step_newStr {c : SCState} {s : SState} {x : Nat} {bs : List Nat} {c' : SCState}
    (hc : checkInstrS c (.newStr x bs) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.newStr x bs) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases hb : bindableS c x = true
  · simp [hb] at hc
    subst c'
    have hx : x ∉ c.live := by
      unfold bindableS at hb
      exact has_eq_false.mp (by simpa using hb)
    refine ⟨s.allocStrTo x bs, rfl, ?_⟩
    refine ⟨?_, ?_, ?_, ?_, ?_⟩
    · simpa [SCState.addLive] using nodup_addVar hw.live_nodup (x := x)
    · intro y hy
      rw [SCState.addLive, mem_addVar] at hy
      rcases hy with rfl | hy
      · refine ⟨{ rc := 1, bytes := bs }, ?_, ?_⟩
        · simp [SState.allocStrTo, SHeap.allocStr, SState.setVar]
        · simp [SCState.addLive, lenOfS_setLenS_self]
      · obtain ⟨o, ho, hlen⟩ := hw.live_obj y hy
        have hyx : y ≠ x := fun h => hx (h ▸ hy)
        have hne : s.env y ≠ s.heap.next := by
          have := hw.addr_lt_next (s.env y) o ho
          omega
        refine ⟨o, ?_, ?_⟩
        · simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, hne, hyx] using ho
        · rw [SCState.addLive, lenOfS_setLenS_ne c.slen x y bs.length hyx]
          exact hlen
    · intro a o ho
      by_cases ha : a = s.heap.next
      · subst ha
        simp [SState.allocStrTo, SHeap.allocStr, SState.setVar] at ho
        have hnew : o = { rc := 1, bytes := bs } := by simpa using ho.symm
        subst hnew
        have hzero : refCount c.live s.env s.heap.next = 0 :=
          refCount_zero_of_lt (live_addr_lt_next hw)
        change 1 = refCount (addVar c.live x)
          (fun y => if y = x then s.heap.next else s.env y) s.heap.next
        rw [refCount_addVar_self (l := c.live) (env := s.env) (x := x)
              (a := s.heap.next) hx, hzero]
      · have hoold : s.heap.strs a = some o := by
          simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, ha] using ho
        rw [hw.rc_spec a o hoold]
        have hadd := refCount_addVar_ne (l := c.live) (env := s.env) (x := x)
          (a := s.heap.next) (b := a) hx ha
        simpa [SCState.addLive, SState.allocStrTo, SState.setVar, SHeap.allocStr] using hadd.symm
    · intro a o ho
      by_cases ha : a = s.heap.next
      · subst ha
        simp [SState.allocStrTo, SHeap.allocStr, SState.setVar] at ho
        have hnew : o = { rc := 1, bytes := bs } := by simpa using ho.symm
        subst hnew
        simp
      · have hoold : s.heap.strs a = some o := by
          simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, ha] using ho
        exact hw.rc_pos a o hoold
    · intro a o ho
      by_cases ha : a = s.heap.next
      · subst ha
        simp [SState.allocStrTo, SHeap.allocStr]
      · have hoold : s.heap.strs a = some o := by
          simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, ha] using ho
        have := hw.addr_lt_next a o hoold
        simp [SState.allocStrTo, SHeap.allocStr]
        omega
  · simp [hb] at hc


/-- `dupStr`（retain）保持良构。 -/
theorem step_dupStr {c : SCState} {s : SState} {x y : Nat} {c' : SCState}
    (hc : checkInstrS c (.dupStr x y) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.dupStr x y) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases hy : has c.live y = true
  · by_cases hb : bindableS c x = true
    · simp [hy, hb] at hc
      subst c'
      have hxm : y ∈ c.live := has_eq_true.mp hy
      have hx : x ∉ c.live := by
        unfold bindableS at hb
        exact has_eq_false.mp (by simpa using hb)
      obtain ⟨o, ho, hlen⟩ := hw.live_obj y hxm
      have hxy : x ≠ y := fun h => hx (h ▸ hxm)
      have hyx : y ≠ x := fun h => hx (h ▸ hxm)
      let s' : SState :=
        { heap := s.heap.setStr (s.env y) { o with rc := o.rc + 1 },
          env := (s.setVar x (s.env y)).env }
      refine ⟨s', ?_, ?_⟩
      · simp [stepS, ho, s']
      · refine ⟨?_, ?_, ?_, ?_, ?_⟩
        · simpa [SCState.addLive] using nodup_addVar hw.live_nodup (x := x)
        · intro z hz
          rw [SCState.addLive, mem_addVar] at hz
          rcases hz with rfl | hz
          · -- 新引用 x
            refine ⟨{ o with rc := o.rc + 1 }, ?_, ?_⟩
            · simp [s', SState.setVar]
            · simp [SCState.addLive, lenOfS_setLenS_self, hlen]
          · obtain ⟨oz, hoz, hlenz⟩ := hw.live_obj z hz
            have hzx : z ≠ x := fun h => hx (h ▸ hz)
            by_cases hzy : s.env z = s.env y
            · -- 别名：堆对象被 retain，但字节不变
              have hoo : o = oz := by
                have hz1 : s.heap.strs (s.env z) = some o := by simpa [hzy] using ho
                rw [hz1] at hoz
                exact Option.some.inj hoz
              subst oz
              refine ⟨{ o with rc := o.rc + 1 }, ?_, ?_⟩
              · simp [s', SState.setVar, hzy]
              · simp only [SCState.addLive]
                rw [lenOfS_setLenS_ne c.slen x z (lenOfS c.slen y) hzx]
                exact hlenz
            · refine ⟨oz, ?_, ?_⟩
              · simp [s', SState.setVar, hzy, hzx, hoz]
              · simp only [SCState.addLive]
                rw [lenOfS_setLenS_ne c.slen x z (lenOfS c.slen y) hzx]
                exact hlenz
        · intro a oa hoa
          by_cases ha : a = s.env y
          · subst ha
            simp [s', SState.setVar] at hoa
            have hnew : oa = { o with rc := o.rc + 1 } := by simpa using hoa.symm
            subst hnew
            have hrc := hw.rc_spec (s.env y) o ho
            rw [hrc]
            have hadd := refCount_addVar_self (l := c.live) (env := s.env) (x := x)
              (a := s.env y) hx
            simpa [SCState.addLive, s', SState.setVar] using hadd.symm
          · have hoold : s.heap.strs a = some oa := by
              simpa [s', SState.setVar, ha] using hoa
            rw [hw.rc_spec a oa hoold]
            have hadd := refCount_addVar_ne (l := c.live) (env := s.env) (x := x)
              (a := s.env y) (b := a) hx ha
            simpa [SCState.addLive, s', SState.setVar] using hadd.symm
        · intro a oa hoa
          by_cases ha : a = s.env y
          · subst ha
            simp [s', SState.setVar] at hoa
            have hnew : oa = { o with rc := o.rc + 1 } := by simpa using hoa.symm
            subst hnew
            simp
          · have hoold : s.heap.strs a = some oa := by
              simpa [s', SState.setVar, ha] using hoa
            exact hw.rc_pos a oa hoold
        · intro a oa hoa
          by_cases ha : a = s.env y
          · subst ha
            simp [s', SState.setVar, SHeap.setStr]
            have := hw.addr_lt_next (s.env y) o ho
            omega
          · have hoold : s.heap.strs a = some oa := by
              simpa [s', SState.setVar, ha] using hoa
            have := hw.addr_lt_next a oa hoold
            simp [s', SHeap.setStr]
            omega
    · simp [hy, hb] at hc
  · simp [hy] at hc

/-- `releaseStr`（drop）保持良构。 -/
theorem step_releaseStr {c : SCState} {s : SState} {x : Nat} {c' : SCState}
    (hc : checkInstrS c (.releaseStr x) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.releaseStr x) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases hx : has c.live x = true
  · simp [hx] at hc
    subst c'
    have hxm : x ∈ c.live := has_eq_true.mp hx
    obtain ⟨o, ho, hlen⟩ := hw.live_obj x hxm
    have hrcpos := hw.rc_pos (s.env x) o ho
    have hcount : refCount c.live s.env (s.env x) = o.rc :=
      (hw.rc_spec (s.env x) o ho).symm
    by_cases hrc1 : o.rc = 1
    · -- 最后一个引用：释放对象
      let s' : SState := { s with heap := s.heap.freeStr (s.env x) }
      have hcount1 : refCount c.live s.env (s.env x) = 1 := by
        rw [← hw.rc_spec (s.env x) o ho]
        exact hrc1
      refine ⟨s', ?_, ?_⟩
      · simp [stepS, ho, hrc1, s']
      · refine ⟨?_, ?_, ?_, ?_, ?_⟩
        · simpa [SCState.removeLive] using nodup_eraseVar hw.live_nodup (x := x)
        · intro y hy
          rw [SCState.removeLive, mem_eraseVar] at hy
          obtain ⟨hyl, hyx⟩ := hy
          obtain ⟨oy, hoy, hleny⟩ := hw.live_obj y hyl
          have hne : s.env y ≠ s.env x := by
            intro heq
            have huniq := refCount_one_unique hw.live_nodup hxm rfl hcount1
            exact hyx (huniq y hyl heq)
          refine ⟨oy, ?_, ?_⟩
          · simp [s', SHeap.freeStr, hne, hoy]
          · rw [SCState.removeLive, lenOfS_removeLen_ne c.slen x y hyx]
            exact hleny
        · intro a oa hoa
          have hane : a ≠ s.env x := by
            intro h
            subst h
            simp [s', SHeap.freeStr] at hoa
          have hoold : s.heap.strs a = some oa := by
            simpa [s', SHeap.freeStr, hane] using hoa
          rw [hw.rc_spec a oa hoold]
          have hrem := refCount_removeLive_ne (l := c.live) (env := s.env) (x := x) (a := s.env x)
            (b := a) (by exact fun h => hane h.symm)
          simpa [SCState.removeLive] using hrem.symm
        · intro a oa hoa
          have hane : a ≠ s.env x := by
            intro h
            subst h
            simp [s', SHeap.freeStr] at hoa
          have hoold : s.heap.strs a = some oa := by
            simpa [s', SHeap.freeStr, hane] using hoa
          exact hw.rc_pos a oa hoold
        · intro a oa hoa
          have hane : a ≠ s.env x := by
            intro h
            subst h
            simp [s', SHeap.freeStr] at hoa
          have hoold : s.heap.strs a = some oa := by
            simpa [s', SHeap.freeStr, hane] using hoa
          have := hw.addr_lt_next a oa hoold
          simp [s', SHeap.freeStr]
          omega
    · -- 仍有其它引用：只减计数
      let s' : SState :=
        { s with heap := s.heap.setStr (s.env x) { o with rc := o.rc - 1 } }
      refine ⟨s', ?_, ?_⟩
      · simp [stepS, ho, hrc1, s']
      · refine ⟨?_, ?_, ?_, ?_, ?_⟩
        · simpa [SCState.removeLive] using nodup_eraseVar hw.live_nodup (x := x)
        · intro y hy
          rw [SCState.removeLive, mem_eraseVar] at hy
          obtain ⟨hyl, hyx⟩ := hy
          obtain ⟨oy, hoy, hleny⟩ := hw.live_obj y hyl
          by_cases hzy : s.env y = s.env x
          · -- 别名：对象被减计数，字节不变
            have hoo : o = oy := by
              have hx1 : s.heap.strs (s.env y) = some o := by simpa [hzy] using ho
              rw [hx1] at hoy
              exact Option.some.inj hoy
            subst oy
            refine ⟨{ o with rc := o.rc - 1 }, ?_, ?_⟩
            · simp [s', SState.setVar, hzy]
            · rw [SCState.removeLive, lenOfS_removeLen_ne c.slen x y hyx]
              exact hleny
          · refine ⟨oy, ?_, ?_⟩
            · simp [s', SHeap.setStr, hzy, hoy]
            · rw [SCState.removeLive, lenOfS_removeLen_ne c.slen x y hyx]
              exact hleny
        · intro a oa hoa
          by_cases ha : a = s.env x
          · subst ha
            simp [s', SHeap.setStr] at hoa
            have hnew : oa = { o with rc := o.rc - 1 } := by simpa using hoa.symm
            subst hnew
            have hrem := refCount_removeLive (l := c.live) (env := s.env) (x := x) (a := s.env x) hw.live_nodup hxm rfl
            simp only [SCState.removeLive, s']
            rw [hrem, hcount]
          · have hoold : s.heap.strs a = some oa := by
              simpa [s', SHeap.setStr, ha] using hoa
            rw [hw.rc_spec a oa hoold]
            have hrem := refCount_removeLive_ne (l := c.live) (env := s.env) (x := x) (a := s.env x)
              (b := a) (by exact fun h => ha h.symm)
            simpa [SCState.removeLive] using hrem.symm
        · intro a oa hoa
          by_cases ha : a = s.env x
          · subst ha
            simp [s', SHeap.setStr] at hoa
            have hnew : oa = { o with rc := o.rc - 1 } := by simpa using hoa.symm
            subst hnew
            simp
            omega
          · have hoold : s.heap.strs a = some oa := by
              simpa [s', SHeap.setStr, ha] using hoa
            exact hw.rc_pos a oa hoold
        · intro a oa hoa
          by_cases ha : a = s.env x
          · subst ha
            simp [s', SHeap.setStr]
            have := hw.addr_lt_next (s.env x) o ho
            omega
          · have hoold : s.heap.strs a = some oa := by
              simpa [s', SHeap.setStr, ha] using hoa
            have := hw.addr_lt_next a oa hoold
            simp [s', SHeap.setStr]
            omega
  · simp [hx] at hc

/-- `concatStr` 保持良构。 -/
theorem step_concatStr {c : SCState} {s : SState} {x a b : Nat} {c' : SCState}
    (hc : checkInstrS c (.concatStr x a b) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.concatStr x a b) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases ha : has c.live a = true
  · by_cases hb : has c.live b = true
    · by_cases hx : bindableS c x = true
      · simp [ha, hb, hx] at hc
        subst c'
        have ham : a ∈ c.live := has_eq_true.mp ha
        have hbm : b ∈ c.live := has_eq_true.mp hb
        have hxn : x ∉ c.live := by
          unfold bindableS at hx
          exact has_eq_false.mp (by simpa using hx)
        obtain ⟨oa, hoa, hlena⟩ := hw.live_obj a ham
        obtain ⟨ob, hob, hlenb⟩ := hw.live_obj b hbm
        refine ⟨s.allocStrTo x (oa.bytes ++ ob.bytes), ?_, ?_⟩
        · simp [stepS, hoa, hob]
        refine ⟨?_, ?_, ?_, ?_, ?_⟩
        · simpa [SCState.addLive] using nodup_addVar hw.live_nodup (x := x)
        · intro y hy
          rw [SCState.addLive, mem_addVar] at hy
          rcases hy with rfl | hy
          · refine ⟨{ rc := 1, bytes := oa.bytes ++ ob.bytes }, ?_, ?_⟩
            · simp [SState.allocStrTo, SHeap.allocStr, SState.setVar]
            · simp [SCState.addLive, lenOfS_setLenS_self, hlena, hlenb]
          · obtain ⟨oy, hoy, hleny⟩ := hw.live_obj y hy
            have hyx : y ≠ x := fun h => hxn (h ▸ hy)
            have hne : s.env y ≠ s.heap.next := by
              have := hw.addr_lt_next (s.env y) oy hoy
              omega
            refine ⟨oy, ?_, ?_⟩
            · simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, hne, hyx] using hoy
            · rw [SCState.addLive, lenOfS_setLenS_ne c.slen x y (lenOfS c.slen a + lenOfS c.slen b) hyx]
              exact hleny
        · intro p op hop
          by_cases hp : p = s.heap.next
          · subst hp
            simp [SState.allocStrTo, SHeap.allocStr, SState.setVar] at hop
            have hnew : op = { rc := 1, bytes := oa.bytes ++ ob.bytes } := by simpa using hop.symm
            subst hnew
            have hzero : refCount c.live s.env s.heap.next = 0 :=
              refCount_zero_of_lt (live_addr_lt_next hw)
            change 1 = refCount (addVar c.live x)
              (fun y => if y = x then s.heap.next else s.env y) s.heap.next
            rw [refCount_addVar_self (l := c.live) (env := s.env) (x := x)
                  (a := s.heap.next) hxn, hzero]
          · have hoold : s.heap.strs p = some op := by
              simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, hp] using hop
            rw [hw.rc_spec p op hoold]
            have hadd := refCount_addVar_ne (l := c.live) (env := s.env) (x := x)
              (a := s.heap.next) (b := p) hxn hp
            simpa [SCState.addLive, SState.allocStrTo, SState.setVar, SHeap.allocStr] using hadd.symm
        · intro p op hop
          by_cases hp : p = s.heap.next
          · subst hp
            simp [SState.allocStrTo, SHeap.allocStr, SState.setVar] at hop
            have hnew : op = { rc := 1, bytes := oa.bytes ++ ob.bytes } := by simpa using hop.symm
            subst hnew
            simp
          · have hoold : s.heap.strs p = some op := by
              simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, hp] using hop
            exact hw.rc_pos p op hoold
        · intro p op hop
          by_cases hp : p = s.heap.next
          · subst hp
            simp [SState.allocStrTo, SHeap.allocStr]
          · have hoold : s.heap.strs p = some op := by
              simpa [SState.allocStrTo, SHeap.allocStr, SState.setVar, hp] using hop
            have := hw.addr_lt_next p op hoold
            simp [SState.allocStrTo, SHeap.allocStr]
            omega
      · simp [ha, hb, hx] at hc
    · simp [ha, hb] at hc
  · simp [ha] at hc

/-- 标量写入类指令（`strLen`/`strGet`/`scalSet`）保持良构：堆与 live 表不变，
    只写一个非 live 变量。 -/
theorem wf_setScalar {c : SCState} {s : SState} {x v : Nat}
    (hx : x ∉ c.live) (hw : SStrWF c s) :
    SStrWF c (s.setVar x v) := by
  refine ⟨hw.live_nodup, ?_, ?_, ?_, ?_⟩
  · intro y hy
    obtain ⟨o, ho, hlen⟩ := hw.live_obj y hy
    have hyx : y ≠ x := fun h => hx (h ▸ hy)
    exact ⟨o, by simpa [SState.setVar, hyx] using ho, by simpa [SState.setVar, hyx] using hlen⟩
  · intro p o ho
    rw [hw.rc_spec p o ho]
    apply refCount_congr
    intro y hy
    have hyx : y ≠ x := fun h => hx (h ▸ hy)
    simp [SState.setVar, hyx]
  · intro p o ho
    exact hw.rc_pos p o ho
  · intro p o ho
    exact hw.addr_lt_next p o ho

theorem step_strLen {c : SCState} {s : SState} {x a : Nat} {c' : SCState}
    (hc : checkInstrS c (.strLen x a) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.strLen x a) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases ha : has c.live a = true
  · by_cases hx : bindableS c x = true
    · simp [ha, hx] at hc
      subst c'
      have ham : a ∈ c.live := has_eq_true.mp ha
      have hxn : x ∉ c.live := by
        unfold bindableS at hx
        exact has_eq_false.mp (by simpa using hx)
      obtain ⟨o, ho, hlen⟩ := hw.live_obj a ham
      refine ⟨s.setVar x o.bytes.length, ?_, ?_⟩
      · simp [stepS, ho]
      · exact wf_setScalar hxn hw
    · simp [ha, hx] at hc
  · simp [ha] at hc

theorem step_strGet {c : SCState} {s : SState} {x a i : Nat} {c' : SCState}
    (hc : checkInstrS c (.strGet x a i) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.strGet x a i) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases ha : has c.live a = true
  · by_cases hx : bindableS c x = true
    · by_cases hi : i < lenOfS c.slen a
      · simp [ha, hx, hi] at hc
        subst c'
        have ham : a ∈ c.live := has_eq_true.mp ha
        have hxn : x ∉ c.live := by
          unfold bindableS at hx
          exact has_eq_false.mp (by simpa using hx)
        obtain ⟨o, ho, hlen⟩ := hw.live_obj a ham
        have hi' : i < o.bytes.length := by
          rw [hlen]
          exact hi
        refine ⟨s.setVar x o.bytes[i], ?_, ?_⟩
        · simp [stepS, ho, List.getElem?_eq_some_iff.mpr ⟨hi', rfl⟩]
        · exact wf_setScalar hxn hw
      · simp [ha, hx, hi] at hc
    · simp [ha, hx] at hc
  · simp [ha] at hc

theorem step_scalSet {c : SCState} {s : SState} {x v : Nat} {c' : SCState}
    (hc : checkInstrS c (.scalSet x v) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.scalSet x v) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases hx : bindableS c x = true
  · simp [hx] at hc
    subst c'
    have hxn : x ∉ c.live := by
      unfold bindableS at hx
      exact has_eq_false.mp (by simpa using hx)
    exact ⟨s.setVar x v, rfl, wf_setScalar hxn hw⟩
  · simp [hx] at hc

/-- `cloneStr`：按值复制字符串（新分配，rc=1）。 -/
theorem step_cloneStr {c : SCState} {s : SState} {x a : Nat} {c' : SCState}
    (hc : checkInstrS c (.cloneStr x a) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.cloneStr x a) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases ha : has c.live a = true
  · by_cases hx : bindableS c x = true
    · simp [ha, hx] at hc
      subst c'
      have ham : a ∈ c.live := has_eq_true.mp ha
      have hxn : x ∉ c.live := by
        unfold bindableS at hx
        exact has_eq_false.mp (by simpa using hx)
      obtain ⟨o, ho, hlen⟩ := hw.live_obj a ham
      have hnewcheck : checkInstrS c (.newStr x o.bytes) =
          some (c.addLive x o.bytes.length) := by simp [checkInstrS, hx]
      obtain ⟨s', hstep, hwf⟩ := step_newStr hnewcheck hw
      refine ⟨s', ?_, ?_⟩
      · simpa [stepS, ho] using hstep
      · simpa [hlen] using hwf
    · simp [ha, hx] at hc
  · simp [ha] at hc

/-- `strEq`：比较两个字符串的内容（值相等），不改变所有权。 -/
theorem step_strEq {c : SCState} {s : SState} {x a b : Nat} {c' : SCState}
    (hc : checkInstrS c (.strEq x a b) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.strEq x a b) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases ha : has c.live a = true
  · by_cases hb : has c.live b = true
    · by_cases hx : bindableS c x = true
      · simp [ha, hb, hx] at hc
        subst c'
        have ham : a ∈ c.live := has_eq_true.mp ha
        have hbm : b ∈ c.live := has_eq_true.mp hb
        have hxn : x ∉ c.live := by
          unfold bindableS at hx
          exact has_eq_false.mp (by simpa using hx)
        obtain ⟨oa, hoa, _⟩ := hw.live_obj a ham
        obtain ⟨ob, hob, _⟩ := hw.live_obj b hbm
        refine ⟨s.setVar x (if oa.bytes = ob.bytes then 1 else 0), ?_, ?_⟩
        · simp [stepS, hoa, hob]
        · exact wf_setScalar hxn hw
      · simp [ha, hb, hx] at hc
    · simp [ha, hb] at hc
  · simp [ha] at hc

/-- `strIsEmpty`：内容是否为空，不改变所有权。 -/
theorem step_strIsEmpty {c : SCState} {s : SState} {x a : Nat} {c' : SCState}
    (hc : checkInstrS c (.strIsEmpty x a) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.strIsEmpty x a) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases ha : has c.live a = true
  · by_cases hx : bindableS c x = true
    · simp [ha, hx] at hc
      subst c'
      have ham : a ∈ c.live := has_eq_true.mp ha
      have hxn : x ∉ c.live := by
        unfold bindableS at hx
        exact has_eq_false.mp (by simpa using hx)
      obtain ⟨o, ho, _⟩ := hw.live_obj a ham
      refine ⟨s.setVar x (if o.bytes = [] then 1 else 0), ?_, ?_⟩
      · simp [stepS, ho]
      · exact wf_setScalar hxn hw
    · simp [ha, hx] at hc
  · simp [ha] at hc

/-- `repeatStr`：按值重复字符串 `n` 次。 -/
theorem step_repeatStr {c : SCState} {s : SState} {x a n : Nat} {c' : SCState}
    (hc : checkInstrS c (.repeatStr x a n) = some c') (hw : SStrWF c s) :
    ∃ s', stepS s (.repeatStr x a n) = some s' ∧ SStrWF c' s' := by
  simp only [checkInstrS] at hc
  by_cases ha : has c.live a = true
  · by_cases hx : bindableS c x = true
    · simp [ha, hx] at hc
      subst c'
      have ham : a ∈ c.live := has_eq_true.mp ha
      obtain ⟨o, ho, hlen⟩ := hw.live_obj a ham
      have hcl : checkInstrS c (.newStr x (repeatBytes n o.bytes)) =
          some (c.addLive x (n * lenOfS c.slen a)) := by
        simp [checkInstrS, hx, repeatBytes_length, hlen]
      obtain ⟨s', hstep, hwf⟩ := step_newStr hcl hw
      refine ⟨s', ?_, ?_⟩
      · simpa [stepS, ho] using hstep
      · exact hwf
    · simp [ha, hx] at hc
  · simp [ha] at hc

theorem stepS_safe {c : SCState} {s : SState} {i : SInstr} {c' : SCState}
    (hc : checkInstrS c i = some c') (hw : SStrWF c s) :
    ∃ s', stepS s i = some s' ∧ SStrWF c' s' := by
  cases i with
  | newStr x bs => exact step_newStr hc hw
  | dupStr x y => exact step_dupStr hc hw
  | releaseStr x => exact step_releaseStr hc hw
  | concatStr x a b => exact step_concatStr hc hw
  | cloneStr x a => exact step_cloneStr hc hw
  | strEq x a b => exact step_strEq hc hw
  | strIsEmpty x a => exact step_strIsEmpty hc hw
  | repeatStr x a n => exact step_repeatStr hc hw
  | strLen x a => exact step_strLen hc hw
  | strGet x a i => exact step_strGet hc hw
  | scalSet x v => exact step_scalSet hc hw

theorem nilBS_eq_true {l : List Nat} : nilBS l = true ↔ l = [] := by
  cases l <;> simp [nilBS]

/-- 检查器合法的字符串程序不会出错，并保持良构。 -/
theorem runProgS_safe (c : SCState) (s : SState) :
    ∀ (prog : List SInstr) (c' : SCState),
      checkProgS c prog = some c' → SStrWF c s →
      ∃ s', runProgS s prog = some s' ∧ SStrWF c' s' := by
  intro prog
  induction prog generalizing c s with
  | nil =>
      intro c' hc hw
      simp [checkProgS] at hc
      subst c'
      exact ⟨s, rfl, hw⟩
  | cons i rest ih =>
      intro c' hc hw
      simp only [checkProgS] at hc
      cases hci : checkInstrS c i with
      | none => simp [hci] at hc
      | some c1 =>
          simp [hci] at hc
          obtain ⟨s1, hstep, hw1⟩ := stepS_safe hci hw
          obtain ⟨s2, hrun, hw2⟩ := ih c1 s1 c' hc hw1
          exact ⟨s2, by simp [runProgS, hstep, hrun], hw2⟩

/-- 出口无引用 ⇒ 堆中没有任何字符串对象（无泄漏）。 -/
theorem SStrWF.live_empty_heap {c : SCState} {s : SState}
    (hw : SStrWF c s) (hl : c.live = []) :
    ∀ a o, s.heap.strs a = some o → False := by
  intro a o ho
  have hrc := hw.rc_spec a o ho
  have hpos := hw.rc_pos a o ho
  rw [hl] at hrc
  simp [refCount] at hrc
  omega

/-- 模块 soundness：检查通过 ⇒ 执行成功，出口没有任何字符串对象。 -/
theorem checkModuleS_sound {m : SModule} (h : checkModuleS m = true) :
    ∃ s, runModuleS m = some (s.env m.mainResult, s) ∧
      (∀ a o, s.heap.strs a = some o → False) := by
  simp only [checkModuleS] at h
  split at h
  · rename_i c hc
    have hl : c.live = [] := nilBS_eq_true.mp h
    obtain ⟨s, hrun, hw⟩ := runProgS_safe SCState.empty initS m.main c hc SStrWF.initial
    refine ⟨s, by simp [runModuleS, hrun], ?_⟩
    exact hw.live_empty_heap hl
  · simp at h
end NsoarVer.CoreStr
