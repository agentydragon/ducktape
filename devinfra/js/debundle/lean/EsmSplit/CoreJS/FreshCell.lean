module

public import EsmSplit.CoreJS.State

public section

namespace CoreJS

/-- The binding supplied to a successful allocation is immediately
readable at the returned address, regardless of previous allocations. -/
theorem newCell_value {W : World} {b : Binding} {s s' : State W} {a : Addr}
    (h : newCell b s = .ok a s') : s'.cellAt a = some b := by
  unfold newCell at h
  split at h
  · rename_i bs row
    cases h
    have inside : s.region < s.cells.size := (Array.getElem?_eq_some_iff.mp row).1
    simp [State.cellAt, Array.set!_eq_setIfInBounds, inside]
  · cases h

end CoreJS

end
