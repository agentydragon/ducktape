import EsmSplit.CoreJS.ExactProjectedSwap
import EsmSplit.CoreJS.HoistedFunctionLink
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.StateMatch

/-! Compare linked schedules modulo inert declaration rows and an optional
checked adjacent initializer exchange. The linker does not call the host. -/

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
schedule needs to match. The initializer rule independently checks a
single adjacent exchange of the actual linked units. -/
def checkLinkedMove {source candidate : Program} (pair : CheckedProbePair source candidate)
    (allowInitializerSwap := false) :
    Except String (PLift (SameExports source candidate ∧
      ∀ w fuel, runProgram w fuel source = runProgram w fuel candidate)) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready |
    throw "hoisted link states differ"
  let a := unitsOf pair.before.linked
  let b := unitsOf pair.after.linked
  let first := a.filter fun u => !u.stmt.inert
  let second := b.filter fun u => !u.stmt.inert
  let ⟨runs⟩ ← if allowInitializerSwap then
      let some proof := ExactProjectedSwap.check {} pair.before.ready first second |
        throw "move changes executable source order beyond one proven initializer exchange"
      pure proof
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

def checkHoistedMove (source candidate : Program) (allowInitializerSwap := false) :
    Except String (PLift (SameExports source candidate ∧
      ∀ w fuel, runProgram w fuel source = runProgram w fuel candidate)) := do
  checkLinkedMove (← checkProbePair source candidate) allowInitializerSwap

end EsmSplit.Approaches.Operations
