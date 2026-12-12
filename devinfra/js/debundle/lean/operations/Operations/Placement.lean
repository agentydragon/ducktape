module

public import EsmSplit.ResolverExport

@[expose] public section

/-! Placement data shared by selector resolution and the graph checker. -/

namespace EsmSplit.Approaches.Operations.Resolved

/-- An authored import refers to one owner in this chunk or another chunk. -/
inductive ImportEntry where
  | module (owner : String)
  | chunk (id : String)
  | qualified (id owner : String)
  deriving BEq

structure Placement where
  ownership : EsmSplit.ResolvedOwnership
  members : Array (List (String × String))
  imports : List (String × List ImportEntry)
  /-- Exact requests of the original chunk after extraction, including side-effect imports. -/
  chunkImports : Option (List ImportEntry) := none

end EsmSplit.Approaches.Operations.Resolved
