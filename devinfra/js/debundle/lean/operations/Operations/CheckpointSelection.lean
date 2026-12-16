module

public import Operations.MachineCheckpoint
public import EsmSplit.CoreJS.ThrowEquivalent

@[expose] public section

namespace EsmSplit.Approaches.Operations.MachineCheckpoint

open CoreJS

variable {w : World}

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
