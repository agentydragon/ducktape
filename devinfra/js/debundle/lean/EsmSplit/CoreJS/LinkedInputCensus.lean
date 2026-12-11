import EsmSplit.CoreJS.FromESTree
import EsmSplit.CoreJS.OpaqueContext
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.CoreJS.OpaqueInput
import EsmSplit.CoreJS.StableIntrinsicDescriptor
import EsmSplit.CoreJS.StructuralRefusal
import EsmSplit.ESTree.Decode
import EsmSplit.ESTreeUnits

/-! Per-unit diagnostic reports for linked lowering. -/

namespace CoreJS.LinkedInputCensus

open Lean EsmSplit

/-- Both reports use the same concrete lowering and opaque fallback. The
first concrete refusal stays available even if retaining the unit succeeds. -/
structure CensusUnit where
  ordinal : Nat
  statement : Except String Stmt
  concreteRefusal : Option CoreJS.LinkedBehavior.StructuralRefusal

/-- Stable JSON tags for the actionable linked-lowering failures. -/
def causeJson : CoreJS.LoweringRefusalCause → Json
  | .unsupportedGlobal name =>
    Json.mkObj [("kind", .str "unsupported_global"), ("name", .str name)]
  | .unsupportedLinkedExpressionImport =>
    Json.mkObj [("kind", .str "unsupported_linked_expression"), ("expression", .str "ImportExpression")]
  | .unsupportedLinkedExpressionMeta =>
    Json.mkObj [("kind", .str "unsupported_linked_expression"), ("expression", .str "MetaProperty")]

/-- Serialize both the readable reason and its typed cause when one is known. -/
def refusalJson (ordinal : Nat) (refusal : CoreJS.LinkedBehavior.StructuralRefusal) : Json :=
  Json.mkObj
    [("unit", Lean.toJson ordinal), ("reason", .str refusal.reason),
      ("cause", refusal.loweringCause?.map causeJson |>.getD Json.null)]

/-- The opaque fallback for a default export expression, which is not a statement. -/
private def opaqueDefaultExpression (e : ESTree.Expr) : Except String Stmt := do
  if let some why := Lower.outsideModelNode false (.ofExpr e) then
    throw why
  if OpaqueContext.needsOpaqueContext (.ofExpr e) (wholeUnit := true) then
    throw "opaque unit requires source-module or method context"
  throw s!"unsupported opaque module statement {(ESTree.Node.expr e).type}"

/-- Diagnose concrete and retained lowering per executable unit. Providers are
not linked; retaining a unit here does not certify a split. -/
def censusUnits (source : ESTree.Program) (profile : HostProfile := .empty) :
    Except String (Array CensusUnit) := do
  let nodes ← ESTreeUnits.nodes source
  let mut imports : List Name := []
  for j in nodes do
    if let .import_ d := j.item then
      for spec in d.specifiers do
        let localId :=
          match spec with
          | .default l | .namespace l | .named _ l => l
        imports := imports ++ [← ESTreeName.identifier localId]
  let mut units := #[]
  for (j, i) in nodes.zipIdx do
    let (item, namedExport, retained) ←
      match j.item with
      | .import_ _ | .exportAll _ | .statement .empty | .statement .debugger => continue
      | .exportNamed { declaration := none, .. } => continue
      | .exportNamed { declaration := some d, .. } =>
        pure (ESTree.ModuleItem.statement (.declaration d), true, OpaqueInput.unit i (.declaration d))
      | .exportDefault (.expression e) => pure (j.item, false, opaqueDefaultExpression e)
      | .exportDefault (.function_ f) => pure (j.item, false, OpaqueInput.unit i (.declaration (.function_ f)))
      | .exportDefault (.class_ c) => pure (j.item, false, OpaqueInput.unit i (.declaration (.class_ c)))
      | .statement s => pure (j.item, false, OpaqueInput.unit i s)
    let lowered := LinkedInput.lowerLinkedStatement profile imports i item namedExport
    let result :=
      match lowered with
      | .ok stmt => .ok stmt
      | .error why =>
        match retained with
        | .ok stmt => .ok stmt
        | .error opaqueWhy => .error s!"{why.reason}; opaque: {opaqueWhy}"
    let refusal :=
      match lowered with
      | .error why => some why
      | .ok _ => none
    units := units.push ⟨i, result, refusal⟩
  return units

/-- Diagnose concrete linked lowering in isolation. Providers are not linked,
and each unit records only its first refusal. -/
def concreteCensus (source : ESTree.Program) (profile : HostProfile) : Except String Json := do
  let units ← censusUnits source profile
  let mut refusals : Array Json := #[]
  for unit in units do
    if let some why := unit.concreteRefusal then
      refusals := refusals.push (refusalJson unit.ordinal why)
  return Json.mkObj
      [("hostProfile", Lean.toJson profile.label), ("units", Lean.toJson units.size),
        ("lowering_refusals", .arr refusals)]

/-- Census-only shortcuts select the empty and ECMAScript profiles. Other
contracts use the certified path's reader; their premises do not change a
syntactic census. -/
def censusProfile (j : Json) : Except String HostProfile := do
  if j == Json.mkObj [("profile", .str "empty")] then
    return .empty
  if j == Json.mkObj [("profile", .str "ecmascript")] then
    return .ecmascript
  return (← StableIntrinsic.readContract j).1

/-- Run a census report on `AST [--host-contract FILE]`, printing one line of
JSON. The default is the empty production profile; `allowNodeRecording` also
admits `AST --node-recording`. -/
def runCensusArgs (report : ESTree.Program → HostProfile → Except String Json) (allowNodeRecording : Bool)
    (args : List String) : IO UInt32 := do
  let input : Except String (String × HostProfile) ←
    match args with
    | [file] => pure (.ok (file, .empty))
    | [file, "--node-recording"] =>
      pure (if allowNodeRecording then .ok (file, .nodeRecording) else .error "--node-recording is not accepted")
    | [file, "--host-contract", contract] =>
      pure ((Json.parse (← IO.FS.readFile contract) >>= censusProfile).map (file, ·))
    | _ => pure (.error "usage: AST [--host-contract FILE]")
  let report ← match input with
    | .error why => pure (.error why)
    | .ok (file, profile) => do
      pure (Json.parse (← IO.FS.readFile file) >>= ESTree.Decode.program >>= (report · profile))
  match report with
  | .ok result =>
    IO.println result.compress;
    pure 0
  | .error why =>
    IO.eprintln why;
    pure 1

end CoreJS.LinkedInputCensus
