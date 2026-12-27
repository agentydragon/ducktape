module

public import CoreJS.Preserve.Intrinsics
public import CoreJS.Preserve.Walk

public section

/-! # `Keeps` for the operations that touch the state directly -/

namespace CoreJS

variable {W : World} {α : Type} [HasVisible α] {V : Nat → Prop}

theorem getState.keeps : Keeps (W := W) V getState getState := .read fun _ inv => ⟨inv, rfl⟩
theorem throwVal.keeps {v : Val} (h : Visible V v) : Keeps (W := W) (α := α) V (throwVal v) (throwVal v) :=
  .read fun _ _ => ⟨h, rfl⟩
theorem unknown.keeps {why : String} : Keeps (W := W) (α := α) V (unknown why) (unknown why) := .read fun _ _ => trivial
theorem resourceLimit.keeps {bound : ResourceLimit} :
    Keeps (W := W) (α := α) V (resourceLimit bound) (resourceLimit bound) := .read fun _ _ => trivial
theorem worldUnknown.keeps {why : String} : Keeps (W := W) (α := α) V (worldUnknown why) (worldUnknown why) :=
  .read fun _ _ => trivial
theorem outOfFuel.keeps {m : M W α} : Keeps V outOfFuel m := fun _ _ => ⟨.inl rfl, trivial⟩
theorem violate.keeps {promise : String} : Keeps (W := W) (α := α) V (violate promise) (violate promise) :=
  .read fun _ _ => trivial

keeps_rule throwErr
keeps_rule lift

/-! ## Reading -/

theorem Inv.objAt {s : State W} (inv : Inv V s) {a : Addr} (h : V a.region) : Visible V (s.objAt a) := inv.objs a h
theorem Inv.cellAt {s : State W} (inv : Inv V s) {a : Addr} (h : V a.region) : Visible V (s.cellAt a) := inv.cells a h
theorem Visible.objAt {s : State W} (h : Visible V s) {a : Addr} (at_a : V a.region) : Visible V (s.objAt a) := h.objs a at_a
theorem Visible.cellAt {s : State W} (h : Visible V s) {a : Addr} (at_a : V a.region) : Visible V (s.cellAt a) :=
  h.cells a at_a
grind_pattern Inv.objAt => Inv V s, s.objAt a
grind_pattern Inv.cellAt => Inv V s, s.cellAt a
grind_pattern Visible.objAt => Visible V s, s.objAt a
grind_pattern Visible.cellAt => Visible V s, s.cellAt a

theorem inspectProxy.keeps {v : Val} (h : Visible V v) : Keeps (W := W) V (inspectProxy v) (inspectProxy v) :=
  .read fun s inv => ⟨by
    cases v <;> simp only [State.proxyOf, visible_none]
    rename_i a
    cases found : s.objAt a <;> grind, rfl⟩

theorem getNonProxyObj.keeps {a : Addr} (h : V a.region) : Keeps (W := W) V (getNonProxyObj a) (getNonProxyObj a) :=
  .read fun s inv => by unfold getNonProxyObj; grind [unknown]

/-! ## Writing -/

section stores

variable {β : Type}

/-- The stored value at `a` in a heap or in the binding store. -/
private abbrev at? (rows : Array (Array β)) (a : Addr) : Option β := (rows[a.region]?).bind (·[a.index]?)

private theorem at?_modify {rows : Array (Array β)} {f : β → β} {a b : Addr} :
    at? (rows.modify a.region (·.modify a.index f)) b = if b = a then (at? rows a).map f else at? rows b := by
  obtain ⟨r, i⟩ := a; obtain ⟨r', i'⟩ := b
  simp only [at?, Array.getElem?_modify, Addr.mk.injEq]
  by_cases hr : r = r'
  · subst hr
    cases rows[r]? with
    | none => simp
    | some row => by_cases hi : i = i' <;> simp [Array.getElem?_modify, hi, eq_comm]
  · have : ¬(r' = r ∧ i' = i) := fun h => hr h.1.symm
    simp [hr, this]

private theorem at?_push {rows : Array (Array β)} {row : Array β} {x y : β} {r : Nat} {b : Addr}
    (found : rows[r]? = some row) (h : at? (rows.set! r (row.push x)) b = some y) :
    y = x ∨ at? rows b = some y := by
  obtain ⟨r', i⟩ := b
  simp only [at?, Array.set!_eq_setIfInBounds, Array.getElem?_setIfInBounds] at h ⊢
  grind

private theorem at?_push_old {rows : Array (Array β)} {row : Array β} {x y : β} {r : Nat} {b : Addr}
    (found : rows[r]? = some row) (h : at? rows b = some y) : at? (rows.set! r (row.push x)) b = some y := by
  obtain ⟨r', i⟩ := b
  simp only [at?, Array.set!_eq_setIfInBounds, Array.getElem?_setIfInBounds] at h ⊢
  grind

end stores

theorem modifyObj.keeps {a : Addr} {f : Obj → Obj} (h : V a.region) (hf : Visible V f) :
    Keeps (W := W) V (modifyObj a f) (modifyObj a f) :=
  .rfl' fun s inv => by
    refine ⟨trivial, ⟨⟨inv.handed, fun b hb => ?_, inv.cells⟩, inv.region⟩,
      ⟨fun r hidden => ?_, fun _ _ => rfl, rfl, fun _ w => w, ⟨fun r _ => ⟨?_, rfl⟩, fun _ b h => ⟨b.value, h⟩⟩⟩⟩
    · have := inv.objs a h
      have := inv.objs b hb
      show Visible V (at? _ b)
      rw [at?_modify]
      split
      · exact .optionMap fun o found => hf o (inv.objs a h o found)
      · assumption
    · rw [Array.getElem?_modify, ite_eq_right]; rintro rfl; exact hidden h
    · rw [Array.getElem?_modify]; split <;> simp [Function.comp_def]

theorem initializeObj.keeps {a : Addr} {f : Obj → Obj} (h : V a.region) (hf : Visible V f) :
    Keeps (W := W) V (initializeObj a f) (initializeObj a f) :=
  .rfl' fun s inv => by
    unfold initializeObj
    split
    · exact (modifyObj.keeps h hf s inv).2
    · exact ⟨trivial, inv, .refl s⟩

theorem Visible.withWrite {f : Obj → Obj} {o : Obj} (h : Visible V (f o)) : Visible V (o.withWrite f) := by
  unfold Obj.withWrite
  split <;> grind

theorem writeObj.keeps {a : Addr} {f : Obj → Obj} (h : V a.region) (hf : Visible V f) :
    Keeps (W := W) V (writeObj a f) (writeObj a f) :=
  .rfl' fun s inv => by
    unfold writeObj
    split
    · trivial
    · split
      · trivial
      · exact (modifyObj.keeps h (fun o ho => (hf o ho).withWrite) s inv).2

theorem alloc.keeps {o : Obj} (h : Visible V o) : Keeps (W := W) V (alloc o) (alloc o) :=
  .rfl' fun s inv => by
    unfold alloc
    split
    · rename_i row found
      refine ⟨inv.region, ⟨⟨inv.handed, fun b hb x hx => ?_, inv.cells⟩, inv.region⟩,
        ⟨fun r hidden => ?_, fun _ _ => rfl, rfl, fun _ w => w, ⟨fun r ne => ⟨?_, rfl⟩, fun _ b h => ⟨b.value, h⟩⟩⟩⟩
      · rcases at?_push found hx with rfl | old
        · exact h
        · exact inv.objs b hb x old
      · have : r ≠ s.region := by rintro rfl; exact hidden inv.region
        simp [Array.set!_eq_setIfInBounds, this.symm]
      · simp [Array.set!_eq_setIfInBounds, Ne.symm ne]
    · trivial

theorem newCell.keeps {b : Binding} (h : Visible V b) : Keeps (W := W) V (newCell b) (newCell b) :=
  .rfl' fun s inv => by
    unfold newCell
    split
    · rename_i row found
      have old (a : Addr) (x : Binding) (hx : s.cellAt a = some x) :
          at? (s.cells.set! s.region (row.push b)) a = some x := at?_push_old found hx
      refine ⟨inv.region, ⟨⟨inv.handed, inv.objs, fun b hb x hx => ?_⟩, inv.region⟩,
        ⟨fun _ _ => rfl, fun r hidden => ?_, rfl, fun a ⟨v, w⟩ => ⟨v, old a _ w⟩,
          ⟨fun r ne => ⟨rfl, ?_⟩, fun a b h => ⟨b.value, old a b h⟩⟩⟩⟩
      · rcases at?_push found hx with rfl | old
        · exact h
        · exact inv.cells b hb x old
      · have : r ≠ s.region := by rintro rfl; exact hidden inv.region
        simp [Array.set!_eq_setIfInBounds, this.symm]
      · simp [Array.set!_eq_setIfInBounds, Ne.symm ne]
    · trivial

theorem setCell.keeps {a : Addr} {v : Val} (h : V a.region) (hv : Visible V v) :
    Keeps (W := W) V (setCell a v) (setCell a v) :=
  .rfl' fun s inv => by
    have cell (b : Addr) : (at? (s.cells.modify a.region (·.modify a.index fun b => { b with value := some v })) b) =
        if b = a then (s.cellAt a).map fun b => { b with value := some v } else s.cellAt b := at?_modify
    refine ⟨trivial, ⟨⟨inv.handed, inv.objs, fun b hb => ?_⟩, inv.region⟩,
      ⟨fun _ _ => rfl, fun r hidden => ?_, rfl, fun b ⟨old, w⟩ => ?_, ⟨fun r _ => ⟨rfl, ?_⟩, fun b x hx => ?_⟩⟩⟩
    · show Visible V (at? _ b)
      rw [cell]
      split
      · exact .optionMap fun _ _ => by simp [hv]
      · exact inv.cells b hb
    · rw [Array.getElem?_modify, ite_eq_right]; rintro rfl; exact hidden h
    · by_cases same : b = a
      · subst same; exact ⟨v, (cell b).trans (by simp [w])⟩
      · exact ⟨old, (cell b).trans (by simp [same, w])⟩
    · rw [Array.getElem?_modify]; split <;> simp [Function.comp_def]
    · by_cases same : b = a
      · subst same; exact ⟨some v, (cell b).trans (by simp [hx])⟩
      · exact ⟨x.value, (cell b).trans (by simp [same, hx])⟩

/-- Only the output and the queues change this way. -/
theorem modifyState.keeps {f : State W → State W}
    (h : ∀ s, (f s).heap = s.heap ∧ (f s).cells = s.cells ∧ (f s).region = s.region ∧ (f s).world = s.world) :
    Keeps V (modifyState f) (modifyState f) := by
  refine .rfl' fun s inv => ?_
  obtain ⟨heap, cells, region, world⟩ := h s
  refine ⟨trivial, ⟨⟨world ▸ inv.handed, fun a => ?_, fun a => ?_⟩, region ▸ inv.region⟩, .of_stores heap cells region⟩
  · simpa only [State.objAt, heap] using inv.objs a
  · simpa only [State.cellAt, cells] using inv.cells a

theorem enqueueJobs.keeps {jobs : List Job} : Keeps (W := W) V (enqueueJobs jobs) (enqueueJobs jobs) :=
  .rfl' fun _ inv => ⟨trivial, ⟨⟨inv.handed, inv.objs, inv.cells⟩, inv.region⟩, .of_stores rfl rfl rfl⟩

theorem enqueueJob.keeps {job : Job} : Keeps (W := W) V (enqueueJob job) (enqueueJob job) :=
  .rfl' fun _ inv => ⟨trivial, ⟨⟨inv.handed, inv.objs, inv.cells⟩, inv.region⟩, .of_stores rfl rfl rfl⟩

/-! ## Loops -/

instance {β : Type} [HasVisible β] : HasVisible (ForInStep β) where
  visible V step := Visible V step.value
  all _ := .all _

@[simp, grind =] theorem visible_yield {β : Type} [HasVisible β] {b : β} : Visible V (ForInStep.yield b) ↔ Visible V b := .rfl
@[simp, grind =] theorem visible_done {β : Type} [HasVisible β] {b : β} : Visible V (ForInStep.done b) ↔ Visible V b := .rfl

theorem _root_.List.mapM.keeps {β γ : Type} [HasVisible β] [HasVisible γ] {f f' : β → M W γ} {l : List β}
    (h : ∀ b, Visible V b → Keeps V (f b) (f' b)) (hl : Visible V l) : Keeps V (l.mapM f) (l.mapM f') := by
  induction l with
  | nil => simpa using .pure (by simp)
  | cons b l ih => have := ih (by grind); simp only [List.mapM_cons]; keeps

theorem _root_.List.forM.keeps {β : Type} [HasVisible β] {f f' : β → M W PUnit} {l : List β} (hl : Visible V l)
    (h : ∀ b, Visible V b → Keeps V (f b) (f' b)) : Keeps V (l.forM f) (l.forM f') := by
  induction l with
  | nil => simpa using .pure (by simp)
  | cons b l ih => have := ih (by grind); unfold List.forM; keeps

theorem _root_.ForIn.forIn.keeps {β γ : Type} [HasVisible β] [HasVisible γ] {f f' : β → γ → M W (ForInStep γ)}
    {l : List β} {init : γ} (hl : Visible V l) (hi : Visible V init)
    (h : ∀ b c, Visible V b → Visible V c → Keeps V (f b c) (f' b c)) : Keeps V (forIn l init f) (forIn l init f') := by
  induction l generalizing init with
  | nil => simpa using .pure hi
  | cons b l ih =>
    simp only [List.forIn_cons]
    refine (h b init (by grind) hi).bind fun step seen => ?_
    cases step with
    | done c => exact .pure seen
    | yield c => exact ih (by grind) seen

/-! ## Bindings -/

theorem newCells.keeps {bs : List (Name × Binding)} (h : Visible V bs) :
    Keeps (W := W) V (newCells bs) (newCells bs) := by
  induction bs with
  | nil => exact .pure (by grind)
  | cons b bs ih => have := ih (by grind); obtain ⟨x, b⟩ := b; unfold newCells; keeps

keeps_rule declare

@[grind =] theorem Error.visible_object {proto : Addr} {message : Option JSString} :
    Visible V (Error.object proto message) ↔ V proto.region := by cases message <;> simp [Error.object]

@[grind =] theorem Error.visible_failureObject {proto : Addr} {message : NativeMessage} :
    Visible V (failureObject proto message) ↔ V proto.region := by
  cases message <;> simp [failureObject, Error.object]

keeps_rule Error.raiseNative
keeps_rule readVar
keeps_rule writeVar
keeps_rule initVar
keeps_rule readCell
keeps_rule writeCell

end CoreJS

end
