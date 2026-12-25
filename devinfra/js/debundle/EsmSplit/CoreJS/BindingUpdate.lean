module

public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Footprint.CellsAgree
public import EsmSplit.CoreJS.Footprint.Frame
public import EsmSplit.CoreJS.RegionLocal

@[expose] public section

/-! Assignment changes one binding in an existing row. These laws use the
store itself, independently of the expression or statement that wrote it. -/

namespace CoreJS

variable {W : World}

theorem State.cellAt_assign_other (s : State W) (a : Addr) (v : Val) (c : Addr) (hne : c ≠ a) :
    (s.assign a v).cellAt c = s.cellAt c :=
  cellAt_modify s a _ c hne

/-- An update outside a replaced region commutes with that replacement. -/
theorem State.assign_put {r : Nat} (s : State W) (a : Addr) (v : Val) (ha : a.region ≠ r)
    (H : Array Obj) (C : Array Binding) : (s.put r H C).assign a v = (s.assign a v).put r H C := by
  have hh : (s.cells.set! r C)[a.region]? = s.cells[a.region]? := by simp [Ne.symm ha]
  have he :
    (s.cells.set! r C).modify a.region (·.modify a.index fun b => { b with value := some v }) =
      (s.cells.modify a.region (·.modify a.index fun b => { b with value := some v })).set! r
        C := by
    rw [modify_eq_set! _ _ _ #[], modify_eq_set! _ _ _ #[], hh, set!_comm _ (Ne.symm ha)]
  simp only [State.assign, State.put]
  rw [he]

end CoreJS

end
