module

public import Operations.Schedule.Evidence
public import Lean.Data.Json

public section

/-! JSON rendering of a checked schedule's refusal and proof diagnostics. -/

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

def ScheduleLocation.toJson (location : ScheduleLocation) : Lean.Json :=
  Lean.Json.mkObj <| [
    ("module", .str location.module),
    ("position", location.position.map Lean.toJson |>.getD .null)] ++
    location.range.toList.map fun pair => ("range", Lean.toJson pair)

def ScheduleUnit.toJson (unit : ScheduleUnit) : Lean.Json :=
  Lean.Json.mkObj [
    ("id", Lean.toJson unit.id),
    ("source", unit.source.toJson),
    ("candidate", unit.candidate.toJson)]

private def CandidateVisit.toJson (visit : CandidateVisit) : Lean.Json :=
  Lean.Json.mkObj [
    ("module", .str visit.module), ("position", Lean.toJson visit.position),
    ("firstImporter", Lean.toJson visit.firstImporter),
    ("requests", .arr (visit.requests.map fun (index, name) =>
      Lean.Json.mkObj [("index", Lean.toJson index), ("module", .str name)]).toArray)]

private def ExchangeInventory.toJson (inventory : ExchangeInventory) : Lean.Json :=
  Lean.Json.mkObj [
    ("checked", Lean.toJson inventory.checked),
    ("refusals", Lean.toJson inventory.refusals),
    ("untested", Lean.toJson inventory.untested),
    ("units", Lean.toJson (inventory.units.map ScheduleUnit.toJson))]

private def conflictFields (item : Option ExactProjectedSwap.BindingConflict) : List (String × Lean.Json) :=
  item.toList.map fun h =>
    let kind := match h.dependency with
      | .writeRead => "write-read"
      | .readWrite => "read-write"
      | .writeWrite => "write-write"
    ("bindingConflict", Lean.Json.mkObj [
      ("earlier", Lean.toJson h.earlier), ("later", Lean.toJson h.later), ("kind", .str kind)])

def AllOutcomesFailure.toJson (failure : AllOutcomesFailure) (reportExchanges := false) : Lean.Json :=
  Lean.Json.mkObj <|
    [("reason", .str failure.reason),
     ("namedUnits", .arr (failure.namedUnits.map ScheduleUnit.toJson |>.toArray))] ++
    conflictFields failure.bindingConflict ++
    (if reportExchanges then
      failure.exchangeInventory.get.toList.map fun inventory => ("exchangeInventory", inventory.toJson)
    else [])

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
    conflictFields failure.bindingConflict ++
    (if failure.candidateOrder.isEmpty then [] else
      [("candidateOrder", .arr (failure.candidateOrder.map CandidateVisit.toJson).toArray)]) ++
    (failure.regionWitness.map fun witness => [("regionWitness", regionWitnessToJson witness)]).getD [] ++
    (failure.scheduleDifference.map fun difference =>
      [("scheduleDifference", linkedScheduleDifferenceToJson difference)]).getD [] ++
    (failure.obligationCode.toList.flatMap fun code =>
      [("obligationCode", .str code.label)] ++ match code with
      | .initializerMayThrowAhead pivot missing =>
        [("pivotUnit", Lean.toJson pivot)] ++
          (if missing.isEmpty then [] else [("missingHostPromises", Lean.toJson (missing.map HostPromise.id))])
      | _ => [])

end EsmSplit.Approaches.Operations

end
