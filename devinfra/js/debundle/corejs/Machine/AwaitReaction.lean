module

public import CoreJS.Machine.Job

@[expose] public section

/-!
One synchronous segment of [Await](https://tc39.es/ecma262/#await).
The reaction supplies a value or a throw to the saved frames. A catch
can recover and a return can throw during resolution. The incoming
reaction alone therefore cannot predict the outer promise's state.

The caller chooses when to take the first job. No result capability
belongs to this reaction. The async function's own promise is separate.
-/

namespace CoreJS.AwaitReaction

variable {W : World}

/-- The reaction kind determines what the saved stack receives. -/
def config (kind : ReactionType) (argument : Val) (frames : List Machine.Frame) : Machine.Config :=
  (if kind == .reject then .raise argument else .ret (.val argument), frames)

/-- Dispatch reads the actual continuation and spends one tick entering
it. The machine uses the flag in the code, so the caller must establish
that it agrees with the reaction kind. -/
theorem call_saved {s : State W} {handler promise : Addr} {frames : List Machine.Frame}
    {kind : ReactionType}
    (saved : (s.objAt handler).bind Obj.code = some (.awaitContinuation frames promise (kind == .reject)))
    (fuel : Nat) (argument : Val) :
    Machine.call (fuel + 1) (.obj handler) .undef [argument] s =
      Machine.asyncActivation (Machine.call fuel) (Machine.run fuel) promise (config kind argument frames) s := by
  have cont : Machine.continuation? (.obj handler) s =
      .ok (some (frames, promise, kind == .reject)) s := by
    simp only [Machine.continuation?, M.bind_apply, getState, saved]
    rfl
  simp only [Machine.call, Machine.dispatch, M.bind_apply, cont]
  rfl

/-- The production step resumes exactly the saved frames with the old
tail already installed. It reports the handler's normal return, even
when the body itself threw and rejected the outer promise. -/
theorem stepJob_iff {fuel : Nat} {s final : State W} {handler promise : Addr} {frames : List Machine.Frame}
    {kind : ReactionType} {argument : Val} {later : Std.Queue Job} {job : Job} {result : Machine.ReactionResult W}
    (fifo : s.jobs = .next (.reaction kind none (some (.obj handler)) argument) later)
    (saved : (s.objAt handler).bind Obj.code = some (.awaitContinuation frames promise (kind == .reject))) :
    Machine.stepJob (fuel + 1) s = .ok (some (job, result)) final ↔
      .reaction kind none (some (.obj handler)) argument = job ∧
      ∃ answer, Machine.asyncActivation (Machine.call fuel) (Machine.run fuel) promise
          (config kind argument frames) { s with jobs := .advance later } = .ok answer final ∧
        result = ⟨.ok answer, final, none⟩ := by
  rw [Machine.stepJob_noCapability_iff fifo]
  simp only [call_saved (s := { s with jobs := .advance later }) (kind := kind)
    (handler := handler) (frames := frames) (promise := promise) saved]

/-- Inspect the raw body outcome before resolution. Require a plain
handler of the matching kind and a still-pending outer promise. Never
search past an unsupported head. -/
def resume (fuel : Nat) (s : State W) : Option (Addr × Res W Machine.Ret) := do
  let .next (.reaction kind none (some (.obj handler)) argument) later := s.jobs | none
  let o ← s.objAt handler
  guard o.proxy.isNone
  let some (.awaitContinuation frames promise rejected) := o.code | none
  if rejected = (kind == .reject) then
    let some (.pending _) := (s.objAt promise).bind Obj.promise | none
    return (promise, Machine.run fuel (config kind argument frames) { s with jobs := .advance later })
  else none

theorem capability_blocks {s : State W} {kind capability handler argument later}
    (fifo : s.jobs = .next (.reaction kind (some capability) handler argument) later) (fuel : Nat) :
    resume fuel s = none := by
  simp [resume, fifo]

theorem resume_head {s : State W} {handler promise : Addr} {kind : ReactionType} {argument : Val}
    {later : Std.Queue Job} {frames : List Machine.Frame} {o : Obj} {reactions : List PromiseReaction}
    (fifo : s.jobs = .next (.reaction kind none (some (.obj handler)) argument) later)
    (found : s.objAt handler = some o) (plain : o.proxy = none)
    (saved : o.code = some (.awaitContinuation frames promise (kind == .reject)))
    (pending : (s.objAt promise).bind Obj.promise = some (.pending reactions)) (fuel : Nat) :
    resume fuel s = some (promise,
      Machine.run fuel (config kind argument frames) { s with jobs := .advance later }) := by
  simp [resume, fifo, found, plain, saved, guard, pending]

/-- Only a finished body supplies a value for resolution or a reason for
rejection. A second pause, refusal, exhausted run or violated contract
cannot witness a completion. -/
inductive Completed : Res W Machine.Ret → Except Val Val → State W → Prop where
  | normal {s} : Completed (.ok (.flow .normal) s) (.ok .undef) s
  | returned {v s} : Completed (.ok (.flow (.ret v)) s) (.ok v) s
  | threw {v s} : Completed (.throw v s) (.error v) s

theorem Completed.activation {fuel : Nat} {c : Machine.Config} {s returned : State W}
    {outcome : Except Val Val} {raw : Res W Machine.Ret}
    (done : Completed raw outcome returned) (ran : Machine.run fuel c s = raw) (promise : Addr) :
    Machine.asyncActivation (Machine.call fuel) (Machine.run fuel) promise c s =
      AsyncPrefix.complete (Machine.call fuel) promise outcome returned := by
  cases done <;> simp only [Machine.asyncActivation, M.bind_apply, attempt, ran] <;> rfl

/-- The body completion selects resolution or rejection, independently
of which reaction resumed it. Resolution runs in the exact body state,
so it can still invoke a getter, enqueue work or stop. -/
theorem stepJob_complete_iff {fuel : Nat} {s returned final : State W} {promise : Addr}
    {raw : Res W Machine.Ret} {outcome : Except Val Val} {job : Job} {result : Machine.ReactionResult W}
    (body : resume fuel s = some (promise, raw)) (done : Completed raw outcome returned) :
    Machine.stepJob (fuel + 1) s = .ok (some (job, result)) final ↔
      s.jobs.toList.head? = some job ∧
      ∃ answer, AsyncPrefix.complete (Machine.call fuel) promise outcome returned = .ok answer final ∧
        result = ⟨.ok answer, final, none⟩ := by
  unfold resume at body
  split at body <;> try contradiction
  rename_i kind handler argument later fifo
  simp only [bind, Option.bind_eq_some_iff] at body
  obtain ⟨o, found, _, _, body⟩ := body
  split at body <;> try contradiction
  rename_i frames outer rejected saved
  split at body <;> try contradiction
  rename_i same
  subst rejected
  split at body <;> try contradiction
  obtain ⟨eq, ran⟩ := Prod.mk.inj (Option.some.inj body)
  subst promise
  have code : (s.objAt handler).bind Obj.code = some (.awaitContinuation frames outer (kind == .reject)) := by
    rw [found, Option.bind_some, saved]
  rw [stepJob_iff fifo code, fifo, JobQueue.toList, List.head?_cons, Option.some.injEq]
  simp only [done.activation ran outer]

/-- A continuation that returns a variable observes the live binding.
It leaves the entire remaining queue, heap and pending outer promise intact. -/
theorem return_live {s : State W} {handler promise cell : Addr} {argument value : Val}
    {later : Std.Queue Job} {o : Obj} {env : Env} {x : Name} {mutable : Bool} {reactions : List PromiseReaction}
    (fifo : s.jobs = .next (.reaction .fulfill none (some (.obj handler)) argument) later)
    (found : s.objAt handler = some o) (plain : o.proxy = none)
    (saved : o.code = some (.awaitContinuation [.exprStmt, .stmtsRest env [.ret (.var x)]] promise false))
    (pending : (s.objAt promise).bind Obj.promise = some (.pending reactions))
    (capture : env.vars.lookup x = some cell) (bound : s.cellAt cell = some ⟨some value, mutable⟩)
    (n : Nat) :
    resume (n + 8) s = some (promise, .ok (.flow (.ret value)) { s with jobs := .advance later }) := by
  rw [resume_head fifo found plain saved pending]
  let t := { s with jobs := .advance later }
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

end CoreJS.AwaitReaction

end
