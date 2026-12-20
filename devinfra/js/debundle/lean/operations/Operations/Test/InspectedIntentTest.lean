module

import Operations.InspectedIntent
import Operations.Scalar.Startup

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def live {s : GraphState} (a : BatchAttempt s) : IO Unit := do
  let left ← IO.ofExcept (EntryExports.resolve ScalarTree.entry a.pair.before.linked)
  let right ← IO.ofExcept (EntryExports.resolve ScalarTree.entry a.pair.after.linked)
  let some cell := left.lookup "result" | throw (IO.userError "missing original result")
  unless right.lookup "result" == some cell do throw (IO.userError "result redirected")
  for p in [s.installed,a.candidate] do
    let .ok () done := Machine.runProgram ScalarStartup.world [] 128 p | throw (IO.userError "startup")
    let .ok (.num 14) _ := readCell cell done | throw (IO.userError "result changed")

private def run (root : System.FilePath) (authored : Bool) : IO Unit := do
  let frozen ← ScalarAuthored.load root
  unless authored do
    let .error why := ScalarAuthored.resolve frozen | throw (IO.userError "accepted omitted imports")
    unless why.contains "main::pair: missing imports" do throw (IO.userError why)
    return
  let h ← IO.ofExcept (ScalarAuthored.resolve frozen)
  let intent := InspectedIntent.ofHandoff h
  let some pair := intent.claims.find? (·.owner == "pair") | throw (IO.userError "missing owner")
  unless pair.operation.importOrder == .declared [] do
    throw (IO.userError "lost the distinction between omitted and explicitly empty imports")
  match init : GraphState.init [.ecmascript] ScalarTree.entry h.input with
  | .error why => throw (IO.userError why)
  | .ok s =>
    match Resolved.Step.batch h.steps with
    | .batch ms rs order =>
      match seen : s.inspectBatch [] ms rs order with
      | .error why => throw (IO.userError why.reason)
      | .ok a =>
        let ⟨receipt⟩ ← IO.ofExcept (InspectedIntent.check intent init seen)
        have ⟨_origin,_placed,_exports⟩ := receipt.parts
        unless (ScalarTree.owners a.program).Perm ScalarTree.wanted do throw (IO.userError "incorrect split")
        live a
      let swapped := rs.map fun (file,requests) => (file,requests.reverse)
      match seen : s.inspectBatch [] ms swapped order with
      | .error why => throw (IO.userError why.reason)
      | .ok a =>
        -- Inspection and cell identity still succeed. The inspected order differs from the frozen order.
        live a
        let .error "settled requests differ from frozen batch" := InspectedIntent.check intent init seen |
          throw (IO.userError "missed same-name request reversal")
    | _ => throw (IO.userError "expected batch")

public def main (args : List String) : IO Unit := do
  let [original,explicit] := args | throw (IO.userError "expected two roots")
  run original false
  run explicit true
