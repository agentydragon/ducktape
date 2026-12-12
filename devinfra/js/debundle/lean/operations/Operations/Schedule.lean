import Operations.ScheduleEvidence
import EsmSplit.CoreJS.DirectCallSchedule
import EsmSplit.CoreJS.ExactProjectedSwap
import EsmSplit.CoreJS.HostPromise
import EsmSplit.CoreJS.HoistedFunctionLink
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.LinkedPivotCertificate
import EsmSplit.CoreJS.LinkedPivotCheck
import EsmSplit.CoreJS.OrdinaryEnumMove
import EsmSplit.CoreJS.RunAhead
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

abbrev OrderedLinks := HoistedFunctionLink.OrderedLinks

private structure ExactMove (source candidate : Program) where
  exports : SameExports source candidate
  runs : ∀ w display fuel, runProgram w display fuel source = runProgram w display fuel candidate
  ordered : Option (PLift (OrderedLinks source candidate))

/-- Check that both actual links start with the same captured hoisted
functions and export cells. Once those are installed, only the non-inert
schedule needs to be compared. The initializer rule checks every adjacent
exchange against the actual linked prefix. -/
private def checkExactMove {source candidate : Program} (pair : CheckedProbePair source candidate)
    (initial : Option (PLift (pair.before.ready = pair.after.ready)))
    (allowInitializerSwap : Bool) :
    Except ExactProjectedSwap.ExchangeRefusal (ExactMove source candidate) := do
  let some ⟨ready⟩ := initial |
    throw ({ reason := "hoisted link states differ" } : ExactProjectedSwap.ExchangeRefusal)
  let a := unitsOf pair.before.linked
  let b := unitsOf pair.after.linked
  let first := a.filter fun u => !u.stmt.inert
  let second := b.filter fun u => !u.stmt.inert
  let order : Sum (PLift (SameUnits first second)) (PLift (∀ w display n,
      runUnits n first (linkState w display pair.before.ready) =
        runUnits n second (linkState w display pair.before.ready))) ←
    if allowInitializerSwap && !(first.isEqv second fun u v => u.id == v.id) then
      let ⟨runs⟩ ← ExactProjectedSwap.checkSchedule pair.before.ready first second
      pure (.inr ⟨runs⟩)
    else
      let some ⟨same⟩ := sameUnits? first second |
        throw ({ reason := "move changes executable source order or captures" } : ExactProjectedSwap.ExchangeRefusal)
      pure (.inl ⟨same⟩)
  let .isTrue empty := (inferInstance : Decidable (a.isEmpty = b.isEmpty)) |
    throw ({ reason := "one linked schedule is empty" } : ExactProjectedSwap.ExchangeRefusal)
  let .isTrue root := (inferInstance : Decidable (pair.before.ready.region = 0)) |
    throw ({ reason := "hoisted linker did not leave the root allocation region" } : ExactProjectedSwap.ExchangeRefusal)
  if exports : exportsMatchFrom pair.before pair.after = true then
    let exported := pair.sameExports exports
    match order with
    | .inl ⟨same⟩ =>
      let proof := HoistedFunctionLink.OrderedLinks.checked pair ready root empty same exported
      return {
        exports := exported, ordered := some ⟨proof⟩
        runs := fun w display fuel => by
          simpa only [runProgram, DirectCallSchedule.run_callFn] using proof.directCalls w display callFn fuel }
    | .inr ⟨runs⟩ =>
      return {
        exports := exported, ordered := none
        runs := by
          intro w display fuel
          let before := pair.before.forWorld w display
          let after := pair.after.forWorld w display
          have readyFor : before.ready = after.ready := congrArg (linkState w display) ready
          have rootFor : before.ready.region = 0 := root
          rw [run_after_link fuel before, run_after_link fuel after]
          change runUnits fuel a before.ready = runUnits fuel b after.ready
          rw [← readyFor]
          cases fuel with
          | zero => rw [runUnits_zero, runUnits_zero, empty]
          | succ fuel =>
            rw [HoistedFunctionLink.runUnits_filter_inert fuel a before.ready rootFor,
              HoistedFunctionLink.runUnits_filter_inert fuel b before.ready rootFor]
            exact runs w display (fuel + 1) }
  else
    throw ({ reason := "entry exports do not resolve to the same live cells" } : ExactProjectedSwap.ExchangeRefusal)

/-- A schedule refusal preserves the checker's diagnostic evidence for the CLI. -/
structure MoveRefusal where
  reason : String
  units : List Nat := []
  scheduleFailure : Option ScheduleFailure := none

def MoveRefusal.ofReason (reason : String) : MoveRefusal := { reason }

/-- The first executable unit that runs ahead of a unit it followed in the
source and that the linked pivot check has no arm for (`runsAhead`). The pivot
proof can also move all crossed units in the reverse direction. This filter
only nominates pivots. The linked checker verifies their frames and completions. -/
private def throwingAdvance? (promises : List HostPromise) (source candidate : List LinkedUnit) :
    Option Nat := Id.run do
  let position : Std.HashMap Nat Nat := source.zipIdx.foldl (fun m (u, i) => m.insert u.id i) {}
  let units := source.toArray
  let mut seen : Std.HashSet Nat := {}
  -- Every source unit before `done` has already run in the candidate.
  let mut done := 0
  -- Below this cursor, every outstanding source unit is a possible reverse
  -- pivot. Extend the checked prefix only when a forward pivot fails.
  let mut reverse := 0
  for u in candidate do
    let i := position.getD u.id 0
    if done < i && !runsAhead promises u then
      reverse := max reverse done
      while reverse < i do
        unless seen.contains reverse || units[reverse]?.any (runsAhead promises) do return some u.id
        reverse := reverse + 1
    seen := seen.insert i
    while seen.contains done do
      done := done + 1
  return none

/-- What a move check established against the source, in every world that
satisfies the promises. -/
structure Checked (promises : List HostPromise) (source candidate : Program) where
  strength : Strength
  exports : SameExports source candidate
  holds : strength.Holds (HostPromise.Worlds promises) source candidate
  ordered : Option (PLift (OrderedLinks source candidate)) := none
  /-- Locations are only needed if the caller reports an exact publication refusal. -/
  allOutcomesFailure : Option (Thunk AllOutcomesFailure) := none

/-- A declaration that captures the writable method via the stable-read rule.
Match linked syntax, where a shadowed Object is a lexical read, not a globalRef. -/
private def capturesDefiner : CoreJS.Stmt → Bool
  | .decl _ _ (.get (.prim (.globalRef name) []) (.str key)) =>
    let method := StableIntrinsic.objectDefineProperty
    name == method.binding.name && key == (method.property.key : JSString)
  | _ => false

/-- An inert unit, literal initializer or closure creation cannot replace a
realm method or invoke a setter. Do not extend this to arbitrary computed
keys or property reads: their coercions and getters can run supplied code. -/
private def transparentToCapture (stmt : CoreJS.Stmt) : Bool :=
  stmt.inert || match stmt with
    | .decl _ _ e => e.isLiteral || (e matches .func _)
    | _ => false

/-- Record the preceding capture for each potentially effectful unit, including
captures themselves. An exchange inside one interval is left to the normal
checker. Crossing a capture in either direction changes at least one pair. -/
private def captureIntervals (units : List LinkedUnit) : List (Nat × Option Nat) := Id.run do
  let mut previous := none
  let mut result := []
  for u in units do
    unless transparentToCapture u.stmt do
      result := (u.id, previous) :: result
      if capturesDefiner u.stmt then previous := some u.id
  return result

private def captureConflict? (source candidate : List LinkedUnit) : Option Nat := Id.run do
  unless source.any (fun u => capturesDefiner u.stmt) do return none
  let intervals := Std.HashMap.ofList (captureIntervals source)
  for (id, previous) in captureIntervals candidate do
    unless intervals[id]? == some previous do
      return some id
  return none

/-- Prove the move by exact adjacent exchanges when possible. Otherwise run
allocation-only declarations ahead of crossed units by the linked pivot rule:
each moved initializer writes only its own region, the linked heap holds no
pointer into that region, and no crossed unit captures a cell there. So a
crossed unit cannot read the declared binding (TDZ), observe its objects, or
call code that does. A binding the initializer reads in another region gets
the same protection, except from that region's own local declaration, so no
crossed unit writes it. A refusal lists the linked unit ids it names.

The result holds in every world that satisfies `promises`
(`HostPromise.Worlds`); with none, in every world. Only the pivot proof uses
their stable intrinsics, to show that an initializer reading one completes
normally wherever it runs. Exact exchanges give equal runs (`.runs`); the
pivot rule gives equal endings and equal effects up to a stop (`.stops`),
or equal endings only (`.endings`) when the schedule rotates a local group. -/
private def checkUnder (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false)
    (incoming : Thunk (Option (IncomingRegions pair.before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready) :
    Except MoveRefusal (Checked promises source candidate) := do
  let before := unitsOf pair.before.linked
  let after := unitsOf pair.after.linked
  -- Both checks compare the two linked heaps, whose closures carry their whole
  -- function bodies: compare them once.
  let initial := Thunk.mk fun _ => StateMatch.probe pair.before.ready pair.after.ready
  match checkExactMove pair initial.get allowInitializerSwap with
  | .ok exact =>
    return { strength := .runs, exports := exact.exports, ordered := exact.ordered
             holds := fun w _ display n => exact.runs w display n }
  | .error refusal => do
    let exact := refusal.reason
    -- Names the units in each refusal's schedules (a diagnostic suffix only).
    let located (ids : List Nat) (why obligation exactExchange : String)
        (obligationCode : Option StructuralRefusalCode := none)
        (regionWitness : Option RegionWitness := none)
        (scheduleDifference : Option LinkedScheduleDifference := none) : MoveRefusal :=
      { reason := if ids.isEmpty then why else s!"{why} ({describeUnits source candidate before after ids})"
        units := ids.eraseDups
        scheduleFailure := some (scheduleFailure source candidate before after ids obligation exactExchange obligationCode regionWitness scheduleDifference) }
    unless allowInitializerSwap do throw (located refusal.units exact exact exact)
    if let some id := throwingAdvance? promises before after then
      let missing := ((before.find? (·.id == id)).bind fun u =>
        (OrdinaryEnum.site? u).map fun ⟨site, _⟩ => site.missingPromises promises).getD []
      let obligation := s!"unit {id} may throw ahead of units it follows in the source"
      throw (located (refusal.units ++ [id]) s!"{exact}; {obligation}" obligation exact
        (some (.initializerMayThrowAhead id missing)))
    match checkLinkedSchedules promises pair.before pair.after {} (incoming := incoming)
        (initial := initial) with
    | .ok ⟨level, stops, _, ⟨equivalent, exports, throws, stopped⟩⟩ =>
      match level, equivalent with
      | .allOutcomes, runs =>
        return { strength := .runs, exports, holds := runs }
      | .normalCompletion, normal =>
        let allOutcomesFailure : Option (Thunk AllOutcomesFailure) := some (Thunk.mk fun _ =>
          let locate := locateScheduleUnit source candidate before after
          { reason := exact
            namedUnits := refusal.units.eraseDups.map locate
            exchangeInventory := Thunk.mk fun _ => do
              guard (!refusal.units.isEmpty)
              let (checked, refusals) ← ExactProjectedSwap.diagnoseExchanges pair.before.ready
                (before.filter fun u => !u.stmt.inert) (after.filter fun u => !u.stmt.inert)
              let ids := refusals.toList.flatMap fun (earlier, later) => [earlier, later]
              return { checked, refusals, units := ids.eraseDups.map locate } })
        if h : stops = true then
          return { strength := .stops, exports, holds := ⟨⟨normal, throws⟩, stopped h⟩, allOutcomesFailure }
        else
          return { strength := .endings, exports, holds := ⟨normal, throws⟩, allOutcomesFailure }
    | .error pivot => throw (located refusal.units s!"{exact}; {pivot.reason}" pivot.reason exact
        (StructuralRefusal.reasonCode pivot) (StructuralRefusal.regionWitness? pivot)
        (StructuralRefusal.linkedScheduleDifference? pivot))

/-- A capture crossing a possible write cannot use the startup identity as
evidence. Other proofs of the same schedules remain available, e.g. when the
crossed unit only initializes a fresh object. Keep independent deployment
contracts (such as absence of an own prototype key). -/
def checkMoveNaming (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false)
    (incoming : Thunk (Option (IncomingRegions pair.before.ready)) :=
      Thunk.mk fun _ => IncomingRegions.prepare? pair.before.ready) :
    Except MoveRefusal (Checked promises source candidate) := do
  let before := unitsOf pair.before.linked
  let after := unitsOf pair.after.linked
  let some id := captureConflict? before after |
    return ← checkUnder promises pair allowInitializerSwap incoming
  let keep := fun (p : HostPromise) => !(p matches .observations .. | .intrinsic .. | .unreplacedBinding ..)
  let checked ← (checkUnder (promises.filter keep) pair allowInitializerSwap incoming).mapError fun refusal =>
    { refusal with reason := s!"cannot justify the Object.defineProperty capture across unit {id} without stable host reads: {refusal.reason}" }
  return { strength := checked.strength, exports := checked.exports, ordered := checked.ordered
           holds := checked.holds.mono (fun _ hw p hp => hw p (List.mem_filter.mp hp).1)
           allOutcomesFailure := checked.allOutcomesFailure }

def checkLinkedMove (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false) :
    Except String (Checked promises source candidate) :=
  (checkMoveNaming promises pair allowInitializerSwap).mapError (·.reason)

def checkMoveSchedule (promises : List HostPromise) (source candidate : Program)
    (allowInitializerSwap := false) :
    Except MoveRefusal (Checked promises source candidate) := do
  let pair ← (checkProbePair source candidate).mapError MoveRefusal.ofReason
  checkMoveNaming promises pair allowInitializerSwap

end EsmSplit.Approaches.Operations
