module

public import Checker.Relational.MissingLines
public import Checker.Relational.Refusal

public section

/-! Where the statements of a refused split are, before and after. -/

namespace Debundle.Checker

open CoreJS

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

/-- Why the checker could not show that the split starts up like the original,
with the location of every statement the refusal names. -/
structure ScheduleFailure where
  refusal : Relational.Refusal
  units : List ScheduleUnit
  /-- How the split reaches the modules that hold those statements. -/
  candidateOrder : List CandidateVisit
  /-- Lines of the `host` section that would let the checker follow the statements it stopped at. -/
  missing : Option Relational.HostLines := none

/-- Locate the statements that a refusal names in both programs. `range` gives a
statement's place in its source file. -/
def ScheduleFailure.locate (refusal : Relational.Refusal) (source candidate : Program)
    (before after : List LinkedUnit) (range : Nat → Option (Nat × Nat)) : ScheduleFailure :=
  let index (program : Program) (units : List LinkedUnit) :=
    (units.zipIdx.foldl (fun index (unit, position) => index.insert unit.id position) ({} : Std.HashMap Nat Nat),
      program.modules.foldl (fun index module =>
        module.body.foldl (fun index (id, _) => index.insert id module.name) index) ({} : Std.HashMap Nat String))
  let (sourcePositions, sourceModules) := index source before
  let (candidatePositions, candidateModules) := index candidate after
  let units := refusal.units.map fun id =>
    { id
      source := { module := sourceModules.getD id "no module", position := sourcePositions[id]?, range := range id }
      candidate := { module := candidateModules.getD id "no module", position := candidatePositions[id]? } }
  let (entered, evaluated) := candidate.visit (candidate.modules.length + 1) candidate.entry ([], [])
  { refusal, units, candidateOrder := candidateVisits candidate entered evaluated (units.map (·.candidate.module)) }

end Debundle.Checker

end
