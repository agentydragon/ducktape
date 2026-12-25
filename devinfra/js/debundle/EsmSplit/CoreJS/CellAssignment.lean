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

/-- The string read by a compound assignment in the state reached by its
prefix. Keeping the full binding prevents reuse after a write or relink. -/
structure ReachedString (s : State W) (env : Env) (x : Name) (cell : Addr) (text : String) : Prop where
  linked : env.vars.lookup x = some cell
  live : s.cellAt cell = some ⟨some (.str (.text text)), true⟩

theorem ReachedString.atState {s : State W} {env x cell text} (reached : ReachedString s env x cell text)
    (t : State w) (same : t.cellAt cell = s.cellAt cell) : ReachedString t env x cell text :=
  ⟨reached.linked, same.trans reached.live⟩

end CoreJS

end
