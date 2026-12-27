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
  { source := "first.mjs", names := [
    { imported := "publicA", localName := "localA" }, { imported := "unused", localName := "notUsed" }] },
  { source := "second.mjs", names := [{ imported := "publicB", localName := "localB" }] },
  { source := "first.mjs", names := [{ imported := "publicC", localName := "localC" }] },
  { source := "bare.mjs", names := [] },
]

private def providers := index providerImports

-- Restore provider and name order independently of lookup order. A public
-- spelling in the use set does not select a binding with a different alias.
#guard usedBy providers (.ofList ["localC", "localB", "unused", "localA"]) == [
  { source := "first.mjs", names := [
    { imported := "publicA", localName := "localA" }, { imported := "publicC", localName := "localC" }] },
  { source := "second.mjs", names := [{ imported := "publicB", localName := "localB" }] },
]
#guard usedBy providers {} == []
#guard usedBy providers (.ofList ["unknown", "publicA"]) == []

-- The first request fixes the order even if it has no selected bindings.
-- Keep every occurrence for a local name, including in malformed inputs.
#guard usedBy (index [
  ⟨"z", []⟩, ⟨"y", [{ imported := "other", localName := "skip" }]⟩,
  ⟨"a", [{ imported := "default", localName := "x" }]⟩,
  ⟨"y", [{ imported := "b", localName := "x" }, { imported := "a", localName := "x" }]⟩,
  ⟨"z", [{ imported := "c", localName := "x" }]⟩]) (.ofList ["x"]) == [
  ⟨"z", [{ imported := "c", localName := "x" }]⟩,
  ⟨"y", [{ imported := "b", localName := "x" }, { imported := "a", localName := "x" }]⟩,
  ⟨"a", [{ imported := "default", localName := "x" }]⟩]
