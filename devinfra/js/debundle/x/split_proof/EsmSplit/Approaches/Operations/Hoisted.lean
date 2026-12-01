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
source and may throw there. The pivot proof relates normal completions only
and would otherwise accept suppressing output before an uncaught exception.
`quietAhead_noThrow` proves that a `quietAhead` unit cannot throw. A
declaration of a ready initializer passes too: the linked pivot check proves
it cannot throw where it moves (`checkedInit_noThrow` for reads of other
units' bindings, `checkedVar_noThrow` for a `var`) or refuses the move.
An opaque statement that makes closures passes; `checkedVar_noThrow`
covers its `var` bindings. **Trusted:** declarations of classes whose static
field initializers read a binding or whose fields are named `prototype` pass
on this syntactic check alone when each read is the unit's own `var`
binding, which is initialized at link. -/
private def throwingAdvance? (source candidate : List LinkedUnit) : Option (Nat × String) := Id.run do
  let position : Std.HashMap Nat Nat := source.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let mut seen : Std.HashSet Nat := {}
  let mut initialized : Std.HashSet Addr := {}
  for u in source do
    let declared? : Option Name :=
      match u.stmt with
      | .decl .var x _ | .varDecl x => some x
      | _ => none
    if let some a := declared?.bind (fun x => u.env.vars.lookup x) then
      initialized := initialized.insert a
  -- Every source unit before `done` has already run in the candidate.
  let mut done := 0
  for u in candidate do
    let i := position.getD u.id 0
    let checked :=
      match u.stmt with
      | .decl _ _ e => e.ready && e.allocOnly
      | st => st.quietAhead
    if done < i && !checked then
      match u.stmt.allocs with
      | some (_, reads) =>
        -- A read of another unit's binding is left to the linked pivot
        -- check, which proves it initialized (`checkedInit_noThrow`).
        let uninitialized := reads.find? fun x =>
          match u.env.vars.lookup x with
          | some a => a.region == u.id + 1 && !initialized.contains a
          | none => true
        if let some x := uninitialized then
          return some (u.id, s!"it may read {x} before its initialization (TDZ)")
      | none =>
        return some (u.id, "it is not an allocation-only declaration")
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
      NormalEquivalent (fun _ => True) source candidate)) :=
  match checkExactMove pair allowInitializerSwap with
  | .ok ⟨exports, runs⟩ =>
    return ⟨exports, normalEquivalent_of_bounded fun w _ n final => by rw [runs w n]⟩
  | .error exact => do
    unless allowInitializerSwap do throw exact
    if let some (id, why) := throwingAdvance? (unitsOf pair.before.linked) (unitsOf pair.after.linked) then
      throw s!"{exact}; unit {id} may throw ahead of units it follows in the source: {why}"
    match checkLinkedSchedules [] pair.before pair.after {} with
    | .ok ⟨level, _, ⟨equivalent, exports⟩⟩ =>
      have anyWorld (w : World) : StableIntrinsic.Worlds [] w := by simp [StableIntrinsic.Worlds]
      match level, equivalent with
      | .allOutcomes, runs =>
        return ⟨exports, normalEquivalent_of_bounded fun w _ n final => by rw [runs w (anyWorld w) n]⟩
      | .normalCompletion, normal =>
        return ⟨exports, fun w _ final => normal w (anyWorld w) final⟩
    | .error pivot => throw s!"{exact}; {pivot.reason}"

def checkHoistedMove (source candidate : Program) (allowInitializerSwap := false) :
    Except String (PLift (SameExports source candidate ∧
      NormalEquivalent (fun _ => True) source candidate)) := do
  checkLinkedMove (← checkProbePair source candidate) allowInitializerSwap

end EsmSplit.Approaches.Operations
