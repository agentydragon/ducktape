module

public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Footprint.RegionFrame

@[expose] public section

namespace CoreJS

variable {w : World}

namespace PrivateFrame

def replay (a : Addr) (v : Val) {α : Type} : Res w α → Res w α
  | .ok x t => .ok x (t.assign a v)
  | .throw e t => .throw e (t.assign a v)
  | .unknown why t => .unknown why (t.assign a v)
  | .fuel => .fuel
  | .violated why => .violated why

end PrivateFrame

/-- Replay exactly one value change, retaining every other cell and object
in the row. Preservation is needed to do this in the *reply* state too. -/
private theorem put_assign (s t : State w) (a : Addr) (v : Val)
    (keep : Preserves a.region (fun _ => False) s t) :
    t.put a.region (s.heap[a.region]?.getD #[])
      ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v }) =
      t.assign a v := by
  simp only [State.put, State.assign, ← keep.heap, ← keep.cells, set!_same rfl]
  rw [modify_eq_set! _ _ _ #[]]

/-- The region replacement rule suffices for a single private assignment.
Preservation recovers the rest of that row in every stateful reply. -/
theorem FramesAt.replayAssign {α : Type} {s : State w} {m : M w α} (a : Addr)
    (frame : FramesAt a.region (fun _ => False) m s) (v : Val) :
    m (s.assign a v) = PrivateFrame.replay a v (m s) ∧
    (m s).StateOutcome (fun t => t.cellAt a = s.cellAt a) := by
  have same := frame.replace (s.heap[a.region]?.getD #[])
    ((s.cells[a.region]?.getD #[]).modify a.index fun b => { b with value := some v })
  rw [put_assign s s a v (Preserves.refl _ _ _)] at same
  have keep := frame.preserves
  constructor
  · rw [same]
    cases h : m s <;> rw [h] at keep
    all_goals first | rfl | exact congrArg _ (put_assign s _ a v keep)
  · exact keep.mapState fun t preserved => by simp only [State.cellAt, preserved.cells]

end CoreJS

end
