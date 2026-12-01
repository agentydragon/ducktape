import EsmSplit.CoreJS.ExactProjectedSwap
import EsmSplit.CoreJS.HoistedFunctionLink
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedPivotCertificate
import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.QuietAhead
import EsmSplit.CoreJS.StateMatch

/-! Compare linked schedules modulo inert declaration rows and an optional
sequence of checked initializer exchanges. The linker does not call the host.
An exchange the exact rule cannot prove falls back to the linked pivot rule,
which runs a local allocating declaration ahead of units isolated from its
region. That rule relates normal completions only. -/

namespace EsmSplit.Approaches.Operations

open CoreJS
open CoreJS.LinkedBehavior

private theorem runUnits_zero {w : World} (units : List LinkedUnit) (s : State w) :
    runUnits 0 units s = if units.isEmpty then .ok () s else .fuel := by
  cases units with
  | nil => rfl
  | cons u us => obtain ⟨id, stmt, env⟩ := u; rfl

/-- Check that both actual links start with the same captured hoisted
functions and export cells. Once those are installed, only the non-inert
schedule needs to be compared. The initializer rule checks every adjacent
exchange against the actual linked prefix. -/
private def checkExactMove {source candidate : Program} (pair : CheckedProbePair source candidate)
    (allowInitializerSwap : Bool) :
    Except String (PLift (SameExports source candidate ∧
      ∀ w fuel, runProgram w fuel source = runProgram w fuel candidate)) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready |
    throw "hoisted link states differ"
  let a := unitsOf pair.before.linked
  let b := unitsOf pair.after.linked
  let first := a.filter fun u => !u.stmt.inert
  let second := b.filter fun u => !u.stmt.inert
  let ⟨runs⟩ ← if allowInitializerSwap then
      ExactProjectedSwap.checkSchedule pair.before.ready first second
    else
      let some ⟨same⟩ := sameUnits? first second |
        throw "move changes executable source order or captures"
      pure ⟨fun w n => congrFun (runUnits_same n same) (linkState w pair.before.ready)⟩
  let .isTrue empty := (inferInstance : Decidable (a.isEmpty = b.isEmpty)) |
    throw "one linked schedule is empty"
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) |
    throw "hoisted linker did not leave the root allocation region"
  if exports : exportsMatchFrom pair.before pair.after = true then
    return ⟨pair.sameExports exports, by
      intro w fuel
      let before := pair.before.forWorld w
      let after := pair.after.forWorld w
      have readyFor : before.ready = after.ready := congrArg (linkState w) ready
      have rootFor : before.ready.region = 0 := root
      rw [run_after_link fuel before, run_after_link fuel after, ← readyFor]
      change runUnits fuel a before.ready = runUnits fuel b before.ready
      cases fuel with
      | zero => rw [runUnits_zero, runUnits_zero, empty]
      | succ fuel =>
        rw [HoistedFunctionLink.runUnits_filter_inert fuel a before.ready rootFor,
          HoistedFunctionLink.runUnits_filter_inert fuel b before.ready rootFor]
        exact runs w (fuel + 1)⟩
  else
    throw "entry exports do not resolve to the same live cells"

/-- The first executable unit that runs ahead of a unit it followed in the
source and is not an allocation-only declaration or statement. The pivot proof
relates normal completions only, so a unit run ahead must not throw: that
would suppress output the source produces before an uncaught exception. This
is only a fast pre-filter. Every unit run ahead is proven not to throw there
by the linked pivot check (`quietAhead_noThrow`, `pureDecl_noThrow`,
`checkedVar_noThrow`, `checkedInit_noThrow`), which refuses the move
otherwise. -/
private def throwingAdvance? (source candidate : List LinkedUnit) : Option Nat := Id.run do
  let position : Std.HashMap Nat Nat := source.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let mut seen : Std.HashSet Nat := {}
  -- Every source unit before `done` has already run in the candidate.
  let mut done := 0
  for u in candidate do
    let i := position.getD u.id 0
    if done < i && !u.stmt.quietAhead && u.stmt.allocs.isNone then
      return some u.id
    seen := seen.insert i
    while seen.contains done do
      done := done + 1
  return none

/-- Prove the move by exact adjacent exchanges when possible. Otherwise run
allocation-only declarations ahead of crossed units by the linked pivot rule:
each moved initializer writes only its own region, the linked heap holds no
pointer into that region, and no crossed unit captures a cell there. So a
crossed unit cannot read the declared binding (TDZ), observe its objects, or
call code that does. A binding the initializer reads in another region gets
the same protection, except from that region's own local declaration, so no
crossed unit writes it. -/
def checkLinkedMove {source candidate : Program} (pair : CheckedProbePair source candidate)
    (allowInitializerSwap := false) :
    Except String (PLift (SameExports source candidate ∧
      Preserves (fun _ => True) source candidate)) :=
  match checkExactMove pair allowInitializerSwap with
  | .ok ⟨exports, runs⟩ =>
    return ⟨exports, preserves_of_runs fun w _ n => runs w n⟩
  | .error exact => do
    unless allowInitializerSwap do throw exact
    if let some id := throwingAdvance? (unitsOf pair.before.linked) (unitsOf pair.after.linked) then
      throw s!"{exact}; unit {id} may throw ahead of units it follows in the source"
    match checkLinkedSchedules [] pair.before pair.after {} with
    | .ok ⟨level, _, ⟨equivalent, exports, throws⟩⟩ =>
      have anyWorld (w : World) : StableIntrinsic.Worlds [] w := by simp [StableIntrinsic.Worlds]
      match level, equivalent with
      | .allOutcomes, runs =>
        return ⟨exports, preserves_of_runs fun w _ n => runs w (anyWorld w) n⟩
      | .normalCompletion, normal =>
        return ⟨exports, fun w _ final => normal w (anyWorld w) final,
          fun w _ v out world view => throws w (anyWorld w) v out world view⟩
    | .error pivot => throw s!"{exact}; {pivot.reason}"

def checkHoistedMove (source candidate : Program) (allowInitializerSwap := false) :
    Except String (PLift (SameExports source candidate ∧
      Preserves (fun _ => True) source candidate)) := do
  checkLinkedMove (← checkProbePair source candidate) allowInitializerSwap

end EsmSplit.Approaches.Operations
