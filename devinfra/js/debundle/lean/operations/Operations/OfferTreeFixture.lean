module

public import Operations.OfferTree
import NativeJs.Input

namespace EsmSplit.Approaches.Operations.BatchSelection.OfferTree.Fixture

open CoreJS CoreJS.LinkedBehavior

public def lastUse (tableRhs keyRhs : String) : IO (GraphState × Batch) := do
  let entry := "entry.mjs"
  let src := s!"const table = {tableRhs}; const key = {keyRhs}; const alias = table; export const pair = [key, alias];"
  let parsed ← IO.ofExcept (NativeJs.resolveSource src)
  let f ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push f)
  let start ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let table ← IO.ofExcept ((start.apply (.move ⟨entry, "table.mjs", [0], .exact []⟩) []).mapError (·.reason))
  let s ← IO.ofExcept ((table.apply (.move ⟨entry, "key.mjs", [1], .exact []⟩) []).mapError (·.reason))
  return (s, ⟨[], [⟨entry, "alias.mjs", [2], .exact ["table.mjs"]⟩], [], .checked⟩)

end EsmSplit.Approaches.Operations.BatchSelection.OfferTree.Fixture
