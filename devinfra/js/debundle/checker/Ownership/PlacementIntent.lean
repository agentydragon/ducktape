module

public import Checker.Graph.Move
public import CoreJS.Modules.DeploymentPlacement
import CoreJS.Equivalence.SyntaxMatch

public section

open Debundle.Request

namespace Debundle.Checker.PlacementIntent

open CoreJS

/-- The part of a request that determines ownership. Import order may
change during batch assembly without changing the selected statements. -/
structure Selection where
  source : String
  target : String
  units : List Nat
  deriving DecidableEq

def selection (move : MoveOperation) : Selection := ⟨move.source, move.target, move.units.map (·.toNat)⟩

private structure SourceIndex where
  ranges : Std.HashMap String (Nat × Nat)
  owners : Std.HashMap Nat String

private def indexSources (source : Program) (widths : List Nat) : Except String SourceIndex := do
  unless source.modules.length == widths.length do
    throw "placement: missing source module widths"
  let mut ranges : Std.HashMap String (Nat × Nat) := {}
  let mut owners : Std.HashMap Nat String := {}
  let mut base := 0
  for (m, width) in source.modules.zip widths do
    if ranges.contains m.name then throw s!"placement: duplicate source {m.name}"
    ranges := ranges.insert m.name (base, width)
    for (id, _) in m.body do
      unless base ≤ id && id < base + width && !owners.contains id do
        throw s!"placement: invalid original unit {id} in {m.name}"
      owners := owners.insert id m.name
    base := base + width
  return { ranges, owners }

/-- Check the input namespace and unit identities before installing templates. -/
def checkSources (source : Program) (widths : List Nat) : Except String Unit := do
  unless source.modules.all (fun m => SplitPlan.graphModuleName m.name) do
    throw "placement: expected only file and host modules before template installation"
  let _ ← indexSources source widths

/-- Replay only ownership. Each source starts with a disjoint range of original
top-level ordinals, including the gaps for imports and export lists. The target
module inherits that range; the selected statements keep their original ordinals.
Neither a planned split nor any output module is an input to this replay. -/
private def replaySelections (source : Program) (widths : List Nat) (moves : List Selection) :
    Except String (List UnitPlacement) := do
  let index ← indexSources source widths
  let mut ranges := index.ranges
  let mut owners := index.owners
  for move in moves do
    let some (start, width) := ranges[move.source]? |
      throw s!"placement: unknown source {move.source}"
    if ranges.contains move.target then throw s!"placement: repeated target {move.target}"
    if move.units.isEmpty then throw s!"placement: no units selected for {move.target}"
    for localOrdinal in move.units do
      let id := start + localOrdinal
      unless localOrdinal < width && owners[id]? == some move.source do
        throw s!"placement: {move.source} does not own original unit {localOrdinal}"
      owners := owners.insert id move.target
    ranges := ranges.insert move.target (start, width)
  return owners.toList

def replay (source : Program) (widths : List Nat) (moves : List MoveOperation) :
    Except String (List UnitPlacement) :=
  replaySelections source widths (moves.map selection)

/-- Every ID occurs exactly once at its replayed owner. Checking the statement
under the same ID preserves the original binding names, including patterns
and deferred code. This is on restored CoreJS syntax, before template installation. -/
structure Realizes (source : Program) (widths : List Nat) (moves : List MoveOperation)
    (actual : Program) : Prop where
  entry : actual.entry = source.entry
  files : (actual.modules.map (·.name)).Perm (source.modules.map (·.name) ++ moves.map (·.target))
  paths : (actual.modules.all fun m => SplitPlan.graphModuleName m.name) = true
  owners : ∃ assignment, replay source widths moves = .ok assignment ∧ Places assignment source actual
  units : (actual.modules.flatMap (·.body)).Perm (source.modules.flatMap (·.body))

theorem Realizes.of_selections {source widths actual} {moves requested : List MoveOperation}
    (placed : Realizes source widths moves actual)
    (same : requested.map selection = moves.map selection) : Realizes source widths requested actual := by
  have targets := congrArg (List.map Selection.target) same
  simp only [List.map_map, Function.comp_def, selection] at targets
  refine ⟨placed.entry, ?_, placed.paths, ?_, placed.units⟩
  · rw [targets]
    exact placed.files
  · unfold replay
    rw [same]
    exact placed.owners

def check (source : Program) (widths : List Nat) (moves : List MoveOperation) (actual : Program) :
    Except String (PLift (Realizes source widths moves actual)) := do
  let .isTrue entry := (inferInstance : Decidable (actual.entry = source.entry)) |
    throw "placement: changed entry"
  let expected := source.modules.map (·.name) ++ moves.map (·.target)
  let .isTrue files := (inferInstance : Decidable ((actual.modules.map (·.name)).Perm expected)) |
    throw "placement: output modules differ from original modules and accepted targets"
  -- Places excludes model-only modules. At this boundary every body is a file or stands for a host module.
  let .isTrue paths := (inferInstance : Decidable ((actual.modules.all fun m => SplitPlan.graphModuleName m.name) = true)) |
    throw "placement: expected only file and host modules before template installation"
  match replayed : replay source widths moves with
  | .error reason => throw reason
  | .ok assignment =>
    let ⟨placed⟩ ← checkPlaces assignment source actual
    let byId := fun (a b : Nat × CoreJS.Stmt) => decide (a.1 ≤ b.1)
    let observed := actual.modules.flatMap (·.body)
    let original := source.modules.flatMap (·.body)
    let some ⟨same⟩ := SyntaxMatch.listEq SyntaxMatch.unitEq
        (observed.mergeSort byId) (original.mergeSort byId) |
      throw "placement: output statement or binding differs at its original unit ID"
    return ⟨⟨entry, files, paths, ⟨assignment, replayed, placed⟩, by
      refine (List.mergeSort_perm observed byId).symm.trans ?_
      rw [same]
      exact List.mergeSort_perm original byId⟩⟩

theorem check_sound {source widths moves actual}
    (accepted : (check source widths moves actual).isOk = true) :
    Realizes source widths moves actual := by
  cases h : check source widths moves actual with
  | error => rw [h] at accepted; contradiction
  | ok evidence => exact evidence.down

private theorem uniqueOwner {assignment : List UnitPlacement} {id : Nat} {a b : String}
    (unique : (assignment.map Prod.fst).Nodup)
    (left : (id, a) ∈ assignment) (right : (id, b) ∈ assignment) : a = b := by
  induction assignment with
  | nil => cases left
  | cons head rest ih =>
    obtain ⟨fresh, tail⟩ := List.nodup_cons.mp unique
    rcases List.mem_cons.mp left with rfl | l <;> rcases List.mem_cons.mp right with eq | r
    · exact congrArg Prod.snd eq.symm
    · exact False.elim (fresh (List.mem_map.mpr ⟨_, r, rfl⟩))
    · subst head
      exact False.elim (fresh (List.mem_map.mpr ⟨_, l, rfl⟩))
    · exact ih tail l r

/-- Join ownership and syntax at one original ID. Even equal-valued
declarations must occur with their own bindings in the requested file. -/
theorem Realizes.atOwner {source widths moves actual assignment id owner stmt}
    (placed : Realizes source widths moves actual)
    (replayed : replay source widths moves = .ok assignment)
    (assigned : (id, owner) ∈ assignment)
    (original : (id, stmt) ∈ source.modules.flatMap (·.body)) :
    ∃ m ∈ actual.modules, m.name = owner ∧ (id, stmt) ∈ m.body := by
  obtain ⟨m, member, body⟩ := List.mem_flatMap.mp (placed.units.mem_iff.mpr original)
  obtain ⟨_, same, unique, _, locations⟩ := placed.owners
  rw [replayed] at same
  cases same
  refine ⟨m, member, uniqueOwner unique (locations.mem_iff.mp ?_) assigned, body⟩
  exact List.mem_flatMap.mpr ⟨m, List.mem_filter.mpr ⟨member, List.all_eq_true.mp placed.paths m member⟩,
    List.mem_map.mpr ⟨_, body, rfl⟩⟩

/-- A publication postcondition on the actual decoder result. The equality
from readback transports the graph proof; it does not determine ownership. -/
@[expose]
def Verified (source : Program) (widths : List Nat) (moves : List MoveOperation)
    (decoded : Except String Program) : Prop :=
  ∃ actual, decoded = .ok actual ∧ Realizes source widths moves actual

theorem Realizes.readback {source widths moves program} {decoded : Except String Program}
    (placed : Realizes source widths moves program) (same : decoded = .ok program) :
    Verified source widths moves decoded :=
  ⟨program, same, placed⟩

end Debundle.Checker.PlacementIntent

end
