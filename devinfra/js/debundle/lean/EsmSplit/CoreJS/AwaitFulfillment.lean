module

public import EsmSplit.CoreJS.MachineJob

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
  return (promise, Machine.run fuel (.ret (.val argument), frames) { s with jobs := later.toArray })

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
      Machine.run fuel (.ret (.val argument), frames) { s with jobs := later.toArray }) := by
  simp [resume, fifo, found, plain, saved, guard, pending]

/-- A raw return leaves the outer promise to be resolved. The production
job spends one more tick entering the handler, then runs that resolution
in the returned state. No second resolver or later job runs in this step. -/
theorem stepJob_return_iff {fuel : Nat} {s returned final : State W} {promise : Addr}
    {value : Val} {job : Job} {result : Machine.ReactionResult W}
    (body : resume fuel s = some (promise, .ok (.flow (.ret value)) returned)) :
    Machine.stepJob (fuel + 1) s = .ok (some (job, result)) final ↔
      s.jobs.toList.head? = some job ∧
      ∃ answer, AsyncPrefix.complete (Machine.call fuel) promise (.ok value) returned = .ok answer final ∧
        result = ⟨.ok answer, final, none⟩ := by
  unfold resume at body
  split at body <;> try contradiction
  rename_i handler argument later fifo
  simp only [bind, Option.bind_eq_some_iff] at body
  obtain ⟨o, found, _, _, body⟩ := body
  split at body <;> try contradiction
  rename_i frames outer saved
  split at body <;> try contradiction
  obtain ⟨eq, ran⟩ := Prod.mk.inj (Option.some.inj body)
  subst promise
  let popped := { s with jobs := later.toArray }
  have lookup : popped.objAt handler = some o := found
  have cont : Machine.continuation? (.obj handler) popped = .ok (some (frames, outer, false)) popped := by
    simp only [Machine.continuation?, M.bind_apply, getState, lookup, Option.bind_some, saved]
    rfl
  have invoked : Machine.call (fuel + 1) (.obj handler) .undef [argument] popped =
      AsyncPrefix.complete (Machine.call fuel) outer (.ok value) returned := by
    simp only [Machine.call, Machine.dispatch, M.bind_apply, cont]
    change Machine.asyncActivation (Machine.call fuel) (Machine.run fuel) outer
      (.ret (.val argument), frames) popped = _
    change Machine.run fuel (.ret (.val argument), frames) popped = _ at ran
    simp only [Machine.asyncActivation, M.bind_apply, attempt, ran]
    rfl
  rw [fifo, List.head?_cons, Option.some.injEq, ← invoked]
  constructor
  · intro step
    obtain ⟨_, order, _⟩ := Machine.stepJob_some_iff.mp step
    obtain ⟨rfl, _⟩ := List.cons.inj (fifo.symm.trans order)
    obtain ⟨_, answer, poppedAt, call, rfl⟩ := Machine.stepJob_noCapability step
    rw [← (List.cons.inj (fifo.symm.trans poppedAt)).2] at call
    exact ⟨rfl, answer, call, rfl⟩
  · rintro ⟨rfl, answer, call, rfl⟩
    refine Machine.stepJob_some_iff.mpr ⟨later, fifo, ?_⟩
    dsimp only [popped] at call
    simp only [Machine.executeJob, M.bind_apply, attempt, getState, call]
    rfl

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
  change some (promise, Machine.run (n + 4) (.expr env (.var x), [.retStmt, .stmtsRest env []]) t) = _
  rw [Machine.run]
  simp only [Machine.Config.stop?, Machine.Config.finished?, Machine.Config.pause?, M.bind_apply, variableStep]
  rfl

end CoreJS.AwaitFulfillment

end
