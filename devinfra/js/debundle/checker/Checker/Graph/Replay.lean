module

public import Checker.Replay.Execution
public import Checker.Diagnostics.Refusal
public import Request.Operation
public import EsmSplit.CoreJS.Strength

public section

open Debundle.Request

namespace Debundle.Checker

open CoreJS.LinkedBehavior

/-- What the check of an accepted move or batch established against the
original, and its moves. -/
abbrev Level :=
  Strength × List MoveOperation

/-- `step`, also recording each accepted operation's `Level` (`none` for a
rename, which changes no layout). -/
@[expose] def leveled {σ : Type} (strength : σ → Strength) (step : σ → Operation → Except Refusal σ) :
    σ × Array (Option Level) → Operation → Except Refusal (σ × Array (Option Level)) :=
  fun (state, levels) operation => do
    let next ← step state operation
    return (next, levels.push (if operation matches .rename .. then none else some (strength next, operation.moveOps)))

end Debundle.Checker

end
