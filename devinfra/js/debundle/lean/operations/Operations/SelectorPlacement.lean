module

public import Operations.Placement
public import Selector.Export

@[expose] public section

/-! Bridge in-memory selector ownership into the Operations placement model. -/
namespace EsmSplit.Approaches.Operations.Resolved

def Placement.fromSelector (placement : Selector.Export.Placement) : Placement :=
  let resolvedImport : Selector.Export.ImportEntry → ImportEntry
    | .module path => .module path
    | .chunk id => .chunk id
    | .qualified id owner => .qualified id owner
  {
    ownership := {
      chunk := placement.chunkId
      owners := placement.importOrder.toList
      units := placement.units.map fun unit => { ordinal := unit.ordinal, owner := unit.owner }
    }
    members := placement.units.map fun unit => unit.members.toList
    imports := placement.moduleImports.toList.map fun (owner, entries) =>
      (owner, entries.toList.map resolvedImport)
    chunkImports := placement.chunkImports.map fun entries => entries.toList.map resolvedImport
  }

end EsmSplit.Approaches.Operations.Resolved
