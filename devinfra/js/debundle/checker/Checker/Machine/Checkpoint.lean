module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Transition

@[expose] public section

namespace Debundle.Checker

open CoreJS

/-- Machine checkpoint immediately before the FIFO drain. A throw keeps the
pending queue; no handler is run by a read of this checkpoint. -/
def beforeJobs (w : World) (d : Display) (fuel : Nat) (p : Program) : Res w Unit :=
  (do
    let linked ← link p
    Machine.runUnits fuel (unitsOf linked)) (initialState w p.regions d)

namespace MachineCheckpoint

variable {w : World} {d : Display} {fuel : Nat} {p q : Program} {s t : State w} {error : Option Val}

/-- Factor the suspending machine at the end of module evaluation. Only
a normal return supplies a state to the production FIFO drain. -/
theorem finish (w : World) (d : Display) (fuel : Nat) (p : Program) :
    Machine.runProgram w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) := by
  simp only [Machine.runProgram, beforeJobs, M.bind_apply]
  cases link p (initialState w p.regions d) <;> rfl

/-- Equality also transfers stops. It does not establish an observed exit. -/
theorem transfer (same : beforeJobs w d fuel p = beforeJobs w d fuel q) :
    Machine.runProgram w d fuel p = Machine.runProgram w d fuel q := by
  rw [finish, finish, same]

end MachineCheckpoint

end Debundle.Checker

end
