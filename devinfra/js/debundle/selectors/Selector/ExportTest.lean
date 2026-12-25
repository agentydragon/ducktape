module

import Selector.Export
import EsmSplit.ESTree.Syntax

public section

open Lean (Json)
open Selector.Export
open Selector.Resolution
open Selector.Source

private def check (condition : Bool) (message : String) : IO Unit := do
  unless condition do throw (IO.userError message)

private def callWithStrings (callee : String) (arguments : Array String) : ESTree.TopLevel := {
  span := none
  item := .statement (.expression
    (.call (.identifier { name := callee })
      (arguments.map fun argument => .expr (.literal { value := some (.string argument) })) false)
    none)
}

private def callStatement (callee argument : String) : ESTree.TopLevel :=
  callWithStrings callee #[argument]

private def memberCallStatement (property argument : String) : ESTree.TopLevel := {
  span := none
  item := .statement (.expression
    (.call (.member {
      object := .identifier { name := "api" }
      property := .identifier { name := property }
      optional := false
    }) #[.expr (.literal { value := some (.string argument) })] false)
    none)
}

private def functionStatement : ESTree.TopLevel := {
  span := none
  item := .statement (.declaration (.function_ {
    span := none
    id := none
    params := #[]
    body := .block #[]
    generator := false
    async := false
    opaqueCaptures := none
  }))
}

private def constStatement : ESTree.TopLevel := {
  span := none
  item := .statement (.declaration (.variable {
    kind := .const
    declarations := #[]
  }))
}

private def diagnosticProgram (body : Array ESTree.TopLevel) : ESTree.Program := {
  body
  sourceType := .module
}

/-- Export diagnostics use only unit positions and names. These fixtures
supply synthetic units, including multiple candidates at the same statement. -/
private def diagnosticIndex (units : Array SourceUnit) : Index :=
  { units, byStatement := #[], imports := {}, declarations := {}, shadowed := {} }

def main : IO Unit := do
  let source := diagnosticIndex #[{ statement := 4, declared := ["minified"] }, { statement := 6, declared := [] }]
  let program := diagnosticProgram <| Array.replicate 7
    ({ span := none, item := .statement .empty } : ESTree.TopLevel)
  let entity : Selector.Resolution.Entity := {
    exports := #["Readable"]
    rows := #[{ places := #[{ unit := 0, binding := some "minified" }] }]
  }
  let info : EntityInfo := {
    chunk := "editor"
    logicalModule := "packages/Demo"
    placementModule := "packages/demo"
    selectorKind := .sourceMatches
    selectorIndex := 0
    targets := #[{ entity := .export "Readable", targetBinding := some "local" }]
    selectorPreview := some "function local() { return local; }"
  }
  let owners := #[{ path := "packages/demo", imports := some #[.module "packages/dependency"] }]
  let output ← IO.ofExcept <| buildOutput program "editor" "0123456789abcdef" #["packages/demo", "unused"]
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
    selectorIndex := 13
    targets := #[{ entity := .export "Ambiguous", targetBinding := some "local" }] }
  let ambiguousResult : Selector.Resolution.Result := .ok {
    rows := #[
      { places := #[{ unit := 0, binding := some "first" }] },
      { places := #[{ unit := 1, binding := some "second" }] }]
    unreferencedRows := 2
  }
  let report ← IO.ofExcept <| buildOutcomeReport program source #[ambiguousEntity] #[ambiguousInfo] #[ambiguousResult]
  check ((report.toJson.compress.contains "ambiguous") &&
    (report.toJson.compress.contains "body_index") ) "ambiguous selector outcome was not reportable"
  let diagnosticReport : OutcomeReport := { outcomes := #[
    {
      chunk := "editor"
      logicalModule := "packages/demo"
      entity := .export "Widget"
      selectorKind := .sourceMatches
      selectorIndex := 4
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
      selectorIndex := 7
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
  let failureJson := diagnosticReport.failureDiagnosticsJson?.getD .null
  let failureRows := (failureJson.getObjVal? "outcomes").toOption.bind (·.getArr?.toOption) |>.getD #[]
  let failureAddresses := failureRows.map fun row =>
    let exportName := (row.getObjVal? "placement").toOption.bind fun placement =>
      (placement.getObjVal? "entity").toOption.bind fun entity =>
        (entity.getObjValAs? String "export").toOption
    (exportName.getD "", (row.getObjValAs? Nat "selector_index").toOption.getD 0)
  check (failureAddresses == #[("AnyFormatter", 7), ("Widget", 4)])
    "typed selector failures lost the authored selector indices"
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
    selectorIndex := 2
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
  let .error ambiguity := canonical
    | throw (IO.userError "ambiguous outcomes must not produce a partial canonical placement")
  check (ambiguity.contains "editor" && ambiguity.contains "packages/Demo" &&
    ambiguity.contains "source_matches[13]" && ambiguity.contains "local" &&
    ambiguity.contains "Ambiguous" && ambiguity.contains "is ambiguous")
    s!"missing authored selector context: {ambiguity}"

  let .error collision := buildPlacement "editor" "0123456789abcdef" #["packages/demo"]
      owners source #[entity, entity] #[info, { info with selectorIndex := 7 }]
      (Selector.Resolution.settle #[entity, entity])
    | throw (IO.userError "duplicate ownership produced a placement")
  check (collision.contains "source_matches[0]" && collision.contains "source_matches[7]")
    s!"missing one of the colliding selectors: {collision}"

  let sharedSiteProgram := diagnosticProgram #[
    callStatement "before" "alpha",
    callStatement "render" "same",
    callStatement "before" "beta",
    callStatement "render" "same",
    callStatement "before" "gamma",
    callStatement "render" "same"]
  let sharedSiteSource := diagnosticIndex #[
      { statement := 1, declared := ["first"] },
      { statement := 1, declared := ["second"] },
      { statement := 3, declared := ["third"] },
      { statement := 5, declared := ["fourth"] }]
  let sharedSiteEntity : Entity := {
    exports := #["SharedSite"]
    rows := #[
      { places := #[{ unit := 0, binding := some "first" }] },
      { places := #[{ unit := 1, binding := some "second" }] },
      { places := #[{ unit := 2, binding := some "third" }] },
      { places := #[{ unit := 3, binding := some "fourth" }] }]
  }
  let sharedSiteResult : Selector.Resolution.Result := .ok {
    rows := #[
      { places := #[{ unit := 0, binding := some "first" }] },
      { places := #[{ unit := 1, binding := some "second" }] },
      { places := #[{ unit := 2, binding := some "third" }] },
      { places := #[{ unit := 3, binding := some "fourth" }] }]
    unreferencedRows := 4
  }
  let sharedSiteReport ← IO.ofExcept <| buildOutcomeReport sharedSiteProgram sharedSiteSource
    #[sharedSiteEntity] #[{ ambiguousInfo with targets := #[{ entity := .export "SharedSite" }] }]
    #[sharedSiteResult]
  let sharedSiteHints := match sharedSiteReport.outcomes[0]?.map (·.outcome) with
    | some (.ambiguous _ false hints) => hints
    | _ => #[]
  check (sharedSiteHints.map (·.candidateBodyIndex) == #[3, 5] &&
    sharedSiteHints.map (·.anchorBodyIndex) == #[2, 4])
    "Rust differentiators must skip shared candidate sites and use the nearest preceding statements"
  check (sharedSiteHints.map (·.anchor) == #[
    Json.mkObj [("kind", .str "string_literal"), ("value", .str "beta")],
    Json.mkObj [("kind", .str "string_literal"), ("value", .str "gamma")]])
    "preceding-statement differentiators must use Rust's serialized feature shape"

  let neighborHints ← IO.ofExcept <| Selector.Diagnostics.differentiators (diagnosticProgram #[
    callStatement "before" "common", callStatement "render" "only",
    callStatement "before" "common", callStatement "render" "same",
    callStatement "before" "only", callStatement "render" "same"]) #[1, 3, 5]
  check (neighborHints.map (·.anchorBodyIndex) == #[1, 4, 4])
    "each offset must count all sites afresh, including sites with an earlier hint"

  let followingProgram := diagnosticProgram #[
    callStatement "before" "neighbor",
    callStatement "render" "same",
    callStatement "before" "neighbor",
    callStatement "render" "same",
    callStatement "after" "different"]
  let followingSource := diagnosticIndex #[{ statement := 1, declared := ["one"] }, { statement := 3, declared := ["two"] }]
  let followingEntity : Entity := {
    exports := #["Following"]
    rows := #[
      { places := #[{ unit := 0, binding := some "one" }] },
      { places := #[{ unit := 1, binding := some "two" }] }]
  }
  let followingResult : Selector.Resolution.Result := .ok {
    rows := #[
      { places := #[{ unit := 0, binding := some "one" }] },
      { places := #[{ unit := 1, binding := some "two" }] }]
    unreferencedRows := 2
  }
  let followingReport ← IO.ofExcept <| buildOutcomeReport followingProgram followingSource
    #[followingEntity] #[{ ambiguousInfo with targets := #[{ entity := .export "Following" }] }]
    #[followingResult]
  let followingHints := match followingReport.outcomes[0]?.map (·.outcome) with
    | some (.ambiguous _ false hints) => hints
    | _ => #[]
  check (followingHints.map (·.candidateBodyIndex) == #[1, 3] &&
    followingHints.map (·.anchorBodyIndex) == #[2, 4] &&
    followingHints[0]?.map (·.anchor) == some
      (Json.mkObj [("kind", .str "string_literal"), ("value", .str "neighbor")]))
    "Rust differentiators must fall through to following statements after preceding features tie"

  let rankedProgram := diagnosticProgram #[
    memberCallStatement "left" "a long stable semantic payload",
    memberCallStatement "right" "another stable semantic payload"]
  let rankedSource := diagnosticIndex #[{ statement := 0, declared := ["left"] }, { statement := 1, declared := ["right"] }]
  let rankedEntity : Entity := {
    exports := #["Ranked"]
    rows := #[
      { places := #[{ unit := 0, binding := some "left" }] },
      { places := #[{ unit := 1, binding := some "right" }] }]
  }
  let rankedResult : Selector.Resolution.Result := .ok {
    rows := #[
      { places := #[{ unit := 0, binding := some "left" }] },
      { places := #[{ unit := 1, binding := some "right" }] }]
    unreferencedRows := 2
  }
  let rankedReport ← IO.ofExcept <| buildOutcomeReport rankedProgram rankedSource
    #[rankedEntity] #[{ ambiguousInfo with targets := #[{ entity := .export "Ranked" }] }]
    #[rankedResult]
  let rankedHints := match rankedReport.outcomes[0]?.map (·.outcome) with
    | some (.ambiguous _ false hints) => hints
    | _ => #[]
  check (rankedHints.map (·.anchor) == #[
    Json.mkObj [("kind", .str "string_literal"), ("value", .str "a long stable semantic payload")],
    Json.mkObj [("kind", .str "string_literal"), ("value", .str "another stable semantic payload")]])
    "Rust ranking must prefer semantic literal values over unique member and callee names"

  let repeatedHints ← IO.ofExcept <| Selector.Diagnostics.differentiators (diagnosticProgram #[
    callWithStrings "render" #["x", "zz", "aa", "aa"],
    callWithStrings "render" #["x", "longer", "bb"]]) #[1, 0]
  check (repeatedHints.map (·.candidateBodyIndex) == #[0, 1] &&
    repeatedHints.map (·.anchor) == #[
      Json.mkObj [("kind", .str "string_literal"), ("value", .str "aa")],
      Json.mkObj [("kind", .str "string_literal"), ("value", .str "bb")]])
    "count a repeated literal once per statement and break equal-cost ties by feature order"

  let volatileProgram := diagnosticProgram #[
    memberCallStatement "left" "asset-a1b2",
    memberCallStatement "right" "asset-c3d4"]
  let volatileReport ← IO.ofExcept <| buildOutcomeReport volatileProgram rankedSource
    #[rankedEntity] #[{ ambiguousInfo with targets := #[{ entity := .export "Ranked" }] }]
    #[rankedResult]
  let volatileHints := match volatileReport.outcomes[0]?.map (·.outcome) with
    | some (.ambiguous _ false hints) => hints
    | _ => #[]
  check (volatileHints.map (·.anchor) == #[
    Json.mkObj [("kind", .str "member_property"), ("value", .str "left")],
    Json.mkObj [("kind", .str "member_property"), ("value", .str "right")]])
    "Rust ranking must discard volatile literal suffixes and prefer the cheaper stable member name"

  let structuralHints ← IO.ofExcept <| Selector.Diagnostics.differentiators
    (diagnosticProgram #[functionStatement, constStatement]) #[0, 1]
  check (structuralHints.map (·.anchor) == #[
    Json.mkObj [("kind", .str "top_level_kind"), ("value", .str "function_declaration")],
    Json.mkObj [("kind", .str "top_level_kind"), ("value", .str "variable_declaration")]])
    "Rust feature enum ordering must prefer top-level kind over arity and variable kind on ties"

  let unsupportedProgram := diagnosticProgram #[
    { span := none, item := .statement (.unknown "FutureStatement" none #[]) },
    callStatement "render" "same"]
  let manyUnits := diagnosticIndex <| (Array.range 6).map fun i => { statement := ⟨i⟩, declared := [] }
  let decide := fun places => decisionValue unsupportedProgram manyUnits info info.targets[0]! (.ambiguous places)
  let places : Array Place := #[
    { unit := 5 }, { unit := 3 }, { unit := 2 }, { unit := 0 }, { unit := 1 }, { unit := 1 }]
  let .error error := decide places
    | throw (IO.userError "duplicate candidates must not trigger truncation")
  check (error == "cannot compute selector differentiator for top-level statement 0: " ++
      "unsupported ESTree statement type: FutureStatement")
    "projection must report the first error in sorted candidate order"
  let .ambiguous listed true #[] ← IO.ofExcept <| decide (places.push { unit := 4 })
    | throw (IO.userError "truncated candidates should bypass differentiator extraction")
  check (listed.map (·.bodyIndex) == #[0, 1, 2, 3, 4]) "truncate only after deduplication and sorting"
  let .error missing := decide (places ++ #[{ unit := 4 }, { unit := 8 }, { unit := 7 }])
    | throw (IO.userError "truncation must not hide invalid candidate units")
  check (missing == "selector place references missing source-unit ordinal 8")
    "candidate projection must report the first missing unit in input order"

end
