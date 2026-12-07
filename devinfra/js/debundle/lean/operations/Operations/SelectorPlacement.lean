import Operations.Resolved
import Selector.Export

/-! Bridge in-memory selector ownership into the Operations placement model. -/
namespace EsmSplit.Approaches.Operations.Resolved

private def resolvedImport : Selector.Export.ImportEntry → ImportEntry
  | .module path => .module path
  | .chunk id => .chunk id
  | .qualified id owner => .qualified id owner

def Placement.fromSelector (placement : Selector.Export.Placement) : Placement := {
  ownership := {
    chunk := placement.chunkId
    owners := placement.importOrder.toList
    units := placement.units.map fun unit => { ordinal := unit.ordinal, owner := unit.owner }
  }
  sourceSha256 := placement.sourceSha256
  members := placement.units.map fun unit => unit.members.toList
  imports := placement.moduleImports.toList.map fun (owner, entries) =>
    (owner, entries.toList.map resolvedImport)
  chunkImports := placement.chunkImports.map fun entries => entries.toList.map resolvedImport
}

end EsmSplit.Approaches.Operations.Resolved
