module

import Operations.ScalarStartup
import Operations.LegacyHolds
import Operations.StartupTransfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def exactFor {p q : Program} (pair : CheckedProbePair p q)
    (checked : Checked [.ecmascript] p q true)
    (full : checked.proof.strength = .allOutcomes) : FixedLayout.Exact [.ecmascript] p q where
  pair := pair
  exports := checked.exports
  rows := by
    have h := checked.proof.holds
    rw [full] at h
    intro w hw d n l r
    exact (run_after_link n l).symm.trans ((h w hw d n).trans (run_after_link n r))

private def checkResult {p d} (run : MachineStartup.Evidence [.ecmascript] p ScalarStartup.world d 128)
    (expected : List Nat) : IO Unit := do
  unless (unitsOf run.linked.linked).map LinkedUnit.id == expected do
    throw (IO.userError "unexpected scalar execution order")
  let cells ← IO.ofExcept (EntryExports.resolve p.entry run.linked.linked)
  let some cell := cells.lookup "result" | throw (IO.userError "missing result export")
  unless run.evaluated.jobs.isEmpty && run.final.jobs.isEmpty do
    throw (IO.userError "the scalar program enqueued a job")
  let .ok (.num 14) _ := readCell cell run.final | throw (IO.userError "wrong exported sum")

/-- The scalar program has no jobs. Exercise the same witness on a real
nonempty FIFO: the two suspended calls append digits in enqueue order. -/
private def fifo : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("export let digits = 0; async function append(x) { const v = await Promise.resolve(x); " ++
      "digits = digits * 10 + v; } append(1); append(2);"))
  let file ← IO.ofExcept (GraphModule.fromAST "main.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] file.name input)
  let p := graph.installed
  let src ← IO.ofExcept (ScalarStartup.source p graph.startupDisplay)
  let pair ← IO.ofExcept (checkProbePair p p)
  let ordered ← IO.ofExcept (checkLinkedMove [.ecmascript] pair)
  let some ⟨family⟩ := MachineFamily.orderedFor? [.ecmascript] pair ordered.placement
    | throw (IO.userError "missing all-bounds FIFO checkpoint")
  let dst := MachineStartup.carry src (pair.after.forWorld ScalarStartup.world graph.startupDisplay)
    (family.before ScalarStartup.world src.admitted graph.startupDisplay 128)
  let cells ← IO.ofExcept (EntryExports.resolve p.entry dst.linked.linked)
  let some cell := cells.lookup "digits" | throw (IO.userError "missing digits")
  unless dst.evaluated.jobs.size == 2 && dst.final.jobs.isEmpty do
    throw (IO.userError "expected exactly two jobs to drain")
  let .fuel := Machine.drainJobs 128 1 dst.evaluated | throw (IO.userError "one job budget completed two jobs")
  let .ok (.num 0) _ := readCell cell dst.evaluated | throw (IO.userError "ran a job before the drain")
  let .ok (.num 12) _ := readCell cell dst.final | throw (IO.userError "wrong FIFO order")

public def main : IO Unit := do
  fifo
  let entry := "main.mjs"
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    "const a = 2; const b = 3; const c = 9; export const result = a + b + c;")
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let pairPath := "main/pair.mjs"
  let middle := "main/middle.mjs"
  let batch := Operation.batch [⟨entry, pairPath, [0,2], .exact []⟩, ⟨entry, middle, [1], .exact []⟩]
    [(entry, [pairPath, middle])]
  let final ← IO.ofExcept ((applyAll (·.apply · []) graph [batch]).mapError toString)
  let d := final.startupDisplay
  let p := graph.installed
  let q := final.layout.installed
  let pair ← IO.ofExcept (checkProbePair p q)
  let src ← IO.ofExcept (ScalarStartup.source p d)
  checkResult src [0,1,2,3]
  for prog in [p, q] do
    let .error "machine evaluation exhausted" := ScalarStartup.source prog d 1
      | throw (IO.userError "low budget counted as a normal startup")
  let checked ← IO.ofExcept (checkLinkedMove [.ecmascript] pair true)
  let .isTrue full := decEq checked.proof.strength .allOutcomes
    | throw (IO.userError "missing all-outcomes evidence")
  let c := exactFor pair checked full
  let ⟨same⟩ ← IO.ofExcept (checkBeforeJobs src.admitted src.linked (pair.after.forWorld ScalarStartup.world d)
    120 (some ⟨pair, checked.proof⟩))
  have _both := ScalarStartup.transfer c src same
  checkResult (← IO.ofExcept (ScalarStartup.source q d)) [0,2,1,3]
