module

import Operations.ScalarSchedule
import Operations.ScalarStartup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def program (body : List (Nat × Stmt)) : Program :=
  ⟨"entry", [⟨"entry", [], body, []⟩]⟩

private def boundaries : IO Unit := do
  let idle : Nat × Stmt := (1, .varDecl "x")
  let pause : Nat × Stmt := (0, .expr (.prim (.await .discard) [.var "x"]))
  let p := program [pause, idle]
  let q := program [idle, pause]
  let pair ← IO.ofExcept (checkProbePair p q)
  let .error "different first machine transition" := ScalarSchedule.check pair .mixed |
    throw (IO.userError "missed a leading pause")
  let .unknown .. := beforeJobs World.probe [] 1 p | throw (IO.userError "pause did not stop")
  let .fuel := beforeJobs World.probe [] 1 q | throw (IO.userError "idle head did not exhaust")

  let raises : Nat × Stmt := (2, .throw (.num 7))
  let pair ← IO.ofExcept (checkProbePair (program [raises, idle]) (program [idle, raises]))
  let ⟨h⟩ ← IO.ofExcept (ScalarSchedule.check pair .mixed)
  have _abrupt := (h.exactLayout []).allOutcomes
  have _same := h.checkpoint World.probe [] 64
  for p in [program [raises, idle], program [idle, raises]] do
    let .throw (.num 7) s := beforeJobs World.probe [] 64 p | throw (IO.userError "lost the throw")
    unless s.region == 3 do throw (IO.userError "changed the throwing region")

private def suspended : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource
    ("export let result = 0; async function task() { await Promise.resolve(1); result = 7; } " ++
      "task(); function pad() {}"))
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] file.name input)
  let p := graph.installed
  let [m] := p.modules | throw (IO.userError "expected a single module")
  let [value, task, launch, pad] := m.body | throw (IO.userError "unexpected suspension fixture")
  let q := {p with modules := [{m with body := [value, task, pad, launch]}]}
  let pair ← IO.ofExcept (checkProbePair p q)
  let ⟨h⟩ ← IO.ofExcept (ScalarSchedule.check pair .mixed)
  let run ← IO.ofExcept (ScalarStartup.source p [] 256)
  have _normal := ScalarStartup.transfer (h.exactLayout [.ecmascript]) run (h.checkpoint _ _ _)
  let api ← IO.ofExcept (EntryExports.resolve p.entry pair.before.linked)
  let some cell := api.lookup "result" | throw (IO.userError "missing result")
  unless run.evaluated.jobs.size == 1 && run.final.jobs.isEmpty do throw (IO.userError "expected one resumption")
  let .ok (.num 0) _ := readCell cell run.evaluated | throw (IO.userError "job ran before checkpoint")
  let .ok (.num 7) _ := readCell cell run.final | throw (IO.userError "job did not resume")

public def main : IO Unit := do
  boundaries
  suspended
