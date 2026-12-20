module

import EsmSplit.CoreJS.CheckedQueue
import EsmSplit.CoreJS.Equivalence.JobSimulation
import EsmSplit.CoreJS.Runtime.Web.Startup

public section

open CoreJS CoreJS.Machine

private abbrev window := Startup.world {}

/-- Both closures capture the same binding. Resolving the thenable queues
its listener behind the already waiting Window callback. -/
private def prepare (flag report privateListener : Bool) : M window Addr := do
  let cell ← newCell ⟨some (.bool flag), true⟩
  let env : Env := { vars := [("flag", cell)], this := .undef }
  let .val method ← Machine.run 256
      (.expr env (.func (.mk (.fixed "") .normal false ["resolve", "reject"]
        [.expr (.call (.var "resolve") [.var "flag"])])), [])
    | unknown "expected a then method"
  let receiver ← alloc { proto := none, props := [("then", .data method true true true)] }
  let invoke := Machine.call 256
  let source ← invoke (.host Promise.resolve) (.host Promise.identity) [.obj receiver]
  let handlers ← if privateListener then do
      let .val handler ← inRegion 0 (Machine.run 256
          (.expr env (.func (.mk (.fixed "") .normal false [] [.ret (.var "flag")])), []))
        | unknown "missing private handler"
      pure [handler]
    else pure []
  let .obj listener ← invoke (.host Promise.prototypeThen) source handlers | unknown "missing derived promise"
  let action : Stmt := if report then .throw (.var "flag") else .expr (.var "flag")
  let .val callback ← Machine.run 256
      (.expr env (.func (.mk (.fixed "") .normal false [] [action])), [])
    | unknown "expected a callback"
  let _ ← invoke (.host WebName.queueMicrotask) .undef [callback]
  pure listener

private def check (flag report : Bool) : IO (Array Job) := do
  let .ok listener before := prepare flag report false (initialState window 1 [])
    | throw (IO.userError "failed to prepare a thenable and callback")
  let ⟨checked⟩ ← IO.ofExcept (CheckedQueue.check 256 1 3 before)
  have _larger : CheckedQueue 512 1 before := checked.mono (by decide)
  let .error "checkpoint traversal exhausted with pending jobs" := CheckedQueue.check 256 1 2 before
    | throw (IO.userError "missed the descendant reaction")
  let .error "checkpoint job did not return" := CheckedQueue.check 0 1 3 before
    | throw (IO.userError "accepted a thenable without call fuel")
  let [first, second] := before.jobs.toList | throw (IO.userError "wrong initial queue")
  let .resolveThenable .. := first | throw (IO.userError "expected a thenable job")
  let .microtask _ := second | throw (IO.userError "expected a callback")
  let .unknown _ rejected := runJobPrefix 256 [second, first] before
    | throw (IO.userError "accepted the wrong order")
  let .ok () mid := runJobPrefix 256 [first] before | throw (IO.userError "thenable step failed")
  let [waiting, added] := mid.jobs.toList | throw (IO.userError "missing nested reaction")
  unless waiting == second && rejected.jobs == mid.jobs do
    throw (IO.userError "expected head selected the job or nested work overtook the callback")
  -- The initial two jobs can finish with an error already recorded and
  -- the listener still pending. The third dispatch must run before reporting.
  let errors := if report then #[Val.bool flag] else #[]
  match prefixRun : runJobPrefix 256 [first, second] before with
  | .ok () paused =>
    unless paused.jobs == #[added] && paused.microtaskErrors == errors &&
        (paused.objAt listener).bind Obj.promise == some (.pending []) do
      throw (IO.userError "lost the pending listener or the callback report")
    have _last : drainJobs 256 3 before = drainJobs 256 1 paused :=
      runJobPrefix_drain prefixRun 3
    let .fuel := drainJobs 256 0 paused | throw (IO.userError "reported before the listener ran")
    pure ()
  | _ => throw (IO.userError "expected both original jobs")
  for budget in [0, 1, 2] do
    let .fuel := drainJobs 256 budget before | throw (IO.userError "skipped a scheduled job")
  match ran : runJobPrefix 256 [first, second, added] before with
  | .ok () final =>
    if empty : final.jobs = #[] then
      have matched := JobSimulation.of_success [.obj listener] ran
      have _checkpoint := fun budget => JobSimulation.checkpoint_iff budget matched ran empty
      let settled := fun (s : State window) =>
        s.jobs.isEmpty && s.microtaskErrors == errors &&
          (s.objAt listener).bind Obj.promise == some (.fulfilled (.bool flag))
      unless settled final do throw (IO.userError "lost a captured value or a callback report")
      for budget in [3, 4] do
        match report, drainJobs 256 budget before with
        | false, .ok () done | true, .unknown (.model "uncaught exception in queueMicrotask callback") done =>
          unless settled done do throw (IO.userError "checkpoint lost the listener or callback report")
        | _, _ => throw (IO.userError "wrong checkpoint outcome")
    else throw (IO.userError "work remains after the listener")
  | _ => throw (IO.userError "expected all three jobs")
  pure before.jobs

private def enqueueThrow (reason : Val) : M window Unit := do
  let cell ← newCell ⟨some reason, false⟩
  let env : Env := { vars := [("reason", cell)], this := .undef }
  let .val callback ← Machine.run 256
      (.expr env (.func (.mk (.fixed "") .normal false [] [.throw (.var "reason")])), [])
    | unknown "expected a throwing callback"
  let _ ← Machine.call 256 (.host WebName.queueMicrotask) .undef [callback]
  pure ()

/-- The second callback exposes an object after an earlier scalar report.
Both callback handles themselves are outside the private row. -/
private def laterError : IO Unit := do
  let setup : M window Unit := do
    let hidden ← inRegion 0 (alloc { proto := none, props := [] })
    enqueueThrow (.num 7)
    enqueueThrow (.obj hidden)
  let .ok () s := setup (initialState window 1 []) | throw (IO.userError "failed to queue exceptions")
  let .error "checkpoint traversal exhausted with pending jobs" := CheckedQueue.check 256 1 1 s
    | throw (IO.userError "the first callback must leave the other one pending")
  let .error "callback error exposes private state" := CheckedQueue.check 256 1 2 s
    | throw (IO.userError "missed the second callback error")

/-- Reject an activation with two jobs already waiting. Its pending promise
keeps the callback for rejection; settlement must append that exact payload. -/
private def rejectActivation : IO Unit := do
  let .ok promise before := prepare true false false (initialState window 1 []) | throw (IO.userError "setup")
  let some (.microtask callback) := before.jobs.back? | throw (IO.userError "missing callback")
  let .ok () s := performPromiseThen promise ⟨none, none, some callback⟩ before | throw (IO.userError "reaction")
  let allow := CallIsolation.outside 999
  let .isTrue acc := (inferInstance : Decidable (accessOk s [] allow = true)) | throw (IO.userError "unsafe heap")
  let .isTrue hp := (inferInstance : Decidable (allow (.obj promise) = true)) | throw (IO.userError "hidden promise")
  let .isTrue active := (inferInstance : Decidable (s.region ≠ 999)) | throw (IO.userError "hidden region")
  let ⟨roots⟩ ← IO.ofExcept (CheckpointRoots.check allow s)
  let c : Config := (.raise (.str "body"), [])
  have safe : ConfigSafe (OutsideRow 999) c := by simp [c, ConfigSafe, ControlSafe, SavedRoots, SafeVal, Val.nodes]
  have frame := (outsideRowFrames window (r := 999) (by decide) 32).execute [] (by simp) c safe
  match ran : Machine.run 32 c s with
  | .throw e t =>
    let ⟨_⟩ ← IO.ofExcept (checkRejectedActivation allow (Machine.call 32) (Machine.run 32) c
      (by simpa only [allow, outside_iff] using frame) (accessOk_sound acc) ⟨active, trivial⟩ roots hp ran)
    let .ok (.obj settled) last := asyncActivation (Machine.call 32) (Machine.run 32) promise c s
      | throw (IO.userError "activation did not reject its promise")
    unless settled == promise && last.jobs == s.jobs.push (.reaction .reject none (some callback) e) do
      throw (IO.userError "wrong reaction or FIFO order")
  | _ => throw (IO.userError "expected throwing body")

def main : IO Unit := do
  rejectActivation
  laterError
  -- The handler is held by the pending promise, not by either initial
  -- job. It enters the queue only when the thenable resolves.
  let .ok _ before := prepare true false true (initialState window 1 [])
    | throw (IO.userError "failed to prepare a private listener")
  let ⟨_initial⟩ ← IO.ofExcept (CheckpointRoots.check (CallIsolation.outside 1) before)
  let .error "queued job exposes private state" := CheckedQueue.check 256 1 3 before
    | throw (IO.userError "missed a private handler in a descendant reaction")
  let .error "callback error exposes private state" :=
      CheckedQueue.check 256 1 0 { before with jobs := #[], microtaskErrors := #[.obj ⟨1, 0⟩] }
    | throw (IO.userError "missed an error retained at the empty checkpoint")
  for report in [false, true] do
    let left ← check true report
    let right ← check false report
    unless left == right do throw (IO.userError "the two initial queues must be identical")

end
