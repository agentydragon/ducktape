module

meta import Checker.Resolved
meta import Checker.ImportProviders
import Checker.Resolved
import Checker.ImportProviders


open Debundle.Checker.Resolved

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
#guard Debundle.Checker.ImportProviders.usedBy providerImports usedLocals == [
  { source := "first.mjs", names := [("publicA", "localA"), ("publicC", "localC")] },
  { source := "second.mjs", names := [("publicB", "localB")] },
]
#guard Debundle.Checker.ImportProviders.usedBy providerImports (fun _ => false) == []
