import Operations.SelectorOutput
import NativeJs.Parser

open Lean (Json)
open EsmSplit.Approaches.Operations.AuthoredSpec
open EsmSplit.Approaches.Operations.SelectorCandidates
open EsmSplit.Approaches.Operations.SelectorOutput

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def mkInput (source : String) (modules : Array ModuleSpec) : IO ChunkProgram := do
  let program ← IO.ofExcept (NativeJs.parse source)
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
  kind := .claimStatement true none none
}

private def expectSubsetFailure (input : ChunkProgram) (subset : OwnershipSubset)
    (expected : String) : IO Unit := do
  match EsmSplit.Approaches.Operations.SelectorOutput.resolveChunkSubset input subset with
  | .error message => check (message.contains expected) s!"subset failure omitted {expected}: {message}"
  | .ok _ => throw (IO.userError s!"ownership subset accepted a canonical selector failure: {expected}")

def main : IO Unit := do
  -- Rust's selector_outcomes_test.rs uses a resolved source match plus a later
  -- name pin as the duplicate-claim witness. This exercises the same exact
  -- binding collision across separate logical owners and distinct `var`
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
    (EsmSplit.Approaches.Operations.SelectorOutput.resolveReport duplicateInput)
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
    "duplicate claim outcome did not match Rust's serialized row shape"
  match EsmSplit.Approaches.Operations.SelectorOutput.resolveChunk duplicateInput with
  | .error message =>
    check (message.contains "duplicate_claim") "duplicate binding error omitted its outcome kind"
    check (message.contains "value") "duplicate binding error omitted the exact binding"
    check (message.contains "var" && message.contains "body[0]")
      "duplicate binding error omitted the first declaration"
    check (message.contains "already claimed by witness/keep as `PinnedValue`; duplicate owner keep/me")
      "duplicate claim ordering should keep Rust's direct-pin owner before the source match"
  | .ok _ => throw (IO.userError "same binding in two source units produced a typed placement")
  let goodOnlySubset : OwnershipSubset := { modules := #[{
    chunk := "main", module := "good", bindings := some #["Fine"]
  }] }
  expectSubsetFailure duplicateInput goodOnlySubset "duplicate_claim"

  -- Two declarators in one body statement are separate source units and may
  -- belong to different owners when their binding names differ. This guards
  -- against treating a shared body index or source statement as a collision.
  let distinctInput ← mkInput "const first = 1, second = 2;" #[
    moduleSpec "first/pin" { members := #[pin "First" "first"] },
    moduleSpec "second/source" {
      sourceMatches := #[sourceBinding "const selected = 2;" "selected"]
    }
  ]
  let placement ← IO.ofExcept (EsmSplit.Approaches.Operations.SelectorOutput.resolveChunk distinctInput)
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
  let nearby ← IO.ofExcept (EsmSplit.Approaches.Operations.SelectorOutput.resolveChunk nearbyInput)
  check (nearby.ownership.units.size == 2) "different binding names should not be rejected as duplicates"

  -- Ownership subsets filter individual readable members in memory, leaving
  -- other claims on the same module and unrelated owners in the source chunk.
  let memberSubsetInput ← mkInput "const first = 1; const second = 2; const third = 3;" #[
    moduleSpec "picked" {
      members := #[pin "First" "first", pin "Second" "second"]
      imports := some #[.module "omitted", .chunk "editor", .qualified "editor" "kept", .qualified "editor" "omitted"]
    },
    moduleSpec "omitted" { members := #[pin "Omitted" "third"] }
  ]
  let memberSubsetJson ← IO.ofExcept (Json.parse
    "{\"modules\":[{\"chunk\":\"main\",\"module\":\"picked\",\"bindings\":[\"First\"]}]}" )
  let memberSubset ← IO.ofExcept (OwnershipSubset.parse memberSubsetJson)
  let subset := { memberSubset with modules := memberSubset.modules ++ #[
    { chunk := "editor", module := "kept" },
    { chunk := "editor", module := "omitted", bindings := some #[] }] }
  let mainPlacement ← IO.ofExcept
    (EsmSplit.Approaches.Operations.SelectorOutput.resolveChunkSubset { memberSubsetInput with
      chunkImports := some #[.module "omitted", .chunk "editor", .module "picked"] }
      subset)
  let editor ← mkInput "const kept = 1; const omitted = 2;" #[
    moduleSpec "kept" { members := #[pin "Kept" "kept"] },
    moduleSpec "omitted" { members := #[pin "Omitted" "omitted"] }]
  let editorPlacement ← IO.ofExcept (resolveChunkSubset { editor with chunk := "editor" } subset)
  let [projected, _] := EsmSplit.Approaches.Operations.Resolved.projectSubsetImports [
      ⟨"main", "main.js", mainPlacement⟩, ⟨"editor", "editor.js", editorPlacement⟩]
    | throw (IO.userError "projection changed the number of chunks")
  let memberPlacement := projected.placement
  check (memberPlacement.ownership.owners == ["picked"])
    "subset should retain only the selected owner"
  check ((memberPlacement.ownership.units[0]?.map (·.owner)).getD none == some "picked")
    "subset lost its selected member claim"
  check (memberPlacement.members[0]?.getD [] == [("first", "First")])
    "subset retained a member absent from its binding selection"
  check ((memberPlacement.ownership.units[1]?.map (·.owner)).getD none == none)
    "subset retained an unselected member claim"
  check ((memberPlacement.ownership.units[2]?.map (·.owner)).getD none == none)
    "subset retained a claim from a module absent from the selection"
  check (memberPlacement.imports == [("picked", [.chunk "editor", .qualified "editor" "kept"])] &&
      memberPlacement.chunkImports == some [.chunk "editor", .module "picked"])
    "subset kept a missing module request or changed the order of retained requests"
  let unknownBindingJson ← IO.ofExcept (Json.parse
    "{\"modules\":[{\"chunk\":\"main\",\"module\":\"picked\",\"bindings\":[\"Typo\"]}]}" )
  let unknownBinding ← IO.ofExcept (OwnershipSubset.parse unknownBindingJson)
  match EsmSplit.Approaches.Operations.SelectorOutput.resolveChunkSubset memberSubsetInput unknownBinding with
  | .error message => check (message.contains "unknown binding") "unknown subset binding error was unclear"
  | .ok _ => throw (IO.userError "unknown ownership-subset binding was accepted")

  -- Anonymous claim indices are independent from member selector positions
  -- and the selection retains exactly the requested statement.
  let anonymousSubsetInput ← mkInput "initialize(1); initialize(2);" #[moduleSpec "claims" {
    sourceMatches := #[
      statementClaim "initialize(1);",
      statementClaim "initialize(2);"
    ]
  }]
  let anonymousSubsetJson ← IO.ofExcept (Json.parse
    "{\"modules\":[{\"chunk\":\"main\",\"module\":\"claims\",\"anonymous_statements\":[1]}]}" )
  let anonymousSubset ← IO.ofExcept (OwnershipSubset.parse anonymousSubsetJson)
  let anonymousPlacement ← IO.ofExcept
    (EsmSplit.Approaches.Operations.SelectorOutput.resolveChunkSubset anonymousSubsetInput anonymousSubset)
  check ((anonymousPlacement.ownership.units[0]?.map (·.owner)).getD none == none)
    "anonymous subset retained the unselected statement"
  check ((anonymousPlacement.ownership.units[1]?.map (·.owner)).getD none == some "claims")
    "anonymous subset lost the selected statement"

  -- Rust resolves and validates the entire canonical spec before constructing
  -- its selected view. Excluded owners therefore cannot hide an ambiguous or
  -- unresolved authored selector.
  let ambiguousSubsetInput ← mkInput "initialize(); initialize(); const fine = 2;" #[
    moduleSpec "ambiguous" { sourceMatches := #[statementClaim "initialize();"] },
    moduleSpec "good" { members := #[pin "Fine" "fine"] }
  ]
  let ambiguousSelected : OwnershipSubset := { modules := #[{ chunk := "main", module := "ambiguous" }] }
  let goodSelected : OwnershipSubset := { modules := #[{
    chunk := "main", module := "good", bindings := some #["Fine"]
  }] }
  expectSubsetFailure ambiguousSubsetInput ambiguousSelected "ambiguous"
  expectSubsetFailure ambiguousSubsetInput goodSelected "ambiguous"

  let unresolvedSubsetInput ← mkInput "const fine = 2;" #[
    moduleSpec "unresolved" { sourceMatches := #[sourceBinding "const selected = 99;" "selected"] },
    moduleSpec "good" { members := #[pin "Fine" "fine"] }
  ]
  let unresolvedSelected : OwnershipSubset := { modules := #[{ chunk := "main", module := "unresolved" }] }
  expectSubsetFailure unresolvedSubsetInput unresolvedSelected "rejected"
  expectSubsetFailure unresolvedSubsetInput goodSelected "rejected"
