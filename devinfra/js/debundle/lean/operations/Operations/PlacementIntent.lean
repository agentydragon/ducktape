module

public import Operations.Move
public import EsmSplit.CoreJS.DeploymentPlacement
import EsmSplit.CoreJS.SyntaxMatch

public section

namespace EsmSplit.Approaches.Operations.PlacementIntent

open CoreJS

/-- Replay only ownership. Each source starts with a disjoint range of original
top-level ordinals, including the gaps for imports and export lists. A worker
inherits that range, never a new numbering of the selected statements.
Neither a planned split nor any output module is an input to this replay. -/
def replay (source : Program) (widths : List Nat) (moves : List MoveOperation) :
    Except String (List UnitPlacement) := do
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
  for move in moves do
    let some (start, width) := ranges[move.source]? |
      throw s!"placement: unknown source {move.source}"
    if ranges.contains move.target then throw s!"placement: repeated target {move.target}"
    if move.units.isEmpty then throw s!"placement: no units selected for {move.target}"
    for ordinal in move.units do
      let id := start + ordinal
      unless ordinal < width && owners[id]? == some move.source do
        throw s!"placement: {move.source} does not own original unit {ordinal}"
      owners := owners.insert id move.target
    ranges := ranges.insert move.target (start, width)
  return owners.toList

/-- Every ID occurs exactly once at its replayed owner. Checking the statement
under the same ID preserves the original binding names, including patterns
and deferred code. This is on restored CoreJS syntax, before template installation. -/
structure Realizes (source : Program) (widths : List Nat) (moves : List MoveOperation)
    (actual : Program) : Prop where
  entry : actual.entry = source.entry
  files : (actual.modules.map (·.name)).Perm (source.modules.map (·.name) ++ moves.map (·.target))
  owners : ∃ assignment, replay source widths moves = .ok assignment ∧ Places assignment source actual
  units : (actual.modules.flatMap (·.body)).Perm (source.modules.flatMap (·.body))

def check (source : Program) (widths : List Nat) (moves : List MoveOperation) (actual : Program) :
    Except String (PLift (Realizes source widths moves actual)) := do
  let .isTrue entry := (inferInstance : Decidable (actual.entry = source.entry)) |
    throw "placement: changed entry"
  let expected := source.modules.map (·.name) ++ moves.map (·.target)
  let .isTrue files := (inferInstance : Decidable ((actual.modules.map (·.name)).Perm expected)) |
    throw "placement: output modules differ from original modules and accepted targets"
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
    return ⟨⟨entry, files, ⟨assignment, replayed, placed⟩, by
      refine (List.mergeSort_perm observed byId).symm.trans ?_
      rw [same]
      exact List.mergeSort_perm original byId⟩⟩

theorem check_sound {source widths moves actual}
    (accepted : (check source widths moves actual).isOk = true) :
    Realizes source widths moves actual := by
  cases h : check source widths moves actual with
  | error => rw [h] at accepted; contradiction
  | ok evidence => exact evidence.down

end EsmSplit.Approaches.Operations.PlacementIntent

end
