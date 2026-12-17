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

/-- Reuse the checked scopes at the requested checkpoint. Only one tick
needs the first actions of the full schedules, including inert rows.
Structural links alone never authorize machine transfer. -/
def OrderedPlacement.before? {p q : Program} (saved : OrderedPlacement p q)
    (pair : CheckedProbePair p q) (fuel : Nat) :
    Option (PLift (∀ w d, beforeJobs w d fuel p = beforeJobs w d fuel q)) :=
  match saved.machine with
  | none => none
  | some ev =>
    if safe : (fuel != 1 || OrderedMachine.sameStart (unitsOf pair.before.linked)
        (unitsOf pair.after.linked)) = true then
      some ⟨by
        intro w d
        have same := ev.down.units (pair.before.forWorld w d) (pair.after.forWorld w d) fuel (by
          intro one
          simpa [one, CheckedLink.forWorld] using safe)
        simpa only [beforeJobs, M.bind_apply, link_from_probe pair.before w d,
          link_from_probe pair.after w d, CheckedLink.forWorld] using same⟩
    else none

theorem OrderedPlacement.before?_isSome_iff {p q : Program} (saved : OrderedPlacement p q)
    (pair : CheckedProbePair p q) (fuel : Nat) :
    (saved.before? pair fuel).isSome = true ↔ saved.machine.isSome = true ∧
      (fuel = 1 → OrderedMachine.sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) = true) := by
  cases h : saved.machine with
  | none => simp [OrderedPlacement.before?, h]
  | some ev =>
    cases start : OrderedMachine.sameStart (unitsOf pair.before.linked) (unitsOf pair.after.linked) <;>
      by_cases one : fuel = 1 <;> simp [OrderedPlacement.before?, h, start, one]

/-- The full schedules must agree at the link boundary, including when there are
no executable rows left after filtering inert declarations. -/
def checkLinkBoundary (pair : CheckedProbePair a b) (rows : OrderedMachine.ScheduleRows pair) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (
      (unitsOf pair.before.linked).isEmpty = (unitsOf pair.after.linked).isEmpty ∧
      pair.before.ready.region = 0 ∧ SameExports a b)) := do
  let .isTrue empty := (inferInstance : Decidable (rows.before.full.isEmpty = rows.after.full.isEmpty)) |
    throw { reason := "one linked schedule is empty" }
  if exports : exportsMatchFrom pair.before pair.after = true then
    return ⟨by rwa [rows.before.all_eq, rows.after.all_eq], pair.before.ready_root, pair.sameExports exports⟩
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
