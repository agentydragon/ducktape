module

public import CoreJS.State.Basic

@[expose] public section

/-! What every step of the evaluator keeps of the stores, whatever it can reach. -/

namespace CoreJS

variable {W : World}

/-- An initialized, mutable binding: a `var` write to it succeeds. -/
def Writable (s : State W) (a : Addr) : Prop :=
  ∃ old, s.cellAt a = some { value := some old, mutable := true }

/-- The binding at `a` is initialized and mutable in `s`. -/
def writableAt {w : World} (s : State w) (a : Addr) : Bool :=
  (s.cellAt a).any fun b => b.value.isSome && b.mutable

theorem writable_of_writableAt {w : World} {s : State w} {a : Addr} (h : writableAt s a = true) :
    Writable s a := by
  unfold writableAt at h
  cases hc : s.cellAt a with
  | none => simp [hc] at h
  | some b =>
    obtain ⟨value, mutable⟩ := b
    simp only [hc, Option.any_some, Bool.and_eq_true] at h
    obtain ⟨⟨old, rfl⟩, rfl⟩ := And.intro (Option.isSome_iff_exists.mp h.1) h.2
    exact ⟨old, hc⟩

/-- The number of objects and bindings in each region, except the one that allocates, and the
existence and mutability of every binding. These survive any run, whatever it can reach. -/
structure SameLayout (s t : State W) : Prop where
  rows : ∀ r, r ≠ s.region → (t.heap[r]?).map Array.size = (s.heap[r]?).map Array.size ∧
    (t.cells[r]?).map Array.size = (s.cells[r]?).map Array.size
  bindings : ∀ a b, s.cellAt a = some b → ∃ v, t.cellAt a = some ⟨v, b.mutable⟩

theorem SameLayout.of_stores {s t : State W} (heap : t.heap = s.heap) (cells : t.cells = s.cells) :
    SameLayout s t :=
  ⟨fun _ _ => by simp only [heap, cells, and_self], fun _ b h => ⟨b.value, by
    simpa only [State.cellAt, cells] using h⟩⟩

theorem SameLayout.trans {s t u : State W} (h : SameLayout s t) (h' : SameLayout t u)
    (region : t.region = s.region) : SameLayout s u :=
  ⟨fun r ne =>
      ⟨((h'.rows r (region ▸ ne)).1).trans (h.rows r ne).1, ((h'.rows r (region ▸ ne)).2).trans (h.rows r ne).2⟩,
    fun a b found => by
      obtain ⟨v, mid⟩ := h.bindings a b found
      exact h'.bindings a ⟨v, b.mutable⟩ mid⟩

end CoreJS

end
