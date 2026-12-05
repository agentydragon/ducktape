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
    Except ExactProjectedSwap.ExchangeRefusal (PLift (SameExports source candidate ∧
      ∀ w display fuel, runProgram w display fuel source = runProgram w display fuel candidate)) := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready |
    throw ({ reason := "hoisted link states differ" } : ExactProjectedSwap.ExchangeRefusal)
  let a := unitsOf pair.before.linked
  let b := unitsOf pair.after.linked
  let first := a.filter fun u => !u.stmt.inert
  let second := b.filter fun u => !u.stmt.inert
  let ⟨runs⟩ ← if allowInitializerSwap then
      ExactProjectedSwap.checkSchedule pair.before.ready first second
    else
      let some ⟨same⟩ := sameUnits? first second |
        throw ({ reason := "move changes executable source order or captures" } : ExactProjectedSwap.ExchangeRefusal)
      pure ⟨fun w display n => congrFun (runUnits_same n same) (linkState w display pair.before.ready)⟩
  let .isTrue empty := (inferInstance : Decidable (a.isEmpty = b.isEmpty)) |
    throw ({ reason := "one linked schedule is empty" } : ExactProjectedSwap.ExchangeRefusal)
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) |
    throw ({ reason := "hoisted linker did not leave the root allocation region" } : ExactProjectedSwap.ExchangeRefusal)
  if exports : exportsMatchFrom pair.before pair.after = true then
    return ⟨pair.sameExports exports, by
      intro w display fuel
      let before := pair.before.forWorld w display
      let after := pair.after.forWorld w display
      have readyFor : before.ready = after.ready := congrArg (linkState w display) ready
      have rootFor : before.ready.region = 0 := root
      rw [run_after_link fuel before, run_after_link fuel after, ← readyFor]
      change runUnits fuel a before.ready = runUnits fuel b before.ready
      cases fuel with
      | zero => rw [runUnits_zero, runUnits_zero, empty]
      | succ fuel =>
        rw [HoistedFunctionLink.runUnits_filter_inert fuel a before.ready rootFor,
          HoistedFunctionLink.runUnits_filter_inert fuel b before.ready rootFor]
        exact runs w display (fuel + 1)⟩
  else
    throw ({ reason := "entry exports do not resolve to the same live cells" } : ExactProjectedSwap.ExchangeRefusal)

/-- Each named unit's module and position in the linked schedule of each
program, and the module evaluation orders. The model-only tagged template
provider is named as such. -/
private def describeUnits (source candidate : Program) (before after : List LinkedUnit) (ids : List Nat) :
    String :=
  let moduleName (name : String) :=
    if name == templateProviderName then "synthetic template objects" else s!"`{name}`"
  let owner (p : Program) (id : Nat) :=
    ((p.modules.find? (·.body.any (·.1 == id))).map (moduleName ·.name)).getD "no module"
  let position (units : List LinkedUnit) (id : Nat) :=
    ((units.findIdx? (·.id == id)).map toString).getD "absent"
  let unit (id : Nat) :=
    s!"unit {id} in {owner source id} at {position before id}, then in {owner candidate id} at {position after id}"
  let order (p : Program) := ", ".intercalate (p.evalOrder.map moduleName)
  s!"{"; ".intercalate (ids.eraseDups.map unit)}; module evaluation order [{order source}], then [{order candidate}]"

/-- The shape `PrefixProjection.numeric?` can project: Number literals and
bindings combined by Number arithmetic. Anything else (`Math.PI / 2`) is left
to `pureInitializer?`. -/
private def numericShape : Expr → Bool
  | .num _ | .var _ => true
  | .binary op left right => op.numberArithmetic && numericShape left && numericShape right
  | _ => false

/-- The first executable unit that runs ahead of a unit it followed in the
source and is neither an allocation-only declaration or statement, a
declaration whose initializer `intrinsics` prove pure (`pureInitializer?`), nor
a declaration whose initializer is a member read `o.k`, Number arithmetic, or
a literal holding such reads among allocation-only values
(`PrefixProjection.nestedReads`), which `PrefixProjection` may replace by a pure
stand-in.
The pivot proof relates normal completions only, so a unit run ahead must not
throw: that would suppress output the source produces before an uncaught
exception. This is only a fast pre-filter. Every unit run ahead is proven not to throw there by the linked
pivot check (`quietAhead_noThrow`, `pureDecl_noThrow`, `checkedVar_noThrow`,
`checkedInit_noThrow`, `completionChecked_sound`), which refuses the move
otherwise. -/
private def throwingAdvance? (intrinsics : List StableIntrinsic) (source candidate : List LinkedUnit) :
    Option Nat := Id.run do
  let position : Std.HashMap Nat Nat := source.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let mut seen : Std.HashSet Nat := {}
  -- Every source unit before `done` has already run in the candidate.
  let mut done := 0
  for u in candidate do
    let i := position.getD u.id 0
    let pure := match u.stmt with
      -- `PrefixProjection` replaces a read of a record literal's own data
      -- property, and arithmetic over known Number bindings, by pure
      -- stand-ins; the linked check refuses any other such initializer.
      | .decl _ _ (.get (.var _) (.str (.text _))) => true
      | .decl _ _ e =>
        (e matches .binary ..) && numericShape e || PrefixProjection.nestedReads e ||
          (pureInitializer? intrinsics e).isSome
      | _ => false
    if done < i && !u.stmt.quietAhead && u.stmt.allocs.isNone && !pure then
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
crossed unit writes it. A refusal lists the linked unit ids it names.

The result holds in every world that satisfies `intrinsics` (a host profile's
stable intrinsics, `StableIntrinsic.Worlds`); with none, in every world. Only
the pivot proof uses them, to show that an initializer reading one completes
normally wherever it runs. -/
def checkLinkedMoveNaming (intrinsics : List StableIntrinsic) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false)
    (incoming : Thunk (Option (CheckedIncoming pair.before.ready)) :=
      Thunk.mk fun _ => CheckedIncoming.of? pair.before.ready) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (SameExports source candidate ∧
      Preserves (StableIntrinsic.Worlds intrinsics) source candidate)) :=
  match checkExactMove pair allowInitializerSwap with
  | .ok ⟨exports, runs⟩ =>
    return ⟨exports, preserves_of_runs fun w _ n => runs w n⟩
  | .error refusal => do
    let before := unitsOf pair.before.linked
    let after := unitsOf pair.after.linked
    let exact := refusal.reason
    -- Names the units in each refusal's schedules (a diagnostic suffix only).
    let located (ids : List Nat) (why : String) : ExactProjectedSwap.ExchangeRefusal :=
      { reason := if ids.isEmpty then why else s!"{why} ({describeUnits source candidate before after ids})"
        units := ids.eraseDups }
    unless allowInitializerSwap do throw (located refusal.units exact)
    if let some id := throwingAdvance? intrinsics before after then
      throw (located (refusal.units ++ [id]) s!"{exact}; unit {id} may throw ahead of units it follows in the source")
    match checkLinkedSchedules intrinsics pair.before pair.after {} (incoming := incoming) with
    | .ok ⟨level, _, ⟨equivalent, exports, throws⟩⟩ =>
      match level, equivalent with
      | .allOutcomes, runs =>
        return ⟨exports, preserves_of_runs runs⟩
      | .normalCompletion, normal =>
        return ⟨exports, normal, throws⟩
    | .error pivot => throw (located refusal.units s!"{exact}; {pivot.reason}")

def checkLinkedMove (intrinsics : List StableIntrinsic) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false) :
    Except String (PLift (SameExports source candidate ∧
      Preserves (StableIntrinsic.Worlds intrinsics) source candidate)) :=
  (checkLinkedMoveNaming intrinsics pair allowInitializerSwap).mapError (·.reason)

def checkHoistedMove (intrinsics : List StableIntrinsic) (source candidate : Program)
    (allowInitializerSwap := false) :
    Except String (PLift (SameExports source candidate ∧
      Preserves (StableIntrinsic.Worlds intrinsics) source candidate)) := do
  checkLinkedMove intrinsics (← checkProbePair source candidate) allowInitializerSwap

end EsmSplit.Approaches.Operations
