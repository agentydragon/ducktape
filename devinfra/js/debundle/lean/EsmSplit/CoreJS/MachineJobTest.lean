module

import EsmSplit.CoreJS.MachineJob
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

public section

open CoreJS CoreJS.Machine

/-- The first handler queues another job on the same settled promise and
throws. Rejecting its derived promise schedules a fourth job. -/
private def prepare : M ECMAScriptStartup.world (Addr × Val × Addr) := do
  let invoke := Machine.call true 256
  let source ← invoke (.host Promise.resolve) (.host Promise.identity) [.num 5]
  let cell ← newCell ⟨some source, false⟩
  let env : Env := { vars := [("source", cell)], this := .undef }
  let body := [Stmt.expr (.callMethod (.var "source") (.str "then") []), .throw (.num 7)]
  let .val handler ← Machine.run true 256 (.expr env (.func (.mk (.fixed "") .normal false [] body)), [])
    | unknown "expected a handler"
  let thenFn := invoke (.host Promise.prototypeThen)
  let .obj derived ← thenFn source [handler] | unknown "missing derived promise"
  let waiting ← thenFn source []
  let .obj listener ← thenFn (.obj derived) [] | unknown "missing rejection listener"
  pure (derived, waiting, listener)

def main : IO Unit := do
  let initial := initialState ECMAScriptStartup.world 1 []
  let .ok none _ := stepJob 0 initial | throw (IO.userError "empty step consumed fuel")
  let .ok (derived, waiting, listener) before := prepare initial
    | throw (IO.userError "could not schedule the reactions")
  let [head, second] := before.jobs.toList | throw (IO.userError "expected two initial jobs")
  let .reaction .fulfill (some cap) (some handler) (.num 5) := head
    | throw (IO.userError "unexpected first handler")
  let .reaction .fulfill (some other) none (.num 5) := second
    | throw (IO.userError "unexpected waiting job")
  unless cap.promise == .obj derived && other.promise == waiting do
    throw (IO.userError "job capabilities changed")
  -- Without an Error realm a cycle still rejects and schedules its listener.
  let .ok .undef cyclic := Machine.call true 256 cap.resolve .undef [cap.promise] before
    | throw (IO.userError "self resolution did not return normally")
  let some (.rejected (.error .type _)) := (cyclic.objAt derived).bind Obj.promise
    | throw (IO.userError "self resolution did not reject with a TypeError")
  let [_, _, .reaction .reject _ _ (.error .type _)] := cyclic.jobs.toList
    | throw (IO.userError "self resolution lost the rejection listener")
  let wrong := Job.reaction .fulfill (some other) (some handler) (.num 5)
  if (checkJobStep 256 before second).isSome || (checkJobStep 256 before wrong).isSome ||
      (checkJobStep 0 before head).isSome then
    throw (IO.userError "certified a skipped head, substituted capability or exhausted call")
  let .unknown (.model "missing reaction") empty := stepExpectedJob 0 head initial
    | throw (IO.userError "lost the empty-queue diagnostic")
  unless empty.jobs.isEmpty do throw (IO.userError "empty step changed the queue")
  let .fuel := stepExpectedJob 0 second before
    | throw (IO.userError "a mismatched expectation masked a fuel stop")
  let some step := checkJobStep 256 before head | throw (IO.userError "missing first step")
  have _ordered := step.queues
  have _drain := drainJobs_of_stepJob (budget := 3) step.ran
  let .error (.num 7) := step.result.completion | throw (IO.userError "lost the handler throw")
  let mid := step.result.returned
  let some (.pending [reaction]) := (mid.objAt derived).bind Obj.promise
    | throw (IO.userError "the resolver ran before the handler returned")
  let [old, added] := mid.jobs.toList | throw (IO.userError "missing handler enqueue")
  let .reaction .fulfill (some extra) none (.num 5) := added
    | throw (IO.userError "wrong job added by the handler")
  let some next := reaction.capability | throw (IO.userError "missing listener capability")
  unless old == second && extra.promise != waiting && next.promise == .obj listener &&
      step.result.resolverResult == some .undef &&
      step.after.jobs == #[second, added, .reaction .reject (some next) none (.num 7)] &&
      (step.after.objAt derived).bind Obj.promise == some (.rejected (.num 7)) do
    throw (IO.userError "expected the old tail, handler enqueue, then rejection listener")
  -- A mismatch after a successful dispatch reports the actual post-state.
  let .unknown (.model "unexpected reaction or reordered queue") mismatch :=
      stepExpectedJob 256 wrong before | throw (IO.userError "accepted the wrong capability")
  unless mismatch.jobs == step.after.jobs &&
      (mismatch.objAt derived).bind Obj.promise == some (.rejected (.num 7)) do
    throw (IO.userError "a mismatch lost the handler or resolver effects")

  -- Duplicate waiting entries must survive both append operations, in order.
  let repeatQueue := { before with jobs := #[head, second, wrong, second] }
  let .ok result after := stepExpectedJob 256 head repeatQueue
    | throw (IO.userError "lost repeated queue entries")
  unless result.returned.jobs == #[second, wrong, second, added] &&
      after.jobs == #[second, wrong, second, added, .reaction .reject (some next) none (.num 7)] do
    throw (IO.userError "a checked step reordered or coalesced queued jobs")
  let .fuel := drainJobs 256 3 before | throw (IO.userError "three jobs completed four reactions")
  let .ok () done := drainJobs 256 4 before | throw (IO.userError "four jobs should suffice")
  unless done.jobs.isEmpty && (done.objAt listener).bind Obj.promise == some (.rejected (.num 7)) do
    throw (IO.userError "the empty rejection handler did not forward the reason")

  -- A resolver throw must escape. It cannot be caught as another handler throw.
  let bad := Job.reaction .fulfill (some { cap with reject := .num 0 }) (some handler) (.num 5)
  let .throw (.error .type _) stopped := drainJobs 256 4 { before with jobs := #[bad, second] }
    | throw (IO.userError "the invalid reject call did not escape")
  unless stopped.jobs == mid.jobs do throw (IO.userError "ran past a resolver throw")
  let .throw (.error .type _) failed := stepExpectedJob 256 bad { before with jobs := #[bad, second] }
    | throw (IO.userError "the checked step masked a resolver throw")
  unless failed.jobs == stopped.jobs do throw (IO.userError "changed the queue at the resolver throw")
  let detached := Job.reaction .fulfill none (some handler) (.num 5)
  let .unknown _ thrown := stepJob 256 { before with jobs := #[detached, second] }
    | throw (IO.userError "a handler throw without a capability counted as success")
  unless thrown.jobs == mid.jobs do throw (IO.userError "lost the throwing handler's enqueue")
  let unsupported := Job.resolveThenable derived .undef .undef
  let .unknown _ blocked := stepJob 256 { before with jobs := #[unsupported, second] }
    | throw (IO.userError "ran past an unsupported head")
  unless blocked.jobs == #[second] do throw (IO.userError "a stop lost the waiting job")
  let .unknown (.model "invalid thenable job receiver") refused :=
      stepExpectedJob 256 second { before with jobs := #[unsupported, second] }
    | throw (IO.userError "a mismatched expectation masked a blocked job")
  unless refused.jobs == #[second] do throw (IO.userError "a blocked job lost the tail")

end
