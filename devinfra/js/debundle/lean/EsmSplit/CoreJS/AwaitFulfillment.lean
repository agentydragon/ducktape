module

public import EsmSplit.CoreJS.Machine

@[expose] public section

/-!
One synchronous segment of a suspended async body. In
[Await](https://tc39.es/ecma262/#await), the fulfillment closure resumes
the saved context. Resume the saved frames with the
reaction argument. For `await x;` the first frame discards that value. The handler has no result capability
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
def resume (fuel : Nat) (s : State W) : Option (Addr × Res W Machine.Ret) := do
  let .reaction .fulfill none (some (.obj handler)) argument :: later := s.jobs.toList | none
  let o ← s.objAt handler
  guard o.proxy.isNone
  let some (.awaitContinuation frames promise false) := o.code | none
  let some (.pending _) := (s.objAt promise).bind Obj.promise | none
  return (promise, Machine.run true fuel (.ret (.val argument), frames) { s with jobs := later.toArray })

/-- A then-handler with its own capability has a different settlement
protocol. Even if an await follows it, do not search past this job. -/
theorem capability_blocks {s : State W} {kind capability handler argument later}
    (fifo : s.jobs.toList = .reaction kind (some capability) handler argument :: later) (fuel : Nat) :
    resume fuel s = none := by
  cases kind <;> simp [resume, fifo]

theorem resume_head {s : State W} {handler promise : Addr} {argument : Val} {later : List Job}
    {frames : List Machine.Frame} {o : Obj} {reactions : List PromiseReaction}
    (fifo : s.jobs.toList = .reaction .fulfill none (some (.obj handler)) argument :: later)
    (found : s.objAt handler = some o) (plain : o.proxy = none)
    (saved : o.code = some (.awaitContinuation frames promise false))
    (pending : (s.objAt promise).bind Obj.promise = some (.pending reactions)) (fuel : Nat) :
    resume fuel s = some (promise,
      Machine.run true fuel (.ret (.val argument), frames) { s with jobs := later.toArray }) := by
  simp [resume, fifo, found, plain, saved, guard, pending]

/-- A continuation that returns a variable observes the live binding.
It leaves the entire remaining queue, heap and pending outer promise intact. -/
theorem return_live {s : State W} {handler promise cell : Addr} {argument value : Val}
    {later : List Job} {o : Obj} {env : Env} {x : Name} {mutable : Bool} {reactions : List PromiseReaction}
    (fifo : s.jobs.toList = .reaction .fulfill none (some (.obj handler)) argument :: later)
    (found : s.objAt handler = some o) (plain : o.proxy = none)
    (saved : o.code = some (.awaitContinuation [.exprStmt, .stmtsRest env [.ret (.var x)]] promise false))
    (pending : (s.objAt promise).bind Obj.promise = some (.pending reactions))
    (capture : env.vars.lookup x = some cell) (bound : s.cellAt cell = some ⟨some value, mutable⟩)
    (n : Nat) :
    resume (n + 8) s = some (promise, .ok (.flow (.ret value)) { s with jobs := later.toArray }) := by
  rw [resume_head fifo found plain saved pending]
  let t := { s with jobs := later.toArray }
  have read : readVar env x t = .ok value t := by
    have found : t.cellAt cell = some ⟨some value, mutable⟩ := bound
    simp only [readVar, capture, M.bind_apply, getState, found]
    rfl
  have variableStep (h : Machine.Hooks W) :
      Machine.step h (.expr env (.var x), [.retStmt, .stmtsRest env []]) t =
        .ok (.ret (.val value), [.retStmt, .stmtsRest env []]) t := by
    change (Machine.guarded (Machine.enter h (.expr env (.var x))) >>= fun next =>
      pure (Machine.Next.over [.retStmt, .stmtsRest env []] next)) t = _
    simp only [Machine.enter, Machine.guarded, M.bind_apply, attempt, read]
    rfl
  change some (promise, Machine.run true (n + 4) (.expr env (.var x), [.retStmt, .stmtsRest env []]) t) = _
  rw [Machine.run]
  simp only [Machine.Config.stop?, Machine.Config.finished?, Machine.Config.pause?, M.bind_apply, variableStep]
  rfl

end CoreJS.AwaitFulfillment

end
