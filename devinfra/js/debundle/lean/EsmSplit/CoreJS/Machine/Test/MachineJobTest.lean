module

import EsmSplit.CoreJS.Equivalence.JobSimulation
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup

public section

open CoreJS CoreJS.Machine

/-- The first handler queues another job on the same settled promise and
throws. Rejecting its derived promise schedules a fourth job. -/
private def prepare : M ECMAScriptStartup.world (Addr × Val × Addr × Val) := do
  let invoke := Machine.call 256
  let source ← invoke (.host Promise.resolve) (.host Promise.identity) [.num 5]
  let cell ← newCell ⟨some source, false⟩
  let env : Env := { vars := [("source", cell)], this := .undef }
  let thrower := fun (reason : Expr) =>
    let body := [Stmt.expr (.callMethod (.var "source") (.str "then") []), .throw reason]
    Machine.run 256 (.expr env (.func (.mk (.fixed "") .normal false [] body)), [])
  let .val handler ← thrower (.num 7) | unknown "expected a handler"
  let .val reject ← thrower (.num 11) | unknown "expected a throwing reject function"
  let thenFn := invoke (.host Promise.prototypeThen)
  let .obj derived ← thenFn source [handler] | unknown "missing derived promise"
  let waiting ← thenFn source []
  let .obj listener ← thenFn (.obj derived) [] | unknown "missing rejection listener"
  pure (derived, waiting, listener, reject)

def main : IO Unit := do
  let initial := initialState ECMAScriptStartup.world 1 []
  let .ok none _ := stepJob 0 initial | throw (IO.userError "empty step consumed fuel")
  let .ok (derived, waiting, listener, reject) before := prepare initial
    | throw (IO.userError "could not schedule the reactions")
  let [head, second] := before.jobs.toList | throw (IO.userError "expected two initial jobs")
  let .reaction .fulfill (some cap) (some handler) (.num 5) := head
    | throw (IO.userError "unexpected first handler")
  let .reaction .fulfill (some other) none (.num 5) := second
    | throw (IO.userError "unexpected waiting job")
  unless cap.promise == .obj derived && other.promise == waiting do
    throw (IO.userError "job capabilities changed")
  -- Without an Error realm a cycle still rejects and schedules its listener.
  let .ok .undef cyclic := Machine.call 256 cap.resolve .undef [cap.promise] before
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

  -- First settle the waiting promise. The next handler and its replacement
  -- reject function both enqueue and throw. A wrong expectation at that
  -- point must not mask the resolver throw or dispatch either enqueue.
  let throwing := Job.reaction .fulfill (some { cap with reject := reject }) (some handler) (.num 5)
  let queued := { before with jobs := #[second, throwing] }
  match ran : runJobPrefix 256 [second, head, wrong] queued with
  | .throw (.num 11) failed =>
    have matched := (JobSimulation.matches_throw_iff [waiting, .obj derived] ran).mpr rfl
    match prefixRun : runJobPrefix 256 [second] queued with
    | .ok () atThrow =>
      unless atThrow.jobs == #[throwing] && throwing != head do
        throw (IO.userError "expected the substituted reject function at the second dispatch")
      match dispatch : stepJob 256 atThrow with
      | .throw (.num 11) stopped =>
        have _boundary : drainJobs 256 1 queued = .fuel ∧
            drainJobs 256 2 queued = .throw (.num 11) stopped ∧
            drainJobs 256 3 queued = .throw (.num 11) stopped := by
          obtain ⟨_, _, _, _, _, _, _, _, _, _, drains⟩ := JobSimulation.transfer_throw_at
            (pre := [second]) (job := head) (rest := [wrong]) matched prefixRun dispatch
          exact ⟨(drains 1).1, (drains 2).1, (drains 3).1⟩
        unless stopped.jobs == failed.jobs do
          throw (IO.userError "unused expectations changed the residual queue")
      | _ => throw (IO.userError "the actual second job did not throw")
    | _ => throw (IO.userError "the first reaction did not settle")
    let .obj settled := waiting | throw (IO.userError "expected the waiting promise")
    let [.reaction .fulfill (some a) none (.num 5), .reaction .fulfill (some b) none (.num 5)] :=
        failed.jobs.toList | throw (IO.userError "lost the handler or resolver enqueue")
    unless a.promise == extra.promise && a.promise != b.promise &&
        (failed.objAt settled).bind Obj.promise == some (.fulfilled (.num 5)) &&
        (failed.objAt derived).bind Obj.promise == some (.pending [reaction]) do
      throw (IO.userError "changed the accepted prefix or settled the throwing resolver's promise")
  | _ => throw (IO.userError "a wrong second expectation masked a resolver throw")
  let .fuel := drainJobs 256 1 queued | throw (IO.userError "ran past the first job")
  let .throw (.num 11) residual := drainJobs 256 2 queued
    | throw (IO.userError "the second dispatch did not throw")
  let .throw (.num 11) extra := drainJobs 256 3 queued
    | throw (IO.userError "an extra dispatch changed the resolver throw")
  unless residual.jobs.size == 2 && extra.jobs == residual.jobs do
    throw (IO.userError "drained work after a resolver throw")
  let .unknown (.model "unexpected reaction or reordered queue") _ :=
      runJobPrefix 256 [head, wrong] before
    | throw (IO.userError "a mismatched successful dispatch was not refused")

  -- A resolver throw must escape. It cannot be caught as another handler throw.
  let bad := Job.reaction .fulfill (some { cap with reject := .num 0 }) (some handler) (.num 5)
  let .throw (.error .type _) stopped := drainJobs 256 4 { before with jobs := #[bad, second] }
    | throw (IO.userError "the invalid reject call did not escape")
  unless stopped.jobs == mid.jobs do throw (IO.userError "ran past a resolver throw")
  match ran : runJobPrefix 256 [bad] { before with jobs := #[bad, second] } with
  | .throw (.error .type _) failed =>
    have _excluded := (not_congr (JobSimulation.matches_throw_iff [waiting, .obj derived] ran)).mpr
      (by simp [Val.engineError])
    unless failed.jobs == stopped.jobs do throw (IO.userError "changed the queue at the resolver throw")
  | _ => throw (IO.userError "the checked step masked a resolver throw")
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
