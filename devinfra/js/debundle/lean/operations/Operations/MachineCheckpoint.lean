module

public import Operations.Reference
public import EsmSplit.CoreJS.Transition

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineCheckpoint

open CoreJS

variable {w : World} {d : Display} {fuel : Nat} {p q : Program} {s t : State w} {error : Option Val}

/-- Factor the suspending machine at the end of module evaluation. Only
a normal return supplies a state to the production FIFO drain. -/
theorem finish (w : World) (d : Display) (fuel : Nat) (p : Program) :
    Machine.runProgram true w d fuel p =
      (beforeJobs w d fuel p).bindM (fun _ => Machine.drainJobs fuel fuel) := by
  simp only [Machine.runProgram, beforeJobs, M.bind_apply]
  cases link p (initialState w p.regions d) <;> rfl

/-- Equality also transfers stops. It does not establish an observed exit. -/
theorem transfer (same : beforeJobs w d fuel p = beforeJobs w d fuel q) :
    Machine.runProgram true w d fuel p = Machine.runProgram true w d fuel q := by
  rw [finish, finish, same]

/-- A host may explicitly drain after a throw. The production throw
still contains the original state, including its pending queue. -/
def ending (error : Option Val) (paused final : State w) : Res w Unit :=
  match error with
  | none => .ok () final
  | some e => .throw e paused

theorem production (hit : beforeJobs w d fuel p = ending error s s) :
    Machine.runProgram true w d fuel p =
      match (generalizing := false) error with
      | none => Machine.drainJobs fuel fuel s
      | some e => .throw e s := by
  rw [finish, hit]
  cases error <;> rfl

theorem of_drain (hit : beforeJobs w d fuel p = ending error s s)
    (drain : Machine.drainJobs fuel fuel s = .ok () t) :
    Machine.runProgram true w d fuel p = ending error s t := by
  rw [production hit]
  cases error with
  | none => exact drain
  | some => rfl

/-- Source evidence for the requested normal return or user throw.
Fetching this witness never runs a job. -/
structure Reached (result : Res w Unit) (error : Option Val) where
  paused : State w
  user : ∀ e, error = some e → e.engineError = false
  hit : result = ending error paused paused

def select (result : Res w Unit) (error : Option Val) : Except String (Reached result error) :=
  match result with
  | .ok () s =>
    if normal : error = none then .ok ⟨s, by simp [normal], by rw [normal]; rfl⟩
    else .error "expected a throw"
  | .throw e s =>
    if raised : error = some e ∧ e.engineError = false then
      .ok ⟨s, by simp [raised.1, raised.2], by rw [raised.1]; rfl⟩
    else .error "unexpected or opaque exception"
  | _ => .error "incomplete startup"

end EsmSplit.Approaches.Operations.MachineCheckpoint

end
