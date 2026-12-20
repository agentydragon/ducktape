module

public import Operations.Machine.ReturnArgument

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineSourceCalls

open CoreJS CoreJS.Machine ReturnArgument

variable {W : World}

/-- Follow only the final call of a const initializer. A method can read
the verified slice. A direct call may return another call before the read. -/
def units (site : Site) (read : Nat → Call W) (fuel : Nat) (xs : List LinkedUnit) : M W Unit :=
  xs.foldr (fun u tail => do
    let _ ← inRegion u.id (advance site read fuel (.stmt u.env u.stmt, []) >>= Ret.flow?)
    tail) (pure ())

theorem units_stock (site : Site) (fuel : Nat) (xs : List LinkedUnit) :
    units (W := W) site Machine.call fuel xs = Machine.runUnits fuel xs := by
  induction xs with
  | nil => rfl
  | cons u us ih =>
    obtain ⟨id, stmt, env⟩ := u
    unfold units at *
    rw [List.foldr_cons, ih, (stock site fuel).2]
    rfl

def start (site : Site) (read : Nat → Call W) (d : Display) (fuel : Nat) (program : Program) : Res W Unit :=
  (do
    units site read fuel (unitsOf (← link program))
    Machine.drainJobs fuel fuel) (initialState W program.regions d)

theorem start_stock (site : Site) (d : Display) (fuel : Nat) (program : Program) :
    start site Machine.call d fuel program = Machine.runProgram W d fuel program := by
  simp only [start, units_stock, Machine.runProgram]

end EsmSplit.Approaches.Operations.MachineSourceCalls

end
