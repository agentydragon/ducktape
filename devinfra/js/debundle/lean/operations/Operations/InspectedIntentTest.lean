module

import Operations.InspectedIntent
import Operations.ScalarStartup

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def live {s : GraphState} (a : BatchAttempt s) : IO Unit := do
  let left ← IO.ofExcept (EntryExports.resolve ScalarTree.entry a.pair.before.linked)
  let right ← IO.ofExcept (EntryExports.resolve ScalarTree.entry a.pair.after.linked)
  let some cell := left.lookup "result" | throw (IO.userError "missing original result")
  unless right.lookup "result" == some cell do throw (IO.userError "result redirected")
  for p in [s.installed,a.candidate] do
    let .ok () done := Machine.runProgram ScalarStartup.world [] 128 p | throw (IO.userError "startup")
    let .ok (.num 14) _ := readCell cell done | throw (IO.userError "result changed")

private def run (root : System.FilePath) : IO Unit := do
  let frozen ← ScalarAuthored.load root
  let h ← IO.ofExcept (ScalarAuthored.resolve frozen)
  let intent := InspectedIntent.ofHandoff h
  let some pair := intent.claims.find? (·.owner == "pair") | throw (IO.userError "missing owner")
  unless !pair.authored && pair.operation.importOrder == .declared [] do
    throw (IO.userError "omitted module imports did not derive an empty order")
  match init : GraphState.init [.ecmascript] ScalarTree.entry h.input with
  | .error why => throw (IO.userError why)
  | .ok s =>
    match Resolved.Step.batch h.steps with
    | .batch ms rs order =>
      match seen : s.inspectBatch [] ms rs order false with
      | .error why => throw (IO.userError why.reason)
      | .ok a =>
        let ⟨receipt⟩ ← IO.ofExcept (InspectedIntent.check intent init seen)
        have ⟨_origin,_placed,_exports⟩ := receipt.parts
        unless (ScalarTree.owners a.program).Perm ScalarTree.wanted do throw (IO.userError "incorrect split")
        live a
      let swapped := rs.map fun (file,requests) => (file,requests.reverse)
      match seen : s.inspectBatch [] ms swapped order false with
      | .error why => throw (IO.userError why.reason)
      | .ok a =>
        -- Inspection and cell identity still succeed. The inspected order differs from the frozen order.
        live a
        let .error "settled requests differ from frozen batch" := InspectedIntent.check intent init seen |
          throw (IO.userError "missed same-name request reversal")
    | _ => throw (IO.userError "expected batch")

public def main (args : List String) : IO Unit := do
  let [original,explicit] := args | throw (IO.userError "expected two roots")
  run original
  let err ← try
    let _ ← ScalarAuthored.load explicit
    pure ""
  catch ex => pure (toString ex)
  unless err.contains "pair.yaml: imports: an empty list; omit `imports` to derive module imports" do
    throw (IO.userError s!"unexpected explicit-empty module import result: {err}")
