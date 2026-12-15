module

public import EsmSplit.CoreJS.LinkedBehavior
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

/-- Each named unit's location, followed by both module evaluation orders. -/
def describeUnits (source candidate : Program) (before after : List LinkedUnit) (ids : List Nat) :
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

/-- Refused steps in the exchange script, in replay order. For each step
after the first refusal, its prefix assumes the earlier requested exchanges. -/
structure ExchangeInventory where
  checked : Nat
  refusals : Array (Nat × Nat)
  units : List ScheduleUnit

/-- Why the exact check could not establish a layout that passed a weaker rule. -/
structure AllOutcomesFailure where
  reason : String
  namedUnits : List ScheduleUnit
  exchangeInventory : Thunk (Option ExchangeInventory) := Thunk.mk fun _ => none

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

/-- Build refusal diagnostics from one pass over each linked program and schedule. -/
def scheduleFailure (source candidate : Program) (before after : List LinkedUnit)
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

end EsmSplit.Approaches.Operations

end
