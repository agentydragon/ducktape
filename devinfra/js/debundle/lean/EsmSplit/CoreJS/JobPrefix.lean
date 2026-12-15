module

public import EsmSplit.CoreJS.MachineJob
public import EsmSplit.CoreJS.JobObservation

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

variable {jobs : List Job}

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

/-- Exhausting the job budget with work left is never an observation. -/
theorem runJobPrefix_pending (ran : runJobPrefix fuel jobs s = .ok () t)
    (pending : t.jobs ≠ #[]) :
    drainJobs fuel jobs.length s = .fuel ∧
    ∀ obs, ¬ ObservesAt .completed (drainJobs fuel jobs.length s) obs := by
  have spent := (runJobPrefix_sound ran).2 0
  simp only [Nat.zero_add, drainJobs, Array.isEmpty_iff, pending, ↓reduceIte] at spent
  exact ⟨spent, fun _ seen => seen.not_fuel spent⟩

/-- The handler is invoked after popping the callback. A thrown value is
reported on the returned state, leaving its enqueues in place. -/
theorem stepJob_callback {callback : Val}
    (ran : stepJob fuel s = .ok (some (.microtask callback, r)) t) :
    ∃ later, s.jobs.toList = .microtask callback :: later ∧ r.resolverResult = none ∧
      match r.completion with
      | .ok value =>
        call true fuel callback .undef [] {s with jobs := later.toArray} = .ok value r.returned ∧
        t = r.returned
      | .error err =>
        call true fuel callback .undef [] {s with jobs := later.toArray} = .throw err r.returned ∧
        t = {r.returned with microtaskErrors := r.returned.microtaskErrors.push err} := by
  obtain ⟨later, fifo, exec⟩ := stepJob_some_iff.mp ran
  simp only [executeJob, M.bind_apply, attempt, getState] at exec
  cases invoked : call true fuel callback .undef [] {s with jobs := later.toArray} <;>
    rw [invoked] at exec <;> cases exec
  all_goals exact ⟨later, fifo, rfl, invoked, rfl⟩

/-- The saved method and receiver are passed to the native registry with
the promise being resolved. There is no second resolver call by executeJob. -/
theorem stepJob_thenable {promise : Addr} {receiver method : Val}
    (ran : stepJob fuel s = .ok (some (.resolveThenable promise receiver method, r)) t) :
    ∃ later obj result, s.jobs.toList = .resolveThenable promise receiver method :: later ∧
      receiver = .obj obj ∧
      call true fuel (.host Promise.runThenable) (.obj promise) [receiver, method]
        {s with jobs := later.toArray} = .ok result t ∧
      r = ⟨.ok result, t, none⟩ := by
  obtain ⟨later, fifo, exec⟩ := stepJob_some_iff.mp ran
  cases receiver <;> try cases exec
  rename_i obj
  simp only [executeJob, M.bind_apply, getState] at exec
  cases invoked : call true fuel (.host Promise.runThenable) (.obj promise) [.obj obj, method]
      {s with jobs := later.toArray} <;> rw [invoked] at exec <;> cases exec
  exact ⟨later, obj, _, fifo, rfl, invoked, rfl⟩

end CoreJS.Machine

end
