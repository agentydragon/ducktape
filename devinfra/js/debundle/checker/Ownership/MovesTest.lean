module

meta import Checker.Ownership.Moves
meta import Checker.Ownership.ImportProviders
import Checker.Ownership.Moves
import Checker.Ownership.ImportProviders


open Debundle.Checker.ImportProviders

-- Appending ".mjs" would hide an invalid final path segment.
#guard (SplitPlan.resolvedOwnershipSpec ⟨"main", ["dir/.."], #[⟨0, some "dir/.."⟩]⟩
  "main" "entry.mjs" 1).toOption.isNone

private def providerImports : List CoreJS.Import := [
  { source := "first.mjs", names := [("publicA", "localA"), ("unused", "notUsed")] },
  { source := "second.mjs", names := [("publicB", "localB")] },
  { source := "first.mjs", names := [("publicC", "localC")] },
  { source := "bare.mjs", names := [] },
]

private def providers := index providerImports

-- Restore provider and name order independently of lookup order. A public
-- spelling in the use set does not select a binding with a different alias.
#guard usedBy providers (.ofList ["localC", "localB", "unused", "localA"]) == [
  { source := "first.mjs", names := [("publicA", "localA"), ("publicC", "localC")] },
  { source := "second.mjs", names := [("publicB", "localB")] },
]
#guard usedBy providers {} == []
#guard usedBy providers (.ofList ["unknown", "publicA"]) == []

-- The first request fixes the order even if it has no selected bindings.
-- Keep every occurrence for a local name, including in malformed inputs.
#guard usedBy (index [
  ⟨"z", []⟩, ⟨"y", [("other", "skip")]⟩, ⟨"a", [("default", "x")]⟩,
  ⟨"y", [("b", "x"), ("a", "x")]⟩, ⟨"z", [("c", "x")]⟩]) (.ofList ["x"]) == [
  ⟨"z", [("c", "x")]⟩, ⟨"y", [("b", "x"), ("a", "x")]⟩, ⟨"a", [("default", "x")]⟩]
