module

public import EsmSplit.CoreJS.Eval

@[expose] public section

/-!
One synchronous segment of a suspended async body. In
[Await](https://tc39.es/ecma262/#await), the fulfillment closure resumes
the saved context. This models only `await x;` with a discarded result,
so the reaction argument is unused. The handler has no result capability
([NewPromiseReactionJob](https://tc39.es/ecma262/#sec-newpromisereactionjob)).
The async function's own promise is separate.

The caller chooses when to take the first job. This is neither a host
checkpoint nor a proof that the host will drain the queue. Return the
saved promise address and raw body completion before settlement.
-/

namespace CoreJS.AwaitFulfillment

variable {W : World}

/-- Unsupported heads block the step. Pop before running the saved body,
so a new suspension appends jobs behind the existing tail. -/
def resume (fuel : Nat) (s : State W) : Option (Addr × Res W (Option Val)) := do
  let .reaction .fulfill none (some (.obj handler)) _ :: later := s.jobs.toList | none
  let o ← s.objAt handler
  guard o.proxy.isNone
  let some (.awaitResume rest env .discard promise false) := o.code | none
  let some (.pending _) := (s.objAt promise).bind Obj.promise | none
  return (promise, runAsyncBody (callFn fuel) (execStmts fuel) promise env rest { s with jobs := later.toArray })

/-- A then-handler with its own capability has a different settlement
protocol. Even if an await follows it, do not search past this job. -/
theorem capability_blocks {s : State W} {kind capability handler argument later}
    (fifo : s.jobs.toList = .reaction kind (some capability) handler argument :: later) (fuel : Nat) :
    resume fuel s = none := by
  cases kind <;> simp [resume, fifo]

theorem resume_head {s : State W} {handler promise : Addr} {argument : Val} {later : List Job}
    {rest : List Stmt} {env : Env} {reactions : List PromiseReaction}
    (fifo : s.jobs.toList = .reaction .fulfill none (some (.obj handler)) argument :: later)
    (saved : s.objAt handler = some (awaitHandler rest env .discard promise false))
    (pending : (s.objAt promise).bind Obj.promise = some (.pending reactions)) (fuel : Nat) :
    resume fuel s = some (promise,
      runAsyncBody (callFn fuel) (execStmts fuel) promise env rest { s with jobs := later.toArray }) := by
  simp [resume, fifo, saved, awaitHandler, guard, pending]

/-- A continuation that returns a variable observes the live binding.
It leaves the entire remaining queue, heap and pending outer promise intact. -/
theorem return_live {s : State W} {handler promise cell : Addr} {argument value : Val}
    {later : List Job} {env : Env} {x : Name} {mutable : Bool} {reactions : List PromiseReaction}
    (fifo : s.jobs.toList = .reaction .fulfill none (some (.obj handler)) argument :: later)
    (saved : s.objAt handler = some (awaitHandler [.ret (.var x)] env .discard promise false))
    (pending : (s.objAt promise).bind Obj.promise = some (.pending reactions))
    (capture : env.vars.lookup x = some cell) (bound : s.cellAt cell = some ⟨some value, mutable⟩)
    (n : Nat) :
    resume (n + 3) s = some (promise, .ok (some value) { s with jobs := later.toArray }) := by
  rw [resume_head fifo saved pending]
  let t := { s with jobs := later.toArray }
  have read : readVar env x t = .ok value t := by
    have found : t.cellAt cell = some ⟨some value, mutable⟩ := bound
    simp only [readVar, capture, M.bind_apply, getState, found]
    rfl
  have body : execStmts (n + 3) env [.ret (.var x)] t = .ok (.ret value) t := by
    change ((readVar env x >>= fun v => pure (Flow.ret v)) >>= fun flow =>
      match flow with
      | .normal => execStmts (n + 2) env []
      | other => pure other) t = _
    simp only [M.bind_apply, read]
    rfl
  change some (promise, runAsyncBody (callFn (n + 3)) (execStmts (n + 3)) promise env [.ret (.var x)] t) = _
  simp only [runAsyncBody, splitAwait, Option.map_none, M.bind_apply, body]
  rfl

end CoreJS.AwaitFulfillment

end
