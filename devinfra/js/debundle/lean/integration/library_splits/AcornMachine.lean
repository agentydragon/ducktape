module

import all EsmSplit.ModuleFiles
import Operations.Request.Parse
import Operations.PreparedReadback
import Operations.Machine.BeforeJobs
import Operations.Scalar.Tree

open CoreJS CoreJS.LinkedBehavior EsmSplit EsmSplit.Approaches.Operations ModuleFiles

private def checkMachine (pair : CheckedProbePair p q) : IO Unit := do
  let some ⟨ready⟩ := StateMatch.probe pair.before.ready pair.after.ready |
    throw (IO.userError "different initial link states")
  -- The CLI reports startup, but the ordered scope evidence lives in its process.
  let placement ← IO.ofExcept ((checkOrderedPlacement pair (OrderedMachine.scheduleRows pair) ready true).mapError
    (·.reason))
  let some ⟨machine⟩ := MachineFamily.orderedFor? [.ecmascript] pair placement |
    throw (IO.userError "missing ordered machine evidence or different first actions")
  have _runs : Machine.Suspending.Equivalent .allOutcomes (HostPromise.Worlds [.ecmascript]) p q :=
    fun w hw d n => MachineCheckpoint.transfer (machine.before w hw d n)
  pure ()

public def main (args : List String) : IO Unit := do
  let [source, out, recipe] := args | throw (IO.userError "expected entry, certified directory and batch")
  let parsed ← loadModule source
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program parsed.writtenImports parsed.constructorOffsets)
  let ps := [HostPromise.ecmascript]
  let input ← IO.ofExcept (({absentKeys := HostPromise.importMetaAbsentKeys ps} : GraphInput).push file)
  let input := input.finishLowering entry
  let s ← IO.ofExcept (GraphState.init ps entry input)
  let log ← IO.ofExcept (Lean.Json.parse (← IO.FS.readFile recipe) >>= Operation.parseLog)
  IO.ofExcept (Operation.checkEntry entry log)
  let [.batch moves imports order] := log | throw (IO.userError "expected the single setup batch")
  match seen : s.inspectBatch [] moves imports order with
  | .error why => throw (IO.userError why.reason)
  | .ok a =>
    let v := PreparedReadback.view s a.parts
    let parts ← IO.ofExcept (ScalarTree.outputParts input v)
    -- Use the CLI's directory check, including leading text and the physical import-write reports.
    let tree ← compareDirectory (parts.map fun part =>
      (part, Thunk.mk fun _ => ESTree.OutputCheck.originalOf part.source part.renames
        (fun _ => ESTree.OutputCheck.parseOriginal part.source))) out
    let ⟨e⟩ ← IO.ofExcept (PreparedReadback.check input s a.parts a.program tree)
    have readback := e.installed (GraphState.inspectBatch_checked seen).1
    match eq : reinstall (GraphRealization.decode input v tree) s.templates with
    | .error why => throw (IO.userError why)
    | .ok actual =>
      have same : actual = a.candidate := Except.ok.inj (eq.symm.trans readback)
      checkMachine (q := actual) (same.symm ▸ a.pair)
