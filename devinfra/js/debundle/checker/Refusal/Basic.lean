module

public import Checker.Graph.Identity
public import Checker.Refusal.Evidence

public section

namespace Debundle.Checker

/-- A binding that stays in original module `module` while modules split from
the graph read it, so `module` would have to export it to them: a back edge
into the leftover module (the README's "No back edges"). Units are ordinals
in the source file of the module that holds them. -/
structure BackEdge where
  module : String
  /-- The public name the leftover module would export. -/
  publicName : String
  /-- The binding's source spelling. -/
  binding : String
  /-- The leftover units of `module` that declare `binding`. -/
  declaring : List FileUnitOrdinal
  /-- Each module that reads `binding`, with its reading units. -/
  readers : List (String × List FileUnitOrdinal)

/-- An authored owner within a source chunk. -/
structure ChunkOwner where
  chunk : String
  owner : String
  deriving Repr, BEq, Hashable

/-- One resolved dependency behind a back edge, carried to the refusal JSON boundary. -/
structure DependencyRow where
  readerModule : String
  readerOwner : Option ChunkOwner := none
  readerUnits : List FileUnitOrdinal
  binding : String
  readable : Option String := none
  chunk : String
  module : String
  declaringUnit : FileUnitOrdinal
  /-- The authored owner of the declaring unit; `none` when nothing claims it, a spec gap. -/
  owner : Option String
  deriving Repr, BEq

/-- Stable machine-readable summary of a refusal's primary cause. -/
inductive PrimaryCause where
  | unclaimed
  | ownedDependency
  | direct
  deriving Repr, BEq

def PrimaryCause.label : PrimaryCause → String
  | .unclaimed => "unclaimed"
  | .ownedDependency => "owned_dependency"
  | .direct => "direct"

/-- The refusing checker phase. Import-list failures already explain the request. -/
inductive RefusalKind where
  | importList
  | publicExports
  | other
  deriving BEq

/-- Planning failures always identify the batch move positions (from 1) that
failed before a layout was checked. Checking failures may identify moves whose
units the refusal names. -/
inductive RefusalPhase where
  /-- A declared move failed while constructing the proposed layout. -/
  | planning (implicated : List Nat)
  /-- The constructed layout was checked; some batch moves may be implicated. -/
  | checking (implicated : Option (List Nat) := none)
  deriving Repr, BEq

/-- Why an operation was refused. `backEdges` explains an export mismatch that
bindings left behind caused; `missingDependencies`, when set, carries the
caller's richer typed rows (`Resolved.explain`). Neither affects whether the
operation is refused. -/
structure Refusal where
  reason : String
  kind : RefusalKind := .other
  phase : RefusalPhase := .checking
  backEdges : List BackEdge := []
  missingDependencies : Option (List DependencyRow) := none
  /-- Which statements could not change places, and why. -/
  scheduleFailure : Option ScheduleFailure := none

/-- The positions from 1 of batch moves implicated by this refusal. -/
def Refusal.implicated (refusal : Refusal) : Option (List Nat) :=
  match refusal.phase with
  | .planning moves => some moves
  | .checking moves => moves

/-- Stable, machine-readable summary of the refusal's primary cause. An unclaimed
dependency comes before an owned one; without dependencies the checker refused directly.
`scheduleFailure` keeps the statements that could not change places. -/
def Refusal.primaryCause (refusal : Refusal) : PrimaryCause :=
  let rows := refusal.missingDependencies.getD []
  if rows.isEmpty then .direct
  else if rows.any (·.owner.isNone) then .unclaimed
  else .ownedDependency

def Refusal.ofReason (reason : String) : Refusal := { reason }

end Debundle.Checker

end
