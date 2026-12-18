module

public import Operations.SelectorRoutes

public section

namespace EsmSplit.Approaches.Operations.NamedSlices

open SelectorResolution

/-- Collect maximal runs in executable order. A row retained by the entry
breaks a run; import/export-only syntax between executable rows does not. -/
private def ownerRuns {files file spec} (origin : WithOrigins files file spec) :
    Except String (Std.HashMap String (List (List Nat))) := do
  let mut runs : Std.HashMap String (List (List Nat)) := {}
  let mut previous : Option String := none
  for i in executable files file do
    let some (j, owner) := row origin.checked.chunk i | throw s!"missing executable row {i}"
    unless i == j do throw s!"stale executable row {i}"
    if let some name := owner then
      let prior := runs.getD name []
      let next := match prior with
        | r :: rs => if previous == owner then (i :: r) :: rs else [i] :: prior
        | [] => [[i]]
      runs := runs.insert name next
    previous := owner
  return runs

/-- Propose a complete per-source inventory before assembling physical moves.
Only a final pin outside the original claims is an inferred helper. -/
def propose {files file spec} (origin : WithOrigins files file spec) (enabled : List String) :
    Except String (List Slice) := do
  let checked := origin.checked
  let named := Std.HashSet.ofList (checked.modules.toList.map fun m => m.canonicalPath.getD m.path)
  let catchall := checked.receipt.mode.catchall
  let split := Std.HashSet.ofList enabled
  unless split.size == enabled.length do throw "duplicate enabled slice owner"
  let runs ← ownerRuns origin
  for name in enabled do
    unless named.contains name && catchall != some name && runs.contains name do
      throw s!"unknown or empty named slice owner {name}"
  let helpers := added origin
  let mut occupied : Std.HashSet String := {}
  let mut inventory := []
  for (owner, reversed) in runs.toList do
    let parts := reversed.reverse.map List.reverse
    let physical ← if split.contains owner then do
        let [canonical] := parts.filter (·.any fun i => !helpers.contains (i, owner))
          | throw s!"{owner}: protected rows must occupy one canonical run"
        pure (parts.map fun r => (if r == canonical then owner else s!"{owner}-part-{r.head!}", r))
      else if checked.chunk.intervalCatchall == some owner then
        if named.contains owner then throw s!"catchall collides with named owner {owner}"
        pure (Resolved.intervals owner parts.flatten)
      else pure [(owner, parts.flatten)]
    for (path, units) in physical do
      if occupied.contains path || (path != owner && (named.contains path || catchall == some path)) then
        throw s!"ambiguous physical slice {path}"
      occupied := occupied.insert path
      inventory := (⟨owner, path, units⟩ : Slice) :: inventory
  return inventory.mergeSort fun a b => a.units.head! ≤ b.units.head!

end EsmSplit.Approaches.Operations.NamedSlices

end
