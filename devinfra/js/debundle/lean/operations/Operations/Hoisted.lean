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

/-- Check that both actual links start with the same captured hoisted
functions and export cells. Once those are installed, only the non-inert
schedule needs to be compared. The initializer rule checks every adjacent
exchange against the actual linked prefix. -/
private def checkExactMove {source candidate : Program} (pair : CheckedProbePair source candidate)
    (initial : Option (PLift (pair.before.ready = pair.after.ready)))
    (allowInitializerSwap : Bool) :
    Except ExactProjectedSwap.ExchangeRefusal (PLift (SameExports source candidate ∧
      ∀ w display fuel, runProgram w display fuel source = runProgram w display fuel candidate)) := do
  let some ⟨ready⟩ := initial |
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

/-- A unit's module and zero-based position in one linked schedule. -/
structure ScheduleLocation where
  module : String
  position : Option Nat
  deriving Repr, BEq

def ScheduleLocation.toJson (location : ScheduleLocation) : Lean.Json :=
  Lean.Json.mkObj [
    ("module", .str location.module),
    ("position", location.position.map Lean.toJson |>.getD .null)]

/-- One unit named by the schedule checker, with its locations before and after. -/
structure ScheduleUnit where
  id : Nat
  source : ScheduleLocation
  candidate : ScheduleLocation
  deriving Repr, BEq

def ScheduleUnit.toJson (unit : ScheduleUnit) : Lean.Json :=
  Lean.Json.mkObj [
    ("id", Lean.toJson unit.id),
    ("source", unit.source.toJson),
    ("candidate", unit.candidate.toJson)]

private def locateScheduleUnit (source candidate : Program) (before after : List LinkedUnit) (id : Nat) :
    ScheduleUnit :=
  let locate (program : Program) (units : List LinkedUnit) : ScheduleLocation :=
    { module := ((program.modules.find? (·.body.any (·.1 == id))).map (·.name)).getD "no module"
      position := units.findIdx? (·.id == id) }
  { id, source := locate source before, candidate := locate candidate after }

/-- Each named unit's location, followed by both module evaluation orders. -/
private def describeUnits (source candidate : Program) (before after : List LinkedUnit) (ids : List Nat) :
    String :=
  let moduleName (name : String) :=
    if name == templateProviderName then "synthetic template objects" else s!"`{name}`"
  let position (location : ScheduleLocation) := (location.position.map toString).getD "absent"
  let unit (id : Nat) :=
    let { source := a, candidate := b, .. } := locateScheduleUnit source candidate before after id
    let owner (location : ScheduleLocation) :=
      if location.module == "no module" then location.module else moduleName location.module
    s!"unit {id} in {owner a} at {position a}, then in {owner b} at {position b}"
  let order (p : Program) := ", ".intercalate (p.evalOrder.map moduleName)
  s!"{"; ".intercalate (ids.eraseDups.map unit)}; module evaluation order [{order source}], then [{order candidate}]"

/-- Why the exact check could not establish a layout that passed a weaker rule. -/
structure AllOutcomesFailure where
  reason : String
  namedUnits : List ScheduleUnit

def AllOutcomesFailure.toJson (failure : AllOutcomesFailure) : Lean.Json :=
  Lean.Json.mkObj [("reason", .str failure.reason),
    ("namedUnits", .arr (failure.namedUnits.map ScheduleUnit.toJson |>.toArray))]

/-- A linked-schedule obligation and the units it would move across. -/
structure ScheduleFailure where
  obligation : String
  exactExchange : String
  namedUnits : List ScheduleUnit
  movedUnits : List ScheduleUnit
  crossedUnits : List ScheduleUnit
  regionWitness : Option RegionWitness := none
  obligationCode : Option StructuralRefusalCode := none
  scheduleDifference : Option LinkedScheduleDifference := none
  deriving Repr, BEq

private def ownerField (region : Nat) : List (String × Lean.Json) :=
  (regionOwner? region).toList.map fun id => ("unit", Lean.toJson id)

private def addrToJson (addr : Addr) : Lean.Json :=
  Lean.Json.mkObj <|
    [("region", Lean.toJson addr.region), ("index", Lean.toJson addr.index)] ++ ownerField addr.region

private def bindingToJson (binding : RegionBinding) : Lean.Json :=
  Lean.Json.mkObj [("name", .str binding.name), ("address", addrToJson binding.addr)]

private def nodeToJson (node : HeapNode) : Lean.Json :=
  let kind := match node with | .obj _ => "object" | .cell _ => "binding"
  Lean.Json.mkObj [("kind", .str kind), ("address", addrToJson node.addr)]

private def captureToJson : RegionCapture → Lean.Json
  | .binding b => Lean.Json.mkObj [("kind", .str "binding"), ("binding", bindingToJson b)]
  | .homeObject addr => Lean.Json.mkObj [("kind", .str "home-object"), ("address", addrToJson addr)]
  | .receiver addr => Lean.Json.mkObj [("kind", .str "receiver"), ("address", addrToJson addr)]

private def captureField (capture : Option RegionCapture) : List (String × Lean.Json) :=
  capture.toList.map fun c => ("capture", captureToJson c)

private def windowUnitFields (unit : RegionWindowUnit) : List (String × Lean.Json) :=
  let position := match unit.position with
    | .alreadyEvaluated => "already-evaluated"
    | .wouldBeCrossed => "would-be-crossed"
  [("unit", Lean.toJson unit.id), ("position", .str position)]

private def unitAccessToJson : UnitRegionAccess → Lean.Json
  | .runsInRegion => Lean.Json.mkObj [("kind", .str "runs-in-region")]
  | .captures node capture => Lean.Json.mkObj <|
      [("kind", .str "capture"), ("node", nodeToJson node)] ++ captureField capture

private def pathRootToJson (root : RegionPathRoot) : Lean.Json :=
  let fields := match root with
    | .unitRegion unit _ => [("kind", .str "unit-region")] ++ windowUnitFields unit
    | .unitCapture unit _ capture =>
      [("kind", .str "unit-capture")] ++ windowUnitFields unit ++ captureField capture
    | .handedObject _ => [("kind", .str "handed-object")]
    | .linkedRecord _ => [("kind", .str "linked-record")]
  Lean.Json.mkObj (fields ++ [("node", nodeToJson root.node)])

private def pathStepToJson (step : RegionPathStep) : Lean.Json :=
  let fields := match step with
    | .record _ => [("kind", .str "record")]
    | .closureCapture capture => [("kind", .str "closure-capture"), ("capture", captureToJson capture)]
    | .opaqueCapture slot _ => [("kind", .str "opaque-capture"), ("slot", Lean.toJson slot)]
  Lean.Json.mkObj (fields ++ [("node", nodeToJson step.node)])

private def regionPathToJson (path : RegionAccessPath) : Lean.Json :=
  Lean.Json.mkObj [
    ("root", pathRootToJson path.root),
    ("steps", .arr (path.steps.map pathStepToJson).toArray)]

private def regionCauseToJson : RegionRefusalCause → Lean.Json
  | .windowScope unit access => Lean.Json.mkObj <|
      [("kind", .str "window-scope"), ("access", unitAccessToJson access)] ++ windowUnitFields unit
  | .linkedState path => Lean.Json.mkObj <|
      [("kind", .str "linked-state")] ++ path.toList.map (fun p => ("path", regionPathToJson p))
  | .readOutsideUnits => Lean.Json.mkObj [("kind", .str "read-outside-units")]

private def regionSubjectToJson : ProtectedRegion → Lean.Json
  | .movedAllocation _ bindings => Lean.Json.mkObj [
      ("kind", .str "moved-allocation"), ("bindings", .arr (bindings.map bindingToJson).toArray)]
  | .readBinding _ binding => Lean.Json.mkObj [
      ("kind", .str "read-binding"), ("binding", bindingToJson binding)]

private def regionWitnessToJson (witness : RegionWitness) : Lean.Json :=
  Lean.Json.mkObj <|
    [("region", Lean.toJson witness.subject.region), ("pivotUnit", Lean.toJson witness.subject.pivot),
     ("subject", regionSubjectToJson witness.subject), ("cause", regionCauseToJson witness.cause)] ++
    ownerField witness.subject.region ++
    (witness.windowUnit?.toList.map fun unit => ("accessingUnit", Lean.toJson unit.id))

private def linkedScheduleDifferenceToJson : LinkedScheduleDifference → Lean.Json
  | .unitOrder position sourceUnit candidateUnit => Lean.Json.mkObj [
      ("kind", .str "unit-order"), ("position", Lean.toJson position),
      ("sourceUnit", Lean.toJson sourceUnit), ("candidateUnit", Lean.toJson candidateUnit)]
  | .unitCount sourceCount candidateCount => Lean.Json.mkObj [
      ("kind", .str "unit-count"), ("sourceCount", Lean.toJson sourceCount),
      ("candidateCount", Lean.toJson candidateCount)]
  | .statement position unit => Lean.Json.mkObj [
      ("kind", .str "statement"), ("position", Lean.toJson position), ("unit", Lean.toJson unit)]
  | .receiver position unit => Lean.Json.mkObj [
      ("kind", .str "receiver"), ("position", Lean.toJson position), ("unit", Lean.toJson unit)]
  | .homeObject position unit => Lean.Json.mkObj [
      ("kind", .str "home-object"), ("position", Lean.toJson position), ("unit", Lean.toJson unit)]
  | .scopeBinding position unit name => Lean.Json.mkObj [
      ("kind", .str "scope-binding"), ("position", Lean.toJson position),
      ("unit", Lean.toJson unit), ("name", .str name)]

def ScheduleFailure.toJson (failure : ScheduleFailure) : Lean.Json :=
  Lean.Json.mkObj <|
    [("obligation", .str failure.obligation), ("exactExchange", .str failure.exactExchange),
     ("namedUnits", .arr (failure.namedUnits.map ScheduleUnit.toJson |>.toArray)),
     ("movedUnits", .arr (failure.movedUnits.map ScheduleUnit.toJson |>.toArray)),
     ("crossedUnits", .arr (failure.crossedUnits.map ScheduleUnit.toJson |>.toArray))] ++
    (failure.regionWitness.map fun witness => [("regionWitness", regionWitnessToJson witness)]).getD [] ++
    (failure.scheduleDifference.map fun difference =>
      [("scheduleDifference", linkedScheduleDifferenceToJson difference)]).getD [] ++
    (failure.obligationCode.toList.flatMap fun code =>
      [("obligationCode", .str code.label)] ++ match code with
      | .initializerMayThrowAhead pivot missing =>
        [("pivotUnit", Lean.toJson pivot)] ++
          (if missing.isEmpty then [] else [("missingHostPromises", Lean.toJson (missing.map HostPromise.id))])
      | _ => [])

/-- Build refusal diagnostics from one pass over each linked program and schedule. -/
private def scheduleFailure (source candidate : Program) (before after : List LinkedUnit)
    (ids : List Nat) (obligation exactExchange : String) (obligationCode : Option StructuralRefusalCode)
    (regionWitness : Option RegionWitness)
    (scheduleDifference : Option LinkedScheduleDifference := none) : ScheduleFailure := Id.run do
  let positions (units : List LinkedUnit) : Std.HashMap Nat Nat :=
    units.zipIdx.foldl (fun index (unit, position) => index.insert unit.id position) {}
  let modules (program : Program) : Std.HashMap Nat String :=
    program.modules.foldl (fun index module =>
      module.body.foldl (fun index (id, _) => index.insert id module.name) index) {}
  let sourcePositions := positions before
  let candidatePositions := positions after
  let sourceModules := modules source
  let candidateModules := modules candidate
  let unit (id : Nat) : ScheduleUnit := {
    id,
    source := {
      module := (sourceModules[id]?).getD "no module",
      position := sourcePositions[id]? },
    candidate := {
      module := (candidateModules[id]?).getD "no module",
      position := candidatePositions[id]? } }
  let witnessIds := regionWitness.toList.flatMap fun witness =>
    [witness.subject.pivot] ++ (regionOwner? witness.subject.region).toList ++
      witness.windowUnit?.toList.map (·.id)
  let namedUnits := (ids ++ witnessIds).eraseDups.map unit
  let scheduleIds := before.map (·.id)
  let advances := scheduleIds.filter fun id =>
    match sourcePositions[id]?, candidatePositions[id]? with
    | some sourcePosition, some candidatePosition => candidatePosition < sourcePosition
    | _, _ => false
  let mut crossed := []
  let mut minLaterAdvancer : Option Nat := none
  for id in scheduleIds.reverse do
    match sourcePositions[id]?, candidatePositions[id]? with
    | some sourcePosition, some candidatePosition =>
      if let some minCandidatePosition := minLaterAdvancer then
        if minCandidatePosition < candidatePosition then crossed := id :: crossed
      if candidatePosition < sourcePosition then
        minLaterAdvancer := some <| match minLaterAdvancer with
          | some position => min position candidatePosition
          | none => candidatePosition
    | _, _ => pure ()
  return {
    obligation, exactExchange, namedUnits,
    movedUnits := advances.map unit,
    crossedUnits := crossed.map unit,
    regionWitness, obligationCode, scheduleDifference }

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
  | .ok ⟨exports, runs⟩ =>
    return { strength := .runs, exports, holds := fun w _ display n => runs w display n }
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
          { reason := exact
            namedUnits := refusal.units.eraseDups.map (locateScheduleUnit source candidate before after) })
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
def checkLinkedMoveNaming (promises : List HostPromise) {source candidate : Program}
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
  return { strength := checked.strength, exports := checked.exports
           holds := checked.holds.mono (fun _ hw p hp => hw p (List.mem_filter.mp hp).1)
           allOutcomesFailure := checked.allOutcomesFailure }

def checkLinkedMove (promises : List HostPromise) {source candidate : Program}
    (pair : CheckedProbePair source candidate) (allowInitializerSwap := false) :
    Except String (Checked promises source candidate) :=
  (checkLinkedMoveNaming promises pair allowInitializerSwap).mapError (·.reason)

def checkHoistedMove (promises : List HostPromise) (source candidate : Program)
    (allowInitializerSwap := false) :
    Except MoveRefusal (Checked promises source candidate) := do
  let pair ← (checkProbePair source candidate).mapError MoveRefusal.ofReason
  checkLinkedMoveNaming promises pair allowInitializerSwap

end EsmSplit.Approaches.Operations
