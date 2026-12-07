import Operations.Resolved
import Selector.Export

/-! Bridge in-memory selector ownership into the Operations placement model. -/
namespace EsmSplit.Approaches.Operations.Resolved

private def localImport : Selector.Export.ImportEntry → Option ImportEntry
  | .module path => some (.module path)
  | .chunk id => some (.chunk id)
  | .qualified .. => none

def Placement.fromSelector (placement : Selector.Export.Placement) : Except String Placement := do
  if placement.chunkImports.isNone then
    if let some imports := placement.moduleImports.toList.mapM fun (owner, entries) => do
        return (owner, ← entries.toList.mapM localImport) then
      return {
        ownership := {
          chunk := placement.chunkId
          owners := placement.importOrder.toList
          units := placement.units.map fun unit => { ordinal := unit.ordinal, owner := unit.owner }
        }
        sourceSha256 := placement.sourceSha256
        members := placement.units.map fun unit => unit.members.toList
        imports
      }
  -- Both authored and precomputed new import forms go through the placement
  -- decoder. An older decoder rejects an unsupported form instead of dropping it.
  (Placement.decode placement.toJson).mapError (·.display)

end EsmSplit.Approaches.Operations.Resolved
