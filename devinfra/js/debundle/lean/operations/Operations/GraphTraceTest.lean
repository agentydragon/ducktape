import Operations.Graph
import Operations.GraphTrace
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.Run
import EsmSplit.ESTree.Node

open CoreJS CoreJS.LinkedBehavior EsmSplit.ESTree

namespace EsmSplit.Approaches.Operations

private def declarationNode (name : String) (init : Option ESTree.Expr) : ESTree.TopLevel :=
  { span := none
    item := .statement (.declaration (.variable
      { kind := .let_
        declarations := #[{
          span := none
          id := .identifier { name, declares := true }
          init
        }] })) }

private def completedNode : ESTree.TopLevel := declarationNode "completed" none

private def failedNode : ESTree.TopLevel :=
  declarationNode "failed" (some (.identifier { name := "missing" }))

private def sourceModule : CoreJS.Module :=
  { name := "trace.mjs"
    imports := []
    body := [
      (0, .decl .let_ "completed" .undef),
      (1, .decl .let_ "failed" (.var "missing")),
    ]
    exports := [] }

private def graphInput : GraphInput := Id.run do
  let nodes := #[completedNode, failedNode]
  let source := "let completed; let failed = missing;"
  let file : GraphModule :=
    { name := "trace.mjs"
      ast := { body := nodes, sourceType := .module, sourceText := some source }
      source
      nodes }
  return { files := #[(file, sourceModule, [])] }

private def testStoppedPrefix : IO Unit := do
  let graph ← IO.ofExcept (GraphState.init [] "trace.mjs" graphInput)
  let .ok original := graph.originalLink | throw (IO.userError "failed to link trace fixture")
  let link := original.link
  let units := unitsOf link.linked
  let traced := traceUnits 1000 0 units link.ready
  let report ← IO.ofExcept (graph.reportTrace units traced)
  match traced with
  | .normal .. => throw (IO.userError "trace unexpectedly completed past its failing source unit")
  | .stopped count _ failed _ =>
    unless report.count == count && report.count == 1 do
      throw (IO.userError "trace did not retain the completed unit count")
    unless report.completed.size == 1 do
      throw (IO.userError "trace did not record exactly the completed prefix")
    let some completed := report.completed[0]? | throw (IO.userError "missing completed source unit")
    unless completed.id == GraphUnitId.ofNat 0 && completed.module == "trace.mjs" &&
        completed.ordinal == FileUnitOrdinal.ofNat 0 && completed.declarations == ["completed"] &&
        completed.node == completedNode do
      throw (IO.userError "completed source unit did not retain its source identity")
    let some failure := report.failed | throw (IO.userError "trace omitted the failing source unit")
    unless failure.id == GraphUnitId.ofNat failed.id && failure.id == GraphUnitId.ofNat 1 &&
        failure.module == "trace.mjs" && failure.ordinal == FileUnitOrdinal.ofNat 1 &&
        failure.declarations == ["failed"] && failure.node == failedNode do
      throw (IO.userError "failing source unit did not retain its module and node identity")

def main : IO Unit := testStoppedPrefix

end EsmSplit.Approaches.Operations
