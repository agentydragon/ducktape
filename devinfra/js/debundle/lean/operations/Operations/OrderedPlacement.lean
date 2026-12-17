module

public import Operations.OrderedExecution
public import EsmSplit.CoreJS.LinkedScheduleDifference
public import EsmSplit.CoreJS.LinkWorld
public import EsmSplit.CoreJS.UnitMatch

public section

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- An intermediate move can preserve order without a machine rule for
its changed scopes. Check those scopes against the actual schedule rows
once. Only the machine evidence can transfer startup. -/
structure OrderedPlacement (source candidate : Program) where
  links : HoistedFunctionLink.OrderedLinks source candidate
  machine : Option (PLift (OrderedMachine.Evidence source candidate))

/-- The full schedules must agree at the link boundary, including when there are
no executable rows left after filtering inert declarations. -/
def checkLinkBoundary (pair : CheckedProbePair a b) (rows : OrderedMachine.ScheduleRows pair) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (
      (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty ∧
      pair.before.ready.region = 0 ∧ SameExports a b)) := do
  let .isTrue empty := (inferInstance : Decidable (rows.before.full.isEmpty = rows.after.full.isEmpty)) |
    throw { reason := "one linked schedule is empty" }
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) |
    throw { reason := "hoisted linker did not leave the root allocation region" }
  if exports : exportsMatchFrom pair.before pair.after = true then
    return ⟨by rwa [rows.before.all_eq, rows.after.all_eq], root, pair.sameExports exports⟩
  else
    throw { reason := "entry exports do not resolve to the same live cells" }

/-- Compare active statements and their captured cells once, retaining the
optional machine evidence even for callers that only require layout evidence. -/
def checkOrderedPlacement (pair : CheckedProbePair a b) (rows : OrderedMachine.ScheduleRows pair)
    (ready : pair.before.ready = pair.after.ready) (diagnoseDifference : Bool) :
    Except ExactProjectedSwap.ExchangeRefusal (OrderedPlacement a b) := do
  let ⟨same⟩ ← (compareUnits rows.before.units rows.after.units).mapError fun mismatch =>
    let difference := if diagnoseDifference then some mismatch.get else none
    let reason := "move changes executable source order or captures"
    { reason := (difference.map fun d => s!"{reason} ({d.reason})").getD reason
      scheduleDifference := difference }
  let ⟨fullEmpty, root, exported⟩ ← checkLinkBoundary pair rows
  have links : HoistedFunctionLink.OrderedLinks a b := .checked pair ready root fullEmpty (by
    rwa [← rows.before.active_eq, ← rows.after.active_eq] at same) exported
  return ⟨links, OrderedMachine.certify links rows⟩

end EsmSplit.Approaches.Operations
