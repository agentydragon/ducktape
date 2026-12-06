import Selector.Export

open Lean (Json)
open Selector.Export
open Selector.Resolution
open Selector.Source

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

def main : IO Unit := do
  let source : Index := {
    units := #[{ statement := 4, declared := ["minified"] }, { statement := 6, declared := [] }]
    declarations := {}
    shadowed := {}
  }
  let entity : Selector.Resolution.Entity := {
    exports := #["Readable"]
    rows := #[{ places := #[{ unit := 0, binding := some "minified" }] }]
  }
  let info : EntityInfo := {
    chunk := "editor"
    logicalModule := "packages/Demo"
    placementModule := "packages/demo"
    selectorKind := .sourceMatches
    targets := #[{ entity := .export "Readable", targetBinding := some "local" }]
    selectorPreview := some "function local() { return local; }"
  }
  let owners := #[{ path := "packages/demo", imports := some #[.module "packages/dependency"] }]
  let output ← IO.ofExcept <| buildOutput "editor" "0123456789abcdef" #["packages/demo", "unused"]
    owners source #[entity] #[info] (Selector.Resolution.settle #[entity])
  let expectedPlacement := Json.mkObj [
    ("chunk_id", .str "editor"),
    ("source_sha256", .str "0123456789abcdef"),
    ("import_order", Lean.toJson (["packages/demo"] : List String)),
    ("units", .arr #[
      Json.mkObj [
        ("ordinal", Lean.toJson (0 : Nat)), ("owner", .str "packages/demo"),
        ("members", Json.mkObj [("minified", .str "Readable")])],
      Json.mkObj [("ordinal", Lean.toJson (1 : Nat)), ("owner", .null)]]),
    ("module_imports", Json.mkObj [("packages/demo", .arr #[
      Json.mkObj [("module", .str "packages/dependency")]])])]
  let expectedOutcome := Json.mkObj [
    ("chunk", .str "editor"),
    ("placement", Json.mkObj [
      ("logical_module", .str "packages/Demo"),
      ("entity", Json.mkObj [("export", .str "Readable")]),
      ("selector_kind", .str "source_matches")]),
    ("target_binding", .str "local"),
    ("selector_preview", .str "function local() { return local; }"),
    ("outcome", Json.mkObj [
      ("kind", .str "resolved"), ("body_index", Lean.toJson (4 : Nat)),
      ("binding", .str "minified"),
      ("resolved_by", Json.mkObj [("by", .str "own_selector")])]),
    ("severity", .str "ok")]
  let expected := Json.mkObj [
    ("placement", expectedPlacement),
    ("outcomes", Json.mkObj [
      ("counts", Json.mkObj [("resolved", Lean.toJson (1 : Nat))]),
      ("outcomes", .arr #[expectedOutcome])])]
  check (output.toJson == expected) "export JSON differs from the Rust resolver report shape"
  check (output.outcomes.toRowsJson == .arr #[expectedOutcome])
    "outcome rows differ from the Rust --outcomes-out array shape"

  let ambiguousEntity : Selector.Resolution.Entity := {
    exports := #["Ambiguous"]
    rows := #[
      { places := #[{ unit := 0, binding := some "first" }] },
      { places := #[{ unit := 1, binding := some "second" }] }]
  }
  let ambiguousInfo := { info with
    targets := #[{ entity := .export "Ambiguous", targetBinding := some "local" }] }
  let ambiguousResult : Selector.Resolution.Result := .ok {
    rows := #[
      { places := #[{ unit := 0, binding := some "first" }] },
      { places := #[{ unit := 1, binding := some "second" }] }]
    unreferencedRows := 2
  }
  let report ← IO.ofExcept <| buildOutcomeReport source #[ambiguousEntity] #[ambiguousInfo] #[ambiguousResult]
  check ((report.toJson.compress.contains "ambiguous") &&
    (report.toJson.compress.contains "body_index") ) "ambiguous selector outcome was not reportable"
  let diagnosticReport : OutcomeReport := { outcomes := #[
    {
      chunk := "editor"
      logicalModule := "packages/demo"
      entity := .export "Widget"
      selectorKind := .sourceMatches
      targetBinding := none
      selectorPreview := some "class Widget { open() { STMT_LIST; } }"
      outcome := .noMatch #[{
        bodyIndex := 0
        bindings := #["a"]
        score := 3
        reason := Json.mkObj [("kind", .str "shape")]
      }]
    },
    {
      chunk := "editor"
      logicalModule := "packages/demo"
      entity := .export "AnyFormatter"
      selectorKind := .binding
      targetBinding := none
      selectorPreview := some "function f() { return format(EXPR); }"
      outcome := .ambiguous #[{ bodyIndex := 0 }, { bodyIndex := 1 }] false #[{
        candidateBodyIndex := 0
        anchorBodyIndex := 0
        anchor := Json.mkObj [("kind", .str "string_literal"), ("value", .str "first")]
      }]
    }] }
  let diagnosticJson := diagnosticReport.toJson.compress
  check (diagnosticJson.contains "nearest_unclaimed" && diagnosticJson.contains "differentiators" &&
    diagnosticJson.contains "string_literal") "selector diagnostic payloads did not survive JSON export"
  let diagnosticRows := (diagnosticReport.toRowsJson.getArr?).toOption.getD #[]
  check (diagnosticRows.all fun row =>
    (row.getObjValAs? String "severity").toOption == some "error" &&
      !(row.getObjVal? "target_binding").isOk)
    "Rust outcome rows must include severity and omit absent target bindings"
  let anonymousReport : OutcomeReport := { outcomes := #[{
    chunk := "editor"
    logicalModule := "packages/demo"
    entity := .anonymousStatement 2
    selectorKind := .anonymousStatement
    targetBinding := none
    selectorPreview := none
    outcome := .resolved 8 none #[]
  }] }
  let anonymousRows := (anonymousReport.toRowsJson.getArr?).toOption.getD #[]
  let anonymousRow := anonymousRows[0]!
  check (!(anonymousRow.getObjVal? "target_binding").isOk &&
    !(anonymousRow.getObjVal? "selector_preview").isOk)
    "Rust outcome rows must omit absent selector identity fields"
  let canonical ← pure <| buildPlacement "editor" "0123456789abcdef" #["packages/demo"]
    owners source #[ambiguousEntity] #[ambiguousInfo] #[ambiguousResult]
  let rejectedCanonical := match canonical with
    | .error _ => true
    | .ok _ => false
  check rejectedCanonical "ambiguous outcomes must not produce a partial canonical placement"
