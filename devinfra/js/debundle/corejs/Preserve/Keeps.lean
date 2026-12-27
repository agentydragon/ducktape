module

public import CoreJS.Preserve.Objects
public import CoreJS.Heap.Layout

@[expose] public section

/-!
# One judgement for everything the checker needs from the evaluator

`Keeps V m m'` compares a computation `m` with a version `m'` of it that has a larger step bound, from a state whose
visible regions `V` refer only to visible regions (`Inv`). Unless `m` runs out of steps, `m'` does the same. When `m`
returns or throws, its result and state again refer only to visible regions, and `Step` relates the two states.

Each operation of the model has one rule for it, `op.keeps`. Instances give the separate facts: `V = fun _ => True`
makes a larger bound harmless in every state, and `m' = m` gives the frame.
-/

namespace CoreJS

variable {W : World}

/-- What visible regions and the host refer to is visible. -/
structure Closed (V : Nat → Prop) (s : State W) : Prop where
  handed : Visible V s.world.handed
  objs : ∀ a, V a.region → Visible V (s.objAt a)
  cells : ∀ a, V a.region → Visible V (s.cellAt a)

/-- The next allocation goes to a visible region too. -/
structure Inv (V : Nat → Prop) (s : State W) : Prop extends Closed V s where
  region : V s.region

theorem Inv.all (s : State W) : Inv (fun _ => True) s :=
  ⟨⟨.all _, fun _ _ => .all _, fun _ _ => .all _⟩, trivial⟩

instance : HasVisible (State W) := ⟨Inv, Inv.all⟩

/-- A step from `s` to `t`: hidden regions are the same, writable bindings stay writable, and objects and bindings
stay where they are. -/
structure Step (V : Nat → Prop) (s t : State W) : Prop where
  heap : ∀ r, ¬V r → t.heap[r]? = s.heap[r]?
  cells : ∀ r, ¬V r → t.cells[r]? = s.cells[r]?
  region : t.region = s.region
  writable : ∀ a, Writable s a → Writable t a
  layout : SameLayout s t

theorem Step.of_stores {V : Nat → Prop} {s t : State W} (heap : t.heap = s.heap) (cells : t.cells = s.cells)
    (region : t.region = s.region) : Step V s t :=
  ⟨fun _ _ => by rw [heap], fun _ _ => by rw [cells], region,
    fun a ⟨old, h⟩ => ⟨old, by simpa only [State.cellAt, cells] using h⟩, .of_stores heap cells⟩

theorem Step.refl {V : Nat → Prop} (s : State W) : Step V s s := .of_stores rfl rfl rfl

theorem Step.trans {V : Nat → Prop} {s t u : State W} (h : Step V s t) (h' : Step V t u) : Step V s u :=
  ⟨fun r hidden => (h'.heap r hidden).trans (h.heap r hidden),
    fun r hidden => (h'.cells r hidden).trans (h.cells r hidden), h'.region.trans h.region,
    fun a w => h'.writable a (h.writable a w), h.layout.trans h'.layout h.region⟩

section rules

variable {α β : Type} [HasVisible α] [HasVisible β] {V : Nat → Prop}

/-- The outcome of a computation that started in `s`. -/
def Res.Kept (V : Nat → Prop) (s : State W) : Res W α → Prop
  | .ok a t => Visible V a ∧ Inv V t ∧ Step V s t
  | .throw v t => Visible V v ∧ Inv V t ∧ Step V s t
  | .unknown .. | .fuel | .violated _ => True

def Keeps (V : Nat → Prop) (m m' : M W α) : Prop :=
  ∀ s, Inv V s → (m s = .fuel ∨ m' s = m s) ∧ (m s).Kept V s

theorem Keeps.pure {a : α} (h : Visible V a) : Keeps (W := W) V (Pure.pure a) (Pure.pure a) :=
  fun s inv => ⟨.inr rfl, h, inv, .refl s⟩

theorem Keeps.bind {m m' : M W α} {f f' : α → M W β} (h : Keeps V m m')
    (next : ∀ a, Visible V a → Keeps V (f a) (f' a)) : Keeps V (m >>= f) (m' >>= f') := by
  intro s inv
  obtain ⟨same, kept⟩ := h s inv
  simp only [M.bind_apply]
  cases run : m s with
  | ok a t =>
    simp only [run, Res.Kept, reduceCtorEq, false_or] at same kept
    obtain ⟨same', kept'⟩ := next a kept.1 t kept.2.1
    refine ⟨by rw [same]; exact same', ?_⟩
    cases rest : f a t <;> simp only [rest, Res.Kept] at kept' ⊢
    all_goals exact ⟨kept'.1, kept'.2.1, kept.2.2.trans kept'.2.2⟩
  | throw v t => rw [run] at kept; simp only [run, reduceCtorEq, false_or] at same; exact ⟨by simp [same], kept⟩
  | fuel => simp [Res.Kept]
  | _ => simp only [run, reduceCtorEq, false_or] at same; exact ⟨by simp [same], trivial⟩

theorem Keeps.ite {c : Prop} [Decidable c] {m m' n n' : M W α} (yes : c → Keeps V m m') (no : ¬c → Keeps V n n') :
    Keeps V (if c then m else n) (if c then m' else n') := by
  split
  · exact yes ‹_›
  · exact no ‹_›

theorem Keeps.map {m m' : M W α} {f : α → β} (h : Keeps V m m') (next : ∀ a, Visible V a → Visible V (f a)) :
    Keeps V (f <$> m) (f <$> m') :=
  h.bind fun a ha => .pure (next a ha)

theorem Keeps.discard {m m' : M W α} (h : Keeps V m m') : Keeps V (discard m) (discard m') :=
  h.map fun _ _ => trivial

theorem Keeps.attempt {m m' : M W α} (h : Keeps V m m') : Keeps V (attempt m) (attempt m') := by
  intro s inv
  obtain ⟨same, kept⟩ := h s inv
  unfold CoreJS.attempt
  cases run : m s <;> simp only [run, reduceCtorEq, false_or] at same kept <;> try simp only [same]
  all_goals exact ⟨by simp, kept⟩

/-- A computation that only looks at the state. -/
theorem Keeps.read {m : M W α} (h : ∀ s, Inv V s → match m s with
    | .ok a t => Visible V a ∧ t = s
    | .throw v t => Visible V v ∧ t = s
    | _ => True) : Keeps V m m := by
  intro s inv
  have := h s inv
  refine ⟨.inr rfl, ?_⟩
  cases run : m s <;> simp only [run, Res.Kept] at this ⊢
  all_goals obtain ⟨visible, rfl⟩ := this; exact ⟨visible, inv, .refl _⟩

theorem Keeps.rfl' {m : M W α} (h : ∀ s, Inv V s → (m s).Kept V s) : Keeps V m m := fun s inv => ⟨.inr rfl, h s inv⟩

end rules

end CoreJS

end
