module

public import EsmSplit.CoreJS.State

@[expose] public section

namespace CoreJS

variable {W : World}

/-- The actual state update used by `setCell`. It cannot create a binding at a missing address. -/
def State.assign (s : State W) (a : Addr) (v : Val) : State W :=
  { s with cells := s.cells.modify a.region (·.modify a.index fun b => { b with value := some v }) }

theorem State.cellAt_assign_self (s : State W) (a : Addr) (v : Val) :
    (s.assign a v).cellAt a = (s.cellAt a).map (fun b => { b with value := some v }) := by
  simp only [State.assign, State.cellAt, Array.getElem?_modify, ↓reduceIte]
  cases s.cells[a.region]? <;> simp [Array.getElem?_modify]

end CoreJS

end
