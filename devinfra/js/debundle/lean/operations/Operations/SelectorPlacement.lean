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

/-- A selected owner emits a module only when at least one of its units survives.
Keep requests for original chunks and preserve the order of the surviving requests. -/
private def Placement.projectImports (placement : Placement) (hasOwner : String → String → Bool) : Placement :=
  let keep : ImportEntry → Bool
    | .module owner => hasOwner placement.ownership.chunk owner
    | .qualified chunk owner => hasOwner chunk owner
    | .chunk _ => true
  { placement with
    imports := placement.imports.map fun (owner, entries) => (owner, entries.filter keep)
    chunkImports := placement.chunkImports.map (·.filter keep) }

/-- Qualified requests can target any selected chunk. Resolve all owners before pruning imports. -/
def projectSubsetImports (chunks : List ChunkPlacement) : List ChunkPlacement :=
  let owners := chunks.flatMap fun c => c.placement.ownership.owners.map (c.chunk, ·)
  let hasOwner := fun chunk owner => owners.contains (chunk, owner)
  chunks.map fun c => { c with placement := c.placement.projectImports hasOwner }

end EsmSplit.Approaches.Operations.Resolved
