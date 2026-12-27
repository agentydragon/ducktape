module

public import Checker.Graph.Input
public import Std.Data.HashMap.Basic

public section

namespace Debundle.Checker

/-- A decoded module and its interval start in the flattened graph. -/
structure SourceEntry where
  file : GraphModule
  original : CoreJS.Module
  base : GraphUnitId

/-- Index the final lowered input once per planning pass. Keep the first
occurrence, matching discovery order even before duplicate validation. -/
def GraphInput.sourceIndex (input : GraphInput) : Std.HashMap String SourceEntry := Id.run do
  let mut entries : Std.HashMap String SourceEntry := {}
  let mut base := GraphUnitId.ofNat 0
  for lowered in input.files do
    let file := lowered.source
    let original := lowered.original
    unless entries.contains file.name do
      entries := entries.insert file.name ⟨file, original, base⟩
    base := base.advance file.nodes.size
  return entries

end Debundle.Checker

end
