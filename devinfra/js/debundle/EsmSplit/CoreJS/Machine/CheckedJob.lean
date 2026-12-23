module

public import EsmSplit.CoreJS.Machine.MachineJob

@[expose] public section

namespace CoreJS.Machine

variable {W : World} {fuel : Nat} {s t : State W}

/-- A bounded graph client can require a particular job and inspect both
queue boundaries. These prefix checks concern this run only. They do not
constrain the machine or require the final queue to be empty. -/
structure CheckedJob (fuel : Nat) (before : State W) (job : Job) where
  result : ReactionResult W
  after : State W
  ran : stepJob fuel before = .ok (some (job, result)) after
  handlerQueue : before.jobs.toList.tail <+: result.returned.jobs.toList
  resolverQueue : result.returned.jobs.toList <+: after.jobs.toList

/-- Run the production step once, then validate the observed head and both
queue boundaries. The expectation never selects a job. A machine failure
wins over a mismatch and keeps its exact result and state. -/
def stepExpectedJob (fuel : Nat) (expected : Job) : M W (ReactionResult W) := fun s =>
  (stepJob fuel s).bindM fun
    | none => unknown "missing reaction"
    | some (job, r) => fun t =>
      if job = expected ∧ s.jobs.toList.tail <+: r.returned.jobs.toList ∧
          r.returned.jobs.toList <+: t.jobs.toList then .ok r t
      else .unknown (.model "unexpected reaction or reordered queue") t

theorem stepExpectedJob_ok_iff {job : Job} {r : ReactionResult W} :
    stepExpectedJob fuel job s = .ok r t ↔
      stepJob fuel s = .ok (some (job, r)) t ∧
      s.jobs.toList.tail <+: r.returned.jobs.toList ∧ r.returned.jobs.toList <+: t.jobs.toList := by
  constructor
  · intro ok
    obtain ⟨head, after, ran, check⟩ := Res.bindM_ok ok
    match head with
    | none => cases check
    | some (actual, result) =>
      dsimp only at check
      split at check <;> try contradiction
      rename_i matched
      obtain ⟨rfl, queues⟩ := matched
      cases check
      exact ⟨ran, queues⟩
  · rintro ⟨ran, queues⟩
    simp [stepExpectedJob, ran, Res.bindM, queues]

/-- Recover the FIFO witnesses from a successful transition without rechecking it. -/
def CheckedJob.ofOk {job : Job} {r : ReactionResult W}
    (ok : stepExpectedJob fuel job s = .ok r t) : CheckedJob fuel s job :=
  let evidence := stepExpectedJob_ok_iff.mp ok
  ⟨r, t, evidence.1, evidence.2.1, evidence.2.2⟩

/-- Projection for clients that only need a witness, not a diagnostic. -/
def checkJobStep (fuel : Nat) (s : State W) (expected : Job) : Option (CheckedJob fuel s expected) :=
  match ok : stepExpectedJob fuel expected s with
  | .ok _ _ => some (CheckedJob.ofOk ok)
  | _ => none

/-- In a checked step the old tail comes first, then any jobs enqueued by
the handler, then any jobs enqueued by settlement, with multiplicity. -/
theorem CheckedJob.queues {job : Job} (step : CheckedJob fuel s job) :
    ∃ later during settlement,
      s.jobs.toList = job :: later ∧
      step.result.returned.jobs.toList = later ++ during ∧
      step.after.jobs.toList = later ++ during ++ settlement := by
  obtain ⟨later, fifo, _⟩ := stepJob_some_iff.mp step.ran
  obtain ⟨during, handler⟩ := step.handlerQueue
  obtain ⟨settlement, resolver⟩ := step.resolverQueue
  rw [fifo, List.tail_cons] at handler
  exact ⟨later, during, settlement, fifo, handler.symm, by rw [← resolver, ← handler]⟩

end CoreJS.Machine

end
