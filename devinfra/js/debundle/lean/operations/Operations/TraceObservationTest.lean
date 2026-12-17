module

import Operations.TraceObservation
import EsmSplit.CoreJS.LinkWorld

open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation EsmSplit.Approaches.Operations

private def pauseThen (rest : List Stmt) : Stmt :=
  .expr (.call (.func (.mk (.fixed "pause") .asyncFn false []
    (.expr (.prim .awaitValue [.null]) :: rest))) [])

private def pause : Stmt := pauseThen []

/-- Both runs stop at the same host lookup with one await left. Only the
resumed lookup belongs to the drain, after every module unit returned. -/
private def hookPhase (resumed : Bool) : IO Unit := do
  let hook := Stmt.expr (.prim (.globalRef "hook") [])
  let p := Program.single (if resumed then [pauseThen [hook], pause] else [pause, hook])
  let link ← IO.ofExcept (checkLink p)
  match hit : Machine.runProgram World.probe [] 128 p with
  | .unknown (.unansweredHostRef (.binding "hook")) final =>
    unless final.jobs.size == 1 do throw (IO.userError "expected one pending await at hook")
    have phase : traceStartup link 128 = .drain (.unknown (.unansweredHostRef (.binding "hook"))) ↔
        ∃ paused, beforeJobs World.probe [] 128 p = .ok () paused := by
      simpa [hit] using traceStartup_drain_iff (fuel := 128) link (.unknown (.unansweredHostRef (.binding "hook")))
    match report : traceStartup link 128 with
    | .drain (.unknown (.unansweredHostRef (.binding "hook"))) =>
      unless resumed do throw (IO.userError "attributed a module stop to its pending job")
      have _completed := phase.mp report
      pure ()
    | .stopped _ _ (.unknown (.unansweredHostRef (.binding "hook"))) =>
      if resumed then throw (IO.userError "attributed a job stop to a module unit")
      have _incomplete : ¬ ∃ paused, beforeJobs World.probe [] 128 p = .ok () paused := by
        rw [← phase, report]
        simp
      pure ()
    | _ => throw (IO.userError "lost the hook diagnostic")
  | _ => throw (IO.userError "expected an unanswered hook")

/-- Both programs immediately throw null with no synchronous output. The
second leaves one extra activation in the queue. -/
private def abrupt (twice : Bool) : IO (State World.probe) := do
  let p := Program.single ((if twice then [pause, pause] else [pause]) ++ [.throw .null])
  let link ← IO.ofExcept (checkLink p)
  let trace := machineTrace 128 0 (unitsOf link.linked) link.ready
  match hit : trace.checkpoint .completed 128 with
  | .throw .null s =>
    have _seen : ∃ n, ObservesAt .completed (Machine.runProgram World.probe [] n p)
        (.abrupt (.user .null) (snapshot s .null)) :=
      (machineTrace_observesAt link (point := .completed) (fuel := 128) (r := .throw .null s)
        hit (by simp) (.abrupt (.user .null) (snapshot s .null))).mpr ⟨rfl, rfl⟩
    unless s.out.isEmpty && s.jobs.size == (if twice then 2 else 1) do
      throw (IO.userError "throw lost pending work")
    return s
  | _ => throw (IO.userError "expected a user throw")

/-- The second job reads a cell written after both jobs were enqueued.
A hook in the first job consumes that job and stops the drain. A hook
in the module leaves both jobs pending. -/
private def savedAtHook : IO Unit := do
  let hook := Stmt.expr (.prim (.globalRef "hook") [])
  let start := Stmt.decl .let_ "live" (.num 1)
  let write := Stmt.expr (.assign (.var "live") (.num 9))
  let reader := pauseThen [.expr (.prim .log [.var "live"])]
  let before := Program.single [start, pause, reader, write, hook]
  let during := Program.single [start, pauseThen [hook], reader, write]
  let check (p : Program) (point : Checkpoint) (count : Nat) : IO Unit := do
    let link ← IO.ofExcept (checkLink p)
    let some (_, env) := link.linked.head? | throw (IO.userError "missing module environment")
    let some cell := env.vars.lookup "live" | throw (IO.userError "missing live")
    match hit : (machineTrace 128 0 (unitsOf link.linked) link.ready).checkpoint point 128 with
    | .unknown (.unansweredHostRef (.binding "hook")) s =>
      unless s.out.isEmpty && s.jobs.size == count do
        throw (IO.userError "the stop consumed the wrong prefix")
      if savedByAwait { s with jobs := s.jobs.pop } (.cell cell) then
        throw (IO.userError "the reader must be the last job")
      let .isTrue capture := (inferInstance : Decidable (savedByAwait s (.cell cell) = true))
        | throw (IO.userError "the pending reader lost its cell")
      let .isTrue written := (inferInstance : Decidable (s.cellAt cell = some ⟨some (.num 9), true⟩))
        | throw (IO.userError "the stop lost the later write")
      have run := (machineTrace_checkpoint link point (fuel := 128)).symm.trans hit
      have read := checkpointRun_savedCell (actual := .stop) (v := .undef)
        run ⟨rfl, rfl⟩ capture written .stop s.jobs
      have _seen := (read (some (.inr ⟨some (.num 9), true⟩))).mpr ⟨rfl, rfl, rfl⟩
      -- Matching the payload and queue cannot hide a different binding kind.
      have _immutable : ¬ ∃ n obs, Observes (checkpointRun point World.probe [] n p) .stop obs ∧
          obs.jobs = s.jobs ∧ obs.retained (.cell cell) = some (.inr ⟨some (.num 9), false⟩) := by
        intro seen
        have eq := ((read _).mp seen).2.2
        exact Bool.false_ne_true (congrArg CoreJS.Binding.mutable (Sum.inr.inj (Option.some.inj eq)))
      pure ()
    | _ => throw (IO.userError "expected a stop with a queued reader")
  check before .beforeDrain 2
  check before .completed 2
  check during .completed 1
  let .ok () done := Machine.runProgram World.probe [] 128 (.single [start, pause, reader, write])
    | throw (IO.userError "the control did not drain")
  unless done.out == #["9"] && done.jobs.isEmpty do
    throw (IO.userError "the control did not read the updated cell")

public def main : IO Unit := do
  savedAtHook
  hookPhase false
  hookPhase true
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
