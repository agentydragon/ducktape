module

public import EsmSplit.CoreJS.Modules.ProgramLink
public import EsmSplit.CoreJS.StructuralRefusal

public section

/-! Locations and structural witnesses for a move's checked schedules. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

/-- A unit's module and zero-based position in one linked schedule. -/
structure ScheduleLocation where
  module : String
  position : Option Nat
  /-- Half-open UTF-16 offsets when the original source node is available. -/
  range : Option (Nat × Nat) := none
  deriving Repr, BEq

/-- One unit named by the schedule checker, with its locations before and after. -/
structure ScheduleUnit where
  id : Nat
  source : ScheduleLocation
  candidate : ScheduleLocation
  deriving Repr, BEq

def locateScheduleUnit (source candidate : Program) (before after : List LinkedUnit) (id : Nat) :
    ScheduleUnit :=
  let locate (program : Program) (units : List LinkedUnit) : ScheduleLocation :=
    { module := ((program.modules.find? (·.body.any (·.1 == id))).map (·.name)).getD "no module"
      position := units.findIdx? (·.id == id) }
  { id, source := locate source before, candidate := locate candidate after }

/-- One module on the first-visit route to a named unit. Positions count all
candidate modules. Request indices count even imports outside these routes. -/
structure CandidateVisit where
  module : String
  position : Nat
  firstImporter : Option String
  requests : List (Nat × String)
  deriving Repr, BEq

/-- Recover the active stack for each owner from the two lists returned by
`Program.visit` for synchronous [InnerModuleEvaluation](https://tc39.es/ecma262/#sec-innermoduleevaluation).
`entered` is reverse discovery order. Of the modules entered before an owner,
exactly its ancestors finish after it. A later direct import cannot replace
the importer that first entered a cycle. Keep each shared ancestor once. -/
private def candidateVisits (candidate : Program) (entered evaluated owners : List String) :
    List CandidateVisit := Id.run do
  let positions : Std.HashMap String Nat := .ofList evaluated.zipIdx
  let mut parents : Std.HashMap String (Option String) := {}
  for owner in owners.eraseDups do
    let some finish := positions[owner]? | continue
    let mut parent := none
    for name in (entered.dropWhile (· != owner)).reverse do
      if positions[name]?.any (· ≥ finish) then
        parents := parents.insert name parent
        parent := some name
  return evaluated.zipIdx.filterMap fun (name, position) => do
    let firstImporter ← parents[name]?
    let m ← candidate.find name
    let requests := m.imports.zipIdx.filterMap fun (req, i) =>
      if parents.contains req.source then some (i, req.source) else none
    return { module := name, position, firstImporter, requests }

/-- Each named unit's location, followed by both module evaluation orders. -/
private def describeUnits (source candidate : List String) (units : List ScheduleUnit) : String :=
  let moduleName (name : String) :=
    if name == templateProviderName then "synthetic template objects" else s!"`{name}`"
  let position (location : ScheduleLocation) := (location.position.map toString).getD "absent"
  let unit (u : ScheduleUnit) :=
    let owner (location : ScheduleLocation) :=
      if location.module == "no module" then location.module else moduleName location.module
    s!"unit {u.id} in {owner u.source} at {position u.source}, then in {owner u.candidate} at {position u.candidate}"
  let order (modules : List String) := ", ".intercalate (modules.map moduleName)
  s!"{"; ".intercalate (units.map unit)}; module evaluation order [{order source}], then [{order candidate}]"

/-- The checked prefix (including the refused exchange) and the untested suffix. -/
structure ExchangeInventory where
  checked : Nat
  refusals : Array (Nat × Nat)
  untested : Array (Nat × Nat)
  units : List ScheduleUnit

/-- Why the exact check could not establish a layout that passed a weaker rule. -/
structure AllOutcomesFailure where
  reason : String
  namedUnits : List ScheduleUnit
  bindingConflict : Option ExactProjectedSwap.BindingConflict := none
  exchangeInventory : Thunk (Option ExchangeInventory) := Thunk.mk fun _ => none

/-- Preserve the original reason and locations. The optional inventory
describes the saved stop; computing it cannot change the verdict. -/
def AllOutcomesFailure.ofExchange (refusal : ExactProjectedSwap.ExchangeRefusal)
    (locate : Nat → ScheduleUnit) (total : Thunk (Option Nat)) : AllOutcomesFailure :=
  { reason := refusal.reason
    bindingConflict := refusal.bindingConflict
    namedUnits := refusal.units.eraseDups.map locate
    exchangeInventory := Thunk.mk fun _ => do
      let stop ← refusal.exchange
      let untested ← stop.untested.get
      let count ← total.get
      guard (untested.size < count)
      let ids := (stop.pair :: untested.toList).flatMap fun (a, b) => [a, b]
      return { checked := count - untested.size, refusals := #[stop.pair], untested,
               units := ids.eraseDups.map locate } }

/-- A linked-schedule obligation and the units it would move across. -/
structure ScheduleFailure where
  obligation : String
  bindingConflict : Option ExactProjectedSwap.BindingConflict := none
  exactExchange : String
  namedUnits : List ScheduleUnit
  movedUnits : List ScheduleUnit
  crossedUnits : List ScheduleUnit
  candidateOrder : List CandidateVisit
  regionWitness : Option RegionWitness := none
  obligationCode : Option StructuralRefusalCode := none
  scheduleDifference : Option LinkedScheduleDifference := none
  deriving Repr, BEq

/-- Share the indexed unit locations and the candidate's module walk between
the refusal text and the structured evidence. -/
def explainScheduleFailure (source candidate : Program) (before after : List LinkedUnit)
    (ids : List Nat) (reason obligation exactExchange : String) (obligationCode : Option StructuralRefusalCode)
    (regionWitness : Option RegionWitness)
    (scheduleDifference : Option LinkedScheduleDifference := none) : String × ScheduleFailure := Id.run do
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
  let (reason, candidateOrder) := if namedUnits.isEmpty then (reason, []) else
    let (entered, evaluated) := candidate.visit (candidate.modules.length + 1) candidate.entry ([], [])
    let message := if ids.isEmpty then reason else
      s!"{reason} ({describeUnits source.evalOrder evaluated (ids.eraseDups.map unit)})"
    (message, candidateVisits candidate entered evaluated (namedUnits.map (·.candidate.module)))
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
  return (reason, {
    obligation, exactExchange, namedUnits, candidateOrder,
    movedUnits := advances.map unit,
    crossedUnits := crossed.map unit,
    regionWitness, obligationCode, scheduleDifference })

end EsmSplit.Approaches.Operations

end
