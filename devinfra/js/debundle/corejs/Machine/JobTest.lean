module

import CoreJS.Machine.Job
import CoreJS.Runtime.ECMAScript.Startup.Basic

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

/-- The same pending jobs reached by enqueuing a batch or by dispatching
an earlier job can have different internal queue splits. -/
private def checkQueue : IO Unit := do
  let initial := initialState ECMAScriptStartup.world 1 []
  let job (n : Nat) := Job.reaction .fulfill none none (.num (Float.ofNat n))
  let batch := [job 1, job 2, job 3]
  let .ok () queued := enqueueJobs batch { initial with jobs := JobQueue.empty.enqueue (job 0) }
    | throw (IO.userError "batch enqueue failed")
  let .ok (some _) after := stepJob 1 queued | throw (IO.userError "missing first job")
  let direct := JobQueue.empty.enqueueAll batch
  unless after.jobs == direct && direct.toList == batch && after.jobs != queued.jobs do
    throw (IO.userError "FIFO equality failed across queue splits")
  let .ok () appended := enqueueJobs [job 4, job 5] after | throw (IO.userError "second batch failed")
  let mut state := appended
  for i in [1:6] do
    let .ok (some (actual, _)) next := stepJob 1 state | throw (IO.userError "short FIFO")
    unless actual == job i do throw (IO.userError "out-of-order reaction")
    state := next
  unless state.jobs.isEmpty do throw (IO.userError "undispatched reaction")
  let count := 50000
  let many := (List.range count).map job
  let .ok () done := drainJobs 1 count { initial with jobs := JobQueue.empty.enqueueAll many }
    | throw (IO.userError "large drain failed")
  unless done.jobs.isEmpty do throw (IO.userError "large drain left work")

def main : IO Unit := do
  checkQueue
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
  let .ok (some (_, result)) after := stepJob 256 before | throw (IO.userError "missing first step")
  let .error (.num 7) := result.completion | throw (IO.userError "lost the handler throw")
  let mid := result.returned
  let some (.pending [reaction]) := (mid.objAt derived).bind Obj.promise
    | throw (IO.userError "the resolver ran before the handler returned")
  let [old, added] := mid.jobs.toList | throw (IO.userError "missing handler enqueue")
  let .reaction .fulfill (some extra) none (.num 5) := added
    | throw (IO.userError "wrong job added by the handler")
  let some next := reaction.capability | throw (IO.userError "missing listener capability")
  unless old == second && extra.promise != waiting && next.promise == .obj listener &&
      result.resolverResult == some .undef &&
      after.jobs.toList == [second, added, .reaction .reject (some next) none (.num 7)] &&
      (after.objAt derived).bind Obj.promise == some (.rejected (.num 7)) do
    throw (IO.userError "expected the old tail, handler enqueue, then rejection listener")
  let .fuel := drainJobs 256 3 before | throw (IO.userError "three jobs completed four reactions")
  let .ok () done := drainJobs 256 4 before | throw (IO.userError "four jobs should suffice")
  unless done.jobs.isEmpty && (done.objAt listener).bind Obj.promise == some (.rejected (.num 7)) do
    throw (IO.userError "the empty rejection handler did not forward the reason")

  -- First settle the waiting promise. The next handler and its replacement
  -- reject function both enqueue and throw.
  let throwing := Job.reaction .fulfill (some { cap with reject := reject }) (some handler) (.num 5)
  let queued := { before with jobs := JobQueue.empty.enqueueAll [second, throwing] }
  let .fuel := drainJobs 256 1 queued | throw (IO.userError "ran past the first job")
  let .throw (.num 11) residual := drainJobs 256 2 queued
    | throw (IO.userError "the second dispatch did not throw")
  let .throw (.num 11) extra := drainJobs 256 3 queued
    | throw (IO.userError "an extra dispatch changed the resolver throw")
  unless residual.jobs.size == 2 && extra.jobs == residual.jobs do
    throw (IO.userError "drained work after a resolver throw")
  -- A resolver throw must escape. It cannot be caught as another handler throw.
  let bad := Job.reaction .fulfill (some { cap with reject := .num 0 }) (some handler) (.num 5)
  let .throw (.error .type _) stopped := drainJobs 256 4 { before with jobs := JobQueue.empty.enqueueAll [bad, second] }
    | throw (IO.userError "the invalid reject call did not escape")
  unless stopped.jobs == mid.jobs do throw (IO.userError "ran past a resolver throw")
  let detached := Job.reaction .fulfill none (some handler) (.num 5)
  let .unknown _ thrown := stepJob 256 { before with jobs := JobQueue.empty.enqueueAll [detached, second] }
    | throw (IO.userError "a handler throw without a capability counted as success")
  unless thrown.jobs == mid.jobs do throw (IO.userError "lost the throwing handler's enqueue")
  let unsupported := Job.resolveThenable derived .undef .undef
  let .unknown _ blocked := stepJob 256 { before with jobs := JobQueue.empty.enqueueAll [unsupported, second] }
    | throw (IO.userError "ran past an unsupported head")
  unless blocked.jobs.toList == [second] do throw (IO.userError "a stop lost the waiting job")

end
