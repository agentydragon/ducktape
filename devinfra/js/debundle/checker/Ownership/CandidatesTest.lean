module

import Checker.Ownership.Candidates
import Checker.Spec.Decode
import NativeJS.Input

open ESTree
open Debundle.Checker.AuthoredSpec
open Debundle.Checker.SelectorCandidates

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def moduleSpec (path : String) (spec : Module) : ModuleSpec := { path, spec }

private def mkInput (chunk js : String) (modules : Array ModuleSpec) : IO ChunkProgram := do
  return { chunk, modules, program := (← IO.ofExcept (NativeJS.resolveSource js)).program }

private def bindingMatch (source localName : String) : SourceMatch :=
  { matchSource := source, kind := .bindings ⟨.local localName, #[]⟩ }

private def claimMatch (source : String) : SourceMatch :=
  { matchSource := source, kind := .claimStatement none }

private def onlyChunk (input : ChunkProgram) (useIndex := true) : IO ChunkCandidates := do
  let chunks ← IO.ofExcept (generate #[input] 100000 useIndex)
  match chunks.toList with
  | [chunk] => pure chunk
  | _ => throw (IO.userError s!"expected exactly one chunk, got {chunks.size}")

public def main : IO Unit := do
  -- The 2 is present for the feature index, but never follows the 1s.
  -- Many choices of the earlier arguments fail only at the final literal.
  let call := "f(2, 1, 1, 1, 1, 1, 1)"
  let pattern := "f(ARGS, 1, ARGS, 1, ARGS, 1, ARGS, 2)"
  for (js, selector) in [
      ("const x = " ++ call ++ ";", bindingMatch ("const selected = " ++ pattern ++ ";") "selected"),
      ("const y = 0, x = " ++ call ++ ";", bindingMatch ("const selected = " ++ pattern ++ ";") "selected"),
      (call ++ ";", claimMatch (pattern ++ ";"))] do
    let input ← mkInput "main" js #[moduleSpec "nested" { sourceMatches := #[selector] }]
    for indexed in [true, false] do
      match generate #[input] 50 indexed with
      | .error "selector nested alignment budget exhausted" => pure ()
      | _ => throw (IO.userError s!"nested work escaped the budget: {js}, indexed={indexed}")
      let chunk ← onlyChunk input indexed
      check chunk.entities[0]!.entity.rows.isEmpty "late mismatch unexpectedly produced a row"

  -- A first match cannot be returned as unique when later candidates
  -- exhaust the shared budget, including across a split declaration.
  let bindings := #[moduleSpec "shared" { sourceMatches := #[bindingMatch "const v = f(1);" "v"] }]
  let single ← mkInput "main" "const a = f(1);" bindings
  let many ← mkInput "main" "const a = f(1); const b = f(1), c = f(1), d = f(1); const e = f(1);" bindings
  for indexed in [true, false] do
    let _ ← IO.ofExcept (generate #[single] 32 indexed)
    match generate #[many] 32 indexed with
    | .error why => check (why.endsWith "budget exhausted") why
    | .ok _ => throw (IO.userError "reset the work budget between declarators")
    check ((← onlyChunk many indexed).entities[0]!.entity.rows.size == 5)
      "default budget lost a declarator"

  -- Const declaration run holes are valid in selector templates, but must not
  -- make an uninitialized const valid in ordinary source modules.
  check (!(NativeJS.parse "const DECLARATORS;").isOk)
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

  -- Both optional chains have the same callee and arguments. The optional
  -- step belongs to a different node, even inside a split declaration.
  let chains ← mkInput "main"
    "const a = api?.open(1), b = api.open?.(1); const c = api.open?.(2);"
    #[moduleSpec "chains" { sourceMatches := #[bindingMatch "const selected = obj.open?.(ARGS);" "selected"] }]
  let indexedChains ← onlyChunk chains
  let allChains ← onlyChunk chains false
  check (indexedChains.entities.map (·.entity) == allChains.entities.map (·.entity) &&
      indexedChains.entities[0]!.entity.rows.map (·.places[0]!.binding) == #[some "b", some "c"])
    "indexed optional calls differed from exhaustive matching or included an optional member"
  let optionalCall := Feature.node (.call true)
  let optionalMember := Feature.node (.member true)
  check (indexedChains.context.subjectPositions.byFeature[optionalCall]? == some #[0, 1] &&
      indexedChains.context.unitSubjectPositions.byFeature[optionalCall]? == some #[1, 2] &&
      indexedChains.context.subjectPositions.byFeature[optionalMember]? == some #[0] &&
      indexedChains.context.unitSubjectPositions.byFeature[optionalMember]? == some #[0])
    "optional chain steps lost their distinct statement and declarator postings"

  -- An unchanged statement after a split export has different statement and unit
  -- positions. Its selector must still land on the original unit ordinal.
  let afterSplitInput ← mkInput "main" "export const first = 1, second = 2; const third = 3;"
    #[moduleSpec "after-split" { sourceMatches := #[bindingMatch "const selected = 3;" "selected"] }]
  let afterSplitChunk ← onlyChunk afterSplitInput
  let afterSplitRows := afterSplitChunk.entities[0]!.entity.rows
  check (afterSplitRows.size == 1 && afterSplitRows[0]!.places[0]!.unit == 2 &&
      afterSplitRows[0]!.places[0]!.binding == some "third")
    "the unchanged statement after the split export should match at unit 2"

  -- The per-declarator matcher still applies when a grouped selector also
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
  check (groupedCandidate.entity.columns == #[.named "left", .named "right"]) "grouped selector should have two exports"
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
    "template references should follow the sorted free-name order"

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

  -- Anonymous claims are reported by their index among claim selectors, not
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
  check (afterBindingChunk.entities[1]!.entity.columns == #[.anonymous "main" "mixed-claims" 1 0])
    "anonymous selector outcome should use its anonymous-claim ordinal"

  -- Replay across whole declarations, split units and statement windows.
  -- Each shape has a distractor that refers to a different binding.
  let guardedInput ← mkInput "main"
    ("const a = 1; const b = 2; const wrong = consume(b); const right = consume(a); " ++
     "const x = consume(0, b), y = consume(0, a); function skip() { return b; } function read() { return a; }")
    #[moduleSpec "guarded" {
      sourceMatches := #[
        bindingMatch "const selected = 1;" "selected",
        bindingMatch "const result = consume(AST_CONTAINS_BINDING(selected));" "result",
        bindingMatch "const piece = consume(0, AST_CONTAINS_BINDING(selected));" "piece",
        bindingMatch "const start = 2; STMT_LIST; function reader() { return AST_CONTAINS_BINDING(selected); }" "reader"
      ]
    }]
  let guardedChunk ← onlyChunk guardedInput
  check (guardedChunk.entities.size == 4) "guarded generation should preserve stable entity indices"
  for i in [1:4] do
    check (guardedChunk.entities[i]!.entity.rows.isEmpty)
      "guarded entity should not expose provisional rows before anchor settlement"
  let guardedResults ← IO.ofExcept (settleCandidates guardedChunk)
  for (expected, i) in #["right", "y", "read"].zipIdx 1 do
    let .ok result := guardedResults[i]! | throw (IO.userError s!"guarded replay failed for {expected}")
    check (result.rows.map (·.places[0]!.binding) == #[some expected])
      s!"guarded replay should select only {expected}"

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
