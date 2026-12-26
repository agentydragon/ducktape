module

public import EsmSplit.ResolverExport

@[expose] public section

/-! Placement data shared by selector resolution and the graph checker. -/

namespace Debundle.Checker.Resolved

/-- An authored import row. -/
inductive ImportEntry where
  | module (owner : String)
  | chunk (id : String)
  | qualified (id owner : String)
  /-- The bundle files that the original module requested, at this position and in source order. -/
  | bundleFiles
  deriving BEq

structure Placement where
  ownership : EsmSplit.ResolvedOwnership
  members : Array (List (String × String))
  imports : List (String × List ImportEntry)
  /-- Exact requests of the original chunk after extraction, including side-effect imports. -/
  chunkImports : Option (List ImportEntry) := none

end Debundle.Checker.Resolved
