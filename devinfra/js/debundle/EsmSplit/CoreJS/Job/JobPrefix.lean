module

public import EsmSplit.CoreJS.Machine.MachineJob
public import EsmSplit.CoreJS.Observation.JobObservation

@[expose] public section

namespace CoreJS.Machine

open LinkedBehavior.JobObservation

variable {W : World} {fuel : Nat} {s t : State W} {r : ReactionResult W}

/-- Check the proposed dispatch order against the machine. The list is a
bound and an expectation; the actual jobs always come from the current state. -/
def runJobPrefix (fuel : Nat) : List Job → M W Unit
  | [] => pure ()
  | job :: rest => fun before =>
    (stepExpectedJob fuel job before).bindM fun _ => runJobPrefix fuel rest

/-- A throw escapes before the head and FIFO checks. The expected job
need not be the one that actually ran. -/
theorem stepExpectedJob_throw_iff {job : Job} {v : Val} :
    stepExpectedJob fuel job s = .throw v t ↔ stepJob fuel s = .throw v t := by
  constructor
  · intro checked
    simp only [stepExpectedJob] at checked
    cases step : stepJob fuel s <;> rw [step] at checked
    case ok result state =>
      cases result with
      | none => cases checked
      | some pair =>
        obtain ⟨actual, r⟩ := pair
        simp only [Res.bindM] at checked
        split at checked <;> cases checked
    all_goals cases checked
    rfl
  · intro failed
    rw [stepExpectedJob, failed]
    rfl

variable {jobs : List Job}

/-- A second prefix starts in the exact state reached by the first one.
An earlier stop takes precedence over any expectation in the suffix. -/
theorem runJobPrefix_append {rest : List Job} :
    runJobPrefix fuel (jobs ++ rest) s =
      (runJobPrefix fuel jobs s).bindM fun _ => runJobPrefix fuel rest := by
  induction jobs generalizing s with
  | nil => rfl
  | cons job jobs ih =>
    simp only [List.cons_append, runJobPrefix]
    cases stepExpectedJob fuel job s <;> simp only [Res.bindM, ih]

/-- Concatenating the two suffixes at each step accounts for every consumed
and outstanding job, including duplicates. The original drain can resume
with any remaining budget, even when the next job fails. -/
theorem runJobPrefix_sound (ran : runJobPrefix fuel jobs s = .ok () t) :
    (∃ added, s.jobs.toList ++ added = jobs ++ t.jobs.toList) ∧
    ∀ budget, drainJobs fuel (budget + jobs.length) s = drainJobs fuel budget t := by
  induction jobs generalizing s with
  | nil =>
    cases ran
    exact ⟨⟨[], List.append_nil _⟩, fun _ => rfl⟩
  | cons head rest ih =>
    rw [runJobPrefix] at ran
    obtain ⟨result, mid, step, more⟩ := Res.bindM_ok ran
    obtain ⟨⟨added, order⟩, drain⟩ := ih more
    let checked := CheckedJob.ofOk step
    obtain ⟨later, during, settlement, fifo, _, next⟩ := checked.queues
    change mid.jobs.toList = _ at next
    constructor
    · refine ⟨during ++ settlement ++ added, ?_⟩
      rw [fifo, List.cons_append, List.cons_append, ← order, next]
      simp only [List.append_assoc]
    · intro budget
      rw [List.length_cons, Nat.add_succ, drainJobs_of_stepJob checked.ran]
      exact drain budget

/-- Every job in a successful prefix costs one dispatch, even when an
earlier job added it to a shorter initial queue. -/
theorem runJobPrefix_short {budget : Nat} (ran : runJobPrefix fuel jobs s = .ok () t)
    (short : budget < jobs.length) : drainJobs fuel budget s = .fuel := by
  induction jobs generalizing s budget with
  | nil => cases short
  | cons head rest ih =>
    rw [runJobPrefix] at ran
    obtain ⟨_, _, step, more⟩ := Res.bindM_ok ran
    have ranHead := (stepExpectedJob_ok_iff.mp step).1
    cases budget with
    | zero =>
      obtain ⟨_, fifo, _⟩ := stepJob_some_iff.mp ranHead
      have pending : s.jobs ≠ #[] := by intro empty; simp [empty] at fifo
      simp [drainJobs, Array.isEmpty_iff, pending]
    | succ budget =>
      rw [drainJobs_of_stepJob ranHead]
      exact ih more (Nat.lt_of_succ_lt_succ short)

/-- Count every dispatch in the checked prefix, including jobs it enqueued.
At the exact budget the residual drain still checks for pending jobs and
reported callback errors. The per-call fuel does not change. -/
theorem runJobPrefix_drain (ran : runJobPrefix fuel jobs s = .ok () t) (budget : Nat) :
    drainJobs fuel budget s =
      if jobs.length ≤ budget then drainJobs fuel (budget - jobs.length) t else .fuel := by
  split
  next enough =>
    have resume := (runJobPrefix_sound ran).2 (budget - jobs.length)
    rwa [Nat.sub_add_cancel enough] at resume
  next short => exact runJobPrefix_short ran (Nat.not_le.mp short)

/-- A checked prefix can throw only at a production dispatch. The job that
throws need not match the expectation, since comparison follows dispatch.
In contrast, an unknown result can also come from the check itself. -/
theorem runJobPrefix_throw_iff {v : Val} :
    runJobPrefix fuel jobs s = .throw v t ↔
      ∃ pre expected rest mid, jobs = pre ++ expected :: rest ∧
        runJobPrefix fuel pre s = .ok () mid ∧ stepJob fuel mid = .throw v t := by
  constructor
  · induction jobs generalizing s with
    | nil => intro threw; cases threw
    | cons head tail ih =>
      intro threw
      simp only [runJobPrefix] at threw
      cases checked : stepExpectedJob fuel head s <;> rw [checked] at threw
      case ok r after =>
        obtain ⟨pre, expected, rest, mid, rfl, ran, failed⟩ := ih threw
        refine ⟨head :: pre, expected, rest, mid, rfl, ?_, failed⟩
        simp only [runJobPrefix, checked, Res.bindM]
        exact ran
      case throw err after =>
        cases threw
        exact ⟨[], head, tail, s, rfl, rfl, stepExpectedJob_throw_iff.mp checked⟩
      all_goals cases threw
  · rintro ⟨pre, expected, rest, mid, rfl, ran, failed⟩
    induction pre generalizing s with
    | nil =>
      cases ran
      simp only [List.nil_append, runJobPrefix, stepExpectedJob, failed, Res.bindM]
    | cons head tail ih =>
      rw [runJobPrefix] at ran
      obtain ⟨_, _, checked, more⟩ := Res.bindM_ok ran
      simp only [List.cons_append, runJobPrefix, checked, Res.bindM]
      exact ih more

/-- The next dispatch throws. It needs one more unit of budget than the
successful prefix, even if the expected list names further jobs. A shorter
drain cannot expose the exception or any of the handler's effects. -/
theorem drainJobs_throw_after_prefix {mid : State W} {v : Val}
    (ran : runJobPrefix fuel jobs s = .ok () mid) (failed : stepJob fuel mid = .throw v t)
    (budget : Nat) :
    drainJobs fuel budget s = if jobs.length < budget then .throw v t else .fuel := by
  rw [runJobPrefix_drain ran]
  split
  next enough =>
    cases left : budget - jobs.length with
    | zero =>
      have pending : mid.jobs ≠ #[] := by intro empty; simp [stepJob, empty] at failed
      rw [ite_eq_right (by omega)]
      simp [drainJobs, Array.isEmpty_iff, pending]
    | succ n =>
      rw [ite_eq_left (by omega), drainJobs, M.bind_apply, failed]
  next short => rw [ite_eq_right (by omega)]

/-- A throwing prefix determines the exact throw and residual state of
the drain, even with extra budget. No later job runs. -/
theorem drainJobs_of_runJobPrefix_throw {v : Val}
    (threw : runJobPrefix fuel jobs s = .throw v t) (extra : Nat) :
    drainJobs fuel (extra + jobs.length) s = .throw v t := by
  obtain ⟨pre, expected, rest, mid, rfl, ran, failed⟩ := runJobPrefix_throw_iff.mp threw
  rw [drainJobs_throw_after_prefix ran failed, List.length_append, List.length_cons,
    ite_eq_left (by omega)]

/-- Exhausting the job budget with work left is never an observation. -/
theorem runJobPrefix_pending (ran : runJobPrefix fuel jobs s = .ok () t)
    (pending : t.jobs ≠ #[]) :
    drainJobs fuel jobs.length s = .fuel ∧
    ∀ obs, ¬ ObservesAt .completed (drainJobs fuel jobs.length s) obs := by
  have spent : drainJobs fuel jobs.length s = .fuel := by
    rw [runJobPrefix_drain ran, ite_eq_left (Nat.le_refl _), Nat.sub_self]
    simp [drainJobs, Array.isEmpty_iff, pending]
  exact ⟨spent, fun _ seen => seen.not_fuel spent⟩

/-- The handler is invoked after popping the callback. A thrown value is
reported on the returned state, leaving its enqueues in place. -/
theorem stepJob_callback {callback : Val}
    (ran : stepJob fuel s = .ok (some (.microtask callback, r)) t) :
    ∃ later, s.jobs.toList = .microtask callback :: later ∧ r.resolverResult = none ∧
      match r.completion with
      | .ok value =>
        call fuel callback .undef [] {s with jobs := later.toArray} = .ok value r.returned ∧
        t = r.returned
      | .error err =>
        call fuel callback .undef [] {s with jobs := later.toArray} = .throw err r.returned ∧
        t = {r.returned with microtaskErrors := r.returned.microtaskErrors.push err} := by
  obtain ⟨later, fifo, exec⟩ := stepJob_some_iff.mp ran
  simp only [executeJob, M.bind_apply, attempt, getState] at exec
  cases invoked : call fuel callback .undef [] {s with jobs := later.toArray} <;>
    rw [invoked] at exec <;> cases exec
  all_goals exact ⟨later, fifo, rfl, invoked, rfl⟩

/-- The saved method and receiver are passed to the native registry with
the promise being resolved. There is no second resolver call by executeJob. -/
theorem stepJob_thenable {promise : Addr} {receiver method : Val}
    (ran : stepJob fuel s = .ok (some (.resolveThenable promise receiver method, r)) t) :
    ∃ later obj result, s.jobs.toList = .resolveThenable promise receiver method :: later ∧
      receiver = .obj obj ∧
      call fuel (.host Promise.runThenable) (.obj promise) [receiver, method]
        {s with jobs := later.toArray} = .ok result t ∧
      r = ⟨.ok result, t, none⟩ := by
  obtain ⟨later, fifo, exec⟩ := stepJob_some_iff.mp ran
  cases receiver <;> try cases exec
  rename_i obj
  simp only [executeJob, M.bind_apply, getState] at exec
  cases invoked : call fuel (.host Promise.runThenable) (.obj promise) [.obj obj, method]
      {s with jobs := later.toArray} <;> rw [invoked] at exec <;> cases exec
  exact ⟨later, obj, _, fifo, rfl, invoked, rfl⟩

end CoreJS.Machine

end
