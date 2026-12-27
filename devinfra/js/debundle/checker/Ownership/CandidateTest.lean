module

import Checker.Ownership.Candidate
import NativeJS.Parser


open Lean (Json)
open Debundle.Checker.AuthoredSpec
open Debundle.Checker.SelectorCandidates
open Debundle.Checker.SelectorOutput

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def mkInput (source : String) (modules : Array ModuleSpec) : IO ChunkProgram := do
  let program ← IO.ofExcept (NativeJS.parse source)
  return {
    chunk := "main"
    program
    modules
    sourceSha256 := some "source-fingerprint"
    importOrder := modules.map (·.path)
  }

private def moduleSpec (path : String) (spec : Module) : ModuleSpec := { path, spec }

private def pin (exportName binding : String) : Member := {
  name := some exportName
  binding := { name := binding }
}

private def sourceBinding (template localName : String) : SourceMatch := {
  matchSource := template
  kind := .bindings ⟨.local localName, #[]⟩
}

private def statementClaim (source : String) : SourceMatch := {
  matchSource := source
  kind := .claimStatement none
}

private def pairing : IO Unit := do
  let candidates (value : Nat) := do
    let input ← mkInput "const a = 5; const b = 9;" #[
      moduleSpec "part" { sourceMatches := #[sourceBinding s!"const selected = {value};" "selected"] }]
    let #[chunk] ← IO.ofExcept (generate #[input]) | throw (IO.userError "expected one chunk")
    let #[candidate] := chunk.entities | throw (IO.userError "expected one candidate")
    let (#[entity], #[result]) ← IO.ofExcept (settleWithEntities chunk) |
      throw (IO.userError "expected one settled group")
    pure (candidate, entity, result)
  let (a, ea, ra) ← candidates 5
  let (b, eb, rb) ← candidates 9
  let first ← IO.ofExcept (projectAll [a] [ea] [ra])
  let second ← IO.ofExcept (projectAll [b] [eb] [rb])
  check (first.val.map (·.binding) == [some "a"] && second.val.map (·.binding) == [some "b"])
    "expected distinct declaration witnesses"
  check (!(projectAll [a] [ea] [rb]).isOk) "accepted the other candidate's result"
  check (!(projectAll [a] [eb] [rb]).isOk) "accepted the other entity with its own result"
  check (!(projectAll [a] [ea] []).isOk) "dropped a missing decision group"
  check (!(projectAll [a] [{ ea with columns := #[] }] [ra]).isOk) "truncated decisions"
  check (!(projectAll [a] [{ ea with columns := #[.named "changed"] }] [ra]).isOk) "changed alias"

private def mixedClaims : IO Unit := do
  let input ← mkInput "1; const x = 2; 3; 4;" #[
    moduleSpec "first" { sourceMatches := #[
      statementClaim "1;", sourceBinding "const selected = 2;" "selected", statementClaim "3;"] },
    moduleSpec "second" { sourceMatches := #[statementClaim "4;"] }]
  let output ← IO.ofExcept (resolveOutput input)
  check (output.placement.units.map (·.owner) == #[some "first", some "first", some "first", some "second"])
    "mixed claims lost their owners"
  check (output.placement.units.map (·.members.size) == #[0, 1, 0, 0])
    "anonymous statements contributed member names"
  let claims := output.outcomes.outcomes.filter (·.selectorKind == .anonymousStatement)
  check (claims.map (·.entity) == #[.anonymousStatement 0, .anonymousStatement 1, .anonymousStatement 0])
    "anonymous ordinals should count claims per module"
  let #[chunk] ← IO.ofExcept (generate #[input]) | throw (IO.userError "expected one chunk")
  let (entities, results) ← IO.ofExcept (settleWithEntities chunk)
  let first := chunk.entities[0]!
  let other := { entities[0]! with columns := entities[3]!.columns }
  check (!(projectAll [first] [other] [results[0]!]).isOk)
    "accepted another owner's claim zero for the same row"

public def main : IO Unit := do
  pairing
  mixedClaims
  -- A resolved source match plus a later name pin claim the same
  -- binding across separate logical owners and distinct `var`
  -- source-unit ordinals; matching the second declaration must not make the
  -- binding a second owner.
  let duplicateInput ← mkInput "var value = 1; var value = 2; const fine = 3;" #[
    moduleSpec "keep/me" {
      sourceMatches := #[sourceBinding "var selected = 2;" "selected"]
    },
    moduleSpec "witness/keep" { members := #[pin "PinnedValue" "value"] },
    moduleSpec "good" { members := #[pin "Fine" "fine"] }
  ]
  let duplicateReport ← IO.ofExcept
    (Debundle.Checker.SelectorOutput.resolveReport duplicateInput)
  let duplicateRows := match duplicateReport.toRowsJson with
    | .arr rows => rows
    | _ => #[]
  let expectedDuplicateRow := Json.mkObj [
    ("chunk", .str "main"),
    ("placement", Json.mkObj [
      ("logical_module", .str "keep/me"),
      ("entity", Json.mkObj [("export", .str "selected")]),
      ("selector_kind", .str "source_matches")]),
    ("target_binding", .str "selected"),
    ("selector_preview", .str "var selected = 2;"),
    ("outcome", Json.mkObj [
      ("kind", .str "duplicate_claim"),
      ("binding", .str "value"),
      ("declaration", Json.mkObj [
        ("body_index", Lean.toJson (0 : Nat)),
        ("kind", .str "var")]),
      ("claimed_by", Json.mkObj [
        ("logical_module", .str "witness/keep"),
        ("entity", Json.mkObj [("export", .str "PinnedValue")])])]),
    ("severity", .str "error")]
  check (duplicateRows.contains expectedDuplicateRow)
    "duplicate claim outcome did not match the serialized row shape"
  match Debundle.Checker.SelectorOutput.resolveChunk duplicateInput with
  | .error message =>
    check (message.contains "duplicate_claim") "duplicate binding error omitted its outcome kind"
    check (message.contains "value") "duplicate binding error omitted the exact binding"
    check (message.contains "var" && message.contains "body[0]")
      "duplicate binding error omitted the first declaration"
    check (message.contains "already claimed by witness/keep as `PinnedValue`; duplicate owner keep/me")
      "duplicate claim ordering should keep the direct-pin owner before the source match"
  | .ok _ => throw (IO.userError "same binding in two source units produced a typed placement")
  -- Two declarators in one body statement are separate source units and may
  -- belong to different owners when their binding names differ. This guards
  -- against treating a shared body index or source statement as a collision.
  let distinctInput ← mkInput "const first = 1, second = 2;" #[
    moduleSpec "first/pin" { members := #[pin "First" "first"] },
    moduleSpec "second/source" {
      sourceMatches := #[sourceBinding "const selected = 2;" "selected"]
    }
  ]
  let placement ← IO.ofExcept (Debundle.Checker.SelectorOutput.resolveChunk distinctInput)
  check (placement.ownership.units.size == 2) "different binding names in split declarators should both resolve"
  let firstUnit ← match placement.ownership.units[0]? with
    | some unit => pure unit
    | none => throw (IO.userError "first split declarator is missing")
  let secondUnit ← match placement.ownership.units[1]? with
    | some unit => pure unit
    | none => throw (IO.userError "second split declarator is missing")
  check (firstUnit.owner == some "first/pin") "first declarator lost its pin owner"
  check (secondUnit.owner == some "second/source") "second declarator lost its selector owner"

  -- A nearby spelling is not an exact duplicate even when selectors target
  -- sibling declarations from the same original statement.
  let nearbyInput ← mkInput "const value = 1, values = 2;" #[
    moduleSpec "first/pin" { members := #[pin "Value" "value"] },
    moduleSpec "second/source" {
      sourceMatches := #[sourceBinding "const selected = 2;" "selected"]
    }
  ]
  let nearby ← IO.ofExcept (Debundle.Checker.SelectorOutput.resolveChunk nearbyInput)
  check (nearby.ownership.units.size == 2) "different binding names should not be rejected as duplicates"

  let interleavedInput ← mkInput "const first = 1; const middle = 2; const last = 3;" #[
    moduleSpec "left" { members := #[pin "First" "first", pin "Last" "last"] },
    moduleSpec "center" { members := #[pin "Middle" "middle"] }
  ]
  check ((Debundle.Checker.SelectorOutput.resolveChunk interleavedInput).isOk)
    "owner interleaving changed placement acceptance"

  let duplicateUnitInput ← mkInput "initialize();" #[
    moduleSpec "first" { sourceMatches := #[statementClaim "initialize();"] },
    moduleSpec "second" { sourceMatches := #[statementClaim "initialize();"] }
  ]
  match Debundle.Checker.SelectorOutput.resolveChunkWithDiagnostics duplicateUnitInput with
  | .error refusal =>
    let some duplicate := refusal.conflicts[0]? |
      throw (IO.userError "duplicate-unit refusal omitted its structured finding")
    check (duplicate.map (·.unit) == #[0, 0])
      "duplicate-unit finding did not retain both source claims"
    check (duplicate.map (·.owner) == #["first", "second"])
      "duplicate-unit finding did not retain both destination owners"
  | .ok _ => throw (IO.userError "duplicate source-unit claims became accepted")

  let ambiguousInput ← mkInput "initialize(); initialize();" #[
    moduleSpec "ambiguous" { sourceMatches := #[statementClaim "initialize();"] }]
  let unresolvedInput ← mkInput "const fine = 2;" #[
    moduleSpec "unresolved" { sourceMatches := #[sourceBinding "const selected = 99;" "selected"] }]
  for (input, expected) in [(ambiguousInput, "ambiguous"), (unresolvedInput, "rejected")] do
    match Debundle.Checker.SelectorOutput.resolveChunk input with
    | .error reason => check (reason.contains expected) s!"expected {expected} in selector refusal: {reason}"
    | .ok _ => throw (IO.userError s!"expected selector refusal: {expected}")
