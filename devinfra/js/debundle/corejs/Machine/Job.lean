module

public import CoreJS.Machine.Basic
public import CoreJS.State.Transition

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {fuel budget : Nat} {s t : State W}

/-- Erasing the observation gives the original reaction semantics for
every outcome and fuel bound, including absent handlers and capabilities. -/
theorem runJob_reaction (kind : ReactionType) (capability : Option PromiseCapability)
    (handler : Option Val) (argument : Val) :
    (runJob fuel (.reaction kind capability handler argument) : M W Unit) = (do
      let result ← attempt
        (match handler, kind with
          | some h, _ => call fuel h .undef [argument]
          | none, .fulfill => pure argument
          | none, .reject => throwVal argument)
      match capability, result with
      | none, .ok _ => pure ()
      | none, .error _ => unknown "model: a reaction job without a capability threw"
      | some c, .ok v => do let _ ← call fuel c.resolve .undef [v]
      | some c, .error e => do let _ ← call fuel c.reject .undef [e]) := by
  simp only [runJob, executeJob, bind_assoc]
  congr 1
  funext result state
  cases capability with
  | none => cases result <;> rfl
  | some cap =>
    cases result with
    | ok v =>
      simp only [M.bind_apply, getState, map_eq_pure_bind]
      cases call fuel cap.resolve .undef [v] state <;> rfl
    | error e =>
      simp only [M.bind_apply, getState, map_eq_pure_bind]
      cases call fuel cap.reject .undef [e] state <;> rfl

/-- Install the exact remainder returned by the queue before dispatch,
including when the handler or its resolver fails. -/
theorem stepJob_eq :
    stepJob fuel s = match s.jobs with
      | .empty => .ok none s
      | .next job later =>
        ((fun r => some (job, r)) <$> executeJob fuel job) { s with jobs := .advance later } := rfl

theorem stepJob_none_iff :
    stepJob fuel s = .ok none t ↔ s.jobs = .empty ∧ s = t := by
  cases fifo : s.jobs with
  | empty => simp [stepJob_eq, fifo]
  | next job later =>
    simp only [stepJob_eq, fifo, map_eq_pure_bind, M.bind_apply]
    cases executeJob fuel job { s with jobs := .advance later } <;> simp [pure]

/-- The reported job is the actual head. Its activation starts with exactly
the old tail, with every other component of the state unchanged. -/
theorem stepJob_some_iff {job : Job} {r : ReactionResult W} :
    stepJob fuel s = .ok (some (job, r)) t ↔
      ∃ later, s.jobs = .next job later ∧
        executeJob fuel job { s with jobs := .advance later } = .ok r t := by
  constructor
  · intro ran
    simp only [stepJob_eq, map_eq_pure_bind, M.bind_apply] at ran
    split at ran
    · cases ran
    · rename_i head later fifo
      cases exec : executeJob fuel head { s with jobs := .advance later } <;>
        rw [exec] at ran <;> cases ran
      exact ⟨later, fifo, exec⟩
  · rintro ⟨later, fifo, exec⟩
    simp only [stepJob_eq, fifo, map_eq_pure_bind, M.bind_apply, exec]
    rfl

/-- An ordinary reaction invokes the recorded handler, then the appropriate
resolver of that same capability in the handler's actual return or throw
state. No claim about which promise a host resolver settles is needed. -/
theorem stepJob_calls {kind : ReactionType} {cap : PromiseCapability} {handler arg : Val}
    {r : ReactionResult W}
    (ran : stepJob fuel s = .ok (some (.reaction kind (some cap) (some handler) arg, r)) t) :
    ∃ later answer, s.jobs = .next (.reaction kind (some cap) (some handler) arg) later ∧
      r.resolverResult = some answer ∧
      match r.completion with
      | .ok v =>
        call fuel handler .undef [arg] { s with jobs := .advance later } = .ok v r.returned ∧
        call fuel cap.resolve .undef [v] r.returned = .ok answer t
      | .error e =>
        call fuel handler .undef [arg] { s with jobs := .advance later } = .throw e r.returned ∧
        call fuel cap.reject .undef [e] r.returned = .ok answer t := by
  obtain ⟨later, fifo, exec⟩ := stepJob_some_iff.mp ran
  simp only [executeJob, M.bind_apply, attempt, getState, map_eq_pure_bind] at exec
  cases invoked : call fuel handler .undef [arg] { s with jobs := .advance later } with
  | ok v mid =>
    cases resolved : call fuel cap.resolve .undef [v] mid <;>
      simp only [invoked, M.bind_apply, resolved] at exec <;> cases exec
    exact ⟨later, _, fifo, rfl, invoked, resolved⟩
  | throw e mid =>
    cases rejected : call fuel cap.reject .undef [e] mid <;>
      simp only [invoked, M.bind_apply, rejected] at exec <;> cases exec
    exact ⟨later, _, fifo, rfl, invoked, rejected⟩
  | _ => simp [invoked] at exec

/-- For a known reaction without a result capability, a successful step
reports exactly the head and calls the handler with the old tail. There is
no resolver, so the handler's return state is the final state of the step. -/
theorem stepJob_noCapability_iff {kind : ReactionType} {handler arg : Val} {later : Std.Queue Job}
    {job : Job} {r : ReactionResult W}
    (fifo : s.jobs = .next (.reaction kind none (some handler) arg) later) :
    stepJob fuel s = .ok (some (job, r)) t ↔
      .reaction kind none (some handler) arg = job ∧
      ∃ value, call fuel handler .undef [arg] { s with jobs := .advance later } = .ok value t ∧
        r = ⟨.ok value, t, none⟩ := by
  rw [stepJob_some_iff]
  simp only [fifo, JobQueue.next.injEq]
  constructor
  · rintro ⟨tail, ⟨head, rest⟩, exec⟩
    subst job tail
    simp only [executeJob, M.bind_apply, attempt, getState] at exec
    cases invoked : call fuel handler .undef [arg] { s with jobs := .advance later } <;>
      rw [invoked] at exec <;> cases exec
    exact ⟨rfl, _, rfl, rfl⟩
  · rintro ⟨rfl, value, invoked, rfl⟩
    refine ⟨later, ⟨rfl, rfl⟩, ?_⟩
    simp only [executeJob, M.bind_apply, attempt, getState, invoked]
    rfl

/-- Recover the original queue when only the reported reaction is known. -/
theorem stepJob_noCapability {kind : ReactionType} {handler arg : Val} {r : ReactionResult W}
    (ran : stepJob fuel s = .ok (some (.reaction kind none (some handler) arg, r)) t) :
    ∃ later value, s.jobs = .next (.reaction kind none (some handler) arg) later ∧
      call fuel handler .undef [arg] { s with jobs := .advance later } = .ok value t ∧
      r = ⟨.ok value, t, none⟩ := by
  obtain ⟨later, fifo, _⟩ := stepJob_some_iff.mp ran
  obtain ⟨_, value, called, result⟩ := (stepJob_noCapability_iff fifo).mp ran
  exact ⟨later, value, fifo, called, result⟩

/-- Unfold one positive-budget drain into the original job operation. This
equation includes all failures, even a stop after a handler returned. -/
theorem drainJobs_cons {job : Job} {later : Std.Queue Job} (fifo : s.jobs = .next job later) :
    drainJobs fuel (budget + 1) s =
      (runJob fuel job >>= fun _ => drainJobs fuel budget) { s with jobs := .advance later } := by
  rw [drainJobs, M.bind_apply]
  simp only [stepJob_eq, fifo, map_eq_pure_bind, runJob, M.bind_apply]
  cases executeJob fuel job { s with jobs := .advance later } <;> rfl

/-- An empty FIFO reaches the checkpoint even with no job budget left.
It can still report an error from an earlier callback. -/
theorem drainJobs_of_empty (empty : s.jobs = .empty) :
    drainJobs fuel budget s = finishCheckpoint s := by
  cases budget <;> simp [drainJobs, stepJob, M.bind_apply, empty, JobQueue.isEmpty]

/-- Finishing inspects the accumulated errors without changing the state. -/
theorem finishCheckpoint_ok_iff :
    finishCheckpoint s = .ok () t ↔ s.microtaskErrors = #[] ∧ s = t := by
  by_cases clean : s.microtaskErrors = #[] <;>
    simp [finishCheckpoint, Array.isEmpty_iff, clean, unknown]

/-- Resume the production drain from the state observed by a single step.
Its remaining budget counts jobs, independently of the per-call bound. -/
theorem drainJobs_of_stepJob {job : Job} {r : ReactionResult W}
    (ran : stepJob fuel s = .ok (some (job, r)) t) :
    drainJobs fuel (budget + 1) s = drainJobs fuel budget t := by
  rw [drainJobs, M.bind_apply, ran]

end CoreJS.Machine

end
