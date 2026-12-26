module

public import EsmSplit.CoreJS.Lowering.ESTreeName
public import EsmSplit.CoreJS.Host.HostProfile
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.CoreJS.StructuralRefusal
public import EsmSplit.ESTree.Decode
public import EsmSplit.ESTreeUnits

public section

/-! Per-unit diagnostic reports for linked lowering. -/

namespace CoreJS.LinkedInputCensus

open Lean EsmSplit

/-- Stable JSON tags for the actionable linked-lowering failures. -/
def causeJson : CoreJS.LoweringRefusalCause → Json
  | .unsupportedLinkedExpressionImport =>
    Json.mkObj [("kind", .str "unsupported_linked_expression"), ("expression", .str "ImportExpression")]
  | .unsupportedLinkedExpressionMeta =>
    Json.mkObj [("kind", .str "unsupported_linked_expression"), ("expression", .str "MetaProperty")]

/-- Serialize both the readable reason and its typed cause when one is known. -/
def refusalJson (ordinal : Nat) (refusal : CoreJS.LinkedBehavior.StructuralRefusal) : Json :=
  Json.mkObj
    [("unit", Lean.toJson ordinal), ("reason", .str refusal.reason),
      ("cause", refusal.loweringCause?.map causeJson |>.getD Json.null)]

/-- Count executable units and report each unit's first concrete lowering refusal.
The census does not link providers or try to retain refused units as opaque. -/
def concreteCensus (source : ESTree.Program) : Except String Json := do
  let nodes ← ESTreeUnits.nodes source
  let mut imports : List Name := []
  for j in nodes do
    if let .import_ d := j.item then
      for spec in d.specifiers do
        let localId :=
          match spec with
          | .default l | .namespace l | .named _ l => l
        imports := imports ++ [← ESTreeName.identifier localId]
  let mut units := 0
  let mut refusals : Array Json := #[]
  for (j, i) in nodes.zipIdx do
    let (item, namedExport) ←
      match j.item with
      | .import_ _ | .exportAll _ | .statement .empty | .statement .debugger => continue
      | .exportNamed { declaration := none, .. } => continue
      | .exportNamed { declaration := some d, .. } =>
        pure (ESTree.ModuleItem.statement (.declaration d), true)
      | .exportDefault _ | .statement _ => pure (j.item, false)
    units := units + 1
    if let .error why := LinkedInput.lowerLinkedStatement .openWorldReferences imports i item namedExport then
      refusals := refusals.push (refusalJson i why)
  return Json.mkObj
      [("units", Lean.toJson units), ("lowering_refusals", .arr refusals)]

/-- Print the lowering census for `AST`. -/
def runCensusArgs (args : List String) : IO UInt32 := do
  let [file] := args | throw (IO.userError "usage: AST")
  IO.println (← IO.ofExcept (Json.parse (← IO.FS.readFile file) >>= ESTree.Decode.program >>= concreteCensus)).compress
  return 0

end CoreJS.LinkedInputCensus
