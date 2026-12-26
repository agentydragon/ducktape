module

public import CoreJS.Modules.ProgramLink

@[expose] public section

/-! Replacing one allocation region of a state. -/

namespace CoreJS

variable {W : World}

/-- `s` with region `r` replaced: its objects by `H`, its bindings by `C`. Nothing else changes. -/
def State.put (s : State W) (r : Nat) (H : Array Obj) (C : Array Binding) : State W :=
  { s with
    heap := s.heap.set! r H, cells := s.cells.set! r C }

theorem set!_getElem? {α : Type} (xs : Array α) (r : Nat) (d : α) (j : Nat) :
    (xs.set! r d)[j]? = if r = j then (if r < xs.size then some d else none) else xs[j]? := by
  simp [Array.set!, Array.getElem?_setIfInBounds]

theorem set!_comm {α : Type} (xs : Array α) {r q : Nat} (h : r ≠ q) (a b : α) :
    (xs.set! r a).set! q b = (xs.set! q b).set! r a := by
  refine Array.ext_getElem? fun j => ?_
  simp only [Array.set!, Array.getElem?_setIfInBounds, Array.size_setIfInBounds]
  by_cases hr : r = j <;> by_cases hq : q = j
  · exact absurd (hr.trans hq.symm) h
  all_goals simp [hr, hq]

theorem State.cellAt_put (s : State W) (r : Nat) (H : Array Obj) (C : Array Binding) (c : Addr) :
    (s.put r H C).cellAt c =
      if c.region = r then (if r < s.cells.size then C[c.index]? else none) else s.cellAt c := by
  unfold State.cellAt State.put
  rw [set!_getElem?]
  by_cases hc : c.region = r
  · subst hc; by_cases hlt : c.region < s.cells.size <;> simp [hlt]
  · have : ¬r = c.region := fun h => hc h.symm
    simp [hc, this]

theorem State.objAt_put (s : State W) (r : Nat) (H : Array Obj) (C : Array Binding) (a : Addr) :
    (s.put r H C).objAt a =
      if a.region = r then (if r < s.heap.size then H[a.index]? else none) else s.objAt a := by
  unfold State.objAt State.put
  rw [set!_getElem?]
  by_cases hc : a.region = r
  · subst hc; by_cases hlt : a.region < s.heap.size <;> simp [hlt]
  · have : ¬r = a.region := fun h => hc h.symm
    simp [hc, this]

theorem modify_eq_set! {α : Type} [Inhabited α] (xs : Array α) (i : Nat) (f : α → α) (d : α) :
    xs.modify i f = xs.set! i (f (xs[i]?.getD d)) := by
  refine Array.ext_getElem? fun j => ?_
  rw [Array.getElem?_modify, set!_getElem?]
  by_cases hij : i = j
  · subst hij
    by_cases hlt : i < xs.size
    · simp [hlt]
    · simp [hlt]
  · simp [hij]

end CoreJS

end
