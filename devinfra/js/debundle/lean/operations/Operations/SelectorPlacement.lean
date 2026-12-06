import Operations.Resolved
import Selector.Export

/-! Bridge in-memory selector ownership into the Operations placement model. -/
namespace EsmSplit.Approaches.Operations.Resolved

def Placement.fromSelector (placement : Selector.Export.Placement) : Placement := {
  ownership := {
    chunk := placement.chunkId
    owners := placement.importOrder.toList
    units := placement.units.map fun unit => { ordinal := unit.ordinal, owner := unit.owner }
  }
  sourceSha256 := placement.sourceSha256
  members := placement.units.map fun unit => unit.members.toList
  imports := placement.moduleImports.toList.map fun (owner, imports) =>
    (owner, imports.toList.map fun entry => match entry with
      | .module path => .module path
      | .chunk id => .chunk id)
}


end EsmSplit.Approaches.Operations.Resolved
