module

import Operations.TraceObservation
import EsmSplit.CoreJS.LinkWorld

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation EsmSplit.Approaches.Operations

private def pause : Stmt :=
  .expr (.call (.func (.mk (.fixed "pause") .asyncFn false [] [
    .expr (.prim .awaitValue [.null])])) [])

/-- Both programs immediately throw null with no synchronous output. The
second leaves one extra activation in the queue. -/
private def abrupt (twice : Bool) : IO (State World.probe) := do
  let p := Program.single ((if twice then [pause, pause] else [pause]) ++ [.throw .null])
  let link ← IO.ofExcept (checkLink p)
  let trace := machineTrace 128 0 (unitsOf link.linked) link.ready
  match hit : trace.checkpoint .completed 128 with
  | .throw .null s =>
    have _seen : ∃ n, ObservesAt .completed (Machine.runProgram true World.probe [] n p)
        (.abrupt (.user .null) (snapshot s .null)) :=
      (machineTrace_observesAt link (point := .completed) (fuel := 128) (r := .throw .null s)
        hit (by simp) (.abrupt (.user .null) (snapshot s .null))).mpr ⟨rfl, rfl⟩
    unless s.out.isEmpty && s.jobs.size == (if twice then 2 else 1) do
      throw (IO.userError "throw lost pending work")
    return s
  | _ => throw (IO.userError "expected a user throw")

public def main : IO Unit := do
  let one ← abrupt false
  let two ← abrupt true
  if same : one.jobs.size = two.jobs.size then
    throw (IO.userError "unexpected equal queue sizes")
  else
    have _distinct : ¬ ObservesAt .completed (.throw .null two)
        (.abrupt (.user .null) (snapshot one .null)) := by
      intro seen
      have jobs : one.jobs = two.jobs := seen.jobs
      exact same (congrArg Array.size jobs)
    pure ()
  let link ← IO.ofExcept (checkLink (Program.single [pause]))
  let ⟨trace, _, _⟩ ← IO.ofExcept
    (replayUnits 128 (fun u _ => .ok (some u.id)) 0 (unitsOf link.linked) link.ready #[])
  let .ok () paused := trace.checkpoint .beforeDrain 128
    | throw (IO.userError "expected a normal checkpoint")
  unless paused.jobs.size == 1 do throw (IO.userError "await ran before the drain")
  let .fuel := trace.checkpoint .completed 0
    | throw (IO.userError "zero drain budget completed with pending work")
  let .ok () done := trace.checkpoint .completed 128
    | throw (IO.userError "drain failed")
  unless done.jobs.isEmpty do throw (IO.userError "unconsumed continuation")
