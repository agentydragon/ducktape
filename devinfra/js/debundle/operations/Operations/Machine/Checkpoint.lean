module

public import EsmSplit.CoreJS.Machine.Machine
public import EsmSplit.CoreJS.Transition

@[expose] public section

namespace EsmSplit.Approaches.Operations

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

/-- A host may explicitly drain after a throw. The production throw
still contains the original state, including its pending queue. -/
def ending (error : Option Val) (paused final : State w) : Res w Unit :=
  match error with
  | none => .ok () final
  | some e => .throw e paused

theorem production (hit : beforeJobs w d fuel p = ending error s s) :
    Machine.runProgram w d fuel p =
      match (generalizing := false) error with
      | none => Machine.drainJobs fuel fuel s
      | some e => .throw e s := by
  rw [finish, hit]
  cases error <;> rfl

theorem of_drain (hit : beforeJobs w d fuel p = ending error s s)
    (drain : Machine.drainJobs fuel fuel s = .ok () t) :
    Machine.runProgram w d fuel p = ending error s t := by
  rw [production hit]
  cases error with
  | none => exact drain
  | some => rfl

end MachineCheckpoint

/-- Both layouts reach the same pre-drain checkpoint at every fuel at or
above the absolute cutoff. Index by excess fuel so the ordered case (2)
and the exchange case (at least 8) can reuse their native offsets. -/
def SameScheduleFrom (cutoff : Nat) (p q : Program) : Prop :=
  ∀ w d n, beforeJobs w d (n + cutoff) p = beforeJobs w d (n + cutoff) q

namespace SameScheduleFrom

variable {a fuel : Nat} {p q : Program}

theorem before (same : SameScheduleFrom a p q) (w : World) (d : Display) (le : a ≤ fuel) :
    beforeJobs w d fuel p = beforeJobs w d fuel q := by
  simpa only [Nat.sub_add_cancel le] using same w d (fuel - a)

theorem run (same : SameScheduleFrom a p q) (w : World) (d : Display) (le : a ≤ fuel) :
    Machine.runProgram w d fuel p = Machine.runProgram w d fuel q :=
  MachineCheckpoint.transfer (same.before w d le)

end SameScheduleFrom

end EsmSplit.Approaches.Operations

end
