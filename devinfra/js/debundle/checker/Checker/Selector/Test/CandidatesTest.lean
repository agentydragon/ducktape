module

import Checker.Selector.Candidates
import Checker.Selector.Spec
import NativeJs.Input

open ESTree
open Debundle.Checker.AuthoredSpec
open Debundle.Checker.SelectorCandidates

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def moduleSpec (path : String) (spec : Module) : ModuleSpec := { path, spec }

private def mkInput (chunk js : String) (modules : Array ModuleSpec) : IO ChunkProgram := do
  return { chunk, modules, program := (← IO.ofExcept (NativeJs.resolveSource js)).program }

private def bindingMatch (source localName : String) : SourceMatch :=
  { matchSource := source, kind := .bindings ⟨.local localName, #[]⟩ }

private def claimMatch (source : String) : SourceMatch :=
  { matchSource := source, kind := .claimStatement none }

private def onlyChunk (input : ChunkProgram) (useIndex := true) : IO ChunkCandidates := do
  let chunks ← IO.ofExcept (generate #[input] 100000 useIndex)
  match chunks.toList with
  | [chunk] => pure chunk
  | _ => throw (IO.userError s!"expected exactly one chunk, got {chunks.size}")

private def methodSubsets : IO Unit := do
  let source := "const a = 1, b = 2; class First { read() { return a; } reset() {} } " ++
    "class Second { reset() {} read() { return b; } }"
  let selector := bindingMatch "class K { ANY_METHODS; reset() {} read() { return value; } }" "K"
  let input ← mkInput "main" source #[moduleSpec "methods" { sourceMatches := #[selector] }]
  IO.ofExcept (assertIndexEquivalent #[input])
  let candidate := (← onlyChunk input).entities[0]!.entity
  match Selector.Resolution.decisions candidate (Selector.Resolution.narrow candidate) with
  | #[.ambiguous places] =>
    check (places.size == 2) "lost a class matching the same method subset"
  | _ => throw (IO.userError "two matching classes should remain ambiguous")

  -- The same two classes are distinguishable once the referenced binding settles.
  let guarded := bindingMatch
    "class K { ANY_METHODS; read() { return AST_CONTAINS_BINDING(value); } reset() {} }" "K"
  for template in [selector, guarded] do
    let narrowed ← mkInput "main" source #[moduleSpec "methods" {
      sourceMatches := #[bindingMatch "const value = 1;" "value", template]
    }]
    IO.ofExcept (assertIndexEquivalent #[narrowed])
    let settled ← IO.ofExcept (settleCandidates (← onlyChunk narrowed))
    let .ok result := settled[1]! | throw (IO.userError "failed to resolve a method reference")
    check (result.rows.map (·.places[0]!.binding) == #[some "First"])
      "method reference failed to narrow matching classes to the owner of the selected binding"

  -- A complete candidate with a repeated requested key remains ambiguous under the index.
  let duplicate ← mkInput "main" "class Target { reset() {} 'reset'(x) {} read() { return value; } }"
    #[moduleSpec "methods" { sourceMatches := #[selector] }]
  for indexed in [true, false] do
    let .error reason := generate #[duplicate] 100000 indexed |
      throw (IO.userError "accepted a repeated class method key")
    check (reason.contains "reset") "duplicate method diagnostic omitted the ambiguous name"

public def main : IO Unit := do
  methodSubsets
  -- Const declaration run holes are valid in selector templates, but must not
  -- make an uninitialized const valid in ordinary source modules.
  check (!(NativeJs.parse "const DECLARATORS;").isOk)
    "ordinary JavaScript must reject an uninitialized const"
  let holesInput ← mkInput "main" "const before = 0, actual = 1, after = 2;" #[moduleSpec "holes" {
    sourceMatches := #[bindingMatch "const DECLARATORS_BEFORE, selected = 1, DECLARATORS_AFTER;" "selected"]
  }]
  let holesChunk ← onlyChunk holesInput
  check (holesChunk.entities[0]!.entity.rows.size == 1)
    "bare const declarator holes should match the declaration run"
  check (holesChunk.entities[0]!.entity.rows[0]!.places[0]!.binding == some "actual")
    "declarator holes should retain the selected binding"

  -- A one-declarator selector can match one declarator in a merged source
  -- statement, while its row still names the original source-unit ordinal.
  let splitInput ← mkInput "main" "const first = 1, second = 2;" #[moduleSpec "module" {
    sourceMatches := #[bindingMatch "const selected = 2;" "selected"]
  }]
  let splitChunk ← onlyChunk splitInput
  let splitExhaustive ← onlyChunk splitInput false
  check (splitChunk.entities.map (·.entity) == splitExhaustive.entities.map (·.entity))
    "indexed split-declarator candidates differ from exhaustive matching"
  let some splitCandidate := splitChunk.entities[0]? |
    throw (IO.userError "split-declarator selector produced no entity")
  check (splitCandidate.entity.rows.size == 1) "split-declarator selector should have one row"
  check (splitCandidate.entity.rows[0]!.places[0]!.unit == 1)
    "split-declarator target should map to the second source unit"
  check (splitCandidate.entity.rows[0]!.places[0]!.binding == some "second")
    "split-declarator target should retain the subject binding"

  -- A repeated literal contributes once per statement but once per matching
  -- declarator in the unit index. Later positions follow both split units.
  let repeatedInput ← mkInput "main"
    "const a = 'shared', b = 'shared'; const c = 'other'; const d = 'shared';"
    #[moduleSpec "repeated" { sourceMatches := #[bindingMatch "const selected = 'shared';" "selected"] }]
  let repeated ← onlyChunk repeatedInput
  let exhaustive ← onlyChunk repeatedInput false
  let shared := Feature.literal (.string "shared")
  check (repeated.context.subjectPositions.byFeature[shared]? == some #[0, 2] &&
      repeated.context.unitSubjectPositions.byFeature[shared]? == some #[0, 1, 3])
    "repeated literal lost or duplicated a statement or unit position"
  check (repeated.entities.map (·.entity) == exhaustive.entities.map (·.entity) &&
      repeated.entities[0]!.entity.rows.map (·.places[0]!.binding) == #[some "a", some "b", some "d"])
    "indexed repeated-literal candidates differ from exhaustive source order"

  -- An unchanged statement after a split export has different statement and unit
  -- positions. Its selector must still land on the original unit ordinal.
  let afterSplitInput ← mkInput "main" "export const first = 1, second = 2; const third = 3;"
    #[moduleSpec "after-split" { sourceMatches := #[bindingMatch "const selected = 3;" "selected"] }]
  let afterSplitChunk ← onlyChunk afterSplitInput
  let afterSplitRows := afterSplitChunk.entities[0]!.entity.rows
  check (afterSplitRows.size == 1 && afterSplitRows[0]!.places[0]!.unit == 2 &&
      afterSplitRows[0]!.places[0]!.binding == some "third")
    "the unchanged statement after the split export should match at unit 2"

  -- Rust keeps using the per-declarator matcher when a grouped selector also
  -- targets a free reference declared by a sibling in the same var statement.
  let groupedFreeInput ← mkInput "main"
    "var approximate = (a, b) => lineHeight(a, b) + scale * 2, lineHeight = (a, b) => a * b;"
    #[moduleSpec "grouped-free" {
      sourceMatches := #[{
        matchSource := "var selected = (fontSize, lineHeight) => getLineHeightInPx(fontSize, lineHeight) + EXPR * 2;"
        kind := .bindings ⟨.local "selected", #[.local "getLineHeightInPx"]⟩
      }]
    }]
  let groupedFreeChunk ← onlyChunk groupedFreeInput
  let groupedFree := groupedFreeChunk.entities[0]!.entity
  check (groupedFree.rows.size == 1)
    "grouped single-declarator selector should match despite its free target"
  check (groupedFree.rows[0]!.places.map (·.binding) == #[some "approximate", some "lineHeight"])
    "grouped free target should map to its sibling declaration"

  -- Grouped bindings share one structural match and keep their ordered place
  -- columns through candidate projection.
  let grouped : SourceMatch := {
    matchSource := "const left = 1; const right = left;"
    kind := .bindings ⟨.local "left", #[.local "right"]⟩
  }
  let groupedInput ← mkInput "main" "const first = 1; const second = first;" #[moduleSpec "group" {
    sourceMatches := #[grouped]
  }]
  let groupedChunk ← onlyChunk groupedInput
  let groupedExhaustive ← onlyChunk groupedInput false
  check (groupedChunk.entities.map (·.entity) == groupedExhaustive.entities.map (·.entity))
    "indexed grouped candidates differ from exhaustive matching"
  let some groupedCandidate := groupedChunk.entities[0]? |
    throw (IO.userError "grouped selector produced no entity")
  check (groupedCandidate.entity.exports.size == 2) "grouped selector should have two exports"
  check (groupedCandidate.entity.rows.size == 1) "grouped selector should have one shared row"
  check (groupedCandidate.entity.rows[0]!.places.map (·.binding) == #[some "first", some "second"])
    "grouped targets should map in authored order"

  -- Regex selectors use search semantics: the required pattern may occur in
  -- the middle of a decoded string. The index must retain all string-literal
  -- roots instead of treating the pattern text as an exact token.
  let regexInput ← mkInput "main" "const asset = 'prefix-asset-42-suffix';" #[moduleSpec "regex" {
    sourceMatches := #[bindingMatch
      "const selected = STR_LITERAL_MATCHING_RE('asset-[0-9]+');" "selected"]
  }]
  let regexChunk ← onlyChunk regexInput
  let regexExhaustive ← onlyChunk regexInput false
  check (regexChunk.entities.map (·.entity) == regexExhaustive.entities.map (·.entity))
    "indexed unanchored-regex candidates differ from exhaustive matching"
  check (regexChunk.entities[0]!.entity.rows.size == 1)
    "unanchored regex should match a substring of the source string"

  -- Free names connect only within a chunk. The second candidate keeps its
  -- reference to the first candidate's exported binding for Resolution.settle.
  let sourceModule : Module := {
    sourceMatches := #[{
      matchSource := "const value = 1;"
      kind := .bindings ⟨.detailed "value" (some "selected"), #[]⟩
    }]
  }
  let consumerModule : Module := {
    sourceMatches := #[bindingMatch "const result = wrap(selected);" "result"]
  }
  let program := "const selected = 1; const result = wrap(selected);"
  let referenceInput ← mkInput "main" program #[
    moduleSpec "b" consumerModule,
    moduleSpec "a" sourceModule
  ]
  let referenceChunk ← onlyChunk referenceInput
  check (referenceChunk.entities.size == 2) "both source-match entities should be retained"
  let some reference := referenceChunk.entities[1]!.entity.references.find? (·.name == "selected") |
    throw (IO.userError "consumer candidate omitted `selected` reference")
  check (reference.referent == .projected 0 0)
    "consumer reference should point to the first entity's export column"
  let settled := Selector.Resolution.settle (referenceChunk.entities.map (·.entity))
  check (settled.size == 2) "settlement should retain both entities"
  check (settled[1]!.isOk) "the in-chunk projected reference should settle"
  check (settled[1]!.toOption.get!.rows[0]!.places[0]!.binding == some "result")
    "consumer placement should retain its declared target"

  let sortedReferencesInput ← mkInput "main"
    "const a = 1; const z = 2; const result = consume(z, a);" #[
      moduleSpec "a" { sourceMatches := #[bindingMatch "const alpha = 1;" "alpha"] },
      moduleSpec "b" { sourceMatches := #[bindingMatch "const zeta = 2;" "zeta"] },
      moduleSpec "c" { sourceMatches := #[bindingMatch "const result = consume(zeta, alpha);" "result"] }
    ]
  let sortedReferences ← onlyChunk sortedReferencesInput
  check (sortedReferences.entities[2]!.entity.references.map (·.name) == #["alpha", "consume", "zeta"])
    "template references should follow Rust's sorted free-name order"

  -- Top-level sequence enumeration must retain all claim sites so the later
  -- ambiguity decision sees both units.
  let claim : SourceMatch := claimMatch "initialize();"
  let claimInput ← mkInput "main" "initialize(); initialize();" #[moduleSpec "claims" {
    sourceMatches := #[claim]
  }]
  let claimChunk ← onlyChunk claimInput
  let claimExhaustive ← onlyChunk claimInput false
  check (claimChunk.entities.map (·.entity) == claimExhaustive.entities.map (·.entity))
    "indexed anonymous claim candidates differ from exhaustive matching"
  let claimCandidate := claimChunk.entities[0]!
  check (claimCandidate.entity.rows.size == 2) "claim selector should retain both top-level alignments"
  let narrowed := Selector.Resolution.narrow claimCandidate.entity
  match Selector.Resolution.decisions claimCandidate.entity narrowed with
  | #[.ambiguous places] =>
    check (places.size == 2) "ambiguous claim should expose both source places"
  | _ => throw (IO.userError "two matching claim sites should remain ambiguous")

  -- A run hole is an unconstrained sibling run; its indexed path must retain
  -- every complete alignment and the same claim target positions.
  let runHole : SourceMatch := claimMatch "if (true) { before(); STMT_LIST; after(); }"
  let runHoleInput ← mkInput "main"
    "if (true) { before(); middle(); after(); } if (true) { before(); after(); }" #[moduleSpec "run-hole" {
      sourceMatches := #[runHole]
    }]
  let runHoleChunk ← onlyChunk runHoleInput
  let runHoleExhaustive ← onlyChunk runHoleInput false
  check (runHoleChunk.entities.map (·.entity) == runHoleExhaustive.entities.map (·.entity))
    "indexed run-hole alignments differ from exhaustive matching"
  check (runHoleChunk.entities[0]!.entity.rows.size == 2)
    "indexed run-hole matching lost one complete anonymous claim site"

  let renamedClaimInput ← mkInput "main" "invoke(actual);" #[moduleSpec "renamed-claim" {
    sourceMatches := #[claimMatch "invoke(value);"]
  }]
  let renamedClaimChunk ← onlyChunk renamedClaimInput
  check (renamedClaimChunk.entities[0]!.entity.rows.size == 1)
    "anonymous statement claim did not alpha-match renamed identifiers"

  -- Rust reports anonymous claims by their index among claim selectors, not
  -- by their position among all source_matches entries.
  let afterBindingInput ← mkInput "main" "const x = 1; initialize();" #[moduleSpec "mixed-claims" {
    sourceMatches := #[
      bindingMatch "const selected = 1;" "selected",
      claimMatch "initialize();"
    ]
  }]
  let afterBindingChunk ← onlyChunk afterBindingInput
  check (afterBindingChunk.entities[1]!.identity.selectorIndex == 1)
    "anonymous selector should retain its source_matches index"
  check (afterBindingChunk.entities[1]!.identity.anonymousStatementIndex == some 0)
    "anonymous selector outcome should use its anonymous-claim ordinal"

  -- A guarded entity stays at its stable index with no provisional rows until
  -- its named source-match anchor settles, then replays against that binding.
  let guardedInput ← mkInput "main"
    "const selected = 1; const result = consume(selected);" #[moduleSpec "guarded" {
      sourceMatches := #[
        bindingMatch "const selected = 1;" "selected",
        bindingMatch "const result = consume(AST_CONTAINS_BINDING(selected));" "result"
      ]
    }]
  let guardedChunk ← onlyChunk guardedInput
  check (guardedChunk.entities.size == 2) "guarded generation should preserve both stable entity indices"
  check (guardedChunk.entities[1]!.entity.rows.isEmpty)
    "guarded entity should not expose provisional rows before anchor settlement"
  let guardedResults ← IO.ofExcept (settleCandidates guardedChunk)
  check (guardedResults.size == 2 && guardedResults[1]!.isOk)
    "guarded entity should replay when its named anchor settles"
  check (guardedResults[1]!.toOption.get!.rows.size == 1)
    "guarded replay should retain the source row containing the anchor binding"

  let absentAnchorInput ← mkInput "main" "const result = consume(other);" #[moduleSpec "guarded" {
    sourceMatches := #[bindingMatch
      "const result = consume(AST_CONTAINS_BINDING(missing));" "result"]
  }]
  let absentAnchorChunk ← onlyChunk absentAnchorInput
  let absentAnchorResults ← IO.ofExcept (settleCandidates absentAnchorChunk)
  match absentAnchorResults[0]! with
  | .error (.invalid reason) =>
    check (reason.contains "anchors") "unsettled anchors should produce an explicit invalid result"
  | _ => throw (IO.userError "an unresolved named guard anchor must fail closed")

  let auditInputs := #[
    { splitInput with chunk := "split" },
    { afterSplitInput with chunk := "after-split" },
    { groupedInput with chunk := "grouped" },
    { regexInput with chunk := "regex" },
    { claimInput with chunk := "claim" },
    { runHoleInput with chunk := "run-hole" },
    { guardedInput with chunk := "guarded" },
    { absentAnchorInput with chunk := "absent-anchor" }
  ]
  IO.ofExcept (assertIndexEquivalent auditInputs)
