import Operations.Resolved
import Selector.Export

/-! Bridge in-memory selector ownership into the Operations placement model. -/
namespace EsmSplit.Approaches.Operations.Resolved

def Placement.fromSelector (placement : Selector.Export.Placement) : Placement := {
  chunkId := placement.chunkId
  sourceSha256 := placement.sourceSha256
  importOrder := placement.importOrder.toList
  units := placement.units.map fun unit => {
    ordinal := unit.ordinal
    owner := unit.owner
    members := unit.members.toList
  }
  moduleImports := placement.moduleImports.toList.map fun (owner, imports) =>
    (owner, imports.toList.map fun entry => match entry with
      | .module path => .module path
      | .chunk id => .chunk id)
}

end EsmSplit.Approaches.Operations.Resolved
