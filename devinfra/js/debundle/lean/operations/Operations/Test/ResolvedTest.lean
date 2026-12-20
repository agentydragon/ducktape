module

meta import Operations.Resolved
meta import Operations.ImportProviders
import Operations.Resolved
import Operations.ImportProviders


open EsmSplit.Approaches.Operations.Resolved

private def providerImports : List CoreJS.Import := [
  { source := "first.mjs", names := [("publicA", "localA"), ("unused", "notUsed")] },
  { source := "second.mjs", names := [("publicB", "localB")] },
  { source := "first.mjs", names := [("publicC", "localC")] },
  { source := "bare.mjs", names := [] },
]

private def usedLocals (name : CoreJS.Name) : Bool :=
  name == "localA" || name == "localB" || name == "localC"

-- Preserve provider order, combine repeated provider rows, and match imported
-- local names rather than their exported spellings.
#guard EsmSplit.Approaches.Operations.ImportProviders.usedBy providerImports usedLocals == [
  { source := "first.mjs", names := [("publicA", "localA"), ("publicC", "localC")] },
  { source := "second.mjs", names := [("publicB", "localB")] },
]
#guard EsmSplit.Approaches.Operations.ImportProviders.usedBy providerImports (fun _ => false) == []
